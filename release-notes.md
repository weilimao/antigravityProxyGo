### v1.10.4 更新日志

- **修复「悠闲托管」Orchestrator 模式派发未激活原生 Plan & Execute 协议的问题**：
  - **动态识别预设与补齐协议字段**：新增 `internal/hosting/dispatch_config.go` 并扩展 `models.go` 的 `planExecuteByEnum` 索引，支持显式执行器模型与 `GetAvailableModels` 中 `plan-execute-config` 实验参数的动态识别；在 `StartCascade` 与 `SendUserCascadeMessage` 中按需附带 `customAgentSpec`（`planExecute: true`、`surface: "AGENT_SURFACE_HUB"`）、`planModel`、`planExecuteConfig.executionModel` 与 `executorConfig.useCoreDirect: true`，非 Orchestrator 模式保持原有 `conversational` 载荷不变；
  - **会话注解对齐**：派发创建会话后调用 `UpdateConversationAnnotations` 合并写入 `annotations.planExecute: true`，兼容旧版 LanguageServer（静默忽略不支持该 RPC 的环境）。

- **支持「Other 号池」免密本地上游（可选 API Key 与编辑态清空）**：
  - **后端校验与去重适配**：`internal/account/account_other.go` 允许 `APIKey` 留空并支持 `http`/`https` BaseURL，新增 `ClearAPIKey` 字段支持编辑态显式清空既有 Key；无 Key 账号按 `(GroupID + BaseURL + DefaultModel)` 去重并优化默认显示名回退（避免尾随连字符）；
  - **调度、转发与模型拉取兼容**：`account_selector.go` 与 `passthrough_account.go` 放行无 Key 的 `other` 账号，`passthrough_forwarder.go` 与 `modelfetch.go` 仅在 Key 去除空白后非空时附带 `Authorization: Bearer` 请求头；
  - **前端表单与 IPC 升级**：`app_account_ipc_other.go`、`app_other_ipc.go` 与 `OtherAccountModal.vue` / `otherAccountModal.ts` / `i18n/other.ts` 支持留空提交 API Key，并在编辑态提供「清空已保存的 API Key（用于免密本地上游）」选项。

- **优化号池配额窗口聚合口径与冷却展示回显**：
  - **家族级平均值聚合**：`internal/account/account_pool_quota.go` 新增 `GetPoolQuotaStateByCategory` 与 `GetPoolQuotaWindowStateByCategory`，不依赖具体模型版本探针；窗口级剩余比例改为健康可用账号平均值（与桌面端汇总面板口径一致），避免多账号之和达到 100% 后弹窗恒显满额；
  - **跨窗冷却展示保留**：新增 `DisplayFraction` / `HasDisplayFraction` 与 `lookupAccountWindowDisplayLocked`，当整族因同族另一窗口归零而进入冷却时，`internal/proxy/quota_unlock_guard.go` 仍可在 `retrieveUserQuota*`、`groups.buckets` 与 429 Mock 响应中回显目标窗口未归零的真实平均余量，同时保持门控语义不变。
