package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"antigravity-proxy/internal/db"
	"antigravity-proxy/internal/hosting"
)

// handleHostingIPC 处理「悠闲托管」菜单的所有前端 IPC 调用。
func (a *App) handleHostingIPC(channel string, args []interface{}) (string, bool, error) {
	if strings.HasPrefix(channel, "hosting:mcp:") {
		return a.handleHostingMCPIPC(channel, args)
	}
	if strings.HasPrefix(channel, "hosting:prompt:") {
		return a.handleHostingPromptIPC(channel, args)
	}

	marshalResponse := func(val interface{}) (string, error) {
		b, err := json.Marshal(val)
		if err != nil {
			return `{"success":false,"error":"JSON serialization error"}`, nil
		}
		return string(b), nil
	}

	switch channel {
	case "hosting:status":
		if a.hostingClient == nil {
			a.hostingClient = hosting.NewHubClient()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		status := a.hostingClient.GetHubStatus(ctx)
		data, _ := marshalResponse(map[string]interface{}{
			"success": true,
			"status":  status,
		})
		return data, true, nil

	case "hosting:workspaces:list":
		if a.hostingClient == nil {
			a.hostingClient = hosting.NewHubClient()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		workspaces, err := a.hostingClient.ListWorkspaces(ctx)
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": err.Error()})
			return data, true, nil
		}
		data, _ := marshalResponse(map[string]interface{}{
			"success":    true,
			"workspaces": workspaces,
		})
		return data, true, nil

	case "hosting:models:list":
		if a.hostingClient == nil {
			a.hostingClient = hosting.NewHubClient()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		catalog, err := a.hostingClient.GetModelCatalog(ctx)
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": err.Error(), "models": []hosting.ModelOption{}})
			return data, true, nil
		}
		data, _ := marshalResponse(map[string]interface{}{
			"success": true,
			"models":  catalog.Models,
			"catalog": catalog,
		})
		return data, true, nil

	case "hosting:commands:list":
		if a.hostingClient == nil {
			a.hostingClient = hosting.NewHubClient()
		}
		var payload struct {
			WorkspaceURI string `json:"workspaceUri"`
			ModelID      string `json:"modelId"`
		}
		if len(args) > 0 {
			bytesPayload, _ := json.Marshal(args[0])
			_ = json.Unmarshal(bytesPayload, &payload)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		catalog := a.hostingClient.ListSlashCommands(ctx, payload.WorkspaceURI, payload.ModelID)
		data, _ := marshalResponse(map[string]interface{}{
			"success":  true,
			"online":   catalog.Online,
			"commands": catalog.Commands,
			"catalog":  catalog,
		})
		return data, true, nil

	case "hosting:tasks:list":
		if a.hostingScheduler != nil {
			a.hostingScheduler.SyncRunningTasksNow()
		}
		tasks, err := db.ListHostingTasks()
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": err.Error()})
			return data, true, nil
		}
		data, _ := marshalResponse(map[string]interface{}{
			"success": true,
			"tasks":   tasks,
		})
		return data, true, nil

	case "hosting:tasks:save":
		var payload struct {
			ID                    int64  `json:"id"`
			Name                  string `json:"name"`
			WorkspaceURI          string `json:"workspaceUri"`
			WorkspacePath         string `json:"workspacePath"`
			Prompt                string `json:"prompt"`
			ModelID               string `json:"modelId"`
			ExecutionModelID      string `json:"executionModelId"`
			EnableGoal            bool                      `json:"enableGoal"`
			SlashCommand          *string                   `json:"slashCommand"`
			SlashCommandType      string                    `json:"slashCommandType"`
			SlashCommandPlugin    string                    `json:"slashCommandPlugin"`
			SlashCommands         *[]db.HostingSlashCommand `json:"slashCommands"`
			ScheduleType          string  `json:"scheduleType"`
			IntervalSeconds       int    `json:"intervalSeconds"`
			DailyTime             string `json:"dailyTime"`
			PreScriptEnabled      bool   `json:"preScriptEnabled"`
			PreScript             string `json:"preScript"`
			PreScriptInjectResult bool   `json:"preScriptInjectResult"`
			ConcurrencyPolicy     string `json:"concurrencyPolicy"`
			AIPromptEnabled       bool   `json:"aiPromptEnabled"`
			AIPromptModel         string `json:"aiPromptModel"`
			AIPromptFallback      string `json:"aiPromptFallback"`
			Enabled               bool   `json:"enabled"`
		}
		if len(args) > 0 {
			bytesPayload, _ := json.Marshal(args[0])
			_ = json.Unmarshal(bytesPayload, &payload)
		}

		payload.Name = strings.TrimSpace(payload.Name)
		if payload.Name == "" {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "托管任务名称不能为空"})
			return data, true, nil
		}

		rawTarget := strings.TrimSpace(payload.WorkspaceURI)
		if rawTarget == "" {
			rawTarget = strings.TrimSpace(payload.WorkspacePath)
		}
		if rawTarget == "" {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "请选择目标工作区工程"})
			return data, true, nil
		}
		canonicalURI, localPath := hosting.NormalizeWorkspaceURIAndPath(rawTarget)
		if canonicalURI == "" || localPath == "" {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "无效的工作区路径或 URI"})
			return data, true, nil
		}

		if strings.TrimSpace(payload.Prompt) == "" && !(payload.PreScriptEnabled && payload.PreScriptInjectResult) {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "请输入托管派发指令内容"})
			return data, true, nil
		}
		if payload.PreScriptEnabled && strings.TrimSpace(payload.PreScript) == "" {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "启用前置检查脚本时脚本内容不能为空"})
			return data, true, nil
		}

		if payload.ScheduleType != "daily" {
			payload.ScheduleType = "interval"
			if payload.IntervalSeconds < 60 {
				payload.IntervalSeconds = 60
			}
		}
		if strings.TrimSpace(payload.DailyTime) == "" {
			payload.DailyTime = "02:00"
		}
		if !hosting.IsValidConcurrencyPolicy(payload.ConcurrencyPolicy) {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "无效的并发策略，仅支持 self / allow / workspace"})
			return data, true, nil
		}
		payload.ConcurrencyPolicy = hosting.NormalizeConcurrencyPolicy(payload.ConcurrencyPolicy)
		if !hosting.IsValidAIPromptFallback(payload.AIPromptFallback) {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "无效的 AI 编排失败策略，仅支持 fallback / skip"})
			return data, true, nil
		}
		payload.AIPromptFallback = hosting.NormalizeAIPromptFallback(payload.AIPromptFallback)
		payload.AIPromptModel = strings.TrimSpace(payload.AIPromptModel)
		if payload.AIPromptEnabled && payload.AIPromptModel == "" {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "启用 AI 动态生成派发指令时请选择推理模型"})
			return data, true, nil
		}

		payload.ModelID = strings.TrimSpace(payload.ModelID)
		payload.ExecutionModelID = strings.TrimSpace(payload.ExecutionModelID)
		if payload.ModelID == "" {
			payload.ExecutionModelID = ""
		}

		var rawRefs []hosting.SlashCommandRef
		switch {
		case payload.SlashCommands != nil:
			rawRefs = make([]hosting.SlashCommandRef, 0, len(*payload.SlashCommands))
			for _, c := range *payload.SlashCommands {
				rawRefs = append(rawRefs, hosting.SlashCommandRef{
					Name:       c.Name,
					Type:       c.Type,
					PluginName: c.PluginName,
				})
			}
		case payload.SlashCommand != nil:
			single := hosting.SlashCommandRefFromTask(
				*payload.SlashCommand,
				payload.SlashCommandType,
				payload.SlashCommandPlugin,
				false,
			)
			if single.Name != "" {
				rawRefs = []hosting.SlashCommandRef{single}
			}
		default:
			if payload.EnableGoal {
				rawRefs = []hosting.SlashCommandRef{{Name: "goal", Type: hosting.SlashCommandTypeSystem}}
			}
		}
		dbSlashCmds, slashCmd, slashCmdType, slashCmdPlugin, enableGoal := hosting.NormalizeSlashCommandListFields(rawRefs)

		task := db.HostingTask{
			ID:                    payload.ID,
			Name:                  payload.Name,
			WorkspaceURI:          canonicalURI,
			WorkspacePath:         localPath,
			Prompt:                strings.TrimSpace(payload.Prompt),
			ModelID:               payload.ModelID,
			ExecutionModelID:      payload.ExecutionModelID,
			EnableGoal:            enableGoal,
			SlashCommand:          slashCmd,
			SlashCommandType:      slashCmdType,
			SlashCommandPlugin:    slashCmdPlugin,
			SlashCommands:         dbSlashCmds,
			ScheduleType:          payload.ScheduleType,
			IntervalSeconds:       payload.IntervalSeconds,
			DailyTime:             strings.TrimSpace(payload.DailyTime),
			PreScriptEnabled:      payload.PreScriptEnabled,
			PreScript:             payload.PreScript,
			PreScriptInjectResult: payload.PreScriptInjectResult,
			ConcurrencyPolicy:     payload.ConcurrencyPolicy,
			AIPromptEnabled:       payload.AIPromptEnabled,
			AIPromptModel:         payload.AIPromptModel,
			AIPromptFallback:      payload.AIPromptFallback,
			Enabled:               payload.Enabled,
		}

		if task.Enabled {
			nextRun := hosting.ComputeNextRunTime(task.ScheduleType, task.IntervalSeconds, task.DailyTime, time.Now())
			task.NextRunTime = &nextRun
		}

		if err := db.SaveHostingTask(&task); err != nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": err.Error()})
			return data, true, nil
		}

		a.AddLog(fmt.Sprintf("☕ [悠闲托管] 保存托管任务 [%s] -> %s", task.Name, task.WorkspacePath))
		data, _ := marshalResponse(map[string]interface{}{"success": true, "task": task})
		return data, true, nil

	case "hosting:tasks:test-script":
		var payload struct {
			TaskID        int64  `json:"taskId"`
			TaskName      string `json:"taskName"`
			WorkspaceURI  string `json:"workspaceUri"`
			WorkspacePath string `json:"workspacePath"`
			Prompt        string `json:"prompt"`
			Script        string `json:"script"`
		}
		if len(args) > 0 {
			bytesPayload, _ := json.Marshal(args[0])
			_ = json.Unmarshal(bytesPayload, &payload)
		}
		rawTarget := strings.TrimSpace(payload.WorkspaceURI)
		if rawTarget == "" {
			rawTarget = strings.TrimSpace(payload.WorkspacePath)
		}
		canonicalURI, localPath := hosting.NormalizeWorkspaceURIAndPath(rawTarget)
		if localPath == "" {
			localPath = strings.TrimSpace(payload.WorkspacePath)
		}
		if canonicalURI == "" {
			canonicalURI = strings.TrimSpace(payload.WorkspaceURI)
		}
		scriptCtx := hosting.PreScriptContext{
			TaskID:        payload.TaskID,
			TaskName:      strings.TrimSpace(payload.TaskName),
			WorkspaceURI:  canonicalURI,
			WorkspacePath: localPath,
			TriggerSource: "test",
			Prompt:        strings.TrimSpace(payload.Prompt),
		}
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		defer cancel()

		var res hosting.PreScriptResult
		if a.hostingScheduler != nil {
			res = a.hostingScheduler.TestPreScript(ctx, payload.Script, scriptCtx)
		} else {
			res = hosting.NewGojaPreScriptRunner(nil, 15*time.Second).Run(ctx, payload.Script, scriptCtx)
		}
		data, _ := marshalResponse(map[string]interface{}{
			"success": true,
			"result":  res,
		})
		return data, true, nil

	case "hosting:tasks:delete":
		var payload struct {
			ID int64 `json:"id"`
		}
		if len(args) > 0 {
			bytesPayload, _ := json.Marshal(args[0])
			_ = json.Unmarshal(bytesPayload, &payload)
		}
		if payload.ID <= 0 {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "无效的任务 ID"})
			return data, true, nil
		}
		if err := db.DeleteHostingTask(payload.ID); err != nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": err.Error()})
			return data, true, nil
		}
		a.AddLog(fmt.Sprintf("☕ [悠闲托管] 已删除托管任务 ID %d", payload.ID))
		data, _ := marshalResponse(map[string]interface{}{"success": true})
		return data, true, nil

	case "hosting:tasks:toggle":
		var payload struct {
			ID      int64 `json:"id"`
			Enabled bool  `json:"enabled"`
		}
		if len(args) > 0 {
			bytesPayload, _ := json.Marshal(args[0])
			_ = json.Unmarshal(bytesPayload, &payload)
		}
		if payload.ID <= 0 {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "无效的任务 ID"})
			return data, true, nil
		}

		var nextPtr *time.Time
		if payload.Enabled {
			if t, err := db.GetHostingTask(payload.ID); err == nil && t != nil {
				nextRun := hosting.ComputeNextRunTime(t.ScheduleType, t.IntervalSeconds, t.DailyTime, time.Now())
				nextPtr = &nextRun
			}
		}

		if err := db.ToggleHostingTask(payload.ID, payload.Enabled, nextPtr); err != nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": err.Error()})
			return data, true, nil
		}
		if payload.Enabled {
			a.AddLog(fmt.Sprintf("☕ [悠闲托管] 已启用托管任务 ID %d", payload.ID))
		} else {
			a.AddLog(fmt.Sprintf("☕ [悠闲托管] 已停用托管任务 ID %d", payload.ID))
		}
		data, _ := marshalResponse(map[string]interface{}{"success": true})
		return data, true, nil

	case "hosting:tasks:run":
		var payload struct {
			ID int64 `json:"id"`
		}
		if len(args) > 0 {
			bytesPayload, _ := json.Marshal(args[0])
			_ = json.Unmarshal(bytesPayload, &payload)
		}
		if payload.ID <= 0 {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "无效的任务 ID"})
			return data, true, nil
		}
		if a.hostingScheduler == nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "悠闲托管调度器未启动"})
			return data, true, nil
		}
		if err := a.hostingScheduler.RunTaskNow(payload.ID); err != nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": err.Error()})
			return data, true, nil
		}
		data, _ := marshalResponse(map[string]interface{}{"success": true})
		return data, true, nil

	case "hosting:tasks:stop":
		var payload struct {
			ID int64 `json:"id"`
		}
		if len(args) > 0 {
			bytesPayload, _ := json.Marshal(args[0])
			_ = json.Unmarshal(bytesPayload, &payload)
		}
		if payload.ID <= 0 {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "无效的任务 ID"})
			return data, true, nil
		}
		if a.hostingScheduler == nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "悠闲托管调度器未启动"})
			return data, true, nil
		}
		stoppedCount, err := a.hostingScheduler.StopTaskRun(payload.ID)
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": err.Error()})
			return data, true, nil
		}
		data, _ := marshalResponse(map[string]interface{}{
			"success":      true,
			"stoppedCount": stoppedCount,
		})
		return data, true, nil

	case "hosting:tasks:focus":
		var payload struct {
			ID int64 `json:"id"`
		}
		if len(args) > 0 {
			bytesPayload, _ := json.Marshal(args[0])
			_ = json.Unmarshal(bytesPayload, &payload)
		}
		if payload.ID <= 0 {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "无效的任务 ID"})
			return data, true, nil
		}
		if a.hostingScheduler == nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": "悠闲托管调度器未启动"})
			return data, true, nil
		}
		focusRes, err := a.hostingScheduler.FocusTaskCascade(payload.ID)
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": err.Error()})
			return data, true, nil
		}
		data, _ := marshalResponse(map[string]interface{}{
			"success": true,
			"focus":   focusRes,
		})
		return data, true, nil

	case "hosting:logs:list":
		var payload struct {
			Page     int `json:"page"`
			PageSize int `json:"pageSize"`
		}
		if len(args) > 0 {
			bytesPayload, _ := json.Marshal(args[0])
			_ = json.Unmarshal(bytesPayload, &payload)
		}
		if payload.Page <= 0 {
			payload.Page = 1
		}
		if payload.PageSize <= 0 {
			payload.PageSize = 15
		}
		offset := (payload.Page - 1) * payload.PageSize
		logs, total, err := db.ListHostingRunLogs(payload.PageSize, offset)
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": err.Error()})
			return data, true, nil
		}
		data, _ := marshalResponse(map[string]interface{}{
			"success":  true,
			"logs":     logs,
			"total":    total,
			"page":     payload.Page,
			"pageSize": payload.PageSize,
		})
		return data, true, nil

	case "hosting:logs:clear":
		if err := db.ClearHostingRunLogs(); err != nil {
			data, _ := marshalResponse(map[string]interface{}{"success": false, "error": err.Error()})
			return data, true, nil
		}
		a.AddLog("☕ [悠闲托管] 已清空托管执行日志")
		data, _ := marshalResponse(map[string]interface{}{"success": true})
		return data, true, nil
	}

	return "", false, nil
}
