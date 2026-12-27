package proxy

import (
	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/settings"
	"antigravity-proxy/internal/stats"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	idleCompactAnchorTTLMS           int64 = 24 * 60 * 60 * 1000
	idleCompactAnchorMaxCount              = 500
	idleCompactSummaryTimeout              = 60 * time.Second
	idleCompactLargeSummaryTimeout         = 90 * time.Second
	idleCompactLargeContextThreshold       = 200000
)

// IdleCompactSummaryCaller 抽象摘要生成调用，便于单测注入 Mock，默认实现直连上游执行同步摘要。
type IdleCompactSummaryCaller func(
	ctx context.Context,
	sessionKey string,
	summaryModel string,
	summaryContents []json.RawMessage,
) (string, error)

type compactAnchor struct {
	PrefixCount    int
	PrefixHash     string
	PrefixContents []json.RawMessage
	CreatedAtMS    int64
	LastAppliedMS  int64
}

// IdleCompactor 实现代理侧「会话不活跃超时自动压缩」状态机与前缀锚点缓存。
type IdleCompactor struct {
	settingsMgr      settings.ManagerInterface
	activityTracker  *session.ActivityTracker
	accountMgr       *account.Manager
	sessionRouter    *session.Router
	statsTracker     *stats.Tracker
	usageTracker     *stats.UsageTracker
	errLogger        *stats.RetryErrorLogger
	getStoredProject func(string) string
	tokenRefresh     func(*account.Account) (string, error)
	client           *http.Client
	logFn            func(string)
	nowFn            func() time.Time
	summaryCaller    IdleCompactSummaryCaller

	mu           sync.Mutex
	anchors      map[string]*compactAnchor
	sessionLocks map[string]*sync.Mutex
}

// NewIdleCompactor 创建超时自动压缩处理器。
func NewIdleCompactor(
	settingsMgr settings.ManagerInterface,
	activityTracker *session.ActivityTracker,
	accountMgr *account.Manager,
	sessionRouter *session.Router,
	getStoredProject func(string) string,
	client *http.Client,
	logFn func(string),
) *IdleCompactor {
	ic := &IdleCompactor{
		settingsMgr:      settingsMgr,
		activityTracker:  activityTracker,
		accountMgr:       accountMgr,
		sessionRouter:    sessionRouter,
		getStoredProject: getStoredProject,
		client:           client,
		logFn:            logFn,
		nowFn:            time.Now,
		anchors:          make(map[string]*compactAnchor),
		sessionLocks:     make(map[string]*sync.Mutex),
	}
	return ic
}

// SetActivityTracker 动态绑定或替换会话活跃度追踪器。
func (ic *IdleCompactor) SetActivityTracker(t *session.ActivityTracker) {
	if ic == nil {
		return
	}
	ic.mu.Lock()
	ic.activityTracker = t
	ic.mu.Unlock()
}

// SetSettingsManager 动态绑定或替换配置管理器。
func (ic *IdleCompactor) SetSettingsManager(m settings.ManagerInterface) {
	if ic == nil {
		return
	}
	ic.mu.Lock()
	ic.settingsMgr = m
	ic.mu.Unlock()
}

// SetHTTPClient 动态绑定或替换 HTTP 客户端。
func (ic *IdleCompactor) SetHTTPClient(c *http.Client) {
	if ic == nil {
		return
	}
	ic.mu.Lock()
	ic.client = c
	ic.mu.Unlock()
}

// SetTelemetryTrackers 注入请求统计、用量统计与错误日志记录器，供摘要压缩请求写入请求日志并打标。
func (ic *IdleCompactor) SetTelemetryTrackers(st *stats.Tracker, ut *stats.UsageTracker, el *stats.RetryErrorLogger) {
	if ic == nil {
		return
	}
	ic.mu.Lock()
	ic.statsTracker = st
	ic.usageTracker = ut
	ic.errLogger = el
	ic.mu.Unlock()
}

// SetNowFunc 注入时钟函数（主要用于确定性单元测试）。
func (ic *IdleCompactor) SetNowFunc(fn func() time.Time) {
	if ic == nil {
		return
	}
	ic.mu.Lock()
	if fn == nil {
		ic.nowFn = time.Now
	} else {
		ic.nowFn = fn
	}
	ic.mu.Unlock()
}

// SetSummaryCaller 覆盖摘要生成函数（主要用于单元测试）；传入 nil 恢复默认上游调用。
func (ic *IdleCompactor) SetSummaryCaller(fn IdleCompactSummaryCaller) {
	if ic == nil {
		return
	}
	ic.mu.Lock()
	ic.summaryCaller = fn
	ic.mu.Unlock()
}

// SetTokenRefresh 注入 OAuth Token 刷新回调，用于闲置超时后摘要请求遇到 401 时无感续签。
func (ic *IdleCompactor) SetTokenRefresh(fn func(*account.Account) (string, error)) {
	if ic == nil {
		return
	}
	ic.mu.Lock()
	ic.tokenRefresh = fn
	ic.mu.Unlock()
}

func (ic *IdleCompactor) nowMS() int64 {
	ic.mu.Lock()
	fn := ic.nowFn
	ic.mu.Unlock()
	if fn != nil {
		return fn().UnixNano() / int64(time.Millisecond)
	}
	return time.Now().UnixNano() / int64(time.Millisecond)
}

func (ic *IdleCompactor) logf(format string, args ...interface{}) {
	if ic != nil && ic.logFn != nil {
		ic.logFn(fmt.Sprintf(format, args...))
	}
}

func (ic *IdleCompactor) lockForSession(sessionKey string) *sync.Mutex {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	if ic.sessionLocks == nil {
		ic.sessionLocks = make(map[string]*sync.Mutex)
	}
	mu, ok := ic.sessionLocks[sessionKey]
	if !ok {
		mu = &sync.Mutex{}
		ic.sessionLocks[sessionKey] = mu
	}
	return mu
}

// ProcessRequest 判断当前请求是否满足「开关开启 + 上下文门槛 + 不活跃超时/切号」或「已有锚点复用」，
// 满足时返回压缩/重写后的请求体及 true；其余情况零改动原样返回 (bodyBytes, false)。
func (ic *IdleCompactor) ProcessRequest(
	ctx context.Context,
	sessionKey string,
	currentModel string,
	bodyBytes []byte,
	targetPath string,
	metas ...IdleCompactRequestMeta,
) ([]byte, bool) {
	out, compacted, _ := ic.ProcessRequestDetailed(ctx, sessionKey, currentModel, bodyBytes, targetPath, metas...)
	return out, compacted
}

// ProcessRequestDetailed 与 ProcessRequest 等价，额外返回 summarized 以区分「本轮新生成摘要」与「仅复用既有锚点」。
func (ic *IdleCompactor) ProcessRequestDetailed(
	ctx context.Context,
	sessionKey string,
	currentModel string,
	bodyBytes []byte,
	targetPath string,
	metas ...IdleCompactRequestMeta,
) ([]byte, bool, bool) {
	if ic == nil || len(bodyBytes) == 0 {
		return bodyBytes, false, false
	}

	var meta IdleCompactRequestMeta
	if len(metas) > 0 {
		meta = metas[0]
	}

	ic.mu.Lock()
	cfgMgr := ic.settingsMgr
	tracker := ic.activityTracker
	router := ic.sessionRouter
	caller := ic.summaryCaller
	ic.mu.Unlock()

	if cfgMgr == nil {
		return bodyBytes, false, false
	}
	cfg := cfgMgr.GetIdleCompactConfig()
	if !cfg.Enabled {
		return bodyBytes, false, false
	}

	// 仅针对真实模型生成请求且有明确主会话后缀的请求生效，严禁拦截伴生请求（checkpoint/agent_monitoring/tab 等）
	if !isRealModelRequest(targetPath) || !session.HasSubSessionSuffix(sessionKey) {
		return bodyBytes, false, false
	}
	if session.IsCompanionRequestPayload(bodyBytes) {
		return bodyBytes, false, false
	}

	env, ok := parseContentsEnvelope(bodyBytes)
	if !ok || len(env.contents) < 4 {
		return bodyBytes, false, false
	}
	meta = enrichIdleCompactRequestMeta(meta, env)
	routingKey := sessionKey
	contextKey := strings.TrimSpace(meta.ContextKey)
	if contextKey == "" {
		contextKey = session.ContextKeyForPayload(routingKey, bodyBytes)
	}

	// 同上下文会话串行加锁，防止紧邻并发请求重复触发摘要生成；主子代理按 contextKey 隔离锁与锚点。
	sessMu := ic.lockForSession(contextKey)
	sessMu.Lock()
	defer sessMu.Unlock()

	nowMS := ic.nowMS()
	anchor := ic.getValidAnchor(contextKey, nowMS)
	nativeCompacted := isNativeCompactedContents(env.contents)

	var activity session.SessionActivity
	var hasActivity bool
	if tracker != nil {
		activity, hasActivity = tracker.Get(contextKey)
	}
	hasBinding := router == nil || router.HasBinding(routingKey)
	thresholdMS := int64(cfg.IdleThresholdSecs) * 1000

	// ── 分支 1：检查是否命中既有的前缀锚点缓存 ──
	if anchor != nil {
		if len(env.contents) >= anchor.PrefixCount &&
			hashContentsPrefix(env.contents, anchor.PrefixCount) == anchor.PrefixHash {
			effectiveContents := make([]json.RawMessage, 0, len(anchor.PrefixContents)+len(env.contents)-anchor.PrefixCount)
			effectiveContents = append(effectiveContents, anchor.PrefixContents...)
			effectiveContents = append(effectiveContents, env.contents[anchor.PrefixCount:]...)

			effTokens := estimateEnvelopeTokensWithContents(env, effectiveContents)
			contextTokens := effTokens
			// 注意：若刚切过锚点后 tracker 里记录的还是更早轮次的 token，以当前估算与已知最小口径保守取 max 不可盲放大，
			// 因此二次重压缩门槛优先用锚点替换后的 effectiveContents 估算值，避免锚点刚生效下一轮就误重压。
			var idleDurationMS int64
			isIdleTimedOut := false
			if hasActivity {
				idleDurationMS = nowMS - activity.LastActiveMS
				if idleDurationMS >= thresholdMS {
					isIdleTimedOut = true
				}
			}
			bypassIdle := (!hasBinding || meta.AccountSwitching) && !isIdleTimedOut

			if !(contextTokens >= cfg.MinContextTokens && (!hasBinding || isIdleTimedOut || meta.AccountSwitching)) {
				if outBytes, err := env.marshalWithContents(effectiveContents); err == nil {
					ic.touchAnchor(contextKey, nowMS)
					ic.logf("⚡ [超时自动压缩] 会话 %s 命中摘要锚点复用（原始 %d 条 → 有效 %d 条，约 %d tokens）",
						contextKey, len(env.contents), len(effectiveContents), effTokens)
					return outBytes, true, false
				}
				return bodyBytes, false, false
			}

			// 二次超时、会话绑定已失效或发生跨账号切换且仍满足压缩门槛：基于 effectiveContents 执行新一轮重压缩
			outBytes, okCompact := ic.compactAndSaveAnchor(
				ctx, env, routingKey, contextKey, currentModel, cfg, caller, meta,
				effectiveContents, len(anchor.PrefixContents), anchor.PrefixCount,
				effTokens, idleDurationMS, bypassIdle, nowMS, bodyBytes,
			)
			return outBytes, okCompact, okCompact
		}

		// 前缀不匹配（客户端执行了原生 /compact、编辑历史或回溯分支），清理失效锚点后按新请求重算
		ic.deleteAnchor(contextKey)
		ic.logf("🧹 [超时自动压缩] 会话 %s 历史前缀已变更（如原生压缩或编辑回溯），已自动清理旧代理锚点", contextKey)
	}

	// ── 分支 2：无有效锚点，按「先上下文门槛 → 再绑定存在性/切号/不活跃时间阈值」依次校验 ──
	liveEstTokens := estimateEnvelopeTokensWithContents(env, env.contents)
	contextTokens := liveEstTokens
	if hasActivity && activity.LastInTokens > contextTokens {
		// 若头部含原生 <CONTEXT_SUMMARY> 标记，仅在当前载荷未发生明显缩水时采信 LastInTokens 兜底，
		// 既避免刚执行完原生 /compact 的短会话被历史残留 LastInTokens 误重压，又保证重新长胖后能正常压缩。
		if !nativeCompacted || liveEstTokens*2 >= activity.LastInTokens {
			contextTokens = activity.LastInTokens
		}
	}
	if contextTokens < cfg.MinContextTokens {
		return bodyBytes, false, false
	}

	var idleDurationMS int64
	bypassIdle := false
	if !hasBinding || meta.AccountSwitching {
		// 会话绑定已不存在，或已发生跨账号切换（新号无云端缓存）：跳过闲置时间阈值直接按上下文门槛触发压缩。
		bypassIdle = true
		if hasActivity {
			idleDurationMS = nowMS - activity.LastActiveMS
			if !meta.AccountSwitching && idleDurationMS >= thresholdMS {
				bypassIdle = false
			}
		}
	} else if hasActivity {
		idleDurationMS = nowMS - activity.LastActiveMS
		if idleDurationMS < thresholdMS {
			return bodyBytes, false, false
		}
	} else {
		// 绑定存在但找不到近期活跃记录（如重启后活动记录缺失但历史已长）：按超时触发
		idleDurationMS = thresholdMS
	}

	outBytes, okCompact := ic.compactAndSaveAnchor(
		ctx, env, routingKey, contextKey, currentModel, cfg, caller, meta,
		env.contents, 0, 0,
		contextTokens, idleDurationMS, bypassIdle, nowMS, bodyBytes,
	)
	return outBytes, okCompact, okCompact
}

func (ic *IdleCompactor) compactAndSaveAnchor(
	ctx context.Context,
	env *contentsEnvelope,
	routingKey string,
	contextKey string,
	currentModel string,
	cfg settings.IdleCompactConfig,
	caller IdleCompactSummaryCaller,
	meta IdleCompactRequestMeta,
	workingContents []json.RawMessage,
	workingPrefixOffset int,
	rawPrefixOffset int,
	contextTokens int,
	idleDurationMS int64,
	bypassIdle bool,
	nowMS int64,
	originalBody []byte,
) ([]byte, bool) {
	splitIdx, mergeIntoFirstRecent := findSafeCompactSplitIndexWithMode(workingContents, cfg.KeepRecentTurns)
	if splitIdx < 2 || splitIdx <= workingPrefixOffset {
		ic.logf("⏭️ [超时自动压缩] 会话 %s 上下文虽达标（≈%d tokens >= %d），但消息边界不足以安全切分（共 %d 条），已原样透传",
			contextKey, contextTokens, cfg.MinContextTokens, len(workingContents))
		return originalBody, false
	}

	older := workingContents[:splitIdx]
	recent := workingContents[splitIdx:]

	olderTokens := estimateContentsTokens(older)
	workingTokens := estimateContentsTokens(workingContents)
	if splitIdx <= 2 && isNativeCompactedContents(older) {
		ic.logf("⏭️ [超时自动压缩] 会话 %s 前部仅余既往摘要，无需重复压缩，已原样透传", contextKey)
		return originalBody, false
	}
	if workingTokens > 0 && olderTokens*10 < workingTokens && olderTokens < 2000 {
		ic.logf("⏭️ [超时自动压缩] 会话 %s 可压缩旧轮次仅约 %d/%d tokens（收益过低），已原样透传",
			contextKey, olderTokens, workingTokens)
		return originalBody, false
	}

	summaryModel := strings.TrimSpace(cfg.SummaryModel)
	if summaryModel == "" || strings.EqualFold(summaryModel, settings.IdleCompactSummaryModelFollowMain) {
		summaryModel = strings.TrimSpace(currentModel)
		if summaryModel == "" || summaryModel == "unknown" || summaryModel == "antigravity-core" {
			ic.logf("⚠️ [超时自动压缩] 无法识别当前主模型且未指定摘要模型，已安全跳过压缩原样透传")
			return originalBody, false
		}
	}

	summaryPromptContents, err := buildSummaryPromptContents(older)
	if err != nil {
		ic.logf("⚠️ [超时自动压缩] 构造摘要上下文失败，已降级原样透传: %v", err)
		return originalBody, false
	}

	if meta.AccountSwitching {
		ic.logf("🗜️ [切号自动压缩] 会话 %s 触发压缩（上下文≈%d tokens >= %d，账号切换跳过时间阈值），正在调用 %s 生成 7 章节摘要...",
			contextKey, contextTokens, cfg.MinContextTokens, summaryModel)
	} else if bypassIdle {
		ic.logf("🗜️ [超时自动压缩] 会话 %s 触发压缩（上下文≈%d tokens >= %d，未命中活跃会话绑定，跳过时间阈值），正在调用 %s 生成 7 章节摘要...",
			contextKey, contextTokens, cfg.MinContextTokens, summaryModel)
	} else {
		ic.logf("🗜️ [超时自动压缩] 会话 %s 触发压缩（上下文≈%d tokens >= %d，闲置 %ds >= %ds），正在调用 %s 生成 7 章节摘要...",
			contextKey, contextTokens, cfg.MinContextTokens, idleDurationMS/1000, cfg.IdleThresholdSecs, summaryModel)
	}

	start := time.Now()
	summaryTimeout := resolveSummaryTimeout(contextTokens)
	summaryCtx, cancel := context.WithTimeout(ctx, summaryTimeout)
	defer cancel()

	var summaryText string
	if caller != nil {
		summaryText, err = caller(summaryCtx, routingKey, summaryModel, summaryPromptContents)
	} else {
		var usedModel string
		summaryText, usedModel, err = ic.defaultSummaryCallerWithMeta(summaryCtx, routingKey, currentModel, summaryModel, summaryPromptContents, meta, summaryTimeout)
		if usedModel != "" {
			summaryModel = usedModel
		}
	}
	if err != nil || strings.TrimSpace(summaryText) == "" {
		ic.logf("⚠️ [超时自动压缩] 摘要生成失败（耗时 %dms），已安全降级原样透传: %v", time.Since(start).Milliseconds(), err)
		return originalBody, false
	}

	if len(recent) == 0 {
		return originalBody, false
	}

	userDirectives := extractUserDirectives(older)
	var prefixMsg json.RawMessage
	if mergeIntoFirstRecent {
		prefixMsg, err = mergeAnchorSummaryIntoFirstRecent(recent[0], summaryText, userDirectives)
	} else {
		prefixMsg, err = buildStandaloneSummaryUserContent(summaryText, userDirectives)
	}
	if err != nil {
		ic.logf("⚠️ [超时自动压缩] 封装摘要消息失败，已降级原样透传: %v", err)
		return originalBody, false
	}

	var newContents []json.RawMessage
	var newRawPrefixCount int
	if mergeIntoFirstRecent {
		newContents = make([]json.RawMessage, 0, len(recent))
		newContents = append(newContents, prefixMsg)
		newContents = append(newContents, recent[1:]...)
		newRawPrefixCount = rawPrefixOffset + (splitIdx - workingPrefixOffset) + 1
	} else {
		newContents = make([]json.RawMessage, 0, 1+len(recent))
		newContents = append(newContents, prefixMsg)
		newContents = append(newContents, recent...)
		newRawPrefixCount = rawPrefixOffset + (splitIdx - workingPrefixOffset)
	}

	newBodyBytes, err := env.marshalWithContents(newContents)
	if err != nil {
		ic.logf("⚠️ [超时自动压缩] 重组请求 JSON 失败，已降级原样透传: %v", err)
		return originalBody, false
	}

	if newRawPrefixCount > 0 && newRawPrefixCount <= len(env.contents) {
		ic.saveAnchor(contextKey, &compactAnchor{
			PrefixCount:    newRawPrefixCount,
			PrefixHash:     hashContentsPrefix(env.contents, newRawPrefixCount),
			PrefixContents: []json.RawMessage{prefixMsg},
			CreatedAtMS:    nowMS,
			LastAppliedMS:  nowMS,
		})
	}

	afterTokens := estimateEnvelopeTokensWithContents(env, newContents)
	ic.logf("✅ [超时自动压缩] 会话 %s 压缩完成 | 模型: %s | 耗时: %dms | 消息: %d→%d 条 | 估算上下文: ~%d → ~%d tokens",
		contextKey, summaryModel, time.Since(start).Milliseconds(), len(env.contents), len(newContents), contextTokens, afterTokens)

	return newBodyBytes, true
}

func (ic *IdleCompactor) getValidAnchor(sessionKey string, nowMS int64) *compactAnchor {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	a, ok := ic.anchors[sessionKey]
	if !ok {
		return nil
	}
	if nowMS-a.LastAppliedMS > idleCompactAnchorTTLMS {
		delete(ic.anchors, sessionKey)
		return nil
	}
	return a
}

func (ic *IdleCompactor) touchAnchor(sessionKey string, nowMS int64) {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	if a, ok := ic.anchors[sessionKey]; ok {
		a.LastAppliedMS = nowMS
	}
}

func (ic *IdleCompactor) saveAnchor(sessionKey string, anchor *compactAnchor) {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	if ic.anchors == nil {
		ic.anchors = make(map[string]*compactAnchor)
	}
	ic.anchors[sessionKey] = anchor

	if len(ic.anchors) <= idleCompactAnchorMaxCount {
		return
	}
	var oldestKey string
	var oldestTS int64
	for k, v := range ic.anchors {
		if oldestKey == "" || v.LastAppliedMS < oldestTS {
			oldestKey = k
			oldestTS = v.LastAppliedMS
		}
	}
	if oldestKey != "" {
		delete(ic.anchors, oldestKey)
	}
}

func (ic *IdleCompactor) deleteAnchor(sessionKey string) {
	ic.mu.Lock()
	defer ic.mu.Unlock()
	delete(ic.anchors, sessionKey)
}
