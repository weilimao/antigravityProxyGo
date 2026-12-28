package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"antigravity-proxy/internal/hosting"
)

type ipcTestPromptSynthesizer struct {
	last hosting.AIPromptRequest
	res  hosting.AIPromptResult
	err  error
}

func (s *ipcTestPromptSynthesizer) Synthesize(ctx context.Context, req hosting.AIPromptRequest) (hosting.AIPromptResult, error) {
	s.last = req
	return s.res, s.err
}

func TestRelayPromptSynthesizerAndIPC(t *testing.T) {
	app := NewApp()

	// 1. 中继未启动时安全返回友好错误提示，不 panic
	synth := app.newRelayPromptSynthesizer()
	if _, err := synth.Synthesize(context.Background(), hosting.AIPromptRequest{
		Model:      "gemini-2.5-flash",
		BasePrompt: "巡检报错",
	}); err == nil || !strings.Contains(err.Error(), "本地中继服务未启动") {
		t.Fatalf("expected relay offline error, got %v", err)
	}

	// 2. hosting:tasks:save 校验：启用 AI 动态指令但未选推理模型
	rawSaveMissingModel, handled, err := app.handleHostingIPC("hosting:tasks:save", []interface{}{
		map[string]interface{}{
			"name":            "测试任务",
			"workspacePath":   `E:\GPT\demo`,
			"prompt":          "修复缺陷",
			"aiPromptEnabled": true,
			"aiPromptModel":   "",
		},
	})
	if !handled || err != nil {
		t.Fatalf("expected handled=true err=nil, got handled=%v err=%v", handled, err)
	}
	var saveResp map[string]interface{}
	if uErr := json.Unmarshal([]byte(rawSaveMissingModel), &saveResp); uErr != nil {
		t.Fatalf("unmarshal save response failed: %v", uErr)
	}
	if saveResp["success"] != false || !strings.Contains(saveResp["error"].(string), "推理模型") {
		t.Fatalf("expected missing model validation error, got %s", rawSaveMissingModel)
	}

	// 3. hosting:tasks:save 校验：非法降级策略枚举
	rawSaveBadFallback, handled, err := app.handleHostingIPC("hosting:tasks:save", []interface{}{
		map[string]interface{}{
			"name":             "测试任务",
			"workspacePath":    `E:\GPT\demo`,
			"prompt":           "修复缺陷",
			"aiPromptEnabled":  true,
			"aiPromptModel":    "gemini-2.5-flash",
			"aiPromptFallback": "explode",
		},
	})
	if !handled || err != nil {
		t.Fatalf("expected handled=true err=nil, got handled=%v err=%v", handled, err)
	}
	if !strings.Contains(rawSaveBadFallback, "fallback / skip") {
		t.Fatalf("expected invalid fallback error, got %s", rawSaveBadFallback)
	}

	// 4. hosting:prompt:preview 经 hostingScheduler 调用注入的 PromptSynthesizer
	mockSynth := &ipcTestPromptSynthesizer{
		res: hosting.AIPromptResult{
			Prompt:     "预览生成的最终指令",
			Model:      "gemini-2.5-flash",
			DurationMs: 120,
		},
	}
	app.hostingScheduler = hosting.NewScheduler(hosting.NewHubClient(), nil, nil)
	app.hostingScheduler.SetPromptSynthesizer(mockSynth)

	rawPreview, handled, err := app.handleHostingIPC("hosting:prompt:preview", []interface{}{
		map[string]interface{}{
			"model":                 "gemini-2.5-flash",
			"taskName":              "夜间修复",
			"workspacePath":         `E:\GPT\demo`,
			"enableGoal":            true,
			"prompt":                "修复全部缺陷",
			"preScriptEnabled":      true,
			"preScriptInjectResult": true,
			"preScriptOutput":       `{"count":2}`,
		},
	})
	if !handled || err != nil {
		t.Fatalf("expected preview handled=true err=nil, got handled=%v err=%v", handled, err)
	}
	var previewResp struct {
		Success bool                   `json:"success"`
		Result  hosting.AIPromptResult `json:"result"`
		Error   string                 `json:"error"`
	}
	if uErr := json.Unmarshal([]byte(rawPreview), &previewResp); uErr != nil {
		t.Fatalf("unmarshal preview response failed: %v", uErr)
	}
	if !previewResp.Success || previewResp.Result.Prompt != "预览生成的最终指令" {
		t.Fatalf("unexpected preview response: %s", rawPreview)
	}
	if mockSynth.last.PreScriptOutput != `{"count":2}` || !mockSynth.last.EnableGoal {
		t.Fatalf("unexpected forwarded preview request: %+v", mockSynth.last)
	}
}
