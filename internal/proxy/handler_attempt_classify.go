package proxy

import (
	"antigravity-proxy/internal/stats"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// handler_attempt_classify.go: classifyResponse —— 响应分类 + token 计数 + 抓包落库 + relay 回调。
// 从 ServeHTTP 闭包 attemptRequest 的 classify 段逐行搬移,逻辑零回归。
//
// 阶段衔接契约:
//   - 仅当 forwardForAttempt 未 finalized(BuildReq/Do 失败/流式断流/流式中断/流式 disconnect/
//     非流式读失败 等已 finalized 直返)时才进入本阶段,故原 closure 的 `errRead != nil 早返回` 已由
//     forward 的非流式读失败 finalized 兜底,此处不再重复判 errRead。
//   - forward 通过 forwardOutcome 携带 status/headers/body/streamed 进入;本阶段不可再访问 resp /
//     respBodyBytes / errRead(已不在作用域),统一读 fo.*。
//   - SavePacket 在本阶段入口(对应原 closure 内 L1246),统一前置,与原控制流逐行一致。

func (sc *serveContext) classifyResponse(attemptIndex int, ro *routeOutcome, fo forwardOutcome) (int, map[string][]string, []byte, bool, error) {
	status := fo.status
	headers := fo.headers
	body := fo.body
	isStreamed := fo.streamed
	sc.lastValidationURL = ""
	sc.respTrailers = fo.trailers

	// 非流式响应提取 thoughtSignature 并缓存，下次请求注入到 functionCall parts
	if isRealModelRequest(ro.targetPath) && sc.rawSessionKey != "" {
		GetSignatureCache().ExtractFromFullResponse(body, sc.rawSessionKey)
	}

	// Capture packet logging (Save to PacketCapturer) before any error short-circuit return
	sc.h.packetCap.SavePacket(sc.r.Method, ro.targetHost, ro.targetPath, ro.customHeaders, ro.finalReqBody, headers, body, status)

	// loadCodeAssist 的响应项目属于本次出站账号，供后续模型请求对齐，不写回客户端入站 Token。
	if status == 200 && strings.Contains(ro.targetPath, "loadCodeAssist") && ro.poolAccount != nil && sc.h.setCapturedProject != nil {
		proj := cloudaicompanionProjectID(decompressIfNeeded(body, headers))
		if proj != "" && !isMockOrSharedDefaultProject(proj) {
			sc.h.setCapturedProject(ro.poolAccount.Email, proj)
			if sc.h.logFn != nil {
				sc.h.logFn(fmt.Sprintf("🛡️ Captured loadCodeAssist project '%s' for %s", proj, ro.poolAccount.Email))
			}
		}
	}

	// 若客户端透传了 /v1internal:fetchAvailableModels 且响应 200，顺带提取该账号支持的模型列表并记录到账号能力画像
	if status == 200 && strings.Contains(ro.targetPath, "fetchAvailableModels") && ro.poolAccount != nil && sc.h.accountMgr != nil {
		rawBody := decompressIfNeeded(body, headers)
		var parsed struct {
			Models map[string]struct {
				Disabled bool `json:"disabled"`
			} `json:"models"`
		}
		if json.Unmarshal(rawBody, &parsed) == nil && len(parsed.Models) > 0 {
			models := make([]string, 0, len(parsed.Models))
			for k, v := range parsed.Models {
				if v.Disabled || strings.HasSuffix(strings.ToLower(k), "-disabled") {
					continue
				}
				models = append(models, k)
			}
			if len(models) > 0 {
				sc.h.accountMgr.SetAccountSupportedModels(ro.poolAccount.ID, models)
			}
		}
	}

	if status >= 400 {
		if !(status == 429 && strings.Contains(ro.targetPath, "retrieveUserQuota")) {
			bodySnippet := string(decompressIfNeeded(body, headers))
			if len(bodySnippet) > 1000 {
				bodySnippet = bodySnippet[:1000] + "... (truncated)"
			}
			sc.h.logFn(fmt.Sprintf("%s ⚠️ 上游 HTTP %d 错误响应: %s", sc.logPrefix, status, bodySnippet))
		}
	}

	if ro.poolAccount == nil && isFetchAvailableModelsPath(ro.targetPath) && (status == 401 || status == 403 || status == 429) {
		if fbStatus, fbHeaders, fbBody, ok := sc.tryFallbackFetchAvailableModelsFromPool(ro); ok {
			return fbStatus, fbHeaders, fbBody, false, nil
		}
		return status, headers, body, false, nil
	}

	if status == 401 {
		return 401, headers, body, false, errors.New("TOKEN_EXPIRED")
	}

	// 模型级 404 (如非 Argon / 非 Claude Opus 5.5 灰度权限账号被分流命中):
	// 归类为 MODEL_NOT_SUPPORTED，供重试循环拉黑该账号的当前模型并立刻无感换号重试
	if status == 404 && (isRealModelRequest(ro.targetPath) || isAgentRequest(ro.targetPath)) && sc.currentModel != "" && sc.currentModel != "unknown" {
		return 404, headers, body, false, errors.New("MODEL_NOT_SUPPORTED")
	}

	// Handle Google Quota 429 Interception to prevent IDE infinite loop
	if status == 429 && isRetrieveUserQuotaPath(ro.targetPath) {
		unlocked := sc.h.canUnlockClientQuota("")
		if unlocked {
			sc.h.logFn("⚠️ Intercepted 429 from Google Quota API. Mocking 200 OK (unlocked by pool availability).")
		} else {
			sc.h.logFn("⚠️ Intercepted 429 from Google Quota API. Mocking 200 OK to prevent IDE infinite loop.")
		}
		mockBytes := sc.h.buildPoolAwareRetrieveUserQuotaMockResponse(ro.targetPath)
		headersCopy := cloneHeaderMap(headers)
		stripContentEncoding(http.Header(headersCopy))
		headersCopy["Content-Length"] = []string{strconv.Itoa(len(mockBytes))}
		headersCopy["Content-Type"] = []string{"application/json"}
		return 200, headersCopy, mockBytes, false, nil
	}

	// 优先检查用户自定义的号池报错重试与切号策略
	if sc.h.SettingsMgr != nil {
		poolRule := sc.h.SettingsMgr.GetPoolErrorRetry()
		if poolRule.Enabled {
			act := poolRule.MatchAction(status)
			if act == "switch" {
				sc.h.logFn(fmt.Sprintf("%s ⚠️ 上游 HTTP %d 命中号池自定义切号规则 (SWITCH_NEXT_ACCOUNT)", sc.logPrefix, status))
				return status, headers, body, false, fmt.Errorf("CUSTOM_SWITCH_ACCOUNT:%d", status)
			} else if act == "retry" {
				sc.h.logFn(fmt.Sprintf("%s ⚠️ 上游 HTTP %d 命中号池自定义重试规则 (RETRY_SAME_ACCOUNT)", sc.logPrefix, status))
				return status, headers, body, false, fmt.Errorf("CUSTOM_RETRY_ACCOUNT:%d", status)
			}
		}
	}

	// 429 Quota Error / 403 Account Forbidden / 402 Credits
	if (status == 429 || status == 403 || status == 402) && !strings.Contains(ro.targetPath, "retrieveUserQuota") {
		rawErrBody := decompressIfNeeded(body, headers)
		bodyStr := string(rawErrBody)
		bodyStrLower := strings.ToLower(bodyStr)
		isCreditExempt := strings.Contains(bodyStrLower, "credit") || strings.Contains(bodyStrLower, "balance") || strings.Contains(bodyStrLower, "overage") || strings.Contains(bodyStrLower, "insufficient credits") || strings.Contains(bodyStrLower, "insufficient balance") || strings.Contains(bodyStrLower, "insufficient funds") || strings.Contains(bodyStrLower, "billing")

		if isCreditExempt {
			return status, headers, body, false, errors.New("CREDITS_EXHAUSTED")
		}

		if status == 429 || status == 403 || status == 402 {
			isLongTermQuota := strings.Contains(bodyStrLower, "daily") ||
				strings.Contains(bodyStrLower, "resettime") ||
				strings.Contains(bodyStrLower, "reset_time") ||
				strings.Contains(bodyStrLower, "quota limit") ||
				strings.Contains(bodyStrLower, "duration") ||
				strings.Contains(bodyStrLower, "sustainable") ||
				strings.Contains(bodyStrLower, "per day") ||
				strings.Contains(bodyStrLower, "perminutequota")

			if isLongTermQuota {
				return 429, headers, body, false, errors.New("QUOTA_EXHAUSTED")
			}

			// 通用速率/资源瞬时限制(MODEL_CAPACITY_EXHAUSTED 走 503 分支,此处不命中):
			// RESOURCE_EXHAUSTED / exhausted / limit / rate / quota(无 long-term 信号时)统一归 RATE_LIMITED。
			isRateLimited := strings.Contains(bodyStr, "RESOURCE_EXHAUSTED") || strings.Contains(bodyStr, "RATE_LIMIT_EXCEEDED") || strings.Contains(bodyStr, "exhausted") || strings.Contains(bodyStr, "limit") || strings.Contains(bodyStrLower, "rate") || strings.Contains(bodyStrLower, "quota")
			if isRateLimited {
				return 429, headers, body, false, errors.New("RATE_LIMITED")
			}
		}

		if status == 403 {
			sentinel, valURL := classifyAccountForbidden403(rawErrBody)
			sc.lastValidationURL = valURL
			return 403, headers, body, false, errors.New(sentinel)
		}
	}

	// 503 Capacity Exhausted
	if status == 503 {
		if strings.Contains(string(body), "MODEL_CAPACITY_EXHAUSTED") {
			return 503, headers, body, false, errors.New("CAPACITY_EXHAUSTED")
		}
	}

	// Server Errors (500 Internal Server Error, 502 Bad Gateway, 503 Service Unavailable, 504 Gateway Timeout)
	if status == 500 || status == 502 || status == 503 || status == 504 {
		return status, headers, body, false, errors.New("SERVER_ERROR")
	}

	// Analyze normal token counts from response body (if success)
	if status == 200 && strings.Contains(strings.ToLower(ro.targetPath), "generatecontent") {
		bodyStr := string(decompressIfNeeded(body, headers))
		pm := rePromptTokens.FindAllStringSubmatch(bodyStr, -1)
		cm := reCandidateTokens.FindAllStringSubmatch(bodyStr, -1)
		cc := reCachedTokens.FindAllStringSubmatch(bodyStr, -1)
		mv := reModelVersion.FindAllStringSubmatch(bodyStr, -1)

		if len(pm) > 0 && len(pm[len(pm)-1]) > 1 {
			sc.inTokens, _ = strconv.Atoi(pm[len(pm)-1][1])
		}
		if len(cm) > 0 && len(cm[len(cm)-1]) > 1 {
			sc.outTokens, _ = strconv.Atoi(cm[len(cm)-1][1])
		}
		if len(cc) > 0 && len(cc[len(cc)-1]) > 1 {
			sc.cachedTokens, _ = strconv.Atoi(cc[len(cc)-1][1])
		}
		if len(mv) > 0 && len(mv[len(mv)-1]) > 1 {
			sc.hitModel = mv[len(mv)-1][1]
		}

		if sc.inTokens > 0 || sc.outTokens > 0 {
			sc.h.statsTracker.TrackRequest(sc.currentModel, sc.inTokens, sc.outTokens, sc.cachedTokens)
			// 号池命中率筛选(TrackRequestForPool): 与 TrackRequest 并行第四累加点, 只写 Pools 子聚合,
			// 不动全局标量。poolKey 由 ro.poolAccount.Provider 推(直连链路 project/google/gcp/gemini-cli/
			// 空 provider 一律归 antigravity 桶, 与默认链路口径一致); 直连无组, groupID 固定空。
			poolKey := "antigravity"
			if ro.poolAccount != nil {
				poolKey = stats.PoolKeyForProvider(ro.poolAccount.Provider, "")
			}
			sc.h.statsTracker.TrackRequestForPool(sc.currentModel, sc.inTokens, sc.outTokens, sc.cachedTokens, poolKey)
			if sc.relayUserID != "" && sc.h.relayStatsCallback != nil {
				reqID := sc.r.Header.Get("X-Antigravity-Req-ID")
				var headerKeys []string
				for k := range sc.r.Header {
					headerKeys = append(headerKeys, fmt.Sprintf("%s=%v", k, sc.r.Header.Values(k)))
				}

				sc.h.relayStatsCallback(sc.allocatedAccount, sc.relayUserID, sc.relayAPIKeyID, sc.currentModel, sc.inTokens, sc.outTokens, sc.cachedTokens,
					sc.r.Method, sc.r.Host, sc.r.URL.Path, sc.sessionKey, time.Since(sc.startTime).Milliseconds(), sc.firstByteRec.FirstByteMs(time.Since(sc.startTime).Milliseconds()), status, reqID)
			}
			var accMeta *stats.AccountMeta
			if ro.poolAccount != nil {
				accMeta = &stats.AccountMeta{
					ID:        ro.poolAccount.ID,
					Email:     ro.poolAccount.Email,
					Provider:  ro.poolAccount.Provider,
					ProjectID: ro.poolAccount.ProjectID,
					ScopeType: ro.poolAccount.ScopeType,
				}
			}
			sc.h.usageTracker.RecordUsage(stats.UsageSample{
				ModelName:    sc.currentModel,
				InTokens:     sc.inTokens,
				OutTokens:    sc.outTokens,
				CachedTokens: sc.cachedTokens,
				Account:      accMeta,
			})

			hitRate := 0.0
			if sc.inTokens > 0 {
				hitRate = float64(sc.cachedTokens) / float64(sc.inTokens) * 100.0
			}
			sc.h.logFn(fmt.Sprintf("📊 [%s] Usage: %d In | %d Out | %d Cached (Hit rate: %.1f%%)", sc.currentModel, sc.inTokens, sc.outTokens, sc.cachedTokens, hitRate))
		}
	}

	if status == 200 && !isStreamed {
		if unlockedBody, unlockedHeaders, changed := sc.h.unlockQuotaResponseIfNeeded(ro.targetHost, ro.targetPath, status, headers, body); changed {
			body = unlockedBody
			headers = unlockedHeaders
		}
	}

	return status, headers, body, isStreamed && status == 200, nil
}
