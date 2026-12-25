package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"antigravity-proxy/internal/conversations"
	"antigravity-proxy/internal/hosting"
)

type stubIPCLocalCleaner struct {
	available bool
	cleaned   []string
}

func (s *stubIPCLocalCleaner) Available() bool    { return s.available }
func (s *stubIPCLocalCleaner) BinaryPath() string { return "/stub/agy" }
func (s *stubIPCLocalCleaner) Clean(_ context.Context, _ string, ids []string) error {
	s.cleaned = append(s.cleaned, ids...)
	return nil
}

type stubConvHubBridge struct {
	inst     *hosting.HubInstance
	status   hosting.HubStatus
	projects []hosting.RegisteredProject
}

func (s *stubConvHubBridge) DiscoverHub(_ context.Context) (*hosting.HubInstance, error) {
	cp := *s.inst
	return &cp, nil
}

func (s *stubConvHubBridge) GetHubStatus(_ context.Context) hosting.HubStatus {
	return s.status
}

func (s *stubConvHubBridge) ListRegisteredProjects(_ context.Context) ([]hosting.RegisteredProject, error) {
	return s.projects, nil
}

func (s *stubConvHubBridge) ListWorkspaces(_ context.Context) ([]hosting.WorkspaceProject, error) {
	return nil, nil
}

func (s *stubConvHubBridge) CancelCascade(_ context.Context, _ string) error {
	return nil
}

func TestHandleConversationsIPC_ChannelsAndValidation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/product.v1.ConversationService/ListConversations":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"conversations": []map[string]any{
					{
						"id":       "ipc-conv-1",
						"metadata": map[string]any{"createTime": "2026-12-20T00:00:00Z"},
						"state":    map[string]any{"summary": "IPC 测试会话", "runState": conversations.RunStateIdle, "updateTime": "2026-12-21T00:00:00Z"},
					},
				},
			})
		case "/product.v1.ConversationService/DeleteConversation":
			_, _ = w.Write([]byte(`{}`))
		case "/product.v1.ConversationService/UpdateConversation":
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}

	bridge := &stubConvHubBridge{
		inst:   &hosting.HubInstance{HTTPPort: port, CSRFToken: "ipc-tok", LSVersion: "2.43.1"},
		status: hosting.HubStatus{Online: true, Port: port, Version: "2.43.1", UserEmail: "dev@example.com"},
	}

	sandbox := t.TempDir()
	cliConvDir := filepath.Join(sandbox, "antigravity-cli", "conversations")
	ideConvDir := filepath.Join(sandbox, "antigravity-ide", "conversations")
	_ = os.MkdirAll(cliConvDir, 0o755)
	_ = os.MkdirAll(ideConvDir, 0o755)
	_ = os.WriteFile(filepath.Join(cliConvDir, "cli-ipc-1.db"), make([]byte, 512), 0o644)
	_ = os.WriteFile(filepath.Join(ideConvDir, "ide-ipc-1.db"), make([]byte, 768), 0o644)
	ipcCleaner := &stubIPCLocalCleaner{available: true}

	app := NewApp()
	app.conversationsSvc = conversations.NewService(
		bridge,
		conversations.WithHTTPClient(srv.Client()),
		conversations.WithConversationsDir(filepath.Join(sandbox, "antigravity", "conversations")),
		conversations.WithClientDirs(conversations.ClientDirs{
			AppDir:              filepath.Join(sandbox, "antigravity"),
			IDEDir:              filepath.Join(sandbox, "antigravity-ide"),
			CLIDir:              filepath.Join(sandbox, "antigravity-cli"),
			IDEGlobalStorageDir: filepath.Join(sandbox, "ide-storage"),
		}),
		conversations.WithLocalCleaner(ipcCleaner),
	)

	// 1. 非 conversations:* 通道必须返回 handled=false，不干扰 sessions:* 等既有通道
	if _, handled, err := app.handleConversationsIPC("sessions:get", nil); handled || err != nil {
		t.Fatalf("expected sessions:get to be unhandled, got handled=%v err=%v", handled, err)
	}

	// 2. conversations:status
	rawStatus, handled, err := app.handleConversationsIPC("conversations:status", nil)
	if !handled || err != nil {
		t.Fatalf("conversations:status failed: handled=%v err=%v", handled, err)
	}
	var statusResp struct {
		Success bool              `json:"success"`
		Status  hosting.HubStatus `json:"status"`
	}
	if err := json.Unmarshal([]byte(rawStatus), &statusResp); err != nil || !statusResp.Success || !statusResp.Status.Online {
		t.Fatalf("unexpected status response: %s", rawStatus)
	}

	// 3. conversations:list
	rawList, handled, err := app.handleConversationsIPC("conversations:list", []interface{}{map[string]any{"page": 1, "pageSize": 20}})
	if !handled || err != nil {
		t.Fatalf("conversations:list failed: handled=%v err=%v", handled, err)
	}
	var listResp struct {
		Success bool                     `json:"success"`
		Data    conversations.ListResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(rawList), &listResp); err != nil || !listResp.Success || listResp.Data.TotalAll != 1 {
		t.Fatalf("unexpected list response: %s", rawList)
	}
	if strings.Contains(rawList, `"projectIds":null`) {
		t.Fatalf("conversations:list returned null projectIds: %s", rawList)
	}

	// 4. conversations:select-filtered
	rawSel, handled, err := app.handleConversationsIPC("conversations:select-filtered", []interface{}{map[string]any{"skipPinned": true}})
	if !handled || err != nil {
		t.Fatalf("conversations:select-filtered failed: handled=%v err=%v", handled, err)
	}
	var selResp struct {
		Success   bool                               `json:"success"`
		Selection conversations.SelectFilteredResult `json:"selection"`
	}
	if err := json.Unmarshal([]byte(rawSel), &selResp); err != nil || !selResp.Success || len(selResp.Selection.IDs) != 1 || len(selResp.Selection.Items) != 1 {
		t.Fatalf("unexpected select-filtered response: %s", rawSel)
	}

	// 5. conversations:delete 参数校验（空 ID 返回 success=false）
	rawEmptyDel, handled, err := app.handleConversationsIPC("conversations:delete", []interface{}{map[string]any{"conversationId": ""}})
	if !handled || err != nil {
		t.Fatalf("conversations:delete empty validation failed: handled=%v err=%v", handled, err)
	}
	var errResp struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal([]byte(rawEmptyDel), &errResp); err != nil || errResp.Success || errResp.Error == "" {
		t.Fatalf("expected validation error for empty id, got: %s", rawEmptyDel)
	}

	// 6. conversations:archive
	rawArch, handled, err := app.handleConversationsIPC("conversations:archive", []interface{}{map[string]any{"conversationId": "ipc-conv-1", "archived": true}})
	if !handled || err != nil {
		t.Fatalf("conversations:archive failed: handled=%v err=%v", handled, err)
	}
	var archResp struct {
		Success bool                        `json:"success"`
		Result  conversations.ArchiveResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(rawArch), &archResp); err != nil || !archResp.Success || len(archResp.Result.UpdatedIDs) != 1 {
		t.Fatalf("unexpected archive response: %s", rawArch)
	}

	// 7. conversations:batch-delete
	rawBatch, handled, err := app.handleConversationsIPC("conversations:batch-delete", []interface{}{map[string]any{
		"conversationIds": []string{"ipc-conv-1"},
		"skipPinned":      true,
	}})
	if !handled || err != nil {
		t.Fatalf("conversations:batch-delete failed: handled=%v err=%v", handled, err)
	}
	var batchResp struct {
		Success bool                            `json:"success"`
		Result  conversations.BatchDeleteResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(rawBatch), &batchResp); err != nil || !batchResp.Success || len(batchResp.Result.DeletedIDs) != 1 {
		t.Fatalf("unexpected batch-delete response: %s", rawBatch)
	}

	// 8. conversations:source-summaries 三端统计摘要
	rawSum, handled, err := app.handleConversationsIPC("conversations:source-summaries", nil)
	if !handled || err != nil {
		t.Fatalf("conversations:source-summaries failed: handled=%v err=%v", handled, err)
	}
	var sumResp struct {
		Success   bool                          `json:"success"`
		Summaries []conversations.SourceSummary `json:"summaries"`
	}
	if err := json.Unmarshal([]byte(rawSum), &sumResp); err != nil || !sumResp.Success || len(sumResp.Summaries) != 3 {
		t.Fatalf("unexpected source-summaries response: %s", rawSum)
	}

	// 9. CLI 端列表与删除路由验证
	rawCLIList, handled, err := app.handleConversationsIPC("conversations:list", []interface{}{map[string]any{
		"source":   "cli",
		"page":     1,
		"pageSize": 20,
	}})
	if !handled || err != nil {
		t.Fatalf("CLI conversations:list failed: handled=%v err=%v", handled, err)
	}
	var cliListResp struct {
		Success bool                     `json:"success"`
		Data    conversations.ListResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(rawCLIList), &cliListResp); err != nil || !cliListResp.Success || cliListResp.Data.Source != conversations.SourceCLI || cliListResp.Data.TotalAll != 1 {
		t.Fatalf("unexpected CLI list response: %s", rawCLIList)
	}
	if strings.Contains(rawCLIList, `"projectIds":null`) {
		t.Fatalf("CLI list returned null projectIds: %s", rawCLIList)
	}

	rawCLIDel, handled, err := app.handleConversationsIPC("conversations:delete", []interface{}{map[string]any{
		"source":         "cli",
		"conversationId": "cli-ipc-1",
	}})
	if !handled || err != nil {
		t.Fatalf("CLI conversations:delete failed: handled=%v err=%v", handled, err)
	}
	var cliDelResp struct {
		Success bool                       `json:"success"`
		Result  conversations.DeleteResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(rawCLIDel), &cliDelResp); err != nil || !cliDelResp.Success || len(ipcCleaner.cleaned) != 1 || ipcCleaner.cleaned[0] != "cli-ipc-1" {
		t.Fatalf("unexpected CLI delete response: %s cleaned=%+v", rawCLIDel, ipcCleaner.cleaned)
	}
}
