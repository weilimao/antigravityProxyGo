### v1.7.13 更新日志

- **跨账号切换后按压缩阈值自动压缩（Account-Switch Auto-Compact，重点）**：
  - **切号冷启动防烧额度**：无论因原绑定账号冷却触发的跨请求切号，还是同请求内遇到 429/503 重试切换至新账号，在路由选定新账号后均会立即跳过闲置时间阈值、直接校验当前上下文是否达到压缩门槛（`idleCompact.minContextTokens`）；
  - **同号对齐摘要与安全门控**：达标时优先由切换后的目标健康账号（排除本次已失败账号）执行 7 章节结构化摘要压缩后再转发主请求，未达阈值则原样透传或仅复用既有小锚点，同时兼容已有锚点重压、18444 中继压缩互斥与失败透明降级。

- **Antigravity v2.38.0 协议适配、HTTP/2 gRPC 分发与配额/风控防锁死**：
  - **默认指纹升级至 v2.38.0**：默认 Hub/客户端版本号升级为 `2.38.0`，内置构建号更新为 `cl=1035709027`；
  - **AICode HTTP/2 gRPC MITM 与隔离护栏**：按域名差异化支持 `aicode.googleapis.com` 的 `h2` ALPN 协商与按账号隔离的 HTTP/2 连接池（`account_h2_client.go`），拦截遥测与 Shadow 埋点并在切号/代发时轮换追踪头；
  - **客户端配额归零解锁与 403 风控隔离**：当本地号池或远程中继仍存在可用账号时，响应层自动解锁模型/配额状态并兜底异常查询（`quota_unlock_guard.go`），防止客户端因单号归零锁定输入；识别 `TOS_VIOLATION`、`VALIDATION_REQUIRED` 等 403 风控响应后自动停用或挂起冷却池内账号并无感切号重试，阻止向客户端透传触发本地封控（`tos_violation_guard.go`）。

- **WorkBuddy 模型清单扩展与探测清理**：
  - 扩充 WorkBuddy 支持与国内版核心模型清单（新增 `glm-5.4`、`kimi-k3.1-pro`、`minimax-m4`、`hy4-preview-x`、`hunyuan-2.0-thinking`、`hunyuan-chat`、`step-5`、`mimo-v2.6-pro`、`space-bunny` 等）；
  - 独立拆分 WorkBuddy 双端模型探测模块（`workbuddy_models.go`），自动剔除已失效或内部补全专用模型标识。
