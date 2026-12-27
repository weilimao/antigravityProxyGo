package session

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
)

// antigravity_extract.go: 基于 Antigravity 桌面端 (language_server.exe v2.34.0) 协议逆向实现的
// 稳定基键与会话指纹提取引擎。
//
// 核心协议事实（对应 codeassistclient 包）：
//  1. Authorization: Bearer ya29.... 为 ~1 小时自动刷新的 Google OAuth Access Token，
//     不可作为粘性会话基键前缀，否则每次刷新都会导致同一对话被判为新会话而中途切号；
//  2. request.sessionId 经 getSessionID("") 计算 FNV-1a 64-bit 恒为 "-3750763034362895579"，
//     属于全局静态遥测常量，必须过滤忽略；
//  3. 主对话请求在 request.labels 中携带 root_cascade_id / cascade_id / trajectory_id，
//     同时 computeRequestID 存在 3 种官方格式分支：
//       - 5 段: <type>/<cascade_id>/<ts_ms>/<trajectory_id>/<step>
//       - 4 段: <type>/<ts_ms>/<trajectory_id>/<step>
//       - 2 段: <type>/<uuid.NewRandom()>（每次随机单次 ID，绝不可作为会话后缀）
//  4. 伴生/辅助 requestType（agent_monitoring / checkpoint / context_check / web_search /
//     tab / autocomplete 等）载荷中不携带任何 cascade_id，应统一归并至无后缀 baseKey 触发伴生收敛。

// companionRequestTypes 覆盖 language_server.exe (codeassistclient.map.init.0 / map.init.1)
// 中全部无 cascade 上下文的伴生/辅助请求类型，并兼容历史自定义名称。
var companionRequestTypes = map[string]bool{
	"agent_monitoring":        true,
	"checkpoint":              true,
	"context_check":           true,
	"generate_commit_message": true,
	"web_search":              true,
	"autocomplete":            true,
	"tab":                     true,
	"tab_jump":                true,
	"command_generate":        true,
	"command_edit":            true,
	"command_plan":            true,
	"command_terminal":        true,
	"agent_code_tracker":      true,
	"command_adjudicator":     true,
	"terminal_classifier":     true,
}

var (
	reStructuredReqID = regexp.MustCompile(`"requestId"\s*:\s*"([^"]+)"`)
)

// v1InternalSessionMeta 仅反序列化 v1internal 请求体中的轻量级会话元数据字段，
// 避免在正文中误匹配用户聊天文本或代码片段里出现的 "requestType" / "cascade_id" 字面量。
type v1InternalSessionMeta struct {
	RequestType    string `json:"requestType"`
	RequestID      string `json:"requestId"`
	ConversationID string `json:"conversationId"`
	SessionID      any    `json:"sessionId"`
	Request        *struct {
		Labels struct {
			RootCascadeID   string `json:"root_cascade_id"`
			ParentCascadeID string `json:"parent_cascade_id"`
			CascadeID       string `json:"cascade_id"`
			TrajectoryID    string `json:"trajectory_id"`
		} `json:"labels"`
		SessionID      any    `json:"sessionId"`
		ConversationID string `json:"conversationId"`
	} `json:"request"`
}

// isGoogleOAuthAccessToken 判定 Authorization 头是否为 Google 短期 OAuth2 Access Token (ya29.)。
func isGoogleOAuthAccessToken(authHeader string) bool {
	trimmed := strings.TrimSpace(authHeader)
	if len(trimmed) < 12 || !strings.EqualFold(trimmed[:7], "Bearer ") {
		return false
	}
	token := strings.TrimSpace(trimmed[7:])
	return strings.HasPrefix(token, "ya29.")
}

// isAntigravityClientRequest 判断入站请求是否属于应使用稳定 ag 基键的 Antigravity 原生客户端流量：
//  1. 携带 Google 短期 OAuth Access Token（Bearer ya29.），刷新周期约 1 小时，绝不能对 Token 做哈希；
//  2. 免登录模式下的 Antigravity / CodeAssist 客户端（UA 命中且未携带其他长期 API Key 凭证）。
//
// 注意：携带非 ya29. 静态 Bearer Token 或 X-Api-Key 的多客户端/中继请求返回 false，
// 保持原有 auth:<sha256[:16]> 多凭证隔离契约零回归。
func isAntigravityClientRequest(req *http.Request) bool {
	if req == nil {
		return false
	}
	authHeader := req.Header.Get("Authorization")
	if isGoogleOAuthAccessToken(authHeader) {
		return true
	}
	// 免登录原生客户端：无长期 Authorization/API Key，但 UA 为 Antigravity / CodeAssist
	hasStaticBearer := len(strings.TrimSpace(authHeader)) > 10 && strings.EqualFold(strings.TrimSpace(authHeader)[:7], "Bearer ")
	if hasStaticBearer || firstNonShortCredential(req) != "" {
		return false
	}
	ua := strings.ToLower(strings.TrimSpace(req.Header.Get("User-Agent")))
	return strings.Contains(ua, "antigravity") || strings.Contains(ua, "codeassist")
}

// antigravityBaseKey 为 Antigravity 原生客户端构造不随 OAuth Token 刷新而漂移的稳定基键：
//   - 本机环回（127.0.0.1 / ::1 / localhost / 空）："ag"（加上通道前缀后形如 acc:ag:176976a4）
//   - 远端非环回来源："ag@<safeHost>"（IPv6 冒号替换为下划线，避免干扰 ":" 分段解析）
func antigravityBaseKey(req *http.Request) string {
	if req == nil {
		return "ag"
	}
	remoteAddr := strings.TrimSpace(req.RemoteAddr)
	if remoteAddr == "" {
		return "ag"
	}
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" || host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost") {
		return "ag"
	}
	safeHost := strings.ReplaceAll(host, ":", "_")
	return "ag@" + safeHost
}

// isCompanionBaseKey 判定基键是否为 Antigravity 稳定伴生基键（acc:ag / prj:ag / ag 及带 @host 变体）。
// 该类基键在无活跃主对话时仅做临时负载均衡路由，绝不写入 sessionMap 防止反向占号。
// 第三方无会话头 SDK 的 auth:acc:<hash> / sock:acc:<ip> 返回 false，保持原有粘性落盘契约。
func isCompanionBaseKey(baseKey string) bool {
	return baseKey == "ag" ||
		baseKey == "acc:ag" ||
		baseKey == "prj:ag" ||
		strings.HasPrefix(baseKey, "ag@") ||
		strings.HasPrefix(baseKey, "acc:ag@") ||
		strings.HasPrefix(baseKey, "prj:ag@")
}

// isCompanionRequestTypeName 判定给定 requestType 是否属于官方无上下文伴生/辅助请求。
func isCompanionRequestTypeName(reqType string) bool {
	if reqType == "" {
		return false
	}
	return companionRequestTypes[strings.ToLower(strings.TrimSpace(reqType))]
}

// parseAntigravityRequestID 严格按 codeassistclient.computeRequestID 的 3 种官方格式分支解析 requestId：
//   - 分支 1（5 段）: <type>/<cascade_id>/<ts_ms>/<trajectory_id>/<step> → 提取 cascade_id
//   - 分支 2（4 段）: <type>/<ts_ms>/<trajectory_id>/<step>              → 跳过纯数字时间戳，提取 trajectory_id
//   - 历史 3 段兼容 : agent/<conv_id>/req-1                              → 提取 conv_id
//   - 分支 3（2 段）: <type>/<uuid.NewRandom()>                          → 单次随机 ID，忽略不提取
//
// 返回值 (suffix, isCompanion)：当 prefix 本身属于伴生类型时 isCompanion=true。
func parseAntigravityRequestID(requestID string) (string, bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(requestID), `\`, "/")
	if norm == "" {
		return "", false
	}
	parts := strings.Split(norm, "/")
	if len(parts) < 2 {
		return "", false
	}
	reqPrefix := strings.ToLower(strings.TrimSpace(parts[0]))
	if isCompanionRequestTypeName(reqPrefix) {
		return "", true
	}

	// 官方 computeRequestID 分支 3: 2 段 "<type>/<uuid.NewRandom()>" 为单次随机请求 ID，不提取
	if len(parts) == 2 {
		return "", false
	}

	// 官方 computeRequestID 分支 2: 4 段 "<type>/<ts_ms>/<trajectory_id>/<step>"
	if len(parts) >= 4 && isNumericID(parts[1]) && parts[2] != "" && !isNumericID(parts[2]) {
		return formatSessionSuffix(parts[2]), false
	}

	// 官方 computeRequestID 分支 1（5 段）与历史 3 段格式 "<type>/<cascade_id>/..."
	if parts[1] != "" && !isNumericID(parts[1]) {
		return formatSessionSuffix(parts[1]), false
	}
	return "", false
}

// anyToIDString 安全提取 JSON 中可能是 string / float64 / int64 的 sessionId 字段值。
func anyToIDString(v any) string {
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case float64:
		return fmt.Sprintf("%.0f", val)
	case int64:
		return fmt.Sprintf("%d", val)
	default:
		return ""
	}
}

// extractStructuredSessionSuffix 优先通过 JSON 顶层/request.labels 结构化解析提取稳定会话后缀，
// 彻底杜绝用户对话文本或代码片段中的字面量污染；仅在非结构化或缺失显式 ID 时回退 brain 路径正则。
//
// 返回 (suffix, handled)：
//   - handled == true && suffix == "" 表示明确命中伴生/无上下文请求（调用方应直接返回 baseKey）；
//   - handled == true && suffix != "" 表示已提取出权威会话后缀；
//   - handled == false 表示请求体不是合法 JSON，交由调用方走历史正则兜底。
func extractStructuredSessionSuffix(reqBody []byte, bodyStr string) (string, bool) {
	var meta v1InternalSessionMeta
	if err := json.Unmarshal(reqBody, &meta); err != nil {
		return "", false
	}

	// 0. 官方伴生/辅助 requestType 直接短路，返回空后缀触发伴生收敛
	if isCompanionRequestTypeName(meta.RequestType) {
		return "", true
	}

	// 1. 最权威来源：官方 request.labels (root_cascade_id > cascade_id > trajectory_id)
	//    子 Agent (root_cascade_id != cascade_id) 默认归并到 root_cascade_id 保持同任务同账号。
	if meta.Request != nil {
		for _, candidate := range []string{
			meta.Request.Labels.RootCascadeID,
			meta.Request.Labels.CascadeID,
			meta.Request.Labels.TrajectoryID,
		} {
			cand := strings.TrimSpace(candidate)
			if cand != "" && !isNumericID(cand) {
				return formatSessionSuffix(cand), true
			}
		}
	}

	// 2. 次权威来源：官方 computeRequestID 三分支解析
	if meta.RequestID != "" {
		if suffix, isComp := parseAntigravityRequestID(meta.RequestID); isComp {
			return "", true
		} else if suffix != "" {
			return suffix, true
		}
	}

	// 3. 显式 conversationId（顶层或 request 内层）
	if conv := strings.TrimSpace(meta.ConversationID); conv != "" && !isNumericID(conv) {
		return formatSessionSuffix(conv), true
	}
	if meta.Request != nil {
		if conv := strings.TrimSpace(meta.Request.ConversationID); conv != "" && !isNumericID(conv) {
			return formatSessionSuffix(conv), true
		}
	}

	// 4. 工作区 brain / artifacts 路径中的会话 UUID 兜底
	if matchBrain := reBrainPath.FindStringSubmatch(bodyStr); len(matchBrain) > 1 && !isNumericID(matchBrain[1]) {
		return formatSessionSuffix(matchBrain[1]), true
	}

	// 5. 非纯数字的显式 sessionId（过滤官方静态常量 "-3750763034362895579" 等纯数字遥测值）
	for _, rawSID := range []any{meta.SessionID, func() any {
		if meta.Request != nil {
			return meta.Request.SessionID
		}
		return nil
	}()} {
		if sid := anyToIDString(rawSID); sid != "" && !isNumericID(sid) {
			return formatSessionSuffix(sid), true
		}
	}

	return "", true
}

// IsCompanionRequestPayload 判断给定 JSON 请求体是否属于官方无上下文伴生/辅助请求
// （如 agent_monitoring / checkpoint / context_check / web_search / tab / autocomplete 等）。
// 供上层代理复用权威伴生类型名单，禁止伴生请求触发上下文压缩或污染会话活跃度记录。
func IsCompanionRequestPayload(reqBody []byte) bool {
	if len(reqBody) == 0 {
		return false
	}
	var meta v1InternalSessionMeta
	if err := json.Unmarshal(reqBody, &meta); err != nil {
		return false
	}
	if isCompanionRequestTypeName(meta.RequestType) {
		return true
	}
	if meta.RequestID != "" {
		if _, isComp := parseAntigravityRequestID(meta.RequestID); isComp {
			return true
		}
	}
	return false
}

// HasSubSessionSuffix 判断 sessionKey 是否带有明确的子会话后缀（排除无后缀伴生裸键）。
func HasSubSessionSuffix(sessionKey string) bool {
	if strings.TrimSpace(sessionKey) == "" {
		return false
	}
	_, subSuffix := parseBaseSessionKey(sessionKey)
	return subSuffix != ""
}

// ContextKeyForPayload 在保持路由/粘性键 routingSessionKey（按 root_cascade_id 归并保持主子同号）不变的前提下，
// 为 Antigravity 子代理（含嵌套子孙代理）派生独立的上下文状态键（<routingSessionKey>:sub:<cascade8>），
// 防止子代理误删主对话压缩锚点或污染主对话 ActivityTracker 活跃度与上下文 Token 记录。
// 主对话、伴生请求及非 Antigravity 流量均原样返回 routingSessionKey。
func ContextKeyForPayload(routingSessionKey string, reqBody []byte) string {
	trimmedKey := strings.TrimSpace(routingSessionKey)
	if trimmedKey == "" || len(reqBody) == 0 || !HasSubSessionSuffix(trimmedKey) {
		return trimmedKey
	}
	var meta v1InternalSessionMeta
	if err := json.Unmarshal(reqBody, &meta); err != nil {
		return trimmedKey
	}
	if isCompanionRequestTypeName(meta.RequestType) {
		return trimmedKey
	}
	if meta.RequestID != "" {
		if _, isComp := parseAntigravityRequestID(meta.RequestID); isComp {
			return trimmedKey
		}
	}
	if meta.Request == nil {
		return trimmedKey
	}
	cascadeID := strings.TrimSpace(meta.Request.Labels.CascadeID)
	if cascadeID == "" || isNumericID(cascadeID) {
		return trimmedKey
	}
	ancestorID := strings.TrimSpace(meta.Request.Labels.RootCascadeID)
	if ancestorID == "" || isNumericID(ancestorID) {
		ancestorID = strings.TrimSpace(meta.Request.Labels.ParentCascadeID)
	}
	if ancestorID == "" || isNumericID(ancestorID) || strings.EqualFold(ancestorID, cascadeID) {
		return trimmedKey
	}
	return trimmedKey + ":sub:" + formatSessionSuffix(cascadeID)
}
