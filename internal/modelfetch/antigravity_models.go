package modelfetch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
)

const antigravityFetchAvailableModelsURL = "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels"

// isPlaceholderOrSharedProject 判断项目 ID 是否为空、占位值或历史硬编码共享项目，
// 防止不同 Google 账号在探测模型列表时误发送同一公共 Project ID 触发跨号关联风控。
func isPlaceholderOrSharedProject(projectID string) bool {
	p := strings.ToLower(strings.TrimSpace(projectID))
	if p == "" || p == "favorable-synapse-ttvcb" || p == "expanded-palisade-stpfc" {
		return true
	}
	return strings.HasPrefix(p, "expanded-palisade-")
}

// resolveAccountOwnProjectID 仅解析当前账号自身绑定的非共享 Project ID。
// 不回退到全局 "default" 键或硬编码公共项目名，未绑定时返回空串。
func resolveAccountOwnProjectID(acc *account.Account, getStoredProject func(string) string) string {
	if acc == nil {
		return ""
	}
	if p := strings.TrimSpace(acc.ProjectID); !isPlaceholderOrSharedProject(p) {
		return p
	}
	email := strings.TrimSpace(acc.Email)
	if getStoredProject != nil && email != "" && !strings.EqualFold(email, "default") {
		if stored := strings.TrimSpace(getStoredProject(email)); !isPlaceholderOrSharedProject(stored) {
			return stored
		}
	}
	return ""
}

// fetchAntigravityAvailableModels 使用账号专属连接池与专属项目上下文请求 v1internal:fetchAvailableModels。
// 当账号尚未绑定专属项目时发送空 JSON 对象 {}，绝不填充共享兜底 Project ID。
func fetchAntigravityAvailableModels(
	acc *account.Account,
	token string,
	ua string,
	getStoredProject func(string) string,
	normalizeIDs bool,
) (int, []string, error) {
	if acc == nil {
		return 0, nil, fmt.Errorf("账号为 nil")
	}
	if strings.TrimSpace(token) == "" {
		return 0, nil, fmt.Errorf("账号 AccessToken 为空")
	}

	payload := map[string]string{}
	if projectID := resolveAccountOwnProjectID(acc, getStoredProject); projectID != "" {
		payload["project"] = projectID
	}
	reqBody, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, fmt.Errorf("序列化请求体失败: %w", err)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, antigravityFetchAvailableModelsURL, bytes.NewBuffer(reqBody))
	if err != nil {
		return 0, nil, fmt.Errorf("创建请求失败: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(ua) == "" {
		ua = account.FormatAntigravityUserAgent(account.DefaultAntigravityCliVersion)
	}
	req.Header.Set("User-Agent", ua)

	var client *http.Client
	if geminiInternalTransport != nil {
		client = &http.Client{Timeout: 30 * time.Second, Transport: geminiInternalTransport}
	} else {
		accKey := strings.TrimSpace(acc.ID)
		if accKey == "" {
			accKey = strings.TrimSpace(acc.Email)
		}
		client = netutil.GetAccountClient(accKey, 30*time.Second)
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("网络连接失败: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("读取上游响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var parsed struct {
		Models map[string]struct {
			DisplayName string `json:"displayName"`
			Disabled    bool   `json:"disabled"`
		} `json:"models"`
	}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return resp.StatusCode, nil, fmt.Errorf("解析上游响应 JSON 失败: %w", err)
	}

	seen := make(map[string]bool, len(parsed.Models))
	list := make([]string, 0, len(parsed.Models))
	for k, v := range parsed.Models {
		if v.Disabled || strings.HasSuffix(strings.ToLower(k), "-disabled") {
			continue
		}
		id := k
		if normalizeIDs {
			id = normalizeProbeModelID(k)
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		list = append(list, id)
	}
	sort.Strings(list)
	return resp.StatusCode, list, nil
}
