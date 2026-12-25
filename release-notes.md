### v1.10.0 更新日志

- **新增「会话管理」一级菜单，支持 Antigravity App / IDE / CLI 三端工程会话统一汇总与安全清理（重点）**：
  - **三端 Tab 独立切换与全量工程会话聚合**：顶部支持在 **Antigravity App（桌面端）**、**Antigravity IDE** 与 **Antigravity CLI** 三端数据源间一键切换并独立统计会话数与磁盘占用；App 端实时直连本地 Hub `ConversationService`，IDE 端与 CLI 端以只读安全模式直接解析本地 `~/.gemini/antigravity` 与 `~/.gemini/antigravity-cli` 存储库（支持缓存增量刷新与 WAL `.db-shm` 时间戳污染防护）；
  - **左侧工作区项目文件夹分组与快捷定位**：按工作区项目目录自动聚合会话数与预计磁盘占用（含「当前已打开」工作区标识与「非项目会话」分组），支持项目搜索、仅看有会话筛选、一键打开项目目录以及点击会话所属项目快速过滤；
  - **多维筛选与安全批量归档/删除**：支持按更新时间/创建时间快速预设（今日、近 7 天、近 30 天、7/30/90 天前、自定义区间）、关键词搜索、运行状态与归档状态筛选；内置跨页全选与预计释放空间实时统计，删除前自动二次确认并强制跳过运行中会话（可选跳过置顶会话），App 端调用官方 `DeleteConversation` 接口，IDE/CLI 端经官方 `agy --app_data_dir=<目录> conversations clean --yes` 安全落盘清理，避免直接删库损坏索引。

- **新增 Antigravity 账号「储备重置（Banked Resets）」解析、展示与手动兑换**：
  - **储备重置信息解析与排序**：完整解析 `retrieveUserQuotaSummary` 响应中的储备重置券列表（兼容 protojson 字符串/整型双格式），按官方最快过期口径排序并展示剩余次数、过期时间与不可兑换原因；
  - **单账号安全手动兑换与精准解冷**：新增 `quota:claim-banked-reset` IPC 与前端确认弹窗，限定单账号手动触发防止误消耗不可逆额度；兑换成功后自动同步刷新配额与储备次数，仅精准解除已恢复模型族的冷却状态，触发风控验证时自动提取并回填人机验证链接。

- **模型测速配置保存改为增量并发探测**：
  - **仅探测新增模型、不重测不阻塞**：保存测速模型配置时自动计算与旧清单的增量差集（`DiffAddedModels`），仅对本次新增的模型立即发起独立并发探测（支持原子在测去重与 `pendingModels` 状态实时反馈），原有模型保留现有测速结果与既定定时周期，清空模型时同步清理结果与状态。

- **Antigravity v2.43.0 / v2.43.1 客户端指纹升级与外围风控护栏加固**：
  - **默认版本升级**：内置默认 Hub/客户端版本号升级至 `2.43.0`（构建号 `cl=1051015951`）；
  - **外围写入/远控信令拦截与追踪头隔离**：在免登录态补全 `updatePortableUserSettings`、`writeTrajectoryAcls`、`registerWebPush`、`initiateMeshSession`、`connectInstance`/`updateInstance`/`deleteInstance`、`pollSignalingMessages`/`sendSignalingMessage`、`notifyUser` 等外围写入与远控信令/通知接口的本地静默拦截；切号重试与免登代发时新增 `X-Aicode-Conversation-Id` 派生轮换及 `X-Aicode-Remote-Control-Session-Id` 剥离，阻断跨账号会话关联。
