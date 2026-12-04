package modelfetch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
)

// WorkBuddyFetchDetails 封装 WorkBuddy 渠道的模型双端探测结果。
type WorkBuddyFetchDetails struct {
	AllModels   []string `json:"allModels"`
	DomModels   []string `json:"domModels"`
	IntlModels  []string `json:"intlModels"`
	HasDomestic bool     `json:"hasDomestic"`
	HasIntl     bool     `json:"hasIntl"`
}

// isStaleOrInternalWorkBuddyModel 判定是否为 WorkBuddy 上游已失效或非 Chat 对话场景的内部模型。
// 逆向分析与端到端实测证实: 腾讯云上游带 -lkeap (如 deepseek-r1-0528-lkeap)、-taiji、codewise-*、
// *-completion 等在 /v2/chat/completions 均返回 code: 11102 报错，属于遗留或代码补全专用内部端点。
func isStaleOrInternalWorkBuddyModel(id string) bool {
	idLower := strings.ToLower(strings.TrimSpace(id))
	if idLower == "" {
		return true
	}
	if strings.Contains(idLower, "-lkeap") ||
		strings.Contains(idLower, "-taiji") ||
		strings.HasPrefix(idLower, "codewise-") ||
		strings.HasSuffix(idLower, "-completion") ||
		strings.HasSuffix(idLower, "-completions") ||
		strings.HasPrefix(idLower, "completion-") ||
		idLower == "default-1.1" ||
		idLower == "default-1.2" {
		return true
	}
	return false
}

func resolveWorkBuddyBaseURL(acc *account.Account) string {
	baseURL := ""
	if acc != nil {
		baseURL = strings.TrimSpace(acc.BaseURL)
	}
	if baseURL == "" || strings.Contains(baseURL, "codebuddy.ai") {
		if acc != nil && acc.IsWorkBuddyDomestic() {
			return account.DefaultWorkBuddyDomesticBaseURL
		}
		return account.DefaultWorkBuddyBaseURL
	}
	return strings.TrimRight(baseURL, "/")
}

func buildWorkBuddyModelRequest(ctx context.Context, rawURL string, acc *account.Account, cliVer string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("创建请求失败: %w", err)
	}
	headers := account.BuildWorkBuddyHeaders(acc, cliVer)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("x-codebuddy-request", "1")
	if uid := account.GetWorkBuddyEffectiveUID(acc); strings.TrimSpace(uid) != "" {
		req.Header.Set("X-Current-Account-Id", strings.TrimSpace(uid))
	}
	return req, nil
}

func fetchWorkBuddyV3Config(client *http.Client, baseURL string, acc *account.Account, cliVer string) ([]string, string, error) {
	configURL := strings.TrimRight(baseURL, "/") + "/v3/config"
	req, err := buildWorkBuddyModelRequest(context.Background(), configURL, acc, cliVer)
	if err != nil {
		return nil, "", err
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("网络连接失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(b))
	}

	var parsed struct {
		Code int `json:"code"`
		Data struct {
			EnterpriseID string `json:"enterpriseId"`
			Models       []struct {
				ID string `json:"id"`
			} `json:"models"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, "", fmt.Errorf("解析上游响应 JSON 失败: %w", err)
	}

	models := make([]string, 0, len(parsed.Data.Models))
	for _, m := range parsed.Data.Models {
		if id := strings.TrimSpace(m.ID); id != "" {
			models = append(models, id)
		}
	}
	return models, strings.TrimSpace(parsed.Data.EnterpriseID), nil
}

func fetchWorkBuddyEnterpriseModels(client *http.Client, baseURL, enterpriseID string, acc *account.Account, cliVer string) ([]string, error) {
	entID := strings.TrimSpace(enterpriseID)
	if entID == "" {
		entID = "personal"
	}
	entURL := fmt.Sprintf("%s/console/enterprises/%s/models", strings.TrimRight(baseURL, "/"), url.PathEscape(entID))
	req, err := buildWorkBuddyModelRequest(context.Background(), entURL, acc, cliVer)
	if err != nil {
		return nil, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("网络连接失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(b))
	}

	var parsed struct {
		Code int `json:"code"`
		Data struct {
			Models []struct {
				ID string `json:"id"`
			} `json:"models"`
			Agents []struct {
				Name   string   `json:"name"`
				Models []string `json:"models"`
			} `json:"agents"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("解析上游响应 JSON 失败: %w", err)
	}

	models := make([]string, 0, len(parsed.Data.Models))
	for _, m := range parsed.Data.Models {
		if id := strings.TrimSpace(m.ID); id != "" {
			models = append(models, id)
		}
	}
	for _, ag := range parsed.Data.Agents {
		if strings.EqualFold(strings.TrimSpace(ag.Name), "cli") {
			for _, id := range ag.Models {
				if trimmed := strings.TrimSpace(id); trimmed != "" {
					models = append(models, trimmed)
				}
			}
		}
	}
	return models, nil
}

func mergeWorkBuddyModelLists(sources ...[]string) []string {
	seen := make(map[string]bool)
	var list []string
	for _, src := range sources {
		for _, raw := range src {
			id := strings.TrimSpace(raw)
			if id == "" || seen[id] || isStaleOrInternalWorkBuddyModel(id) {
				continue
			}
			seen[id] = true
			list = append(list, id)
		}
	}
	return list
}

// fetchWorkBuddyModels 协同拉取 WorkBuddy 官方配置端点 /v3/config 与新版模型目录端点
// /console/enterprises/{enterpriseId}/models，结合客户端核心基准模型去重合并，并过滤内部失效端点。
func fetchWorkBuddyModels(acc *account.Account, cliVersion ...string) ([]string, error) {
	baseURL := resolveWorkBuddyBaseURL(acc)
	var baseModels []string
	if acc != nil && acc.IsWorkBuddyDomestic() {
		baseModels = account.WorkBuddyDomesticCoreModels
	} else {
		baseModels = account.WorkBuddySupportedModels
	}

	cliVer := ""
	if len(cliVersion) > 0 {
		cliVer = strings.TrimSpace(cliVersion[0])
	}

	client := &http.Client{Timeout: 15 * time.Second, Transport: netutil.NewTransport()}

	v3Models, enterpriseID, v3Err := fetchWorkBuddyV3Config(client, baseURL, acc, cliVer)
	entModels, entErr := fetchWorkBuddyEnterpriseModels(client, baseURL, enterpriseID, acc, cliVer)

	if v3Err != nil && entErr != nil {
		return baseModels, fmt.Errorf("v3/config 失败(%v); enterprise/models 失败(%v)", v3Err, entErr)
	}

	list := mergeWorkBuddyModelLists(entModels, baseModels, v3Models)
	if len(list) == 0 {
		list = baseModels
	}
	return list, nil
}

// FetchWorkBuddyAvailableModelsDetailed 分别探测 WorkBuddy 国内端与国际端可用模型并汇总。
func FetchWorkBuddyAvailableModelsDetailed(accountMgr *account.Manager) (*WorkBuddyFetchDetails, error) {
	var domAcc *account.Account
	var intlAcc *account.Account
	cliVer := ""

	if accountMgr != nil {
		cliVer = accountMgr.GetWorkBuddyCliVersionRaw()
		for _, acc := range accountMgr.GetRawAccountsByProvider("all") {
			if acc != nil && acc.Enabled && acc.Provider == "workbuddy" {
				if acc.IsWorkBuddyDomestic() {
					if domAcc == nil {
						domAcc = acc
					}
				} else {
					if intlAcc == nil {
						intlAcc = acc
					}
				}
			}
		}
	}

	if domAcc == nil && intlAcc == nil {
		return nil, fmt.Errorf("号池 [workbuddy] 下暂无已启用的有效账号，请先在【账号池】中添加该号池账号")
	}

	res := &WorkBuddyFetchDetails{
		HasDomestic: domAcc != nil,
		HasIntl:     intlAcc != nil,
		DomModels:   []string{},
		IntlModels:  []string{},
		AllModels:   []string{},
	}

	var domErr, intlErr error
	if domAcc != nil {
		res.DomModels, domErr = fetchWorkBuddyModels(domAcc, cliVer)
	}
	if intlAcc != nil {
		res.IntlModels, intlErr = fetchWorkBuddyModels(intlAcc, cliVer)
	}

	if domAcc != nil && intlAcc != nil && domErr != nil && intlErr != nil {
		return nil, fmt.Errorf("打 WorkBuddy 双端上游获取模型均失败: 国内版错误(%v), 国际版错误(%v)", domErr, intlErr)
	} else if domAcc != nil && intlAcc == nil && domErr != nil {
		return nil, fmt.Errorf("打 WorkBuddy 国内版上游获取模型失败 (账号 %s): %w", domAcc.Email, domErr)
	} else if intlAcc != nil && domAcc == nil && intlErr != nil {
		return nil, fmt.Errorf("打 WorkBuddy 国际版上游获取模型失败 (账号 %s): %w", intlAcc.Email, intlErr)
	}

	merged := mergeWorkBuddyModelLists(res.DomModels, res.IntlModels)
	if len(merged) == 0 {
		if res.HasDomestic && !res.HasIntl {
			merged = account.WorkBuddyDomesticCoreModels
		} else {
			merged = account.WorkBuddySupportedModels
		}
	}
	res.AllModels = merged
	return res, nil
}
