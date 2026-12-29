package hosting

import (
	"encoding/json"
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

func TestComputeNextRunTime(t *testing.T) {
	base := time.Date(2026, 12, 18, 10, 0, 0, 0, time.Local)

	nextInterval := ComputeNextRunTime("interval", 1800, "", base)
	if !nextInterval.Equal(base.Add(30 * time.Minute)) {
		t.Fatalf("expected +30m, got %v", nextInterval)
	}

	nextDailyFuture := ComputeNextRunTime("daily", 0, "23:30", base)
	expectedSameDay := time.Date(2026, 12, 18, 23, 30, 0, 0, time.Local)
	if !nextDailyFuture.Equal(expectedSameDay) {
		t.Fatalf("expected same day 23:30, got %v", nextDailyFuture)
	}

	nextDailyPast := ComputeNextRunTime("daily", 0, "02:00", base)
	expectedNextDay := time.Date(2026, 12, 19, 2, 0, 0, 0, time.Local)
	if !nextDailyPast.Equal(expectedNextDay) {
		t.Fatalf("expected next day 02:00, got %v", nextDailyPast)
	}
}

func TestScheduler_RunTaskNowAndSkipBusyWorkspace(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	var isBusy atomic.Bool
	var dispatchedCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{}`))
		case lsServicePrefix + "GetAllCascadeTrajectories":
			if isBusy.Load() {
				_, _ = w.Write([]byte(`{
					"trajectorySummaries":{
						"c-active":{
							"status":"CASCADE_RUN_STATUS_RUNNING",
							"workspaces":[{"workspaceFolderAbsoluteUri":"file:///e:/GPT/busy-proj"}]
						}
					}
				}`))
			} else {
				_, _ = w.Write([]byte(`{"trajectorySummaries":{}}`))
			}
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{"commands":[{"info":{"name":"goal","type":"SLASH_COMMAND_TYPE_SYSTEM","modelFacingText":"GOAL"}}]}`))
		case lsServicePrefix + "StartCascade":
			_, _ = w.Write([]byte(`{"cascadeId":"c-new-100"}`))
		case lsServicePrefix + "SendUserCascadeMessage":
			dispatchedCount.Add(1)
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	daemonDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_test.json"),
		[]byte(fmt.Sprintf(`{"pid":123,"httpPort":%d,"csrfToken":"tok"}`, port)), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	sched := NewScheduler(client, nil, nil)

	task := &db.HostingTask{
		Name:              "Auto Fix Issues",
		WorkspaceURI:      "file:///e:/GPT/busy-proj",
		WorkspacePath:     `e:\GPT\busy-proj`,
		Prompt:            "Fix issues",
		ModelID:           "MODEL_PLACEHOLDER_M532",
		EnableGoal:        true,
		ScheduleType:      "interval",
		IntervalSeconds:   3600,
		LastCascadeID:     "c-own-prev",
		ConcurrencyPolicy: ConcurrencyPolicyWorkspace,
		Enabled:           true,
	}
	if err := db.SaveHostingTask(task); err != nil {
		t.Fatalf("SaveHostingTask failed: %v", err)
	}
	defer func() {
		_ = db.DeleteHostingTask(task.ID)
		_ = db.ClearHostingRunLogs()
	}()

	// 1. workspace 模式下工作区忙碌时，应跳过派发、记 skipped 日志且不覆盖任务自身的 LastCascadeID
	isBusy.Store(true)
	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow (busy) failed: %v", err)
	}
	sched.wg.Wait()
	if dispatchedCount.Load() != 0 {
		t.Fatalf("expected 0 dispatches when workspace is busy in workspace mode, got %d", dispatchedCount.Load())
	}

	logs, total, _ := db.ListHostingRunLogs(10, 0)
	if total != 1 || logs[0].Status != "skipped" || logs[0].CascadeID != "c-active" {
		t.Fatalf("expected skipped log referencing c-active, got total=%d logs=%+v", total, logs)
	}
	gotSkipped, _ := db.GetHostingTask(task.ID)
	if gotSkipped.LastStatus != "skipped" || gotSkipped.LastCascadeID != "c-own-prev" {
		t.Fatalf("expected workspace skip to preserve c-own-prev and mark skipped, got %+v", gotSkipped)
	}

	// 2. 工作区空闲时，正常派发并更新 task 状态为 running
	isBusy.Store(false)
	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow (idle) failed: %v", err)
	}
	sched.wg.Wait()
	if dispatchedCount.Load() != 1 {
		t.Fatalf("expected 1 dispatch when idle, got %d", dispatchedCount.Load())
	}

	got, _ := db.GetHostingTask(task.ID)
	if got.LastCascadeID != "c-new-100" || got.LastStatus != "running" {
		t.Fatalf("expected running task with c-new-100, got %+v", got)
	}

	// 3. 当远端 trajectory 变为非 running 状态时，reconcile 应自动将其标记为 success/completed
	sched.reconcileRunningTasks([]db.HostingTask{*got})
	gotAfter, _ := db.GetHostingTask(task.ID)
	if gotAfter.LastStatus != "success" {
		t.Fatalf("expected reconciled status 'success', got %s", gotAfter.LastStatus)
	}
}

func TestScheduler_WaitingStepsCompleteAndStopRun(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	var phase atomic.Int32 // 0=waiting, 1=idle/completed
	var canceledIDs []string
	var openedWorkspacePaths []string
	origOpenFn := openWorkspaceWindowFn
	openWorkspaceWindowFn = func(wsPath string) bool {
		openedWorkspacePaths = append(openedWorkspacePaths, wsPath)
		return true
	}
	defer func() { openWorkspaceWindowFn = origOpenFn }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{}`))
		case lsServicePrefix + "GetAllCascadeTrajectories":
			if phase.Load() == 0 {
				_, _ = w.Write([]byte(`{
					"trajectorySummaries":{
						"c-stuck-01":{
							"summary":"Check New Bugs",
							"status":"CASCADE_RUN_STATUS_RUNNING",
							"workspaces":[{"workspaceFolderAbsoluteUri":"file:///e:/GPT/wait-proj"}],
							"waitingSteps":[
								{
									"step":{
										"type":"CORTEX_STEP_TYPE_GENERIC",
										"status":"CORTEX_STEP_STATUS_WAITING",
										"requestedInteraction":{
											"askQuestion":{
												"questions":[{"question":"请选择要处理的 Bug 范围"}]
											}
										}
									}
								}
							]
						}
					}
				}`))
			} else {
				_, _ = w.Write([]byte(`{
					"trajectorySummaries":{
						"c-stuck-01":{
							"status":"CASCADE_RUN_STATUS_IDLE",
							"workspaces":[{"workspaceFolderAbsoluteUri":"file:///e:/GPT/wait-proj"}]
						}
					}
				}`))
			}
		case lsServicePrefix + "CancelCascadeInvocation":
			var req struct {
				CascadeID           string `json:"cascadeId"`
				KillBackgroundTasks bool   `json:"killBackgroundTasks"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if !req.KillBackgroundTasks {
				http.Error(w, "expected killBackgroundTasks=true", http.StatusBadRequest)
				return
			}
			canceledIDs = append(canceledIDs, req.CascadeID)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	daemonDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_wait.json"),
		[]byte(fmt.Sprintf(`{"pid":321,"httpPort":%d,"csrfToken":"tok"}`, port)), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	sched := NewScheduler(client, nil, nil)

	task := &db.HostingTask{
		Name:            "Wait & Pause Task",
		WorkspaceURI:    "file:///e:/GPT/wait-proj",
		WorkspacePath:   `e:\GPT\wait-proj`,
		Prompt:          "Check bugs",
		ModelID:         "MODEL_PLACEHOLDER_M532",
		EnableGoal:      true,
		ScheduleType:    "interval",
		IntervalSeconds: 3600,
		LastCascadeID:   "c-stuck-01",
		LastStatus:      "running",
		Enabled:         true,
	}
	if err := db.SaveHostingTask(task); err != nil {
		t.Fatalf("SaveHostingTask failed: %v", err)
	}
	defer func() {
		_ = db.DeleteHostingTask(task.ID)
		_ = db.ClearHostingRunLogs()
	}()
	_, _ = db.SaveHostingRunLog(&db.HostingRunLog{
		TaskID:        task.ID,
		TaskName:      task.Name,
		WorkspacePath: task.WorkspacePath,
		CascadeID:     "c-stuck-01",
		TriggerSource: "manual",
		Status:        "dispatched",
		Message:       "Dispatched",
		StartedAt:     time.Now().Format(time.RFC3339),
	})

	// 1. 当会话进入 waitingSteps 时，reconcile 应识别为 waiting 而不是一直显示执行中
	sched.SyncRunningTasksNow()
	got, _ := db.GetHostingTask(task.ID)
	if got.LastStatus != "waiting" {
		t.Fatalf("expected waiting status, got %s", got.LastStatus)
	}
	logs, _, _ := db.ListHostingRunLogs(10, 0)
	if len(logs) != 1 || logs[0].Status != "waiting" {
		t.Fatalf("expected log status waiting, got %+v", logs)
	}

	// 2. 支持定位工作区窗口并获取当前等待确认原因及会话摘要（不依赖未实现的 SmartFocusConversation）
	focusRes, err := sched.FocusTaskCascade(task.ID)
	if err != nil {
		t.Fatalf("FocusTaskCascade failed: %v", err)
	}
	if focusRes.CascadeID != "c-stuck-01" || focusRes.Summary != "Check New Bugs" || !focusRes.IsWaitingUser || focusRes.WaitingSummary != "请选择要处理的 Bug 范围" || !focusRes.WindowFocused {
		t.Fatalf("unexpected FocusTaskCascade result: %+v", focusRes)
	}
	if len(openedWorkspacePaths) != 1 || openedWorkspacePaths[0] != task.WorkspacePath {
		t.Fatalf("expected openWorkspaceWindowFn called with %s, got %+v", task.WorkspacePath, openedWorkspacePaths)
	}

	// 3. 暂停本次任务：应调用 CancelCascadeInvocation，将任务置为 paused 且保留 Enabled 调度开关
	stopped, err := sched.StopTaskRun(task.ID)
	if err != nil || stopped != 1 {
		t.Fatalf("StopTaskRun failed: stopped=%d err=%v", stopped, err)
	}
	if len(canceledIDs) != 1 || canceledIDs[0] != "c-stuck-01" {
		t.Fatalf("expected CancelCascadeInvocation(c-stuck-01), got %+v", canceledIDs)
	}
	got, _ = db.GetHostingTask(task.ID)
	if got.LastStatus != "paused" || !got.Enabled {
		t.Fatalf("expected paused task with Enabled=true, got %+v", got)
	}
	logs, _, _ = db.ListHostingRunLogs(10, 0)
	if logs[0].Status != "paused" {
		t.Fatalf("expected log status paused, got %+v", logs[0])
	}

	// 4. 模拟另一轮运行结束后，SyncRunningTasksNow 应将 waiting/running 转为 success(已完成)
	_ = db.UpdateHostingTaskStatus(task.ID, "running")
	phase.Store(1)
	sched.SyncRunningTasksNow()
	got, _ = db.GetHostingTask(task.ID)
	if got.LastStatus != "success" {
		t.Fatalf("expected final status success, got %s", got.LastStatus)
	}
}

func TestScheduler_ReconcileHealsFalseSuccessAndRepeats(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	var phase atomic.Int32 // 0=waitingSteps active, 1=truly idle
	var dispatched atomic.Int32
	var lastEmitted map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{}`))
		case lsServicePrefix + "GetAllCascadeTrajectories":
			if phase.Load() == 0 {
				_, _ = w.Write([]byte(`{
					"trajectorySummaries":{
						"c-heal-01":{
							"summary":"Bug Inquiry",
							"status":"CASCADE_RUN_STATUS_RUNNING",
							"workspaces":[{"workspaceFolderAbsoluteUri":"file:///e:/GPT/heal-proj"}],
							"waitingSteps":[
								{
									"step":{
										"type":"CORTEX_STEP_TYPE_GENERIC",
										"status":"CORTEX_STEP_STATUS_WAITING",
										"requestedInteraction":{
											"askQuestion":{
												"questions":[{"question":"请确认修复范围"}]
											}
										}
									}
								}
							]
						}
					}
				}`))
			} else {
				_, _ = w.Write([]byte(`{
					"trajectorySummaries":{
						"c-heal-01":{
							"status":"CASCADE_RUN_STATUS_IDLE",
							"workspaces":[{"workspaceFolderAbsoluteUri":"file:///e:/GPT/heal-proj"}]
						}
					}
				}`))
			}
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{"commands":[{"info":{"name":"goal","type":"SLASH_COMMAND_TYPE_SYSTEM","modelFacingText":"GOAL"}}]}`))
		case lsServicePrefix + "StartCascade":
			_, _ = w.Write([]byte(`{"cascadeId":"c-repeat-02"}`))
		case lsServicePrefix + "SendUserCascadeMessage":
			dispatched.Add(1)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	daemonDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_heal.json"),
		[]byte(fmt.Sprintf(`{"pid":654,"httpPort":%d,"csrfToken":"tok"}`, port)), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	sched := NewScheduler(client, nil, func(_ string, payload any) {
		if m, ok := payload.(map[string]any); ok {
			lastEmitted = m
		}
	})

	// 初始模拟任务被误判为 success，但远端 c-heal-01 仍在 waitingSteps
	task := &db.HostingTask{
		Name:            "Self-Heal & Repeat Task",
		WorkspaceURI:    "file:///e:/GPT/heal-proj",
		WorkspacePath:   `e:\GPT\heal-proj`,
		Prompt:          "Check bugs",
		ModelID:         "MODEL_PLACEHOLDER_M532",
		EnableGoal:      true,
		ScheduleType:    "interval",
		IntervalSeconds: 3600,
		LastCascadeID:   "c-heal-01",
		LastStatus:      "success",
		Enabled:         true,
	}
	if err := db.SaveHostingTask(task); err != nil {
		t.Fatalf("SaveHostingTask failed: %v", err)
	}
	defer func() {
		_ = db.DeleteHostingTask(task.ID)
		_ = db.ClearHostingRunLogs()
	}()
	_, _ = db.SaveHostingRunLog(&db.HostingRunLog{
		TaskID:        task.ID,
		TaskName:      task.Name,
		WorkspacePath: task.WorkspacePath,
		CascadeID:     "c-heal-01",
		TriggerSource: "manual",
		Status:        "completed",
		Message:       "Antigravity 会话已执行完成",
		StartedAt:     time.Now().Format(time.RFC3339),
		FinishedAt:    time.Now().Format(time.RFC3339),
	})

	// 1. 手动触发时遇到同一 waitingSteps 会话：应跳过派发、通知 skipMessage，并立即将误判的 success 同步为 waiting
	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow failed: %v", err)
	}
	sched.wg.Wait()
	if dispatched.Load() != 0 {
		t.Fatalf("expected 0 dispatches while waitingSteps active, got %d", dispatched.Load())
	}
	got, _ := db.GetHostingTask(task.ID)
	if got.LastStatus != "waiting" || got.LastCascadeID != "c-heal-01" {
		t.Fatalf("expected task healed to waiting with c-heal-01, got %+v", got)
	}
	if lastEmitted == nil || lastEmitted["skipMessage"] == "" {
		t.Fatalf("expected skipMessage emitted on manual busy skip, got %+v", lastEmitted)
	}

	// 2. 重置为误判 success，验证 SyncRunningTasksNow 也能独立双向自愈回 waiting
	_ = db.UpdateHostingTaskStatus(task.ID, "success")
	sched.SyncRunningTasksNow()
	got, _ = db.GetHostingTask(task.ID)
	if got.LastStatus != "waiting" {
		t.Fatalf("expected SyncRunningTasksNow to heal false success -> waiting, got %s", got.LastStatus)
	}

	// 3. 远端真正结束后，SyncRunningTasksNow 转为 success，且再次点击 RunTaskNow 可正常重复执行
	phase.Store(1)
	sched.SyncRunningTasksNow()
	got, _ = db.GetHostingTask(task.ID)
	if got.LastStatus != "success" {
		t.Fatalf("expected final status success, got %s", got.LastStatus)
	}

	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("repeat RunTaskNow failed: %v", err)
	}
	sched.wg.Wait()
	if dispatched.Load() != 1 {
		t.Fatalf("expected 1 repeat dispatch after idle, got %d", dispatched.Load())
	}
	got, _ = db.GetHostingTask(task.ID)
	if got.LastCascadeID != "c-repeat-02" || got.LastStatus != "running" {
		t.Fatalf("expected repeated task running with c-repeat-02, got %+v", got)
	}
}

func TestScheduler_PreScriptGateControlsDispatch(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	var hasNewBugs atomic.Bool
	var dispatched atomic.Int32

	bugSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hasNewBugs.Load() {
			_, _ = w.Write([]byte(`{"newBugCount":3}`))
			return
		}
		_, _ = w.Write([]byte(`{"newBugCount":0}`))
	}))
	defer bugSrv.Close()

	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{}`))
		case lsServicePrefix + "GetAllCascadeTrajectories":
			_, _ = w.Write([]byte(`{"trajectorySummaries":{}}`))
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{"commands":[{"info":{"name":"goal","type":"SLASH_COMMAND_TYPE_SYSTEM","modelFacingText":"GOAL"}}]}`))
		case lsServicePrefix + "StartCascade":
			_, _ = w.Write([]byte(`{"cascadeId":"c-prescript-01"}`))
		case lsServicePrefix + "SendUserCascadeMessage":
			dispatched.Add(1)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer hubSrv.Close()

	u, _ := url.Parse(hubSrv.URL)
	port, _ := strconv.Atoi(u.Port())

	daemonDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_pre.json"),
		[]byte(fmt.Sprintf(`{"pid":555,"httpPort":%d,"csrfToken":"tok"}`, port)), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), hubSrv.Client())
	var lastEmitted map[string]any
	sched := NewScheduler(client, nil, func(event string, payload any) {
		if event == "hosting:updated" {
			if m, ok := payload.(map[string]any); ok {
				lastEmitted = m
			}
		}
	})
	sched.SetPreScriptRunner(NewGojaPreScriptRunner(bugSrv.Client(), 3*time.Second))

	task := &db.HostingTask{
		Name:             "Bug Precheck Gate",
		WorkspaceURI:     "file:///e:/GPT/pre-proj",
		WorkspacePath:    `e:\GPT\pre-proj`,
		Prompt:           "Fix new bugs",
		ModelID:          "MODEL_PLACEHOLDER_M532",
		EnableGoal:       true,
		ScheduleType:     "interval",
		IntervalSeconds:  3600,
		LastCascadeID:    "c-prev-keep",
		PreScriptEnabled: true,
		PreScript: `
			const res = http.get("` + bugSrv.URL + `/bugs");
			const data = res.json();
			console.log("newBugCount=" + data.newBugCount);
			if (data.newBugCount <= 0) {
				return { proceed: false, reason: "暂无新增 Bug" };
			}
			return true;
		`,
		Enabled: true,
	}
	if err := db.SaveHostingTask(task); err != nil {
		t.Fatalf("SaveHostingTask failed: %v", err)
	}
	defer func() {
		_ = db.DeleteHostingTask(task.ID)
		_ = db.ClearHostingRunLogs()
	}()

	// 1. 无新 Bug 时前置脚本返回 false -> 跳过派发且保留原有 LastCascadeID
	hasNewBugs.Store(false)
	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow (skip) failed: %v", err)
	}
	sched.wg.Wait()
	if dispatched.Load() != 0 {
		t.Fatalf("expected 0 dispatches when pre-script returns false, got %d", dispatched.Load())
	}
	got, _ := db.GetHostingTask(task.ID)
	if got.LastStatus != "skipped" || got.LastCascadeID != "c-prev-keep" {
		t.Fatalf("expected skipped preserving c-prev-keep, got %+v", got)
	}
	if lastEmitted == nil || lastEmitted["skipKind"] != "prescript" {
		t.Fatalf("expected skipKind=prescript notification, got %+v", lastEmitted)
	}

	// 2. 存在新 Bug 时前置脚本返回 true -> 正常派发
	hasNewBugs.Store(true)
	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow (proceed) failed: %v", err)
	}
	sched.wg.Wait()
	if dispatched.Load() != 1 {
		t.Fatalf("expected 1 dispatch when pre-script returns true, got %d", dispatched.Load())
	}
	got, _ = db.GetHostingTask(task.ID)
	if got.LastStatus != "running" || got.LastCascadeID != "c-prescript-01" {
		t.Fatalf("expected running with c-prescript-01, got %+v", got)
	}
}

func TestScheduler_PreScriptResultInjection(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	var capturedPrompts []string

	bugSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"bugs":[{"id":201,"title":"Fix crash on startup"}]}`))
	}))
	defer bugSrv.Close()

	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{}`))
		case lsServicePrefix + "GetAllCascadeTrajectories":
			_, _ = w.Write([]byte(`{"trajectorySummaries":{}}`))
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{"commands":[{"info":{"name":"goal","type":"SLASH_COMMAND_TYPE_SYSTEM","modelFacingText":"GOAL"}}]}`))
		case lsServicePrefix + "StartCascade":
			_, _ = w.Write([]byte(`{"cascadeId":"c-inject-01"}`))
		case lsServicePrefix + "SendUserCascadeMessage":
			var req struct {
				Items []struct {
					Text string `json:"text"`
				} `json:"items"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if len(req.Items) > 0 {
				capturedPrompts = append(capturedPrompts, req.Items[0].Text)
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer hubSrv.Close()

	u, _ := url.Parse(hubSrv.URL)
	port, _ := strconv.Atoi(u.Port())

	daemonDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_inj.json"),
		[]byte(fmt.Sprintf(`{"pid":777,"httpPort":%d,"csrfToken":"tok"}`, port)), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), hubSrv.Client())
	sched := NewScheduler(client, nil, nil)
	sched.SetPreScriptRunner(NewGojaPreScriptRunner(bugSrv.Client(), 3*time.Second))

	task := &db.HostingTask{
		Name:                  "Bug Inject Task",
		WorkspaceURI:          "file:///e:/GPT/inj-proj",
		WorkspacePath:         `e:\GPT\inj-proj`,
		Prompt:                "请处理以下脚本返回的新 Bug：\n{{scriptResult}}",
		ModelID:               "MODEL_PLACEHOLDER_M532",
		EnableGoal:            false,
		ScheduleType:          "interval",
		IntervalSeconds:       3600,
		PreScriptEnabled:      true,
		PreScriptInjectResult: true,
		PreScript: `
			const data = http.get("` + bugSrv.URL + `/bugs").json();
			return { proceed: true, reason: "找到 1 个 Bug", data: data.bugs };
		`,
		Enabled: true,
	}
	if err := db.SaveHostingTask(task); err != nil {
		t.Fatalf("SaveHostingTask failed: %v", err)
	}
	defer func() {
		_ = db.DeleteHostingTask(task.ID)
		_ = db.ClearHostingRunLogs()
	}()

	// 1. 开启 PreScriptInjectResult 时，派发内容应包含脚本返回的具体 Bug 列表
	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow (inject=true) failed: %v", err)
	}
	sched.wg.Wait()
	if len(capturedPrompts) != 1 || !strings.Contains(capturedPrompts[0], "Fix crash on startup") || strings.Contains(capturedPrompts[0], "{{scriptResult}}") {
		t.Fatalf("expected injected script result in prompt, got %+v", capturedPrompts)
	}

	// 2. 关闭 PreScriptInjectResult 时，保持原 Prompt 不变
	task.PreScriptInjectResult = false
	task.Prompt = "固定指令内容"
	_ = db.SaveHostingTask(task)
	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow (inject=false) failed: %v", err)
	}
	sched.wg.Wait()
	if len(capturedPrompts) != 2 || capturedPrompts[1] != "固定指令内容" {
		t.Fatalf("expected raw prompt without script injection, got %+v", capturedPrompts)
	}
}

func TestScheduler_DispatchSlashCommand(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	var sentInfo map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{}`))
		case lsServicePrefix + "GetAllCascadeTrajectories":
			_, _ = w.Write([]byte(`{"trajectorySummaries":{}}`))
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{
				"commands":[
					{"info":{"name":"plan","type":"SLASH_COMMAND_TYPE_SYSTEM","icon":"ballot","modelFacingText":"PLAN_TEXT"}},
					{"info":{"name":"agents-sdk","type":"SLASH_COMMAND_TYPE_SKILL","modelFacingText":"CF_TEXT","plugin":{"name":"cloudflare","displayName":"Cloudflare"}}}
				]
			}`))
		case lsServicePrefix + "StartCascade":
			_, _ = w.Write([]byte(`{"cascadeId":"c-cmd-200"}`))
		case lsServicePrefix + "SendUserCascadeMessage":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			items := req["items"].([]any)
			sentInfo = items[0].(map[string]any)["item"].(map[string]any)["slashCommand"].(map[string]any)["info"].(map[string]any)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	daemonDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_cmd.json"),
		[]byte(fmt.Sprintf(`{"pid":888,"httpPort":%d,"csrfToken":"tok"}`, port)), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	sched := NewScheduler(client, nil, nil)

	task := &db.HostingTask{
		Name:               "CF Skill Dispatch",
		WorkspaceURI:       "file:///e:/GPT/cmd-proj",
		WorkspacePath:      `e:\GPT\cmd-proj`,
		Prompt:             "Audit agent setup",
		ModelID:            "MODEL_PLACEHOLDER_M532",
		EnableGoal:         false,
		SlashCommand:       "agents-sdk",
		SlashCommandType:   SlashCommandTypeSkill,
		SlashCommandPlugin: "cloudflare",
		ScheduleType:       "interval",
		IntervalSeconds:    3600,
		Enabled:            true,
	}
	if err := db.SaveHostingTask(task); err != nil {
		t.Fatalf("SaveHostingTask failed: %v", err)
	}
	defer func() {
		_ = db.DeleteHostingTask(task.ID)
		_ = db.ClearHostingRunLogs()
	}()

	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow failed: %v", err)
	}
	sched.wg.Wait()

	if sentInfo["name"] != "agents-sdk" || sentInfo["modelFacingText"] != "CF_TEXT" {
		t.Fatalf("expected agents-sdk slash command dispatched, got %+v", sentInfo)
	}
	logs, total, _ := db.ListHostingRunLogs(5, 0)
	if total != 1 || !strings.Contains(logs[0].Message, "/agents-sdk 指令模式 (cloudflare)") {
		t.Fatalf("expected log recording plugin slash command, got total=%d logs=%+v", total, logs)
	}
}

func TestScheduler_DispatchMultipleSlashCommands(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	var gotItems []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{}`))
		case lsServicePrefix + "GetAllCascadeTrajectories":
			_, _ = w.Write([]byte(`{"trajectorySummaries":{}}`))
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{
				"commands":[
					{"info":{"name":"goal","type":"SLASH_COMMAND_TYPE_SYSTEM","modelFacingText":"GOAL_T"}},
					{"info":{"name":"plan","type":"SLASH_COMMAND_TYPE_SYSTEM","modelFacingText":"PLAN_T"}},
					{"info":{"name":"agents-sdk","type":"SLASH_COMMAND_TYPE_SKILL","modelFacingText":"CF_T","plugin":{"name":"cloudflare","displayName":"Cloudflare"}}}
				]
			}`))
		case lsServicePrefix + "StartCascade":
			_, _ = w.Write([]byte(`{"cascadeId":"c-cmd-multi-300"}`))
		case lsServicePrefix + "SendUserCascadeMessage":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotItems = req["items"].([]any)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	daemonDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_cmd_multi.json"),
		[]byte(fmt.Sprintf(`{"pid":889,"httpPort":%d,"csrfToken":"tok"}`, port)), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	sched := NewScheduler(client, nil, nil)

	task := &db.HostingTask{
		Name:            "Multi Cmd Task",
		WorkspaceURI:    "file:///e:/GPT/cmd-multi",
		WorkspacePath:   `e:\GPT\cmd-multi`,
		Prompt:          "Plan and audit",
		ModelID:         "MODEL_PLACEHOLDER_M532",
		EnableGoal:      true,
		SlashCommand:    "goal",
		SlashCommandType: SlashCommandTypeSystem,
		SlashCommands: []db.HostingSlashCommand{
			{Name: "goal", Type: SlashCommandTypeSystem},
			{Name: "plan", Type: SlashCommandTypeSystem},
			{Name: "agents-sdk", Type: SlashCommandTypeSkill, PluginName: "cloudflare"},
		},
		ScheduleType:    "interval",
		IntervalSeconds: 3600,
		Enabled:         true,
	}
	if err := db.SaveHostingTask(task); err != nil {
		t.Fatalf("SaveHostingTask failed: %v", err)
	}
	defer func() {
		_ = db.DeleteHostingTask(task.ID)
		_ = db.ClearHostingRunLogs()
	}()

	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow failed: %v", err)
	}
	sched.wg.Wait()

	if len(gotItems) != 6 {
		t.Fatalf("expected 6 items in multi-command dispatch, got %d (%+v)", len(gotItems), gotItems)
	}
	logs, total, _ := db.ListHostingRunLogs(5, 0)
	if total != 1 || !strings.Contains(logs[0].Message, "/goal + /plan + /agents-sdk(cloudflare) 组合指令模式") {
		t.Fatalf("expected combined command log summary, got total=%d logs=%+v", total, logs)
	}
}
