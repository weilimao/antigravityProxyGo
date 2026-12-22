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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"antigravity-proxy/internal/db"
)

func TestScheduler_ConcurrencyPoliciesAndSafeStop(t *testing.T) {
	tmpDir := t.TempDir()
	if err := db.InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer db.CloseDB()

	var mu sync.Mutex
	trajectories := map[string]map[string]any{}
	var canceledIDs []string
	var nextSeq atomic.Int32
	var dispatchedCount atomic.Int32

	setTrajectories := func(next map[string]map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		trajectories = next
	}
	getCanceled := func() []string {
		mu.Lock()
		defer mu.Unlock()
		cp := make([]string, len(canceledIDs))
		copy(cp, canceledIDs)
		return cp
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{}`))
		case lsServicePrefix + "GetAllCascadeTrajectories":
			mu.Lock()
			resp := map[string]any{"trajectorySummaries": trajectories}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(resp)
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{"commands":[{"info":{"name":"goal","type":"SLASH_COMMAND_TYPE_SYSTEM","modelFacingText":"GOAL"}}]}`))
		case lsServicePrefix + "StartCascade":
			id := fmt.Sprintf("c-own-%d", nextSeq.Add(1))
			_ = json.NewEncoder(w).Encode(map[string]string{"cascadeId": id})
		case lsServicePrefix + "SendUserCascadeMessage":
			dispatchedCount.Add(1)
			_, _ = w.Write([]byte(`{}`))
		case lsServicePrefix + "CancelCascadeInvocation":
			var req struct {
				CascadeID string `json:"cascadeId"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			canceledIDs = append(canceledIDs, req.CascadeID)
			mu.Unlock()
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	daemonDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_conc.json"),
		[]byte(fmt.Sprintf(`{"pid":888,"httpPort":%d,"csrfToken":"tok"}`, port)), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	sched := NewScheduler(client, nil, nil)

	task := &db.HostingTask{
		Name:            "Self Scoped Task",
		WorkspaceURI:    "file:///e:/GPT/shared-ws",
		WorkspacePath:   `e:\GPT\shared-ws`,
		Prompt:          "Check issues",
		ModelID:         "MODEL_PLACEHOLDER_M532",
		EnableGoal:      true,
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

	// 1. 默认 self 策略：同工作区存在无关手动会话 c-other 时必须正常派发，绝不跳过或劫持
	setTrajectories(map[string]map[string]any{
		"c-other": {
			"status":     "CASCADE_RUN_STATUS_RUNNING",
			"workspaces": []map[string]string{{"workspaceFolderAbsoluteUri": "file:///e:/GPT/shared-ws"}},
		},
	})
	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow (self with c-other) failed: %v", err)
	}
	sched.wg.Wait()
	if dispatchedCount.Load() != 1 {
		t.Fatalf("expected self policy to dispatch despite external c-other, got %d", dispatchedCount.Load())
	}
	got, _ := db.GetHostingTask(task.ID)
	if got.LastCascadeID != "c-own-1" || got.LastStatus != "running" {
		t.Fatalf("expected running c-own-1, got %+v", got)
	}

	// 2. self 策略防自身重入：本任务自身 c-own-1 仍在运行（含 waitingSteps）时必须跳过并同步状态
	setTrajectories(map[string]map[string]any{
		"c-other": {
			"status":     "CASCADE_RUN_STATUS_RUNNING",
			"workspaces": []map[string]string{{"workspaceFolderAbsoluteUri": "file:///e:/GPT/shared-ws"}},
		},
		"c-own-1": {
			"status":     "CASCADE_RUN_STATUS_RUNNING",
			"workspaces": []map[string]string{{"workspaceFolderAbsoluteUri": "file:///e:/GPT/shared-ws"}},
			"waitingSteps": []map[string]any{
				{
					"step": map[string]any{
						"requestedInteraction": map[string]any{
							"askQuestion": map[string]any{
								"questions": []map[string]string{{"question": "Confirm?"}},
							},
						},
					},
				},
			},
		},
	})
	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow (self overlap) failed: %v", err)
	}
	sched.wg.Wait()
	if dispatchedCount.Load() != 1 {
		t.Fatalf("expected self policy to skip overlapping own run c-own-1, got %d", dispatchedCount.Load())
	}
	got, _ = db.GetHostingTask(task.ID)
	if got.LastStatus != "waiting" || got.LastCascadeID != "c-own-1" {
		t.Fatalf("expected waiting c-own-1, got %+v", got)
	}

	// 3. allow 策略：即使本任务自身 c-own-1 仍在活跃，也应允许并发派发 c-own-2
	got.ConcurrencyPolicy = ConcurrencyPolicyAllow
	if err := db.SaveHostingTask(got); err != nil {
		t.Fatalf("SaveHostingTask(allow) failed: %v", err)
	}
	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow (allow) failed: %v", err)
	}
	sched.wg.Wait()
	if dispatchedCount.Load() != 2 {
		t.Fatalf("expected allow policy to dispatch concurrently, got %d", dispatchedCount.Load())
	}
	got, _ = db.GetHostingTask(task.ID)
	if got.LastCascadeID != "c-own-2" || got.LastStatus != "running" {
		t.Fatalf("expected running c-own-2, got %+v", got)
	}

	// 4. self 策略回查历史日志：即使 LastCascadeID 指向已完成的 c-own-2，仍可识别日志中未结束的 c-own-1 并拦截
	got.ConcurrencyPolicy = ConcurrencyPolicySelf
	if err := db.SaveHostingTask(got); err != nil {
		t.Fatalf("SaveHostingTask(self) failed: %v", err)
	}
	setTrajectories(map[string]map[string]any{
		"c-other": {
			"status":     "CASCADE_RUN_STATUS_RUNNING",
			"workspaces": []map[string]string{{"workspaceFolderAbsoluteUri": "file:///e:/GPT/shared-ws"}},
		},
		"c-own-1": {
			"status":     "CASCADE_RUN_STATUS_RUNNING",
			"workspaces": []map[string]string{{"workspaceFolderAbsoluteUri": "file:///e:/GPT/shared-ws"}},
		},
		"c-own-2": {
			"status":     "CASCADE_RUN_STATUS_IDLE",
			"workspaces": []map[string]string{{"workspaceFolderAbsoluteUri": "file:///e:/GPT/shared-ws"}},
		},
	})
	if err := sched.RunTaskNow(task.ID); err != nil {
		t.Fatalf("RunTaskNow (self active history) failed: %v", err)
	}
	sched.wg.Wait()
	if dispatchedCount.Load() != 2 {
		t.Fatalf("expected self policy to detect active c-own-1 from run logs, got %d", dispatchedCount.Load())
	}

	// 5. StopTaskRun 定向中止：工作区同时有 c-own-1 与 c-other，必须仅中止 c-own-1，绝不中止 c-other
	stopped, err := sched.StopTaskRun(task.ID)
	if err != nil || stopped != 1 {
		t.Fatalf("StopTaskRun failed: stopped=%d err=%v", stopped, err)
	}
	canceled := getCanceled()
	if len(canceled) != 1 || canceled[0] != "c-own-1" {
		t.Fatalf("expected only c-own-1 canceled, got %+v", canceled)
	}

	// 6. reconcile 防劫持：任务处于 skipped 且指向已完成会话 c-own-2 时，即使工作区存在 c-other 也不得覆盖 LastCascadeID 或状态
	setTrajectories(map[string]map[string]any{
		"c-other": {
			"status":     "CASCADE_RUN_STATUS_RUNNING",
			"workspaces": []map[string]string{{"workspaceFolderAbsoluteUri": "file:///e:/GPT/shared-ws"}},
		},
		"c-own-2": {
			"status":     "CASCADE_RUN_STATUS_IDLE",
			"workspaces": []map[string]string{{"workspaceFolderAbsoluteUri": "file:///e:/GPT/shared-ws"}},
		},
	})
	now := time.Now()
	_ = db.UpdateHostingTaskSchedule(task.ID, nil, &now, "c-own-2", "skipped")
	sched.SyncRunningTasksNow()
	gotAfterSync, _ := db.GetHostingTask(task.ID)
	if gotAfterSync.LastStatus != "skipped" || gotAfterSync.LastCascadeID != "c-own-2" {
		t.Fatalf("expected skipped task not hijacked by c-other, got %+v", gotAfterSync)
	}
}

func TestScheduler_LegacyConcurrencyPolicyDefaultsSelf(t *testing.T) {
	if NormalizeConcurrencyPolicy("") != ConcurrencyPolicySelf {
		t.Fatalf("expected empty policy -> self")
	}
	if NormalizeConcurrencyPolicy("unknown") != ConcurrencyPolicySelf {
		t.Fatalf("expected unknown policy -> self")
	}
	if NormalizeConcurrencyPolicy("ALLOW") != ConcurrencyPolicyAllow {
		t.Fatalf("expected ALLOW -> allow")
	}
	if NormalizeConcurrencyPolicy(" Workspace ") != ConcurrencyPolicyWorkspace {
		t.Fatalf("expected Workspace -> workspace")
	}
	if IsValidConcurrencyPolicy("invalid") {
		t.Fatalf("expected invalid policy rejected by IsValidConcurrencyPolicy")
	}
	if !IsValidConcurrencyPolicy("") || !IsValidConcurrencyPolicy("self") || !IsValidConcurrencyPolicy("allow") || !IsValidConcurrencyPolicy("workspace") {
		t.Fatalf("expected valid policies accepted by IsValidConcurrencyPolicy")
	}
}
