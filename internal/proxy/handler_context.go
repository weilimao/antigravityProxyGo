package proxy

import (
	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/stats"
	"net/http"
	"time"
)

// handler_context.go: ServeHTTP 请求级上下文 + 阶段编排器。
//
// 原 ServeHTTP 1558 行单函数含 logRequestToTracker / attemptRequest 两个闭包及一个重试循环,
// 闭包捕获大量可变局部变量。本拆分把它们提升为 (sc *serveContext) 方法,跨阶段共享的可变状态
// 提升为 serveContext 字段,物理搬移,逻辑逐行等价,零回归。
//
// 阶段划分(详见各卫星文件):
//   handler_attempt_routing.go   routeForAttempt     号池选择 + 项目/模型/URL/载荷重写
//   handler_attempt_forward.go   forwardForAttempt   建请求 + client.Do + 流式/非流式读取 + 签名提取
//   handler_attempt_classify.go  classifyResponse    401/429/503/5xx/200 token 计数分类 + 抓包落库
//   handler_retry_loop.go        runRetryLoop        重试循环 + 账号冷静期/Token 刷新/退避
//
// 关键不变量(经 Plan 对齐原控制流验证):
//  1. sc.targetHost/sc.targetPath 路由后保持 setup 原值,routing 只写 routeOutcome 携带的
//     localTargetHost/Path(copy),重试循环的通道探测仍读原值,不受路由重写影响。
//  2. sc.headersSent 一旦流式 200 阶段置 true 后永不重置 —— w.WriteHeader 已提交,
//     后续重试跳过写头,与原闭包外 var headersSent bool 跨 attempt 持久语义一致。
//  3. customHeaders 是 map(ref),routeForAttempt 创建并返回,forward 原地清洗,classify 读做
//     SavePacket —— 同一 map 引用贯穿三阶段,不做拷贝。
//  4. SavePacket 只发生在 classify 入口(对应原 L1244),forward 的 finalized 早返回
//     (建请求失败/client.Do 失败/流式断流/流式中断/读失败)不抓包 —— 与原控制流逐行一致。
//  5. attemptRequest 严格 route -> forward(若 finalized 直接返) -> classify;流式成功正常 EOF
//     (finalized=false)落条到 classify,与原 L1218 落条到 L1234 完全一致。

type routeOutcome struct {
	poolAccount   *account.Account
	targetHost    string
	targetPath    string
	customHeaders http.Header
	finalReqBody  []byte
	useHTTP2      bool
}

type forwardOutcome struct {
	status    int
	headers   http.Header
	trailers  http.Header
	body      []byte
	streamed  bool
	err       error
	finalized bool
}

type serveContext struct {
	h *ProxyHandler
	w http.ResponseWriter
	r *http.Request

	// setup 阶段写入,各阶段只读(setup 后不再变)
	startTime     time.Time
	firstByteRec  *stats.FirstByteRecorder
	relayUserID   string
	relayAPIKeyID string
	targetHost       string // 原始 host —— 路由只改 routeOutcome.targetHost,不改这个
	targetPath       string // 原始 path —— 同上
	bodyBytes        []byte
	rawPreAnchorBody []byte // ServeHTTP 锚点重写前的原始明文请求体, 供切号触发重压缩时保持锚点前缀对齐
	rawBodyBytes     []byte // 入站原始字节(含 gzip 原文), 未改写时零拷贝直通
	plainBaseline    []byte // 解压后的初始明文快照, 用于精确判定是否发生过载荷改写
	inboundGzip      bool   // 入站请求是否携带 Content-Encoding: gzip
	inboundUA        string // 入站客户端 User-Agent, 供切号触发压缩对齐上游指纹
	currentModel     string
	logPrefix        string
	rawSessionKey    string
	sessionKey       string
	contextKey       string // 上下文状态键（主对话同 sessionKey；子代理带 :sub:<cascade8> 隔离锚点与活跃度）
	maxBodyBytes     int64  // 非流式读取上限(io.LimitReader)

	// 切号后阈值压缩状态: 记录上一次已路由/绑定的账号与本请求摘要状态
	lastRoutedAccountID       string
	preferredSummaryAccountID string
	freshlySummarized         bool
	relayCompacted            bool

	// retry-loop 写入,logRequestToTracker 读
	currentAttemptIndex int

	// retry-loop 写入,routing/retry-loop 读: 单次请求内已切出的失败账号 ID 集合
	excludedAccountIDs map[string]bool

	// classify 写入,retry-loop 读: 403 VALIDATION_REQUIRED 解析出的人机验证链接
	lastValidationURL string

	// classify/forward 写入,retry-loop 写回 HTTP/2 gRPC Trailers
	respTrailers http.Header

	// routing 写入(poolAccount.Email),logRequestToTracker 内兜底 "直连"
	allocatedAccount string

	// classify 写入,logRequestToTracker 读
	inTokens     int
	outTokens    int
	cachedTokens int
	hitModel     string

	// logRequestToTracker 经 h.logRequestToTracker(&logged, ...) 读写
	logged bool

	// forward 流式 200 阶段写,retry-loop 读,永不重置
	headersSent bool
}

func (sc *serveContext) logRequestToTracker(statusCode int, errDetail string) {
	if sc.allocatedAccount == "" {
		sc.allocatedAccount = "直连"
	}
	sc.h.logRequestToTracker(
		&sc.logged,
		statusCode,
		errDetail,
		sc.targetPath,
		sc.cachedTokens,
		sc.bodyBytes,
		sc.currentModel,
		sc.allocatedAccount,
		sc.currentAttemptIndex,
		sc.r,
		sc.inTokens,
		sc.outTokens,
		sc.sessionKey,
		sc.startTime,
		sc.targetHost,
		sc.firstByteRec,
		sc.hitModel,
	)
}

// attemptRequest 是阶段编排器:route -> forward -> classify。
// 返回签名严格对齐原闭包 attemptRequest(attemptIndex):
//
//	(resp.StatusCode(0 表示无 resp), resp.Header, respBodyBytes/sentBytes, isStreamed, err/sentinel)
func (sc *serveContext) attemptRequest(attemptIndex int) (int, map[string][]string, []byte, bool, error) {
	ro, err := sc.routeForAttempt(attemptIndex)
	if err != nil {
		return 0, nil, nil, false, err // 对应原 L619 QUOTA_EXHAUSTED
	}
	fo := sc.forwardForAttempt(attemptIndex, ro)
	if fo.finalized {
		return fo.status, fo.headers, fo.body, fo.streamed, fo.err
	}
	return sc.classifyResponse(attemptIndex, ro, fo)
}

// markAccountExcluded 将失败并触发切号的账号记入本次请求级排除集合，
// 防止即使未设置全局冷静期（如 SwitchCooldownSecs=0）时粘性路由立刻弹回同一账号。
func (sc *serveContext) markAccountExcluded(accID string) {
	if sc == nil || accID == "" {
		return
	}
	if sc.excludedAccountIDs == nil {
		sc.excludedAccountIDs = make(map[string]bool)
	}
	sc.excludedAccountIDs[accID] = true
}

// filterExcludedAccounts 从候选列表中剔除本次请求内已切出的失败账号。
func (sc *serveContext) filterExcludedAccounts(accounts []*account.Account) []*account.Account {
	if sc == nil || len(sc.excludedAccountIDs) == 0 || len(accounts) == 0 {
		return accounts
	}
	filtered := make([]*account.Account, 0, len(accounts))
	for _, a := range accounts {
		if a != nil && !sc.excludedAccountIDs[a.ID] {
			filtered = append(filtered, a)
		}
	}
	return filtered
}

// selectCandidatePoolAccounts 统一计算指定通道下当前请求可用的候选账号列表与单账号并发上限。
// 同时供 retry-loop 的粘性跟踪与 routeForAttempt 的正式选号复用，确保两者过滤口径完全一致。
func (sc *serveContext) selectCandidatePoolAccounts(channel string) ([]*account.Account, int) {
	available := sc.h.accountMgr.GetAvailableAccountsForChannel(channel, sc.currentModel)

	isPoolEnabled := false
	if channel == "project" {
		isPoolEnabled = sc.h.accountMgr.GetProjectPoolMode()
	} else if channel == "nvidia" {
		isPoolEnabled = sc.h.accountMgr.GetNvidiaPoolMode()
	} else {
		isPoolEnabled = sc.h.accountMgr.GetPoolMode()
	}
	if !isPoolEnabled && len(available) > 0 {
		available = []*account.Account{available[0]}
	}

	available = sc.filterExcludedAccounts(available)

	var limit int
	if channel == "project" {
		limit = sc.h.accountMgr.GetProjectMaxConcurrency()
	} else {
		limit = sc.h.accountMgr.GetAntigravityMaxConcurrency()
	}
	return available, limit
}

// pickSessionPoolAccount 统一执行「候选获取 → 并发限制过滤 → 低阶优先分层收敛 → 会话路由/超额最少并发兜底」，
// 同时供 routeForAttempt（带日志与占槽）和 retry-loop（仅跟踪 lastUsedAccount）调用，确保两侧口径一致。
func (sc *serveContext) pickSessionPoolAccount(channel string, withRouterLog bool) (acc *account.Account, limit int, overloaded bool) {
	available, limit := sc.selectCandidatePoolAccounts(channel)
	filtered := sc.h.accountMgr.FilterByConcurrency(available, limit)
	if len(filtered) > 0 {
		routable := filtered
		// 同会话已有活跃粘性/伴生绑定且仍在可用集中时，保持原账号不断连（避免同会话高阶思考+低阶执行跨号错位）；
		// 若刚完成预压缩摘要且尚未落绑定，则精准对齐到摘要同号以防跨号关联与幽灵占号；
		// 仅在首次分配新会话或原绑定号已失效时，触发低阶优先分层收敛。
		if sc.h.sessionRouter.FindStickyAccount(sc.sessionKey, filtered) == nil {
			matchedSummaryAcc := (*account.Account)(nil)
			if sc.preferredSummaryAccountID != "" {
				for _, a := range filtered {
					if a != nil && a.ID == sc.preferredSummaryAccountID {
						matchedSummaryAcc = a
						break
					}
				}
			}
			if matchedSummaryAcc != nil {
				routable = []*account.Account{matchedSummaryAcc}
			} else {
				routable = sc.h.accountMgr.SelectPriorityTierAccounts(filtered, channel, sc.currentModel)
			}
		}
		var logFn func(string)
		if withRouterLog {
			logFn = sc.h.logFn
		}
		return sc.h.sessionRouter.GetOrAssignAccount(sc.sessionKey, routable, logFn), limit, false
	}
	overPool := available
	if sc.h.sessionRouter.FindStickyAccount(sc.sessionKey, available) == nil {
		overPool = sc.h.accountMgr.SelectPriorityTierAccounts(available, channel, sc.currentModel)
	}
	return sc.h.accountMgr.LeastLoadedAccount(overPool), limit, true
}

// hasAlternativeAccount 判断除 currentAccID 外，当前通道号池是否还存在其他未排除的可用账号。
func (sc *serveContext) hasAlternativeAccount(channel, currentAccID string) bool {
	available, _ := sc.selectCandidatePoolAccounts(channel)
	for _, a := range available {
		if a != nil && a.ID != currentAccID {
			return true
		}
	}
	return false
}

// hasAnyNonExcludedAccount 判断当前通道号池是否还存在任何可用且未被本次请求排除的账号。
func (sc *serveContext) hasAnyNonExcludedAccount(channel string) bool {
	available, _ := sc.selectCandidatePoolAccounts(channel)
	return len(available) > 0
}

// maybeCompactAfterAccountSwitch 在选号/切号确定新目标账号后判定是否触发上下文压缩：
// 仅当发生跨账号切换、且本请求尚未执行过摘要或 18444 中继压缩时，
// 按 MinContextTokens 压缩阈值校验并在达标时执行压缩。
func (sc *serveContext) maybeCompactAfterAccountSwitch(poolChannel string, picked *account.Account) {
	if sc == nil || sc.h == nil || picked == nil {
		return
	}
	prevID := sc.lastRoutedAccountID
	sc.lastRoutedAccountID = picked.ID
	if prevID == "" || picked.ID == prevID {
		return
	}
	if sc.freshlySummarized || sc.relayCompacted {
		return
	}
	ic := sc.h.ensureIdleCompactor()
	if ic == nil {
		return
	}
	sourceBody := sc.rawPreAnchorBody
	if len(sourceBody) == 0 {
		sourceBody = sc.bodyBytes
	}
	if len(sourceBody) == 0 {
		return
	}
	meta := IdleCompactRequestMeta{
		TargetHost:         sc.targetHost,
		ContextKey:         sc.contextKey,
		InboundUserAgent:   sc.inboundUA,
		InboundHeaders:     sc.r.Header.Clone(),
		AccountSwitching:   true,
		Channel:            poolChannel,
		PreferredAccountID: picked.ID,
		ExcludedAccountIDs: sc.excludedAccountIDs,
		OnAccountRejected:  sc.markAccountExcluded,
	}
	if newBytes, compacted, summarized := ic.ProcessRequestDetailed(sc.r.Context(), sc.sessionKey, sc.currentModel, sourceBody, sc.targetPath, meta); compacted && len(newBytes) > 0 {
		sc.bodyBytes = newBytes
		if summarized {
			sc.freshlySummarized = true
		}
	}
}
