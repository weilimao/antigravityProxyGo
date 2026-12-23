package proxy

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

// aicode_guard.go: aicode.googleapis.com (HTTP/2 gRPC + Gateway JSON/SSE) 防泄漏护栏与追踪头隔离。
// 职责：
//  1. 识别 application/grpc 二进制流与 HTTP JSON/SSE 请求；
//  2. 拦截 Shadow / 遥测类接口（如 UserSettings 影子调用、TelemetryService、RecordMetrics），阻断跨号泄漏；
//  3. 在免登录占位态（!isGoogleAuth）下，对 AICode 非模型外围请求执行本地 Mock 或标准 gRPC 终止帧，
//     严禁非法占位 Token 直穿 aicode.googleapis.com；
//  4. 对 HTTP JSON/SSE 推理请求接入标准号池路由，并在切号或免登代发时轮换 X-Aicode-* 追踪头。

const (
	aiCodeAccountTrackHeader         = "X-Aicode-Account-Track"
	aiCodeRemoteControlSessionHeader = "X-Aicode-Remote-Control-Session-Id"
)

var (
	aiCodeTrackingHeaders = []string{
		"X-Aicode-Request-Id",
		"X-Aicode-Prompt-Id",
		"X-Aicode-Trajectory-Id",
		"X-Aicode-Conversation-Id",
	}
	commonTelemetryActions = []string{
		"recordcodeassistmetrics",
		"recordmetrics",
		"reportmetrics",
		"recordclientevent",
		"recordtrajectoryanalytics",
		"recordsmartchoicesfeedback",
		"logevent",
		"uploadperformanceprofile",
		"reportevent",
		"reportagentsurfacelatency",
		"reportcapsuleevent",
		"reportcapsuleheartbeat",
		"registerinteraction",
		"reportconversationfocus",
		"reportenvironmentsidecars",
		"reportagentremotesessionpresence",
	}
)

// hasCommonTelemetryAction 判断小写化路径是否命中跨通道共享的客户端遥测/反馈上报接口。
func hasCommonTelemetryAction(lowerPath string) bool {
	for _, action := range commonTelemetryActions {
		if strings.Contains(lowerPath, action) {
			return true
		}
	}
	return false
}

// isGRPCRequest 判断入站 HTTP 请求是否为 gRPC / gRPC-Web 协议请求。
func isGRPCRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	return isGRPCHeaders(r.Header)
}

func isGRPCHeaders(h http.Header) bool {
	if h == nil {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(h.Get("Content-Type")))
	return strings.HasPrefix(ct, "application/grpc")
}

// isAICodeTelemetryOrShadowPath 判定 AICode 路径是否属于遥测埋点或 UserSettings 影子评估接口。
func isAICodeTelemetryOrShadowPath(targetPath string) bool {
	p := strings.ToLower(targetPath)
	if hasCommonTelemetryAction(p) {
		return true
	}
	for _, extra := range []string{
		"sendtelemetry",
		"telemetryservice",
		"/v1/usersettingsservice",
		"setusersettings",
		"updateusersettings",
		"setuseraccountsettings",
		"setclisettings",
		"updateportableusersettings",
		"setcodeassistglobalusersetting",
	} {
		if strings.Contains(p, extra) {
			return true
		}
	}
	return false
}

// isAICodeInferencePath 判定 AICode 路径是否属于模型推理 / 内容生成接口。
func isAICodeInferencePath(targetPath string) bool {
	p := strings.ToLower(targetPath)
	return strings.Contains(p, "generatecontent") ||
		strings.Contains(p, "streamgeneratecontent") ||
		strings.Contains(p, "generatechat") ||
		strings.Contains(p, "generatecode") ||
		strings.Contains(p, "generatetext") ||
		strings.Contains(p, "tabchat") ||
		strings.Contains(p, "aicode_content") ||
		isPredictActionPath(p)
}

// isPredictActionPath 仅匹配末尾 RPC/REST 动作名中的 predict（排除 PredictionService/prediction 等资源或服务前缀）。
func isPredictActionPath(lowerPath string) bool {
	pathOnly := lowerPath
	if qIdx := strings.IndexByte(pathOnly, '?'); qIdx >= 0 {
		pathOnly = pathOnly[:qIdx]
	}
	sepIdx := strings.LastIndexAny(pathOnly, "/:")
	action := pathOnly
	if sepIdx >= 0 && sepIdx+1 < len(pathOnly) {
		action = pathOnly[sepIdx+1:]
	}
	return strings.Contains(action, "predict") && !strings.Contains(action, "prediction")
}

// shouldRouteAICodeThroughPool 判断 aicode.googleapis.com 请求是否走号池选号与切号重试。
// 第一阶段策略：HTTP JSON/SSE 模型推理请求走号池；二进制 application/grpc 保持单号 HTTP/2 连接隔离透传，
// 避免在无完整 Protobuf Schema 的情况下误伤或遗漏二进制内嵌 project/sessionId 改写。
func shouldRouteAICodeThroughPool(targetHost, targetPath string, isGRPC bool) bool {
	if !isAICodeHost(targetHost) || isGRPC {
		return false
	}
	return isAICodeInferencePath(targetPath)
}

// shouldRouteRequestThroughPool 统一判断本次请求是否接入号池选号与切号重试循环。
func shouldRouteRequestThroughPool(targetHost, targetPath string, isGRPC, isGoogleAuth bool) bool {
	if isAICodeHost(targetHost) {
		return shouldRouteAICodeThroughPool(targetHost, targetPath, isGRPC)
	}
	return shouldRouteV1InternalThroughPool(targetPath, targetHost, isGoogleAuth)
}

// handleAICodeGuard 在 ServeHTTP 进入上游前拦截 AICode 域名上的高风险遥测、影子请求与免登占位请求。
func (h *ProxyHandler) handleAICodeGuard(w http.ResponseWriter, r *http.Request, targetHost, targetPath string, isGoogleAuth bool) bool {
	if !isAICodeHost(targetHost) {
		return false
	}

	isGRPC := isGRPCRequest(r)

	// 1. 遥测与 Shadow UserSettings 请求一律在本地静默消化，防止跨号污染与指标泄漏
	if isAICodeTelemetryOrShadowPath(targetPath) {
		if h != nil && h.logFn != nil {
			h.logFn(fmt.Sprintf("🛡️ [AICode 防护] 本地静默拦截遥测/影子配置请求 (%s, grpc=%v)", targetPath, isGRPC))
		}
		if isGRPC {
			writeGRPCStatusResponse(w, "0", "")
		} else {
			writeJSONBytes(w, http.StatusOK, []byte(`{}`))
		}
		return true
	}

	// 2. 免登录占位态（!isGoogleAuth）下的非推理外围请求，禁止将无效占位 Token 发往 aicode.googleapis.com
	if !isGoogleAuth && !isAICodeInferencePath(targetPath) {
		if h != nil && h.logFn != nil {
			h.logFn(fmt.Sprintf("🛡️ [AICode 防护] 本地拦截免登录占位外围请求 (%s, grpc=%v)", targetPath, isGRPC))
		}
		if isGRPC {
			// 返回标准 gRPC UNAUTHENTICATED (16)，促使客户端回退主通道而非触发 live TOS_VIOLATION 观测
			writeGRPCStatusResponse(w, "16", "guest mode blocked on aicode grpc endpoint")
			return true
		}

		p := strings.ToLower(targetPath)
		switch {
		case strings.Contains(p, "fetchuserinfo"):
			writeJSONBytes(w, http.StatusOK, buildMockUserInfoResponse())
		case strings.Contains(p, "listexperiments"):
			writeJSONBytes(w, http.StatusOK, buildMockExperimentsResponse())
		case strings.Contains(p, "getuserquotasummary"):
			summaryJSON := buildRetrieveUserQuotaMockResponse("/v1internal:retrieveUserQuotaSummary", true)
			mockQuota := make([]byte, 0, len(summaryJSON)+16)
			mockQuota = append(mockQuota, `{"summary":`...)
			mockQuota = append(mockQuota, summaryJSON...)
			mockQuota = append(mockQuota, '}')
			writeJSONBytes(w, http.StatusOK, mockQuota)
		case strings.Contains(p, "quota_status") || strings.Contains(p, "fetchquotastatus") || strings.Contains(p, "retrieveuserquota"):
			mockQuota := []byte(`{"groups":[{"displayName":"Gemini Models","buckets":[{"displayName":"Five Hour Limit","remainingFraction":1.0}]}]}`)
			writeJSONBytes(w, http.StatusOK, mockQuota)
		default:
			writeJSONBytes(w, http.StatusOK, []byte(`{}`))
		}
		return true
	}

	return false
}

// rotateAICodeTracingHeaders 当发往上游的请求经由号池路由时，
// 隔离跨账号追踪标识与轨道头：
//  1. 针对客户端携带的 UUID 类 X-Aicode-* 头（含 X-Aicode-Conversation-Id），在切号重试或免登代发时重新派生 UUID；
//  2. 针对轨道枚举头 X-Aicode-Account-Track（"consumer"/"business"），绝不覆写为 UUID，而是按轨道一致性规则安全剥离；
//  3. 针对远程控制会话头 X-Aicode-Remote-Control-Session-Id，在切号重试或免登代发时直接剥离，避免跨号关联或伪造无效会话 ID。
func rotateAICodeTracingHeaders(headers http.Header, attemptIndex int, hasPoolAccount bool, isGoogleAuth bool) {
	if headers == nil || !hasPoolAccount {
		return
	}
	sanitizeAICodeAccountTrackHeader(headers, attemptIndex, hasPoolAccount, isGoogleAuth)
	if attemptIndex == 0 && isGoogleAuth {
		return
	}
	deleteHeaderCaseInsensitive(headers, aiCodeRemoteControlSessionHeader)
	for _, hName := range aiCodeTrackingHeaders {
		if hasHeaderCaseInsensitive(headers, hName) {
			deleteHeaderCaseInsensitive(headers, hName)
			headers.Set(hName, uuid.NewString())
		}
	}
}

// sanitizeAICodeAccountTrackHeader 隔离并校验 X-Aicode-Account-Track：
//  1. 免登代发 (!isGoogleAuth) 或切号重试 (attemptIndex > 0) 时剥离该头，切断跨账号轨道残留；
//  2. 首轮已登录态 (attemptIndex == 0 && isGoogleAuth) 时，若携带非 "consumer" 轨道（如企业版 "business"），
//     同样剥离以避免企业轨道头与消费级池账号 Token 错配；"consumer" 则无损保留。
func sanitizeAICodeAccountTrackHeader(headers http.Header, attemptIndex int, hasPoolAccount bool, isGoogleAuth bool) {
	if headers == nil || !hasPoolAccount {
		return
	}
	val, exists := getHeaderCaseInsensitive(headers, aiCodeAccountTrackHeader)
	if !exists {
		return
	}
	if !isGoogleAuth || attemptIndex > 0 || !strings.EqualFold(strings.TrimSpace(val), "consumer") {
		deleteHeaderCaseInsensitive(headers, aiCodeAccountTrackHeader)
	}
}

func getHeaderCaseInsensitive(headers http.Header, name string) (string, bool) {
	for k, vals := range headers {
		if strings.EqualFold(k, name) && len(vals) > 0 {
			return vals[0], true
		}
	}
	return "", false
}

func deleteHeaderCaseInsensitive(headers http.Header, name string) {
	for k := range headers {
		if strings.EqualFold(k, name) {
			delete(headers, k)
		}
	}
}

func hasHeaderCaseInsensitive(headers http.Header, name string) bool {
	if headers.Get(name) != "" {
		return true
	}
	_, ok := getHeaderCaseInsensitive(headers, name)
	return ok
}

func writeJSONBytes(w http.ResponseWriter, status int, payload []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func writeGRPCStatusResponse(w http.ResponseWriter, grpcStatus, grpcMsg string) {
	w.Header().Set("Content-Type", "application/grpc")
	w.Header().Add("Trailer", "Grpc-Status")
	if grpcMsg != "" {
		w.Header().Add("Trailer", "Grpc-Message")
	}
	w.WriteHeader(http.StatusOK)
	w.Header().Set("Grpc-Status", grpcStatus)
	if grpcMsg != "" {
		w.Header().Set("Grpc-Message", grpcMsg)
	}
}
