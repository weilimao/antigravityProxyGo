import { ref } from 'vue';
import { ipcRenderer } from '../shared/ipc';
import state from './dashboardState';
import {
    categorizeModels,
    fetchChannelModels,
    getCachedModels,
} from './channelModelFetcher';

export interface IdleCompactConfigData {
    enabled: boolean;
    idleThresholdSecs: number;
    minContextTokens: number;
    summaryModel: string;
    keepRecentTurns: number;
}

export interface PoolSummaryModelOption {
    id: string;
    supportedCount?: number;
    totalProbed?: number;
}

export interface GroupedPoolSummaryModels {
    gemini: PoolSummaryModelOption[];
    claude: PoolSummaryModelOption[];
    others: PoolSummaryModelOption[];
}

export const DEFAULT_SUMMARY_MODEL = 'follow-main';

export const idleCompactEnabled = ref(false);
export const idleCompactThresholdSecs = ref(300);
export const idleCompactMinContextTokens = ref(40000);
export const idleCompactSummaryModelChoice = ref<string>(DEFAULT_SUMMARY_MODEL);
export const idleCompactCustomSummaryModel = ref<string>('');
export const idleCompactKeepRecentTurns = ref(2);

export const idleCompactPoolModelGroups = ref<GroupedPoolSummaryModels>({
    gemini: [],
    claude: [],
    others: [],
});
export const idleCompactModelsLoading = ref(false);
export const idleCompactModelsStatus = ref('');
export const idleCompactModelsStatusTone = ref<'muted' | 'success' | 'warn'>('muted');

let quickToggleEl: HTMLInputElement | null = null;
let btnOpenIdleCompact: HTMLButtonElement | null = null;
let idleCompactModal: HTMLDivElement | null = null;
let idleCompactModalContainer: HTMLDivElement | null = null;
let poolModelsLoadSeq = 0;

let currentConfig: IdleCompactConfigData = {
    enabled: false,
    idleThresholdSecs: 300,
    minContextTokens: 40000,
    summaryModel: DEFAULT_SUMMARY_MODEL,
    keepRecentTurns: 2,
};

function parseIpcResponse(rawRes: any): any {
    if (typeof rawRes === 'string') {
        try {
            return JSON.parse(rawRes);
        } catch (_) {
            return rawRes;
        }
    }
    return rawRes;
}

function normalizeData(raw: Partial<IdleCompactConfigData> | undefined): IdleCompactConfigData {
    const secs = typeof raw?.idleThresholdSecs === 'number' && raw.idleThresholdSecs > 0
        ? Math.max(30, Math.min(86400, Math.floor(raw.idleThresholdSecs)))
        : 300;
    const minTokens = typeof raw?.minContextTokens === 'number' && raw.minContextTokens > 0
        ? Math.max(1000, Math.min(2000000, Math.floor(raw.minContextTokens)))
        : 40000;
    const model = String(raw?.summaryModel || '').trim() || DEFAULT_SUMMARY_MODEL;
    const keepTurns = typeof raw?.keepRecentTurns === 'number' && raw.keepRecentTurns > 0
        ? Math.max(1, Math.min(10, Math.floor(raw.keepRecentTurns)))
        : 2;
    return {
        enabled: !!raw?.enabled,
        idleThresholdSecs: secs,
        minContextTokens: minTokens,
        summaryModel: model,
        keepRecentTurns: keepTurns,
    };
}

function resolvePoolChannel(): string {
    const ch = String(state.currentViewTab || state.currentActiveChannel || '').trim().toLowerCase();
    if (ch === 'project' || ch === 'gcp') {
        return 'project';
    }
    return 'antigravity';
}

function isCompletionOnlyModel(modelID: string): boolean {
    const low = modelID.trim().toLowerCase();
    return low.startsWith('tab_') || low.includes('tab_jump') || low.startsWith('autocomplete');
}

function isFlashSummaryCandidate(modelID: string): boolean {
    const low = modelID.toLowerCase();
    return low.includes('flash') || low.includes('lite');
}

function buildGroupedPoolModels(
    rawModels: string[],
    coverageMap: Record<string, { supportedCount: number; totalProbed: number }>
): { groups: GroupedPoolSummaryModels; flatIds: string[] } {
    const seen = new Set<string>();
    const filtered: string[] = [];

    for (const raw of rawModels) {
        const clean = String(raw || '').trim();
        if (!clean || seen.has(clean) || isCompletionOnlyModel(clean)) {
            continue;
        }
        seen.add(clean);
        filtered.push(clean);
    }

    const categorized = categorizeModels(filtered);

    const toOptions = (list: string[], preferFlash: boolean): PoolSummaryModelOption[] => {
        const opts: PoolSummaryModelOption[] = list.map((id) => {
            const cov = coverageMap[id.toLowerCase()];
            return cov
                ? { id, supportedCount: cov.supportedCount, totalProbed: cov.totalProbed }
                : { id };
        });
        opts.sort((a, b) => {
            if (preferFlash) {
                const af = isFlashSummaryCandidate(a.id) ? 0 : 1;
                const bf = isFlashSummaryCandidate(b.id) ? 0 : 1;
                if (af !== bf) return af - bf;
            }
            const ac = a.supportedCount ?? -1;
            const bc = b.supportedCount ?? -1;
            if (ac !== bc) return bc - ac;
            return a.id.localeCompare(b.id);
        });
        return opts;
    };

    const groups: GroupedPoolSummaryModels = {
        gemini: toOptions(categorized.gemini, true),
        claude: toOptions(categorized.claude, false),
        others: toOptions(categorized.others, false),
    };

    const flatIds = [
        ...groups.gemini.map((m) => m.id),
        ...groups.claude.map((m) => m.id),
        ...groups.others.map((m) => m.id),
    ];

    return { groups, flatIds };
}

function syncSummaryModelSelection(flatPoolIds: string[]): void {
    const target = String(currentConfig.summaryModel || '').trim() || DEFAULT_SUMMARY_MODEL;
    if (target.toLowerCase() === DEFAULT_SUMMARY_MODEL) {
        idleCompactSummaryModelChoice.value = DEFAULT_SUMMARY_MODEL;
        idleCompactCustomSummaryModel.value = '';
        return;
    }
    const matched = flatPoolIds.find((id) => id.toLowerCase() === target.toLowerCase());
    if (matched) {
        idleCompactSummaryModelChoice.value = matched;
        idleCompactCustomSummaryModel.value = '';
        return;
    }
    idleCompactSummaryModelChoice.value = 'custom';
    idleCompactCustomSummaryModel.value = target;
}

async function readCachedPoolCoverageAndModels(channel: string): Promise<{
    models: string[];
    coverageMap: Record<string, { supportedCount: number; totalProbed: number }>;
}> {
    const coverageMap: Record<string, { supportedCount: number; totalProbed: number }> = {};
    const merged: string[] = [];
    const seen = new Set<string>();

    const addUnique = (items: string[] | null | undefined) => {
        if (!Array.isArray(items)) return;
        for (const raw of items) {
            const id = String(raw || '').trim();
            if (!id || seen.has(id)) continue;
            seen.add(id);
            merged.push(id);
        }
    };

    try {
        const rawRes = await ipcRenderer.invoke('accounts:get-cached-models', { channel });
        const data = parseIpcResponse(rawRes);
        if (data?.success && data?.summary) {
            const covList = Array.isArray(data.summary.modelCoverage) ? data.summary.modelCoverage : [];
            for (const item of covList) {
                const key = String(item?.model || '').trim().toLowerCase();
                if (key) {
                    coverageMap[key] = {
                        supportedCount: Number(item.supportedCount || 0),
                        totalProbed: Number(item.totalProbed || 0),
                    };
                }
            }
            addUnique(data.summary.allPoolModels);
        }
    } catch (_) {
        // 读取缓存失败时继续尝试本地内存缓存
    }

    addUnique(getCachedModels(channel));
    return { models: merged, coverageMap };
}

export async function loadIdleCompactPoolModels(forceRefresh: boolean = false): Promise<void> {
    const seq = ++poolModelsLoadSeq;
    const channel = resolvePoolChannel();

    const cached = await readCachedPoolCoverageAndModels(channel);
    if (seq !== poolModelsLoadSeq) return;

    const cachedBuilt = buildGroupedPoolModels(cached.models, cached.coverageMap);
    if (cachedBuilt.flatIds.length > 0 && !forceRefresh) {
        idleCompactPoolModelGroups.value = cachedBuilt.groups;
        idleCompactModelsStatus.value = `已同步当前号池 [${channel}] ${cachedBuilt.flatIds.length} 个可用模型`;
        idleCompactModelsStatusTone.value = 'success';
        syncSummaryModelSelection(cachedBuilt.flatIds);
        return;
    }

    if (cachedBuilt.flatIds.length > 0) {
        idleCompactPoolModelGroups.value = cachedBuilt.groups;
        syncSummaryModelSelection(cachedBuilt.flatIds);
    }

    idleCompactModelsLoading.value = true;
    idleCompactModelsStatus.value = `正在从号池 [${channel}] 获取最新可用模型列表...`;
    idleCompactModelsStatusTone.value = 'muted';

    try {
        const res = await fetchChannelModels(channel);
        if (seq !== poolModelsLoadSeq) return;

        if (res.success && Array.isArray(res.models) && res.models.length > 0) {
            const refreshedCache = await readCachedPoolCoverageAndModels(channel);
            if (seq !== poolModelsLoadSeq) return;

            const combined = Array.from(new Set([...res.models, ...refreshedCache.models]));
            const built = buildGroupedPoolModels(combined, refreshedCache.coverageMap);
            idleCompactPoolModelGroups.value = built.groups;
            idleCompactModelsStatus.value = `已从号池 [${channel}] 获取 ${built.flatIds.length} 个可用模型`;
            idleCompactModelsStatusTone.value = 'success';
            syncSummaryModelSelection(built.flatIds);
            return;
        }

        if (cachedBuilt.flatIds.length > 0) {
            idleCompactModelsStatus.value = `刷新号池模型失败 (${res.error || '请检查账号'})，已保留本地缓存的 ${cachedBuilt.flatIds.length} 个模型`;
            idleCompactModelsStatusTone.value = 'warn';
            return;
        }

        idleCompactPoolModelGroups.value = { gemini: [], claude: [], others: [] };
        idleCompactModelsStatus.value = `暂未获取到号池 [${channel}] 模型 (${res.error || '请先添加启用账号或探测可用模型'})，推荐使用「跟随当前对话主模型」`;
        idleCompactModelsStatusTone.value = 'warn';
        syncSummaryModelSelection([]);
    } catch (err: any) {
        if (seq !== poolModelsLoadSeq) return;
        idleCompactModelsStatus.value = `获取号池模型异常: ${err?.message || '未知错误'}`;
        idleCompactModelsStatusTone.value = 'warn';
    } finally {
        if (seq === poolModelsLoadSeq) {
            idleCompactModelsLoading.value = false;
        }
    }
}

export function refreshIdleCompactPoolModels(): void {
    if (idleCompactModelsLoading.value) return;
    void loadIdleCompactPoolModels(true);
}

function formatSummaryBadge(cfg: IdleCompactConfigData): string {
    const mins = cfg.idleThresholdSecs >= 60 && cfg.idleThresholdSecs % 60 === 0
        ? `${cfg.idleThresholdSecs / 60}m`
        : `${cfg.idleThresholdSecs}s`;
    const toks = cfg.minContextTokens >= 1000
        ? `${Math.round(cfg.minContextTokens / 1000)}K`
        : `${cfg.minContextTokens}`;
    return `${mins}/${toks}`;
}

export function updateIdleCompactFromBackend(data: any): void {
    if (!data || !data.idleCompact) return;
    currentConfig = normalizeData(data.idleCompact);
    renderIdleCompactToolbarState();
}

export function renderIdleCompactToolbarState(): void {
    if (!quickToggleEl || !quickToggleEl.isConnected) {
        quickToggleEl = document.getElementById('idleCompactQuickToggle') as HTMLInputElement | null;
    }
    if (!btnOpenIdleCompact || !btnOpenIdleCompact.isConnected) {
        btnOpenIdleCompact = document.getElementById('btnOpenIdleCompact') as HTMLButtonElement | null;
    }

    if (quickToggleEl) {
        quickToggleEl.checked = currentConfig.enabled;
    }

    if (btnOpenIdleCompact) {
        const badgeEl = document.getElementById('idleCompactBadgeText');
        if (currentConfig.enabled) {
            btnOpenIdleCompact.classList.remove('text-outline', 'dark:text-outline-variant', 'bg-slate-100', 'dark:bg-white/5', 'border-outline-variant/30');
            btnOpenIdleCompact.classList.add('text-primary', 'dark:text-primary-fixed-dim', 'bg-primary/10', 'border-primary/40');
            if (badgeEl) {
                badgeEl.textContent = formatSummaryBadge(currentConfig);
                badgeEl.classList.remove('hidden');
            }
        } else {
            btnOpenIdleCompact.classList.remove('text-primary', 'dark:text-primary-fixed-dim', 'bg-primary/10', 'border-primary/40');
            btnOpenIdleCompact.classList.add('text-outline', 'dark:text-outline-variant', 'bg-slate-100', 'dark:bg-white/5', 'border-outline-variant/30');
            if (badgeEl) {
                badgeEl.textContent = '';
                badgeEl.classList.add('hidden');
            }
        }
    }
}

export function openIdleCompactModal(): void {
    idleCompactModal = document.getElementById('idleCompactModal') as HTMLDivElement | null;
    idleCompactModalContainer = document.getElementById('idleCompactModalContainer') as HTMLDivElement | null;
    if (!idleCompactModal || !idleCompactModalContainer) return;

    idleCompactEnabled.value = currentConfig.enabled;
    idleCompactThresholdSecs.value = currentConfig.idleThresholdSecs;
    idleCompactMinContextTokens.value = currentConfig.minContextTokens;
    idleCompactKeepRecentTurns.value = currentConfig.keepRecentTurns;

    const existingFlat = [
        ...idleCompactPoolModelGroups.value.gemini.map((m) => m.id),
        ...idleCompactPoolModelGroups.value.claude.map((m) => m.id),
        ...idleCompactPoolModelGroups.value.others.map((m) => m.id),
    ];
    syncSummaryModelSelection(existingFlat);

    idleCompactModal.classList.remove('opacity-0', 'pointer-events-none', 'hidden');
    idleCompactModalContainer.classList.remove('scale-95');
    idleCompactModalContainer.classList.add('scale-100');

    void loadIdleCompactPoolModels(false);
}

export function closeIdleCompactModal(): void {
    idleCompactModal = document.getElementById('idleCompactModal') as HTMLDivElement | null;
    idleCompactModalContainer = document.getElementById('idleCompactModalContainer') as HTMLDivElement | null;
    if (!idleCompactModal || !idleCompactModalContainer) return;

    idleCompactModalContainer.classList.remove('scale-100');
    idleCompactModalContainer.classList.add('scale-95');
    idleCompactModal.classList.add('opacity-0', 'pointer-events-none');
}

export function submitIdleCompactConfig(): void {
    const resolvedModel = idleCompactSummaryModelChoice.value === 'custom'
        ? (idleCompactCustomSummaryModel.value.trim() || DEFAULT_SUMMARY_MODEL)
        : (idleCompactSummaryModelChoice.value || DEFAULT_SUMMARY_MODEL);

    const payload = normalizeData({
        enabled: !!idleCompactEnabled.value,
        idleThresholdSecs: Number(idleCompactThresholdSecs.value),
        minContextTokens: Number(idleCompactMinContextTokens.value),
        summaryModel: resolvedModel,
        keepRecentTurns: Number(idleCompactKeepRecentTurns.value),
    });

    currentConfig = payload;
    renderIdleCompactToolbarState();
    ipcRenderer.send('accounts:set-idle-compact', JSON.stringify(payload));
    closeIdleCompactModal();
}

export function initIdleCompactEvents(): void {
    quickToggleEl = document.getElementById('idleCompactQuickToggle') as HTMLInputElement | null;
    btnOpenIdleCompact = document.getElementById('btnOpenIdleCompact') as HTMLButtonElement | null;
    idleCompactModal = document.getElementById('idleCompactModal') as HTMLDivElement | null;
    idleCompactModalContainer = document.getElementById('idleCompactModalContainer') as HTMLDivElement | null;

    if (quickToggleEl) {
        quickToggleEl.onchange = () => {
            currentConfig = {
                ...currentConfig,
                enabled: !!quickToggleEl?.checked,
            };
            idleCompactEnabled.value = currentConfig.enabled;
            renderIdleCompactToolbarState();
            ipcRenderer.send('accounts:set-idle-compact', JSON.stringify(currentConfig));
        };
    }

    if (btnOpenIdleCompact) {
        btnOpenIdleCompact.onclick = (e) => {
            e.stopPropagation();
            openIdleCompactModal();
        };
    }

    const btnSave = document.getElementById('btnIdleCompactModalSave');
    if (btnSave) {
        btnSave.onclick = submitIdleCompactConfig;
    }

    const btnCancel = document.getElementById('btnIdleCompactModalCancel');
    if (btnCancel) {
        btnCancel.onclick = closeIdleCompactModal;
    }

    const btnClose = document.getElementById('btnIdleCompactModalClose');
    if (btnClose) {
        btnClose.onclick = closeIdleCompactModal;
    }

    renderIdleCompactToolbarState();
}

if (typeof window !== 'undefined') {
    (window as any).openIdleCompactModal = openIdleCompactModal;
    (window as any).closeIdleCompactModal = closeIdleCompactModal;
}
