/**
 * bankedResetSection: Antigravity 单账号卡片内的「储备重置 (Banked Resets)」区域渲染器。
 *
 * 在 provider === 'antigravity' 且配额数据就绪后常驻挂载，支持三态展示：
 * - claimable: 存在可兑换重置券，翠绿高亮并提供「使用重置」按钮（打开二次确认弹窗）
 * - ineligible: 存在有效重置券但当前暂不可用，灰态禁用并展示官方不可用原因
 * - empty: 官方当前未发放（0 次），紧凑单行灰态展示且按钮禁用无事件，避免 0 券时完全隐身
 */
import { escapeHtml } from './accountCardHelpers';
import {
    BankedQuotaReset,
    QuotaBucketLike,
    formatBankedResetExpiry,
    getBankedResetDisplayName,
    getCoverageGroupNames,
    getIneligibleReasonText,
    hasQuotaToSpare,
    resolveBankedResetCardSummary,
} from './bankedResetUtils';
import { openBankedResetModal } from './bankedResetModal';

export interface RenderBankedResetsOptions {
    containerEl: HTMLElement;
    accountId: string;
    accountEmail: string;
    bankedResets: BankedQuotaReset[];
    buckets: QuotaBucketLike[];
    isZH: boolean;
    dict: Record<string, string>;
    onAfterClaim: (nextBuckets: any[], nextBankedResets: BankedQuotaReset[]) => void;
}

export function renderBankedResetsSection(opts: RenderBankedResetsOptions): void {
    const { containerEl, accountId, accountEmail, bankedResets, buckets, isZH, dict, onAfterClaim } = opts;
    const summary = resolveBankedResetCardSummary(bankedResets);
    const titleText = dict.bankedResetsTitle || (isZH ? '储备重置' : 'Banked Resets');

    const wrap = document.createElement('div');
    wrap.setAttribute('data-banked-resets-card', accountId);
    wrap.setAttribute('data-banked-reset-state', summary.state);

    if (summary.state === 'empty' || !summary.primaryReset) {
        const emptyCountLabel = dict.bankedResetEmptyCount || (isZH ? '0 次' : '0 left');
        const emptyBtnLabel = dict.bankedResetEmptyBtn || (isZH ? '官方未发放' : 'None Granted');
        const emptyTooltip = dict.bankedResetEmptyTooltip || (isZH
            ? 'Google 官方当前未向该账号发放储备重置券；若后续获发，刷新配额后将自动亮起「使用重置」按钮'
            : 'No banked quota resets granted by Google for this account yet. Once granted, refresh quota to enable the Use Reset button.');

        wrap.className = 'flex items-center justify-between gap-2 bg-[#f8fafc]/50 dark:bg-[#20293d]/25 border border-slate-200/70 dark:border-slate-700/35 rounded-lg px-2 py-1.5 mt-1.5';

        const leftInfo = document.createElement('div');
        leftInfo.className = 'flex items-center gap-1.5 min-w-0 flex-1';
        leftInfo.innerHTML = `
            <span class="material-symbols-outlined text-[13px] text-outline/50 flex-shrink-0">redeem</span>
            <span class="text-[10px] font-semibold text-outline/80 dark:text-outline-variant/80 truncate">${escapeHtml(titleText)}</span>
            <span class="px-1.5 py-0.5 rounded text-[9px] font-semibold leading-none bg-slate-200/60 dark:bg-white/5 text-outline/70 dark:text-outline-variant/65 whitespace-nowrap">${escapeHtml(emptyCountLabel)}</span>
        `;

        const statusBtn = document.createElement('button');
        statusBtn.type = 'button';
        statusBtn.disabled = true;
        statusBtn.setAttribute('data-banked-reset-btn', accountId);
        statusBtn.setAttribute('data-banked-reset-state', 'empty');
        statusBtn.title = emptyTooltip;
        statusBtn.className = 'flex items-center gap-1 px-2 py-0.5 rounded-md bg-slate-200/60 dark:bg-white/5 text-outline/65 dark:text-outline-variant/55 text-[10px] font-medium cursor-not-allowed whitespace-nowrap flex-shrink-0';
        statusBtn.innerHTML = `<span class="material-symbols-outlined text-[11px]">block</span><span>${escapeHtml(emptyBtnLabel)}</span>`;

        wrap.appendChild(leftInfo);
        wrap.appendChild(statusBtn);
        containerEl.appendChild(wrap);
        return;
    }

    const { totalCount, primaryReset, nextClaimable } = summary;
    const expiryInfo = formatBankedResetExpiry(primaryReset.expireTime, Date.now(), isZH);
    const coverageGroups = getCoverageGroupNames(primaryReset.bucketIds, buckets);
    const resetName = getBankedResetDisplayName(primaryReset, isZH, dict);

    wrap.className = nextClaimable
        ? 'flex flex-col gap-1.5 bg-emerald-500/5 dark:bg-emerald-500/10 border border-emerald-500/25 rounded-lg p-2 mt-1.5'
        : 'flex flex-col gap-1.5 bg-[#f8fafc]/70 dark:bg-[#20293d]/35 border border-slate-200/80 dark:border-slate-700/40 rounded-lg p-2 mt-1.5';

    const topRow = document.createElement('div');
    topRow.className = 'flex items-center justify-between gap-2';

    const leftInfo = document.createElement('div');
    leftInfo.className = 'flex items-center gap-1.5 min-w-0 flex-1';

    const countLabel = isZH ? `剩余 ${totalCount} 次` : `${totalCount} left`;
    const expiryBadge = expiryInfo
        ? `<span class="text-[9px] ${expiryInfo.isExpiringSoon ? 'text-amber-600 dark:text-amber-400 font-semibold' : 'text-outline/70'} whitespace-nowrap">${escapeHtml(expiryInfo.dateText)}${isZH ? '到期' : ' exp'}</span>`
        : '';

    leftInfo.innerHTML = `
        <span class="material-symbols-outlined text-[14px] ${nextClaimable ? 'text-emerald-500' : 'text-outline/70'} flex-shrink-0">redeem</span>
        <div class="flex flex-col min-w-0">
            <div class="flex items-center gap-1.5 flex-wrap">
                <span class="text-[10px] font-bold text-on-surface dark:text-white truncate" title="${escapeHtml(resetName)}">${escapeHtml(titleText)}</span>
                <span class="px-1.5 py-0.5 rounded text-[9px] font-bold leading-none ${nextClaimable ? 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400 border border-emerald-500/25' : 'bg-slate-200/70 dark:bg-white/10 text-outline dark:text-outline-variant'} whitespace-nowrap">${escapeHtml(countLabel)}</span>
            </div>
            ${expiryBadge ? `<div class="flex items-center gap-1 mt-0.5">${expiryBadge}</div>` : ''}
        </div>
    `;

    const actionBtn = document.createElement('button');
    actionBtn.type = 'button';
    actionBtn.setAttribute('data-banked-reset-btn', accountId);
    actionBtn.setAttribute('data-banked-reset-state', summary.state);

    if (nextClaimable) {
        const btnLabel = dict.bankedResetUseBtn || (isZH ? '使用重置' : 'Use Reset');
        actionBtn.className = 'flex items-center gap-1 px-2 py-1 rounded-md bg-emerald-600 hover:bg-emerald-700 active:bg-emerald-800 text-white text-[10px] font-bold shadow-sm transition-colors cursor-pointer whitespace-nowrap flex-shrink-0';
        actionBtn.title = isZH
            ? `点击打开确认窗口，使用「${resetName}」恢复配额至 100%`
            : `Open confirmation to redeem "${resetName}" and restore quota to 100%`;
        actionBtn.innerHTML = `<span class="material-symbols-outlined text-[12px]">restart_alt</span><span>${escapeHtml(btnLabel)}</span>`;
        actionBtn.onclick = () => {
            openBankedResetModal({
                accountId,
                accountEmail,
                reset: nextClaimable,
                totalAvailableCount: totalCount,
                coverageGroups,
                expiryInfo,
                quotaToSpare: hasQuotaToSpare(nextClaimable.bucketIds, buckets),
                onClaimed: onAfterClaim,
            });
        };
    } else {
        const reasonText = getIneligibleReasonText(primaryReset.ineligibleReason, isZH, dict);
        const btnLabel = dict.bankedResetUnavailableBtn || (isZH ? '暂不可用' : 'Unavailable');
        actionBtn.disabled = true;
        actionBtn.title = reasonText;
        actionBtn.className = 'flex items-center gap-1 px-2 py-1 rounded-md bg-slate-200/70 dark:bg-white/10 text-outline/70 dark:text-outline-variant/60 text-[10px] font-medium cursor-not-allowed whitespace-nowrap flex-shrink-0';
        actionBtn.innerHTML = `<span class="material-symbols-outlined text-[12px]">lock</span><span>${escapeHtml(btnLabel)}</span>`;
    }

    topRow.appendChild(leftInfo);
    topRow.appendChild(actionBtn);
    wrap.appendChild(topRow);

    if (!nextClaimable) {
        const reasonText = getIneligibleReasonText(primaryReset.ineligibleReason, isZH, dict);
        const note = document.createElement('div');
        note.className = 'flex items-center gap-1 text-[9px] text-outline/75 dark:text-outline-variant/75 leading-snug pt-0.5 border-t border-outline-variant/15';
        note.innerHTML = `<span class="material-symbols-outlined text-[11px] flex-shrink-0">info</span><span class="truncate" title="${escapeHtml(reasonText)}">${escapeHtml(reasonText)}</span>`;
        wrap.appendChild(note);
    }

    containerEl.appendChild(wrap);
}
