package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"antigravity-proxy/internal/hosting"
)

// appRelayPromptSynthesizer 适配本地中继回环入口，实现 hosting.PromptSynthesizer，
// 使 internal/hosting 与 internal/relay、internal/settings 保持零直接耦合。
type appRelayPromptSynthesizer struct {
	app *App
}

func (a *App) newRelayPromptSynthesizer() hosting.PromptSynthesizer {
	return &appRelayPromptSynthesizer{app: a}
}

func (s *appRelayPromptSynthesizer) Synthesize(ctx context.Context, req hosting.AIPromptRequest) (hosting.AIPromptResult, error) {
	if s.app == nil {
		return hosting.AIPromptResult{}, errors.New("应用宿主未就绪")
	}
	if s.app.relayServer == nil || !s.app.relayServer.IsRunning() {
		return hosting.AIPromptResult{}, errors.New("本地中继服务未启动，请先启动中继服务后再使用 AI 动态生成指令")
	}
	port := "18444"
	if s.app.settingsMgr != nil {
		if p := strings.TrimSpace(s.app.settingsMgr.GetRelayPort()); p != "" {
			port = p
		}
	}
	endpointPath := "/v1/chat/completions"
	if s.app.relayCompatAPIMgr != nil {
		endpointPath = s.app.relayCompatAPIMgr.ResolveBenchmarkEntryPath(req.Model)
	}
	endpointURL := fmt.Sprintf("http://127.0.0.1:%s%s", port, endpointPath)
	return hosting.CallRelayPromptSynthesis(ctx, localRelayClient, endpointURL, req)
}

// handleHostingPromptIPC 处理 hosting:prompt:* 前缀的前端 IPC 调用（如试生成预览）。
func (a *App) handleHostingPromptIPC(channel string, args []interface{}) (string, bool, error) {
	marshalResponse := func(val interface{}) (string, error) {
		b, err := json.Marshal(val)
		if err != nil {
			return `{"success":false,"error":"JSON serialization error"}`, nil
		}
		return string(b), nil
	}

	switch channel {
	case "hosting:prompt:preview":
		var payload struct {
			Model                 string `json:"model"`
			TaskName              string `json:"taskName"`
			WorkspaceURI          string `json:"workspaceUri"`
			WorkspacePath         string `json:"workspacePath"`
			EnableGoal            bool                       `json:"enableGoal"`
			SlashCommand          string                     `json:"slashCommand"`
			SlashCommandType      string                     `json:"slashCommandType"`
			SlashCommandPlugin    string                     `json:"slashCommandPlugin"`
			SlashCommands         *[]hosting.SlashCommandRef `json:"slashCommands"`
			Prompt                string                     `json:"prompt"`
			PreScriptEnabled      bool                       `json:"preScriptEnabled"`
			PreScriptInjectResult bool                       `json:"preScriptInjectResult"`
			PreScriptReason       string                     `json:"preScriptReason"`
			PreScriptOutput       string                     `json:"preScriptOutput"`
		}
		if len(args) > 0 {
			bytesPayload, _ := json.Marshal(args[0])
			_ = json.Unmarshal(bytesPayload, &payload)
		}

		rawTarget := strings.TrimSpace(payload.WorkspaceURI)
		if rawTarget == "" {
			rawTarget = strings.TrimSpace(payload.WorkspacePath)
		}
		_, localPath := hosting.NormalizeWorkspaceURIAndPath(rawTarget)
		if localPath == "" {
			localPath = strings.TrimSpace(payload.WorkspacePath)
		}

		var cmdRefs []hosting.SlashCommandRef
		if payload.SlashCommands != nil {
			cmdRefs = hosting.NormalizeSlashCommandRefs(*payload.SlashCommands)
		} else {
			single := hosting.SlashCommandRefFromTask(payload.SlashCommand, payload.SlashCommandType, payload.SlashCommandPlugin, payload.EnableGoal)
			if single.Name != "" {
				cmdRefs = []hosting.SlashCommandRef{single}
			} else {
				cmdRefs = []hosting.SlashCommandRef{}
			}
		}
		var firstCmd hosting.SlashCommandRef
		if len(cmdRefs) > 0 {
			firstCmd = cmdRefs[0]
		}
		req := hosting.AIPromptRequest{
			Model:                 strings.TrimSpace(payload.Model),
			TaskName:              strings.TrimSpace(payload.TaskName),
			WorkspacePath:         localPath,
			EnableGoal:            hosting.HasGoalSystemCommand(cmdRefs),
			SlashCommand:          firstCmd.Name,
			SlashCommandType:      firstCmd.Type,
			SlashCommandPlugin:    firstCmd.PluginName,
			SlashCommands:         cmdRefs,
			BasePrompt:            strings.TrimSpace(payload.Prompt),
			PreScriptEnabled:      payload.PreScriptEnabled,
			PreScriptInjectResult: payload.PreScriptInjectResult,
			PreScriptReason:       strings.TrimSpace(payload.PreScriptReason),
			PreScriptOutput:       strings.TrimSpace(payload.PreScriptOutput),
			TriggerSource:         "preview",
		}

		ctx, cancel := context.WithTimeout(context.Background(), hosting.DefaultAIPromptTimeout)
		defer cancel()

		var (
			res hosting.AIPromptResult
			err error
		)
		if a.hostingScheduler != nil {
			res, err = a.hostingScheduler.PreviewAIPrompt(ctx, req)
		} else {
			res, err = a.newRelayPromptSynthesizer().Synthesize(ctx, req)
		}
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{
				"success": false,
				"error":   err.Error(),
			})
			return data, true, nil
		}
		data, _ := marshalResponse(map[string]interface{}{
			"success": true,
			"result":  res,
		})
		return data, true, nil
	}

	return "", false, nil
}
