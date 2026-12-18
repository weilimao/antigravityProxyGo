package hostingmcp

import (
	"encoding/json"
	"fmt"
	"strings"
)

const preScriptGuideURI = "hosting://guide/prescript"
const tasksResourceURI = "hosting://tasks"

type mcpResource struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description"`
	MimeType    string `json:"mimeType"`
}

type mcpPrompt struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Arguments   []mcpPromptArgument `json:"arguments,omitempty"`
}

type mcpPromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

func listResourceDefinitions() []mcpResource {
	return []mcpResource{
		{
			URI:         preScriptGuideURI,
			Name:        "preScriptGuide",
			Description: "「悠闲托管」JS 前置检查脚本沙箱规范、可用内置对象与示例模板",
			MimeType:    "text/markdown",
		},
		{
			URI:         tasksResourceURI,
			Name:        "hostingTasks",
			Description: "当前全部「悠闲托管」任务配置与前置脚本状态（JSON）",
			MimeType:    "application/json",
		},
	}
}

func (d *Dispatcher) handleResourceRead(params json.RawMessage) (any, *jsonRPCError) {
	var req struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &jsonRPCError{Code: -32602, Message: "Invalid params: " + err.Error()}
	}

	switch strings.TrimSpace(req.URI) {
	case preScriptGuideURI:
		return map[string]any{
			"contents": []map[string]any{
				{
					"uri":      preScriptGuideURI,
					"mimeType": "text/markdown",
					"text":     buildPreScriptSpecMarkdown(),
				},
			},
		}, nil
	case tasksResourceURI:
		tasks, err := d.svc.ListTasks()
		if err != nil {
			return nil, &jsonRPCError{Code: -32603, Message: err.Error()}
		}
		raw, _ := json.MarshalIndent(tasks, "", "  ")
		return map[string]any{
			"contents": []map[string]any{
				{
					"uri":      tasksResourceURI,
					"mimeType": "application/json",
					"text":     string(raw),
				},
			},
		}, nil
	default:
		return nil, &jsonRPCError{
			Code:    -32602,
			Message: fmt.Sprintf("Resource not found: %s", req.URI),
		}
	}
}

func listPromptDefinitions() []mcpPrompt {
	return []mcpPrompt{
		{
			Name:        "write-hosting-prescript",
			Description: "根据用户条件需求，自动读取规范、编写「悠闲托管」JS 前置脚本、沙箱试跑验证并保存到指定任务",
			Arguments: []mcpPromptArgument{
				{
					Name:        "requirement",
					Description: "用户希望何时才放行派发给 Antigravity 的判断条件描述",
					Required:    true,
				},
				{
					Name:        "taskId",
					Description: "可选目标托管任务 ID；不填时先调用 hosting_list_tasks 确认或新建任务",
					Required:    false,
				},
			},
		},
	}
}

func (d *Dispatcher) handlePromptGet(params json.RawMessage) (any, *jsonRPCError) {
	var req struct {
		Name      string            `json:"name"`
		Arguments map[string]string `json:"arguments"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, &jsonRPCError{Code: -32602, Message: "Invalid params: " + err.Error()}
	}
	if req.Name != "write-hosting-prescript" {
		return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("Prompt not found: %s", req.Name)}
	}

	requirement := strings.TrimSpace(req.Arguments["requirement"])
	taskID := strings.TrimSpace(req.Arguments["taskId"])
	if requirement == "" {
		requirement = "请先询问或根据目标任务场景检查外部条件是否满足。"
	}

	targetHint := "未指定 taskId，请先调用 hosting_list_tasks 查看现有任务或向用户确认目标任务。"
	if taskID != "" {
		targetHint = fmt.Sprintf("目标托管任务 ID 为 %s，请先调用 hosting_get_task 获取其工作区路径与上下文。", taskID)
	}

	promptText := fmt.Sprintf(
		"请为「悠闲托管」任务编写并验证 JS 前置检查脚本。\n\n"+
			"1. 用户条件需求：%s\n"+
			"2. 任务定位：%s\n"+
			"3. 执行步骤：\n"+
			"   - 调用 hosting_get_prescript_spec 获取 goja 沙箱 API 与返回规范；\n"+
			"   - 编写完整、健壮的前置检查脚本（包含必要的异常处理与 console.log 调试信息）；\n"+
			"   - 调用 hosting_test_prescript 试运行脚本并检查返回的 proceed / reason / logs / error；\n"+
			"   - 确认无错误后调用 hosting_set_prescript 将脚本启用并保存至目标任务，最后向用户汇报测试输出。",
		requirement,
		targetHint,
	)

	return map[string]any{
		"description": "引导 AI 编写、测试并写入悠闲托管 JS 前置脚本",
		"messages": []map[string]any{
			{
				"role": "user",
				"content": map[string]any{
					"type": "text",
					"text": promptText,
				},
			},
		},
	}, nil
}

func buildPreScriptSpecMarkdown() string {
	return `# 「悠闲托管」JS 前置检查脚本沙箱规范 (goja)

## 1. 执行模型与返回值约定
- 运行引擎：纯 Go 内置 ECMAScript 引擎 **goja**（同步执行，无 Node.js / npm 依赖，无 require / import）。
- 包装形式：脚本运行在 ` + "`(function(ctx){ <你的脚本> })(ctx)`" + ` 函数体内，**必须在顶层使用 ` + "`return ...`" + ` 返回结果**。
- 允许的返回值：
  - ` + "`true`" + `：条件满足，放行派发给 Antigravity；
  - ` + "`false`" + ` 或 ` + "`undefined`" + ` / 无 return：条件不满足，跳过本轮（status = ` + "`skipped`" + `）；
  - ` + "`{ proceed: true | false, reason?: string, data?: any }`" + `：带可读原因与业务数据的推荐返回格式。
    - ` + "`reason`" + ` 会写入执行日志；
    - 当任务开启 ` + "`preScriptInjectResult`" + `（接收脚本结果派发任务）时，` + "`data`" + ` / ` + "`result`" + ` / ` + "`payload`" + ` 或对象内的全部额外业务字段将被格式化为 ` + "`outputText`" + `，自动附加到派发给 Antigravity 会话的指令末尾（或原地替换指令中的 ` + "`{{scriptResult}}`" + ` 占位符）。
  - 返回其它非布尔类型会被视作脚本错误并记录为 ` + "`failed`" + `（不派发）。
- 执行超时：默认 **15 秒**，超时将被强制中断。

## 2. 注入的全局对象与 API
1. ` + "`ctx`" + `（当前任务上下文）：
   - ` + "`ctx.taskId`" + ` (number)
   - ` + "`ctx.taskName`" + ` (string)
   - ` + "`ctx.workspaceUri`" + ` (string)
   - ` + "`ctx.workspacePath`" + ` (string)
   - ` + "`ctx.triggerSource`" + ` (string: "timer" | "manual" | "test")
   - ` + "`ctx.prompt`" + ` (string)
   - ` + "`ctx.lastStatus`" + ` (string)
   - ` + "`ctx.lastCascadeId`" + ` (string)
   - ` + "`ctx.lastRunTime`" + ` (string)
2. ` + "`http`" + `（同步 HTTP 客户端，单次请求上限 4MB）：
   - ` + "`http.get(url, opts?)`" + ` / ` + "`http.post(url, body?, opts?)`" + ` / ` + "`http.request(opts)`" + `
   - ` + "`opts`" + `: ` + "`{ method?, url?, headers?: {...}, body?: string|object, timeoutMs?: number }`" + `
   - 返回对象：` + "`{ ok: boolean, status: number, body: string, headers: object, error?: string, json(): any }`" + `
3. ` + "`fs`" + `（文件读取，相对路径自动解析自 ` + "`ctx.workspacePath`" + `）：
   - ` + "`fs.exists(path)`" + ` -> boolean
   - ` + "`fs.readText(path)`" + ` -> string（最大 2MB，失败抛出异常）
4. ` + "`exec(cmd, args?, opts?)`" + `（执行本地命令，默认工作目录为 ` + "`ctx.workspacePath`" + `）：
   - ` + "`args`" + `: string[]；` + "`opts`" + `: ` + "`{ cwd?: string }`" + `
   - 返回对象：` + "`{ ok: boolean, code: number, stdout: string, stderr: string, error?: string }`" + `
5. ` + "`sleep(ms)`" + `：休眠指定毫秒数（支持超时中断）。
6. ` + "`console.log(...)`" + ` / ` + "`console.info/warn/error`" + ` / ` + "`log(...)`" + `：输出调试日志（最多保留 100 条）。

## 3. 编写建议
- 网络或文件检查建议显式处理 ` + "`!res.ok`" + ` 或 ` + "`try { ... } catch (e) { return { proceed: false, reason: ... }; }`" + `，避免偶发接口波动导致频繁标记 failed。
- 注意 goja 仅内置同步 API，**不要使用 ` + "`async/await`" + `、` + "`fetch`" + `、` + "`require`" + `、` + "`process.env`" + `**。
- 写完脚本后务必调用 ` + "`hosting_test_prescript`" + ` 验证，确认无报错且返回结构符合预期后再保存。
`
}
