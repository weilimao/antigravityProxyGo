package hosting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"antigravity-proxy/internal/db"
)

func newTestPromptHubClient(t *testing.T, srv *httptest.Server) *HubClient {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse test server url failed: %v", err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse test server port failed: %v", err)
	}
	daemonDir := t.TempDir()
	if err := os.WriteFile(
		filepath.Join(daemonDir, "hub_test.json"),
		[]byte(fmt.Sprintf(`{"pid":123,"httpPort":%d,"csrfToken":"tok"}`, port)),
		0644,
	); err != nil {
		t.Fatalf("write hub_test.json failed: %v", err)
	}
	return NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
}

type stubPromptSynthesizer struct {
	called atomic.Int32
	last   AIPromptRequest
	res    AIPromptResult
	err    error
}

func (s *stubPromptSynthesizer) Synthesize(ctx context.Context, req AIPromptRequest) (AIPromptResult, error) {
	s.called.Add(1)
	s.last = req
	if s.err != nil {
		return AIPromptResult{}, s.err
	}
	return s.res, nil
}

type stubPreScriptRunner struct {
	res PreScriptResult
}

func (r stubPreScriptRunner) Run(ctx context.Context, script string, input PreScriptContext) PreScriptResult {
	return r.res
}

func TestNormalizeAIPromptFallback(t *testing.T) {
	if got := NormalizeAIPromptFallback(""); got != AIPromptFallbackFallback {
		t.Fatalf("empty expected fallback, got %q", got)
	}
	if got := NormalizeAIPromptFallback("SKIP"); got != AIPromptFallbackSkip {
		t.Fatalf("SKIP expected skip, got %q", got)
	}
	if got := NormalizeAIPromptFallback("unknown"); got != AIPromptFallbackFallback {
		t.Fatalf("unknown expected fallback, got %q", got)
	}
	if !IsValidAIPromptFallback("") || !IsValidAIPromptFallback("fallback") || !IsValidAIPromptFallback("skip") {
		t.Fatal("expected empty/fallback/skip to be valid")
	}
	if IsValidAIPromptFallback("abort") {
		t.Fatal("expected abort to be invalid")
	}
}

func TestBuildAIPromptMessagesAndTruncation(t *testing.T) {
	longOutput := strings.Repeat("缺陷数据", 5000) // 20000 runes > 16000
	sys, usr := BuildAIPromptMessages(AIPromptRequest{
		Model:                 "gemini-2.5-flash",
		TaskName:              "夜间修复",
		WorkspacePath:         `E:\GPT\FlowPilot`,
		EnableGoal:            true,
		BasePrompt:            "修复所有高优 bug",
		PreScriptEnabled:      true,
		PreScriptInjectResult: true,
		PreScriptReason:       "发现 3 条新问题单",
		PreScriptOutput:       longOutput,
		LastStatus:            "success",
		TriggerSource:         "timer",
	})
	if !strings.Contains(sys, "/goal") {
		t.Fatalf("expected system prompt to describe /goal mode: %s", sys)
	}
	if !strings.Contains(sys, "前置检查脚本") {
		t.Fatalf("expected system prompt to mention pre-script data: %s", sys)
	}
	if !strings.Contains(usr, "FlowPilot") || !strings.Contains(usr, "修复所有高优 bug") {
		t.Fatalf("expected user prompt to include workspace and base prompt: %s", usr)
	}
	if !strings.Contains(usr, "...[结果过长，已截断]") {
		t.Fatalf("expected long pre-script output to be truncated safely")
	}
}

func TestBuildAIPromptMessages_SlashCommandModes(t *testing.T) {
	sysPlan, usrPlan := BuildAIPromptMessages(AIPromptRequest{
		Model:              "gemini-2.5-flash",
		TaskName:           "架构规划",
		WorkspacePath:      `E:\GPT\demo`,
		EnableGoal:         false,
		SlashCommand:       "plan",
		SlashCommandType:   SlashCommandTypeSystem,
		BasePrompt:         "梳理支付重试方案",
	})
	if !strings.Contains(sysPlan, "/plan") || !strings.Contains(sysPlan, "不要重复手写 /plan") {
		t.Fatalf("expected /plan guidance in system prompt, got: %s", sysPlan)
	}
	if !strings.Contains(usrPlan, "/plan 指令模式") {
		t.Fatalf("expected /plan mode in user prompt, got: %s", usrPlan)
	}

	sysPlugin, usrPlugin := BuildAIPromptMessages(AIPromptRequest{
		Model:              "gemini-2.5-flash",
		TaskName:           "Cloudflare 检查",
		WorkspacePath:      `E:\GPT\cf`,
		EnableGoal:         false,
		SlashCommand:       "agents-sdk",
		SlashCommandType:   SlashCommandTypeSkill,
		SlashCommandPlugin: "cloudflare",
		BasePrompt:         "检查 Durable Object 路由",
	})
	if !strings.Contains(sysPlugin, "cloudflare") || !strings.Contains(sysPlugin, "/agents-sdk") {
		t.Fatalf("expected plugin guidance in system prompt, got: %s", sysPlugin)
	}
	if !strings.Contains(usrPlugin, "插件: cloudflare") {
		t.Fatalf("expected plugin info in user prompt, got: %s", usrPlugin)
	}

	sysMultiGoal, usrMultiGoal := BuildAIPromptMessages(AIPromptRequest{
		Model:      "gemini-2.5-flash",
		TaskName:   "组合巡检",
		EnableGoal: false,
		SlashCommands: []SlashCommandRef{
			{Name: "plan", Type: SlashCommandTypeSystem},
			{Name: "goal", Type: SlashCommandTypeSystem},
			{Name: "agents-sdk", Type: SlashCommandTypeSkill, PluginName: "cloudflare"},
		},
		BasePrompt: "完成边缘路由审计",
	})
	if !strings.Contains(sysMultiGoal, "组合挂载多个 Antigravity 指令") || !strings.Contains(sysMultiGoal, "/goal 长程无人值守") || !strings.Contains(sysMultiGoal, "cloudflare") {
		t.Fatalf("expected multi-command + goal guidance in system prompt, got: %s", sysMultiGoal)
	}
	if !strings.Contains(usrMultiGoal, "组合指令模式") {
		t.Fatalf("expected multi-command summary in user prompt, got: %s", usrMultiGoal)
	}

	sysMultiNoGoal, _ := BuildAIPromptMessages(AIPromptRequest{
		Model: "gemini-2.5-flash",
		SlashCommands: []SlashCommandRef{
			{Name: "plan", Type: SlashCommandTypeSystem},
			{Name: "kdocs", Type: SlashCommandTypeSkill},
		},
		BasePrompt: "整理文档计划",
	})
	if !strings.Contains(sysMultiNoGoal, "/plan、/kdocs") || strings.Contains(sysMultiNoGoal, "长程无人值守") {
		t.Fatalf("expected multi-command non-goal guidance, got: %s", sysMultiNoGoal)
	}
}

func TestStripOuterCodeFence(t *testing.T) {
	fenced := "```markdown\n请检查并修复所有报错。\n```"
	if got := StripOuterCodeFence(fenced); got != "请检查并修复所有报错。" {
		t.Fatalf("unexpected fence strip result: %q", got)
	}
	plain := "请保持原有格式\n```go\nfmt.Println(1)\n```\n并补充测试"
	if got := StripOuterCodeFence(plain); got != plain {
		t.Fatalf("should not strip inner code fence: %q", got)
	}
}

func TestCallRelayPromptSynthesis(t *testing.T) {
	var authHeader, uaHeader, gotModel string
	var gotTemp float64
	var mode atomic.Int32 // 0=ok fenced, 1=http 500 json error, 2=empty choices, 3=slow timeout

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		uaHeader = r.Header.Get("User-Agent")
		var reqBody aiPromptChatRequest
		if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
			t.Errorf("decode request failed: %v", err)
		}
		gotModel = reqBody.Model
		if reqBody.Temperature != nil {
			gotTemp = *reqBody.Temperature
		}

		switch mode.Load() {
		case 0:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"` + "```text\\n最终生成的任务指令\\n```" + `"}}]}`))
		case 1:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream busy"}}`))
		case 2:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[]}`))
		case 3:
			time.Sleep(150 * time.Millisecond)
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"late"}}]}`))
		}
	}))
	defer srv.Close()

	baseReq := AIPromptRequest{
		Model:      "gemini-2.5-flash",
		BasePrompt: "修复全部报错并运行局部测试",
		EnableGoal: true,
	}

	// 1. 成功 + 围栏剥离 + 头校验
	res, err := CallRelayPromptSynthesis(context.Background(), srv.Client(), srv.URL, baseReq)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if authHeader != "Bearer sk-local-aigen" {
		t.Fatalf("unexpected Authorization header: %q", authHeader)
	}
	if uaHeader != "antigravity-desktop/aigen" {
		t.Fatalf("unexpected User-Agent header: %q", uaHeader)
	}
	if gotModel != "gemini-2.5-flash" || gotTemp != 0.2 {
		t.Fatalf("unexpected model/temp: %q / %v", gotModel, gotTemp)
	}
	if res.Prompt != "最终生成的任务指令" {
		t.Fatalf("unexpected synthesized prompt: %q", res.Prompt)
	}

	// 2. 参数校验
	if _, err := CallRelayPromptSynthesis(context.Background(), srv.Client(), srv.URL, AIPromptRequest{BasePrompt: "abc"}); err == nil {
		t.Fatal("expected error for empty model")
	}
	if _, err := CallRelayPromptSynthesis(context.Background(), srv.Client(), srv.URL, AIPromptRequest{Model: "m"}); err == nil {
		t.Fatal("expected error for empty basePrompt and preScriptOutput")
	}

	// 3. HTTP 非 200 错误文案透传
	mode.Store(1)
	if _, err := CallRelayPromptSynthesis(context.Background(), srv.Client(), srv.URL, baseReq); err == nil || !strings.Contains(err.Error(), "upstream busy") {
		t.Fatalf("expected upstream busy error, got %v", err)
	}

	// 4. 空 choices 错误
	mode.Store(2)
	if _, err := CallRelayPromptSynthesis(context.Background(), srv.Client(), srv.URL, baseReq); err == nil || !strings.Contains(err.Error(), "choices") {
		t.Fatalf("expected empty choices error, got %v", err)
	}

	// 5. 超时控制
	mode.Store(3)
	shortCtx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := CallRelayPromptSynthesis(shortCtx, srv.Client(), srv.URL, baseReq); err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestScheduler_AIPrompt_SuccessAndFallbackAndSkip(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	var dispatchedPrompts []string
	var dispatchSeq atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{}`))
		case lsServicePrefix + "GetAllCascadeTrajectories":
			_, _ = w.Write([]byte(`{"trajectorySummaries":{}}`))
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{"commands":[]}`))
		case lsServicePrefix + "StartCascade":
			id := dispatchSeq.Add(1)
			_, _ = w.Write([]byte(`{"cascadeId":"cas-ai-` + string(rune('0'+id)) + `"}`))
		case lsServicePrefix + "SendUserCascadeMessage":
			var req struct {
				Items []struct {
					Text string `json:"text"`
				} `json:"items"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			for _, it := range req.Items {
				if it.Text != "" {
					dispatchedPrompts = append(dispatchedPrompts, strings.TrimSpace(it.Text))
				}
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := newTestPromptHubClient(t, srv)
	synth := &stubPromptSynthesizer{
		res: AIPromptResult{
			Prompt:     "AI 编排后的最终执行指令",
			Model:      "gemini-2.5-flash",
			DurationMs: 321,
		},
	}
	sched := NewScheduler(client, func(string) {}, func(string, any) {})
	sched.SetPreScriptRunner(stubPreScriptRunner{
		res: PreScriptResult{
			Proceed:    true,
			Reason:     "发现 2 个 bug",
			OutputText: `[{"id":101},{"id":102}]`,
		},
	})
	sched.SetPromptSynthesizer(synth)

	// 1. 成功路径：AI 动态编排 + 前置脚本结果透传 + DB 持久化往返
	task := db.HostingTask{
		Name:                  "AI 编排成功用例",
		WorkspaceURI:          "file:///e:/demo",
		WorkspacePath:         `e:\demo`,
		Prompt:                "修复全部 bug",
		EnableGoal:            true,
		ScheduleType:          "interval",
		IntervalSeconds:       3600,
		PreScriptEnabled:      true,
		PreScript:             "return true;",
		PreScriptInjectResult: true,
		ConcurrencyPolicy:     ConcurrencyPolicySelf,
		AIPromptEnabled:       true,
		AIPromptModel:         "gemini-2.5-flash",
		AIPromptFallback:      AIPromptFallbackFallback,
		Enabled:               true,
	}
	if err := db.SaveHostingTask(&task); err != nil {
		t.Fatalf("SaveHostingTask failed: %v", err)
	}
	loaded, err := db.GetHostingTask(task.ID)
	if err != nil || loaded == nil {
		t.Fatalf("GetHostingTask failed: %v", err)
	}
	if !loaded.AIPromptEnabled || loaded.AIPromptModel != "gemini-2.5-flash" || loaded.AIPromptFallback != "fallback" {
		t.Fatalf("unexpected persisted AI prompt fields: %+v", loaded)
	}

	sched.executeTask(*loaded, "manual")
	if synth.called.Load() != 1 {
		t.Fatalf("expected synthesizer called once, got %d", synth.called.Load())
	}
	if synth.last.PreScriptOutput != `[{"id":101},{"id":102}]` {
		t.Fatalf("expected pre-script output forwarded, got %q", synth.last.PreScriptOutput)
	}
	if len(dispatchedPrompts) != 1 || dispatchedPrompts[0] != "AI 编排后的最终执行指令" {
		t.Fatalf("expected AI synthesized prompt dispatched, got %v", dispatchedPrompts)
	}
	logs, _, err := db.ListHostingRunLogs(10, 0)
	if err != nil || len(logs) != 1 || !strings.Contains(logs[0].Message, "gemini-2.5-flash") {
		t.Fatalf("expected run log to record AI model, got %+v (err=%v)", logs, err)
	}

	// 2. 失败 + fallback 策略：回退至基础指令 + 前置脚本结果
	synth.err = errors.New("relay offline")
	sched.executeTask(*loaded, "manual")
	if len(dispatchedPrompts) != 2 || !strings.Contains(dispatchedPrompts[1], "修复全部 bug") || !strings.Contains(dispatchedPrompts[1], `"id":101`) {
		t.Fatalf("expected fallback prompt containing base prompt and script result, got %v", dispatchedPrompts)
	}
	logs, _, _ = db.ListHostingRunLogs(10, 0)
	if !strings.Contains(logs[0].Message, "已回退原指令") {
		t.Fatalf("expected fallback warning in log, got %q", logs[0].Message)
	}

	// 3. 失败 + skip 策略：不派发，记录 skipped，不覆盖 LastCascadeID
	loadedAfterFallback, _ := db.GetHostingTask(task.ID)
	origCascadeID := loadedAfterFallback.LastCascadeID
	loadedAfterFallback.AIPromptFallback = AIPromptFallbackSkip
	_ = db.SaveHostingTask(loadedAfterFallback)
	sched.executeTask(*loadedAfterFallback, "manual")
	if len(dispatchedPrompts) != 2 {
		t.Fatalf("expected no dispatch under skip policy, got %d", len(dispatchedPrompts))
	}
	loadedAfterSkip, _ := db.GetHostingTask(task.ID)
	if loadedAfterSkip.LastStatus != "skipped" || loadedAfterSkip.LastCascadeID != origCascadeID {
		t.Fatalf("expected skipped status preserving LastCascadeID=%q, got status=%q cascade=%q", origCascadeID, loadedAfterSkip.LastStatus, loadedAfterSkip.LastCascadeID)
	}

	// 4. 关闭 AI 开关：完全不调用合成器
	callsBefore := synth.called.Load()
	loadedAfterSkip.AIPromptEnabled = false
	synth.err = nil
	sched.executeTask(*loadedAfterSkip, "manual")
	if synth.called.Load() != callsBefore {
		t.Fatalf("expected synthesizer not called when disabled")
	}
	if len(dispatchedPrompts) != 3 {
		t.Fatalf("expected normal dispatch when AI prompt disabled, got %d", len(dispatchedPrompts))
	}
}
