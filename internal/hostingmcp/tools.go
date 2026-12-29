package hostingmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"antigravity-proxy/internal/db"
	"antigravity-proxy/internal/hosting"
)

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func listToolDefinitions() []mcpTool {
	return []mcpTool{
		{
			Name:        "hosting_get_prescript_spec",
			Description: "获取「悠闲托管」JS 前置检查脚本沙箱规范、可用内置对象(ctx/http/fs/exec/sleep/console.log)、返回值规则及实用模板。编写前置脚本前请优先调用。",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "hosting_list_workspaces",
			Description: "列出当前 Antigravity 客户端已打开及历史记录的工作区工程(uri/path/name/isOpen)。",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "hosting_list_models",
			Description: "列出当前 Antigravity 客户端可用的模型清单(modelId/label/alias)。",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "hosting_list_tasks",
			Description: "列出所有「悠闲托管」任务配置（含任务 ID、工作区、调度周期、前置脚本启用状态及当前脚本内容）。",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "hosting_get_task",
			Description: "根据 taskId 获取单个「悠闲托管」任务的完整配置与最近执行状态。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"taskId": map[string]any{"type": "integer", "description": "托管任务 ID"},
				},
				"required": []string{"taskId"},
			},
		},
		{
			Name:        "hosting_test_prescript",
			Description: "在真实 goja 沙箱中试运行 JS 前置检查脚本（不修改任务、不派发给 Antigravity），返回 proceed/reason/logs/rawValue/durationMs/error。写完或修改脚本后务必先调用本工具验证。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"script":        map[string]any{"type": "string", "description": "待试运行的 JS 前置检查脚本代码"},
					"taskId":        map[string]any{"type": "integer", "description": "可选任务 ID；传入时自动以该任务的工作区和上下文填充 ctx"},
					"workspacePath": map[string]any{"type": "string", "description": "可选工作区本地路径（未传 taskId 时用于 ctx.workspacePath 与 fs/exec 工作目录）"},
					"workspaceUri":  map[string]any{"type": "string", "description": "可选工作区 URI"},
					"prompt":        map[string]any{"type": "string", "description": "可选模拟注入到 ctx.prompt 的文本"},
					"triggerSource": map[string]any{"type": "string", "description": "可选模拟触发来源，默认 test"},
				},
				"required": []string{"script"},
			},
		},
		{
			Name:        "hosting_set_prescript",
			Description: "为指定托管任务写入并启用/停用 JS 前置检查脚本，同时通知桌面端界面实时刷新。默认会在保存前在沙箱验证脚本可正确执行。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"taskId":           map[string]any{"type": "integer", "description": "目标托管任务 ID"},
					"preScript":             map[string]any{"type": "string", "description": "JS 前置检查脚本内容"},
					"preScriptEnabled":      map[string]any{"type": "boolean", "description": "是否启用前置检查脚本，默认 true"},
					"preScriptInjectResult": map[string]any{"type": "boolean", "description": "可选：是否接收脚本返回结果（如 data/result/outputText）并附带派发给会话"},
					"validateFirst":         map[string]any{"type": "boolean", "description": "保存前是否先执行一次沙箱校验（语法/异常拦截），默认 true"},
				},
				"required": []string{"taskId", "preScript"},
			},
		},
		{
			Name:        "hosting_save_task",
			Description: "新建（不传 id 或 id=0）或更新指定 id 的「悠闲托管」任务（支持一并写入前置 JS 脚本），并刷新桌面端任务列表。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":                map[string]any{"type": "integer", "description": "任务 ID；0 或省略表示新建"},
					"name":              map[string]any{"type": "string", "description": "任务名称"},
					"workspacePath":     map[string]any{"type": "string", "description": "工作区本地路径"},
					"workspaceUri":      map[string]any{"type": "string", "description": "工作区 URI"},
					"prompt":            map[string]any{"type": "string", "description": "派发给 Antigravity 的任务指令"},
					"modelId":           map[string]any{"type": "string", "description": "可选模型 ID，空串跟随客户端默认"},
					"executionModelId":  map[string]any{"type": "string", "description": "可选：Orchestrator 自定义规划器/执行器组合时传入执行器模型 ID（如 planExecuteConfig.executionModel）；普通模型或预设 Orchestrator 应留空"},
					"enableGoal":        map[string]any{"type": "boolean", "description": "是否启用 /goal 长程托管模式（未传 slashCommand 时兼容旧调用）"},
					"slashCommand":       map[string]any{"type": "string", "description": "可选：单个 Antigravity 斜杠指令名称（未传 slashCommands 时兼容单选；传空串表示普通对话模式）"},
					"slashCommandType":   map[string]any{"type": "string", "description": "可选：斜杠指令类型（如 SLASH_COMMAND_TYPE_SYSTEM、SLASH_COMMAND_TYPE_SKILL、SLASH_COMMAND_TYPE_WORKFLOW）"},
					"slashCommandPlugin": map[string]any{"type": "string", "description": "可选：当指令来自插件时指定插件名称（如 cloudflare、figma）以消歧同名指令"},
					"slashCommands": map[string]any{
						"type":        "array",
						"description": "可选：按顺序叠加挂载的多个 Antigravity 斜杠指令列表（如 [{name:'goal',type:'SLASH_COMMAND_TYPE_SYSTEM'},{name:'kdocs',type:'SLASH_COMMAND_TYPE_SKILL'}]；传空数组 [] 清空为普通对话模式）",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"name":       map[string]any{"type": "string", "description": "斜杠指令名称（不带前导 /）"},
								"type":       map[string]any{"type": "string", "description": "指令类型（可选）"},
								"pluginName": map[string]any{"type": "string", "description": "插件名（可选，用于同名消歧）"},
							},
							"required": []string{"name"},
						},
					},
					"scheduleType":      map[string]any{"type": "string", "enum": []string{"interval", "daily"}, "description": "调度模式"},
					"intervalSeconds":   map[string]any{"type": "integer", "description": "interval 模式下的间隔秒数（最低 60）"},
					"dailyTime":         map[string]any{"type": "string", "description": "daily 模式下的每日执行时间 HH:MM"},
					"preScriptEnabled":      map[string]any{"type": "boolean", "description": "是否启用前置检查脚本"},
					"preScript":             map[string]any{"type": "string", "description": "前置检查 JS 脚本内容"},
					"preScriptInjectResult": map[string]any{"type": "boolean", "description": "是否接收前置脚本返回结果并附带派发给会话"},
					"concurrencyPolicy":     map[string]any{"type": "string", "enum": []string{"self", "allow", "workspace"}, "description": "并发控制策略：self(默认，仅防本任务自身重入，工作区手动会话不阻塞)、allow(完全允许并发)、workspace(工作区级串行)"},
					"aiPromptEnabled":       map[string]any{"type": "boolean", "description": "可选：是否在每次派发前经本地中继回环调用 AI 结合需求与前置结果动态编排最终指令"},
					"aiPromptModel":         map[string]any{"type": "string", "description": "可选：启用 aiPromptEnabled 时使用的本地中继推理模型名"},
					"aiPromptFallback":      map[string]any{"type": "string", "enum": []string{"fallback", "skip"}, "description": "可选：AI 动态编排失败时的降级策略：fallback(默认，回退基础指令继续派发)、skip(跳过本轮)"},
					"enabled":               map[string]any{"type": "boolean", "description": "是否启用定时调度"},
					"validatePreScript": map[string]any{"type": "boolean", "description": "启用前置脚本时是否保存前先做沙箱校验，默认 true"},
				},
			},
		},
		{
			Name:        "hosting_list_logs",
			Description: "查询「悠闲托管」最近的任务派发、跳过（含前置脚本跳过原因）与失败日志。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit":  map[string]any{"type": "integer", "description": "返回条数，默认 20，最大 100"},
					"offset": map[string]any{"type": "integer", "description": "分页偏移，默认 0"},
				},
			},
		},
		{
			Name:        "hosting_run_task",
			Description: "立即触发执行一次指定的托管任务（仍会执行任务并发策略检查与前置检查脚本门禁）。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"taskId": map[string]any{"type": "integer", "description": "托管任务 ID"},
				},
				"required": []string{"taskId"},
			},
		},
		{
			Name:        "hosting_toggle_task",
			Description: "启用或停用指定托管任务的定时调度。",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"taskId":  map[string]any{"type": "integer", "description": "托管任务 ID"},
					"enabled": map[string]any{"type": "boolean", "description": "true 为启用，false 为停用"},
				},
				"required": []string{"taskId", "enabled"},
			},
		},
	}
}

func (d *Dispatcher) handleToolsCall(ctx context.Context, params json.RawMessage) (any, *jsonRPCError) {
	var req struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &jsonRPCError{Code: -32602, Message: "Invalid params: " + err.Error()}
	}

	var result any
	var err error
	isToolErr := false

	switch req.Name {
	case "hosting_get_prescript_spec":
		result = map[string]any{
			"guideMarkdown": buildPreScriptSpecMarkdown(),
			"templates": map[string]string{
				"http": "// 检查 HTTP 接口决定是否派发\nconst res = http.get('http://127.0.0.1:8080/api/bugs?status=new');\nif (!res.ok) {\n  return { proceed: false, reason: 'HTTP 请求失败: ' + res.status };\n}\nconst data = res.json();\nconst count = Array.isArray(data.items) ? data.items.length : (data.total || 0);\nreturn { proceed: count > 0, reason: '待处理数量: ' + count };",
				"git":  "// 检查工作区是否有未提交变更\nconst git = exec('git', ['status', '--porcelain']);\nif (!git.ok) {\n  return { proceed: false, reason: 'git 检查失败: ' + git.stderr };\n}\nconst changed = git.stdout.trim().length > 0;\nreturn { proceed: changed, reason: changed ? '存在本地变更' : '工作区干净，跳过' };",
			},
		}
	case "hosting_list_workspaces":
		result, err = d.svc.ListWorkspaces(ctx)
	case "hosting_list_models":
		result, err = d.svc.ListModels(ctx)
	case "hosting_list_tasks":
		result, err = d.svc.ListTasks()
	case "hosting_get_task":
		result, err = d.toolGetTask(req.Arguments)
	case "hosting_test_prescript":
		result, err = d.toolTestPreScript(ctx, req.Arguments)
	case "hosting_set_prescript":
		result, isToolErr, err = d.toolSetPreScript(ctx, req.Arguments)
	case "hosting_save_task":
		result, isToolErr, err = d.toolSaveTask(ctx, req.Arguments)
	case "hosting_list_logs":
		result, err = d.toolListLogs(req.Arguments)
	case "hosting_run_task":
		result, err = d.toolRunTask(req.Arguments)
	case "hosting_toggle_task":
		result, err = d.toolToggleTask(req.Arguments)
	default:
		return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("Unknown tool: %s", req.Name)}
	}

	if err != nil {
		return toolErrorPayload(err.Error()), nil
	}
	return toolJSONPayload(result, isToolErr), nil
}

func (d *Dispatcher) toolGetTask(rawArgs json.RawMessage) (any, error) {
	var args struct {
		TaskID int64 `json:"taskId"`
	}
	if err := unmarshalArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.TaskID <= 0 {
		return nil, fmt.Errorf("taskId 必须大于 0")
	}
	task, err := d.svc.GetTask(args.TaskID)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, fmt.Errorf("未找到 taskId=%d 的托管任务", args.TaskID)
	}
	return task, nil
}

func (d *Dispatcher) toolTestPreScript(ctx context.Context, rawArgs json.RawMessage) (any, error) {
	var args struct {
		Script        string `json:"script"`
		TaskID        int64  `json:"taskId"`
		WorkspacePath string `json:"workspacePath"`
		WorkspaceURI  string `json:"workspaceUri"`
		Prompt        string `json:"prompt"`
		TriggerSource string `json:"triggerSource"`
	}
	if err := unmarshalArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	scriptCtx := d.buildPreScriptCtx(args.TaskID, args.WorkspaceURI, args.WorkspacePath, args.Prompt, args.TriggerSource)
	runCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	res := d.svc.TestPreScript(runCtx, args.Script, scriptCtx)
	return map[string]any{
		"context": scriptCtx,
		"result":  res,
	}, nil
}

func (d *Dispatcher) toolSetPreScript(ctx context.Context, rawArgs json.RawMessage) (any, bool, error) {
	var args struct {
		TaskID                int64  `json:"taskId"`
		PreScript             string `json:"preScript"`
		PreScriptEnabled      *bool  `json:"preScriptEnabled"`
		PreScriptInjectResult *bool  `json:"preScriptInjectResult"`
		ValidateFirst         *bool  `json:"validateFirst"`
	}
	if err := unmarshalArgs(rawArgs, &args); err != nil {
		return nil, true, err
	}
	if args.TaskID <= 0 {
		return nil, true, fmt.Errorf("taskId 必须大于 0")
	}
	task, err := d.svc.GetTask(args.TaskID)
	if err != nil {
		return nil, true, err
	}
	if task == nil {
		return nil, true, fmt.Errorf("未找到 taskId=%d 的托管任务", args.TaskID)
	}

	enabled := true
	if args.PreScriptEnabled != nil {
		enabled = *args.PreScriptEnabled
	}
	validateFirst := true
	if args.ValidateFirst != nil {
		validateFirst = *args.ValidateFirst
	}
	if enabled && strings.TrimSpace(args.PreScript) == "" {
		return nil, true, fmt.Errorf("启用前置脚本时 preScript 不能为空")
	}

	var testRes *hosting.PreScriptResult
	if enabled && validateFirst {
		scriptCtx := buildPreScriptCtxFromTask(task, "mcp-validate")
		runCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
		defer cancel()
		r := d.svc.TestPreScript(runCtx, args.PreScript, scriptCtx)
		testRes = &r
		if r.Error != "" {
			return map[string]any{
				"saved":            false,
				"error":            "前置脚本校验未通过，未写入任务: " + r.Error,
				"validationResult": r,
			}, true, nil
		}
	}

	task.PreScriptEnabled = enabled
	task.PreScript = args.PreScript
	if args.PreScriptInjectResult != nil {
		task.PreScriptInjectResult = *args.PreScriptInjectResult
	}
	if task.Enabled && task.NextRunTime == nil {
		nextRun := hosting.ComputeNextRunTime(task.ScheduleType, task.IntervalSeconds, task.DailyTime, time.Now())
		task.NextRunTime = &nextRun
	}
	if err := d.svc.SaveTask(task); err != nil {
		return nil, true, err
	}
	d.svc.Logf("🤖 [Hosting MCP] AI 已更新任务 [%s] (ID:%d) 的前置脚本 (enabled=%v)", task.Name, task.ID, task.PreScriptEnabled)
	d.svc.NotifyUpdated()

	return map[string]any{
		"saved":            true,
		"task":             task,
		"validationResult": testRes,
	}, false, nil
}

func (d *Dispatcher) toolSaveTask(ctx context.Context, rawArgs json.RawMessage) (any, bool, error) {
	var args struct {
		ID                int64   `json:"id"`
		Name              *string `json:"name"`
		WorkspacePath     *string `json:"workspacePath"`
		WorkspaceURI      *string `json:"workspaceUri"`
		Prompt            *string `json:"prompt"`
		ModelID               *string `json:"modelId"`
		ExecutionModelID      *string `json:"executionModelId"`
		EnableGoal            *bool   `json:"enableGoal"`
		SlashCommand          *string                   `json:"slashCommand"`
		SlashCommandType      *string                   `json:"slashCommandType"`
		SlashCommandPlugin    *string                   `json:"slashCommandPlugin"`
		SlashCommands         *[]db.HostingSlashCommand `json:"slashCommands"`
		ScheduleType      *string `json:"scheduleType"`
		IntervalSeconds   *int    `json:"intervalSeconds"`
		DailyTime         *string `json:"dailyTime"`
		PreScriptEnabled      *bool   `json:"preScriptEnabled"`
		PreScript             *string `json:"preScript"`
		PreScriptInjectResult *bool   `json:"preScriptInjectResult"`
		ConcurrencyPolicy     *string `json:"concurrencyPolicy"`
		AIPromptEnabled       *bool   `json:"aiPromptEnabled"`
		AIPromptModel         *string `json:"aiPromptModel"`
		AIPromptFallback      *string `json:"aiPromptFallback"`
		Enabled               *bool   `json:"enabled"`
		ValidatePreScript *bool   `json:"validatePreScript"`
	}
	if err := unmarshalArgs(rawArgs, &args); err != nil {
		return nil, true, err
	}

	var task db.HostingTask
	if args.ID > 0 {
		existing, err := d.svc.GetTask(args.ID)
		if err != nil {
			return nil, true, err
		}
		if existing == nil {
			return nil, true, fmt.Errorf("未找到 id=%d 的托管任务", args.ID)
		}
		task = *existing
	} else {
		task = db.HostingTask{
			EnableGoal:        true,
			SlashCommand:      "goal",
			SlashCommandType:  hosting.SlashCommandTypeSystem,
			SlashCommands:     []db.HostingSlashCommand{{Name: "goal", Type: hosting.SlashCommandTypeSystem}},
			ScheduleType:      "interval",
			IntervalSeconds:   1800,
			DailyTime:         "02:00",
			ConcurrencyPolicy: hosting.ConcurrencyPolicySelf,
			AIPromptFallback:  hosting.AIPromptFallbackFallback,
			Enabled:           true,
		}
	}

	if args.Name != nil {
		task.Name = strings.TrimSpace(*args.Name)
	}
	if task.Name == "" {
		return nil, true, fmt.Errorf("name 不能为空")
	}

	rawTarget := ""
	if args.WorkspaceURI != nil && strings.TrimSpace(*args.WorkspaceURI) != "" {
		rawTarget = strings.TrimSpace(*args.WorkspaceURI)
	} else if args.WorkspacePath != nil && strings.TrimSpace(*args.WorkspacePath) != "" {
		rawTarget = strings.TrimSpace(*args.WorkspacePath)
	}
	if rawTarget != "" {
		uri, path := hosting.NormalizeWorkspaceURIAndPath(rawTarget)
		if uri == "" || path == "" {
			return nil, true, fmt.Errorf("无效的工作区路径或 URI: %s", rawTarget)
		}
		task.WorkspaceURI = uri
		task.WorkspacePath = path
	}
	if task.WorkspaceURI == "" || task.WorkspacePath == "" {
		return nil, true, fmt.Errorf("workspacePath 或 workspaceUri 不能为空")
	}

	if args.Prompt != nil {
		task.Prompt = strings.TrimSpace(*args.Prompt)
	}
	if strings.TrimSpace(task.Prompt) == "" && !(task.PreScriptEnabled && task.PreScriptInjectResult) {
		return nil, true, fmt.Errorf("prompt 不能为空")
	}
	if args.ModelID != nil {
		task.ModelID = strings.TrimSpace(*args.ModelID)
	}
	if args.ExecutionModelID != nil {
		task.ExecutionModelID = strings.TrimSpace(*args.ExecutionModelID)
	}
	if task.ModelID == "" {
		task.ExecutionModelID = ""
	}
	if args.SlashCommands != nil {
		rawRefs := make([]hosting.SlashCommandRef, 0, len(*args.SlashCommands))
		for _, c := range *args.SlashCommands {
			rawRefs = append(rawRefs, hosting.SlashCommandRef{
				Name:       c.Name,
				Type:       c.Type,
				PluginName: c.PluginName,
			})
		}
		task.SlashCommands, task.SlashCommand, task.SlashCommandType, task.SlashCommandPlugin, task.EnableGoal = hosting.NormalizeSlashCommandListFields(rawRefs)
	} else if args.SlashCommand != nil {
		rawType := ""
		rawPlugin := ""
		if args.SlashCommandType != nil {
			rawType = *args.SlashCommandType
		}
		if args.SlashCommandPlugin != nil {
			rawPlugin = *args.SlashCommandPlugin
		}
		single := hosting.SlashCommandRefFromTask(*args.SlashCommand, rawType, rawPlugin, false)
		var rawRefs []hosting.SlashCommandRef
		if single.Name != "" {
			rawRefs = []hosting.SlashCommandRef{single}
		}
		task.SlashCommands, task.SlashCommand, task.SlashCommandType, task.SlashCommandPlugin, task.EnableGoal = hosting.NormalizeSlashCommandListFields(rawRefs)
	} else if args.EnableGoal != nil {
		single := hosting.SlashCommandRefFromTask("", "", "", *args.EnableGoal)
		var rawRefs []hosting.SlashCommandRef
		if single.Name != "" {
			rawRefs = []hosting.SlashCommandRef{single}
		}
		task.SlashCommands, task.SlashCommand, task.SlashCommandType, task.SlashCommandPlugin, task.EnableGoal = hosting.NormalizeSlashCommandListFields(rawRefs)
	}
	if args.ScheduleType != nil {
		if *args.ScheduleType == "daily" {
			task.ScheduleType = "daily"
		} else {
			task.ScheduleType = "interval"
		}
	}
	if args.IntervalSeconds != nil {
		task.IntervalSeconds = *args.IntervalSeconds
	}
	if task.ScheduleType != "daily" && task.IntervalSeconds < 60 {
		task.IntervalSeconds = 60
	}
	if args.DailyTime != nil && strings.TrimSpace(*args.DailyTime) != "" {
		task.DailyTime = strings.TrimSpace(*args.DailyTime)
	}
	if args.PreScriptEnabled != nil {
		task.PreScriptEnabled = *args.PreScriptEnabled
	}
	if args.PreScript != nil {
		task.PreScript = *args.PreScript
	}
	if args.PreScriptInjectResult != nil {
		task.PreScriptInjectResult = *args.PreScriptInjectResult
	}
	if args.ConcurrencyPolicy != nil {
		if !hosting.IsValidConcurrencyPolicy(*args.ConcurrencyPolicy) {
			return nil, true, fmt.Errorf("concurrencyPolicy 无效，仅支持 self / allow / workspace")
		}
		task.ConcurrencyPolicy = hosting.NormalizeConcurrencyPolicy(*args.ConcurrencyPolicy)
	}
	if task.ConcurrencyPolicy == "" {
		task.ConcurrencyPolicy = hosting.ConcurrencyPolicySelf
	}
	if args.AIPromptEnabled != nil {
		task.AIPromptEnabled = *args.AIPromptEnabled
	}
	if args.AIPromptModel != nil {
		task.AIPromptModel = strings.TrimSpace(*args.AIPromptModel)
	}
	if args.AIPromptFallback != nil {
		if !hosting.IsValidAIPromptFallback(*args.AIPromptFallback) {
			return nil, true, fmt.Errorf("aiPromptFallback 无效，仅支持 fallback / skip")
		}
		task.AIPromptFallback = hosting.NormalizeAIPromptFallback(*args.AIPromptFallback)
	}
	if task.AIPromptFallback == "" {
		task.AIPromptFallback = hosting.AIPromptFallbackFallback
	}
	if task.AIPromptEnabled && strings.TrimSpace(task.AIPromptModel) == "" {
		return nil, true, fmt.Errorf("启用 AI 动态生成派发指令时 aiPromptModel 不能为空")
	}
	if args.Enabled != nil {
		task.Enabled = *args.Enabled
	}
	if task.PreScriptEnabled && strings.TrimSpace(task.PreScript) == "" {
		return nil, true, fmt.Errorf("启用前置检查脚本时 preScript 不能为空")
	}

	validatePre := true
	if args.ValidatePreScript != nil {
		validatePre = *args.ValidatePreScript
	}
	var testRes *hosting.PreScriptResult
	if task.PreScriptEnabled && validatePre {
		scriptCtx := buildPreScriptCtxFromTask(&task, "mcp-validate")
		runCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
		defer cancel()
		r := d.svc.TestPreScript(runCtx, task.PreScript, scriptCtx)
		testRes = &r
		if r.Error != "" {
			return map[string]any{
				"saved":            false,
				"error":            "前置脚本校验未通过，未保存任务: " + r.Error,
				"validationResult": r,
			}, true, nil
		}
	}

	if task.Enabled {
		nextRun := hosting.ComputeNextRunTime(task.ScheduleType, task.IntervalSeconds, task.DailyTime, time.Now())
		task.NextRunTime = &nextRun
	}
	if err := d.svc.SaveTask(&task); err != nil {
		return nil, true, err
	}
	d.svc.Logf("🤖 [Hosting MCP] AI 已保存托管任务 [%s] (ID:%d)", task.Name, task.ID)
	d.svc.NotifyUpdated()

	return map[string]any{
		"saved":            true,
		"task":             task,
		"validationResult": testRes,
	}, false, nil
}

func (d *Dispatcher) toolListLogs(rawArgs json.RawMessage) (any, error) {
	var args struct {
		Limit  int `json:"limit"`
		Offset int `json:"offset"`
	}
	_ = unmarshalArgs(rawArgs, &args)
	if args.Limit <= 0 {
		args.Limit = 20
	}
	if args.Limit > 100 {
		args.Limit = 100
	}
	if args.Offset < 0 {
		args.Offset = 0
	}
	logs, total, err := d.svc.ListLogs(args.Limit, args.Offset)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"total": total,
		"logs":  logs,
	}, nil
}

func (d *Dispatcher) toolRunTask(rawArgs json.RawMessage) (any, error) {
	var args struct {
		TaskID int64 `json:"taskId"`
	}
	if err := unmarshalArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.TaskID <= 0 {
		return nil, fmt.Errorf("taskId 必须大于 0")
	}
	if err := d.svc.RunTaskNow(args.TaskID); err != nil {
		return nil, err
	}
	return map[string]any{
		"triggered": true,
		"taskId":    args.TaskID,
	}, nil
}

func (d *Dispatcher) toolToggleTask(rawArgs json.RawMessage) (any, error) {
	var args struct {
		TaskID  int64 `json:"taskId"`
		Enabled bool  `json:"enabled"`
	}
	if err := unmarshalArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	if args.TaskID <= 0 {
		return nil, fmt.Errorf("taskId 必须大于 0")
	}
	if err := d.svc.ToggleTask(args.TaskID, args.Enabled); err != nil {
		return nil, err
	}
	d.svc.NotifyUpdated()
	return map[string]any{
		"updated": true,
		"taskId":  args.TaskID,
		"enabled": args.Enabled,
	}, nil
}

func (d *Dispatcher) buildPreScriptCtx(taskID int64, rawURI, rawPath, prompt, triggerSource string) hosting.PreScriptContext {
	var out hosting.PreScriptContext
	if taskID > 0 {
		if task, err := d.svc.GetTask(taskID); err == nil && task != nil {
			out = buildPreScriptCtxFromTask(task, "test")
		}
	}

	rawTarget := strings.TrimSpace(rawURI)
	if rawTarget == "" {
		rawTarget = strings.TrimSpace(rawPath)
	}
	if rawTarget != "" {
		uri, path := hosting.NormalizeWorkspaceURIAndPath(rawTarget)
		if uri != "" {
			out.WorkspaceURI = uri
		} else {
			out.WorkspaceURI = strings.TrimSpace(rawURI)
		}
		if path != "" {
			out.WorkspacePath = path
		} else {
			out.WorkspacePath = strings.TrimSpace(rawPath)
		}
	}
	if strings.TrimSpace(prompt) != "" {
		out.Prompt = strings.TrimSpace(prompt)
	}
	if strings.TrimSpace(triggerSource) != "" {
		out.TriggerSource = strings.TrimSpace(triggerSource)
	} else if out.TriggerSource == "" {
		out.TriggerSource = "test"
	}
	return out
}

func buildPreScriptCtxFromTask(task *db.HostingTask, triggerSource string) hosting.PreScriptContext {
	lastRunStr := ""
	if task.LastRunTime != nil {
		lastRunStr = task.LastRunTime.Format(time.RFC3339)
	}
	return hosting.PreScriptContext{
		TaskID:        task.ID,
		TaskName:      task.Name,
		WorkspaceURI:  task.WorkspaceURI,
		WorkspacePath: task.WorkspacePath,
		TriggerSource: triggerSource,
		Prompt:        task.Prompt,
		LastStatus:    task.LastStatus,
		LastCascadeID: task.LastCascadeID,
		LastRunTime:   lastRunStr,
	}
}

func unmarshalArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("参数格式错误: %w", err)
	}
	return nil
}

func toolJSONPayload(val any, isErr bool) map[string]any {
	pretty, err := json.MarshalIndent(val, "", "  ")
	if err != nil {
		pretty = []byte(fmt.Sprintf("%v", val))
	}
	res := map[string]any{
		"content": []map[string]any{
			{
				"type": "text",
				"text": string(pretty),
			},
		},
		"isError": isErr,
	}
	if m, ok := val.(map[string]any); ok {
		res["structuredContent"] = m
	}
	return res
}

func toolErrorPayload(msg string) map[string]any {
	return map[string]any{
		"content": []map[string]any{
			{
				"type": "text",
				"text": msg,
			},
		},
		"isError": true,
	}
}
