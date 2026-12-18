package proxy

import (
	"antigravity-proxy/internal/account"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// quota_unlock_guard.go: 客户端已登录账号配额归零时的代理层响应解锁与兜底护栏。
//
// 背景：Antigravity v2.38.0+ 前端（agy_hub_web_bundle）与服务端在本地强校验当前登录账号的
// quotaInfo.remainingFraction；一旦归零且 resetTime 尚未到来，前端发送框立即置灰锁定，
// 导致推理请求根本无法发往代理号池。
// 本模块在不篡改客户端入站身份（保留 loadCodeAssist / fetchAvailableModels 客户端原生 Token）的前提下：
//  1. 严格以「远程中继在线」或「本地号池开启且存在可用账号」为前提门控（直连模式零干预）；
//  2. 在响应层将仍可由号池兜底的模型/配额桶 remainingFraction 解锁为 1.0；
//  3. 当客户端本号连 fetchAvailableModels 自身也被 401/403/429 拒绝时，由后台健康池号代查 200 兜底。

func isFetchAvailableModelsPath(targetPath string) bool {
	return strings.Contains(strings.ToLower(targetPath), "fetchavailablemodels")
}

func isRetrieveUserQuotaPath(targetPath string) bool {
	return strings.Contains(strings.ToLower(targetPath), "retrieveuserquota")
}

func isRetrieveUserQuotaSummaryPath(targetPath string) bool {
	return strings.Contains(strings.ToLower(targetPath), "retrieveuserquotasummary")
}

func isAICodeQuotaStatusPath(targetHost, targetPath string) bool {
	if !isAICodeHost(targetHost) {
		return false
	}
	p := strings.ToLower(targetPath)
	return strings.Contains(p, "quota_status") ||
		strings.Contains(p, "fetchquotastatus") ||
		strings.Contains(p, "getuserquotasummary")
}

func isQuotaUnlockTargetPath(targetHost, targetPath string) bool {
	return isFetchAvailableModelsPath(targetPath) ||
		isRetrieveUserQuotaPath(targetPath) ||
		isAICodeQuotaStatusPath(targetHost, targetPath)
}

// isRemoteRelayActive 检查代理是否处于已连接的远程中继模式。
func (h *ProxyHandler) isRemoteRelayActive() bool {
	if h == nil || h.getRemoteRelay == nil {
		return false
	}
	rr := h.getRemoteRelay()
	return rr != nil && rr.IsConnected()
}

// canUnlockClientQuota 判断当前是否具备由后台号池（或远程中继）兜底 modelID 的能力。
// 直连模式或全池无可用账号时返回 false，严禁虚报可用额度。
func (h *ProxyHandler) canUnlockClientQuota(modelID string) bool {
	if h == nil {
		return false
	}
	if h.isRemoteRelayActive() {
		return true
	}
	if h.accountMgr == nil || !h.accountMgr.IsPoolModeForActiveChannel() {
		return false
	}
	channel := h.getGoogleChannel()
	if strings.TrimSpace(modelID) != "" {
		return hasHealthyPoolAccount(h.accountMgr.GetAvailableAccountsForChannel(channel, modelID))
	}
	// modelID 为空（配额汇总接口等全局校验）：只要任一主流模型家族存在健康可用账号即解锁。
	for _, probe := range []string{"gemini-3.5-flash", "claude-opus-4-5", "gemini-4-argon-medium"} {
		if hasHealthyPoolAccount(h.accountMgr.GetAvailableAccountsForChannel(channel, probe)) {
			return true
		}
	}
	return false
}

func hasHealthyPoolAccount(candidates []*account.Account) bool {
	for _, acc := range candidates {
		if acc != nil && !acc.NoQuota {
			return true
		}
	}
	return false
}

// pickHealthyPoolAccountForModelsFetch 为 fetchAvailableModels 失败兜底挑选 1 个健康池账号。
func (h *ProxyHandler) pickHealthyPoolAccountForModelsFetch() *account.Account {
	if h == nil || h.accountMgr == nil || !h.accountMgr.IsPoolModeForActiveChannel() {
		return nil
	}
	channel := h.getGoogleChannel()
	for _, probe := range []string{"gemini-3.5-flash", "claude-opus-4-5", "gemini-4-argon-medium"} {
		candidates := h.accountMgr.GetAvailableAccountsForChannel(channel, probe)
		for _, acc := range candidates {
			if acc != nil && !acc.NoQuota && strings.TrimSpace(acc.GetAccessToken()) != "" {
				return acc
			}
		}
	}
	return nil
}

// unlockQuotaResponseIfNeeded 对 200 OK 的模型列表与配额汇总响应执行号池可用性感知解锁。
// 返回更新后的 (body, headers, changed)。未命中或无需改写时零分配原样返回。
func (h *ProxyHandler) unlockQuotaResponseIfNeeded(targetHost, targetPath string, status int, headers map[string][]string, body []byte) ([]byte, map[string][]string, bool) {
	if h == nil || status != http.StatusOK || len(body) == 0 {
		return body, headers, false
	}
	if !isQuotaUnlockTargetPath(targetHost, targetPath) {
		return body, headers, false
	}
	if !h.canUnlockClientQuota("") {
		return body, headers, false
	}

	plain := decompressIfNeeded(body, http.Header(headers))
	var payload map[string]interface{}
	if err := json.Unmarshal(plain, &payload); err != nil || payload == nil {
		return body, headers, false
	}

	unlocked := 0
	if isFetchAvailableModelsPath(targetPath) {
		unlocked += h.unlockAvailableModelsMap(payload)
	}
	if isRetrieveUserQuotaPath(targetPath) || isAICodeQuotaStatusPath(targetHost, targetPath) {
		unlocked += unlockQuotaBucketsPayload(payload)
	}
	if unlocked == 0 {
		return body, headers, false
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return body, headers, false
	}

	newHeaders := cloneHeaderMap(headers)
	stripContentEncoding(http.Header(newHeaders))
	newHeaders["Content-Type"] = []string{"application/json"}
	newHeaders["Content-Length"] = []string{strconv.Itoa(len(encoded))}

	if h.logFn != nil {
		h.logFn(fmt.Sprintf("🔓 [号池配额解锁] 检测到客户端当前账号部分模型/配额桶归零，已依据后台号池可用状态解锁 (%s, 解锁项: %d)", targetPath, unlocked))
	}
	return encoded, newHeaders, true
}

func (h *ProxyHandler) unlockAvailableModelsMap(payload map[string]interface{}) int {
	modelsMap, ok := payload["models"].(map[string]interface{})
	if !ok || len(modelsMap) == 0 {
		return 0
	}
	unlocked := 0
	for modelID, rawModel := range modelsMap {
		modelObj, ok := rawModel.(map[string]interface{})
		if !ok {
			continue
		}
		qi, ok := modelObj["quotaInfo"].(map[string]interface{})
		if !ok {
			continue
		}
		rem, hasRem := parseJSONFloatValue(qi["remainingFraction"])
		_, hasReset := qi["resetTime"]
		// proto3 JSON 序列化会省略默认零值 remainingFraction，仅保留 resetTime；两种形式均会触发前端 pTb 锁定。
		if (hasRem && rem > 0) || (!hasRem && !hasReset) {
			continue
		}
		if !h.canUnlockClientQuota(modelID) {
			continue
		}
		qi["remainingFraction"] = 1.0
		unlocked++
	}
	return unlocked
}

func unlockQuotaBucketsPayload(payload map[string]interface{}) int {
	unlocked := 0
	if buckets, ok := payload["buckets"].([]interface{}); ok {
		unlocked += unlockBucketSlice(buckets)
	}
	if groups, ok := payload["groups"].([]interface{}); ok {
		for _, g := range groups {
			gMap, ok := g.(map[string]interface{})
			if !ok {
				continue
			}
			if buckets, ok := gMap["buckets"].([]interface{}); ok {
				unlocked += unlockBucketSlice(buckets)
			}
		}
	}
	if summaries, ok := payload["quotaSummaries"].([]interface{}); ok {
		for _, s := range summaries {
			sMap, ok := s.(map[string]interface{})
			if !ok {
				continue
			}
			if used, hasUsed := parseJSONFloatValue(sMap["usedFraction"]); hasUsed && used >= 0.999 {
				sMap["usedFraction"] = 0.0
				unlocked++
			}
		}
	}
	if summaryObj, ok := payload["summary"].(map[string]interface{}); ok {
		unlocked += unlockQuotaBucketsPayload(summaryObj)
	}
	return unlocked
}

func unlockBucketSlice(buckets []interface{}) int {
	unlocked := 0
	for _, b := range buckets {
		bMap, ok := b.(map[string]interface{})
		if !ok {
			continue
		}
		rem, hasRem := parseJSONFloatValue(bMap["remainingFraction"])
		_, hasReset := bMap["resetTime"]
		disabled, _ := bMap["disabled"].(bool)
		if (hasRem && rem > 0) || (!hasRem && !hasReset && !disabled) {
			continue
		}
		bMap["remainingFraction"] = 1.0
		if disabled {
			delete(bMap, "disabled")
		}
		unlocked++
	}
	return unlocked
}

// buildRetrieveUserQuotaMockResponse 构造 retrieveUserQuota / retrieveUserQuotaSummary 的 200 Mock JSON。
// unlocked=true 时输出 remainingFraction=1.0（usedFraction=0.0），供号池/中继兜底解锁客户端；
// unlocked=false 时输出 remainingFraction=0.0（usedFraction=1.0），供直连模式防止 IDE 无限重试 429。
func buildRetrieveUserQuotaMockResponse(targetPath string, unlocked bool) []byte {
	remFrac := 0.0
	usedFrac := 1.0
	if unlocked {
		remFrac = 1.0
		usedFrac = 0.0
	}
	resp := map[string]interface{}{
		"quotaSummaries": []interface{}{
			map[string]interface{}{"model": "Gemini Weekly Quota", "usedFraction": usedFrac},
			map[string]interface{}{"model": "Gemini 5-Hour Quota", "usedFraction": usedFrac},
			map[string]interface{}{"model": "Claude Weekly Quota", "usedFraction": usedFrac},
			map[string]interface{}{"model": "Claude 5-Hour Quota", "usedFraction": usedFrac},
		},
		"groups": []interface{}{
			map[string]interface{}{
				"displayName": "Gemini Models",
				"buckets": []interface{}{
					map[string]interface{}{"displayName": "Weekly Limit", "remainingFraction": remFrac},
					map[string]interface{}{"displayName": "Five Hour Limit", "remainingFraction": remFrac},
				},
			},
			map[string]interface{}{
				"displayName": "Claude and GPT models",
				"buckets": []interface{}{
					map[string]interface{}{"displayName": "Weekly Limit", "remainingFraction": remFrac},
					map[string]interface{}{"displayName": "Five Hour Limit", "remainingFraction": remFrac},
				},
			},
		},
	}
	if isRetrieveUserQuotaSummaryPath(targetPath) {
		resp["buckets"] = []interface{}{}
		resp["modelAvailabilities"] = map[string]interface{}{}
		resp["bankedResets"] = []interface{}{}
	}
	data, _ := json.Marshal(resp)
	return data
}

// tryFallbackFetchAvailableModelsFromPool 当已登录客户端自身 Token 请求 fetchAvailableModels 遭遇 401/403/429 时，
// 若后台号池存在健康可用账号，则借用 1 个健康池账号代发 1 次 fetchAvailableModels 並解锁返回 200，
// 避免桌面端陷入 "Error Loading Models" / "No Models Available" 无法选模型。
func (sc *serveContext) tryFallbackFetchAvailableModelsFromPool(ro *routeOutcome) (int, map[string][]string, []byte, bool) {
	if sc == nil || sc.h == nil || ro == nil {
		return 0, nil, nil, false
	}
	poolAcc := sc.h.pickHealthyPoolAccountForModelsFetch()
	if poolAcc == nil {
		return 0, nil, nil, false
	}

	sc.h.accountMgr.AcquireAccount(poolAcc.ID)
	defer sc.h.accountMgr.ReleaseAccount(poolAcc.ID)

	fbHeaders := http.Header{}
	for k, vals := range ro.customHeaders {
		fbHeaders[k] = vals
	}
	fbHeaders.Set("Authorization", "Bearer "+poolAcc.GetAccessToken())
	fbHeaders.Del("Content-Length")
	fbHeaders.Del("Host")

	fbBody := sc.bodyBytes
	if len(fbBody) > 0 && strings.Contains(strings.ToLower(fbHeaders.Get("Content-Type")), "json") {
		var parsed struct {
			Project string `json:"project"`
		}
		_ = json.Unmarshal(fbBody, &parsed)
		targetProj := sc.resolvePoolAccountProject(poolAcc, parsed.Project)
		if targetProj != "" && targetProj != parsed.Project {
			if replaced, ok := replaceTopLevelJSONString(fbBody, "project", targetProj); ok {
				fbBody = replaced
			}
		}
	}
	fbBody = encodeOutboundRequestBody(sc.rawBodyBytes, fbBody, sc.plainBaseline, sc.inboundGzip, fbHeaders)

	timeoutSec := 30
	if sc.h.getRequestTimeout != nil {
		if v := sc.h.getRequestTimeout(); v > 0 && v < timeoutSec {
			timeoutSec = v
		}
	}
	ctx, cancel := context.WithTimeout(sc.r.Context(), time.Duration(timeoutSec)*time.Second)
	defer cancel()

	targetURL := "https://" + ro.targetHost + ro.targetPath
	req, err := http.NewRequestWithContext(ctx, sc.r.Method, targetURL, bytes.NewReader(fbBody))
	if err != nil {
		return 0, nil, nil, false
	}
	req.Header = fbHeaders

	fbRoute := &routeOutcome{
		poolAccount:   poolAcc,
		targetHost:    ro.targetHost,
		targetPath:    ro.targetPath,
		customHeaders: fbHeaders,
		useHTTP2:      ro.useHTTP2,
	}
	resp, err := sc.h.clientForAttempt(fbRoute).Do(req)
	if err != nil {
		return 0, nil, nil, false
	}
	defer resp.Body.Close()

	respBody, errRead := io.ReadAll(io.LimitReader(resp.Body, sc.maxBodyBytes))
	if errRead != nil || resp.StatusCode != http.StatusOK {
		return 0, nil, nil, false
	}

	if sc.h.logFn != nil {
		sc.h.logFn(fmt.Sprintf("🔓 [号池模型列表兜底] 客户端原账号拉取模型失败，已由健康池号 %s 代查返回 200", poolAcc.Email))
	}
	unlockedBody, unlockedHeaders, _ := sc.h.unlockQuotaResponseIfNeeded(ro.targetHost, ro.targetPath, resp.StatusCode, resp.Header, respBody)
	return http.StatusOK, unlockedHeaders, unlockedBody, true
}

func parseJSONFloatValue(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func cloneHeaderMap(src map[string][]string) map[string][]string {
	dst := make(map[string][]string, len(src))
	for k, vals := range src {
		cp := make([]string, len(vals))
		copy(cp, vals)
		dst[k] = cp
	}
	return dst
}
