<template>
<div class="flex flex-col gap-5 w-full" id="view-accounts">
    <!-- 顶部单行 Header 区域 (Single-Row Header) -->
    <div class="flex flex-wrap items-center justify-between gap-4 pb-1">
        <!-- 左侧：标题 + 分割线 + 通道切换 Tab -->
        <div class="flex flex-wrap items-center gap-3 sm:gap-4">
            <div class="flex items-center gap-1.5">
                <h1 class="text-xl font-bold text-on-surface dark:text-white whitespace-nowrap" data-i18n="accountsTitle">账号池管理</h1>
                <div class="relative group flex items-center">
                    <span class="material-symbols-outlined text-[16px] text-outline hover:text-primary transition-colors cursor-help">help_outline</span>
                    <div class="account-pool-tooltip absolute left-0 top-full mt-2 hidden flex-col items-start z-50 pointer-events-none w-64">
                        <div class="bg-slate-900/95 dark:bg-[#1f293d]/95 text-white text-[11px] leading-relaxed p-2.5 rounded-lg shadow-xl border border-white/10 text-left font-normal" data-i18n="accountsDesc">
                            统一管理多个 Google OAuth 账号，开启负载均衡可自动进行请求分发，智能突破单账号额度限制。
                        </div>
                    </div>
                </div>
            </div>
            <div class="h-4 w-[1px] bg-outline-variant/30 hidden sm:block"></div>
            <!-- 通道分类切换 Tab -->
            <div class="flex gap-1 bg-slate-100 dark:bg-white/5 p-1 rounded-lg text-[12px]">
                <button class="px-3 py-1.5 rounded-md font-bold cursor-pointer transition-all duration-200 bg-white dark:bg-[#1a1f30] text-primary dark:text-primary-fixed-dim shadow-sm whitespace-nowrap" id="btnChannelAntigravity" type="button">
                    <span data-i18n="antigravityOfficial">Antigravity 官方账号</span>
                </button>
                <button class="px-3 py-1.5 rounded-md font-medium cursor-pointer transition-all duration-200 text-slate-500 dark:text-slate-400 hover:text-slate-800 dark:hover:text-slate-200 whitespace-nowrap" id="btnChannelProject" type="button">
                    <span data-i18n="gcpProjectApi">谷歌云项目 API</span>
                </button>
                <button class="px-3 py-1.5 rounded-md font-medium cursor-pointer transition-all duration-200 text-slate-500 dark:text-slate-400 hover:text-slate-800 dark:hover:text-slate-200 whitespace-nowrap" id="btnChannelNvidia" type="button">
                    <span data-i18n="nvidiaPool">NVIDIA 号池</span>
                </button>
                <button class="px-3 py-1.5 rounded-md font-medium cursor-pointer transition-all duration-200 text-slate-500 dark:text-slate-400 hover:text-slate-800 dark:hover:text-slate-200 whitespace-nowrap" id="btnChannelGrok" type="button">
                    <span data-i18n="grokPool">Grok 号池</span>
                </button>
                <button class="px-3 py-1.5 rounded-md font-medium cursor-pointer transition-all duration-200 text-slate-500 dark:text-slate-400 hover:text-slate-800 dark:hover:text-slate-200 whitespace-nowrap" id="btnChannelOther" type="button">
                    <span data-i18n="otherPool">Other 号池</span>
                </button>
                <button class="px-3 py-1.5 rounded-md font-medium cursor-pointer transition-all duration-200 text-slate-500 dark:text-slate-400 hover:text-slate-800 dark:hover:text-slate-200 whitespace-nowrap" id="btnChannelWorkbuddy" type="button">
                    <span data-i18n="workbuddyPool">WorkBuddy 号池</span>
                </button>
                <button class="px-3 py-1.5 rounded-md font-medium cursor-pointer transition-all duration-200 text-slate-500 dark:text-slate-400 hover:text-slate-800 dark:hover:text-slate-200 whitespace-nowrap" id="btnChannelOpencode" type="button">
                    <span data-i18n="opencodePool">OpenCode 号池</span>
                </button>
            </div>
        </div>
        <!-- 右侧：负载均衡开关与操作按钮组 -->
        <div class="flex flex-wrap items-center gap-2 md:gap-3">
            <div class="flex items-center gap-2 bg-slate-50/50 dark:bg-white/5 px-3 py-1.5 rounded-lg border border-outline-variant/30 flex-shrink-0" id="poolModeContainer">
                <span class="text-[13px] font-medium text-on-surface dark:text-white" id="lblPoolMode" data-i18n="poolLoadBalance">账号负载均衡</span>
                <div class="relative inline-block w-10 mr-1 align-middle select-none transition duration-200 ease-in">
                    <input class="toggle-checkbox absolute block w-5 h-5 rounded-full bg-white border-4 border-outline-variant appearance-none cursor-pointer translate-x-0 transition-transform duration-200 ease-in-out" id="poolModeToggle" type="checkbox">
                    <label class="toggle-label block overflow-hidden h-5 rounded-full bg-outline-variant/50 dark:bg-white/10 cursor-pointer" for="poolModeToggle"></label>
                </div>
                <!-- 单账号在途并发上限(antigravity/project 两 Tab 共用此 input,按 currentViewTab 分流 IPC):
                     0=未配置回退默认 10;超过自动换号(超额降级最少并发号)。 -->
                <div class="flex items-center gap-1 ml-1 pl-2 border-l border-outline-variant/20" id="poolMaxConcurrencyWrap">
                    <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap" data-i18n="maxConcurrencyLabel">并发上限</span>
                    <input type="number" min="0" max="1000" id="poolMaxConcurrency" class="w-14 px-1.5 py-0.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary text-center" data-i18n-title="maxConcurrencyTip" title="0=未配置(默认10);超过自动换号" />
                </div>
                <!-- Antigravity 池全局 Hub 客户端版本号(号池单值,对仗并发上限):用于发往 Google 上游的
                     User-Agent 身份头(如 antigravity/hub/<ver> (aidev_client; os_type=windows; arch=amd64))。留空回退默认 2.3.1。 -->
                <div class="flex items-center gap-1 ml-1 pl-2 border-l border-outline-variant/20" id="antigravityCliVersionWrap">
                    <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap" data-i18n="antigravityCliVersionLabel">Hub版本</span>
                    <input type="text" id="antigravityCliVersion" placeholder="2.25.0" class="w-20 px-1.5 py-0.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary text-center" data-i18n-title="antigravityCliVersionTip" title="Antigravity Hub 版本号(发往 Google 上游的 User-Agent 伪装版本);默认 2.25.0,留空回退默认" />
                </div>
                <!-- Antigravity 池 Cloudflare Worker 出口代理(对仗 grokWorkerProxyEnabled):
                     启用后 finalRequester 把 https://{google host}/v1beta/... 的 scheme/host 改写为 Worker 地址,
                     path/query 保留,真实上游经 X-Target-Upstream 头透传给 Worker。 -->
                <div class="flex items-center gap-1.5 ml-1 pl-2 border-l border-outline-variant/20" id="antigravityWorkerProxyWrap">
                    <label class="flex items-center gap-1 cursor-pointer">
                        <input type="checkbox" id="antigravityWorkerProxyEnabled" class="sr-only peer" />
                        <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap peer-checked:text-primary dark:peer-checked:text-primary-fixed-dim" data-i18n="antigravityWorkerProxyLabel">Worker出口</span>
                        <span class="relative inline-block w-7 h-3.5 bg-slate-300 dark:bg-white/10 rounded-full peer-checked:bg-primary transition-colors peer-checked:after:translate-x-3 after:content-[''] after:absolute after:top-0.5 after:left-0.5 after:w-3 after:h-3 after:bg-white dark:after:bg-slate-200 after:rounded-full after:shadow-sm after:transition-transform"></span>
                    </label>
                    <input type="text" id="antigravityWorkerProxyUrl" class="w-40 px-2 py-0.5 bg-transparent border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary font-mono" placeholder="https://your-worker.workers.dev" data-i18n-placeholder="antigravityWorkerProxyUrlPlaceholder" data-i18n-title="antigravityWorkerProxyTip" title="启用后,Antigravity 号池 Google 上游请求将经由此 Cloudflare Worker 出口转发;Worker 需按 X-Target-Upstream 头回源。" />
                </div>
                <!-- 报错重试与切号配置按钮 -->
                <div class="flex items-center gap-1 ml-1 pl-2 border-l border-outline-variant/20" id="poolErrorRetryBtnWrap">
                    <button type="button" id="btnOpenPoolErrorRetry" onclick="window.openPoolErrorRetryModal && window.openPoolErrorRetryModal()" class="flex items-center gap-1 px-2.5 py-1 text-[12px] font-medium text-outline dark:text-outline-variant bg-slate-100 dark:bg-white/5 hover:border-primary/40 hover:bg-primary/10 hover:text-primary rounded-lg border border-outline-variant/30 transition-all select-none cursor-pointer whitespace-nowrap" data-i18n-title="poolErrorRetryBtnTip" title="自由配置遇到报错状态码时直接重试或切换下一个号">
                        <span class="material-symbols-outlined text-[15px]">tune</span>
                        <span data-i18n="poolErrorRetryBtnLabel">重试与切号</span>
                    </button>
                </div>
                <!-- 会话不活跃超时自动压缩开关与配置（默认关闭，用户按需开启） -->
                <div class="flex items-center gap-1.5 ml-1 pl-2 border-l border-outline-variant/20" id="idleCompactControlWrap">
                    <label class="flex items-center gap-1 cursor-pointer" title="开启后，当会话上下文达标且超过不活跃时间再对话时，自动先调用摘要模型压缩历史以减少云端缓存过期后的 0 命中额度消耗" data-i18n-title="idleCompactQuickToggleTip">
                        <input type="checkbox" id="idleCompactQuickToggle" class="sr-only peer" />
                        <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap peer-checked:text-primary dark:peer-checked:text-primary-fixed-dim" data-i18n="idleCompactQuickToggleLabel">超时压缩</span>
                        <span class="relative inline-block w-7 h-3.5 bg-slate-300 dark:bg-white/10 rounded-full peer-checked:bg-primary transition-colors peer-checked:after:translate-x-3 after:content-[''] after:absolute after:top-0.5 after:left-0.5 after:w-3 after:h-3 after:bg-white dark:after:bg-slate-200 after:rounded-full after:shadow-sm after:transition-transform"></span>
                    </label>
                    <button type="button" id="btnOpenIdleCompact" onclick="window.openIdleCompactModal && window.openIdleCompactModal()" class="flex items-center gap-1 px-2 py-1 text-[12px] font-medium text-outline dark:text-outline-variant bg-slate-100 dark:bg-white/5 hover:border-primary/40 hover:bg-primary/10 hover:text-primary rounded-lg border border-outline-variant/30 transition-all select-none cursor-pointer whitespace-nowrap" data-i18n-title="idleCompactBtnTip" title="配置超时自动压缩的活跃时间阈值、上下文门槛及摘要模型">
                        <span class="material-symbols-outlined text-[14px]">compress</span>
                        <span data-i18n="idleCompactBtnLabel">配置</span>
                        <span id="idleCompactBadgeText" class="hidden text-[10px] font-mono px-1 rounded bg-primary/15 text-primary dark:text-primary-fixed-dim"></span>
                    </button>
                </div>
            </div>

            <div class="flex items-center gap-2 bg-slate-50/50 dark:bg-white/5 px-3 py-1.5 rounded-lg border border-outline-variant/30 flex-shrink-0 hidden" id="nvidiaLBModeContainer">
                <span class="text-[13px] font-medium text-on-surface dark:text-white">轮询算法</span>
                <select class="bg-transparent text-[13px] font-medium text-on-surface dark:text-white border border-outline-variant/40 rounded px-1.5 py-0.5 focus:outline-none cursor-pointer" id="nvidiaLBModeSelect">
                    <option value="round-robin" class="dark:bg-[#1a1f30] text-slate-800 dark:text-white">游标轮询 (默认)</option>
                    <option value="sticky" class="dark:bg-[#1a1f30] text-slate-800 dark:text-white">粘性会话</option>
                </select>
                <!-- NVIDIA 池单账号在途并发上限:0=未配置回退默认 10;超过自动换号。 -->
                <div class="flex items-center gap-1 ml-1 pl-2 border-l border-outline-variant/20">
                    <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap" data-i18n="maxConcurrencyLabel">并发上限</span>
                    <input type="number" min="0" max="1000" id="nvidiaMaxConcurrency" class="w-14 px-1.5 py-0.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary text-center" data-i18n-title="maxConcurrencyTip" title="0=未配置(默认10);超过自动换号" />
                </div>
            </div>
            <!-- Grok 池负载均衡方式(仅 Grok 通道显示,与 nvidiaLBModeContainer 同构):轮询算法 select + 单账号在途并发上限 input。无 pool 总开关 toggle(与 nvidia 现状对称)。 -->
            <div class="flex items-center gap-2 bg-slate-50/50 dark:bg-white/5 px-3 py-1.5 rounded-lg border border-outline-variant/30 flex-shrink-0 hidden" id="grokLBModeContainer">
                <span class="text-[13px] font-medium text-on-surface dark:text-white">轮询算法</span>
                <select class="bg-transparent text-[13px] font-medium text-on-surface dark:text-white border border-outline-variant/40 rounded px-1.5 py-0.5 focus:outline-none cursor-pointer" id="grokLBModeSelect">
                    <option value="round-robin" class="dark:bg-[#1a1f30] text-slate-800 dark:text-white" data-i18n="lbRoundRobin">游标轮询 (默认)</option>
                    <option value="sticky" class="dark:bg-[#1a1f30] text-slate-800 dark:text-white" data-i18n="lbSticky">粘性会话</option>
                </select>
                <!-- Grok 池单账号在途并发上限:0=未配置回退默认 10;超过自动换号。 -->
                <div class="flex items-center gap-1 ml-1 pl-2 border-l border-outline-variant/20">
                    <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap" data-i18n="maxConcurrencyLabel">并发上限</span>
                    <input type="number" min="0" max="1000" id="grokMaxConcurrency" class="w-14 px-1.5 py-0.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary text-center" data-i18n-title="maxConcurrencyTip" title="0=未配置(默认10);超过自动换号" />
                </div>
                <!-- Grok 池全局 CLI 客户端版本号(号池单值,对仗并发上限):用于发往 cli-chat-proxy.grok.com 上游的
                     x-grok-client-version 身份头,规避 426 版本闸门(Outdated 报错)。留空回退默认 1.0.0。
                     对齐 CLIProxyAPI2 xai_executor.go:69 常量(官方实测 0.2.93);此处号池全局可配。 -->
                <div class="flex items-center gap-1 ml-1 pl-2 border-l border-outline-variant/20">
                    <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap" data-i18n="grokCliVersionLabel">CLI版本</span>
                    <input type="text" id="grokCliVersion" placeholder="1.0.0" class="w-20 px-1.5 py-0.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary text-center" data-i18n-title="grokCliVersionTip" title="CLI 版本号(发往 cli-chat-proxy 上游的身份头);默认 1.0.0,留空回退默认" />
                </div>
                <!-- Grok 池「额度超限后冷却时长」(号池单值, 单位小时, 对仗 CLI 版本):单账号遇 429/403
                     先等 5s 重试 1 次, 仍失败即挂此冷却(默认 24h=1 天, xAI 额度/credits 耗尽通常一天级)。
                     0/留空回退默认 24; 网络错误仍走 60s 短冷却, 不受此值影响。 -->
                <div class="flex items-center gap-1 ml-1 pl-2 border-l border-outline-variant/20">
                    <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap" data-i18n="grokQuotaCooldownLabel">超限冷却</span>
                    <input type="number" min="0" max="720" id="grokQuotaCooldownHours" placeholder="24" class="w-14 px-1.5 py-0.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary text-center" data-i18n-title="grokQuotaCooldownTip" title="429/403 重试仍失败后冷却时长(小时);默认 24(=1天),0/留空回退默认" />
                    <span class="text-[12px] text-on-surface-variant dark:text-slate-400">h</span>
                </div>
                <!-- Grok 池 Cloudflare Worker 出口代理(对仗 otherLBModeContainer 同位置同款):
                     启用后 Grok 链路把上游 baseURL 改写为 Worker URL,真正上游经 X-Target-Upstream 头透传。 -->
                <div class="flex items-center gap-1.5 ml-1 pl-2 border-l border-outline-variant/20">
                    <label class="flex items-center gap-1 cursor-pointer">
                        <input type="checkbox" id="grokWorkerProxyEnabled" class="sr-only peer" />
                        <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap peer-checked:text-primary dark:peer-checked:text-primary-fixed-dim" data-i18n="grokWorkerProxyLabel">Worker出口</span>
                        <span class="relative inline-block w-7 h-3.5 bg-slate-300 dark:bg-white/10 rounded-full peer-checked:bg-primary transition-colors peer-checked:after:translate-x-3 after:content-[''] after:absolute after:top-0.5 after:left-0.5 after:w-3 after:h-3 after:bg-white dark:after:bg-slate-200 after:rounded-full after:shadow-sm after:transition-transform"></span>
                    </label>
                    <input type="text" id="grokWorkerProxyUrl" class="w-40 px-2 py-0.5 bg-transparent border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary font-mono" placeholder="https://your-worker.workers.dev" data-i18n-placeholder="grokWorkerProxyUrlPlaceholder" data-i18n-title="grokWorkerProxyTip" title="启用后,Grok 号池上游 cli-chat-proxy.grok.com 将经由此 Cloudflare Worker 出口转发;Worker 需按 X-Target-Upstream 头回源。" />
                </div>
            </div>
            <!-- WorkBuddy 池负载均衡方式(仅 WorkBuddy 通道显示,与 nvidiaLBModeContainer 同构):轮询算法 select + 单账号在途并发上限 input -->
            <div class="flex items-center gap-2 bg-slate-50/50 dark:bg-white/5 px-3 py-1.5 rounded-lg border border-outline-variant/30 flex-shrink-0 hidden" id="workbuddyLBModeContainer">
                <span class="text-[13px] font-medium text-on-surface dark:text-white">轮询算法</span>
                <select class="bg-transparent text-[13px] font-medium text-on-surface dark:text-white border border-outline-variant/40 rounded px-1.5 py-0.5 focus:outline-none cursor-pointer" id="workbuddyLBModeSelect">
                    <option value="round-robin" class="dark:bg-[#1a1f30] text-slate-800 dark:text-white" data-i18n="lbRoundRobin">游标轮询 (默认)</option>
                    <option value="sticky" class="dark:bg-[#1a1f30] text-slate-800 dark:text-white" data-i18n="lbSticky">粘性会话</option>
                </select>
                <!-- WorkBuddy 池单账号在途并发上限:0=未配置回退默认 10;超过自动换号。 -->
                <div class="flex items-center gap-1 ml-1 pl-2 border-l border-outline-variant/20">
                    <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap" data-i18n="maxConcurrencyLabel">并发上限</span>
                    <input type="number" min="0" max="1000" id="workbuddyMaxConcurrency" class="w-14 px-1.5 py-0.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary text-center" data-i18n-title="maxConcurrencyTip" title="0=未配置(默认10);超过自动换号" />
                </div>
                <!-- WorkBuddy 客户端模拟版本号(号池单值,对仗 Grok CLI 版本):用于发往 WorkBuddy 上游和网页授权登录时的客户端版本。留空回退默认 5.7.7。 -->
                <div class="flex items-center gap-1 ml-1 pl-2 border-l border-outline-variant/20">
                    <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap" data-i18n="workbuddyCliVersionLabel">模拟版本</span>
                    <div class="flex items-center gap-1">
                        <input type="text" id="workbuddyCliVersion" placeholder="5.7.7" class="w-16 px-1.5 py-0.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary text-center" data-i18n-title="workbuddyCliVersionTip" title="WorkBuddy 客户端模拟版本号;默认 5.7.7,留空回退默认" />
                        <button type="button" id="btnWorkBuddyFetchVersion" class="flex items-center justify-center p-0.5 text-slate-400 hover:text-primary transition-colors cursor-pointer rounded" data-i18n-title="workbuddyFetchVersionTip" title="获取最新版本号">
                            <span class="material-symbols-outlined text-[15px]" id="iconWbFetchVersion">sync</span>
                        </button>
                    </div>
                </div>
                <!-- WorkBuddy 一键签到按钮 -->
                <button type="button" id="btnWorkBuddyCheckinAll" class="flex items-center gap-1 px-2 py-0.5 bg-emerald-500/10 hover:bg-emerald-500/20 text-emerald-600 dark:text-emerald-400 border border-emerald-500/30 rounded text-[12px] font-medium cursor-pointer transition-colors whitespace-nowrap ml-1" title="对 WorkBuddy 号池所有可用账号执行每日签到并刷新积分">
                    <span class="material-symbols-outlined text-[15px]" id="iconWbCheckin">event_available</span>
                    <span id="textWbCheckin">每日签到</span>
                </button>
            </div>
            <!-- OpenCode 池负载均衡方式(仅 OpenCode 通道显示): 轮询算法 select + 单账号在途并发上限 input -->
            <div class="flex items-center gap-2 bg-slate-50/50 dark:bg-white/5 px-3 py-1.5 rounded-lg border border-outline-variant/30 flex-shrink-0 hidden" id="opencodeLBModeContainer">
                <span class="text-[13px] font-medium text-on-surface dark:text-white">轮询算法</span>
                <select class="bg-transparent text-[13px] font-medium text-on-surface dark:text-white border border-outline-variant/40 rounded px-1.5 py-0.5 focus:outline-none cursor-pointer" id="opencodeLBModeSelect">
                    <option value="round-robin" class="dark:bg-[#1a1f30] text-slate-800 dark:text-white" data-i18n="lbRoundRobin">游标轮询 (默认)</option>
                    <option value="sticky" class="dark:bg-[#1a1f30] text-slate-800 dark:text-white" data-i18n="lbSticky">粘性会话</option>
                </select>
                <!-- OpenCode 池单账号在途并发上限: 0=未配置回退默认 10; 超过自动换号。 -->
                <div class="flex items-center gap-1 ml-1 pl-2 border-l border-outline-variant/20">
                    <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap" data-i18n="maxConcurrencyLabel">并发上限</span>
                    <input type="number" min="0" max="1000" id="opencodeMaxConcurrency" class="w-14 px-1.5 py-0.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary text-center" data-i18n-title="maxConcurrencyTip" title="0=未配置(默认10);超过自动换号" />
                </div>
            </div>
            <button type="button" id="btnNvidiaPreferredModels" class="hidden md:flex items-center gap-1.5 px-3 py-1.5 bg-amber-500/10 hover:bg-amber-500/20 border border-amber-500/30 rounded-lg text-[13px] font-medium text-amber-600 dark:text-amber-400 transition-colors whitespace-nowrap flex-shrink-0 cursor-pointer" data-i18n-title="nvidiaPreferredModelsBtn">
                <span class="material-symbols-outlined text-[16px]">inventory</span>
                <span data-i18n="nvidiaPreferredModelsBtn">专属模型</span>
                <span class="text-[11px] font-bold px-1.5 py-0.5 rounded-md bg-amber-500/20 text-amber-600 dark:text-amber-400" id="badgeNvidiaPreferredCount">0</span>
            </button>
            <button class="flex items-center gap-1.5 px-3 py-1.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/50 rounded-md text-[13px] font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-50 dark:hover:bg-white/5 transition-colors shadow-sm cursor-pointer whitespace-nowrap flex-shrink-0" id="btnExportAccounts">
                <span class="material-symbols-outlined text-[16px]">download</span>
                <span data-i18n="btnExport">导出</span>
            </button>
            <button class="flex items-center gap-1.5 px-3 py-1.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/50 rounded-md text-[13px] font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-50 dark:hover:bg-white/5 transition-colors shadow-sm cursor-pointer whitespace-nowrap flex-shrink-0" id="btnImportAccounts">
                <span class="material-symbols-outlined text-[16px]">upload</span>
                <span data-i18n="btnImport">导入</span>
            </button>
            <div class="relative flex-shrink-0">
                <button class="flex items-center gap-1.5 px-4 py-1.5 bg-primary text-white hover:bg-primary/90 rounded-md text-[13px] font-bold transition-colors shadow-sm whitespace-nowrap" id="btnAddAccount">
                    <span class="material-symbols-outlined text-[16px]">add_circle</span>
                    <span data-i18n="btnAddAccount">添加账号</span>
                    <span class="material-symbols-outlined text-[16px]">arrow_drop_down</span>
                </button>
                <!-- 下拉菜单 -->
                <div class="absolute right-0 mt-2 w-48 bg-white dark:bg-[#1a1f30] border border-outline-variant/30 rounded-xl shadow-xl py-2 hidden z-50" id="addAccountDropdown">
                    <button class="w-full text-left px-4 py-2 text-[13px] text-on-surface dark:text-white hover:bg-slate-50 dark:hover:bg-white/5 transition-colors flex items-center gap-2" id="btnAntigravityLogin" onclick="startLogin('antigravity')">
                        <span class="material-symbols-outlined text-primary text-[16px]">extension</span>
                        <div>
                            <div class="font-bold" data-i18n="antigravityRecommended">Antigravity (推荐)</div>
                            <div class="text-[10px] text-outline" data-i18n="authOfficialPlugin">使用官方插件凭证授权</div>
                        </div>
                    </button>
                    <button class="w-full text-left px-4 py-2 text-[13px] text-on-surface dark:text-white hover:bg-slate-50 dark:hover:bg-white/5 transition-colors flex items-center gap-2" id="btnAddNvidiaAccount">
                        <span class="material-symbols-outlined text-amber-500 text-[16px]">bolt</span>
                        <div>
                            <div class="font-bold" data-i18n="nvidiaItemTitle">NVIDIA (API Key)</div>
                            <div class="text-[10px] text-outline" data-i18n="nvidiaItemDesc">填写上游端点与 API Key 接入</div>
                        </div>
                    </button>
                    <button class="w-full text-left px-4 py-2 text-[13px] text-on-surface dark:text-white hover:bg-slate-50 dark:hover:bg-white/5 transition-colors flex items-center gap-2" id="btnAddGrokAccount">
                        <span class="material-symbols-outlined text-sky-500 text-[16px]">smart_toy</span>
                        <div>
                            <div class="font-bold" data-i18n="grokItemTitle">Grok (xAI API Key)</div>
                            <div class="text-[10px] text-outline" data-i18n="grokItemDesc">填写 xAI 端点与 API Key 接入</div>
                        </div>
                    </button>
                    <button class="w-full text-left px-4 py-2 text-[13px] text-on-surface dark:text-white hover:bg-slate-50 dark:hover:bg-white/5 transition-colors flex items-center gap-2 border-t border-outline-variant/10 mt-1 pt-3" id="btnAddOtherAccount">
                        <span class="material-symbols-outlined text-purple-500 text-[16px]">hub</span>
                        <div>
                            <div class="font-bold" data-i18n="otherItemTitle">Other 自定义上游</div>
                            <div class="text-[10px] text-outline" data-i18n="otherItemDesc">自定义多上游组,多选 OpenAI/Anthropic 格式</div>
                        </div>
                    </button>
                    <button class="w-full text-left px-4 py-2 text-[13px] text-on-surface dark:text-white hover:bg-slate-50 dark:hover:bg-white/5 transition-colors flex items-center gap-2 border-t border-outline-variant/10 mt-1 pt-3 cursor-pointer" id="btnAddWorkBuddyAccount" onclick="window.openWorkBuddyAccountModal && window.openWorkBuddyAccountModal()">
                        <span class="material-symbols-outlined text-teal-500 text-[16px]">support_agent</span>
                        <div>
                            <div class="font-bold" data-i18n="workbuddyItemTitle">WorkBuddy (官方网页登录 / 凭证导入)</div>
                            <div class="text-[10px] text-outline" data-i18n="workbuddyItemDesc">官方网页一键授权登录 (推荐)，支持本机导入与手动录入</div>
                        </div>
                    </button>
                    <button class="w-full text-left px-4 py-2 text-[13px] text-on-surface dark:text-white hover:bg-slate-50 dark:hover:bg-white/5 transition-colors flex items-center gap-2 border-t border-outline-variant/10 mt-1 pt-3 cursor-pointer" id="btnAddOpenCodeAccount" onclick="window.openOpenCodeAccountModal && window.openOpenCodeAccountModal()">
                        <span class="material-symbols-outlined text-orange-500 text-[16px]">terminal</span>
                        <div>
                            <div class="font-bold" data-i18n="opencodeItemTitle">OpenCode (Zen API Key)</div>
                            <div class="text-[10px] text-outline" data-i18n="opencodeItemDesc">填写 OpenCode Zen API Key (sk-...) 接入</div>
                        </div>
                    </button>
                </div>
            </div>
        </div>
    </div>
<!-- Other 号池二级组名子 Tab(仅 Other 通道显示,由 accountsController.renderOtherGroupTabs 渲染) -->
<div id="otherGroupTabs" class="hidden flex flex-wrap items-center gap-1 bg-slate-100 dark:bg-white/5 p-1 rounded-lg text-[12px]"></div>
<!-- 账号列表卡片 -->
<div class="glass-card rounded-xl flex flex-col flex-1 min-h-[300px]">
        <div class="p-3 border-b border-outline-variant/30 flex flex-wrap items-center justify-between gap-3 bg-slate-50/50 dark:bg-white/5 rounded-t-xl" id="accountsToolbar">
            <div class="flex flex-wrap items-center gap-2">
                <div class="relative flex items-center">
                    <span class="material-symbols-outlined absolute left-2.5 text-[16px] text-outline pointer-events-none">search</span>
                    <input type="text" id="inputAccountSearch" placeholder="搜索邮箱或项目ID..." data-i18n-placeholder="accountsSearchPlaceholder" class="pl-8 pr-3 py-1 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded-lg text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary w-44 sm:w-52 transition-all" />
                </div>
                <select id="selectAccountStatus" class="px-2.5 py-1 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded-lg text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary transition-all cursor-pointer">
                    <option value="all" data-i18n="statusAll">全部状态</option>
                    <option value="enabled" data-i18n="statusEnabledOnly">仅看启用中</option>
                    <option value="disabled" data-i18n="statusDisabledOnly">仅看已停用</option>
                    <option value="cooling" data-i18n="statusCoolingOnly">仅看冷静中</option>
                </select>
                <select id="selectAccountTier" class="px-2.5 py-1 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded-lg text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary transition-all cursor-pointer">
                    <option value="all" data-i18n="tierAll">全部 Tier</option>
                    <option value="pro">Pro</option>
                    <option value="ultra">Ultra</option>
                    <option value="enterprise">Enterprise</option>
                    <option value="standard">Standard</option>
                    <option value="free">Free</option>
                </select>
                <!-- Other 号池组内负载均衡方式(仅 Other 通道且有选中组时显示,由 accountsController.renderOtherLBMode 控制) -->
                <div id="otherLBModeContainer" class="hidden items-center gap-1.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded-lg px-2 py-1 flex-shrink-0">
                    <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap" data-i18n="otherLBModeSelectPlaceholder">组内负载均衡</span>
                    <select id="otherLBModeSelect" class="bg-transparent text-[12px] font-medium text-on-surface dark:text-white focus:outline-none cursor-pointer">
                        <option value="round-robin" data-i18n="lbRoundRobin">轮询</option>
                        <option value="sticky" data-i18n="lbSticky">粘性</option>
                    </select>
                    <!-- Other 池按组单账号在途并发上限(仅选中具体组时显示,与 LB 下拉同显隐):0=未配置回退默认 10。 -->
                    <div class="flex items-center gap-1 ml-1 pl-2 border-l border-outline-variant/20">
                        <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap" data-i18n="maxConcurrencyLabel">并发上限</span>
                        <input type="number" min="0" max="1000" id="otherMaxConcurrency" class="w-14 px-1.5 py-0.5 bg-transparent border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary text-center" data-i18n-title="maxConcurrencyTip" title="0=未配置(默认10);超过自动换号" />
                    </div>
                    <!-- Other 池组级 Cloudflare Worker 出口代理(与 LB 下拉同显隐) -->
                    <div class="flex items-center gap-1.5 ml-1 pl-2 border-l border-outline-variant/20">
                    <label class="flex items-center gap-1 cursor-pointer">
                            <input type="checkbox" id="otherWorkerProxyEnabled" class="sr-only peer" />
                            <span class="text-[12px] font-medium text-on-surface dark:text-white whitespace-nowrap peer-checked:text-primary dark:peer-checked:text-primary-fixed-dim" data-i18n="otherWorkerProxyLabel">Worker出口</span>
                            <span class="relative inline-block w-7 h-3.5 bg-slate-300 dark:bg-white/10 rounded-full peer-checked:bg-primary transition-colors peer-checked:after:translate-x-3 after:content-[''] after:absolute after:top-0.5 after:left-0.5 after:w-3 after:h-3 after:bg-white dark:after:bg-slate-200 after:rounded-full after:shadow-sm after:transition-transform"></span>
                        </label>
                        <input type="text" id="otherWorkerProxyUrl" class="w-40 px-2 py-0.5 bg-transparent border border-outline-variant/40 rounded text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary font-mono" placeholder="https://your-worker.workers.dev" data-i18n-placeholder="otherWorkerProxyUrlPlaceholder" />
                    </div>
                    <!-- Other 池组级自定义冷却入口按钮(与 LB 下拉同显隐):点击打开配置弹窗(OtherCooldownConfigModal)。
                         启用中由 renderOtherCooldownEntry 高亮为冰蓝。 -->
                    <button type="button" id="btnOtherCooldownConfig" data-i18n-title="otherCooldownEntryTip" title="按远端报错状态码冻结账号,可自定义冷却时长与生效模型" class="flex items-center gap-1 px-2 py-1 text-[12px] font-medium text-outline dark:text-outline-variant bg-outline-variant/10 border border-outline-variant/20 hover:border-primary/30 hover:bg-primary/10 rounded-lg transition-all duration-200 select-none cursor-pointer whitespace-nowrap">
                        <span class="material-symbols-outlined text-[14px]">ac_unit</span>
                        <span data-i18n="otherCooldownLabel">自定义冷却</span>
                    </button>
                </div>
                <!-- 布局切换按钮组 -->
                <div class="flex items-center bg-slate-100 dark:bg-white/5 p-0.5 rounded-lg border border-outline-variant/10 ml-1 flex-shrink-0">
                    <button id="btnLayoutGrid" class="p-1 rounded-md cursor-pointer transition-all duration-200 bg-white dark:bg-[#1a1f30] text-primary dark:text-primary-fixed-dim shadow-sm flex items-center justify-center" title="网格布局" data-i18n-title="layoutGridTitle" type="button">
                        <span class="material-symbols-outlined text-[16px]">grid_view</span>
                    </button>
                    <button id="btnLayoutList" class="p-1 rounded-md cursor-pointer transition-all duration-200 text-slate-400 hover:text-slate-700 dark:hover:text-slate-200 flex items-center justify-center" title="列表布局" data-i18n-title="layoutListTitle" type="button">
                        <span class="material-symbols-outlined text-[16px]">view_list</span>
                    </button>
                </div>
                <!-- 网格列数选择器 -->
                <select id="selectGridColumns" class="px-2 py-1 bg-white dark:bg-[#1a1f30] border border-outline-variant/40 rounded-lg text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary transition-all cursor-pointer ml-1 flex-shrink-0">
                    <option value="3" data-i18n="cols3">3 列</option>
                    <option value="4" data-i18n="cols4">4 列</option>
                    <option value="5" data-i18n="cols5">5 列</option>
                </select>
            </div>
            <div class="flex flex-wrap items-center gap-2">
                <span class="text-[12px] font-medium text-primary dark:text-primary-fixed-dim bg-primary/10 px-2 py-0.5 rounded-md" id="accountCountBadge" data-i18n="aggregateQuotaInfo">共 0 个账号</span>
                <button class="flex items-center gap-1 text-[11px] font-medium text-outline dark:text-outline-variant hover:text-primary dark:hover:text-primary-fixed-dim bg-outline-variant/10 hover:bg-primary/10 border border-outline-variant/20 hover:border-primary/30 px-2.5 py-1 rounded-lg transition-all duration-200 select-none" id="btnShowSessionBindings" title="查看当前会话与账号的绑定映射关系" data-i18n-title="btnShowSessionBindingsTitle">
                    <span class="material-symbols-outlined text-[14px]">hub</span>
                    <span data-i18n="btnShowSessionBindingsLabel">绑定关系</span>
                </button>
                <button class="flex items-center gap-1 text-[11px] font-medium text-outline dark:text-outline-variant hover:text-amber-500 dark:hover:text-amber-400 bg-outline-variant/10 hover:bg-amber-500/10 border border-outline-variant/20 hover:border-amber-500/30 px-2.5 py-1 rounded-lg transition-all duration-200 select-none" id="btnClearSessions" title="清空所有会话绑定，下次请求将重新均匀分配账号" data-i18n-title="btnClearSessionsTitle">
                    <span class="material-symbols-outlined text-[14px]">cleaning_services</span>
                    <span data-i18n="btnClearSessionsLabel">清空绑定</span>
                </button>
                <button class="flex items-center gap-1 text-[11px] font-medium text-outline dark:text-outline-variant hover:text-amber-500 dark:hover:text-amber-400 bg-outline-variant/10 hover:bg-amber-500/10 border border-outline-variant/20 hover:border-amber-500/30 px-2.5 py-1 rounded-lg transition-all duration-200 select-none hidden" id="btnNvidiaBatchAssignIP" title="为 NVIDIA 号池账号一键批量分配独立住宅 IP" data-i18n-title="btnNvidiaBatchAssignIPTitle">
                    <span class="material-symbols-outlined text-[14px]">public</span>
                    <span data-i18n="btnNvidiaBatchAssignIPLabel">分配住宅IP</span>
                </button>
                <button class="flex items-center gap-1 text-[11px] font-medium text-outline dark:text-outline-variant hover:text-sky-500 dark:hover:text-sky-400 bg-outline-variant/10 hover:bg-sky-500/10 border border-outline-variant/20 hover:border-sky-500/30 px-2.5 py-1 rounded-lg transition-all duration-200 select-none hidden" id="btnGrokOneClickThaw" title="一键解冻冷却中的 Grok 账号" data-i18n-title="grokThawBtnTitle">
                    <span class="material-symbols-outlined text-[14px]">ac_unit</span>
                    <span data-i18n="grokOneClickThaw">一键解冻</span>
                </button>
                <button class="flex items-center gap-1 text-[11px] font-medium text-outline dark:text-outline-variant hover:text-emerald-500 dark:hover:text-emerald-400 bg-outline-variant/10 hover:bg-emerald-500/10 border border-outline-variant/20 hover:border-emerald-500/30 px-2.5 py-1 rounded-lg transition-all duration-200 select-none hidden" id="btnGrokCheckAuth" title="检查 Grok 授权是否过期，过期则刷新令牌，刷新令牌失效则自动停用" data-i18n-title="grokCheckAuthBtnTitle">
                    <span class="material-symbols-outlined text-[14px]">verified_user</span>
                    <span data-i18n="grokCheckAuth">检查授权</span>
                </button>
                <button class="flex items-center gap-1 text-[11px] font-medium text-outline dark:text-outline-variant hover:text-primary dark:hover:text-primary-fixed-dim bg-outline-variant/10 hover:bg-primary/10 border border-outline-variant/20 hover:border-primary/30 px-2.5 py-1 rounded-lg transition-all duration-200 select-none cursor-pointer" id="btnProbeAccountModels" title="一键检测各个账号真实可用模型清单，识别 Gemini 4 Argon 与 Claude 5.5 权限并标记不可用模型" data-i18n-title="btnProbeAccountModelsTitle">
                    <span class="material-symbols-outlined text-[14px]" id="iconProbeModels">fact_check</span>
                    <span data-i18n="btnProbeAccountModelsLabel">检测可用模型</span>
                </button>
                <button class="flex items-center gap-1 text-[11px] font-medium text-outline dark:text-outline-variant hover:text-primary dark:hover:text-primary-fixed-dim bg-outline-variant/10 hover:bg-primary/10 border border-outline-variant/20 hover:border-primary/30 px-2.5 py-1 rounded-lg transition-all duration-200 select-none" id="btnRefreshAllQuota" title="刷新当前页签账号配额" data-i18n-title="btnRefreshAllQuotaTitle">
                    <span class="material-symbols-outlined text-[14px]" id="btnRefreshAllIcon">sync</span>
                    <span data-i18n="btnRefreshAllQuotaLabel">刷新配额</span>
                </button>
                <button class="flex items-center gap-1 text-[11px] font-medium text-outline dark:text-outline-variant hover:text-primary dark:hover:text-primary-fixed-dim bg-outline-variant/10 hover:bg-primary/10 border border-outline-variant/20 hover:border-primary/30 px-2.5 py-1 rounded-lg transition-all duration-200 select-none" id="btnManageAutoTrigger" title="配置和管理账号池自动化刷新与定时触发任务" data-i18n-title="btnManageAutoTriggerTitle">
                    <span class="material-symbols-outlined text-[14px]">timer</span>
                    <span data-i18n="btnManageAutoTriggerLabel">自动化任务</span>
                </button>
            </div>
        </div>
        <!-- 批量操作栏 -->
        <div id="batchActionBar" class="hidden p-2.5 bg-primary/5 dark:bg-primary/10 border-b border-outline-variant/30 flex flex-wrap items-center justify-between gap-3 text-[12px] transition-all">
            <div class="flex items-center gap-2">
                <input type="checkbox" id="chkSelectAllAccounts" class="w-4 h-4 rounded border-outline-variant/40 dark:border-white/20 text-primary focus:ring-primary cursor-pointer" />
                <span class="font-medium text-on-surface dark:text-white" id="lblSelectedCount">已选择 0 个账号</span>
            </div>
            <div class="flex items-center gap-2 flex-wrap">
                <button id="btnBatchDeleteAccounts" class="flex items-center gap-1.5 px-3 py-1.5 bg-red-500/10 text-red-500 hover:bg-red-500 hover:text-white dark:bg-red-500/20 dark:text-red-400 dark:hover:bg-red-500 dark:hover:text-white border border-red-500/30 rounded-lg text-[12px] font-bold transition-all shadow-sm cursor-pointer select-none">
                    <span class="material-symbols-outlined text-[15px]">delete</span>
                    <span data-i18n="btnBatchDelete">批量删除</span>
                </button>
                <button id="btnTriggerTestResponse" class="flex items-center gap-1.5 px-3.5 py-1.5 bg-primary text-white hover:bg-primary/90 rounded-lg text-[12px] font-bold transition-all shadow-sm cursor-pointer select-none">
                    <span class="material-symbols-outlined text-[15px]" id="btnTriggerTestIcon">bolt</span>
                    <span data-i18n="btnTriggerTest">触发测试刷新</span>
                </button>
            </div>
        </div>
        <div class="flex-grow overflow-y-auto p-4 flex flex-col justify-between">
            <div>
                <div class="grid gap-3" id="accountsList">
                    <!-- 动态生成的账号卡片 -->
                </div>
                <div class="hidden flex-col items-center justify-center py-12 text-outline/50" id="accountsEmptyState">
                    <span class="material-symbols-outlined text-[48px] mb-2">account_circle_off</span>
                    <span class="text-[13px]" data-i18n="accountsEmptyLabel">暂无符合条件的账号</span>
                </div>
            </div>
            <!-- 分页控制栏 -->
            <div class="flex flex-wrap items-center justify-between pt-3 border-t border-outline-variant/20 mt-4 text-[12px]" id="accountsPagination">
                <span class="text-outline text-[11px]" id="accountsPaginationInfo">显示 0 - 0 条，共 0 条</span>
                <div class="flex items-center gap-1.5" id="accountsPaginationBtns">
                    <button id="btnPrevAccountPage" class="px-2 py-1 rounded border border-outline-variant/30 text-outline hover:text-primary hover:bg-primary/5 disabled:opacity-40 disabled:pointer-events-none transition-colors text-[11px] flex items-center gap-0.5">
                        <span class="material-symbols-outlined text-[14px]">chevron_left</span> <span data-i18n="btnPrevPage">上一页</span>
                    </button>
                    <div id="accountPageNumbers" class="flex items-center gap-1"></div>
                    <button id="btnNextAccountPage" class="px-2 py-1 rounded border border-outline-variant/30 text-outline hover:text-primary hover:bg-primary/5 disabled:opacity-40 disabled:pointer-events-none transition-colors text-[11px] flex items-center gap-0.5">
                        <span data-i18n="btnNextPage">下一页</span> <span class="material-symbols-outlined text-[14px]">chevron_right</span>
                    </button>
                </div>
            </div>
        </div>
    </div>
</div>
</template>

<script setup lang="ts">
import { onMounted } from 'vue';
import { initAccountsEvents } from '../ui/accountsController';

onMounted(() => {
  initAccountsEvents();
});
</script>
