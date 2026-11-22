// Package pricing: aigen_model.go —— 基于通用模型的 AI 一键生成计费配置实现。
//
// 用途:用户在「计费配置」选择「按模型生成」时,前端经公共 ModelSearchSelect 选中
// 一个中继服务暴露的模型,调本地中继 /v1/chat/completions 接口让该模型生成定价建议。
// 响应内容经 extractPricingJSON 与 buildResultMap 统一解析成结构化 AIPriceResult。
package pricing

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
)

// modelChatRequest 是 /v1/chat/completions 的 OpenAI 兼容请求体。
type modelChatRequest struct {
	Model       string             `json:"model"`
	Messages    []modelChatMessage `json:"messages"`
	Stream      bool               `json:"stream"`
	Temperature *float64           `json:"temperature,omitempty"`
}

// GenerateByModelOptions 控制模型模式生成的可选参数(公开目录查价、原始全名上下文、批次上限)。
type GenerateByModelOptions struct {
	Catalog    *PricingCatalog
	RawNameMap map[string]string
	BatchSize  int
}

// modelChatMessage 是聊天消息体。
type modelChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// modelChatResponse 是非流式响应的解析结构。
type modelChatResponse struct {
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

// GenerateByModel 调用指定的通用模型(经本地中继 /v1/chat/completions)为一批模型生成单价建议。
// 保留原始签名供历史调用方与纯 LLM 单测使用。
func GenerateByModel(
	ctx context.Context,
	client *http.Client,
	endpointURL string,
	model string,
	models []string,
	progressFn func(stage, status string),
) (map[string]AIPriceResult, error) {
	return GenerateByModelWithOptions(ctx, client, endpointURL, model, models, GenerateByModelOptions{}, progressFn)
}

// GenerateByModelWithOptions 先核对公开价格目录(若注入),再将未命中模型按小批次交由指定模型生成定价。
func GenerateByModelWithOptions(
	ctx context.Context,
	client *http.Client,
	endpointURL string,
	model string,
	models []string,
	opts GenerateByModelOptions,
	progressFn func(stage, status string),
) (map[string]AIPriceResult, error) {
	result := make(map[string]AIPriceResult, len(models))
	if len(models) == 0 {
		return result, nil
	}
	trimmedModel := strings.TrimSpace(model)
	if trimmedModel == "" {
		if progressFn != nil {
			progressFn("error", "未选择生成用的模型")
		}
		return result, errors.New("未选择生成用的模型")
	}
	trimmedEndpoint := strings.TrimSpace(endpointURL)
	if trimmedEndpoint == "" {
		if progressFn != nil {
			progressFn("error", "中继端点未就绪")
		}
		return result, errors.New("中继端点未就绪")
	}

	if client == nil {
		client = &http.Client{Timeout: 180 * time.Second}
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
	}

	if progressFn != nil {
		progressFn("calling-model", fmt.Sprintf("正在核对公开价格并调用模型 %s...", trimmedModel))
	}

	catalogHits, remaining := resolveCandidatesFromCatalog(ctx, opts.Catalog, models, opts.RawNameMap)
	for k, v := range catalogHits {
		result[k] = v
	}
	if len(remaining) == 0 {
		if progressFn != nil {
			progressFn("parse-result", "公开价格目录已完整匹配...")
			progressFn("done", "生成完成")
		}
		return result, nil
	}

	// Stage 2: 仅当注入了公开目录时,先由所选模型把非标前缀/后缀/别名识别为真实标准型号,再二次查目录。
	if opts.Catalog != nil && len(remaining) > 0 {
		if progressFn != nil {
			progressFn("calling-model", fmt.Sprintf("正在使用模型 %s 识别别名型号并二次核对公开价格...", trimmedModel))
		}
		aliasHits, stillRemaining := resolveRemainingViaAIAlias(ctx, opts.Catalog, remaining, opts.RawNameMap, func(prompt string) (string, error) {
			return callChatPromptOnce(ctx, client, trimmedEndpoint, trimmedModel, prompt)
		})
		for k, v := range aliasHits {
			result[k] = v
		}
		remaining = stillRemaining
		if len(remaining) == 0 {
			if progressFn != nil {
				progressFn("parse-result", "公开价格目录已完整匹配...")
				progressFn("done", "生成完成")
			}
			return result, nil
		}
	}

	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = aiPricingBatchSize
	}
	batches := splitStringBatches(remaining, batchSize)

	for idx, batch := range batches {
		if progressFn != nil && len(batches) > 1 {
			progressFn("calling-model", fmt.Sprintf("正在调用模型 %s 生成定价 (%d/%d 批)...", trimmedModel, idx+1, len(batches)))
		}
		content, err := callChatModelOnce(ctx, client, trimmedEndpoint, trimmedModel, batch, opts.RawNameMap)
		if err != nil {
			if progressFn != nil {
				progressFn("error", err.Error())
			}
			return result, err
		}
		extracted := extractPricingJSON(content)
		batchRes := buildResultMapWithRaw(batch, extracted, nil, false, opts.RawNameMap)
		for k, v := range batchRes {
			result[k] = v
		}
	}

	if progressFn != nil {
		progressFn("parse-result", "正在解析定价结果...")
		progressFn("done", "生成完成")
	}
	return result, nil
}

func callChatModelOnce(
	ctx context.Context,
	client *http.Client,
	endpointURL string,
	model string,
	batch []string,
	rawNameMap map[string]string,
) (string, error) {
	prompt := BuildPricingPromptForChat(batch, rawNameMap)
	return callChatPromptOnce(ctx, client, endpointURL, model, prompt)
}

func callChatPromptOnce(
	ctx context.Context,
	client *http.Client,
	endpointURL string,
	model string,
	prompt string,
) (string, error) {
	temp := 0.1
	reqBody := modelChatRequest{
		Model: model,
		Messages: []modelChatMessage{
			{Role: "user", Content: prompt},
		},
		Stream:      false,
		Temperature: &temp,
	}

	jsonBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("序列化请求失败: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewBuffer(jsonBytes))
	if err != nil {
		return "", fmt.Errorf("创建请求失败: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	// 携带本地管理员回环凭据，通过本地中继鉴权
	req.Header.Set("Authorization", "Bearer sk-local-aigen")
	req.Header.Set("User-Agent", "antigravity-desktop/aigen")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("调用模型生成失败: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return "", fmt.Errorf("读取模型响应失败: %w", readErr)
	}

	if resp.StatusCode != http.StatusOK {
		var probe modelChatResponse
		if json.Unmarshal(bodyBytes, &probe) == nil && probe.Error != nil && probe.Error.Message != "" {
			return "", fmt.Errorf("模型生成失败 (HTTP %d): %s", resp.StatusCode, probe.Error.Message)
		}
		snippet := string(bodyBytes)
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		return "", fmt.Errorf("模型生成失败 (HTTP %d): %s", resp.StatusCode, snippet)
	}

	var chatResp modelChatResponse
	if err := json.Unmarshal(bodyBytes, &chatResp); err != nil {
		return "", fmt.Errorf("解析模型响应失败: %w", err)
	}
	if len(chatResp.Choices) == 0 || strings.TrimSpace(chatResp.Choices[0].Message.Content) == "" {
		return "", errors.New("模型未返回任何有效内容")
	}
	return chatResp.Choices[0].Message.Content, nil
}
