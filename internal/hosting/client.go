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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	lsServicePrefix      = "/exa.language_server_pb.LanguageServerService/"
	defaultGoalModelID   = "MODEL_PLACEHOLDER_M532"
	fallbackGoalInstruction = "The user has marked this task with /goal, indicating that this task is intended to run for a long time without user input, e.g. overnight. You should be extra thorough and only stop when you are confident the goal has been completely fulfilled. The system will force you to continue execution, prompting you to audit your work until completion. Once complete, include <!-- GOAL_COMPLETE --> in your response. If the user explicitly asked to stop or cancel this goal, include <!-- GOAL_CANCELLED --> in your response to cancel the goal."
)

// HubClient 负责发现本地 Antigravity LanguageServer Hub 并通过 Connect HTTP+JSON RPC 派发 /goal 任务。
type HubClient struct {
	daemonDir       string
	storageDir      string
	httpClient      *http.Client
	lookupProcesses hubProcessSnapshotFunc
	hubMu           sync.RWMutex
	cachedHub       *HubInstance
	discoverGroup   singleflight.Group
	scanCount       atomic.Int64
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
	catalog, err := c.fetchUserStatusCatalog(ctx, inst, false)
	if err != nil {
		return "", nil, err
	}
	return catalog.DefaultModelID, catalog.Models, nil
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
	info, err := c.ResolveSlashCommand(ctx, inst, workspaceURI, modelID, SlashCommandRef{
		Name: "goal",
		Type: SlashCommandTypeSystem,
	})
	if err != nil || info.Name == "" {
		return fallbackGoalInfo()
	}
	return info
}

// DispatchGoalTask 向 Antigravity 桌面端指定工作区创建新会话并派发任务（支持原生 /goal 长程托管）。
func (c *HubClient) DispatchGoalTask(ctx context.Context, workspaceURI, prompt, modelID string, enableGoal bool) (string, error) {
	return c.DispatchGoalTaskWithExecutor(ctx, workspaceURI, prompt, modelID, "", enableGoal)
}

// DispatchGoalTaskWithExecutor 支持在 SendUserCascadeMessage 中携带可选 planExecuteConfig.executionModel，用于自定义 Orchestrator 规划器与执行器组合。
func (c *HubClient) DispatchGoalTaskWithExecutor(ctx context.Context, workspaceURI, prompt, modelID, executionModelID string, enableGoal bool) (string, error) {
	var ref SlashCommandRef
	if enableGoal {
		ref = SlashCommandRef{
			Name: "goal",
			Type: SlashCommandTypeSystem,
		}
	}
	return c.DispatchTaskWithCommand(ctx, workspaceURI, prompt, modelID, executionModelID, ref)
}

// DispatchTaskWithCommand 向 Antigravity 桌面端指定工作区创建新会话并挂载单个斜杠指令（系统/工作流/自定义技能/插件指令）。
func (c *HubClient) DispatchTaskWithCommand(ctx context.Context, workspaceURI, prompt, modelID, executionModelID string, slashCmd SlashCommandRef) (string, error) {
	var refs []SlashCommandRef
	if strings.TrimSpace(strings.TrimPrefix(slashCmd.Name, "/")) != "" {
		refs = []SlashCommandRef{slashCmd}
	}
	return c.DispatchTaskWithCommands(ctx, workspaceURI, prompt, modelID, executionModelID, refs)
}

// DispatchTaskWithCommands 向 Antigravity 桌面端指定工作区创建新会话并按顺序挂载零个或多个斜杠指令。
func (c *HubClient) DispatchTaskWithCommands(ctx context.Context, workspaceURI, prompt, modelID, executionModelID string, slashCmds []SlashCommandRef) (string, error) {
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

	resolvedModel := c.resolveModelForSlashQuery(ctx, inst, modelID)

	// 先批量解析全部斜杠指令再创建 Cascade，避免任一指令失效时遗留空白会话
	normalizedCmds := NormalizeSlashCommandRefs(slashCmds)
	var resolvedCmds []SlashCommandInfo
	if len(normalizedCmds) > 0 {
		var cmdErr error
		resolvedCmds, cmdErr = c.ResolveSlashCommands(ctx, inst, targetURI, resolvedModel, normalizedCmds)
		if cmdErr != nil {
			return "", cmdErr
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

	// 2. 构造消息项（若挂载斜杠指令，则按顺序注入 SlashCommandScopeItem，多项间以空格分隔）
	items := make([]map[string]any, 0, len(resolvedCmds)*2+1)
	trimmedPrompt := strings.TrimSpace(prompt)
	if trimmedPrompt == "" {
		trimmedPrompt = "请全面检查当前工作区工程中的未完成问题单、报错或待修复项，制定完整方案并逐一修复与验证。"
	}
	if len(resolvedCmds) > 0 {
		for i, cmd := range resolvedCmds {
			if i > 0 {
				items = append(items, map[string]any{"text": " "})
			}
			cmdCopy := cmd
			items = append(items, map[string]any{
				"item": map[string]any{
					"slashCommand": map[string]any{
						"info": &cmdCopy,
					},
				},
			})
		}
		items = append(items, map[string]any{
			"text": " " + trimmedPrompt,
		})
	} else {
		items = append(items, map[string]any{
			"text": trimmedPrompt,
		})
	}

	// 3. SendUserCascadeMessage 触发 Agent 自动执行
	plannerConfig := map[string]any{
		"requestedModel": buildModelOrAlias(resolvedModel),
		"conversational": map[string]any{
			"agenticMode": true,
			"plannerMode": "CONVERSATIONAL_PLANNER_MODE_DEFAULT",
		},
	}
	resolvedExecutor := strings.TrimSpace(executionModelID)
	if resolvedExecutor != "" {
		plannerConfig["planExecuteConfig"] = map[string]any{
			"executionModel": resolvedExecutor,
		}
	}
	sendReq := map[string]any{
		"metadata":  map[string]any{"ideName": "antigravity"},
		"cascadeId": startResp.CascadeID,
		"items":     items,
		"cascadeConfig": map[string]any{
			"plannerConfig": plannerConfig,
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
