package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// HostingSlashCommand 表示持久化在 hosting_tasks.slash_commands_json 中的单个斜杠指令引用。
type HostingSlashCommand struct {
	Name       string `json:"name"`
	Type       string `json:"type,omitempty"`
	PluginName string `json:"pluginName,omitempty"`
}

// HostingTask 表示一条「悠闲托管」定时派发任务配置。
type HostingTask struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	WorkspaceURI    string     `json:"workspaceUri"`
	WorkspacePath   string     `json:"workspacePath"`
	Prompt                string     `json:"prompt"`
	ModelID               string     `json:"modelId"`
	ExecutionModelID      string     `json:"executionModelId"`
	EnableGoal            bool       `json:"enableGoal"`
	SlashCommand          string                `json:"slashCommand"`
	SlashCommandType      string                `json:"slashCommandType"`
	SlashCommandPlugin    string                `json:"slashCommandPlugin"`
	SlashCommands         []HostingSlashCommand `json:"slashCommands,omitempty"`
	ScheduleType    string     `json:"scheduleType"` // "interval" or "daily"
	IntervalSeconds int        `json:"intervalSeconds"`
	DailyTime       string     `json:"dailyTime"` // "HH:MM"
	NextRunTime     *time.Time `json:"nextRunTime"`
	LastRunTime     *time.Time `json:"lastRunTime"`
	LastCascadeID    string     `json:"lastCascadeId"`
	LastStatus       string     `json:"lastStatus"` // "", "running", "waiting", "success", "paused", "failed", "skipped"
	PreScriptEnabled      bool       `json:"preScriptEnabled"`
	PreScript             string     `json:"preScript"`
	PreScriptInjectResult bool       `json:"preScriptInjectResult"`
	ConcurrencyPolicy     string     `json:"concurrencyPolicy"` // "self" (default), "allow", "workspace"
	AIPromptEnabled       bool       `json:"aiPromptEnabled"`
	AIPromptModel         string     `json:"aiPromptModel"`
	AIPromptFallback      string     `json:"aiPromptFallback"` // "fallback" (default), "skip"
	Enabled               bool       `json:"enabled"`
	CreatedAt       time.Time  `json:"createdAt"`
}

// HostingRunLog 表示一次「悠闲托管」任务派发及跟踪记录。
type HostingRunLog struct {
	ID            int64  `json:"id"`
	TaskID        int64  `json:"taskId"`
	TaskName      string `json:"taskName"`
	WorkspacePath string `json:"workspacePath"`
	CascadeID     string `json:"cascadeId"`
	TriggerSource string `json:"triggerSource"` // "timer" or "manual"
	Status        string `json:"status"`        // "dispatched", "waiting", "completed", "paused", "skipped", "failed"
	Message       string `json:"message"`
	StartedAt     string `json:"startedAt"`
	FinishedAt    string `json:"finishedAt"`
}

// SaveHostingTask 新增或更新悠闲托管任务。
func SaveHostingTask(task *HostingTask) error {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return fmt.Errorf("database not initialized")
	}
	if task == nil {
		return fmt.Errorf("task cannot be nil")
	}
	if task.ScheduleType == "" {
		task.ScheduleType = "interval"
	}
	if task.DailyTime == "" {
		task.DailyTime = "02:00"
	}
	if task.ConcurrencyPolicy == "" {
		task.ConcurrencyPolicy = "self"
	}
	if task.AIPromptFallback == "" {
		task.AIPromptFallback = "fallback"
	}

	var nextStr, lastStr sql.NullString
	if task.NextRunTime != nil {
		nextStr = sql.NullString{String: task.NextRunTime.Format(time.RFC3339), Valid: true}
	}
	if task.LastRunTime != nil {
		lastStr = sql.NullString{String: task.LastRunTime.Format(time.RFC3339), Valid: true}
	}

	enableGoalInt := 0
	if task.EnableGoal {
		enableGoalInt = 1
	}
	preScriptEnabledInt := 0
	if task.PreScriptEnabled {
		preScriptEnabledInt = 1
	}
	preScriptInjectResultInt := 0
	if task.PreScriptInjectResult {
		preScriptInjectResultInt = 1
	}
	aiPromptEnabledInt := 0
	if task.AIPromptEnabled {
		aiPromptEnabledInt = 1
	}
	enabledInt := 0
	if task.Enabled {
		enabledInt = 1
	}

	slashCommandsJSON := marshalHostingSlashCommands(task.SlashCommands)

	if task.ID == 0 {
		query := `INSERT INTO hosting_tasks (
			name, workspace_uri, workspace_path, prompt, model_id, execution_model_id, enable_goal,
			slash_command, slash_command_type, slash_command_plugin, slash_commands_json,
			schedule_type, interval_seconds, daily_time, next_run_time, last_run_time,
			last_cascade_id, last_status, pre_script_enabled, pre_script, pre_script_inject_result,
			concurrency_policy, ai_prompt_enabled, ai_prompt_model, ai_prompt_fallback, enabled
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
		res, err := GlobalDB.Exec(
			query,
			task.Name, task.WorkspaceURI, task.WorkspacePath, task.Prompt, task.ModelID, task.ExecutionModelID, enableGoalInt,
			task.SlashCommand, task.SlashCommandType, task.SlashCommandPlugin, slashCommandsJSON,
			task.ScheduleType, task.IntervalSeconds, task.DailyTime, nextStr, lastStr,
			task.LastCascadeID, task.LastStatus, preScriptEnabledInt, task.PreScript, preScriptInjectResultInt,
			task.ConcurrencyPolicy, aiPromptEnabledInt, task.AIPromptModel, task.AIPromptFallback, enabledInt,
		)
		if err != nil {
			return err
		}
		if id, err := res.LastInsertId(); err == nil {
			task.ID = id
		}
		return nil
	}

	query := `UPDATE hosting_tasks SET
		name = ?, workspace_uri = ?, workspace_path = ?, prompt = ?, model_id = ?, execution_model_id = ?, enable_goal = ?,
		slash_command = ?, slash_command_type = ?, slash_command_plugin = ?, slash_commands_json = ?,
		schedule_type = ?, interval_seconds = ?, daily_time = ?, next_run_time = ?,
		pre_script_enabled = ?, pre_script = ?, pre_script_inject_result = ?,
		concurrency_policy = ?, ai_prompt_enabled = ?, ai_prompt_model = ?, ai_prompt_fallback = ?, enabled = ?
		WHERE id = ?`
	_, err := GlobalDB.Exec(
		query,
		task.Name, task.WorkspaceURI, task.WorkspacePath, task.Prompt, task.ModelID, task.ExecutionModelID, enableGoalInt,
		task.SlashCommand, task.SlashCommandType, task.SlashCommandPlugin, slashCommandsJSON,
		task.ScheduleType, task.IntervalSeconds, task.DailyTime, nextStr,
		preScriptEnabledInt, task.PreScript, preScriptInjectResultInt,
		task.ConcurrencyPolicy, aiPromptEnabledInt, task.AIPromptModel, task.AIPromptFallback, enabledInt, task.ID,
	)
	return err
}

func marshalHostingSlashCommands(cmds []HostingSlashCommand) string {
	if cmds == nil {
		return ""
	}
	b, err := json.Marshal(cmds)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalHostingSlashCommands(raw string) []HostingSlashCommand {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var out []HostingSlashCommand
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil
	}
	if out == nil {
		return []HostingSlashCommand{}
	}
	return out
}

func scanHostingTask(scanner interface {
	Scan(dest ...interface{}) error
}) (*HostingTask, error) {
	var task HostingTask
	var enableGoalInt, preScriptEnabledInt, preScriptInjectResultInt, aiPromptEnabledInt, enabledInt int
	var nextStr, lastStr sql.NullString
	var slashCommandsJSON string
	var createdAtStr string

	err := scanner.Scan(
		&task.ID, &task.Name, &task.WorkspaceURI, &task.WorkspacePath, &task.Prompt,
		&task.ModelID, &task.ExecutionModelID, &enableGoalInt,
		&task.SlashCommand, &task.SlashCommandType, &task.SlashCommandPlugin, &slashCommandsJSON,
		&task.ScheduleType, &task.IntervalSeconds, &task.DailyTime,
		&nextStr, &lastStr, &task.LastCascadeID, &task.LastStatus, &preScriptEnabledInt, &task.PreScript, &preScriptInjectResultInt,
		&task.ConcurrencyPolicy, &aiPromptEnabledInt, &task.AIPromptModel, &task.AIPromptFallback, &enabledInt, &createdAtStr,
	)
	if err != nil {
		return nil, err
	}

	task.SlashCommands = unmarshalHostingSlashCommands(slashCommandsJSON)

	task.EnableGoal = enableGoalInt == 1
	task.PreScriptEnabled = preScriptEnabledInt == 1
	task.PreScriptInjectResult = preScriptInjectResultInt == 1
	task.AIPromptEnabled = aiPromptEnabledInt == 1
	if task.ConcurrencyPolicy == "" {
		task.ConcurrencyPolicy = "self"
	}
	if task.AIPromptFallback == "" {
		task.AIPromptFallback = "fallback"
	}
	task.Enabled = enabledInt == 1

	if nextStr.Valid && nextStr.String != "" {
		if t, err := time.Parse(time.RFC3339, nextStr.String); err == nil {
			task.NextRunTime = &t
		}
	}
	if lastStr.Valid && lastStr.String != "" {
		if t, err := time.Parse(time.RFC3339, lastStr.String); err == nil {
			task.LastRunTime = &t
		}
	}
	if t, err := time.Parse("2006-01-02 15:04:05", createdAtStr); err == nil {
		task.CreatedAt = t
	} else if t, err := time.Parse(time.RFC3339, createdAtStr); err == nil {
		task.CreatedAt = t
	}
	return &task, nil
}

const hostingTaskSelectCols = `id, name, workspace_uri, workspace_path, prompt, model_id, execution_model_id, enable_goal,
	slash_command, slash_command_type, slash_command_plugin, slash_commands_json,
	schedule_type, interval_seconds, daily_time, next_run_time, last_run_time,
	last_cascade_id, last_status, pre_script_enabled, pre_script, pre_script_inject_result,
	concurrency_policy, ai_prompt_enabled, ai_prompt_model, ai_prompt_fallback, enabled, created_at`

// ListHostingTasks 返回全部悠闲托管任务列表（按 ID 倒序）。
func ListHostingTasks() ([]HostingTask, error) {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return nil, fmt.Errorf("database not initialized")
	}

	rows, err := GlobalDB.Query("SELECT " + hostingTaskSelectCols + " FROM hosting_tasks ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tasks := []HostingTask{}
	for rows.Next() {
		t, err := scanHostingTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, *t)
	}
	return tasks, nil
}

// GetHostingTask 按 ID 查询单条悠闲托管任务。
func GetHostingTask(id int64) (*HostingTask, error) {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return nil, fmt.Errorf("database not initialized")
	}

	row := GlobalDB.QueryRow("SELECT "+hostingTaskSelectCols+" FROM hosting_tasks WHERE id = ?", id)
	t, err := scanHostingTask(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return t, nil
}

// DeleteHostingTask 按 ID 删除悠闲托管任务。
func DeleteHostingTask(id int64) error {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return fmt.Errorf("database not initialized")
	}

	_, err := GlobalDB.Exec("DELETE FROM hosting_tasks WHERE id = ?", id)
	return err
}

// ToggleHostingTask 切换任务启停状态，并按需同步下次触发时间。
func ToggleHostingTask(id int64, enabled bool, nextRunTime *time.Time) error {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return fmt.Errorf("database not initialized")
	}

	enabledInt := 0
	if enabled {
		enabledInt = 1
	}

	if nextRunTime != nil {
		_, err := GlobalDB.Exec(
			"UPDATE hosting_tasks SET enabled = ?, next_run_time = ? WHERE id = ?",
			enabledInt, nextRunTime.Format(time.RFC3339), id,
		)
		return err
	}
	_, err := GlobalDB.Exec("UPDATE hosting_tasks SET enabled = ? WHERE id = ?", enabledInt, id)
	return err
}

// UpdateHostingTaskSchedule 更新任务的下次运行时间、上次运行时间、最近会话 ID 与状态。
func UpdateHostingTaskSchedule(id int64, nextRun *time.Time, lastRun *time.Time, lastCascadeID, lastStatus string) error {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return fmt.Errorf("database not initialized")
	}

	var nextStr, lastStr sql.NullString
	if nextRun != nil {
		nextStr = sql.NullString{String: nextRun.Format(time.RFC3339), Valid: true}
	}
	if lastRun != nil {
		lastStr = sql.NullString{String: lastRun.Format(time.RFC3339), Valid: true}
	}

	if nextRun != nil && lastRun != nil {
		_, err := GlobalDB.Exec(
			"UPDATE hosting_tasks SET next_run_time = ?, last_run_time = ?, last_cascade_id = ?, last_status = ? WHERE id = ?",
			nextStr, lastStr, lastCascadeID, lastStatus, id,
		)
		return err
	}
	if nextRun != nil {
		_, err := GlobalDB.Exec(
			"UPDATE hosting_tasks SET next_run_time = ?, last_cascade_id = ?, last_status = ? WHERE id = ?",
			nextStr, lastCascadeID, lastStatus, id,
		)
		return err
	}
	if lastRun != nil {
		_, err := GlobalDB.Exec(
			"UPDATE hosting_tasks SET last_run_time = ?, last_cascade_id = ?, last_status = ? WHERE id = ?",
			lastStr, lastCascadeID, lastStatus, id,
		)
		return err
	}
	_, err := GlobalDB.Exec(
		"UPDATE hosting_tasks SET last_cascade_id = ?, last_status = ? WHERE id = ?",
		lastCascadeID, lastStatus, id,
	)
	return err
}

// UpdateHostingTaskStatus 仅更新最近状态（例如异步检测到远端会话结束后从 running -> success）。
func UpdateHostingTaskStatus(id int64, lastStatus string) error {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return fmt.Errorf("database not initialized")
	}
	_, err := GlobalDB.Exec("UPDATE hosting_tasks SET last_status = ? WHERE id = ?", lastStatus, id)
	return err
}

// SaveHostingRunLog 新增一条托管执行日志。
func SaveHostingRunLog(item *HostingRunLog) (int64, error) {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return 0, fmt.Errorf("database not initialized")
	}
	if item == nil {
		return 0, fmt.Errorf("log item cannot be nil")
	}

	res, err := GlobalDB.Exec(
		`INSERT INTO hosting_run_logs (task_id, task_name, workspace_path, cascade_id, trigger_source, status, message, started_at, finished_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.TaskID, item.TaskName, item.WorkspacePath, item.CascadeID, item.TriggerSource,
		item.Status, item.Message, item.StartedAt, item.FinishedAt,
	)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err == nil {
		item.ID = id
	}
	return item.ID, nil
}

// UpdateHostingRunLogStatus 更新已派发或等待中的日志状态（例如会话结束或人工暂停时更新为 completed/paused）。
func UpdateHostingRunLogStatus(cascadeID, status, message, finishedAt string) error {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return fmt.Errorf("database not initialized")
	}
	if cascadeID == "" {
		return nil
	}
	_, err := GlobalDB.Exec(
		`UPDATE hosting_run_logs SET status = ?, message = CASE WHEN ? != '' THEN ? ELSE message END, finished_at = ?
		 WHERE cascade_id = ? AND status IN ('dispatched', 'waiting')`,
		status, message, message, finishedAt, cascadeID,
	)
	return err
}

// ListActiveHostingRunCascadeIDs 查询指定任务名下仍处于 dispatched/waiting 状态的去重会话 ID（按最新记录倒序）。
func ListActiveHostingRunCascadeIDs(taskID int64) ([]string, error) {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return nil, fmt.Errorf("database not initialized")
	}
	if taskID <= 0 {
		return []string{}, nil
	}

	rows, err := GlobalDB.Query(
		`SELECT cascade_id FROM hosting_run_logs
		 WHERE task_id = ? AND cascade_id != '' AND status IN ('dispatched', 'waiting')
		 GROUP BY cascade_id
		 ORDER BY MAX(id) DESC`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	ids := []string{}
	for rows.Next() {
		var cid string
		if err := rows.Scan(&cid); err != nil {
			return nil, err
		}
		if cid != "" {
			ids = append(ids, cid)
		}
	}
	return ids, nil
}

// ListHostingRunLogs 分页查询托管执行日志。
func ListHostingRunLogs(limit, offset int) ([]HostingRunLog, int, error) {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return nil, 0, fmt.Errorf("database not initialized")
	}

	var total int
	if err := GlobalDB.QueryRow("SELECT COUNT(*) FROM hosting_run_logs").Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := GlobalDB.Query(
		`SELECT id, task_id, task_name, workspace_path, cascade_id, trigger_source, status, message, started_at, finished_at
		 FROM hosting_run_logs ORDER BY id DESC LIMIT ? OFFSET ?`,
		limit, offset,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	logs := []HostingRunLog{}
	for rows.Next() {
		var item HostingRunLog
		if err := rows.Scan(
			&item.ID, &item.TaskID, &item.TaskName, &item.WorkspacePath, &item.CascadeID,
			&item.TriggerSource, &item.Status, &item.Message, &item.StartedAt, &item.FinishedAt,
		); err != nil {
			return nil, 0, err
		}
		logs = append(logs, item)
	}
	return logs, total, nil
}

// ClearHostingRunLogs 清空托管执行日志。
func ClearHostingRunLogs() error {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB == nil {
		return fmt.Errorf("database not initialized")
	}
	_, err := GlobalDB.Exec("DELETE FROM hosting_run_logs")
	return err
}
