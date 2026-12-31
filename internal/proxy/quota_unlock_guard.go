package proxy

import (
	"antigravity-proxy/internal/account"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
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
	for _, cat := range []string{"gemini", "claude", "argon"} {
		if h.accountMgr.GetPoolQuotaStateByCategory(channel, cat).HasHealthy {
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

func roundQuotaFraction(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return math.Round(v*1e6) / 1e6
}

// inferQuotaCategoryFromLabels 按模型家族优先级从显示名/ID 标签推断家族类别（argon / claude / gemini）。
// 必须先判断 argon 再判断 gemini，避免 "Gemini 4 Argon" 被误归入常规 gemini 家族。
func inferQuotaCategoryFromLabels(labels ...string) string {
	for _, raw := range labels {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		if strings.Contains(s, "argon") {
			return "argon"
		}
		if strings.Contains(s, "claude") || strings.Contains(s, "gpt") {
			return "claude"
		}
		if strings.Contains(s, "gemini") {
			return "gemini"
		}
	}
	return ""
}

// resolvePoolQuotaState 解析指定模型（或空串表示全局家族汇总）在当前代理模式下的聚合配额状态。
func (h *ProxyHandler) resolvePoolQuotaState(modelID string) account.PoolQuotaState {
	if h == nil {
		return account.PoolQuotaState{}
	}
	if h.isRemoteRelayActive() {
		return account.PoolQuotaState{RemainingFraction: 1.0, HasHealthy: true}
	}
	if h.accountMgr == nil || !h.accountMgr.IsPoolModeForActiveChannel() {
		return account.PoolQuotaState{}
	}
	channel := h.getGoogleChannel()
	if strings.TrimSpace(modelID) != "" {
		return h.accountMgr.GetPoolQuotaState(channel, modelID)
	}
	// modelID 为空：按家族类别聚合；任一家族健康即返回最大剩余比例，全部长耗尽时标记 LongTermExhausted。
	var bestHealthy float64
	hasHealthy := false
	allLongExhausted := true
	for _, cat := range []string{"gemini", "claude", "argon"} {
		st := h.accountMgr.GetPoolQuotaStateByCategory(channel, cat)
		if st.HasHealthy {
			hasHealthy = true
			if st.RemainingFraction > bestHealthy {
				bestHealthy = st.RemainingFraction
			}
		}
		if !st.LongTermExhausted {
			allLongExhausted = false
		}
	}
	if hasHealthy {
		return account.PoolQuotaState{
			RemainingFraction: roundQuotaFraction(bestHealthy),
			HasHealthy:        true,
		}
	}
	return account.PoolQuotaState{
		RemainingFraction: 0,
		HasHealthy:        false,
		LongTermExhausted: allLongExhausted,
	}
}

// resolvePoolQuotaStateByCategory 按模型家族类别解析聚合配额状态（不依赖具体模型版本探针）。
func (h *ProxyHandler) resolvePoolQuotaStateByCategory(category string) account.PoolQuotaState {
	if h == nil {
		return account.PoolQuotaState{}
	}
	if h.isRemoteRelayActive() {
		return account.PoolQuotaState{RemainingFraction: 1.0, HasHealthy: true}
	}
	if h.accountMgr == nil || !h.accountMgr.IsPoolModeForActiveChannel() {
		return account.PoolQuotaState{}
	}
	if strings.TrimSpace(category) == "" {
		return h.resolvePoolQuotaState("")
	}
	return h.accountMgr.GetPoolQuotaStateByCategory(h.getGoogleChannel(), category)
}

// resolvePoolQuotaWindowStateByCategory 按模型家族类别与时间窗口（weekly / five_hour）解析聚合配额状态。
// 远程中继激活、直连模式、category 为空或未识别出时间窗口时，保持与 resolvePoolQuotaStateByCategory 一致的语义。
func (h *ProxyHandler) resolvePoolQuotaWindowStateByCategory(category, window string) account.PoolQuotaState {
	if h == nil {
		return account.PoolQuotaState{}
	}
	if h.isRemoteRelayActive() {
		return account.PoolQuotaState{RemainingFraction: 1.0, HasHealthy: true}
	}
	if h.accountMgr == nil || !h.accountMgr.IsPoolModeForActiveChannel() {
		return account.PoolQuotaState{}
	}
	if strings.TrimSpace(category) == "" || strings.TrimSpace(window) == account.QuotaWindowAll {
		return h.resolvePoolQuotaStateByCategory(category)
	}
	return h.accountMgr.GetPoolQuotaWindowStateByCategory(h.getGoogleChannel(), category, window)
}

// unlockQuotaResponseIfNeeded 对 200 OK 的模型列表与配额汇总响应执行号池可用性感知投影，
// 消除单号低残值（如 6%）与归零模型解锁（100%）并存导致的配额倒挂。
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
		unlocked += h.unlockQuotaBucketsPayload(payload, "")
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
		h.logFn(fmt.Sprintf("🔓 [号池配额同步] 已依据后台号池真实可用状态同步模型/配额桶比例 (%s, 同步项: %d)", targetPath, unlocked))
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
		state := h.resolvePoolQuotaState(modelID)
		if state.HasHealthy {
			target := roundQuotaFraction(state.RemainingFraction)
			// proto3 JSON 序列化会省略默认零值 remainingFraction，仅保留 resetTime；同时覆盖非零低残值防倒挂。
			if (!hasRem && hasReset) || (hasRem && math.Abs(rem-target) > 1e-6) {
				qi["remainingFraction"] = target
				unlocked++
			}
			continue
		}
		if state.LongTermExhausted {
			// 全池长周期耗尽时，压低未使用的登录号非零残值，防止蜂群误判仍可切换。
			if hasRem && rem > 0 {
				qi["remainingFraction"] = 0.0
				unlocked++
			}
		}
		// 仅短时瞬态冷却（<=60s）时保持原值不动，防 UI 误锁亦不虚报。
	}
	return unlocked
}

func (h *ProxyHandler) unlockQuotaBucketsPayload(payload map[string]interface{}, parentHint string) int {
	unlocked := 0
	if buckets, ok := payload["buckets"].([]interface{}); ok {
		unlocked += h.unlockBucketSlice(buckets, parentHint)
	}
	if groups, ok := payload["groups"].([]interface{}); ok {
		for _, g := range groups {
			gMap, ok := g.(map[string]interface{})
			if !ok {
				continue
			}
			groupName, _ := gMap["displayName"].(string)
			if buckets, ok := gMap["buckets"].([]interface{}); ok {
				unlocked += h.unlockBucketSlice(buckets, groupName)
			}
		}
	}
	if summaries, ok := payload["quotaSummaries"].([]interface{}); ok {
		for _, s := range summaries {
			sMap, ok := s.(map[string]interface{})
			if !ok {
				continue
			}
			modelLabel, _ := sMap["model"].(string)
			category := inferQuotaCategoryFromLabels(modelLabel, parentHint)
			window := account.InferQuotaWindow(modelLabel, parentHint)
			state := h.resolvePoolQuotaWindowStateByCategory(category, window)
			used, hasUsed := parseJSONFloatValue(sMap["usedFraction"])
			if hasUsed {
				if state.HasHealthy {
					targetUsed := roundQuotaFraction(1.0 - state.RemainingFraction)
					if math.Abs(used-targetUsed) > 1e-6 {
						sMap["usedFraction"] = targetUsed
						unlocked++
					}
				} else if state.LongTermExhausted {
					targetUsed := 1.0
					if state.HasDisplayFraction {
						targetUsed = roundQuotaFraction(1.0 - state.DisplayFraction)
					}
					if math.Abs(used-targetUsed) > 1e-6 {
						sMap["usedFraction"] = targetUsed
						unlocked++
					}
				}
			}
			if curReset, hasReset := sMap["resetTime"].(string); hasReset && state.ResetTime != "" && curReset != state.ResetTime && (state.HasHealthy || state.LongTermExhausted) {
				sMap["resetTime"] = state.ResetTime
				unlocked++
			}
		}
	}
	if summaryObj, ok := payload["summary"].(map[string]interface{}); ok {
		unlocked += h.unlockQuotaBucketsPayload(summaryObj, parentHint)
	}
	return unlocked
}

func (h *ProxyHandler) unlockBucketSlice(buckets []interface{}, groupHint string) int {
	unlocked := 0
	for _, b := range buckets {
		bMap, ok := b.(map[string]interface{})
		if !ok {
			continue
		}
		modelID, _ := bMap["modelId"].(string)
		displayName, _ := bMap["displayName"].(string)
		bucketID, _ := bMap["bucketId"].(string)
		window := account.InferQuotaWindow(displayName, bucketID, modelID)
		var state account.PoolQuotaState
		if window == account.QuotaWindowAll && strings.TrimSpace(modelID) != "" {
			state = h.resolvePoolQuotaState(modelID)
		} else {
			category := inferQuotaCategoryFromLabels(modelID, groupHint, displayName, bucketID)
			state = h.resolvePoolQuotaWindowStateByCategory(category, window)
		}

		rem, hasRem := parseJSONFloatValue(bMap["remainingFraction"])
		curReset, hasResetStr := bMap["resetTime"].(string)
		_, hasReset := bMap["resetTime"]
		disabled, _ := bMap["disabled"].(bool)

		if state.HasHealthy {
			target := roundQuotaFraction(state.RemainingFraction)
			if disabled {
				delete(bMap, "disabled")
				unlocked++
			}
			if (!hasRem && (hasReset || disabled)) || (hasRem && math.Abs(rem-target) > 1e-6) {
				bMap["remainingFraction"] = target
				unlocked++
			}
			if state.ResetTime != "" && (!hasResetStr || curReset != state.ResetTime) {
				bMap["resetTime"] = state.ResetTime
				unlocked++
			}
			continue
		}
		if state.LongTermExhausted {
			target := 0.0
			if state.HasDisplayFraction {
				target = roundQuotaFraction(state.DisplayFraction)
				if !hasRem || math.Abs(rem-target) > 1e-6 {
					bMap["remainingFraction"] = target
					unlocked++
				}
			} else if hasRem && rem > 0 {
				bMap["remainingFraction"] = target
				unlocked++
			}
			if state.ResetTime != "" && (!hasResetStr || curReset != state.ResetTime) {
				bMap["resetTime"] = state.ResetTime
				unlocked++
			}
		}
	}
	return unlocked
}

// buildPoolAwareRetrieveUserQuotaMockResponse 在 retrieveUserQuota* 触发上游 429 兜底时，
// 按 Gemini / Claude 家族真实号池聚合余量分别填充对应分组与摘要，避免跨族虚报 100%。
func (h *ProxyHandler) buildPoolAwareRetrieveUserQuotaMockResponse(targetPath string) []byte {
	if !h.canUnlockClientQuota("") {
		return buildRetrieveUserQuotaMockResponse(targetPath, false)
	}
	if h.isRemoteRelayActive() {
		return buildRetrieveUserQuotaMockResponse(targetPath, true)
	}
	geminiWeekly := h.resolvePoolQuotaWindowStateByCategory("gemini", account.QuotaWindowWeekly)
	geminiFiveHour := h.resolvePoolQuotaWindowStateByCategory("gemini", account.QuotaWindowFiveHour)
	claudeWeekly := h.resolvePoolQuotaWindowStateByCategory("claude", account.QuotaWindowWeekly)
	claudeFiveHour := h.resolvePoolQuotaWindowStateByCategory("claude", account.QuotaWindowFiveHour)

	bucketRemaining := func(st account.PoolQuotaState) float64 {
		if st.HasHealthy {
			return roundQuotaFraction(st.RemainingFraction)
		}
		if st.LongTermExhausted && st.HasDisplayFraction {
			return roundQuotaFraction(st.DisplayFraction)
		}
		return 0.0
	}
	newMockBucket := func(displayName string, st account.PoolQuotaState) map[string]interface{} {
		b := map[string]interface{}{
			"displayName":       displayName,
			"remainingFraction": bucketRemaining(st),
		}
		if st.ResetTime != "" {
			b["resetTime"] = st.ResetTime
		}
		return b
	}

	resp := map[string]interface{}{
		"quotaSummaries": []interface{}{
			map[string]interface{}{"model": "Gemini Weekly Quota", "usedFraction": roundQuotaFraction(1.0 - bucketRemaining(geminiWeekly))},
			map[string]interface{}{"model": "Gemini 5-Hour Quota", "usedFraction": roundQuotaFraction(1.0 - bucketRemaining(geminiFiveHour))},
			map[string]interface{}{"model": "Claude Weekly Quota", "usedFraction": roundQuotaFraction(1.0 - bucketRemaining(claudeWeekly))},
			map[string]interface{}{"model": "Claude 5-Hour Quota", "usedFraction": roundQuotaFraction(1.0 - bucketRemaining(claudeFiveHour))},
		},
		"groups": []interface{}{
			map[string]interface{}{
				"displayName": "Gemini Models",
				"buckets": []interface{}{
					newMockBucket("Weekly Limit", geminiWeekly),
					newMockBucket("Five Hour Limit", geminiFiveHour),
				},
			},
			map[string]interface{}{
				"displayName": "Claude and GPT models",
				"buckets": []interface{}{
					newMockBucket("Weekly Limit", claudeWeekly),
					newMockBucket("Five Hour Limit", claudeFiveHour),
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
