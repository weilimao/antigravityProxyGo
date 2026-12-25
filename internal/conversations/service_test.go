package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"antigravity-proxy/internal/hosting"
)

type mockHubBridge struct {
	mu          sync.Mutex
	inst        *hosting.HubInstance
	status      hosting.HubStatus
	projects    []hosting.RegisteredProject
	workspaces  []hosting.WorkspaceProject
	discoverErr error
	cancelErr   error
	cancelled   []string
}

func (m *mockHubBridge) DiscoverHub(_ context.Context) (*hosting.HubInstance, error) {
	if m.discoverErr != nil {
		return nil, m.discoverErr
	}
	cp := *m.inst
	return &cp, nil
}

func (m *mockHubBridge) GetHubStatus(_ context.Context) hosting.HubStatus {
	return m.status
}

func (m *mockHubBridge) ListRegisteredProjects(_ context.Context) ([]hosting.RegisteredProject, error) {
	out := make([]hosting.RegisteredProject, len(m.projects))
	copy(out, m.projects)
	return out, nil
}

func (m *mockHubBridge) ListWorkspaces(_ context.Context) ([]hosting.WorkspaceProject, error) {
	out := make([]hosting.WorkspaceProject, len(m.workspaces))
	copy(out, m.workspaces)
	return out, nil
}

func (m *mockHubBridge) CancelCascade(_ context.Context, cascadeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancelErr != nil {
		return m.cancelErr
	}
	m.cancelled = append(m.cancelled, cascadeID)
	return nil
}

func mustServerPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	return p
}

func toEncodedBackslashURI(localPath string) string {
	// 构造类似 Antigravity 实测的 file:///d%3A%5C... 编码形式
	clean := filepath.Clean(localPath)
	if len(clean) >= 2 && clean[1] == ':' {
		drive := strings.ToLower(clean[:1])
		rest := strings.ReplaceAll(clean[2:], `\`, `%5C`)
		rest = strings.ReplaceAll(rest, `/`, `%5C`)
		return "file:///" + drive + "%3A" + rest
	}
	return "file://" + filepath.ToSlash(clean)
}

func TestAggregateProjects_MergeDuplicatePathAndKeepVirtualAndMissing(t *testing.T) {
	existingDir := t.TempDir()
	existingSub := filepath.Join(existingDir, "ruida-asset-service")
	if err := os.MkdirAll(existingSub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	missingSub := filepath.Join(existingDir, "deleted-legacy-repo")
	convDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(convDir, "c-1.db"), make([]byte, 1024), 0o644); err != nil {
		t.Fatalf("write db: %v", err)
	}

	canonicalURI, _ := hosting.NormalizeWorkspaceURIAndPath(existingSub)
	missingURI, _ := hosting.NormalizeWorkspaceURIAndPath(missingSub)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != conversationServicePrefix+"ListConversations" {
			http.NotFound(w, r)
			return
		}
		resp := map[string]any{
			"conversations": []map[string]any{
				{
					"id":       "c-1",
					"metadata": map[string]any{"createTime": "2026-12-20T08:00:00Z", "projectId": "p-win-bs"},
					"state":    map[string]any{"summary": "修复资产接口", "runState": RunStateIdle, "updateTime": "2026-12-21T08:00:00Z"},
				},
				{
					"id":       "c-2",
					"metadata": map[string]any{"createTime": "2026-12-22T08:00:00Z", "projectId": "p-win-slash"},
					"state":    map[string]any{"summary": "重构权限拦截", "runState": RunStateIdle, "updateTime": "2026-12-22T09:00:00Z"},
				},
				{
					"id":       "c-missing",
					"metadata": map[string]any{"createTime": "2026-11-01T08:00:00Z", "projectId": "p-missing"},
					"state":    map[string]any{"summary": "旧项目记录", "runState": RunStateIdle, "updateTime": "2026-11-02T08:00:00Z"},
				},
				{
					"id":       "c-virtual",
					"metadata": map[string]any{"createTime": "2026-12-10T08:00:00Z", "projectId": "outside-of-project"},
					"state":    map[string]any{"summary": "临时对话", "runState": RunStateIdle},
				},
				{
					"id":       "c-unassigned",
					"metadata": map[string]any{"createTime": "2026-10-01T08:00:00Z"},
					"state":    map[string]any{"summary": "无归属旧会话", "runState": RunStateIdle},
				},
				{
					"id":       "c-orphan",
					"metadata": map[string]any{"createTime": "2026-10-05T08:00:00Z", "projectId": "orphan-proj-999"},
					"state":    map[string]any{"summary": "孤儿项目会话", "runState": RunStateIdle},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)

	hub := &mockHubBridge{
		inst: &hosting.HubInstance{
			HTTPPort:  mustServerPort(t, srv),
			CSRFToken: "tok-1",
			LSVersion: "2.43.1",
		},
		status: hosting.HubStatus{Online: true, Port: mustServerPort(t, srv), Version: "2.43.1"},
		projects: []hosting.RegisteredProject{
			{ID: "p-win-bs", Name: existingSub, FolderURIs: []string{toEncodedBackslashURI(existingSub)}},
			{ID: "p-win-slash", Name: "ruida-asset-service", FolderURIs: []string{canonicalURI}},
			{ID: "p-missing", Name: "deleted-legacy-repo", FolderURIs: []string{missingURI}},
			{ID: "outside-of-project", Name: "Outside of Project", FolderURIs: nil},
		},
		workspaces: []hosting.WorkspaceProject{
			{URI: canonicalURI, Path: existingSub, Name: "ruida-asset-service", IsOpen: true},
		},
	}

	svc := NewService(
		hub,
		WithHTTPClient(srv.Client()),
		WithConversationsDir(convDir),
		WithTaskRefProvider(func() (map[string]string, error) {
			return map[string]string{"c-1": "夜间巡检任务"}, nil
		}),
	)

	res, err := svc.List(context.Background(), ListFilter{Page: 1, PageSize: 50})
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if res.TotalAll != 6 {
		t.Fatalf("expected 6 conversations, got %d", res.TotalAll)
	}
	if len(res.Projects) != 5 {
		t.Fatalf("expected 5 aggregated projects (merged path, missing path, virtual, orphan, unassigned), got %d: %+v", len(res.Projects), res.Projects)
	}

	var mergedProj, missingProj, virtualProj, unassignedProj, orphanProj *ProjectGroup
	for i := range res.Projects {
		p := &res.Projects[i]
		switch {
		case p.Name == "ruida-asset-service":
			mergedProj = p
		case p.Name == "deleted-legacy-repo":
			missingProj = p
		case p.Key == "proj:outside-of-project":
			virtualProj = p
		case p.Key == UnassignedProjectKey:
			unassignedProj = p
		case p.Key == "proj:orphan-proj-999":
			orphanProj = p
		}
	}

	if mergedProj == nil || len(mergedProj.ProjectIDs) != 2 || mergedProj.ConversationCount != 2 || !mergedProj.PathExists || !mergedProj.IsOpen || mergedProj.TotalSizeBytes != 1024 {
		t.Fatalf("merged project mismatch: %+v", mergedProj)
	}
	if missingProj == nil || missingProj.PathExists || missingProj.ConversationCount != 1 {
		t.Fatalf("missing project should be kept with pathExists=false: %+v", missingProj)
	}
	if virtualProj == nil || !virtualProj.IsVirtual || virtualProj.ConversationCount != 1 {
		t.Fatalf("virtual project mismatch: %+v", virtualProj)
	}
	if unassignedProj == nil || !unassignedProj.IsUnassigned || unassignedProj.ConversationCount != 1 || unassignedProj.ProjectIDs == nil {
		t.Fatalf("unassigned project mismatch or nil projectIds: %+v", unassignedProj)
	}
	if orphanProj == nil || orphanProj.ConversationCount != 1 {
		t.Fatalf("orphan project mismatch: %+v", orphanProj)
	}

	// 回归防呆：所有分组的 projectIds 必须序列化为 JSON 数组 []，严禁出现 null 导致前端侧边栏崩溃
	encoded, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal ListResult: %v", err)
	}
	if strings.Contains(string(encoded), `"projectIds":null`) {
		t.Fatalf("ListResult JSON contains null projectIds: %s", string(encoded))
	}

	// 验证托管任务引用标注与缺失 updateTime 回退 createTime
	byID := make(map[string]ConversationItem, len(res.Items))
	for _, it := range res.Items {
		byID[it.ID] = it
	}
	if byID["c-1"].HostingTaskName != "夜间巡检任务" {
		t.Fatalf("expected c-1 hostingTaskName='夜间巡检任务', got %q", byID["c-1"].HostingTaskName)
	}
	if byID["c-virtual"].EffectiveUpdateTime != "2026-12-10T08:00:00Z" {
		t.Fatalf("expected missing updateTime to fallback to createTime, got %q", byID["c-virtual"].EffectiveUpdateTime)
	}
}

func TestFilterAndSortConversations_TimeFieldFallbackAndRange(t *testing.T) {
	items := []ConversationItem{
		{
			ID:                  "a",
			Title:               "老会话",
			ProjectKey:          "p1",
			CreateTime:          "2026-10-01T00:00:00Z",
			UpdateTime:          "2026-12-24T12:00:00Z",
			EffectiveUpdateTime: "2026-12-24T12:00:00Z",
			RunState:            RunStateIdle,
			SizeBytes:           500,
		},
		{
			ID:                  "b",
			Summary:             "无更新时间回退测试",
			ProjectKey:          "p1",
			CreateTime:          "2026-12-15T02:00:00Z",
			UpdateTime:          "",
			EffectiveUpdateTime: EffectiveUpdateTime("", "2026-12-15T02:00:00Z"),
			RunState:            RunStateRunning,
			IsRunning:           true,
			Archived:            true,
			SizeBytes:           2000,
		},
		{
			ID:                  "c",
			Title:               "最近新建",
			ProjectKey:          "p2",
			CreateTime:          "2026-12-20T00:00:00Z",
			UpdateTime:          "2026-12-20T01:00:00Z",
			EffectiveUpdateTime: "2026-12-20T01:00:00Z",
			RunState:            RunStateIdle,
			SizeBytes:           1000,
		},
	}

	// 1. 按更新时间（含跨时区 +08:00 闭区间比较）
	got, bytesSum, err := FilterAndSort(items, ListFilter{
		TimeField: "updated",
		StartTime: "2026-12-15T10:00:00+08:00", // 精确等于 2026-12-15T02:00:00Z
		EndTime:   "2026-12-24T12:00:00Z",
		SortBy:    "size_desc",
	})
	if err != nil {
		t.Fatalf("FilterAndSort failed: %v", err)
	}
	if len(got) != 3 || bytesSum != 3500 {
		t.Fatalf("expected 3 items and 3500 bytes, got %d / %d", len(got), bytesSum)
	}
	if got[0].ID != "b" || got[1].ID != "c" || got[2].ID != "a" {
		t.Fatalf("unexpected size_desc order: %v, %v, %v", got[0].ID, got[1].ID, got[2].ID)
	}

	// 2. 按创建时间筛选应排除创建于 10 月的 a
	gotCreated, _, err := FilterAndSort(items, ListFilter{
		TimeField: "created",
		StartTime: "2026-12-01T00:00:00Z",
		SortBy:    "created_asc",
	})
	if err != nil {
		t.Fatalf("FilterAndSort created failed: %v", err)
	}
	if len(gotCreated) != 2 || gotCreated[0].ID != "b" || gotCreated[1].ID != "c" {
		t.Fatalf("unexpected created_asc result: %+v", gotCreated)
	}

	// 3. 叠加项目/运行态/归档/关键词过滤
	gotStrict, _, err := FilterAndSort(items, ListFilter{
		ProjectKey:    "p1",
		RunState:      "running",
		ArchiveFilter: "archived",
		Keyword:       "回退",
	})
	if err != nil || len(gotStrict) != 1 || gotStrict[0].ID != "b" {
		t.Fatalf("expected only item b, got err=%v items=%+v", err, gotStrict)
	}

	// 4. 非法时间参数报错
	if _, _, err := FilterAndSort(items, ListFilter{StartTime: "not-a-time"}); err == nil {
		t.Fatalf("expected invalid timestamp error")
	}

	// 5. 分页越界自动回退至有效末页
	paged, actualPage, pageSize := Paginate(items, 99, 2)
	if actualPage != 2 || pageSize != 2 || len(paged) != 1 || paged[0].ID != "c" {
		t.Fatalf("unexpected pagination clamp: page=%d size=%d len=%d", actualPage, pageSize, len(paged))
	}
}

func TestService_ListPaginationCacheAndDiskSize(t *testing.T) {
	var rpcHits atomic.Int64
	return404 := atomic.Bool{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Connect-Protocol-Version") != "1" || r.Header.Get("x-antigravity-csrf-token") != "secret-csrf" {
			http.Error(w, "missing connect headers", http.StatusForbidden)
			return
		}
		if return404.Load() {
			http.Error(w, `{"code":"unimplemented","message":"unknown service"}`, http.StatusNotFound)
			return
		}
		if r.URL.Path != conversationServicePrefix+"ListConversations" {
			http.NotFound(w, r)
			return
		}
		rpcHits.Add(1)
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		token, _ := req["pageToken"].(string)
		if token == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"conversations": []map[string]any{
					{
						"id":       "conv-p1",
						"metadata": map[string]any{"createTime": "2026-12-20T00:00:00Z"},
						"state":    map[string]any{"summary": "页1会话", "runState": RunStateIdle, "updateTime": "2026-12-21T00:00:00Z"},
					},
				},
				"nextPageToken": "page-2",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"conversations": []map[string]any{
				{
					"id":       "conv-p2",
					"metadata": map[string]any{"createTime": "2026-12-22T00:00:00Z"},
					"state":    map[string]any{"summary": "页2会话", "runState": RunStateIdle, "updateTime": "2026-12-23T00:00:00Z"},
				},
			},
			"nextPageToken": "",
		})
	}))
	t.Cleanup(srv.Close)

	convDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(convDir, "conv-p1.db"), make([]byte, 1000), 0o644)
	_ = os.WriteFile(filepath.Join(convDir, "conv-p1.db-wal"), make([]byte, 250), 0o644)
	_ = os.WriteFile(filepath.Join(convDir, "conv-p1.db-shm"), make([]byte, 50), 0o644)

	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	hub := &mockHubBridge{
		inst:   &hosting.HubInstance{HTTPPort: mustServerPort(t, srv), CSRFToken: "secret-csrf", LSVersion: "2.43.1"},
		status: hosting.HubStatus{Online: true, Port: mustServerPort(t, srv), Version: "2.43.1"},
	}

	svc := NewService(
		hub,
		WithHTTPClient(srv.Client()),
		WithConversationsDir(convDir),
		WithNowFunc(func() time.Time { return now }),
		WithSnapshotTTL(60*time.Second),
	)

	// 首次拉取翻 2 页
	res1, err := svc.List(context.Background(), ListFilter{})
	if err != nil {
		t.Fatalf("first List failed: %v", err)
	}
	if res1.FromCache || res1.TotalAll != 2 || rpcHits.Load() != 2 {
		t.Fatalf("expected 2 items & 2 rpc hits, got fromCache=%v total=%d hits=%d", res1.FromCache, res1.TotalAll, rpcHits.Load())
	}
	if res1.TotalSizeBytes != 1300 {
		t.Fatalf("expected .db+.db-wal+.db-shm = 1300 bytes, got %d", res1.TotalSizeBytes)
	}

	// 二次查询命中缓存
	res2, err := svc.List(context.Background(), ListFilter{Keyword: "页1"})
	if err != nil {
		t.Fatalf("cached List failed: %v", err)
	}
	if !res2.FromCache || res2.TotalFiltered != 1 || rpcHits.Load() != 2 {
		t.Fatalf("expected cache hit without new rpc, got fromCache=%v filtered=%d hits=%d", res2.FromCache, res2.TotalFiltered, rpcHits.Load())
	}

	// ForceRefresh 强制穿透缓存
	res3, err := svc.List(context.Background(), ListFilter{ForceRefresh: true})
	if err != nil {
		t.Fatalf("force refresh failed: %v", err)
	}
	if res3.FromCache || rpcHits.Load() != 4 {
		t.Fatalf("expected fresh fetch with 4 total hits, got fromCache=%v hits=%d", res3.FromCache, rpcHits.Load())
	}

	// 404 / unimplemented 友好版本提示
	return404.Store(true)
	_, err = svc.List(context.Background(), ListFilter{ForceRefresh: true})
	if err == nil || !strings.Contains(err.Error(), "不支持本地会话管理接口") {
		t.Fatalf("expected friendly version unsupported error, got: %v", err)
	}
}

func TestService_DeleteAndBatchDeleteSafetyGuards(t *testing.T) {
	var deletedMu sync.Mutex
	deletedSet := make(map[string]bool)
	archivedSet := make(map[string]bool)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case conversationServicePrefix + "ListConversations":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"conversations": []map[string]any{
					{
						"id":       "idle-1",
						"metadata": map[string]any{"createTime": "2026-12-01T00:00:00Z"},
						"state":    map[string]any{"summary": "普通会话1", "runState": RunStateIdle, "updateTime": "2026-12-01T01:00:00Z"},
					},
					{
						"id":          "pinned-1",
						"metadata":    map[string]any{"createTime": "2026-12-02T00:00:00Z"},
						"annotations": map[string]any{"title": "重要置顶", "pinned": true},
						"state":       map[string]any{"summary": "置顶摘要", "runState": RunStateIdle, "updateTime": "2026-12-02T01:00:00Z"},
					},
					{
						"id":       "running-1",
						"metadata": map[string]any{"createTime": "2026-12-25T00:00:00Z"},
						"state":    map[string]any{"summary": "执行中会话", "runState": RunStateRunning, "updateTime": "2026-12-25T01:00:00Z"},
					},
					{
						"id":       "fail-1",
						"metadata": map[string]any{"createTime": "2026-12-03T00:00:00Z"},
						"state":    map[string]any{"summary": "会报错的会话", "runState": RunStateIdle, "updateTime": "2026-12-03T01:00:00Z"},
					},
				},
			})
		case conversationServicePrefix + "DeleteConversation":
			var body struct {
				ConversationID string `json:"conversationId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.ConversationID == "fail-1" {
				http.Error(w, "internal lock error", http.StatusInternalServerError)
				return
			}
			deletedMu.Lock()
			deletedSet[body.ConversationID] = true
			deletedMu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		case conversationServicePrefix + "UpdateConversation":
			var body struct {
				ConversationID string `json:"conversationId"`
				Annotations    struct {
					Archived bool `json:"archived"`
				} `json:"annotations"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			deletedMu.Lock()
			archivedSet[body.ConversationID] = body.Annotations.Archived
			deletedMu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	convDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(convDir, "idle-1.db"), make([]byte, 2048), 0o644)
	_ = os.WriteFile(filepath.Join(convDir, "running-1.db"), make([]byte, 4096), 0o644)

	hub := &mockHubBridge{
		inst:   &hosting.HubInstance{HTTPPort: mustServerPort(t, srv), CSRFToken: "tok", LSVersion: "2.43.1"},
		status: hosting.HubStatus{Online: true, Port: mustServerPort(t, srv), Version: "2.43.1"},
	}

	svc := NewService(
		hub,
		WithHTTPClient(srv.Client()),
		WithConversationsDir(convDir),
		WithCancelWaitDuration(0),
	)

	// 预热缓存
	if _, err := svc.List(context.Background(), ListFilter{}); err != nil {
		t.Fatalf("warmup list failed: %v", err)
	}

	// 1. SelectFiltered 跳过运行中与置顶，并返回逐条轻量元数据供前端局部反选重算体积
	sel, err := svc.SelectFiltered(context.Background(), SelectFilteredRequest{SkipPinned: true})
	if err != nil {
		t.Fatalf("SelectFiltered failed: %v", err)
	}
	if len(sel.IDs) != 2 || len(sel.Items) != 2 || sel.SkippedRunningCount != 1 || sel.SkippedPinnedCount != 1 {
		t.Fatalf("unexpected selection result: %+v", sel)
	}
	var sumMetaBytes int64
	for _, m := range sel.Items {
		sumMetaBytes += m.SizeBytes
	}
	if sumMetaBytes != sel.TotalSizeBytes || sel.TotalSizeBytes != 2048 {
		t.Fatalf("selection item meta bytes mismatch: sum=%d total=%d", sumMetaBytes, sel.TotalSizeBytes)
	}

	// 2. 单条删除运行中会话（默认拒绝）
	if _, err := svc.Delete(context.Background(), DeleteRequest{ConversationID: "running-1", CancelRunning: false}); err == nil {
		t.Fatalf("expected running conversation delete to be blocked when cancelRunning=false")
	}

	// 3. 批量删除：默认跳过 running-1 和 pinned-1，成功删 idle-1，fail-1 记录失败
	batchRes, err := svc.BatchDelete(context.Background(), BatchDeleteRequest{
		ConversationIDs: []string{"idle-1", "pinned-1", "running-1", "fail-1", "idle-1"},
		CancelRunning:   false,
		SkipPinned:      true,
	})
	if err != nil {
		t.Fatalf("BatchDelete failed: %v", err)
	}
	if len(batchRes.DeletedIDs) != 1 || batchRes.DeletedIDs[0] != "idle-1" {
		t.Fatalf("expected deletedIds=[idle-1], got %+v", batchRes.DeletedIDs)
	}
	if len(batchRes.SkippedItems) != 2 {
		t.Fatalf("expected 2 skipped items (running+pinned), got %+v", batchRes.SkippedItems)
	}
	if len(batchRes.FailedItems) != 1 || batchRes.FailedItems[0].ID != "fail-1" {
		t.Fatalf("expected 1 failed item fail-1, got %+v", batchRes.FailedItems)
	}
	if batchRes.FreedBytes != 2048 {
		t.Fatalf("expected freedBytes=2048, got %d", batchRes.FreedBytes)
	}

	// 4. 归档并校验内存快照同步
	archRes, err := svc.SetArchived(context.Background(), ArchiveRequest{ConversationID: "pinned-1", Archived: true})
	if err != nil || len(archRes.UpdatedIDs) != 1 || !archivedSet["pinned-1"] {
		t.Fatalf("SetArchived failed: err=%v res=%+v", err, archRes)
	}
	afterArch, err := svc.List(context.Background(), ListFilter{ArchiveFilter: "archived"})
	if err != nil || !afterArch.FromCache || afterArch.TotalFiltered != 1 || afterArch.Items[0].ID != "pinned-1" {
		t.Fatalf("expected pinned-1 archived in cache, got err=%v res=%+v", err, afterArch)
	}

	// 5. 允许先中止再删除运行中会话
	delRunning, err := svc.Delete(context.Background(), DeleteRequest{ConversationID: "running-1", CancelRunning: true})
	if err != nil || delRunning.FreedBytes != 4096 {
		t.Fatalf("Delete with CancelRunning failed: err=%v res=%+v", err, delRunning)
	}
	if len(hub.cancelled) != 1 || hub.cancelled[0] != "running-1" {
		t.Fatalf("expected CancelCascade(running-1), got %+v", hub.cancelled)
	}

	// 确认缓存已即时剔除 idle-1 与 running-1
	finalList, err := svc.List(context.Background(), ListFilter{})
	if err != nil || !finalList.FromCache || finalList.TotalAll != 2 {
		t.Fatalf("expected 2 remaining cached items after deletions, got err=%v total=%d", err, finalList.TotalAll)
	}
	if !deletedSet["idle-1"] || !deletedSet["running-1"] {
		t.Fatalf("expected RPC deletions recorded for idle-1 and running-1, got %+v", deletedSet)
	}
	_ = fmt.Sprintf("verified")
}
