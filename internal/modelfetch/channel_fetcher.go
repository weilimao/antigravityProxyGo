package modelfetch

import (
	"fmt"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
)

var (
	storedProjectResolverMu sync.RWMutex
	storedProjectResolver   func(email string) string
)

// SetStoredProjectResolver 注入全局账号专属 Project ID 查询闭包（通常绑定 quotaSvc.GetStoredProject）。
func SetStoredProjectResolver(fn func(email string) string) {
	storedProjectResolverMu.Lock()
	storedProjectResolver = fn
	storedProjectResolverMu.Unlock()
}

func resolveStoredProjectForEmail(email string) string {
	storedProjectResolverMu.RLock()
	fn := storedProjectResolver
	storedProjectResolverMu.RUnlock()
	if fn == nil || strings.TrimSpace(email) == "" {
		return ""
	}
	return strings.TrimSpace(fn(email))
}

// FetchChannelAvailableModels provides headless support for fetching channel models
func FetchChannelAvailableModels(accountMgr *account.Manager, channel string) ([]string, error) {
	ch := strings.ToLower(strings.TrimSpace(channel))
	if ch == "" {
		ch = "google"
	}

	// 0. 对于 Google / Antigravity / GCP 号池，收集所有可用候选账号并按付费权重排序探测
	if isGoogleChannel(ch) {
		var googleCandidates []*account.Account
		if accountMgr != nil {
			rawAccounts := accountMgr.GetRawAccountsByProvider("all")
			for _, acc := range rawAccounts {
				if acc != nil && acc.Enabled && acc.GetAccessToken() != "" {
					accProv := strings.ToLower(strings.TrimSpace(acc.Provider))
					if (accProv == "" || isGoogleChannel(accProv)) && accProv != "2fa" && accProv != "nvidia" && accProv != "workbuddy" && accProv != "opencode" {
						googleCandidates = append(googleCandidates, acc)
					}
				}
			}
		}

		if len(googleCandidates) == 0 {
			return nil, fmt.Errorf("号池 [%s] 下暂无已启用的有效账号，请先在【账号池】中添加该号池账号", channel)
		}

		// 权重排序：具备 Argon 配额桶的账号与 Pro / Ultra 付费层级账号具备更高的模型权限（如 Gemini 4 Argon、Claude 5.5 等），优先排在前面探测
		candidatePriority := func(acc *account.Account) int {
			score := 1
			t := strings.ToLower(strings.TrimSpace(acc.Tier))
			if strings.Contains(t, "ultra") {
				score = 3
			} else if strings.Contains(t, "pro") {
				score = 2
			}
			if acc.HasArgonBucket != nil && *acc.HasArgonBucket {
				score += 10
			}
			return score
		}
		sort.SliceStable(googleCandidates, func(i, j int) bool {
			return candidatePriority(googleCandidates[i]) > candidatePriority(googleCandidates[j])
		})

		ua := ""
		if accountMgr != nil {
			ua = accountMgr.GetAntigravityUserAgent()
		}
		if strings.TrimSpace(ua) == "" {
			ua = account.FormatAntigravityUserAgent(account.DefaultAntigravityCliVersion)
		}

		// 跨账号探测与模型全集聚合（前 3 个代表性账号必探，且对尚未记录 SupportedModels 的账号补齐探测以建立模型能力画像）
		modelSet := make(map[string]bool)
		var firstErr error
		probedCount := 0
		for _, cand := range googleCandidates {
			if probedCount >= 3 && len(cand.SupportedModels) > 0 {
				for _, m := range cand.SupportedModels {
					modelSet[m] = true
				}
				continue
			}
			if probedCount > 0 && geminiInternalTransport == nil {
				time.Sleep(time.Duration(120+rand.Intn(230)) * time.Millisecond)
			}
			mList, err := fetchGeminiInternalModels(cand, ua)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if accountMgr != nil && cand.ID != "" {
				accountMgr.SetAccountSupportedModels(cand.ID, mList)
			}
			for _, m := range mList {
				modelSet[m] = true
			}
			probedCount++
		}

		if len(modelSet) == 0 {
			if firstErr != nil {
				return nil, fmt.Errorf("打 Google 上游 v1internal:fetchAvailableModels 失败: %w", firstErr)
			}
			return nil, fmt.Errorf("Google 上游返回的模型列表为空")
		}

		var list []string
		for k := range modelSet {
			list = append(list, k)
		}
		sort.Strings(list)
		return list, nil
	}

	var activeAcc *account.Account
	if accountMgr != nil {
		rawAccounts := accountMgr.GetRawAccountsByProvider("all")
		for _, acc := range rawAccounts {
			if acc != nil && acc.Enabled {
				accProv := strings.ToLower(strings.TrimSpace(acc.Provider))
				if isGoogleChannel(ch) {
					// 只要账号属于 Google 族 (antigravity, project, google, gcp, gemini-cli 或空) 且 token 不为空
					if (accProv == "" || isGoogleChannel(accProv)) && accProv != "2fa" && acc.GetAccessToken() != "" {
						activeAcc = acc
						break
					}
				} else {
					if accProv == ch {
						activeAcc = acc
						break
					}
				}
			}
		}

		// 兜底：若寻找指定 Google 族标签未命中，回退查寻任意未冷却、具备 AccessToken 的 Antigravity/Google 账号
		if activeAcc == nil && isGoogleChannel(ch) {
			for _, acc := range rawAccounts {
				if acc != nil && acc.Enabled && acc.GetAccessToken() != "" && acc.Provider != "nvidia" && acc.Provider != "2fa" && acc.Provider != "workbuddy" && acc.Provider != "opencode" {
					activeAcc = acc
					break
				}
			}
		}
	}

	if activeAcc == nil {
		return nil, fmt.Errorf("号池 [%s] 下暂无已启用的有效账号，请先在【账号池】中添加该号池账号", channel)
	}

	// 1. 如果是 OpenAI 兼容第三方号池
	if ch == "nvidia" || ch == "deepseek" || ch == "qwen" || ch == "anthropic" || ch == "moonshot" || ch == "other" || ch == "grok" || activeAcc.Provider == "nvidia" || activeAcc.Provider == "grok" {
		baseURL := activeAcc.BaseURL
		apiKey := activeAcc.GetAccessToken()
		if baseURL == "" && ch == "nvidia" {
			baseURL = account.DefaultNvidiaBaseURL
		}
		if baseURL == "" {
			return nil, fmt.Errorf("账号 %s 未配置 BaseURL，无法打上游获取模型", activeAcc.Email)
		}

		models, err := FetchModels(baseURL, apiKey)
		if err != nil {
			return nil, fmt.Errorf("打上游 [%s] 获取模型失败: %w", baseURL, err)
		}
		if len(models) == 0 {
			return nil, fmt.Errorf("上游 [%s] 返回的模型列表为空", baseURL)
		}
		return models, nil
	}

	// 2. 如果是 WorkBuddy 号池
	if ch == "workbuddy" || activeAcc.Provider == "workbuddy" {
		details, err := FetchWorkBuddyAvailableModelsDetailed(accountMgr)
		if err != nil {
			return nil, err
		}
		return details.AllModels, nil
	}

	// 3. 如果是 OpenCode 号池
	if ch == "opencode" || activeAcc.Provider == "opencode" {
		models, err := fetchOpenCodeModels(activeAcc)
		if err != nil {
			return nil, fmt.Errorf("打 OpenCode 上游获取模型失败 (账号 %s): %w", activeAcc.Email, err)
		}
		if len(models) == 0 {
			return nil, fmt.Errorf("OpenCode 上游返回的模型列表为空")
		}
		return models, nil
	}

	return nil, fmt.Errorf("未知或不支持的号池渠道: %s", channel)
}

func isGoogleChannel(c string) bool {
	return c == "antigravity" || c == "project" || c == "google" || c == "gcp" || c == "gemini-cli"
}

var geminiInternalTransport http.RoundTripper

func getGeminiTransport() http.RoundTripper {
	if geminiInternalTransport != nil {
		return geminiInternalTransport
	}
	return netutil.NewTransport()
}

func fetchGeminiInternalModels(acc *account.Account, ua string) ([]string, error) {
	_, list, err := fetchAntigravityAvailableModels(acc, acc.GetAccessToken(), ua, resolveStoredProjectForEmail, false)
	return list, err
}

// FetchOtherGroupModels provides headless support for fetching Other pool group models
func FetchOtherGroupModels(accountMgr *account.Manager, groupID string, directBaseURL string, directAPIKey string) ([]string, error) {
	baseURL := directBaseURL
	apiKey := directAPIKey
	if baseURL == "" && accountMgr != nil {
		probeAcc := accountMgr.GetEnabledOtherAccounts(groupID)
		if len(probeAcc) > 0 {
			baseURL = probeAcc[0].BaseURL
			if apiKey == "" {
				apiKey = probeAcc[0].GetAccessToken()
			}
		}
	} else if apiKey == "" && accountMgr != nil {
		probeAcc := accountMgr.GetEnabledOtherAccounts(groupID)
		if len(probeAcc) > 0 {
			apiKey = probeAcc[0].GetAccessToken()
		}
	}

	if baseURL == "" {
		return nil, fmt.Errorf("组 [%s] 下暂无已启用账号或未提供 baseURL", groupID)
	}

	models, err := FetchModels(baseURL, apiKey)
	if err != nil {
		return nil, err
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("上游返回的模型列表为空")
	}
	return models, nil
}

// fetchOpenCodeModels 从 OpenCode 端点拉取可用模型列表，若上游暂无模型端点或失败则以内置清单兜底。
func fetchOpenCodeModels(acc *account.Account) ([]string, error) {
	baseURL := strings.TrimSpace(acc.BaseURL)
	if baseURL == "" {
		baseURL = account.DefaultOpenCodeBaseURL
	}
	apiKey := acc.GetAccessToken()

	// 优先尝试 OpenAI 规范的 FetchModels 端点查询
	if apiKey != "" {
		models, err := FetchModels(baseURL, apiKey)
		if err == nil && len(models) > 0 {
			return models, nil
		}
	}

	// 兜底返回 OpenCode 预置支持的模型列表
	if len(account.OpenCodeSupportedModels) > 0 {
		list := make([]string, len(account.OpenCodeSupportedModels))
		copy(list, account.OpenCodeSupportedModels)
		sort.Strings(list)
		return list, nil
	}

	return nil, fmt.Errorf("OpenCode 上游返回的模型列表为空")
}
