/**
 * bankedResetModal: Antigravity 单账号「储备重置」二次确认弹窗控制器。
 *
 * 严格防误触与幂等设计：
 *  - 每次打开弹窗生成唯一 UUIDv4 requestId，在同一弹窗内失败重试时复用该 requestId 保证幂等；
 *  - 请求在途锁定取消/关闭/确认按钮，禁止重复提交；
 *  - 兑换成功后立即回写 state.quotaCache / state.bankedResetsCache、重绘该账号配额区与聚合额度面板；
 *  - 兑换失败时保留弹窗展示上游原因，并异步触发该账号配额刷新防止卡片展示陈旧状态。
 */
import { ipcRenderer } from '../shared/ipc';
import state from './dashboardState';
import i18n from '../shared/i18n';
import {
    BankedQuotaReset,
    BankedResetExpiryInfo,
    generateIdempotentRequestId,
    getBankedResetDisplayName,
} from './bankedResetUtils';
import { updateAggregateQuotaUI } from './aggregateQuotaUI';

export interface OpenBankedResetModalOptions {
    accountId: string;
    accountEmail: string;
    reset: BankedQuotaReset;
    totalAvailableCount: number;
    coverageGroups: string[];
    expiryInfo: BankedResetExpiryInfo | null;
    quotaToSpare: boolean;
    onClaimed?: (buckets: any[], bankedResets: BankedQuotaReset[]) => void;
}

interface ActiveClaimContext extends OpenBankedResetModalOptions {
    requestId: string;
}

let activeCtx: ActiveClaimContext | null = null;
let isClaiming = false;
let initialized = false;

function getEl<T extends HTMLElement = HTMLElement>(id: string): T | null {
    return document.getElementById(id) as T | null;
}

function setClaimingUI(claiming: boolean) {
    isClaiming = claiming;
    const isZH = state.currentLanguage === 'zh';
    const dict = i18n[state.currentLanguage] || i18n.zh;
    const cancelBtn = getEl<HTMLButtonElement>('bankedResetCancelBtn');
    const closeBtn = getEl<HTMLButtonElement>('bankedResetCloseBtn');
    const confirmBtn = getEl<HTMLButtonElement>('bankedResetConfirmBtn');
    const confirmIcon = getEl('bankedResetConfirmIcon');
    const confirmText = getEl('bankedResetConfirmText');

    if (cancelBtn) cancelBtn.disabled = claiming;
    if (closeBtn) closeBtn.disabled = claiming;
    if (confirmBtn) confirmBtn.disabled = claiming;
    if (confirmIcon) {
        confirmIcon.textContent = claiming ? 'refresh' : 'restart_alt';
        if (claiming) confirmIcon.classList.add('animate-spin');
        else confirmIcon.classList.remove('animate-spin');
    }
    if (confirmText) {
        confirmText.textContent = claiming
            ? (dict.bankedResetClaimingBtn || (isZH ? '正在重置…' : 'Resetting…'))
            : (dict.bankedResetConfirmBtn || (isZH ? '确认重置' : 'Reset Quota'));
    }
}

function showError(msg: string) {
    const box = getEl('bankedResetErrorBox');
    const text = getEl('bankedResetErrorText');
    if (text) text.textContent = msg;
    if (box) box.classList.remove('hidden');
}

function hideError() {
    const box = getEl('bankedResetErrorBox');
    const text = getEl('bankedResetErrorText');
    if (text) text.textContent = '';
    if (box) box.classList.add('hidden');
}

export function closeBankedResetModal(force: boolean = false) {
    if (isClaiming && !force) return;
    const modal = getEl('bankedResetModal');
    const container = getEl('bankedResetModalContainer');
    if (modal) {
        modal.classList.add('opacity-0', 'pointer-events-none');
    }
    if (container) {
        container.classList.remove('scale-100');
        container.classList.add('scale-95');
    }
    activeCtx = null;
    hideError();
    setClaimingUI(false);
}

export function openBankedResetModal(opts: OpenBankedResetModalOptions) {
    if (isClaiming) return;

    const isZH = state.currentLanguage === 'zh';
    const dict = i18n[state.currentLanguage] || i18n.zh;

    activeCtx = {
        ...opts,
        requestId: generateIdempotentRequestId(),
    };

    const accBadge = getEl('bankedResetAccountBadge');
    const nameEl = getEl('bankedResetName');
    const coverageEl = getEl('bankedResetCoverage');
    const expiryRow = getEl('bankedResetExpiryRow');
    const expiryEl = getEl('bankedResetExpiry');
    const afterCountEl = getEl('bankedResetAfterCount');
    const spareWarningEl = getEl('bankedResetSpareWarning');

    if (accBadge) {
        accBadge.textContent = opts.accountEmail || opts.accountId;
        accBadge.title = opts.accountEmail || opts.accountId;
    }
    if (nameEl) {
        nameEl.textContent = getBankedResetDisplayName(opts.reset, isZH, dict);
    }
    if (coverageEl) {
        coverageEl.textContent = opts.coverageGroups.length > 0
            ? opts.coverageGroups.join(' / ')
            : (dict.bankedResetDefaultCoverage || (isZH ? 'Gemini 模型配额' : 'Gemini Model Limits'));
    }
    if (expiryRow && expiryEl) {
        if (opts.expiryInfo) {
            expiryRow.classList.remove('hidden');
            const daysText = isZH
                ? `（剩余 ${opts.expiryInfo.daysLeft} 天）`
                : ` (${opts.expiryInfo.daysLeft}d left)`;
            expiryEl.textContent = `${opts.expiryInfo.dateText}${daysText}`;
            expiryEl.className = opts.expiryInfo.isExpiringSoon
                ? 'font-bold text-amber-600 dark:text-amber-400 text-right'
                : 'font-medium text-on-surface dark:text-white text-right';
        } else {
            expiryRow.classList.add('hidden');
        }
    }
    if (afterCountEl) {
        const remainingAfter = Math.max(opts.totalAvailableCount - 1, 0);
        afterCountEl.textContent = remainingAfter === 0
            ? (dict.bankedResetNoneRemaining || (isZH ? '0 次（无剩余）' : '0 remaining'))
            : (isZH ? `${remainingAfter} 次` : `${remainingAfter} remaining`);
    }
    if (spareWarningEl) {
        if (opts.quotaToSpare) spareWarningEl.classList.remove('hidden');
        else spareWarningEl.classList.add('hidden');
    }

    hideError();
    setClaimingUI(false);

    const modal = getEl('bankedResetModal');
    const container = getEl('bankedResetModalContainer');
    if (modal) {
        modal.classList.remove('opacity-0', 'pointer-events-none', 'hidden');
    }
    if (container) {
        container.classList.remove('scale-95');
        container.classList.add('scale-100');
    }
}

async function handleConfirmClaim() {
    if (!activeCtx || isClaiming) return;

    const ctx = activeCtx;
    const isZH = state.currentLanguage === 'zh';
    const dict = i18n[state.currentLanguage] || i18n.zh;

    hideError();
    setClaimingUI(true);

    try {
        const res = await ipcRenderer.invoke('quota:claim-banked-reset', {
            accountId: ctx.accountId,
            resetId: ctx.reset.resetId,
            requestId: ctx.requestId,
        });

        if (!res || !res.success) {
            const errMsg = res?.error || dict.bankedResetClaimFailed || (isZH ? '当前无法重置配额，请稍后重试。' : 'Could not reset quota right now. Please try again in a moment.');
            showError(errMsg);
            // 失败后静默刷新该账号配额，防止卡片继续展示陈旧的储备重置状态
            ipcRenderer.invoke('quota:fetch', ctx.accountId).then((fresh: any) => {
                if (fresh && !fresh.error) {
                    state.quotaCache[ctx.accountId] = fresh.buckets || [];
                    state.bankedResetsCache[ctx.accountId] = Array.isArray(fresh.bankedResets) ? fresh.bankedResets : [];
                    ctx.onClaimed?.(state.quotaCache[ctx.accountId], state.bankedResetsCache[ctx.accountId]);
                    updateAggregateQuotaUI();
                }
            }).catch(() => {});
            return;
        }

        const nextBuckets = Array.isArray(res.buckets) ? res.buckets : [];
        const nextBankedResets: BankedQuotaReset[] = Array.isArray(res.bankedResets) ? res.bankedResets : [];
        state.quotaCache[ctx.accountId] = nextBuckets;
        state.bankedResetsCache[ctx.accountId] = nextBankedResets;
        if (state.accountValidationUrls && state.accountValidationUrls[ctx.accountId]) {
            delete state.accountValidationUrls[ctx.accountId];
        }

        ctx.onClaimed?.(nextBuckets, nextBankedResets);
        updateAggregateQuotaUI();
        closeBankedResetModal(true);
    } catch (err: any) {
        const fallback = dict.bankedResetClaimFailed || (isZH ? '当前无法重置配额，请稍后重试。' : 'Could not reset quota right now. Please try again in a moment.');
        showError(err?.message ? String(err.message) : fallback);
    } finally {
        setClaimingUI(false);
    }
}

export function initBankedResetModalEvents() {
    if (initialized) return;
    initialized = true;

    const modal = getEl('bankedResetModal');
    const cancelBtn = getEl('bankedResetCancelBtn');
    const closeBtn = getEl('bankedResetCloseBtn');
    const confirmBtn = getEl('bankedResetConfirmBtn');

    if (cancelBtn) {
        cancelBtn.addEventListener('click', () => closeBankedResetModal());
    }
    if (closeBtn) {
        closeBtn.addEventListener('click', (e) => {
            if (isClaiming) {
                e.stopImmediatePropagation();
                e.preventDefault();
                return;
            }
            closeBankedResetModal();
        }, true);
    }
    if (modal) {
        modal.addEventListener('click', (e) => {
            if (e.target === modal && !isClaiming) {
                closeBankedResetModal();
            }
        });
    }
    if (confirmBtn) {
        confirmBtn.addEventListener('click', () => {
            void handleConfirmClaim();
        });
    }
    document.addEventListener('keydown', (e) => {
        if (e.key === 'Escape' && activeCtx && !isClaiming) {
            closeBankedResetModal();
        }
    });
}
