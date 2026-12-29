package db

import (
	"database/sql"
	"path/filepath"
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
	if got == nil || got.Name != task.Name || !got.EnableGoal || got.WorkspaceURI != task.WorkspaceURI || !got.PreScriptEnabled || got.PreScript != "return true;" || !got.PreScriptInjectResult || got.ConcurrencyPolicy != "self" {
		t.Fatalf("unexpected task returned: %+v", got)
	}

	// Update pre-script & concurrency policy fields
	got.PreScript = "return false;"
	got.PreScriptEnabled = false
	got.PreScriptInjectResult = false
	got.ConcurrencyPolicy = "workspace"
	if err := SaveHostingTask(got); err != nil {
		t.Fatalf("SaveHostingTask(update) failed: %v", err)
	}
	gotUpdated, err := GetHostingTask(task.ID)
	if err != nil || gotUpdated == nil || gotUpdated.PreScriptEnabled || gotUpdated.PreScript != "return false;" || gotUpdated.PreScriptInjectResult || gotUpdated.ConcurrencyPolicy != "workspace" {
		t.Fatalf("expected updated pre-script & concurrency policy fields, got %+v err=%v", gotUpdated, err)
	}

	// Update schedule & status (both nextRun+lastRun and nextRun-only must update last_cascade_id)
	now := time.Now().Truncate(time.Second)
	newNext := now.Add(1 * time.Hour)
	if err := UpdateHostingTaskSchedule(task.ID, &newNext, &now, "cascade-abc-123", "running"); err != nil {
		t.Fatalf("UpdateHostingTaskSchedule failed: %v", err)
	}
	got, _ = GetHostingTask(task.ID)
	if got.LastCascadeID != "cascade-abc-123" || got.LastStatus != "running" {
		t.Fatalf("schedule update mismatch: %+v", got)
	}
	nextOnly := now.Add(2 * time.Hour)
	if err := UpdateHostingTaskSchedule(task.ID, &nextOnly, nil, "cascade-keep-999", "skipped"); err != nil {
		t.Fatalf("UpdateHostingTaskSchedule(nextOnly) failed: %v", err)
	}
	got, _ = GetHostingTask(task.ID)
	if got.LastCascadeID != "cascade-keep-999" || got.LastStatus != "skipped" {
		t.Fatalf("nextOnly schedule update mismatch: %+v", got)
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

	// ListActiveHostingRunCascadeIDs should only return dispatched/waiting IDs for target taskID
	_, _ = SaveHostingRunLog(&HostingRunLog{
		TaskID:        task.ID,
		TaskName:      task.Name,
		WorkspacePath: task.WorkspacePath,
		CascadeID:     "cascade-own-active",
		TriggerSource: "timer",
		Status:        "dispatched",
		Message:       "Own active",
		StartedAt:     now.Format(time.RFC3339),
	})
	_, _ = SaveHostingRunLog(&HostingRunLog{
		TaskID:        task.ID,
		TaskName:      task.Name,
		WorkspacePath: task.WorkspacePath,
		CascadeID:     "cascade-skipped-ext",
		TriggerSource: "timer",
		Status:        "skipped",
		Message:       "External blocker",
		StartedAt:     now.Format(time.RFC3339),
	})
	_, _ = SaveHostingRunLog(&HostingRunLog{
		TaskID:        task.ID + 999,
		TaskName:      "Other Task",
		WorkspacePath: task.WorkspacePath,
		CascadeID:     "cascade-other-task",
		TriggerSource: "timer",
		Status:        "dispatched",
		Message:       "Other task active",
		StartedAt:     now.Format(time.RFC3339),
	})
	activeIDs, err := ListActiveHostingRunCascadeIDs(task.ID)
	if err != nil {
		t.Fatalf("ListActiveHostingRunCascadeIDs failed: %v", err)
	}
	if len(activeIDs) != 2 || activeIDs[0] != "cascade-own-active" || activeIDs[1] != "cascade-wait-456" {
		t.Fatalf("unexpected active IDs for task %d: %+v", task.ID, activeIDs)
	}

	if err := UpdateHostingRunLogStatus("cascade-wait-456", "paused", "Paused manually", time.Now().Format(time.RFC3339)); err != nil {
		t.Fatalf("UpdateHostingRunLogStatus(paused) failed: %v", err)
	}
	logs, total, err = ListHostingRunLogs(10, 0)
	if err != nil || total != 5 {
		t.Fatalf("expected 5 run logs after inserts, got total=%d logs=%+v err=%v", total, logs, err)
	}
	activeIDsAfterPause, err := ListActiveHostingRunCascadeIDs(task.ID)
	if err != nil || len(activeIDsAfterPause) != 1 || activeIDsAfterPause[0] != "cascade-own-active" {
		t.Fatalf("expected only cascade-own-active after pause, got %+v err=%v", activeIDsAfterPause, err)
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

func TestRepoHosting_LegacySchemaMigration(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "antigravity.db")
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite failed: %v", err)
	}
	_, err = legacyDB.Exec(`CREATE TABLE hosting_tasks (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		workspace_uri TEXT NOT NULL,
		workspace_path TEXT NOT NULL,
		prompt TEXT NOT NULL,
		model_id TEXT NOT NULL DEFAULT '',
		enable_goal INTEGER NOT NULL DEFAULT 1,
		schedule_type TEXT NOT NULL DEFAULT 'interval',
		interval_seconds INTEGER NOT NULL DEFAULT 3600,
		daily_time TEXT NOT NULL DEFAULT '02:00',
		next_run_time TEXT,
		last_run_time TEXT,
		last_cascade_id TEXT NOT NULL DEFAULT '',
		last_status TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 1,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	INSERT INTO hosting_tasks (name, workspace_uri, workspace_path, prompt, enabled)
	VALUES ('Legacy Task', 'file:///e:/GPT/legacy', 'e:\\GPT\\legacy', 'Do work', 1);`)
	if err != nil {
		_ = legacyDB.Close()
		t.Fatalf("seed legacy schema failed: %v", err)
	}
	_ = legacyDB.Close()

	if err := InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB migration failed: %v", err)
	}
	defer CloseDB()

	tasks, err := ListHostingTasks()
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 migrated task, got len=%d err=%v", len(tasks), err)
	}
	if tasks[0].ConcurrencyPolicy != "self" {
		t.Fatalf("expected migrated task concurrency_policy='self', got %q", tasks[0].ConcurrencyPolicy)
	}
	if tasks[0].ExecutionModelID != "" {
		t.Fatalf("expected migrated task execution_model_id='', got %q", tasks[0].ExecutionModelID)
	}
	defer func() {
		_ = DeleteHostingTask(tasks[0].ID)
	}()
}

func TestHostingTaskExecutionModel_CRUDAndLegacyMigration(t *testing.T) {
	tmpDir := t.TempDir()
	if err := InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer CloseDB()

	task := &HostingTask{
		Name:             "Orchestrator Task",
		WorkspaceURI:     "file:///e:/GPT/orch-proj",
		WorkspacePath:    `e:\GPT\orch-proj`,
		Prompt:           "Run refactor",
		ModelID:          "MODEL_PLACEHOLDER_M402",
		ExecutionModelID: "MODEL_PLACEHOLDER_M669",
		EnableGoal:       true,
		ScheduleType:     "interval",
		IntervalSeconds:  1800,
		Enabled:          true,
	}
	if err := SaveHostingTask(task); err != nil {
		t.Fatalf("SaveHostingTask insert failed: %v", err)
	}
	defer func() {
		_ = DeleteHostingTask(task.ID)
	}()

	got, err := GetHostingTask(task.ID)
	if err != nil || got == nil {
		t.Fatalf("GetHostingTask failed: got=%+v err=%v", got, err)
	}
	if got.ModelID != "MODEL_PLACEHOLDER_M402" || got.ExecutionModelID != "MODEL_PLACEHOLDER_M669" {
		t.Fatalf("unexpected model/executor roundtrip: %+v", got)
	}

	got.ExecutionModelID = ""
	if err := SaveHostingTask(got); err != nil {
		t.Fatalf("SaveHostingTask update clear executor failed: %v", err)
	}
	after, err := GetHostingTask(task.ID)
	if err != nil || after == nil || after.ExecutionModelID != "" {
		t.Fatalf("expected cleared execution_model_id, got %+v err=%v", after, err)
	}
}

func TestHostingTaskSlashCommand_CRUDAndLegacyMigration(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "antigravity.db")
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite failed: %v", err)
	}
	_, err = legacyDB.Exec(`CREATE TABLE hosting_tasks (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		workspace_uri TEXT NOT NULL,
		workspace_path TEXT NOT NULL,
		prompt TEXT NOT NULL,
		model_id TEXT NOT NULL DEFAULT '',
		enable_goal INTEGER NOT NULL DEFAULT 1,
		schedule_type TEXT NOT NULL DEFAULT 'interval',
		interval_seconds INTEGER NOT NULL DEFAULT 3600,
		daily_time TEXT NOT NULL DEFAULT '02:00',
		next_run_time TEXT,
		last_run_time TEXT,
		last_cascade_id TEXT NOT NULL DEFAULT '',
		last_status TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 1,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);
	INSERT INTO hosting_tasks (name, workspace_uri, workspace_path, prompt, enable_goal, enabled)
	VALUES ('Legacy Goal', 'file:///e:/GPT/legacy1', 'e:\\GPT\\legacy1', 'Do goal', 1, 1);`)
	if err != nil {
		_ = legacyDB.Close()
		t.Fatalf("seed legacy schema failed: %v", err)
	}
	_ = legacyDB.Close()

	if err := InitDB(tmpDir); err != nil {
		t.Fatalf("InitDB migration failed: %v", err)
	}
	defer CloseDB()

	migrated, err := ListHostingTasks()
	if err != nil || len(migrated) != 1 {
		t.Fatalf("expected 1 migrated task, got len=%d err=%v", len(migrated), err)
	}
	defer func() {
		_ = DeleteHostingTask(migrated[0].ID)
	}()
	if !migrated[0].EnableGoal || migrated[0].SlashCommand != "" || migrated[0].SlashCommandType != "" || migrated[0].SlashCommandPlugin != "" || migrated[0].SlashCommands != nil {
		t.Fatalf("unexpected migrated slash command defaults: %+v", migrated[0])
	}

	task := &HostingTask{
		Name:               "Plugin Skill Task",
		WorkspaceURI:       "file:///e:/GPT/plug-proj",
		WorkspacePath:      `e:\GPT\plug-proj`,
		Prompt:             "Use cloudflare skill",
		EnableGoal:         true,
		SlashCommand:       "plan",
		SlashCommandType:   "SLASH_COMMAND_TYPE_SYSTEM",
		SlashCommandPlugin: "",
		SlashCommands: []HostingSlashCommand{
			{Name: "plan", Type: "SLASH_COMMAND_TYPE_SYSTEM"},
			{Name: "goal", Type: "SLASH_COMMAND_TYPE_SYSTEM"},
			{Name: "agents-sdk", Type: "SLASH_COMMAND_TYPE_SKILL", PluginName: "cloudflare"},
		},
		ScheduleType:    "interval",
		IntervalSeconds: 1800,
		Enabled:         true,
	}
	if err := SaveHostingTask(task); err != nil {
		t.Fatalf("SaveHostingTask insert failed: %v", err)
	}
	defer func() {
		_ = DeleteHostingTask(task.ID)
	}()

	got, err := GetHostingTask(task.ID)
	if err != nil || got == nil {
		t.Fatalf("GetHostingTask failed: got=%+v err=%v", got, err)
	}
	if !got.EnableGoal || got.SlashCommand != "plan" || len(got.SlashCommands) != 3 || got.SlashCommands[2].Name != "agents-sdk" || got.SlashCommands[2].PluginName != "cloudflare" {
		t.Fatalf("unexpected multi slash command roundtrip: %+v", got)
	}

	got.SlashCommand = ""
	got.SlashCommandType = ""
	got.SlashCommandPlugin = ""
	got.SlashCommands = []HostingSlashCommand{}
	got.EnableGoal = false
	if err := SaveHostingTask(got); err != nil {
		t.Fatalf("SaveHostingTask update clear failed: %v", err)
	}
	cleared, err := GetHostingTask(task.ID)
	if err != nil || cleared == nil || cleared.EnableGoal || cleared.SlashCommand != "" || cleared.SlashCommandPlugin != "" || cleared.SlashCommands == nil || len(cleared.SlashCommands) != 0 {
		t.Fatalf("expected cleared slash command fields (explicit empty slice), got %+v err=%v", cleared, err)
	}
}
