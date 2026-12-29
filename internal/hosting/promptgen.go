package hosting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"antigravity-proxy/internal/db"
)

const (
	// AIPromptFallbackFallback 表示 AI 动态编排失败时回退至基础指令继续派发（默认）。
	AIPromptFallbackFallback = "fallback"
	// AIPromptFallbackSkip 表示 AI 动态编排失败时跳过本轮派发。
	AIPromptFallbackSkip = "skip"

	// DefaultAIPromptTimeout 是调度器调用本地回环 LLM 编排 Prompt 的独立超时时间。
	DefaultAIPromptTimeout = 60 * time.Second

	maxAIPromptRequirementRunes     = 8000
	maxAIPromptPreScriptOutputRunes = 16000
	maxAIPromptErrorSnippetBytes    = 300
	aiPromptLocalAuthToken          = "Bearer sk-local-aigen"
	aiPromptUserAgent               = "antigravity-desktop/aigen"
)

// AIPromptRequest 描述一次派发前 AI 动态编排指令所需的全部上下文。
type AIPromptRequest struct {
	Model                 string `json:"model"`
	TaskName              string `json:"taskName"`
	WorkspacePath         string `json:"workspacePath"`
	EnableGoal            bool              `json:"enableGoal"`
	SlashCommand          string            `json:"slashCommand,omitempty"`
	SlashCommandType      string            `json:"slashCommandType,omitempty"`
	SlashCommandPlugin    string            `json:"slashCommandPlugin,omitempty"`
	SlashCommands         []SlashCommandRef `json:"slashCommands,omitempty"`
	BasePrompt            string `json:"basePrompt"`
	PreScriptEnabled      bool   `json:"preScriptEnabled"`
	PreScriptInjectResult bool   `json:"preScriptInjectResult"`
	PreScriptReason       string `json:"preScriptReason,omitempty"`
	PreScriptOutput       string `json:"preScriptOutput,omitempty"`
	LastStatus            string `json:"lastStatus,omitempty"`
	TriggerSource         string `json:"triggerSource,omitempty"`
}

// AIPromptResult 表示 AI 动态编排生成的最终指令结果。
type AIPromptResult struct {
	Prompt     string `json:"prompt"`
	Model      string `json:"model"`
	DurationMs int64  `json:"durationMs"`
}

// PromptSynthesizer 抽象派发前 AI 指令编排能力，便于调度器与中继/网络层解耦及单测替身注入。
type PromptSynthesizer interface {
	Synthesize(ctx context.Context, req AIPromptRequest) (AIPromptResult, error)
}

// NormalizeAIPromptFallback 将失败降级策略归一化为受支持枚举值，空值或未知值回退 fallback。
func NormalizeAIPromptFallback(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case AIPromptFallbackSkip:
		return AIPromptFallbackSkip
	default:
		return AIPromptFallbackFallback
	}
}

// IsValidAIPromptFallback 校验失败降级策略是否合法（空串表示使用默认 fallback）。
func IsValidAIPromptFallback(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", AIPromptFallbackFallback, AIPromptFallbackSkip:
		return true
	default:
		return false
	}
}

func resolvePromptCommandRefs(req AIPromptRequest) []SlashCommandRef {
	if req.SlashCommands != nil {
		return NormalizeSlashCommandRefs(req.SlashCommands)
	}
	single := SlashCommandRefFromTask(req.SlashCommand, req.SlashCommandType, req.SlashCommandPlugin, req.EnableGoal)
	if single.Name == "" {
		return nil
	}
	return []SlashCommandRef{single}
}

func formatPromptCommandLabels(refs []SlashCommandRef) string {
	parts := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.PluginName != "" {
			parts = append(parts, fmt.Sprintf("/%s（插件: %s）", ref.Name, ref.PluginName))
		} else {
			parts = append(parts, "/"+ref.Name)
		}
	}
	return strings.Join(parts, "、")
}

// BuildAIPromptMessages 根据任务上下文与前置脚本输出构造 system / user 提示词。
func BuildAIPromptMessages(req AIPromptRequest) (string, string) {
	var sys strings.Builder
	sys.WriteString("你是「悠闲托管」任务指令编排器，负责把用户的需求与实时上下文整理成一条可直接派发给 Antigravity 编码 Agent 的高质量中文执行指令。\n\n")
	sys.WriteString("输出硬性规则：\n")
	sys.WriteString("1. 只输出最终可直接派发的指令正文，严禁输出寒暄、开场白、解释说明或前后多余的 Markdown 代码围栏。\n")
	sys.WriteString("2. 严禁编造工作区中不存在的文件路径、类/函数名、接口地址或数据库表名；仅基于传入的事实信息组织指令。\n")
	sys.WriteString("3. 结构清晰、边界明确，保留用户基础需求中的全部关键约束、范围与验收标准。\n")
	cmdRefs := resolvePromptCommandRefs(req)
	if len(cmdRefs) == 0 {
		sys.WriteString("4. 当前为普通单轮对话模式：请保持指令聚焦、可执行，并在结尾明确要求输出简洁的修改与验证总结。\n")
	} else if len(cmdRefs) == 1 {
		cmdRef := cmdRefs[0]
		if IsGoalSystemCommand(cmdRef) {
			sys.WriteString("4. 当前已启用 /goal 长程无人值守托管模式：请编写适合一次性持续闭环执行的指令（目标范围 -> 定位分析 -> 完整实现 -> 局部验证测试与清理 -> 完工核验标准），避免让 Agent 在常规步骤反复停顿反问；不要在指令中要求提前输出 <!-- GOAL_COMPLETE -->。\n")
		} else if cmdRef.PluginName != "" {
			fmt.Fprintf(&sys, "4. 当前已挂载 Antigravity 插件 [%s] 的自定义指令 /%s：请围绕该指令的能力与工作方式组织清晰、可执行的指令，不要重复手写 /%s 前缀，也不要在指令中要求提前输出 <!-- GOAL_COMPLETE -->。\n", cmdRef.PluginName, cmdRef.Name, cmdRef.Name)
		} else {
			fmt.Fprintf(&sys, "4. 当前已挂载 Antigravity 指令 /%s：请围绕该指令的工作方式组织清晰、可执行的指令，不要重复手写 /%s 前缀，也不要在指令中要求提前输出 <!-- GOAL_COMPLETE -->。\n", cmdRef.Name, cmdRef.Name)
		}
	} else {
		labels := formatPromptCommandLabels(cmdRefs)
		if HasGoalSystemCommand(cmdRefs) {
			fmt.Fprintf(&sys, "4. 当前已组合挂载多个 Antigravity 指令（%s），且包含 /goal 长程无人值守托管模式：请协同利用各指令的能力编写适合一次性持续闭环执行的指令（目标范围 -> 定位分析 -> 完整实现 -> 局部验证测试与清理 -> 完工核验标准），不要重复手写上述 /xxx 前缀，也不要在指令中要求提前输出 <!-- GOAL_COMPLETE -->。\n", labels)
		} else {
			fmt.Fprintf(&sys, "4. 当前已组合挂载多个 Antigravity 指令（%s）：请围绕这些指令的协同工作方式组织清晰、可执行的指令，不要重复手写上述 /xxx 前缀，也不要在指令中要求提前输出 <!-- GOAL_COMPLETE -->。\n", labels)
		}
	}
	if req.PreScriptEnabled && req.PreScriptInjectResult {
		sys.WriteString("5. 已传入前置检查脚本本轮的实时返回数据：请先去噪提炼关键条目与优先级，再把具体待办融入指令中；若返回数据表明暂无待处理项，请明确指示 Agent 仅做核验与说明，严禁无中生有修改代码。\n")
	}

	var usr strings.Builder
	usr.WriteString("【任务上下文】\n")
	if name := strings.TrimSpace(req.TaskName); name != "" {
		usr.WriteString("- 任务名称: ")
		usr.WriteString(name)
		usr.WriteString("\n")
	}
	if ws := strings.TrimSpace(req.WorkspacePath); ws != "" {
		usr.WriteString("- 目标工作区: ")
		usr.WriteString(ws)
		usr.WriteString("\n")
	}
	if len(cmdRefs) == 0 {
		usr.WriteString("- 执行模式: 普通模式\n")
	} else if len(cmdRefs) == 1 {
		cmdRef := cmdRefs[0]
		if IsGoalSystemCommand(cmdRef) {
			usr.WriteString("- 执行模式: /goal 长程托管模式\n")
		} else if cmdRef.PluginName != "" {
			fmt.Fprintf(&usr, "- 执行模式: /%s 指令模式（插件: %s）\n", cmdRef.Name, cmdRef.PluginName)
		} else {
			fmt.Fprintf(&usr, "- 执行模式: /%s 指令模式\n", cmdRef.Name)
		}
	} else {
		fmt.Fprintf(&usr, "- 执行模式: %s\n", FormatSlashCommandSummary(cmdRefs))
	}
	if src := strings.TrimSpace(req.TriggerSource); src != "" {
		usr.WriteString("- 触发来源: ")
		usr.WriteString(src)
		usr.WriteString("\n")
	}
	if status := strings.TrimSpace(req.LastStatus); status != "" {
		usr.WriteString("- 上次执行状态: ")
		usr.WriteString(status)
		usr.WriteString("\n")
	}

	if base := strings.TrimSpace(req.BasePrompt); base != "" {
		usr.WriteString("\n【用户基础需求 / 指令底稿】\n")
		usr.WriteString(truncateUTF8ByRunes(base, maxAIPromptRequirementRunes))
		usr.WriteString("\n")
	}

	if req.PreScriptEnabled {
		if reason := strings.TrimSpace(req.PreScriptReason); reason != "" {
			usr.WriteString("\n【前置脚本放行说明】\n")
			usr.WriteString(truncateUTF8ByRunes(reason, 1000))
			usr.WriteString("\n")
		}
		if req.PreScriptInjectResult {
			if out := strings.TrimSpace(req.PreScriptOutput); out != "" {
				usr.WriteString("\n【前置脚本本轮返回数据】\n")
				usr.WriteString(truncateUTF8ByRunes(out, maxAIPromptPreScriptOutputRunes))
				usr.WriteString("\n")
			}
		}
	}

	usr.WriteString("\n请基于以上信息直接输出本轮派发给 Antigravity 的最终任务指令。")
	return sys.String(), usr.String()
}

// StripOuterCodeFence 当模型整体被单个 Markdown 代码围栏包裹时安全剥离首尾围栏行。
func StripOuterCodeFence(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}
	firstNL := strings.IndexByte(trimmed, '\n')
	if firstNL < 0 {
		return trimmed
	}
	if !strings.HasSuffix(trimmed, "```") {
		return trimmed
	}
	inner := trimmed[firstNL+1 : len(trimmed)-3]
	return strings.TrimSpace(inner)
}

type aiPromptChatRequest struct {
	Model       string                `json:"model"`
	Messages    []aiPromptChatMessage `json:"messages"`
	Stream      bool                  `json:"stream"`
	Temperature *float64              `json:"temperature,omitempty"`
}

type aiPromptChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type aiPromptChatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

// CallRelayPromptSynthesis 经本地中继 OpenAI 兼容入口调用 LLM 生成最终派发指令。
func CallRelayPromptSynthesis(
	ctx context.Context,
	client *http.Client,
	endpointURL string,
	req AIPromptRequest,
) (AIPromptResult, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return AIPromptResult{}, errors.New("未选择 AI 编排推理模型")
	}
	if strings.TrimSpace(req.BasePrompt) == "" && strings.TrimSpace(req.PreScriptOutput) == "" {
		return AIPromptResult{}, errors.New("基础需求与前置脚本结果均为空，无法生成派发指令")
	}
	if strings.TrimSpace(endpointURL) == "" {
		return AIPromptResult{}, errors.New("本地中继调用地址为空")
	}
	if client == nil {
		client = &http.Client{
			Timeout: DefaultAIPromptTimeout,
			Transport: &http.Transport{
				Proxy: nil,
			},
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	systemPrompt, userPrompt := BuildAIPromptMessages(req)
	temp := 0.2
	bodyPayload := aiPromptChatRequest{
		Model: model,
		Messages: []aiPromptChatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: userPrompt},
		},
		Stream:      false,
		Temperature: &temp,
	}
	jsonBytes, err := json.Marshal(bodyPayload)
	if err != nil {
		return AIPromptResult{}, fmt.Errorf("序列化 AI 编排请求失败: %w", err)
	}

	start := time.Now()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(jsonBytes))
	if err != nil {
		return AIPromptResult{}, fmt.Errorf("创建 AI 编排请求失败: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", aiPromptLocalAuthToken)
	httpReq.Header.Set("User-Agent", aiPromptUserAgent)

	resp, err := client.Do(httpReq)
	durationMs := time.Since(start).Milliseconds()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return AIPromptResult{Model: model, DurationMs: durationMs}, fmt.Errorf("调用 AI 编排模型 [%s] 超时: %w", model, err)
		}
		return AIPromptResult{Model: model, DurationMs: durationMs}, fmt.Errorf("调用本地中继失败: %w", err)
	}
	defer resp.Body.Close()

	respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if readErr != nil {
		return AIPromptResult{Model: model, DurationMs: durationMs}, fmt.Errorf("读取 AI 编排响应失败: %w", readErr)
	}

	if resp.StatusCode != http.StatusOK {
		var probe aiPromptChatResponse
		if json.Unmarshal(respBytes, &probe) == nil && probe.Error != nil && strings.TrimSpace(probe.Error.Message) != "" {
			return AIPromptResult{Model: model, DurationMs: durationMs}, fmt.Errorf("中继返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(probe.Error.Message))
		}
		snippet := strings.TrimSpace(string(respBytes))
		if len(snippet) > maxAIPromptErrorSnippetBytes {
			snippet = snippet[:maxAIPromptErrorSnippetBytes]
		}
		return AIPromptResult{Model: model, DurationMs: durationMs}, fmt.Errorf("中继返回 HTTP %d: %s", resp.StatusCode, snippet)
	}

	var chatResp aiPromptChatResponse
	if err := json.Unmarshal(respBytes, &chatResp); err != nil {
		snippet := strings.TrimSpace(string(respBytes))
		if len(snippet) > maxAIPromptErrorSnippetBytes {
			snippet = snippet[:maxAIPromptErrorSnippetBytes]
		}
		return AIPromptResult{Model: model, DurationMs: durationMs}, fmt.Errorf("解析 AI 编排响应失败: %v, 原始: %s", err, snippet)
	}
	if len(chatResp.Choices) == 0 {
		return AIPromptResult{Model: model, DurationMs: durationMs}, errors.New("AI 编排模型未返回任何内容 (choices 为空)")
	}
	content := StripOuterCodeFence(chatResp.Choices[0].Message.Content)
	if content == "" {
		return AIPromptResult{Model: model, DurationMs: durationMs}, errors.New("AI 编排模型返回了空内容")
	}

	return AIPromptResult{
		Prompt:     content,
		Model:      model,
		DurationMs: durationMs,
	}, nil
}

// resolveEffectivePrompt 在派发前按任务配置执行可选 AI 动态编排，并按 fallback/skip 策略处理异常。
func (s *Scheduler) resolveEffectivePrompt(
	task *db.HostingTask,
	triggerSource string,
	now, nextRun time.Time,
	scriptRes PreScriptResult,
	basePrompt string,
) (effectivePrompt string, note string, skipped bool) {
	if !task.AIPromptEnabled {
		return basePrompt, "", false
	}

	fallbackPolicy := NormalizeAIPromptFallback(task.AIPromptFallback)
	handleErr := func(errMsg string) (string, string, bool) {
		if fallbackPolicy == AIPromptFallbackSkip {
			msg := fmt.Sprintf("AI 动态生成指令失败，已按 skip 策略跳过本轮派发: %s", errMsg)
			s.logf("⏭️ [悠闲托管] 任务 [%s] %s", task.Name, msg)
			_, _ = db.SaveHostingRunLog(&db.HostingRunLog{
				TaskID:        task.ID,
				TaskName:      task.Name,
				WorkspacePath: task.WorkspacePath,
				TriggerSource: triggerSource,
				Status:        "skipped",
				Message:       msg,
				StartedAt:     now.Format(time.RFC3339),
				FinishedAt:    time.Now().Format(time.RFC3339),
			})
			if triggerSource == "timer" {
				_ = db.UpdateHostingTaskSchedule(task.ID, &nextRun, nil, task.LastCascadeID, "skipped")
				s.notifyUpdated()
			} else {
				_ = db.UpdateHostingTaskSchedule(task.ID, nil, nil, task.LastCascadeID, "skipped")
				s.notifyUpdatedWith(map[string]any{
					"skipTaskId":  task.ID,
					"skipMessage": msg,
					"skipStatus":  "skipped",
					"skipKind":    "aiprompt",
				})
			}
			return "", "", true
		}

		warnNote := fmt.Sprintf("AI 编排失败已回退原指令: %s", errMsg)
		s.logf("⚠️ [悠闲托管] 任务 [%s] %s", task.Name, warnNote)
		return basePrompt, warnNote, false
	}

	if s.promptSynthesizer == nil {
		return handleErr("AI 指令编排服务未初始化")
	}

	cmdRefs := SlashCommandRefsFromTask(task.SlashCommands, task.SlashCommand, task.SlashCommandType, task.SlashCommandPlugin, task.EnableGoal)
	var firstCmd SlashCommandRef
	if len(cmdRefs) > 0 {
		firstCmd = cmdRefs[0]
	}
	req := AIPromptRequest{
		Model:                 strings.TrimSpace(task.AIPromptModel),
		TaskName:              task.Name,
		WorkspacePath:         task.WorkspacePath,
		EnableGoal:            HasGoalSystemCommand(cmdRefs),
		SlashCommand:          firstCmd.Name,
		SlashCommandType:      firstCmd.Type,
		SlashCommandPlugin:    firstCmd.PluginName,
		SlashCommands:         cmdRefs,
		BasePrompt:            task.Prompt,
		PreScriptEnabled:      task.PreScriptEnabled,
		PreScriptInjectResult: task.PreScriptInjectResult,
		PreScriptReason:       scriptRes.Reason,
		LastStatus:            task.LastStatus,
		TriggerSource:         triggerSource,
	}
	if task.PreScriptEnabled && task.PreScriptInjectResult {
		req.PreScriptOutput = strings.TrimSpace(scriptRes.OutputText)
	}

	synthCtx, cancel := context.WithTimeout(context.Background(), DefaultAIPromptTimeout)
	defer cancel()

	res, err := s.promptSynthesizer.Synthesize(synthCtx, req)
	if err != nil {
		return handleErr(err.Error())
	}
	prompt := strings.TrimSpace(res.Prompt)
	if prompt == "" {
		return handleErr("AI 返回了空指令")
	}
	usedModel := strings.TrimSpace(res.Model)
	if usedModel == "" {
		usedModel = req.Model
	}
	infoNote := fmt.Sprintf("经 AI 模型 %s 动态编排 %dms，生成 %d 字符", usedModel, res.DurationMs, len([]rune(prompt)))
	s.logf("✨ [悠闲托管] 任务 [%s] %s", task.Name, infoNote)
	return prompt, infoNote, false
}
