### v1.10.3 更新日志

- **升级「悠闲托管」斜杠指令为动态聚合与多选叠加派发**：
  - **动态聚合与批量解析**：新增 `internal/hosting/commands.go`，动态聚合 Antigravity 系统指令、工作流、自定义技能与插件指令（基于 `info.plugin` 消除跨插件同名冲突），提供离线 `/goal` 兜底与保序去重归一化；新增 `ResolveSlashCommands` 通过单次 `GetSlashCommands` RPC 批量解析，任一非 `/goal` 指令缺失时在 `StartCascade` 前拦截；
  - **多指令有序派发与平滑迁移**：`hosting_tasks` 新增 `slash_commands_json` 列（带幂等 `ALTER TABLE` 升级）与 `HostingTask.SlashCommands` 切片，首项镜像旧三列且任一项含系统 `/goal` 时派生 `enable_goal=1`，显式空数组 `[]` 不回退旧列；`HubClient.DispatchTaskWithCommands` 按顺序插入各指令并以空格分隔后追加 Prompt（0/1 项载荷与旧版一致），并保留旧派发方法签名兼容；
  - **全链路编排与交互升级**：同步适配 `promptgen` 多指令元提示词、`scheduler` 组合指令摘要日志、IPC `hosting:tasks:save` / `hosting:prompt:preview` 与 MCP `hosting_save_task`；新增 `HostingCommandSelector.vue` 与 `hostingCommands.ts`，支持搜索、分类筛选、插件分组折叠、键盘导航、复选框多选不自动关闭、彩色可移除 Chip 与派发顺序预览，`Hosting.vue` 任务列表直显前 2 枚徽章并折叠 `+N` 溢出提示。

- **支持号池配额按时间窗口（周 / 5 小时）拆分投影与重置时间对齐**：
  - **纯内存窗口级快照与边界识别**：`internal/account` 新增 `categoryWindowQuotas` 缓存（随解冻/删除账号同步清理）、`InferQuotaWindow`（边界词元匹配避免误判）与 `GetPoolQuotaWindowState`，按 `weekly` / `five_hour` 窗口聚合启用账号剩余比例并选取最早未来 `resetTime`，未知窗口与长时冷却场景回退至族级语义同时保留真实窗口重置时间；
  - **配额弹窗与 Mock 响应精准投影**：`internal/proxy/quota_unlock_guard.go` 新增 `resolvePoolQuotaWindowState`，对 `retrieveUserQuota*`（`quotaSummaries` 与 `groups.buckets`）及 429 Mock 响应按周 / 5 小时窗口独立投影比例并对齐启用账号 `resetTime`，同时保持 `fetchAvailableModels` 原有族级最小值门控语义。
