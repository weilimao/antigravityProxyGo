package hostingmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"antigravity-proxy/internal/db"
	"antigravity-proxy/internal/hosting"
)

type stubHostingService struct {
	workspaces   []hosting.WorkspaceProject
	models       []hosting.ModelOption
	runner       hosting.PreScriptRunner
	notifyCount  atomic.Int32
	triggeredID  atomic.Int64
	logsRecorded []string
}

func newStubHostingService() *stubHostingService {
	return &stubHostingService{
		workspaces: []hosting.WorkspaceProject{
			{URI: "file:///e:/GPT/demo", Path: `e:\GPT\demo`, Name: "demo", Source: "open", IsOpen: true},
		},
		models: []hosting.ModelOption{
			{Label: "Gemini 3 Pro", ModelID: "MODEL_GEMINI_3_PRO"},
		},
		runner: hosting.NewGojaPreScriptRunner(nil, 5*time.Second),
	}
}

func (s *stubHostingService) ListWorkspaces(ctx context.Context) ([]hosting.WorkspaceProject, error) {
	return s.workspaces, nil
}

func (s *stubHostingService) ListModels(ctx context.Context) ([]hosting.ModelOption, error) {
	return s.models, nil
}

func (s *stubHostingService) ListTasks() ([]db.HostingTask, error) {
	return db.ListHostingTasks()
}

func (s *stubHostingService) GetTask(id int64) (*db.HostingTask, error) {
	return db.GetHostingTask(id)
}

func (s *stubHostingService) SaveTask(task *db.HostingTask) error {
	return db.SaveHostingTask(task)
}

func (s *stubHostingService) ListLogs(limit, offset int) ([]db.HostingRunLog, int, error) {
	return db.ListHostingRunLogs(limit, offset)
}

func (s *stubHostingService) TestPreScript(ctx context.Context, script string, input hosting.PreScriptContext) hosting.PreScriptResult {
	return s.runner.Run(ctx, script, input)
}

func (s *stubHostingService) RunTaskNow(id int64) error {
	s.triggeredID.Store(id)
	return nil
}

func (s *stubHostingService) ToggleTask(id int64, enabled bool) error {
	return db.ToggleHostingTask(id, enabled, nil)
}

func (s *stubHostingService) NotifyUpdated() {
	s.notifyCount.Add(1)
}

func (s *stubHostingService) Logf(format string, args ...any) {
	s.logsRecorded = append(s.logsRecorded, format)
}

func TestMCPProtocol_InitializeToolsAndResources(t *testing.T) {
	svc := newStubHostingService()
	d := NewDispatcher(svc, "1.9.0")

	// 1. initialize
	initRaw, isNotify, err := d.HandleRaw(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`))
	if err != nil || isNotify {
		t.Fatalf("initialize failed: notify=%v err=%v", isNotify, err)
	}
	var initResp struct {
		Result struct {
			ProtocolVersion string         `json:"protocolVersion"`
			ServerInfo      map[string]any `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(initRaw, &initResp); err != nil {
		t.Fatalf("decode init response: %v", err)
	}
	if initResp.Result.ProtocolVersion != "2025-03-26" {
		t.Fatalf("expected protocolVersion 2025-03-26, got %s", initResp.Result.ProtocolVersion)
	}

	// 2. notifications/initialized -> notification (no response)
	notifRaw, isNotify, err := d.HandleRaw(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if err != nil || !isNotify || len(notifRaw) != 0 {
		t.Fatalf("expected notification without response, got notify=%v len=%d err=%v", isNotify, len(notifRaw), err)
	}

	// 3. resources/read hosting://guide/prescript
	resRaw, _, err := d.HandleRaw(context.Background(), []byte(`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"hosting://guide/prescript"}}`))
	if err != nil {
		t.Fatalf("resources/read failed: %v", err)
	}
	if !strings.Contains(string(resRaw), "http.get") || !strings.Contains(string(resRaw), "ctx.workspacePath") {
		t.Fatalf("expected sandbox API guide in resource output, got %s", string(resRaw))
	}

	// 4. prompts/get write-hosting-prescript
	promptRaw, _, err := d.HandleRaw(context.Background(), []byte(`{"jsonrpc":"2.0","id":3,"method":"prompts/get","params":{"name":"write-hosting-prescript","arguments":{"requirement":"有新Bug单才派发","taskId":"1"}}}`))
	if err != nil {
		t.Fatalf("prompts/get failed: %v", err)
	}
	if !strings.Contains(string(promptRaw), "hosting_test_prescript") {
		t.Fatalf("expected prompt guidance mentioning hosting_test_prescript, got %s", string(promptRaw))
	}
}

func TestMCPTools_WriteTestAndSavePreScriptE2E(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	svc := newStubHostingService()
	d := NewDispatcher(svc, "1.9.0")

	// 1. 先创建一条初始未配置前置脚本的托管任务
	task := &db.HostingTask{
		Name:            "Bug Sweep",
		WorkspaceURI:    "file:///e:/GPT/demo",
		WorkspacePath:   `e:\GPT\demo`,
		Prompt:          "Fix bugs",
		ScheduleType:    "interval",
		IntervalSeconds: 1800,
		Enabled:         true,
	}
	if err := db.SaveHostingTask(task); err != nil {
		t.Fatalf("SaveHostingTask failed: %v", err)
	}
	defer func() {
		_ = db.DeleteHostingTask(task.ID)
		_ = db.ClearHostingRunLogs()
	}()

	// 2. 模拟 AI 调用 hosting_test_prescript 试运行脚本
	testCall, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "hosting_test_prescript",
			"arguments": map[string]any{
				"taskId": task.ID,
				"script": "console.log('checking', ctx.workspacePath); return { proceed: true, reason: 'ready' };",
			},
		},
	})
	testRespBytes, _, err := d.HandleRaw(context.Background(), testCall)
	if err != nil {
		t.Fatalf("hosting_test_prescript failed: %v", err)
	}
	var testResp struct {
		Result struct {
			IsError           bool           `json:"isError"`
			StructuredContent map[string]any `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(testRespBytes, &testResp); err != nil {
		t.Fatalf("decode test response failed: %v", err)
	}
	resObj, _ := testResp.Result.StructuredContent["result"].(map[string]any)
	if resObj["proceed"] != true {
		t.Fatalf("expected proceed=true from test tool, got %+v", resObj)
	}

	// 3. 模拟 AI 误写带语法错误的脚本调用 hosting_set_prescript，应被沙箱拦截不落库
	badSetCall, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "hosting_set_prescript",
			"arguments": map[string]any{
				"taskId":    task.ID,
				"preScript": "const x = ; return true;",
			},
		},
	})
	badSetBytes, _, _ := d.HandleRaw(context.Background(), badSetCall)
	var badSetResp struct {
		Result struct {
			IsError           bool           `json:"isError"`
			StructuredContent map[string]any `json:"structuredContent"`
		} `json:"result"`
	}
	_ = json.Unmarshal(badSetBytes, &badSetResp)
	if !badSetResp.Result.IsError || badSetResp.Result.StructuredContent["saved"] != false {
		t.Fatalf("expected broken script to be rejected before saving, got %s", string(badSetBytes))
	}

	// 4. 模拟 AI 修复脚本并再次调用 hosting_set_prescript，成功启用并落库
	validScript := "console.log('task:', ctx.taskName); return { proceed: false, reason: 'no bugs' };"
	goodSetCall, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      12,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "hosting_set_prescript",
			"arguments": map[string]any{
				"taskId":                task.ID,
				"preScript":             validScript,
				"preScriptEnabled":      true,
				"preScriptInjectResult": true,
			},
		},
	})
	goodSetBytes, _, _ := d.HandleRaw(context.Background(), goodSetCall)
	var goodSetResp struct {
		Result struct {
			IsError           bool           `json:"isError"`
			StructuredContent map[string]any `json:"structuredContent"`
		} `json:"result"`
	}
	_ = json.Unmarshal(goodSetBytes, &goodSetResp)
	if goodSetResp.Result.IsError || goodSetResp.Result.StructuredContent["saved"] != true {
		t.Fatalf("expected valid script save to succeed, got %s", string(goodSetBytes))
	}
	if svc.notifyCount.Load() != 1 {
		t.Fatalf("expected NotifyUpdated to be called once, got %d", svc.notifyCount.Load())
	}

	savedTask, err := db.GetHostingTask(task.ID)
	if err != nil || savedTask == nil {
		t.Fatalf("GetHostingTask failed: %v", err)
	}
	if !savedTask.PreScriptEnabled || !savedTask.PreScriptInjectResult || savedTask.PreScript != validScript {
		t.Fatalf("expected persisted preScript with injectResult=true, got enabled=%v inject=%v script=%q", savedTask.PreScriptEnabled, savedTask.PreScriptInjectResult, savedTask.PreScript)
	}
}

func TestMCPHTTPServer_StreamableAndSSEAndOriginGuard(t *testing.T) {
	svc := newStubHostingService()
	mcpSrv := NewServer(svc, 0, "1.9.0")
	ts := httptest.NewServer(mcpSrv.Handler())
	defer ts.Close()

	// 1. /health 检查
	hResp, err := http.Get(ts.URL + "/health")
	if err != nil || hResp.StatusCode != http.StatusOK {
		t.Fatalf("health check failed: resp=%v err=%v", hResp, err)
	}
	_ = hResp.Body.Close()

	// 2. 非法跨站 Origin 应被 403 拦截
	evilReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	evilReq.Header.Set("Origin", "https://evil.example.com")
	evilResp, err := http.DefaultClient.Do(evilReq)
	if err != nil {
		t.Fatalf("evil origin request failed: %v", err)
	}
	_ = evilResp.Body.Close()
	if evilResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-localhost origin, got %d", evilResp.StatusCode)
	}

	// 3. Streamable HTTP POST /mcp
	mcpReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpResp, err := http.DefaultClient.Do(mcpReq)
	if err != nil {
		t.Fatalf("POST /mcp failed: %v", err)
	}
	defer mcpResp.Body.Close()
	if mcpResp.StatusCode != http.StatusOK || mcpResp.Header.Get("Mcp-Session-Id") == "" {
		t.Fatalf("unexpected /mcp status=%d sid=%q", mcpResp.StatusCode, mcpResp.Header.Get("Mcp-Session-Id"))
	}

	// 4. Legacy SSE /sse + /message 握手与消息响应
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/sse", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /sse failed: %v", err)
	}
	defer sseResp.Body.Close()

	reader := bufio.NewReader(sseResp.Body)
	var endpointPath string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read /sse endpoint failed: %v", err)
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data:") {
			endpointPath = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			break
		}
	}
	if !strings.HasPrefix(endpointPath, "/message?sessionId=") {
		t.Fatalf("unexpected SSE endpoint path: %q", endpointPath)
	}

	postResp, err := http.Post(ts.URL+endpointPath, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":99,"method":"ping"}`))
	if err != nil {
		t.Fatalf("POST /message failed: %v", err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 from /message, got %d", postResp.StatusCode)
	}

	var gotSSEData string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read /sse response message failed: %v", err)
		}
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data:") {
			gotSSEData = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			break
		}
	}
	if !strings.Contains(gotSSEData, `"id":99`) {
		t.Fatalf("expected SSE message id 99, got %q", gotSSEData)
	}
}

func TestMCPStdioBridge(t *testing.T) {
	svc := newStubHostingService()
	mcpSrv := NewServer(svc, 0, "1.9.0")
	ts := httptest.NewServer(mcpSrv.Handler())
	defer ts.Close()

	in := bytes.NewBufferString(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}` + "\n" +
			`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n",
	)
	var out bytes.Buffer
	if err := RunStdioBridge(ts.URL+"/mcp", in, &out); err != nil {
		t.Fatalf("RunStdioBridge failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 response lines (init + tools/list), got %d: %s", len(lines), out.String())
	}
	if !strings.Contains(lines[1], "hosting_set_prescript") {
		t.Fatalf("expected hosting_set_prescript in tools/list output, got %s", lines[1])
	}
}

func TestMCPTools_SaveTaskExecutionModel(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	svc := newStubHostingService()
	d := NewDispatcher(svc, "1.10.1")

	saveRaw, _, err := d.HandleRaw(context.Background(), []byte(`{
		"jsonrpc":"2.0",
		"id":10,
		"method":"tools/call",
		"params":{
			"name":"hosting_save_task",
			"arguments":{
				"name":"Orch MCP Task",
				"workspacePath":"e:\\GPT\\demo",
				"prompt":"Check issues",
				"modelId":"MODEL_PLACEHOLDER_M402",
				"executionModelId":"MODEL_PLACEHOLDER_M669"
			}
		}
	}`))
	if err != nil {
		t.Fatalf("hosting_save_task failed: %v", err)
	}
	if !strings.Contains(string(saveRaw), "MODEL_PLACEHOLDER_M669") {
		t.Fatalf("expected saved executionModelId in response, got %s", string(saveRaw))
	}

	tasks, err := db.ListHostingTasks()
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 task, got len=%d err=%v", len(tasks), err)
	}
	defer func() {
		_ = db.DeleteHostingTask(tasks[0].ID)
	}()
	if tasks[0].ModelID != "MODEL_PLACEHOLDER_M402" || tasks[0].ExecutionModelID != "MODEL_PLACEHOLDER_M669" {
		t.Fatalf("unexpected persisted task: %+v", tasks[0])
	}

	// Updating without executionModelId preserves previous value
	_, _, err = d.HandleRaw(context.Background(), []byte(
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"hosting_save_task","arguments":{"id":`+
			strings.TrimSpace(jsonInt64(tasks[0].ID))+`,"prompt":"Updated prompt"}}}`,
	))
	if err != nil {
		t.Fatalf("hosting_save_task update failed: %v", err)
	}
	got, _ := db.GetHostingTask(tasks[0].ID)
	if got.ExecutionModelID != "MODEL_PLACEHOLDER_M669" {
		t.Fatalf("expected omitted executionModelId to be preserved, got %q", got.ExecutionModelID)
	}

	// Clearing modelId automatically clears executionModelId
	_, _, err = d.HandleRaw(context.Background(), []byte(
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"hosting_save_task","arguments":{"id":`+
			strings.TrimSpace(jsonInt64(tasks[0].ID))+`,"modelId":""}}}`,
	))
	if err != nil {
		t.Fatalf("hosting_save_task clear modelId failed: %v", err)
	}
	gotCleared, _ := db.GetHostingTask(tasks[0].ID)
	if gotCleared.ModelID != "" || gotCleared.ExecutionModelID != "" {
		t.Fatalf("expected cleared modelId and executionModelId, got %+v", gotCleared)
	}
}

func jsonInt64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestMCPTools_SaveTaskSlashCommandCompatibility(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	d := NewDispatcher(newStubHostingService(), "1.9.0")

	// 1. 新建任务传入插件指令 -> enableGoal 自动为 false
	_, _, err := d.HandleRaw(context.Background(), []byte(`{
		"jsonrpc":"2.0","id":20,"method":"tools/call",
		"params":{
			"name":"hosting_save_task",
			"arguments":{
				"name":"Slash Task",
				"workspacePath":"e:\\GPT\\demo",
				"prompt":"Run skill",
				"slashCommand":"agents-sdk",
				"slashCommandType":"SLASH_COMMAND_TYPE_SKILL",
				"slashCommandPlugin":"cloudflare"
			}
		}
	}`))
	if err != nil {
		t.Fatalf("save slash task failed: %v", err)
	}
	tasks, err := db.ListHostingTasks()
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 task, got len=%d err=%v", len(tasks), err)
	}
	taskID := tasks[0].ID
	defer func() {
		_ = db.DeleteHostingTask(taskID)
	}()
	if tasks[0].EnableGoal || tasks[0].SlashCommand != "agents-sdk" || tasks[0].SlashCommandPlugin != "cloudflare" {
		t.Fatalf("unexpected saved slash command task: %+v", tasks[0])
	}

	// 2. 仅更新 prompt（不传 slashCommand 也不传 enableGoal）-> 保留原指令
	_, _, _ = d.HandleRaw(context.Background(), []byte(
		`{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"hosting_save_task","arguments":{"id":`+jsonInt64(taskID)+`,"prompt":"Updated"}}}`,
	))
	gotKeep, _ := db.GetHostingTask(taskID)
	if gotKeep.SlashCommand != "agents-sdk" || gotKeep.SlashCommandPlugin != "cloudflare" {
		t.Fatalf("expected slash command preserved on partial update, got %+v", gotKeep)
	}

	// 3. 旧调用方仅传 enableGoal=true -> 切换为系统 /goal
	_, _, _ = d.HandleRaw(context.Background(), []byte(
		`{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"hosting_save_task","arguments":{"id":`+jsonInt64(taskID)+`,"enableGoal":true}}}`,
	))
	gotGoal, _ := db.GetHostingTask(taskID)
	if !gotGoal.EnableGoal || gotGoal.SlashCommand != "goal" || gotGoal.SlashCommandType != hosting.SlashCommandTypeSystem || gotGoal.SlashCommandPlugin != "" {
		t.Fatalf("expected legacy enableGoal=true to switch to system /goal, got %+v", gotGoal)
	}

	// 4. 传入 slashCommands 多指令数组（/goal 在第二位仍应使 enableGoal=true）
	_, _, _ = d.HandleRaw(context.Background(), []byte(
		`{"jsonrpc":"2.0","id":23,"method":"tools/call","params":{"name":"hosting_save_task","arguments":{"id":`+jsonInt64(taskID)+`,"slashCommands":[{"name":"plan","type":"SLASH_COMMAND_TYPE_SYSTEM"},{"name":"goal","type":"SLASH_COMMAND_TYPE_SYSTEM"},{"name":"agents-sdk","type":"SLASH_COMMAND_TYPE_SKILL","pluginName":"cloudflare"}]}}}`,
	))
	gotMulti, _ := db.GetHostingTask(taskID)
	if !gotMulti.EnableGoal || gotMulti.SlashCommand != "plan" || len(gotMulti.SlashCommands) != 3 || gotMulti.SlashCommands[2].PluginName != "cloudflare" {
		t.Fatalf("expected saved multi slashCommands with enableGoal=true, got %+v", gotMulti)
	}

	// 5. 部分更新（仅改 prompt）必须保留全部多指令
	_, _, _ = d.HandleRaw(context.Background(), []byte(
		`{"jsonrpc":"2.0","id":24,"method":"tools/call","params":{"name":"hosting_save_task","arguments":{"id":`+jsonInt64(taskID)+`,"prompt":"Keep multi"}}}`,
	))
	gotKeepMulti, _ := db.GetHostingTask(taskID)
	if len(gotKeepMulti.SlashCommands) != 3 || !gotKeepMulti.EnableGoal {
		t.Fatalf("expected multi slashCommands preserved on partial update, got %+v", gotKeepMulti)
	}

	// 6. 传入 slashCommands=[] -> 清空为普通对话模式
	_, _, _ = d.HandleRaw(context.Background(), []byte(
		`{"jsonrpc":"2.0","id":25,"method":"tools/call","params":{"name":"hosting_save_task","arguments":{"id":`+jsonInt64(taskID)+`,"slashCommands":[]}}}`,
	))
	gotClearMulti, _ := db.GetHostingTask(taskID)
	if gotClearMulti.EnableGoal || gotClearMulti.SlashCommand != "" || len(gotClearMulti.SlashCommands) != 0 {
		t.Fatalf("expected empty slashCommands array to clear to standard mode, got %+v", gotClearMulti)
	}

	// 7. 传入 slashCommand="" -> 兼容旧单指令清空语义
	_, _, _ = d.HandleRaw(context.Background(), []byte(
		`{"jsonrpc":"2.0","id":26,"method":"tools/call","params":{"name":"hosting_save_task","arguments":{"id":`+jsonInt64(taskID)+`,"enableGoal":true}}}`,
	))
	_, _, _ = d.HandleRaw(context.Background(), []byte(
		`{"jsonrpc":"2.0","id":27,"method":"tools/call","params":{"name":"hosting_save_task","arguments":{"id":`+jsonInt64(taskID)+`,"slashCommand":""}}}`,
	))
	gotClear, _ := db.GetHostingTask(taskID)
	if gotClear.EnableGoal || gotClear.SlashCommand != "" || gotClear.SlashCommandType != "" || gotClear.SlashCommandPlugin != "" {
		t.Fatalf("expected empty slashCommand to clear to standard mode, got %+v", gotClear)
	}
}
