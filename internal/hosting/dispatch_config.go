package hosting

import (
	"context"
	"strings"
)

const (
	// agentSurfaceHub 对应 Antigravity 桌面端 Hub 的 AgentSurface 枚举。
	agentSurfaceHub = "AGENT_SURFACE_HUB"
)

// dispatchPlan 描述单次会话派发是否启用 Antigravity 原生 Plan & Execute（Orchestrator）模式及执行器模型枚举。
type dispatchPlan struct {
	planExecute    bool
	executionModel string
}

// buildPlanExecuteAgentSpec 构造激活 Plan & Execute 工具链与协议章节所需的 CustomAgentSpec。
func buildPlanExecuteAgentSpec() map[string]any {
	return map[string]any{
		"builtinAgent": map[string]any{
			"defaultAgent": map[string]any{
				"isGoogle":      false,
				"isInteractive": true,
				"surface":       agentSurfaceHub,
				"planExecute":   true,
			},
		},
	}
}

// resolveDispatchPlan 根据显式执行器模型或 GetAvailableModels 中的 plan-execute-config 动态判定是否启用 Plan & Execute。
func (c *HubClient) resolveDispatchPlan(ctx context.Context, inst *HubInstance, resolvedModel, executionModelID string) dispatchPlan {
	if exec := strings.TrimSpace(executionModelID); exec != "" {
		return dispatchPlan{
			planExecute:    true,
			executionModel: exec,
		}
	}

	modelID := strings.TrimSpace(resolvedModel)
	if modelID == "" || strings.HasPrefix(modelID, "MODEL_ALIAS_") || inst == nil {
		return dispatchPlan{}
	}

	meta := c.fetchAvailableModelsMeta(ctx, inst)
	if exec := strings.TrimSpace(meta.planExecuteByEnum[modelID]); exec != "" {
		return dispatchPlan{
			planExecute:    true,
			executionModel: exec,
		}
	}
	return dispatchPlan{}
}

// buildStartCascadeRequest 构造 StartCascade RPC 请求体，仅在 Orchestrator 模式下附带 customAgentSpec。
func buildStartCascadeRequest(projectID, targetURI, resolvedModel string, plan dispatchPlan) map[string]any {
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
	modelID := strings.TrimSpace(resolvedModel)
	if modelID != "" && !strings.HasPrefix(modelID, "MODEL_ALIAS_") {
		startReq["requestedModel"] = modelID
	}
	if plan.planExecute {
		startReq["customAgentSpec"] = buildPlanExecuteAgentSpec()
	}
	return startReq
}

// buildSendCascadeMessageRequest 构造 SendUserCascadeMessage RPC 请求体。
// 非 Orchestrator 模式保持既有 conversational 载荷完全不变；Orchestrator 模式对齐原生 planExecute + useCoreDirect 结构。
func buildSendCascadeMessageRequest(cascadeID string, items []map[string]any, resolvedModel string, plan dispatchPlan) map[string]any {
	modelID := strings.TrimSpace(resolvedModel)
	if !plan.planExecute {
		return map[string]any{
			"metadata":  map[string]any{"ideName": "antigravity"},
			"cascadeId": cascadeID,
			"items":     items,
			"cascadeConfig": map[string]any{
				"plannerConfig": map[string]any{
					"requestedModel": buildModelOrAlias(modelID),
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
	}

	plannerConfig := map[string]any{
		"planExecuteConfig": map[string]any{
			"executionModel": plan.executionModel,
		},
	}
	if modelID != "" && !strings.HasPrefix(modelID, "MODEL_ALIAS_") {
		plannerConfig["planModel"] = modelID
	} else if modelID != "" {
		plannerConfig["requestedModel"] = buildModelOrAlias(modelID)
	}

	return map[string]any{
		"metadata":        map[string]any{"ideName": "antigravity"},
		"cascadeId":       cascadeID,
		"items":           items,
		"customAgentSpec": buildPlanExecuteAgentSpec(),
		"cascadeConfig": map[string]any{
			"plannerConfig": plannerConfig,
			"executorConfig": map[string]any{
				"enableTasks":   true,
				"useCoreDirect": true,
			},
		},
	}
}

// markPlanExecuteAnnotation 以合并方式写入会话 planExecute 注解（对齐桌面端原生 Orchestrator 状态与 fork 继承）。
// 旧版 LanguageServer 或不支持该 RPC 的环境静默忽略，不阻断主派发流程。
func (c *HubClient) markPlanExecuteAnnotation(ctx context.Context, inst *HubInstance, cascadeID string) {
	if inst == nil || strings.TrimSpace(cascadeID) == "" {
		return
	}
	req := map[string]any{
		"cascadeId": cascadeID,
		"annotations": map[string]any{
			"planExecute": true,
		},
		"mergeAnnotations": true,
	}
	_ = c.doRPC(ctx, inst, "UpdateConversationAnnotations", req, nil)
}
