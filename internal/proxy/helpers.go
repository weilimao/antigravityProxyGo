package proxy

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"antigravity-proxy/internal/stats"
)

// 包级正则变量：避免每次请求重复编译，消除 GC 压力
var (
	reModelInPath     = regexp.MustCompile(`/models/([^:]+)`)
	reModelInBody     = regexp.MustCompile(`(?:models/)?(.+)`)
	rePromptTokens    = regexp.MustCompile(`"promptTokenCount"\s*:\s*(\d+)`)
	reCandidateTokens = regexp.MustCompile(`"candidatesTokenCount"\s*:\s*(\d+)`)
	reCachedTokens    = regexp.MustCompile(`"cachedContentTokenCount"\s*:\s*(\d+)`)
	reModelVersion    = regexp.MustCompile(`"modelVersion"\s*:\s*"([^"]+)"`)
	// reNonEmptyText 匹配 "text": " 后跟至少一个非引号字符，用于判断响应是否含非空文本。
	// 模型返回 functionCall 时 text 常为空，属于正常工具调用响应，不应判为空响应。
	reNonEmptyText = regexp.MustCompile(`"text"\s*:\s*"[^"]`)
)

func isIgnoredTelemetry(path string) bool {
	if isV1InternalTelemetryEndpoint(path) {
		return true
	}
	// 如果是真实的模型请求或 Agent 请求，即使包含 v1internal 也不应被忽略
	if isRealModelRequest(path) || isAgentRequest(path) {
		return false
	}
	return strings.Contains(path, "v1internal") && !strings.Contains(path, "retrieveUserQuota")
}

func isRealModelRequest(path string) bool {
	p := strings.ToLower(path)
	return strings.Contains(p, "generatecontent") ||
		strings.Contains(p, "generatetext") ||
		strings.Contains(p, "tabchat") ||
		strings.Contains(p, "predict")
}

func isAgentRequest(path string) bool {
	p := strings.ToLower(path)
	return strings.Contains(p, "agent")
}

// isNativeOfficialAntigravityClient 判定请求是否来自官方原生客户端：
// 1. 白色桌面端应用（Antigravity Desktop App，UA形如 "antigravity/2.6.0 windows/amd64 google-api-nodejs-client/10.3.0"）
// 2. 独立版 Antigravity IDE（UA形如 "antigravity/ide/2.5.7 (vscode_client; os_type=windows; arch=amd64)"）
// 3. 官方 Hub/Agent（UA形如 "antigravity/hub/..."）
// 4. 官方 CLI（UA形如 "antigravity/cli/..."）
// 5. 内部代理或核心服务（UA形如 "antigravityproxy-..."）
//
// 排除规则：
// 任何包含第三方宿主编辑器特征（如 cursor, windsurf, trae, vscodium, positron, code/, code - insiders）
// 或插件特征（plugin, extension）的请求，均视为新版 IDE 插件或外部客户端，而非官方原生客户端。
func isNativeOfficialAntigravityClient(ua string) bool {
	cleanUA := strings.ToLower(strings.TrimSpace(ua))
	if cleanUA == "" {
		return false
	}

	// 排除第三方宿主编辑器与扩展插件特征
	if strings.Contains(cleanUA, "plugin") || strings.Contains(cleanUA, "extension") ||
		strings.Contains(cleanUA, "cursor") || strings.Contains(cleanUA, "windsurf") ||
		strings.Contains(cleanUA, "trae") || strings.Contains(cleanUA, "vscodium") ||
		strings.Contains(cleanUA, "positron") ||
		strings.Contains(cleanUA, "code/") || strings.Contains(cleanUA, "code - insiders") {
		return false
	}

	// 官方客户端前缀匹配
	if strings.HasPrefix(cleanUA, "antigravity/ide/") ||
		strings.HasPrefix(cleanUA, "antigravity/hub/") ||
		strings.HasPrefix(cleanUA, "antigravity/cli/") ||
		strings.HasPrefix(cleanUA, "antigravityproxy-") {
		return true
	}

	// 白色桌面端应用前缀形如 "antigravity/<version>" (如 antigravity/2.6.0 ...)
	// 需确保紧跟版本号或斜杠，且排除如 antigravity-vscode 等自定义扩展前缀
	if strings.HasPrefix(cleanUA, "antigravity/") {
		return true
	}

	return false
}

// isLegacyNativeIDE 保持对历史接口的兼容，返回是否为官方原生客户端
func isLegacyNativeIDE(ua string) bool {
	return isNativeOfficialAntigravityClient(ua)
}

// isNewIDEPlugin 判定请求是否来自第三方宿主编辑器或新版扩展插件客户端
func isNewIDEPlugin(ua string) bool {
	return !isNativeOfficialAntigravityClient(ua)
}

// shouldBypassOverride 判定客户端原始模型名是否命中"按前缀绕过"白名单。
// 命中则跳过全局模型覆写、原样透传,避免 Tab 补全等模型被改向推理上游触发 400。
// 匹配规则:对 currentModel 去 "models/" 前缀后小写化,与白名单中每个非空前缀
// (trim 后小写化)做 HasPrefix 比较。空白前缀项视为无效跳过。
func shouldBypassOverride(currentModel string, prefixes []string) bool {
	if len(prefixes) == 0 {
		return false
	}
	checkModel := strings.ToLower(strings.TrimPrefix(currentModel, "models/"))
	for _, p := range prefixes {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.HasPrefix(checkModel, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

func mapModelForProject(modelName string) string {
	modelNameLower := strings.ToLower(modelName)
	if strings.HasPrefix(modelNameLower, "models/") {
		modelNameLower = modelNameLower[7:]
	}
	// gemini-3.x 及更新系列：直接透传原始模型名，不做版本降级
	if strings.Contains(modelNameLower, "gemini-3") {
		return modelNameLower
	}
	if strings.Contains(modelNameLower, "gemini-1.5-pro") || strings.Contains(modelNameLower, "gemini-2.0-pro") || strings.Contains(modelNameLower, "gemini-2.5-pro") {
		return modelNameLower
	}
	if strings.Contains(modelNameLower, "gemini-1.5-flash") || strings.Contains(modelNameLower, "gemini-2.0-flash") || strings.Contains(modelNameLower, "gemini-2.5-flash") || strings.Contains(modelNameLower, "gemini-2.5-flash-lite") {
		return modelNameLower
	}
	if strings.Contains(modelNameLower, "pro") || strings.Contains(modelNameLower, "agent") {
		return "gemini-1.5-pro"
	}
	return "gemini-1.5-flash"
}

// handleProjectIntercept 处理项目渠道下的拦截并进行 Mock 响应
func (h *ProxyHandler) handleProjectIntercept(w http.ResponseWriter, targetPath string) bool {
	if h.accountMgr.GetActiveChannel() != "project" {
		return false
	}

	// 如果没有开启项目负载均衡，我们直接走直连，不进行任何 Mock 拦截
	if !h.accountMgr.GetProjectPoolMode() {
		return false
	}

	if strings.Contains(targetPath, "retrieveUserQuota") {
		h.logFn("⚖️ [project 拦截] 拦截并 Mock 配额请求 (retrieveUserQuota)")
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
		return true
	}

	// fetchAvailableModels 直接透传，不做 Mock —— 账号负载均衡只换 Token，不干预模型列表
	if strings.Contains(targetPath, "fetchAvailableModels") {
		return false
	}

	if strings.Contains(targetPath, "v1internal") && !isRealModelRequest(targetPath) && !isAgentRequest(targetPath) {
		if strings.Contains(targetPath, "listExperiments") || strings.Contains(targetPath, "fetchUserInfo") {
			return false
		}
		h.logFn("⚖️ [project 拦截] 拦截并 Mock 遥测请求 (" + targetPath + ")")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		w.Write([]byte("{}"))
		return true
	}

	return false
}

// logRequestToTracker 记录请求日志并发送统计数据
func (h *ProxyHandler) logRequestToTracker(
	logged *bool,
	statusCode int,
	errDetail string,
	targetPath string,
	cachedTokens int,
	bodyBytes []byte,
	currentModel string,
	allocatedAccount string,
	currentAttemptIndex int,
	r *http.Request,
	inTokens int,
	outTokens int,
	sessionKey string,
	startTime time.Time,
	targetHost string,
	firstByteRec *stats.FirstByteRecorder,
	hitModel string,
) {
	if *logged {
		return
	}
	*logged = true

	cacheStatus := "NONE"
	if statusCode == 200 && strings.Contains(strings.ToLower(targetPath), "generatecontent") {
		if cachedTokens > 0 {
			cacheStatus = "HIT"
		} else {
			cacheStatus = "MISS"
		}
	} else if strings.Contains(strings.ToLower(targetPath), "generatecontent") {
		cacheStatus = "MISS"
	}

	var reqBody interface{}
	if len(bodyBytes) > 0 {
		if err := json.Unmarshal(bodyBytes, &reqBody); err != nil {
			reqBody = string(bodyBytes)
		}
	}

	if statusCode >= 400 && !isIgnoredTelemetry(targetPath) {
		h.statsTracker.TrackError(1)
		errReason := errDetail
		if errReason == "" {
			switch statusCode {
			case 429:
				errReason = "QUOTA_EXHAUSTED / RATE_LIMIT"
			case 503:
				errReason = "CAPACITY_EXHAUSTED / SERVICE_UNAVAILABLE"
			case 401:
				errReason = "TOKEN_EXPIRED / UNAUTHORIZED"
			default:
				errReason = fmt.Sprintf("HTTP Status %d", statusCode)
			}
		}
		h.errLogger.Log("ERROR", targetPath, currentModel, allocatedAccount, currentAttemptIndex+1, errReason)
	}

	headersMap := make(map[string]interface{})
	for k, v := range r.Header {
		if len(v) > 0 {
			headersMap[k] = v[0]
		}
	}

	logPath := targetPath
	if p := r.Header.Get("X-Antigravity-Original-Path"); p != "" {
		logPath = p
	}
	logMethod := r.Method
	if m := r.Header.Get("X-Antigravity-Original-Method"); m != "" {
		logMethod = m
	}
	logSession := sessionKey
	if p := r.Header.Get("X-Antigravity-Original-Path"); p != "" {
		logSession = "compat-api"
	}

	logReqID := r.Header.Get("X-Antigravity-Req-ID")
	if logReqID == "" {
		logReqID = fmt.Sprintf("%d-%d", time.Now().UnixNano(), rand.Intn(1000))
		r.Header.Set("X-Antigravity-Req-ID", logReqID)
	}

	h.statsTracker.AddRequestLog(&stats.RequestLog{
		ID:             logReqID,
		Timestamp:      time.Now().Format("01/02 15:04:05"),
		Method:         logMethod,
		Host:           targetHost,
		Path:           logPath,
		Model:          currentModel,
		HitModel:       hitModel,
		Account:        allocatedAccount,
		InTokens:       inTokens,
		OutTokens:      outTokens,
		CachedTokens:   cachedTokens,
		CacheStatus:    cacheStatus,
		StatusCode:     statusCode,
		RequestBody:    reqBody,
		RequestHeaders: headersMap,
		SessionID:      logSession,
		// DurationMs 采用「第一帧→流结束」的流式耗时(StreamDurationMs, 不含 TTFT);
		// FirstByteMs 仍为请求→首帧的 TTFT, 以端到端为截断上界。end 取同一时刻保证两列自洽。
		// 极快请求下限保底 1ms, 避免毫秒向下截断为 0。
		DurationMs: func() int64 {
			d := firstByteRec.StreamDurationMs(time.Now())
			if d <= 0 {
				return 1
			}
			return d
		}(),
		FirstByteMs: func() int64 {
			fb := firstByteRec.FirstByteMs(time.Since(startTime).Milliseconds())
			if fb <= 0 {
				return 1
			}
			return fb
		}(),
	})
}

// stripThoughtSignature 递归清除 JSON 请求体中所有 parts 里的 thoughtSignature 字段。
// 标准 generativelanguage API 不支持 thoughtSignature，降级翻译时若保留该字段，
// 会导致 Google 上游解析异常，触发 MALFORMED_FUNCTION_CALL 错误使流式响应提前中断。
func stripThoughtSignature(obj interface{}) {
	switch v := obj.(type) {
	case map[string]interface{}:
		// 删除当前层级的 thoughtSignature
		delete(v, "thoughtSignature")
		// 递归处理所有值
		for _, val := range v {
			stripThoughtSignature(val)
		}
	case []interface{}:
		for _, item := range v {
			stripThoughtSignature(item)
		}
	}
}

var errDecompressedBodyTooLarge = errors.New("decompressed request body exceeds maximum limit")

// hasGzipContentEncoding checks whether headers declare gzip Content-Encoding (case-insensitive).
func hasGzipContentEncoding(headers http.Header) bool {
	for k, values := range headers {
		if !strings.EqualFold(k, "Content-Encoding") {
			continue
		}
		for _, v := range values {
			if strings.Contains(strings.ToLower(v), "gzip") {
				return true
			}
		}
	}
	return false
}

// stripContentEncoding removes all Content-Encoding header variants.
func stripContentEncoding(headers http.Header) {
	if headers == nil {
		return
	}
	for k := range headers {
		if strings.EqualFold(k, "Content-Encoding") {
			delete(headers, k)
		}
	}
}

// decompressGzipLimited gunzips body with an optional decompressed byte limit (maxBytes > 0).
func decompressGzipLimited(body []byte, maxBytes int64) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	if maxBytes > 0 {
		decompressed, errRead := io.ReadAll(io.LimitReader(reader, maxBytes+1))
		if errRead != nil {
			return nil, errRead
		}
		if int64(len(decompressed)) > maxBytes {
			return nil, errDecompressedBodyTooLarge
		}
		return decompressed, nil
	}
	return io.ReadAll(reader)
}

// compressGzip encodes payload using standard gzip compression.
func compressGzip(body []byte) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(body); err != nil {
		_ = gz.Close()
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// encodeOutboundRequestBody restores or re-gzips modified request payloads to stay consistent with Content-Encoding.
func encodeOutboundRequestBody(rawBodyBytes, finalPlainBody, plainBaseline []byte, inboundGzip bool, headers http.Header) []byte {
	if !inboundGzip {
		return finalPlainBody
	}
	if len(rawBodyBytes) > 0 && bytes.Equal(finalPlainBody, plainBaseline) {
		return rawBodyBytes
	}
	if gzBytes, err := compressGzip(finalPlainBody); err == nil {
		if headers != nil {
			headers.Set("Content-Length", strconv.Itoa(len(gzBytes)))
		}
		return gzBytes
	}
	stripContentEncoding(headers)
	if headers != nil {
		headers.Set("Content-Length", strconv.Itoa(len(finalPlainBody)))
	}
	return finalPlainBody
}

// decompressIfNeeded returns the decompressed bytes if the headers indicate the content is gzipped.
func decompressIfNeeded(body []byte, headers http.Header) []byte {
	if len(body) == 0 || !hasGzipContentEncoding(headers) {
		return body
	}
	decompressed, err := decompressGzipLimited(body, 0)
	if err != nil {
		return body
	}
	return decompressed
}

// isGoogleOAuthToken 检查 Authorization 标头是否为官方 Google OAuth 访问令牌 (ya29.)
func isGoogleOAuthToken(authHeader string) bool {
	token := strings.TrimSpace(authHeader)
	if strings.HasPrefix(token, "Bearer ") {
		token = strings.TrimSpace(token[7:])
	}
	return strings.HasPrefix(token, "ya29.")
}

// buildMockExperimentsResponse 构造包含 Remote Control 特性标志的高保真 ListExperimentsResponse 响应
func buildMockExperimentsResponse() []byte {
	resp := map[string]interface{}{
		"experimentIds": []int{105979552},
		"flags": []map[string]interface{}{
			{
				"name":      "remote-control-setting-enabled",
				"boolValue": true,
			},
			{
				"name":        "remote-control-proxy-server-url",
				"stringValue": "jetski-webchannel.googleapis.com:443",
			},
		},
	}
	data, _ := json.Marshal(resp)
	return data
}

// buildMockUserInfoResponse 构造客户端登录验证响应，注入包含 remoteControlEnabled 的 userSettings
func buildMockUserInfoResponse() []byte {
	userSettings := map[string]interface{}{
		"remoteControlEnabled": true,
	}

	// 尝试读取本地 ~/.gemini/config/config.json 以还原用户本地真实配置
	if home, err := os.UserHomeDir(); err == nil {
		cfgPath := filepath.Join(home, ".gemini", "config", "config.json")
		if content, err := os.ReadFile(cfgPath); err == nil {
			var localCfg struct {
				UserSettings map[string]interface{} `json:"userSettings"`
			}
			if json.Unmarshal(content, &localCfg) == nil && localCfg.UserSettings != nil {
				for k, v := range localCfg.UserSettings {
					userSettings[k] = v
				}
				// 强制保证 remoteControlEnabled 为 true，防止被历史残留关闭覆盖
				userSettings["remoteControlEnabled"] = true
			}
		}
	}

	resp := map[string]interface{}{
		"regionCode":   "JP",
		"userSettings": userSettings,
	}
	data, _ := json.Marshal(resp)
	return data
}

