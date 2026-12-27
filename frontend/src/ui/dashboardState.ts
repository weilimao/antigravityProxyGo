/**
 * Antigravity Proxy - Shared Dashboard State
 */

export interface DashboardState {
    currentLanguage: string;
    currentTheme: string;
    activeTab: string;
    trendsData: any[];
    // nvidiaTrendsData: 全局 stats.Tracker 的 nvidiaTrends 桶(英伟达号池专用), 与 trendsData
    // (综合全局桶)物理隔离。前端「使用趋势」卡片由 currentTrendScope 决定取哪个序列喂给图表渲染。
    nvidiaTrendsData: any[];
    // currentTrendScope: 使用趋势的数据维度切换。'all' = 综合趋势(原全局桶, 口径零回归);
    // 'nvidia' = NVIDIA 号池专用桶(由后端 TrackNvidiaRequest 累加, 仅含号池用量)。
    currentTrendScope: 'all' | 'nvidia';
    // currentPoolFilter: 缓存命中率卡片的号池筛选。key 同后端 GlobalStats.Pools:
    // "antigravity"(默认) / "nvidia" / "other:<groupId>"。各池/组分子分母独立互不串扰。
    // 远端模式 stats.pools 缺失时, computeHitRateByPool 兜底回退旧三档全量口径。
    currentPoolFilter: string;
    allRequests: any[];
    searchQuery: string;
    selectedSessionId: string;
    statsRev: number;
    logStatusFilter: 'all' | 'success' | 'error' | 'hit' | 'miss';
    currentRange: string;
    customStartDate: number | null;
    customEndDate: number | null;
    quotaCache: { [accountId: string]: any[] };
    bankedResetsCache: { [accountId: string]: any[] };
    quotaLoadingState: { [accountId: string]: 'loading' | 'success' | 'error' };
    nvidiaQuotaError: { [accountId: string]: string };
    accountValidationUrls: { [accountId: string]: string };
    currentAccountsList: any[];
    currentActiveChannel: string;
    lastBackendData: any;
    currentViewTab: string;
    memoryHistory: number[];
    maxMemoryHistoryPoints: number;
    activeView: string;
    statsData: any | null;
    // currentModelRange: 模型统计表的时间范围筛选。'all' = 全部(采用全局权威全量 statsData.models,
    // 涵盖全部 77+ 模型与数十万次历史累计, 并支持 stats-updated 实时增量更新); 'today'/'3d'/'7d'
    // 为时间窗口切片筛选(经 stats:model-range 从 SQLite request_logs 聚合)。
    currentModelRange: 'all' | 'today' | '3d' | '7d';
    // currentStatDimension: 统计维度筛选。'model' = 按模型统计 (默认); 'account' = 按账号统计
    currentStatDimension: 'model' | 'account';
    // filteredAccountStats: 窗口切片或全量下的账号用量聚合缓存
    filteredAccountStats: any | null;
    // filteredModelStats: 窗口切片筛选模式(today/3d/7d)下的 per-model 聚合结果缓存({models:{...}} 形状)。
    // 切范围后写入并冻结视图, 避免受全量实时 tick 干扰; 当切回 'all' 时重置为 null 并直连 statsData。
    filteredModelStats: any | null;
    usageData: any | null;
    // benchmarkData: 模型测速(首帧/耗时)卡片的最新载荷({config, results, lastRun, running}),
    // 由 benchmark-updated 事件与 benchmark:get 初始拉取写入, 供 renderBenchmarkCard 渲染。
    benchmarkData: any | null;

    // Pagination
    currentPage: number;
    itemsPerPage: number;

    // Account Pool Specific State (Filters & Pagination)
    accountSearchQuery: string;
    accountStatusFilter: string;
    accountTierFilter: string;
    // otherGroupFilter: Other 号池二级组名子 Tab 的当前过滤组('ALL' = 全部组, 其它为 groupId)。
    otherGroupFilter: string;
    accountCurrentPage: number;
    accountItemsPerPage: number;
    selectedAccountIds: string[];
    accountLayout: 'grid' | 'list';
    accountGridColumns: number;

    // Pricing Config Cache
    pricingConfig: { [modelName: string]: any };

    // UI Interactive States
    isLoadingAuth: boolean;
    isRefreshingAll: boolean;
    isRefreshingAggregate: boolean;

    // Remote Mode State
    isRemoteMode: boolean;
    remoteHost: string;
    remotePort: string;
    remotePath: string;
    remoteUserKey: string;
    remoteToken: string;
    remoteStats: any | null;

    // Shared Callbacks for Cross-Module Communication
    callbacks: {
        renderLogsTable: () => void;
        renderAccounts: (accounts: any[]) => void;
        updateAggregateQuotaUI: () => void;
        fetchPricing: () => void;
        setLanguage: (lang: string) => void;
        updateStatusLabel: () => void;
        refreshPacketsList: () => void;
        updateAnalyzeAccountSelect: () => void;
        updateRemoteStatus: () => void;
        updateBatchActionBarUI: () => void;
    };
}

// 号池布局与列数是纯 UI pref,已迁移到后端 config.json(规避 WebView2 localStorage 按 exe 构建隔离)。
// module 顶层为同步代码,这里直接读 domReady 注入的 window.wailsConfigCache;localStorage 仅作旧数据兜底,
// 无 cache(如纯浏览器调试)时回退本地值。默认列数 4 与后端 GetAccountGridColumns 一致。
const cachedAccountLayout = (window as any).wailsConfigCache?.['settings:get-account-layout'] as string | undefined;
const cachedAccountGridColumns = Number((window as any).wailsConfigCache?.['settings:get-account-grid-columns']);

const state: DashboardState = {
    // Basic State Variables
    currentLanguage: 'zh',
    currentTheme: 'light',
    activeTab: 'logs',
    trendsData: [],
    nvidiaTrendsData: [],
    currentTrendScope: 'all',
    currentPoolFilter: 'antigravity',
    allRequests: [],
    searchQuery: '',
    selectedSessionId: '',
    statsRev: 0,
    logStatusFilter: 'all',
    currentRange: '24h',
    customStartDate: null,
    customEndDate: null,
    quotaCache: {},
    bankedResetsCache: {},
    quotaLoadingState: {},
    nvidiaQuotaError: {},
    accountValidationUrls: {},
    currentAccountsList: [],
    currentActiveChannel: 'antigravity',
    lastBackendData: null,
    currentViewTab: '',
    memoryHistory: [],
    maxMemoryHistoryPoints: 25,
    activeView: 'dashboard',
    statsData: null,
    currentModelRange: 'all',
    currentStatDimension: 'model',
    filteredAccountStats: null,
    filteredModelStats: null,
    usageData: null,
    benchmarkData: null,

    // Pagination
    currentPage: 1,
    itemsPerPage: 10,

    // Account Pool Specific State (Filters & Pagination)
    accountSearchQuery: '',
    accountStatusFilter: 'all',
    accountTierFilter: 'all',
    otherGroupFilter: 'ALL',
    accountCurrentPage: 1,
    accountItemsPerPage: 10,
    selectedAccountIds: [],
    accountLayout: (cachedAccountLayout === 'grid' || cachedAccountLayout === 'list') ? cachedAccountLayout : ((localStorage.getItem('accounts_layout') as 'grid' | 'list') || 'grid'),
    accountGridColumns: (cachedAccountGridColumns >= 3 && cachedAccountGridColumns <= 5) ? cachedAccountGridColumns : (Number(localStorage.getItem('accounts_grid_columns')) || 4),

    // Pricing Config Cache
    pricingConfig: {},

    // UI Interactive States
    isLoadingAuth: false,
    isRefreshingAll: false,
    isRefreshingAggregate: false,

    // Remote Mode State
    isRemoteMode: false,
    remoteHost: '',
    remotePort: '',
    remotePath: '',
    remoteUserKey: '',
    remoteToken: '',
    remoteStats: null,

    // Shared Callbacks for Cross-Module Communication
    callbacks: {
        renderLogsTable: () => {},
        renderAccounts: (accounts?: any) => {},
        updateAggregateQuotaUI: () => {},
        fetchPricing: () => {},
        setLanguage: () => {},
        updateStatusLabel: () => {},
        refreshPacketsList: () => {},
        updateAnalyzeAccountSelect: () => {},
        updateRemoteStatus: () => {},
        updateBatchActionBarUI: () => {}
    }
};

export default state;
