package proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
	"antigravity-proxy/internal/relay"
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/settings"
	"antigravity-proxy/internal/stats"
)

const (
	pooledBodyInitCap = 32 * 1024
	pooledBodyMaxCap  = 256 * 1024
)

var requestBodyBufferPool = sync.Pool{
	New: func() interface{} {
		b := new(bytes.Buffer)
		b.Grow(pooledBodyInitCap)
		return b
	},
}

// readLimitedBodyWithPool 读取有界请求体并复用中等缓冲区，降低高频请求下的临时切片碎片分配。
// 超过 pooledBodyMaxCap 的缓冲不回池，防止大报文长期滞留内存池。
func readLimitedBodyWithPool(r io.Reader, maxBytes int64) ([]byte, error) {
	if r == nil || maxBytes <= 0 {
		return nil, nil
	}
	buf := requestBodyBufferPool.Get().(*bytes.Buffer)
	buf.Reset()
	_, err := io.Copy(buf, io.LimitReader(r, maxBytes))
	var out []byte
	if err == nil && buf.Len() > 0 {
		out = make([]byte, buf.Len())
		copy(out, buf.Bytes())
	}
	if buf.Cap() <= pooledBodyMaxCap {
		buf.Reset()
		requestBodyBufferPool.Put(buf)
	}
	return out, err
}

type ProxyHandler struct {
	accountMgr             *account.Manager
	sessionRouter          *session.Router
	statsTracker           *stats.Tracker
	usageTracker           *stats.UsageTracker
	errLogger              *stats.RetryErrorLogger
	packetCap              *stats.PacketCapturer
	logFn                  func(string)
	quotaFetch             func(*account.Account) (*account.QuotaResult, error)
	tokenRefresh           func(*account.Account) (string, error)
	setCapturedProject     func(string, string)
	getStoredProject       func(string) string
	getMaxRetries          func() int
	getMaxRetryDelay       func() int
	getMaxRequestBodyBytes func() int64
	getRequestTimeout      func() int
	relayStatsCallback     func(allocatedAccount, userID, apiKeyID, modelName string, inTokens, outTokens, cachedTokens int, method, host, path, sessionID string, durationMs, firstByteMs int64, statusCode int, reqID string)
	relayQuotaCheck        func(userID, apiKeyID, modelName string) error
	client                 *http.Client
	SettingsMgr            settings.ManagerInterface

	// 全局代理重试开关注入
	getRetryEnabled func() bool

	// 远程中继转发相关
	getRemoteRelay    func() RemoteRelayInterface
	remoteClient      *http.Client
	remoteH2Transport *http.Transport
	remoteClientMu    sync.Mutex

	// 流式 SSE 心跳/帧缓冲可选覆盖参数（零值采用默认 10s / 256KB，主要便于确定性测试注入）
	sseHeartbeatInterval time.Duration
	sseMaxBufferBytes    int

	// 会话活跃度追踪与超时自动压缩
	activityTracker *session.ActivityTracker
	idleCompactor   *IdleCompactor
}

func NewProxyHandler(
	accountMgr *account.Manager,
	sessionRouter *session.Router,
	statsTracker *stats.Tracker,
	usageTracker *stats.UsageTracker,
	errLogger *stats.RetryErrorLogger,
	packetCap *stats.PacketCapturer,
	logFn func(string),
	quotaFetch func(*account.Account) (*account.QuotaResult, error),
	tokenRefresh func(*account.Account) (string, error),
	setCapturedProject func(string, string),
	getStoredProject func(string) string,
	getMaxRetries func() int,
	getMaxRetryDelay func() int,
	getMaxRequestBodyBytes func() int64,
	getRequestTimeout func() int,
	relayStatsCallback func(allocatedAccount, userID, apiKeyID, modelName string, inTokens, outTokens, cachedTokens int, method, host, path, sessionID string, durationMs, firstByteMs int64, statusCode int, reqID string),
	relayQuotaCheck func(userID, apiKeyID, modelName string) error,
) *ProxyHandler {
	h := &ProxyHandler{
		accountMgr:             accountMgr,
		sessionRouter:          sessionRouter,
		statsTracker:           statsTracker,
		usageTracker:           usageTracker,
		errLogger:              errLogger,
		packetCap:              packetCap,
		logFn:                  logFn,
		quotaFetch:             quotaFetch,
		tokenRefresh:           tokenRefresh,
		setCapturedProject:     setCapturedProject,
		getStoredProject:       getStoredProject,
		getMaxRetries:          getMaxRetries,
		getMaxRetryDelay:       getMaxRetryDelay,
		getMaxRequestBodyBytes: getMaxRequestBodyBytes,
		getRequestTimeout:      getRequestTimeout,
		relayStatsCallback:     relayStatsCallback,
		relayQuotaCheck:        relayQuotaCheck,
		client:                 netutil.NewClient(10 * time.Minute),
		activityTracker:        session.NewActivityTracker(),
	}
	h.idleCompactor = NewIdleCompactor(
		nil,
		h.activityTracker,
		accountMgr,
		sessionRouter,
		getStoredProject,
		h.client,
		logFn,
	)
	h.idleCompactor.SetTokenRefresh(tokenRefresh)
	h.idleCompactor.SetTelemetryTrackers(statsTracker, usageTracker, errLogger)
	return h
}

// SetActivityTracker 注入共享的会话活跃度追踪器并同步绑定至超时自动压缩器。
func (h *ProxyHandler) SetActivityTracker(t *session.ActivityTracker) {
	if h == nil {
		return
	}
	h.activityTracker = t
	if h.idleCompactor != nil {
		h.idleCompactor.SetActivityTracker(t)
	}
}

// SetIdleCompactor 显式覆盖超时自动压缩器（便于测试或自定义装配）。
func (h *ProxyHandler) SetIdleCompactor(ic *IdleCompactor) {
	if h == nil {
		return
	}
	h.idleCompactor = ic
}

func (h *ProxyHandler) ensureIdleCompactor() *IdleCompactor {
	if h == nil {
		return nil
	}
	if h.idleCompactor == nil {
		h.idleCompactor = NewIdleCompactor(
			h.SettingsMgr,
			h.activityTracker,
			h.accountMgr,
			h.sessionRouter,
			h.getStoredProject,
			h.client,
			h.logFn,
		)
		h.idleCompactor.SetTokenRefresh(h.tokenRefresh)
		h.idleCompactor.SetTelemetryTrackers(h.statsTracker, h.usageTracker, h.errLogger)
		return h.idleCompactor
	}
	if h.SettingsMgr != nil {
		h.idleCompactor.SetSettingsManager(h.SettingsMgr)
	}
	if h.activityTracker != nil {
		h.idleCompactor.SetActivityTracker(h.activityTracker)
	}
	if h.client != nil {
		h.idleCompactor.SetHTTPClient(h.client)
	}
	if h.tokenRefresh != nil {
		h.idleCompactor.SetTokenRefresh(h.tokenRefresh)
	}
	h.idleCompactor.SetTelemetryTrackers(h.statsTracker, h.usageTracker, h.errLogger)
	return h.idleCompactor
}

func (h *ProxyHandler) recordSessionActivity(sessionKey string, inTokens int, model string, reqBody []byte) {
	if h == nil || h.activityTracker == nil || sessionKey == "" {
		return
	}
	if session.IsCompanionRequestPayload(reqBody) {
		return
	}
	h.activityTracker.Record(sessionKey, inTokens, model)
}

// isRetryEnabled 判断是否启用全局代理重试。优先使用注入函数（便于单元测试），
// 其次从 SettingsMgr 动态读取，缺失时默认开启（兼容旧行为）。
func (h *ProxyHandler) isRetryEnabled() bool {
	if h.getRetryEnabled != nil {
		return h.getRetryEnabled()
	}
	if h.SettingsMgr != nil {
		return h.SettingsMgr.GetRetryEnabled()
	}
	return true
}

// SetRetryEnabledFunc 显式注入重试开关判断函数，供测试或动态上下文覆盖
func (h *ProxyHandler) SetRetryEnabledFunc(fn func() bool) {
	h.getRetryEnabled = fn
}

func (h *ProxyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	startTime := time.Now()
	relayUserID, _ := r.Context().Value(RelayUserCtxKey).(string)
	if relayUserID == "" {
		relayUserID = r.Header.Get("X-Relay-User-Id")
	}
	relayAPIKeyID, _ := r.Context().Value(RelayAPIKeyCtxKey).(string)
	if relayAPIKeyID == "" {
		relayAPIKeyID = r.Header.Get("X-Relay-Api-Key-Id")
	}
	_ = relayUserID // used later for relay stats callback
	if r.Method == http.MethodConnect {
		http.Error(w, "CONNECT not supported inside Decrypted Server", http.StatusBadRequest)
		return
	}

	targetHost := "cloudcode-pa.googleapis.com"
	// 动态嗅探官方原生客户端版本号与 CL 构建号（无感自动学习并对齐号池指纹）
	inboundUA := r.Header.Get("User-Agent")
	if ver, cl, ok := SniffAntigravityVersion(inboundUA); ok && h.accountMgr != nil {
		if h.accountMgr.UpdateAntigravityVersionAndCL(ver, cl) && h.logFn != nil {
			h.logFn(fmt.Sprintf("🛡️ [自动嗅探] 从官方客户端流量捕获到最新版本: v%s (CL: %s)，已自动同步号池全局指纹", ver, cl))
		}
	}
	targetPath := r.URL.Path + r.URL.RawQuery
	if r.URL.RawQuery != "" {
		targetPath = r.URL.Path + "?" + r.URL.RawQuery
	}

	if r.Host != "" {
		targetHost = strings.Split(r.Host, ":")[0]
	}

	// Local mapping fallback
	if targetHost == "127.0.0.1" || targetHost == "localhost" {
		ua := strings.ToLower(r.Header.Get("User-Agent"))
		if strings.Contains(r.URL.Path, "generativelanguage") || strings.Contains(r.URL.Path, "models") {
			targetHost = "generativelanguage.googleapis.com"
		} else if strings.Contains(r.URL.Path, "v1internal") || strings.Contains(r.URL.Path, "daily-cloudcode-pa") ||
			strings.Contains(ua, "antigravity") || strings.Contains(ua, "codeassist") ||
			strings.Contains(ua, "vscode") || strings.Contains(ua, "cursor") || strings.Contains(ua, "windsurf") || strings.Contains(ua, "trae") {
			targetHost = "daily-cloudcode-pa.googleapis.com"
		} else {
			targetHost = "cloudcode-pa.googleapis.com"
		}
	}

	// ==========================================
	// 拦截并 Mock Antigravity 客户端登录验证请求
	// ==========================================
	isRelayConnected := false
	if h.getRemoteRelay != nil && h.getRemoteRelay() != nil {
		isRelayConnected = h.getRemoteRelay().IsConnected()
	}
	hasLocalAccounts := false
	if h.accountMgr != nil {
		hasLocalAccounts = len(h.accountMgr.GetRawAccounts()) > 0
	}

	authHeader := r.Header.Get("Authorization")
	isGoogleAuth := isGoogleOAuthToken(authHeader)

	if (isRelayConnected || hasLocalAccounts) && isAICodeHost(targetHost) {
		if h.handleAICodeGuard(w, r, targetHost, targetPath, isGoogleAuth) {
			return
		}
	}

	if (isRelayConnected || hasLocalAccounts) && strings.Contains(targetPath, "v1internal") {
		if h.handleV1InternalPeripheralGuard(w, targetPath, isGoogleAuth) {
			return
		}
		// 如果客户端已携带合法 Google 官方登录态 (ya29.)，放行 fetchUserInfo、listExperiments 和 fetchAdminControls
		// 使客户端能从 Google 原生获取完整的用户设置及 200+ 实验特性标志（包括 remote-control-setting-enabled）；
		// 仅对免登录模式或未认证请求，执行高保真 Mock 兜底，确保无论何种环境 Remote Control 均能正常显示。
		if strings.Contains(targetPath, "fetchUserInfo") {
			if !isGoogleAuth {
				if h.logFn != nil {
					h.logFn("⚖️ [Mock] 拦截并放行免登录客户端用户验证 (fetchUserInfo, 注入高保真配置)")
				}
				mockUser := buildMockUserInfoResponse()
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Length", strconv.Itoa(len(mockUser)))
				w.WriteHeader(200)
				w.Write(mockUser)
				return
			}
			// 已登录 Google 账号 (ya29.)，跳过拦截透传至上游获取真实用户设置
		} else if strings.Contains(targetPath, "listExperiments") {
			if !isGoogleAuth {
				if h.logFn != nil {
					h.logFn("⚖️ [Mock] 响应免登录客户端实验特性请求 (listExperiments, 开启 RemoteControl 特性)")
				}
				mockExp := buildMockExperimentsResponse()
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Length", strconv.Itoa(len(mockExp)))
				w.WriteHeader(200)
				w.Write(mockExp)
				return
			}
			// 已登录 Google 账号 (ya29.)，跳过拦截透传至上游获取完整实验特性列表
		} else if strings.Contains(targetPath, "fetchAdminControls") {
			if !isGoogleAuth {
				if h.logFn != nil {
					h.logFn(fmt.Sprintf("⚖️ [Mock] 拦截并响应客户端配置请求 (%s)", targetPath))
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(200)
				w.Write([]byte(`{}`))
				return
			}
			// 已登录 Google 账号 (ya29.)，跳过拦截透传至上游
		}
	}

	// 二进制 gRPC 请求（含 StreamVoice 等双向流）必须在读取 r.Body 之前直接进入全双工流式透传，
	// 严禁先调用 readLimitedBodyWithPool 等待客户端 EOF，否则双向流会无限阻塞。
	if isGRPCRequest(r) {
		if relayUserID != "" && h.relayQuotaCheck != nil {
			if err := h.relayQuotaCheck(relayUserID, relayAPIKeyID, "grpc-stream"); err != nil {
				if h.logFn != nil {
					h.logFn(fmt.Sprintf("⛔ Relay Quota Exceeded for %s: %v", relayUserID, err))
				}
				writeGRPCStatusResponse(w, "8", err.Error())
				return
			}
		}
		useRemoteRelay := isRelayConnected && relayUserID == ""
		h.serveGRPCStream(w, r, targetHost, targetPath, startTime, useRemoteRelay, relayUserID, relayAPIKeyID)
		return
	}

	// 使用可配置的请求体大小限制，防止异常大请求体导致内存暴涨
	maxBodyBytes := int64(50 * 1024 * 1024) // 默认 50MB
	if h.getMaxRequestBodyBytes != nil {
		if configured := h.getMaxRequestBodyBytes(); configured > 0 {
			maxBodyBytes = configured
		}
	}
	bodyReadStart := time.Now()
	rawBodyBytes, err := readLimitedBodyWithPool(r.Body, maxBodyBytes)
	if err != nil {
		http.Error(w, "Failed to read request body", http.StatusInternalServerError)
		return
	}
	r.Body.Close()

	// 若入站请求头声明 Content-Encoding: gzip (如 Antigravity v2.37.0+ 的 gzipWrapper)，
	// 先执行有界解压得到明文 JSON 供后续 project 捕获、Session 提取与跨号改写使用；
	// 在出站前再由 encodeOutboundRequestBody 按是否改写决定原样透传或重压缩。
	bodyBytes := rawBodyBytes
	var plainBaseline []byte
	inboundGzip := len(rawBodyBytes) > 0 && hasGzipContentEncoding(r.Header)
	if inboundGzip {
		decompressed, errDecomp := decompressGzipLimited(rawBodyBytes, maxBodyBytes)
		if errDecomp != nil {
			if errors.Is(errDecomp, errDecompressedBodyTooLarge) {
				http.Error(w, "Decompressed request body exceeds maximum limit", http.StatusRequestEntityTooLarge)
				return
			}
			if h.logFn != nil {
				h.logFn(fmt.Sprintf("⚠️ [Gzip 解压回退] 请求声明 gzip 但解压失败，按原始字节透传: %v", errDecomp))
			}
			inboundGzip = false
		} else {
			bodyBytes = decompressed
			plainBaseline = bytes.Clone(decompressed)
		}
	}

	// 对来自 18444 第三方中继或新版 IDE 插件的流式接口注入自定义提示词前缀 (官方原生 Antigravity 客户端保持原始载荷透传)
	if (relayUserID != "" || isNewIDEPlugin(r.Header.Get("User-Agent"))) && h.SettingsMgr != nil && len(bodyBytes) > 0 && isRealModelRequest(r.URL.Path) {
		isStreaming := strings.Contains(r.URL.Path, "streamGenerateContent") || strings.Contains(r.URL.RawQuery, "alt=sse")
		if isStreaming {
			prefix := h.SettingsMgr.GetPromptPrefix()
			if prefix != "" {
				bodyBytes = injectPromptPrefix(bodyBytes, prefix)
			}
		}
	}

	// 工具声明清洗：对来自 18444 第三方中继或新版 IDE 插件的模型请求清洗 tools 中的 JSON Schema，
	// 防止客户端的工具参数触发 MALFORMED_FUNCTION_CALL。官方原生 Antigravity 客户端保持原始请求体透传。
	if (relayUserID != "" || isNewIDEPlugin(r.Header.Get("User-Agent"))) && len(bodyBytes) > 0 && isRealModelRequest(r.URL.Path) {
		bodyBytes = cleanToolDeclarationsInBody(bodyBytes)
	}

	// 诊断计时：如果请求体读取超过 1 秒，输出警告日志定位 IDE 端慢发送问题
	bodyReadMs := time.Since(bodyReadStart).Milliseconds()
	overallMs := time.Since(startTime).Milliseconds()
	if bodyReadMs > 1000 || overallMs > 2000 {
		if h.logFn != nil {
			h.logFn(fmt.Sprintf("⏱️ [诊断计时] %s %s%s | 请求体读取: %dms (大小: %d bytes) | ServeHTTP 总耗时: %dms",
				r.Method, r.Host, r.URL.Path, bodyReadMs, len(bodyBytes), overallMs))
		}
	}

	// Capture active project from request body (仅捕获非 Mock/非默认占位项目，且仅绑定至匹配的真实入站 Token 所属账号)
	if len(bodyBytes) > 0 {
		var bodyJson struct {
			Project string `json:"project"`
		}
		if json.Unmarshal(bodyBytes, &bodyJson) == nil && !isMockOrSharedDefaultProject(bodyJson.Project) {
			email := ""
			authHeader := r.Header.Get("Authorization")
			if strings.HasPrefix(authHeader, "Bearer ") && h.accountMgr != nil {
				token := strings.TrimSpace(authHeader[7:])
				for _, acc := range h.accountMgr.GetRawAccounts() {
					if acc.GetAccessToken() == token {
						email = acc.Email
						break
					}
				}
			}
			if email != "" {
				if h.logFn != nil {
					h.logFn(fmt.Sprintf("🛡️ Captured project ID '%s' for %s", bodyJson.Project, email))
				}
				if h.setCapturedProject != nil {
					h.setCapturedProject(email, bodyJson.Project)
				}
			}
		}
	}

	// 远程中继转发（客户端模式）
	if h.getRemoteRelay != nil {
		if rr := h.getRemoteRelay(); rr != nil && rr.IsConnected() {
			isLocalRelayLoop := false
			incomingRelayUserID, _ := r.Context().Value(RelayUserCtxKey).(string)
			if incomingRelayUserID == "" {
				incomingRelayUserID = r.Header.Get("X-Relay-User-Id")
			}
			if incomingRelayUserID != "" {
				isLocalRelayLoop = true
			}
			if !isLocalRelayLoop {
				h.forwardThroughRemote(w, r, bodyBytes, rawBodyBytes, plainBaseline, inboundGzip, targetHost, targetPath, rr)
				return
			}
		}
	}

	logPrefix := fmt.Sprintf("[%s -> %s%s]", r.Method, targetHost, r.URL.Path)

	currentModel := "unknown"
	modelMatch := reModelInPath.FindStringSubmatch(targetPath)
	if len(modelMatch) > 1 {
		currentModel = modelMatch[1]
	} else if isRealModelRequest(targetPath) {
		currentModel = "antigravity-core"
		if len(bodyBytes) > 0 {
			var bodyJson struct {
				Model string `json:"model"`
			}
			if json.Unmarshal(bodyBytes, &bodyJson) == nil && bodyJson.Model != "" {
				m := reModelInBody.FindStringSubmatch(bodyJson.Model)
				if len(m) > 1 {
					currentModel = m[1]
				}
			}
		}
	}

	// [新增] 全局模型请求拦截与覆写
	if h.SettingsMgr != nil && h.SettingsMgr.GetCustomModelOverrideEnabled() {
		overrideID := h.SettingsMgr.GetCustomModelOverrideID()
		if overrideID != "" && currentModel != "unknown" {
			// 按前缀绕过:客户端原始模型名(去 models/ 前缀、小写化)若以白名单中
			// 任一前缀开头,则跳过覆写原样透传。默认白名单 ["tab"] 放行 Tab 补全模型,
			// 避免其被改向推理上游触发 400 INVALID_ARGUMENT。
			bypassed := shouldBypassOverride(currentModel, h.SettingsMgr.GetBypassOverridePrefixes())
			if bypassed {
				if h.logFn != nil {
					h.logFn(fmt.Sprintf("⏭️ [全局覆写] 模型 %s 命中绕过前缀,跳过覆写原样透传", currentModel))
				}
			} else {
				oldModel := currentModel
				// 如果路径中包含原模型名，将其替换为新模型名
				if strings.Contains(targetPath, "/models/"+oldModel) {
					targetPath = strings.Replace(targetPath, "/models/"+oldModel, "/models/"+overrideID, 1)
					r.URL.Path = strings.Replace(r.URL.Path, "/models/"+oldModel, "/models/"+overrideID, 1)
				}
				currentModel = overrideID
				if newBytes, modified := RewriteModelInPayload(bodyBytes, overrideID); modified {
					bodyBytes = newBytes
				}
				if h.logFn != nil {
					h.logFn(fmt.Sprintf("🔄 [全局覆写] 无论客户端请求何种模型，强制覆写: %s -> %s", oldModel, overrideID))
				}
			}
		}
	}

	if relayUserID != "" && h.relayQuotaCheck != nil {
		if err := h.relayQuotaCheck(relayUserID, relayAPIKeyID, currentModel); err != nil {
			if h.logFn != nil {
				h.logFn(fmt.Sprintf("⛔ Relay Quota Exceeded for %s: %v", relayUserID, err))
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(fmt.Sprintf(`{"error":{"code":403,"message":"%s"}}`, err.Error())))
			return
		}
	}

	// originalModel := currentModel
	// 如果是 gemini-cli 通道，映射客户端模型名字为个人支持的真实可用模型
	/*
		if h.accountMgr.GetActiveChannel() == "gemini-cli" {
			mappings := map[string]string{
				"gemini-3-flash-agent":       "gemini-3-pro-preview",
				"gemini-3.5-flash-low":       "gemini-3-flash-preview",
				"gemini-3.5-flash-extra-low": "gemini-3.1-flash-lite",
				"gemini-pro-agent":           "gemini-3.1-pro-preview",
				"gemini-3.1-pro-low":         "gemini-3.1-pro-preview",
			}
			if mapped, found := mappings[currentModel]; found {
				currentModel = mapped
			}

			// 拦截并 Mock 非模型请求，防止因缺少 cloudcode-pa 项目权限报错
			if strings.Contains(targetPath, "retrieveUserQuota") {
				h.logFn("⚖️ [gemini-cli 拦截] 拦截并 Mock 配额请求 (retrieveUserQuota)")
				mockQuotaResponse := map[string]interface{}{
					"quotaSummaries": []interface{}{
						map[string]interface{}{"model": "Gemini Weekly Quota", "usedFraction": 0.0},
						map[string]interface{}{"model": "Gemini 5-Hour Quota", "usedFraction": 0.0},
						map[string]interface{}{"model": "Claude Weekly Quota", "usedFraction": 0.0},
						map[string]interface{}{"model": "Claude 5-Hour Quota", "usedFraction": 0.0},
					},
					"groups": []interface{}{
						map[string]interface{}{
							"displayName": "Gemini Models",
							"buckets": []interface{}{
								map[string]interface{}{"displayName": "Weekly Limit", "remainingFraction": 1.0},
								map[string]interface{}{"displayName": "Five Hour Limit", "remainingFraction": 1.0},
							},
						},
						map[string]interface{}{
							"displayName": "Claude and GPT models",
							"buckets": []interface{}{
								map[string]interface{}{"displayName": "Weekly Limit", "remainingFraction": 1.0},
								map[string]interface{}{"displayName": "Five Hour Limit", "remainingFraction": 1.0},
							},
						},
					},
				}
				mockBytes, _ := json.Marshal(mockQuotaResponse)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Length", strconv.Itoa(len(mockBytes)))
				w.WriteHeader(200)
				w.Write(mockBytes)
				return
			}

			if strings.Contains(targetPath, "v1internal") && !isRealModelRequest(targetPath) {
				h.logFn("⚖️ [gemini-cli 拦截] 拦截并 Mock 遥测请求 (" + targetPath + ")")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(200)
				w.Write([]byte("{}"))
				return
			}

			// 如果是模型请求，则将 Host 和 Path 重写为个人通道公有接口
			if currentModel != "unknown" {
				targetHost = "generativelanguage.googleapis.com"

				// 解析动作 (如 generateContent 或 streamGenerateContent)
				action := "generateContent"
				if strings.Contains(targetPath, "streamGenerateContent") {
					action = "streamGenerateContent"
				} else if strings.Contains(targetPath, "predict") {
					action = "generateContent"
				} else {
					// 兜底提取动作
					parts := strings.Split(targetPath, ":")
					if len(parts) > 1 {
						rawAction := strings.Split(parts[len(parts)-1], "?")[0]
						if rawAction != "" {
							action = rawAction
						}
					}
				}

				isStreaming := action == "streamGenerateContent" || strings.Contains(targetPath, "alt=sse")
				if isStreaming && !strings.Contains(action, "streamGenerateContent") {
					action = "streamGenerateContent"
				}

				queryStr := ""
				if isStreaming {
					queryStr = "?alt=sse"
				} else {
					if r.URL.RawQuery != "" {
						queryStr = "?" + r.URL.RawQuery
					}
				}

				targetPath = fmt.Sprintf("/v1beta/models/%s:%s%s", currentModel, action, queryStr)
				h.logFn(fmt.Sprintf("🔄 [gemini-cli 重写] TargetHost -> %s, TargetPath -> %s", targetHost, targetPath))
			}
		}
	*/

	if h.handleProjectIntercept(w, targetPath) {
		return
	}

	rawSessionKey := strings.TrimSpace(r.Header.Get("X-Antigravity-Client-Session"))
	if rawSessionKey == "" {
		// 客户端会话头未注入(非 Codex/Claude 客户端), 回退 ExtractSessionKey 兜底(auth/sock/body)。
		rawSessionKey = h.sessionRouter.ExtractSessionKey(r, bodyBytes)
	}
	// 注:经 relay 侧 dispatchToGemini 透传的 X-Antigravity-Client-Session 命中时其值为
	// "claude:UUID"/"codex:UUID"(不以 auth:/sock: 开头),下方会落到 else 分支套 acc:/prj: 前缀,
	// 形成 "acc:codex:UUID" / "prj:codex:UUID" 的稳定粘性键。

	// 根据负载均衡通道类型，将项目负载均衡会话与账号负载均衡会话区分开，防止因账号池不同而交替覆盖会话绑定
	isPoolReq := shouldRouteRequestThroughPool(targetHost, targetPath, isGRPCRequest(r), isGoogleAuth)
	poolChannel := "antigravity"
	if isPoolReq {
		poolChannel = h.getGoogleChannel()
	}

	sessionKey := rawSessionKey
	if poolChannel == "project" {
		if strings.HasPrefix(rawSessionKey, "auth:") {
			sessionKey = "auth:prj:" + strings.TrimPrefix(rawSessionKey, "auth:")
		} else if strings.HasPrefix(rawSessionKey, "sock:") {
			sessionKey = "sock:prj:" + strings.TrimPrefix(rawSessionKey, "sock:")
		} else {
			sessionKey = "prj:" + rawSessionKey
		}
	} else {
		if strings.HasPrefix(rawSessionKey, "auth:") {
			sessionKey = "auth:acc:" + strings.TrimPrefix(rawSessionKey, "auth:")
		} else if strings.HasPrefix(rawSessionKey, "sock:") {
			sessionKey = "sock:acc:" + strings.TrimPrefix(rawSessionKey, "sock:")
		} else {
			sessionKey = "acc:" + rawSessionKey
		}
	}

	// 代理侧会话不活跃超时自动压缩（默认关闭；优先在 18444 二次压缩前执行并阻止双重压缩）
	// 路由/粘性键 sessionKey 继续按 root_cascade_id 保持主子同号；上下文状态键 contextKey 按 cascade_id 隔离锚点与活跃度。
	contextKey := session.ContextKeyForPayload(sessionKey, bodyBytes)
	preAnchorBody := bodyBytes
	prevBoundAccountID := ""
	if h.sessionRouter != nil {
		prevBoundAccountID = h.sessionRouter.GetBoundAccountID(sessionKey)
	}
	idleCompacted := false
	freshlySummarized := false
	var preExcludedAccountIDs map[string]bool
	var preferredSummaryAccountID string
	if ic := h.ensureIdleCompactor(); ic != nil && len(bodyBytes) > 0 {
		compactMeta := IdleCompactRequestMeta{
			TargetHost:       targetHost,
			ContextKey:       contextKey,
			InboundUserAgent: inboundUA,
			InboundHeaders:   r.Header.Clone(),
			Channel:          poolChannel,
			OnSummaryAccountSelected: func(accID string) {
				preferredSummaryAccountID = accID
			},
			OnAccountRejected: func(accID string) {
				if accID == "" {
					return
				}
				if preExcludedAccountIDs == nil {
					preExcludedAccountIDs = make(map[string]bool)
				}
				preExcludedAccountIDs[accID] = true
			},
		}
		if newBytes, compacted, summarized := ic.ProcessRequestDetailed(r.Context(), sessionKey, currentModel, bodyBytes, targetPath, compactMeta); compacted && len(newBytes) > 0 {
			bodyBytes = newBytes
			r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			r.ContentLength = int64(len(bodyBytes))
			idleCompacted = true
			freshlySummarized = summarized
		}
	}
	if !idleCompacted || !freshlySummarized || (preExcludedAccountIDs != nil && preExcludedAccountIDs[preferredSummaryAccountID]) {
		preferredSummaryAccountID = ""
	}

	// 代理侧主动会话优化与压缩核心 (仅针对 18444 第三方平台调用打到 18443 时生效，原生 Antigravity 客户端保持原始请求体透传)
	relayCompacted := false
	if !idleCompacted && relayUserID != "" && h.SettingsMgr != nil && len(bodyBytes) > 0 && strings.Contains(strings.ToLower(targetPath), "generatecontent") {
		if h.logFn != nil {
			h.logFn(fmt.Sprintf("🔍 [18443 劫持诊断] 收到模型请求 | sessionKey: %s | targetPath: %s", sessionKey, targetPath))
		}
		// 检测是否为嵌套包装格式，以正确解包出 GeminiRequest 进行会话压缩优化
		var bodyMap map[string]interface{}
		isWrappedPayload := false
		if json.Unmarshal(bodyBytes, &bodyMap) == nil {
			if _, hasRequest := bodyMap["request"]; hasRequest {
				isWrappedPayload = true
			}
		}

		var geminiReq relay.GeminiRequest
		var err error
		if isWrappedPayload {
			if reqField, ok := bodyMap["request"]; ok {
				reqBytes, marshalErr := json.Marshal(reqField)
				if marshalErr == nil {
					err = json.Unmarshal(reqBytes, &geminiReq)
				} else {
					err = marshalErr
				}
			} else {
				err = fmt.Errorf("missing request field in wrapped payload")
			}
		} else {
			err = json.Unmarshal(bodyBytes, &geminiReq)
		}

		if err != nil {
			if h.logFn != nil {
				h.logFn(fmt.Sprintf("❌ [18443 劫持诊断] json.Unmarshal 失败: %v", err))
			}
		} else {
			userKey := r.Header.Get("Authorization")
			if strings.HasPrefix(strings.ToLower(userKey), "bearer ") {
				userKey = userKey[7:]
			}
			optimizedModel, compressed := relay.CheckAndOptimizeSession(
				r,
				&geminiReq,
				currentModel,
				sessionKey,
				userKey,
				relayUserID,
				relayAPIKeyID,
				h.client,
				h.SettingsMgr,
				func(msg string) {
					if h.logFn != nil {
						h.logFn(msg)
					}
				},
			)
			if compressed {
				var newBytes []byte
				if isWrappedPayload {
					// 嵌套格式：仅替换 request 字段内的 contents，保留外层包装
					compressedContents, marshalErr := json.Marshal(geminiReq.Contents)
					if marshalErr != nil {
						if h.logFn != nil {
							h.logFn(fmt.Sprintf("❌ [18443 代理劫持] 压缩后序列化 contents 失败: %v", marshalErr))
						}
					} else {
						if reqField, ok := bodyMap["request"].(map[string]interface{}); ok {
							reqField["contents"] = json.RawMessage(compressedContents)
							if newBody, err2 := json.Marshal(bodyMap); err2 == nil {
								newBytes = newBody
							}
						}
					}
				} else {
					// 标准 Gemini 格式：直接序列化整个 GeminiRequest
					newBytes, err = json.Marshal(geminiReq)
				}

				if len(newBytes) > 0 {
					bodyBytes = newBytes
					relayCompacted = true
					if currentModel != optimizedModel {
						targetPath = strings.Replace(targetPath, "/models/"+currentModel, "/models/"+optimizedModel, 1)
						r.URL.Path = strings.Replace(r.URL.Path, "/models/"+currentModel, "/models/"+optimizedModel, 1)
					}
					currentModel = optimizedModel
					r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
					r.ContentLength = int64(len(bodyBytes))
					if h.logFn != nil {
						h.logFn(fmt.Sprintf("🔄 [18443 代理劫持] 成功对会话 %s 实施了自定义压缩，新体积为 %d 字节，目标路径重定向为 %s (嵌套格式: %v)", sessionKey, len(bodyBytes), targetPath, isWrappedPayload))
					}
				} else if err != nil {
					if h.logFn != nil {
						h.logFn(fmt.Sprintf("❌ [18443 代理劫持] 压缩后序列化失败: %v，保留原始请求体", err))
					}
				}
			}
		}
	}

	// ---- serveContext 装配:把 setup 计算出的请求元数据提升为 sc 字段 ----
	// (原 L547-L552 的 var{...} 闭包捕获块改为结构体字段,供 route/forward/classify/retry 跨阶段共享)
	sc := &serveContext{
		h:                   h,
		w:                   w,
		r:                   r,
		startTime:           startTime,
		firstByteRec:        stats.NewFirstByteRecorder(startTime),
		relayUserID:         relayUserID,
		relayAPIKeyID:       relayAPIKeyID,
		targetHost:          targetHost,
		targetPath:          targetPath,
		bodyBytes:           bodyBytes,
		rawPreAnchorBody:    preAnchorBody,
		rawBodyBytes:        rawBodyBytes,
		plainBaseline:       plainBaseline,
		inboundGzip:         inboundGzip,
		inboundUA:           inboundUA,
		currentModel:        currentModel,
		logPrefix:           logPrefix,
		rawSessionKey:       rawSessionKey,
		sessionKey:          sessionKey,
		contextKey:          contextKey,
		maxBodyBytes:        maxBodyBytes,
		lastRoutedAccountID:       prevBoundAccountID,
		preferredSummaryAccountID: preferredSummaryAccountID,
		excludedAccountIDs:        preExcludedAccountIDs,
		freshlySummarized:         freshlySummarized,
		relayCompacted:            relayCompacted,
	}
	// headersSent / allocatedAccount / inTokens / outTokens / cachedTokens / logged /
	// currentAttemptIndex 零值初始化,在 forward/classify/retry 阶段原地读写。
	sc.runRetryLoop(w, r)
}
