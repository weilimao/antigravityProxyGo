### v1.9.2 更新日志

- **悠闲托管桌面端 Hub 进程识别与选主优先级修复**：
  - **区分桌面端主进程与 IDE 子进程**：Windows 下通过 Win32 `Toolhelp32Snapshot` 单次采集本机进程及父进程可执行文件名（零子进程开销），在同为 `subclientType="hub"` 时固定优先连接桌面端 `language_server`，避免误连 `Antigravity IDE` 拉起的 `agy --hub` 导致任务派发后桌面端无会话显示；桌面端未启动或快照不可用时平滑降级回退。

- **悠闲托管任务级并发控制策略与状态隔离加固**：
  - **新增 `concurrencyPolicy` 配置（默认 `self`）**：支持 `self`（仅防本任务自身重入，工作区手动会话或其他任务不阻塞）、`allow`（完全允许并发）、`workspace`（工作区级严格串行），同步覆盖前端任务编辑弹窗、IPC 与内置 MCP `hosting_save_task` 接口；
  - **防串号劫持与误中止**：`reconcile` 双向自愈与任务跳过逻辑仅追踪本任务自身关联会话，禁止用工作区外部会话覆盖 `lastCascadeId`；停止任务仅筛选并中止属于本任务且远端仍活跃的会话。

---

### v1.9.1 更新日志

- **悠闲托管 Hub 实例发现排序修复与并发探活优化**：
  - **兼容桌面主进程标识与按时间降序排序**：将桌面端主 `language_server` 判定由仅 `""` 扩展为兼容 `""` 与 `"hub"`（适配 Antigravity `v2.41.1+` / `v2.42.0`），并按修改时间降序优先直探最新主进程，解决被大量历史陈旧文件淹没的问题；
  - **探活缓存与 `singleflight` 并发去重**：新增 `cachedHub` 复用与实例重启 CAS 失效切换；通过 `golang.org/x/sync/singleflight` 合并并发扫描并使用独立有界扫描上下文，首候选直探失败后以 6 并发池回退探测并明确区分超时与未启动提示。

- **悠闲托管任务编辑弹窗三列全高布局优化**：
  - **Prompt 与前置脚本独立分列**：将新建/编辑托管任务弹窗扩展为 `1520px` 响应式三列布局（宽屏 `>=1280px` 三栏独立滚动、`1024px–1279px` 上双列+下全宽 Prompt、窄屏单列）：左栏收敛基础与调度配置（模型下拉补充悬停全称提示），中栏独立承载 JS 前置检查脚本与结果注入开关（代码区支持自适应撑满列高），右栏独占全高展示与编辑派发任务指令（Prompt）。

---

### v1.9.0 更新日志

- **新增「悠闲托管（Idle Hosting）」Antigravity 定时与前置门禁任务调度（重点）**：
  - **本地工作区发现与会话精确派发**：自动探测本机 Antigravity 工作区与 `projectId` 映射，支持按计划间隔或手动触发向目标项目精确派发会话任务，支持暂停/恢复、窗口聚焦与独立执行日志留存；
  - **Goja JS 前置脚本沙箱、高亮预览与结果注入**：内置安全隔离的 JavaScript 执行沙箱（支持 `http`、`fs`、`exec`、`sleep` 及 `console`），支持先执行前置脚本判定门禁再派发；支持返回全量业务结果并在勾选「接收前置脚本返回结果并派发给会话」后将结果带入派发指令（兼容 `{{scriptResult}}` / `{{preScriptResult}}` 占位符或末尾追加），提供语法高亮预览弹窗与试运行结果预览；
  - **内置 `antigravity-hosting` MCP 服务与一键同步配置**：内置本地 HTTP/SSE MCP 服务（默认 `127.0.0.1:18766`）及 `--mcp` Stdio 桥接，支持由 AI 助手直接编写、调试并保存前置脚本与托管任务；支持动态定位用户主目录并同步更新 `~/.gemini/config/mcp_config.json` 与 `~/.gemini/antigravity/mcp_config.json`（自动备份 `.bak` 且保留既有配置）。

- **Antigravity v2.42.0 客户端指纹与外围接口适配**：
  - **默认版本号升级**：内置默认 Hub/客户端版本升级至 `2.42.0`（构建号 `cl=1047352452`）；
  - **外围遥测拦截与配额摘要兼容**：补充 `reportConversationFocus`、`reportEnvironmentSidecars`、`reportAgentRemoteSessionPresence`、`setCliSettings`、免登录态 `battleModeAutoTrigger` / `battleModeOverrides` 等接口拦截，以及 `getUserQuotaSummary` 模拟响应与配额解锁支持。

- **ASAR 代理补丁局部重写与壁纸精确还原加固**：
  - **ASAR 局部重写与完整性校验同步**：代理补丁改为仅局部重写目标 `dist/languageServer.js` 并同步重算 SHA256 `integrity` 分块哈希，保留包内其他插件与自定义资源；
  - **壁纸补丁精确剥离**：还原默认壁纸时从 `dist/preload.js` 与 `dist/customScheme.js` 精确剥离壁纸注入与 `ag-media` 协议处理器，避免整包覆盖破坏已有修改。

---

### v1.8.1 更新日志

- **AICode / v1internal 全双工 gRPC 流式透传与遥测护栏加固**：
  - **全双工 HTTP/2 gRPC 流式透传**：新增 `grpc_stream_proxy` 模块与远程中继专用 HTTP/2 Transport（`getRemoteH2Transport`），支持 `aicode` / `v1internal` 长连接全双工流式边读边转发，并旁路有限截取首段报文样本用于抓包诊断；
  - **遥测端点拦截与追踪头清洗**：统一拦截 `recordClientEvent`、`recordTrajectoryAnalytics`、`recordSmartchoicesFeedback`、`recordCodeAssistMetrics` 等遥测上报端点，并在配额复放模板中过滤 `x-aicode-` 系列追踪请求头。

- **应用内更新缓存复用与下载状态同步**：
  - **安装包缓存校验与断点状态恢复**：`update.Manager` 新增安装包元信息与 SHA256 校验缓存（`GetCachedInstaller`）、下载中状态查询（`IsDownloading`）及过期安装包清理（`CleanupStaleInstallers`）；
  - **前后端更新体验优化**：`app:check-for-updates` 支持直接识别本地已缓存安装包并推送 `app:update-ready-to-install`，同时支持正在下载任务切回面板后的进度同步与失败状态提示优化。

- **配额百分比显示精度优化**：
  - 新增 `quotaPercentUtils` 统一配额百分比提取与格式化逻辑，优先采用高精度 `remainingFraction * 100`，在聚合配额面板与单账号进度条中智能展示整数或两位小数百分比。

---

### v1.8.0 更新日志

- **系统性内存占用治理与轻量化运行时（Memory Optimization，重点）**：
  - **WebView2 V8 堆与遮挡回收真实透传**：引入本地可控 `third_party/go-webview2` 适配层，将 `AGP_WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS` 中的 `--js-flags="--max-old-space-size=128"` 与常规参数（如 `--disable-features=msSmartScreenProtection`）合并透传至 WebView2 环境，同时恢复 `CalculateNativeWinOcclusion` 原生窗口遮挡回收；
  - **Go 运行时与内存归还收敛**：将 `debug.SetMemoryLimit` 下调至 `128 MiB`、`debug.SetGCPercent` 调整为 `50`，并在窗口可见且连续 2 分钟无统计变动时主动触发 `debug.FreeOSMemory()` 归还空闲堆内存给操作系统。

- **统计推送增量瘦身与前端按需拉取**：
  - **状态修订号 (`rev`) 短路广播**：`Tracker` 新增单调递增 `rev` 修订号，心跳监控仅在数据真实变更时推送 `stats-updated`，空闲期完全零 IPC 推送、零序列化；
  - **剥离高频推送中的 `usage` 全量明细分片**：从 30 秒高频 `stats-updated` 载荷中移除体积膨胀的 `usage` 明细（约 500 KB+），新增 `usage:get` 按需 IPC 通道；前端仅在切入「使用详情」或切换至「模型统计 → 按账号」视图时按需拉取，切离「使用详情」与「抓包分析」后立即清空缓存释放 JS 对象。

- **代理缓冲池复用、闲置连接清理与 SQLite 自动维护**：
  - **请求体缓冲池复用**：代理接入层读取入站请求体启用 `sync.Pool` 分级复用（大于 256 KB 的超大载荷不回池），消除高并发转发下的大块 `[]byte` 频繁分配与 GC 抖动；
  - **闲置账号隔离连接池周期淘汰**：为 `accountTransportPool` 与 `accountH2TransportPool` 补充原子活跃时间戳并每 5 分钟自动清理超过 15 分钟无流量的闲置账号连接池，在不破坏活跃账号 TLS/HTTP2 指纹隔离的前提下释放长驻连接与缓冲区；
  - **SQLite 30 天过期日志分批裁剪与空间回收**：新增后台定期维护任务，按 30 天保留窗口分批清理过期 `request_logs` 明细与过期 `ocr_cache`，并结合 `wal_checkpoint(TRUNCATE)` 与按阈值触发的 `VACUUM` 持续控制 `antigravity.db` 体积。

- **前端 DOM 复用与渲染功耗减负**：
  - **分页事件委托与性能条签名短路**：主日志分页改用容器事件委托与 `DocumentFragment` 脏检查复用；模型性能条增加签名缓存跳过无变化时的全量 `innerHTML` 重建；
  - **移除高开销模糊滤镜与后台轮播**：移除 `#memoryGlow` `<feGaussianBlur>` 软件模糊滤镜及组件高开销 `backdrop-blur`，并在页面隐藏或切换不可见时自动挂起 `AdCarousel` 轮播定时器。

---

### v1.7.13 更新日志

- **跨账号切换后按压缩阈值自动压缩（Account-Switch Auto-Compact，重点）**：
  - **切号冷启动防烧额度**：无论因原绑定账号冷却触发的跨请求切号，还是同请求内遇到 429/503 重试切换至新账号，在路由选定新账号后均会立即跳过闲置时间阈值、直接校验当前上下文是否达到压缩门槛（`idleCompact.minContextTokens`）；
  - **同号对齐摘要与安全门控**：达标时优先由切换后的目标健康账号（排除本次已失败账号）执行 7 章节结构化摘要压缩后再转发主请求，未达阈值则原样透传或仅复用既有小锚点，同时兼容已有锚点重压、18444 中继压缩互斥与失败透明降级。

- **超时自动压缩防风控全链路加固与请求日志打标**：
  - **摘要上游指纹与协议对齐**：`checkpoint` 摘要请求继承并清洗入站非冲突客户端特征头，改用固定字段顺序结构体序列化消除 `map` 键序随机特征；末尾为 `user` 轮次时将摘要提示词自然并入末尾 `parts`，彻底消除合成的 `Understood.` 假回复；
  - **严格同号一致与防重压缩防抖**：确保摘要生成与主对话严格落在同一账号（无同号交集时自动就地回退主模型，绝不跨借号池其他账号），新增低收益旧轮次防抖拦截避免无效重复压缩；
  - **403/429 风控闭环隔离**：摘要请求遇到上游 `403 TOS_VIOLATION`、`VALIDATION_REQUIRED` 或 `429`/`503` 时即时停用账号或挂起冷静期并解绑会话，同时实时排除本轮主请求复用；
  - **压缩请求入库记账与前端打标**：上下文压缩请求全量记入请求日志、Token/用量统计及 SQLite（`is_compact` 字段兼容迁移、`Authorization` 脱敏），支持在请求日志列表与详情弹窗高亮展示「上下文压缩」徽章、关键词搜索及独立成行展示。

- **Antigravity v2.38.0 协议适配、HTTP/2 gRPC 分发与配额/风控防锁死**：
  - **默认指纹升级至 v2.38.0**：默认 Hub/客户端版本号升级为 `2.38.0`，内置构建号更新为 `cl=1035709027`；
  - **AICode HTTP/2 gRPC MITM 与隔离护栏**：按域名差异化支持 `aicode.googleapis.com` 的 `h2` ALPN 协商与按账号隔离的 HTTP/2 连接池（`account_h2_client.go`），拦截遥测与 Shadow 埋点并在切号/代发时轮换追踪头；
  - **客户端配额归零解锁与 403 风控隔离**：当本地号池或远程中继仍存在可用账号时，响应层自动解锁模型/配额状态并兜底异常查询（`quota_unlock_guard.go`），防止客户端因单号归零锁定输入；识别 `TOS_VIOLATION`、`VALIDATION_REQUIRED` 等 403 风控响应后自动停用或挂起冷却池内账号并无感切号重试，阻止向客户端透传触发本地封控（`tos_violation_guard.go`）。

- **WorkBuddy 模型清单扩展与探测清理**：
  - 扩充 WorkBuddy 支持与国内版核心模型清单（新增 `glm-5.4`、`kimi-k3.1-pro`、`minimax-m4`、`hy4-preview-x`、`hunyuan-2.0-thinking`、`hunyuan-chat`、`step-5`、`mimo-v2.6-pro`、`space-bunny` 等）；
  - 独立拆分 WorkBuddy 双端模型探测模块（`workbuddy_models.go`），自动剔除已失效或内部补全专用模型标识。
