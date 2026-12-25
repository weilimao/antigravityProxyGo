package conversations

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"antigravity-proxy/internal/hosting"
)

const (
	conversationServicePrefix = "/product.v1.ConversationService/"
	rpcListPageSize           = 100
	maxListPages              = 200
	maxRPCResponseBytes       = 16 << 20 // 16 MiB
)

type rawConversation struct {
	ID       string `json:"id"`
	Metadata struct {
		CreateTime           string   `json:"createTime"`
		ProjectID            string   `json:"projectId"`
		EnvironmentID        string   `json:"environmentId"`
		ParentConversationID string   `json:"parentConversationId"`
		RootConversationID   string   `json:"rootConversationId"`
		Tags                 []string `json:"tags"`
	} `json:"metadata"`
	Annotations struct {
		Title               string   `json:"title"`
		Tags                []string `json:"tags"`
		Archived            bool     `json:"archived"`
		Pinned              bool     `json:"pinned"`
		Starred             bool     `json:"starred"`
		ConversationGroupID string   `json:"conversationGroupId"`
	} `json:"annotations"`
	State struct {
		Summary    string `json:"summary"`
		RunState   string `json:"runState"`
		UpdateTime string `json:"updateTime"`
	} `json:"state"`
}

func (s *Service) doConversationRPC(ctx context.Context, inst *hosting.HubInstance, method string, reqBody any, respOut any) error {
	if inst == nil || inst.HTTPPort <= 0 {
		return fmt.Errorf("未检测到在线的 Antigravity 桌面端服务")
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("序列化 ConversationService.%s 请求失败: %w", method, err)
	}

	endpoint := fmt.Sprintf("http://127.0.0.1:%d%s%s", inst.HTTPPort, conversationServicePrefix, method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("x-antigravity-csrf-token", inst.CSRFToken)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("调用本地 ConversationService.%s 失败: %w", method, err)
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxRPCResponseBytes))
	if err != nil {
		return fmt.Errorf("读取 ConversationService.%s 响应失败: %w", method, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyText := strings.TrimSpace(string(rawResp))
		lowerBody := strings.ToLower(bodyText)
		if resp.StatusCode == http.StatusNotFound || strings.Contains(lowerBody, "unimplemented") {
			ver := inst.LSVersion
			if ver == "" {
				ver = "unknown"
			}
			return fmt.Errorf("当前 Antigravity 版本 (%s) 不支持本地会话管理接口 (%s)，请升级 Antigravity 桌面端", ver, method)
		}
		return fmt.Errorf("ConversationService.%s 返回 HTTP %d: %s", method, resp.StatusCode, bodyText)
	}

	if respOut != nil && len(rawResp) > 0 {
		if err := json.Unmarshal(rawResp, respOut); err != nil {
			return fmt.Errorf("解析 ConversationService.%s 响应失败: %w", method, err)
		}
	}
	return nil
}

// listAllRawConversations 全量翻页拉取 Antigravity 本地交互会话（包含已归档会话），附带页数上限与重复 token 熔断。
func (s *Service) listAllRawConversations(ctx context.Context, inst *hosting.HubInstance) ([]rawConversation, error) {
	all := make([]rawConversation, 0, rpcListPageSize)
	seenIDs := make(map[string]struct{})
	seenTokens := make(map[string]struct{})
	pageToken := ""

	for page := 0; page < maxListPages; page++ {
		reqBody := map[string]any{
			"pageSize":        rpcListPageSize,
			"includeArchived": true,
		}
		if pageToken != "" {
			reqBody["pageToken"] = pageToken
		}

		var resp struct {
			Conversations []rawConversation `json:"conversations"`
			NextPageToken string            `json:"nextPageToken"`
		}
		if err := s.doConversationRPC(ctx, inst, "ListConversations", reqBody, &resp); err != nil {
			return nil, err
		}

		for _, item := range resp.Conversations {
			if item.ID == "" {
				continue
			}
			if _, dup := seenIDs[item.ID]; dup {
				continue
			}
			seenIDs[item.ID] = struct{}{}
			all = append(all, item)
		}

		next := strings.TrimSpace(resp.NextPageToken)
		if next == "" {
			break
		}
		if _, looped := seenTokens[next]; looped {
			break
		}
		seenTokens[next] = struct{}{}
		pageToken = next
	}

	return all, nil
}

func (s *Service) deleteConversationRPC(ctx context.Context, inst *hosting.HubInstance, conversationID string) error {
	reqBody := map[string]any{
		"conversationId": conversationID,
	}
	return s.doConversationRPC(ctx, inst, "DeleteConversation", reqBody, nil)
}

func (s *Service) updateConversationArchivedRPC(ctx context.Context, inst *hosting.HubInstance, conversationID string, archived bool) error {
	reqBody := map[string]any{
		"conversationId": conversationID,
		"annotations": map[string]any{
			"archived": archived,
		},
	}
	return s.doConversationRPC(ctx, inst, "UpdateConversation", reqBody, nil)
}
