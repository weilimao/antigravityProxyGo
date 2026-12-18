package hosting

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	lsServicePrefix      = "/exa.language_server_pb.LanguageServerService/"
	defaultGoalModelID   = "MODEL_PLACEHOLDER_M532"
	fallbackGoalInstruction = "The user has marked this task with /goal, indicating that this task is intended to run for a long time without user input, e.g. overnight. You should be extra thorough and only stop when you are confident the goal has been completely fulfilled. The system will force you to continue execution, prompting you to audit your work until completion. Once complete, include <!-- GOAL_COMPLETE --> in your response. If the user explicitly asked to stop or cancel this goal, include <!-- GOAL_CANCELLED --> in your response to cancel the goal."
)

// HubClient 负责发现本地 Antigravity LanguageServer Hub 并通过 Connect HTTP+JSON RPC 派发 /goal 任务。
type HubClient struct {
	daemonDir  string
	storageDir string
	httpClient *http.Client
}

// NewHubClient 创建默认 HubClient，直连本机 127.0.0.1（绕过系统代理）。
func NewHubClient() *HubClient {
	home, _ := os.UserHomeDir()
	return &HubClient{
		daemonDir:  filepath.Join(home, ".gemini", "antigravity", "daemon"),
		storageDir: DefaultAntigravityStorageDir(),
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				Proxy: nil, // 直连 127.0.0.1，严禁经过本地或系统代理
			},
		},
	}
}

// NewHubClientWithDirs 创建支持自定义目录（测试隔离用）的 HubClient。
func NewHubClientWithDirs(daemonDir, storageDir string, httpClient *http.Client) *HubClient {
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				Proxy: nil,
			},
		}
	}
	return &HubClient{
		daemonDir:  daemonDir,
		storageDir: storageDir,
		httpClient: httpClient,
	}
}

type hubFileCandidate struct {
	inst    HubInstance
	modTime time.Time
}

// DiscoverHub 扫描 ~/.gemini/antigravity/daemon/hub_*.json，优先选择主桌面端 language_server 并通过健康探针校验存活。
func (c *HubClient) DiscoverHub(ctx context.Context) (*HubInstance, error) {
	entries, err := os.ReadDir(c.daemonDir)
	if err != nil {
		return nil, fmt.Errorf("未找到 Antigravity daemon 目录 (%s): %w", c.daemonDir, err)
	}

	var candidates []hubFileCandidate
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "hub_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		fullPath := filepath.Join(c.daemonDir, name)
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		var inst HubInstance
		if err := json.Unmarshal(data, &inst); err != nil {
			continue
		}
		if inst.HTTPPort <= 0 || inst.CSRFToken == "" {
			continue
		}
		inst.FileName = name
		info, err := entry.Info()
		var modTime time.Time
		if err == nil {
			modTime = info.ModTime()
		}
		candidates = append(candidates, hubFileCandidate{inst: inst, modTime: modTime})
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("未发现可用的 Antigravity hub 配置，请确认已启动 Antigravity 客户端")
	}

	// 优先选择桌面主进程 (SubclientType == "")，再按最近更新时间降序探测
	sort.Slice(candidates, func(i, j int) bool {
		iMain := candidates[i].inst.SubclientType == ""
		jMain := candidates[j].inst.SubclientType == ""
		if iMain != jMain {
			return iMain
		}
		return candidates[i].modTime.After(candidates[j].modTime)
	})

	for _, cand := range candidates {
		probeCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		err := c.doRPC(probeCtx, &cand.inst, "GetWorkspaceInfos", map[string]any{}, nil)
		cancel()
		if err == nil {
			instCopy := cand.inst
			return &instCopy, nil
		}
	}

	return nil, fmt.Errorf("未检测到在线的 Antigravity 桌面端服务，请先打开 Antigravity 客户端")
}

func (c *HubClient) doRPC(ctx context.Context, inst *HubInstance, method string, reqBody any, respOut any) error {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("序列化请求失败: %w", err)
	}

	endpoint := fmt.Sprintf("http://127.0.0.1:%d%s%s", inst.HTTPPort, lsServicePrefix, method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Codeium-Csrf-Token", inst.CSRFToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("读取 RPC 响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("RPC %s 返回 HTTP %d: %s", method, resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}
	if respOut != nil && len(rawResp) > 0 {
		if err := json.Unmarshal(rawResp, respOut); err != nil {
			return fmt.Errorf("解析 RPC %s 响应失败: %w", method, err)
		}
	}
	return nil
}

// GetHubStatus 返回当前本地 Antigravity 客户端运行状态及登录用户信息。
func (c *HubClient) GetHubStatus(ctx context.Context) HubStatus {
	inst, err := c.DiscoverHub(ctx)
	if err != nil {
		return HubStatus{Online: false, Error: err.Error()}
	}
	status := HubStatus{
		Online:  true,
		Port:    inst.HTTPPort,
		PID:     inst.PID,
		Version: inst.LSVersion,
	}

	var us struct {
		UserStatus struct {
			Email string `json:"email"`
		} `json:"userStatus"`
	}
	if err := c.doRPC(ctx, inst, "GetUserStatus", map[string]any{}, &us); err == nil {
		status.UserEmail = us.UserStatus.Email
	}
	return status
}

type modelOrAliasJSON struct {
	Model string `json:"model"`
	Alias string `json:"alias"`
}

func (m modelOrAliasJSON) firstID() string {
	if m.Model != "" {
		return m.Model
	}
	return m.Alias
}

// buildModelOrAlias 根据模型标识构造 .exa.codeium_common_pb.ModelOrAlias 结构。
func buildModelOrAlias(modelID string) map[string]any {
	id := strings.TrimSpace(modelID)
	if strings.HasPrefix(id, "MODEL_ALIAS_") {
		return map[string]any{"alias": id}
	}
	return map[string]any{"model": id}
}

func (c *HubClient) fetchUserStatusModels(ctx context.Context, inst *HubInstance) (defaultID string, models []ModelOption, err error) {
	var resp struct {
		UserStatus struct {
			CascadeModelConfigData struct {
				DefaultOverrideModelConfig struct {
					ModelOrAlias modelOrAliasJSON `json:"modelOrAlias"`
				} `json:"defaultOverrideModelConfig"`
				ClientModelConfigs []struct {
					Label        string           `json:"label"`
					ModelOrAlias modelOrAliasJSON `json:"modelOrAlias"`
				} `json:"clientModelConfigs"`
			} `json:"cascadeModelConfigData"`
		} `json:"userStatus"`
	}
	if err := c.doRPC(ctx, inst, "GetUserStatus", map[string]any{}, &resp); err != nil {
		return "", nil, err
	}

	defaultID = resp.UserStatus.CascadeModelConfigData.DefaultOverrideModelConfig.ModelOrAlias.firstID()
	configs := resp.UserStatus.CascadeModelConfigData.ClientModelConfigs
	models = make([]ModelOption, 0, len(configs))
	for _, cfg := range configs {
		id := cfg.ModelOrAlias.firstID()
		if id == "" {
			continue
		}
		models = append(models, ModelOption{
			Label:   cfg.Label,
			ModelID: id,
			Alias:   cfg.ModelOrAlias.Alias,
		})
	}
	if defaultID == "" && len(models) > 0 {
		defaultID = models[0].ModelID
	}
	return defaultID, models, nil
}

// ListModels 查询 Antigravity 客户端当前配置的可用模型列表。
func (c *HubClient) ListModels(ctx context.Context) ([]ModelOption, error) {
	inst, err := c.DiscoverHub(ctx)
	if err != nil {
		return nil, err
	}
	_, models, err := c.fetchUserStatusModels(ctx, inst)
	if err != nil {
		return nil, err
	}
	return models, nil
}

// GetGoalSlashCommand 从 Antigravity LanguageServer 获取系统内置 /goal 指令定义，失败时回退内置标准定义。
func (c *HubClient) GetGoalSlashCommand(ctx context.Context, inst *HubInstance, workspaceURI, modelID string) SlashCommandInfo {
	fallback := SlashCommandInfo{
		Name:            "goal",
		ModelFacingText: fallbackGoalInstruction,
		Type:            "SLASH_COMMAND_TYPE_SYSTEM",
		Icon:            "timer",
	}

	reqBody := map[string]any{
		"metadata":      map[string]any{"ideName": "antigravity"},
		"workspaceUris": []string{workspaceURI},
		"cascadeConfig": map[string]any{
			"plannerConfig": map[string]any{
				"requestedModel": buildModelOrAlias(modelID),
			},
		},
	}
	var resp struct {
		Commands []struct {
			Info SlashCommandInfo `json:"info"`
		} `json:"commands"`
	}
	if err := c.doRPC(ctx, inst, "GetSlashCommands", reqBody, &resp); err == nil {
		for _, cmd := range resp.Commands {
			if cmd.Info.Name == "goal" && cmd.Info.Type == "SLASH_COMMAND_TYPE_SYSTEM" {
				return cmd.Info
			}
		}
	}
	return fallback
}

// DispatchGoalTask 向 Antigravity 桌面端指定工作区创建新会话并派发任务（支持原生 /goal 长程托管）。
func (c *HubClient) DispatchGoalTask(ctx context.Context, workspaceURI, prompt, modelID string, enableGoal bool) (string, error) {
	inst, err := c.DiscoverHub(ctx)
	if err != nil {
		return "", err
	}

	canonicalURI, _ := NormalizeWorkspaceURIAndPath(workspaceURI)
	if canonicalURI == "" {
		canonicalURI = strings.TrimSpace(workspaceURI)
	}
	targetURI := ToAntigravityEncodedURI(canonicalURI)
	projectID, projectFolderURI := c.resolveProjectForWorkspace(ctx, inst, canonicalURI)
	if projectFolderURI != "" {
		targetURI = projectFolderURI
	}

	resolvedModel := strings.TrimSpace(modelID)
	if resolvedModel == "" {
		if defaultID, _, mErr := c.fetchUserStatusModels(ctx, inst); mErr == nil && defaultID != "" {
			resolvedModel = defaultID
		} else {
			resolvedModel = defaultGoalModelID
		}
	}

	// 1. StartCascade 创建绑定 Antigravity Project（或工作区回退）的新 Cascade 会话；
	// 注意：StartCascade 禁止同时传 workspaceUris 与 projectEnvConfig，传入 projectEnvConfig 时会自动写入 projectId 与对应 workspaceUris
	startReq := map[string]any{
		"source": "CORTEX_TRAJECTORY_SOURCE_CASCADE_CLIENT",
	}
	if projectID != "" {
		startReq["projectEnvConfig"] = map[string]any{
			"projectId":                 projectID,
			"defaultProjectEnvironment": map[string]any{},
		}
	} else {
		startReq["workspaceUris"] = []string{targetURI}
	}
	if resolvedModel != "" && !strings.HasPrefix(resolvedModel, "MODEL_ALIAS_") {
		startReq["requestedModel"] = resolvedModel
	}
	var startResp struct {
		CascadeID string `json:"cascadeId"`
	}
	if err := c.doRPC(ctx, inst, "StartCascade", startReq, &startResp); err != nil {
		return "", fmt.Errorf("StartCascade 失败: %w", err)
	}
	if startResp.CascadeID == "" {
		return "", fmt.Errorf("StartCascade 未返回 cascadeId")
	}

	// 2. 构造消息项（若开启 /goal，则注入 SlashCommandScopeItem）
	items := make([]map[string]any, 0, 2)
	trimmedPrompt := strings.TrimSpace(prompt)
	if trimmedPrompt == "" {
		trimmedPrompt = "请全面检查当前工作区工程中的未完成问题单、报错或待修复项，制定完整方案并逐一修复与验证。"
	}
	if enableGoal {
		goalInfo := c.GetGoalSlashCommand(ctx, inst, targetURI, resolvedModel)
		items = append(items, map[string]any{
			"item": map[string]any{
				"slashCommand": map[string]any{
					"info": goalInfo,
				},
			},
		})
		items = append(items, map[string]any{
			"text": " " + trimmedPrompt,
		})
	} else {
		items = append(items, map[string]any{
			"text": trimmedPrompt,
		})
	}

	// 3. SendUserCascadeMessage 触发 Agent 自动执行
	sendReq := map[string]any{
		"metadata":  map[string]any{"ideName": "antigravity"},
		"cascadeId": startResp.CascadeID,
		"items":     items,
		"cascadeConfig": map[string]any{
			"plannerConfig": map[string]any{
				"requestedModel": buildModelOrAlias(resolvedModel),
				"conversational": map[string]any{
					"agenticMode": true,
					"plannerMode": "CONVERSATIONAL_PLANNER_MODE_DEFAULT",
				},
			},
			"executorConfig": map[string]any{
				"enableTasks": true,
			},
		},
	}
	if err := c.doRPC(ctx, inst, "SendUserCascadeMessage", sendReq, nil); err != nil {
		return startResp.CascadeID, fmt.Errorf("SendUserCascadeMessage 失败 (cascadeId=%s): %w", startResp.CascadeID, err)
	}

	return startResp.CascadeID, nil
}
