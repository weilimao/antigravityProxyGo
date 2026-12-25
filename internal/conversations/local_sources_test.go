package conversations

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"antigravity-proxy/internal/hosting"
	_ "github.com/glebarez/go-sqlite"
)

func pbVarintField(fnum uint64, val uint64) []byte {
	var out []byte
	out = binary.AppendUvarint(out, (fnum<<3)|0)
	out = binary.AppendUvarint(out, val)
	return out
}

func pbBytesField(fnum uint64, payload []byte) []byte {
	var out []byte
	out = binary.AppendUvarint(out, (fnum<<3)|2)
	out = binary.AppendUvarint(out, uint64(len(payload)))
	out = append(out, payload...)
	return out
}

func pbTimestampMsg(sec, nanos int64) []byte {
	var out []byte
	out = append(out, pbVarintField(1, uint64(sec))...)
	out = append(out, pbVarintField(2, uint64(nanos))...)
	return out
}

type mockLocalCleaner struct {
	mu        sync.Mutex
	available bool
	failIDs   map[string]error
	calls     []struct {
		appDataDir string
		ids        []string
	}
}

func (m *mockLocalCleaner) Available() bool { return m.available }
func (m *mockLocalCleaner) BinaryPath() string {
	if m.available {
		return "/mock/bin/agy"
	}
	return ""
}
func (m *mockLocalCleaner) Clean(_ context.Context, appDataDir string, ids []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := append([]string(nil), ids...)
	m.calls = append(m.calls, struct {
		appDataDir string
		ids        []string
	}{appDataDir: appDataDir, ids: cp})
	for _, id := range ids {
		if err, bad := m.failIDs[id]; bad {
			return err
		}
	}
	return nil
}

func TestPBWire_ExtractCLICreateTimeAndIDEMetadata(t *testing.T) {
	// 1. CLI raw_summary field 7 -> Timestamp
	rawSummary := pbBytesField(7, pbTimestampMsg(1798166413, 500000000))
	gotCreate := extractRawSummaryCreateTime(rawSummary)
	if !strings.HasPrefix(gotCreate, "2026-12-25T02:40:13.5Z") {
		t.Fatalf("unexpected CLI createTime: %q", gotCreate)
	}

	// 2. IDE trajectory_metadata_blob: field 1.1 fallback + field 7 + field 2 Timestamp
	wsMsg := pbBytesField(1, []byte("file:///d:/demo/fallback"))
	metaBlob := append([]byte{}, pbBytesField(1, wsMsg)...)
	metaBlob = append(metaBlob, pbBytesField(2, pbTimestampMsg(1793083646, 0))...)
	metaBlob = append(metaBlob, pbBytesField(7, []byte("file:///d%3A/demo/primary"))...)
	wsURI, ideCreate := extractIDEMetadataBlob(metaBlob)
	if wsURI != "file:///d%3A/demo/primary" {
		t.Fatalf("expected primary field 7 workspace URI, got %q", wsURI)
	}
	if !strings.HasPrefix(ideCreate, "2026-10-27T") {
		t.Fatalf("unexpected IDE createTime: %q", ideCreate)
	}

	// 3. UserInputStep field 19 -> field 2 (user_response) & field 3.1 fallback
	stepPayload := pbBytesField(19, pbBytesField(2, []byte("第一行指令\n  第二行补充")))
	if got := extractUserPromptFromStepPayload(stepPayload); got != "第一行指令 第二行补充" {
		t.Fatalf("unexpected extracted user prompt: %q", got)
	}
	itemMsg := pbBytesField(1, []byte("通过 items.text 提取的提示词"))
	stepPayloadFallback := pbBytesField(19, pbBytesField(3, itemMsg))
	if got := extractUserPromptFromStepPayload(stepPayloadFallback); got != "通过 items.text 提取的提示词" {
		t.Fatalf("unexpected fallback user prompt: %q", got)
	}

	// 4. state.vscdb trajectorySummaries base64 嵌套编码解析
	innerProto := append(
		pbBytesField(1, []byte("AI Generated IDE Title")),
		pbBytesField(9, pbBytesField(1, []byte("file:///e:/repo/alpha")))...,
	)
	innerB64 := base64.StdEncoding.EncodeToString(innerProto)
	valWrap := pbBytesField(1, []byte(innerB64))
	entry := append(pbBytesField(1, []byte("ide-conv-1")), pbBytesField(2, valWrap)...)
	outerB64 := base64.StdEncoding.EncodeToString(pbBytesField(1, entry))
	hints := parseIDETrajectorySummariesBlob(outerB64)
	if hints["ide-conv-1"].Title != "AI Generated IDE Title" || hints["ide-conv-1"].WorkspaceURI != "file:///e:/repo/alpha" {
		t.Fatalf("unexpected vscdb hints: %+v", hints)
	}

	// 5. pbtxt annotation 标题解析（兼容 UTF-8 原文与八进制转义）
	if got := parseAnnotationTitle(`title:"大疆智图三维实景导入" last_user_view_time:{seconds:1}`); got != "大疆智图三维实景导入" {
		t.Fatalf("unexpected utf8 pbtxt title: %q", got)
	}
	if got := parseAnnotationTitle(`title:"\344\270\255\346\226\207\"测试\""`); got != `中文"测试"` {
		t.Fatalf("unexpected octal pbtxt title: %q", got)
	}

	// 6. 畸形/截断字节流安全无 panic
	_ = extractRawSummaryCreateTime([]byte{0xff, 0xff, 0x12, 0x7f, 0x01})
	_, _ = extractIDEMetadataBlob([]byte{0x0a, 0x50, 0x01})
	_ = extractUserPromptFromStepPayload([]byte{0x9a, 0x01, 0x60})
}

func TestValidateSafeConversationIDAndAppDataDir(t *testing.T) {
	if err := ValidateSafeConversationID("9af31b5f-fb1a-45e6-a1ad-d8b344b14578"); err != nil {
		t.Fatalf("valid uuid rejected: %v", err)
	}
	for _, bad := range []string{"", "--older-than=1d", "-y", "../escape", "a/b", "has space"} {
		if err := ValidateSafeConversationID(bad); err == nil {
			t.Fatalf("expected invalid id %q to fail", bad)
		}
	}
	if err := ValidateLocalAppDataDir("antigravity-cli"); err != nil {
		t.Fatalf("antigravity-cli should be allowed: %v", err)
	}
	if err := ValidateLocalAppDataDir("antigravity-ide"); err != nil {
		t.Fatalf("antigravity-ide should be allowed: %v", err)
	}
	if err := ValidateLocalAppDataDir("antigravity"); err == nil {
		t.Fatalf("antigravity app dir must not be accepted by local CLI cleaner")
	}
}

func createTestCLISummaryDB(t *testing.T, dbPath string, rows []struct {
	id, title, preview, mod, ws, pid, parent, appDir string
	depth                                            int
	raw                                              []byte
}) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatalf("open cli summary db: %v", err)
	}
	defer conn.Close()

	_, err = conn.Exec(`
		CREATE TABLE conversation_summaries (
			conversation_id TEXT PRIMARY KEY,
			title TEXT NOT NULL DEFAULT '',
			preview TEXT NOT NULL DEFAULT '',
			last_modified_time TEXT NOT NULL DEFAULT '',
			workspace_uris TEXT NOT NULL DEFAULT '',
			project_id TEXT NOT NULL DEFAULT '',
			parent_conversation_id TEXT NOT NULL DEFAULT '',
			nesting_depth INTEGER NOT NULL DEFAULT 0,
			app_data_dir TEXT NOT NULL DEFAULT '',
			raw_summary BLOB
		)
	`)
	if err != nil {
		t.Fatalf("create summary table: %v", err)
	}
	for _, r := range rows {
		_, err := conn.Exec(`
			INSERT INTO conversation_summaries
			(conversation_id, title, preview, last_modified_time, workspace_uris, project_id, parent_conversation_id, nesting_depth, app_data_dir, raw_summary)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, r.id, r.title, r.preview, r.mod, r.ws, r.pid, r.parent, r.depth, r.appDir, r.raw)
		if err != nil {
			t.Fatalf("insert cli summary row %s: %v", r.id, err)
		}
	}
}

func createTestIDEConvDB(t *testing.T, dbPath string, wsURI string, createSec int64, lastStepSec int64, firstPrompt string) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatalf("open ide conv db: %v", err)
	}
	defer conn.Close()

	_, err = conn.Exec(`
		CREATE TABLE trajectory_metadata_blob (id TEXT PRIMARY KEY, data BLOB);
		CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER NOT NULL, metadata BLOB, step_payload BLOB);
	`)
	if err != nil {
		t.Fatalf("create ide conv tables: %v", err)
	}

	var metaBlob []byte
	if wsURI != "" {
		metaBlob = append(metaBlob, pbBytesField(7, []byte(wsURI))...)
	}
	if createSec > 0 {
		metaBlob = append(metaBlob, pbBytesField(2, pbTimestampMsg(createSec, 0))...)
	}
	if _, err := conn.Exec(`INSERT INTO trajectory_metadata_blob (id, data) VALUES ('main', ?)`, metaBlob); err != nil {
		t.Fatalf("insert meta blob: %v", err)
	}

	var stepMeta []byte
	if lastStepSec > 0 {
		stepMeta = pbBytesField(6, pbTimestampMsg(lastStepSec, 0))
	}
	if firstPrompt != "" || len(stepMeta) > 0 {
		var stepPayload []byte
		if firstPrompt != "" {
			stepPayload = pbBytesField(19, pbBytesField(2, []byte(firstPrompt)))
		}
		if _, err := conn.Exec(`INSERT INTO steps (idx, step_type, metadata, step_payload) VALUES (0, 14, ?, ?)`, stepMeta, stepPayload); err != nil {
			t.Fatalf("insert step 0: %v", err)
		}
	}
}

func TestService_CLISourceAggregationAndDelete(t *testing.T) {
	sandbox := t.TempDir()
	projA := filepath.Join(sandbox, "workspace-cli-alpha")
	if err := os.MkdirAll(projA, 0o755); err != nil {
		t.Fatalf("mkdir projA: %v", err)
	}
	projAURI, _ := hosting.NormalizeWorkspaceURIAndPath(projA)

	cliRoot := filepath.Join(sandbox, "antigravity-cli")
	cliConvDir := filepath.Join(cliRoot, "conversations")
	cliAnnDir := filepath.Join(cliRoot, "annotations")
	if err := os.MkdirAll(cliConvDir, 0o755); err != nil {
		t.Fatalf("mkdir cli conv: %v", err)
	}
	if err := os.MkdirAll(cliAnnDir, 0o755); err != nil {
		t.Fatalf("mkdir cli ann: %v", err)
	}

	// 写入磁盘实体文件：主会话 cli-1 + wal + 2 个子会话 .pb + 无目录 cli-2
	_ = os.WriteFile(filepath.Join(cliConvDir, "cli-1.db"), make([]byte, 2000), 0o644)
	_ = os.WriteFile(filepath.Join(cliConvDir, "cli-1.db-wal"), make([]byte, 500), 0o644)
	_ = os.WriteFile(filepath.Join(cliConvDir, "cli-1-sub1.pb"), make([]byte, 300), 0o644)
	_ = os.WriteFile(filepath.Join(cliConvDir, "cli-1-sub2.pb"), make([]byte, 200), 0o644)
	_ = os.WriteFile(filepath.Join(cliConvDir, "cli-2.db"), make([]byte, 1000), 0o644)
	_ = os.WriteFile(filepath.Join(cliAnnDir, "cli-2.pbtxt"), []byte(`title:"CLI 注释标题"`), 0o644)

	wsJSON, _ := json.Marshal([]string{projAURI})
	createTestCLISummaryDB(t, filepath.Join(cliRoot, "conversation_summaries.db"), []struct {
		id, title, preview, mod, ws, pid, parent, appDir string
		depth                                            int
		raw                                              []byte
	}{
		{
			id: "cli-1", title: "CLI 工程主会话", preview: "preview-1",
			mod: "2026-12-25 02:42:33+00:00", ws: string(wsJSON), pid: "default-cli-project",
			appDir: "antigravity-cli", raw: pbBytesField(7, pbTimestampMsg(1798166400, 0)),
		},
		{
			id: "cli-1-sub1", title: "子代理1", mod: "2026-12-25 02:41:00+00:00",
			parent: "cli-1", depth: 1, appDir: "antigravity-cli",
		},
		{
			id: "cli-1-sub2", title: "子代理2", mod: "2026-12-25 02:41:30+00:00",
			parent: "cli-1", depth: 1, appDir: "antigravity-cli",
		},
		{
			id: "cli-2", title: "", preview: "",
			mod: "2026-12-24 10:00:00+00:00", ws: "", pid: "default-cli-project",
			appDir: "antigravity-cli", raw: pbBytesField(7, pbTimestampMsg(1798070400, 0)),
		},
		{
			// 磁盘不存在的幽灵记录：必须被过滤
			id: "cli-ghost", title: "已删除幽灵记录", mod: "2026-12-20 00:00:00+00:00",
			ws: string(wsJSON), appDir: "antigravity-cli",
		},
		{
			// App 同步过来的陈旧行：必须被过滤
			id: "app-stale", title: "陈旧 App 记录", mod: "2026-12-13 00:00:00+00:00",
			ws: string(wsJSON), appDir: "antigravity",
		},
	})

	cleaner := &mockLocalCleaner{
		available: true,
		failIDs:   map[string]error{"cli-2": fmt.Errorf("file locked by active agy process")},
	}

	svc := NewService(
		nil, // CLI 离线读取与删除严禁依赖运行中的 App Hub
		WithClientDirs(ClientDirs{
			AppDir: filepath.Join(sandbox, "antigravity"),
			IDEDir: filepath.Join(sandbox, "antigravity-ide"),
			CLIDir: cliRoot,
		}),
		WithLocalCleaner(cleaner),
	)

	// 1. 轻量三端摘要计数（应精确扣除子会话，返回 2 条主会话、总计 4000 字节）
	summaries := svc.GetSourceSummaries(context.Background())
	var cliSum *SourceSummary
	for i := range summaries {
		if summaries[i].Source == SourceCLI {
			cliSum = &summaries[i]
		}
	}
	if cliSum == nil || !cliSum.Exists || cliSum.Count != 2 || cliSum.TotalSizeBytes != 4000 {
		t.Fatalf("unexpected CLI source summary: %+v", cliSum)
	}

	// 2. 完整列表聚合验证
	res, err := svc.List(context.Background(), ListFilter{Source: SourceCLI, Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("CLI List failed: %v", err)
	}
	if res.Source != SourceCLI || res.TotalAll != 2 || res.TotalSizeBytes != 4000 {
		t.Fatalf("unexpected CLI ListResult totals: source=%s total=%d bytes=%d", res.Source, res.TotalAll, res.TotalSizeBytes)
	}
	if res.Capabilities.CanArchive || !res.Capabilities.CanDelete || res.Capabilities.HasPinned {
		t.Fatalf("unexpected CLI capabilities: %+v", res.Capabilities)
	}
	if len(res.Projects) != 2 {
		t.Fatalf("expected 2 CLI project groups (workspace-cli-alpha + unassigned), got %d: %+v", len(res.Projects), res.Projects)
	}
	encoded, _ := json.Marshal(res)
	if strings.Contains(string(encoded), `"projectIds":null`) {
		t.Fatalf("CLI ListResult JSON contains null projectIds: %s", string(encoded))
	}

	byID := make(map[string]ConversationItem, len(res.Items))
	for _, it := range res.Items {
		byID[it.ID] = it
	}
	if byID["cli-1"].SizeBytes != 3000 || byID["cli-1"].ProjectName != "workspace-cli-alpha" {
		t.Fatalf("cli-1 size/project mismatch (should include subagent bytes=3000): %+v", byID["cli-1"])
	}
	if byID["cli-2"].DisplayTitle != "CLI 注释标题" || byID["cli-2"].ProjectKey != UnassignedProjectKey {
		t.Fatalf("cli-2 annotation title or unassigned group mismatch: %+v", byID["cli-2"])
	}

	// 3. CLI 端严禁归档，返回明确提示
	if _, err := svc.SetArchived(context.Background(), ArchiveRequest{Source: SourceCLI, ConversationID: "cli-1", Archived: true}); err == nil {
		t.Fatalf("expected CLI SetArchived to be rejected")
	}

	// 4. 批量删除部分失败降级逐条归因：cli-1 成功、cli-2 失败、非法 ID 参数被拒绝
	batchRes, err := svc.BatchDelete(context.Background(), BatchDeleteRequest{
		Source:          SourceCLI,
		ConversationIDs: []string{"cli-1", "cli-2", "--older-than=1d"},
	})
	if err != nil {
		t.Fatalf("CLI BatchDelete failed: %v", err)
	}
	if len(batchRes.DeletedIDs) != 1 || batchRes.DeletedIDs[0] != "cli-1" || batchRes.FreedBytes != 3000 {
		t.Fatalf("expected cli-1 deleted with 3000 freed bytes, got %+v", batchRes)
	}
	if len(batchRes.FailedItems) != 2 {
		t.Fatalf("expected 2 failed items (cli-2 locked + invalid flag id), got %+v", batchRes.FailedItems)
	}

	// 确认快照缓存已即时剔除 cli-1
	afterDel, err := svc.List(context.Background(), ListFilter{Source: SourceCLI})
	if err != nil || !afterDel.FromCache || afterDel.TotalAll != 1 || afterDel.Items[0].ID != "cli-2" {
		t.Fatalf("expected only cli-2 remaining in CLI cache, got err=%v res=%+v", err, afterDel)
	}
}

func TestService_IDESourceAggregationIncrementalCacheAndDelete(t *testing.T) {
	sandbox := t.TempDir()
	projIDE := filepath.Join(sandbox, "workspace-ide-beta")
	if err := os.MkdirAll(projIDE, 0o755); err != nil {
		t.Fatalf("mkdir projIDE: %v", err)
	}
	projIDEURI, _ := hosting.NormalizeWorkspaceURIAndPath(projIDE)

	ideRoot := filepath.Join(sandbox, "antigravity-ide")
	ideConvDir := filepath.Join(ideRoot, "conversations")
	ideGlobalStorage := filepath.Join(sandbox, "ide-globalStorage")
	if err := os.MkdirAll(ideConvDir, 0o755); err != nil {
		t.Fatalf("mkdir ide conv: %v", err)
	}
	if err := os.MkdirAll(ideGlobalStorage, 0o755); err != nil {
		t.Fatalf("mkdir ide globalStorage: %v", err)
	}

	// 创建 2 个真实 IDE 会话 .db、1 个 .done 标记及 1 个被触碰过新 mtime 的 .db-shm（回归校验：.db-shm 不得污染 updateTime）
	createTestIDEConvDB(t, filepath.Join(ideConvDir, "ide-1.db"), projIDEURI, 1793083646, 1793093889, "首条提问会被 state.vscdb 标题覆盖")
	createTestIDEConvDB(t, filepath.Join(ideConvDir, "ide-2.db"), projIDEURI, 1793000000, 1793005000, "把订单接口改成并发校验")
	_ = os.WriteFile(filepath.Join(ideConvDir, ".ide-1.done"), nil, 0o644)
	_ = os.WriteFile(filepath.Join(ideConvDir, "ide-2.db-shm"), make([]byte, 32768), 0o644)

	// 写入 IDE storage.json 标记 projIDE 为打开中
	storageJSON := map[string]any{
		"windowsState": map[string]any{
			"openedWindows": []map[string]any{{"folder": projIDEURI}},
		},
	}
	sjBytes, _ := json.Marshal(storageJSON)
	_ = os.WriteFile(filepath.Join(ideGlobalStorage, "storage.json"), sjBytes, 0o644)

	// 写入 IDE state.vscdb 提供 ide-1 的 AI 生成标题
	vscdbPath := filepath.Join(ideGlobalStorage, "state.vscdb")
	vscConn, err := sql.Open("sqlite", "file:"+filepath.ToSlash(vscdbPath))
	if err != nil {
		t.Fatalf("open state.vscdb: %v", err)
	}
	_, _ = vscConn.Exec(`CREATE TABLE ItemTable (key TEXT PRIMARY KEY, value TEXT)`)
	innerProto := pbBytesField(1, []byte("IDE AI Summary Title"))
	innerB64 := base64.StdEncoding.EncodeToString(innerProto)
	entry := append(pbBytesField(1, []byte("ide-1")), pbBytesField(2, pbBytesField(1, []byte(innerB64)))...)
	outerB64 := base64.StdEncoding.EncodeToString(pbBytesField(1, entry))
	_, _ = vscConn.Exec(`INSERT INTO ItemTable (key, value) VALUES ('antigravityUnifiedStateSync.trajectorySummaries', ?)`, outerB64)
	_ = vscConn.Close()

	cleaner := &mockLocalCleaner{available: true}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	svc := NewService(
		nil,
		WithClientDirs(ClientDirs{
			AppDir:              filepath.Join(sandbox, "antigravity"),
			IDEDir:              ideRoot,
			CLIDir:              filepath.Join(sandbox, "antigravity-cli"),
			IDEGlobalStorageDir: ideGlobalStorage,
		}),
		WithLocalCleaner(cleaner),
		WithNowFunc(func() time.Time { return now }),
	)

	res, err := svc.List(context.Background(), ListFilter{Source: SourceIDE, Page: 1, PageSize: 20})
	if err != nil {
		t.Fatalf("IDE List failed: %v", err)
	}
	if res.Source != SourceIDE || res.TotalAll != 2 || len(res.Projects) != 1 {
		t.Fatalf("unexpected IDE list: source=%s total=%d projects=%+v", res.Source, res.TotalAll, res.Projects)
	}
	if !res.Projects[0].IsOpen || !res.Projects[0].PathExists || res.Projects[0].Name != "workspace-ide-beta" {
		t.Fatalf("expected IDE project open & existing: %+v", res.Projects[0])
	}

	byID := make(map[string]ConversationItem, len(res.Items))
	for _, it := range res.Items {
		byID[it.ID] = it
	}
	if byID["ide-1"].DisplayTitle != "IDE AI Summary Title" {
		t.Fatalf("expected ide-1 title from state.vscdb, got %q", byID["ide-1"].DisplayTitle)
	}
	if byID["ide-2"].DisplayTitle != "把订单接口改成并发校验" {
		t.Fatalf("expected ide-2 fallback title from step 0 prompt, got %q", byID["ide-2"].DisplayTitle)
	}
	if !strings.HasPrefix(byID["ide-2"].UpdateTime, "2026-10-26T") {
		t.Fatalf("expected ide-2 updateTime from last step metadata (not .db-shm mtime), got %q", byID["ide-2"].UpdateTime)
	}

	// 验证增量元数据缓存已写入两条记录，且 ForceRefresh 时保留复用
	svc.ideMetaMu.RLock()
	cachedMetaCount := len(svc.ideMetaCache)
	svc.ideMetaMu.RUnlock()
	if cachedMetaCount != 2 {
		t.Fatalf("expected 2 entries in ideMetaCache, got %d", cachedMetaCount)
	}

	if _, err := svc.List(context.Background(), ListFilter{Source: SourceIDE, ForceRefresh: true}); err != nil {
		t.Fatalf("IDE ForceRefresh failed: %v", err)
	}

	// 单条删除 ide-1 验证调用 agy --app_data_dir=antigravity-ide 并同步清理两层缓存
	delRes, err := svc.Delete(context.Background(), DeleteRequest{Source: SourceIDE, ConversationID: "ide-1"})
	if err != nil || delRes.ConversationID != "ide-1" || delRes.FreedBytes <= 0 {
		t.Fatalf("IDE single delete failed: err=%v res=%+v", err, delRes)
	}
	if len(cleaner.calls) != 1 || cleaner.calls[0].appDataDir != "antigravity-ide" || cleaner.calls[0].ids[0] != "ide-1" {
		t.Fatalf("unexpected cleaner calls: %+v", cleaner.calls)
	}
	svc.ideMetaMu.RLock()
	_, stillInMetaCache := svc.ideMetaCache["ide-1"]
	svc.ideMetaMu.RUnlock()
	if stillInMetaCache {
		t.Fatalf("expected ide-1 evicted from ideMetaCache after delete")
	}

	// 当 agy 清理器不可用时，Capabilities.CanDelete=false 且删除拒绝
	cleaner.available = false
	resRO, err := svc.List(context.Background(), ListFilter{Source: SourceIDE})
	if err != nil || resRO.Capabilities.CanDelete || resRO.Capabilities.CleanerAvailable {
		t.Fatalf("expected read-only capabilities when cleaner unavailable: err=%v caps=%+v", err, resRO.Capabilities)
	}
	if _, err := svc.Delete(context.Background(), DeleteRequest{Source: SourceIDE, ConversationID: "ide-2"}); err == nil {
		t.Fatalf("expected IDE delete to fail when agy cleaner unavailable")
	}
}
