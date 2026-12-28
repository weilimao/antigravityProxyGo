### v1.10.2 更新日志

- **重构「悠闲托管」模型选择器为三级级联菜单，并支持 Orchestrator 规划器/执行器组合**：
  - **后端完整聚合模型目录与动态执行器提取**：新增 `internal/hosting/models.go`，完整解析本地 Hub `GetUserStatus` 的 `groupedModels`、`clientModelSorts`、`defaultOverrideModelConfig` 及可选 `orchestratorModelRoles`，并经 `GetAvailableModels` 动态提取 `plan-execute-config` 执行器枚举与思考档位（零硬编码内部枚举）；
  - **三级级联界面与隐藏内部占位符 ID**：新增 `HostingModelSelector.vue` 与 `hostingModelGroups.ts`，对齐原生客户端层级结构（模型族 → 思考深度 `Low / Medium / High / Extra High`，`Orchestrator` → 规划模型 / 官方预设 → 思考深度），界面默认展示可读模型名并支持徽标与悬停技术 ID 提示，同时兼容回显已下线历史模型 ID；
  - **全链路透传与平滑迁移**：`hosting_tasks` 表新增 `execution_model_id` 字段（带默认值与幂等 `ALTER TABLE` 升级），`DispatchGoalTaskWithExecutor` 仅在指定执行器时向 `SendUserCascadeMessage.cascadeConfig.plannerConfig` 附加 `planExecuteConfig.executionModel`；`hosting:models:list` 保留原 `models` 数组并透传 `catalog`，`hosting:tasks:save` 与 MCP `hosting_save_task` 同步支持可选 `executionModelId`。

- **新增「悠闲托管」派发前 AI 动态编排任务指令（本地中继回环）**：
  - **独立编排与安全回退**：新增 `internal/hosting/promptgen.go` 与 `app_hosting_prompt_ipc.go`，支持在任务派发前基于任务需求、`/goal` 状态与前置脚本输出结果（自动截断保护与外层围栏剥离）经本地中继回环调用指定模型动态生成执行指令，独立 `60s` 超时控制并支持失败回退基础指令（`fallback`）或跳过本轮派发（`skip`）；
  - **配置预览与持久化兼容**：`hosting_tasks` 新增 `ai_prompt_enabled`、`ai_prompt_model`、`ai_prompt_fallback` 三列及幂等升级，新增 `hosting:prompt:preview` IPC 与 `HostingAIPromptConfig.vue`（复用公共模型搜索组件并透传前置脚本试运行样本），MCP `hosting_save_task` 同步支持可选参数。

- **优化账号配额条重置倒计时显示**：
  - **追加具体本地刷新时间点与完整时间提示**：抽离 `frontend/src/ui/quotaResetUtils.ts`，在单账号配额条分组路径（Gemini / Claude / Argon）的相对倒计时后追加具体刷新时间点（当天显示 `今天 HH:mm`，非当天显示 `M月D日 HH:mm`，避免 `24:xx` 与 `NaN`），悬停显示含年份与秒的完整本地时间并对模型 ID 与提示文本补充 HTML 安全转义；非分组路径与既有相对时间工具保持零回归。
