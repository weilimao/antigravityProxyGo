package db

import (
	"testing"
	"time"
)

func TestRepoHosting_CRUDAndLogs(t *testing.T) {
	tmpDir := t.TempDir()
	if err := InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer CloseDB()

	nextRun := time.Now().Add(30 * time.Minute).Truncate(time.Second)
	task := &HostingTask{
		Name:             "Nightly Bug Sweep",
		WorkspaceURI:     "file:///e:/GPT/sample-project",
		WorkspacePath:    `e:\GPT\sample-project`,
		Prompt:           "Fix all open issues",
		ModelID:          "MODEL_PLACEHOLDER_M532",
		EnableGoal:       true,
		ScheduleType:     "interval",
		IntervalSeconds:  1800,
		DailyTime:        "02:00",
		NextRunTime:      &nextRun,
		PreScriptEnabled:      true,
		PreScript:             "return true;",
		PreScriptInjectResult: true,
		Enabled:               true,
	}

	if err := SaveHostingTask(task); err != nil {
		t.Fatalf("SaveHostingTask failed: %v", err)
	}
	if task.ID == 0 {
		t.Fatalf("expected non-zero ID after insert")
	}

	defer func() {
		_ = DeleteHostingTask(task.ID)
		_ = ClearHostingRunLogs()
	}()

	got, err := GetHostingTask(task.ID)
	if err != nil {
		t.Fatalf("GetHostingTask failed: %v", err)
	}
	if got == nil || got.Name != task.Name || !got.EnableGoal || got.WorkspaceURI != task.WorkspaceURI || !got.PreScriptEnabled || got.PreScript != "return true;" || !got.PreScriptInjectResult {
		t.Fatalf("unexpected task returned: %+v", got)
	}

	// Update pre-script fields
	got.PreScript = "return false;"
	got.PreScriptEnabled = false
	got.PreScriptInjectResult = false
	if err := SaveHostingTask(got); err != nil {
		t.Fatalf("SaveHostingTask(update) failed: %v", err)
	}
	gotUpdated, err := GetHostingTask(task.ID)
	if err != nil || gotUpdated == nil || gotUpdated.PreScriptEnabled || gotUpdated.PreScript != "return false;" || gotUpdated.PreScriptInjectResult {
		t.Fatalf("expected updated pre-script fields, got %+v err=%v", gotUpdated, err)
	}

	// Update schedule & status
	now := time.Now().Truncate(time.Second)
	newNext := now.Add(1 * time.Hour)
	if err := UpdateHostingTaskSchedule(task.ID, &newNext, &now, "cascade-abc-123", "running"); err != nil {
		t.Fatalf("UpdateHostingTaskSchedule failed: %v", err)
	}
	got, _ = GetHostingTask(task.ID)
	if got.LastCascadeID != "cascade-abc-123" || got.LastStatus != "running" {
		t.Fatalf("schedule update mismatch: %+v", got)
	}

	// Save & update run log
	logItem := &HostingRunLog{
		TaskID:        task.ID,
		TaskName:      task.Name,
		WorkspacePath: task.WorkspacePath,
		CascadeID:     "cascade-abc-123",
		TriggerSource: "timer",
		Status:        "dispatched",
		Message:       "Dispatched /goal session",
		StartedAt:     now.Format(time.RFC3339),
	}
	logID, err := SaveHostingRunLog(logItem)
	if err != nil || logID == 0 {
		t.Fatalf("SaveHostingRunLog failed: %v", err)
	}

	if err := UpdateHostingRunLogStatus("cascade-abc-123", "completed", "Finished cleanly", time.Now().Format(time.RFC3339)); err != nil {
		t.Fatalf("UpdateHostingRunLogStatus failed: %v", err)
	}

	logs, total, err := ListHostingRunLogs(10, 0)
	if err != nil || total != 1 || len(logs) != 1 {
		t.Fatalf("ListHostingRunLogs unexpected result: total=%d len=%d err=%v", total, len(logs), err)
	}
	if logs[0].Status != "completed" || logs[0].Message != "Finished cleanly" {
		t.Fatalf("expected completed status, got %+v", logs[0])
	}

	// Test waiting -> paused transition
	waitLog := &HostingRunLog{
		TaskID:        task.ID,
		TaskName:      task.Name,
		WorkspacePath: task.WorkspacePath,
		CascadeID:     "cascade-wait-456",
		TriggerSource: "manual",
		Status:        "dispatched",
		Message:       "Dispatched",
		StartedAt:     now.Format(time.RFC3339),
	}
	if _, err := SaveHostingRunLog(waitLog); err != nil {
		t.Fatalf("SaveHostingRunLog(waitLog) failed: %v", err)
	}
	if err := UpdateHostingRunLogStatus("cascade-wait-456", "waiting", "Waiting user confirmation", ""); err != nil {
		t.Fatalf("UpdateHostingRunLogStatus(waiting) failed: %v", err)
	}
	if err := UpdateHostingRunLogStatus("cascade-wait-456", "paused", "Paused manually", time.Now().Format(time.RFC3339)); err != nil {
		t.Fatalf("UpdateHostingRunLogStatus(paused) failed: %v", err)
	}
	logs, total, err = ListHostingRunLogs(10, 0)
	if err != nil || total != 2 || logs[0].Status != "paused" {
		t.Fatalf("expected waiting->paused transition, got total=%d logs=%+v err=%v", total, logs, err)
	}

	// Toggle off
	if err := ToggleHostingTask(task.ID, false, nil); err != nil {
		t.Fatalf("ToggleHostingTask failed: %v", err)
	}
	got, _ = GetHostingTask(task.ID)
	if got.Enabled {
		t.Fatalf("expected task to be disabled")
	}

	// Teardown check
	if err := ClearHostingRunLogs(); err != nil {
		t.Fatalf("ClearHostingRunLogs failed: %v", err)
	}
	if err := DeleteHostingTask(task.ID); err != nil {
		t.Fatalf("DeleteHostingTask failed: %v", err)
	}
	afterDel, _ := GetHostingTask(task.ID)
	if afterDel != nil {
		t.Fatalf("expected nil after delete, got %+v", afterDel)
	}
}
