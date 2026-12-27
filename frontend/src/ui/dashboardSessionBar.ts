/**
 * dashboardSessionBar.ts: 请求日志顶部「按会话消耗汇总」视图渲染器。
 *
 * 职责:
 *   在 #sessionSummaryBar 渲染「单会话聚焦横幅」或「多会话速览胶囊条」，
 *   含签名脏检查、HTML 转义防 XSS 与单一事件委托，避免高频 DOM/闭包 churn。
 */

import i18n from '../shared/i18n';
import state from './dashboardState';
import { formatTokenCount } from './chartRenderer';
import {
    SessionSummary,
    formatSessionCost,
    computeCacheHitRate,
    resolveFocusedSessionId,
    buildSessionTooltip,
    getSessionSummary,
    collectUniqueSessionIds,
    toggleSessionSelection,
    clearSessionSelection,
} from './dashboardSessionStats';

const MAX_SESSION_CHIPS = 8;
let lastBarSig = '';

function escapeHtml(raw: string): string {
    return raw
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;');
}

function summarySigPart(s: SessionSummary): string {
    return `${s.sessionId}:${s.requestCount}:${s.totalTokens}:${s.cachedTokens}:${s.totalCost.toFixed(6)}:${s.source}`;
}

export function resetSessionSummaryBarSig(): void {
    lastBarSig = '';
}

/**
 * renderSessionSummaryBar: 在 #sessionSummaryBar 渲染聚焦横幅或多会话速览胶囊条。
 */
export function renderSessionSummaryBar(filteredLogs: any[], allLogs: any[]): void {
    const container = document.getElementById('sessionSummaryBar');
    if (!container) return;

    const logsContent = document.getElementById('logsContent');
    const logsVisible = !!(logsContent && !logsContent.classList.contains('hidden'));
    container.style.display = logsVisible ? '' : 'none';
    if (!logsVisible) return;

    if (!container.dataset.delegated) {
        container.dataset.delegated = 'true';
        container.addEventListener('click', (e: Event) => {
            const target = e.target as HTMLElement | null;
            if (!target) return;
            const copyBtn = target.closest('[data-session-copy]') as HTMLButtonElement | null;
            if (copyBtn) {
                const sid = copyBtn.getAttribute('data-session-copy') || '';
                if (sid && navigator.clipboard) {
                    navigator.clipboard.writeText(sid).then(() => {
                        const labelEl = copyBtn.querySelector('[data-copy-label]');
                        if (labelEl) {
                            const prev = labelEl.textContent || '';
                            const dict: any = (i18n as any)[state.currentLanguage] || {};
                            labelEl.textContent = dict.sessionCopied || (state.currentLanguage === 'zh' ? '已复制' : 'Copied');
                            setTimeout(() => { labelEl.textContent = prev; }, 1200);
                        }
                    }).catch(() => {});
                }
                return;
            }
            const clearBtn = target.closest('[data-session-clear]') as HTMLButtonElement | null;
            if (clearBtn) {
                clearSessionSelection(state.callbacks.renderLogsTable);
                return;
            }
            const selectBtn = target.closest('[data-session-select]') as HTMLButtonElement | null;
            if (selectBtn) {
                const sid = selectBtn.getAttribute('data-session-select') || '';
                toggleSessionSelection(sid, state.callbacks.renderLogsTable);
            }
        });
    }

    const dict: any = (i18n as any)[state.currentLanguage] || {};
    const isZh = state.currentLanguage === 'zh';
    const lang: 'zh' | 'en' = isZh ? 'zh' : 'en';
    const focusedSid = resolveFocusedSessionId(state.selectedSessionId, filteredLogs, state.searchQuery);

    if (focusedSid) {
        const s = getSessionSummary(focusedSid);
        if (!s) {
            if (lastBarSig !== 'empty-focus') {
                lastBarSig = 'empty-focus';
                container.innerHTML = '';
            }
            return;
        }
        const sig = `focus|${state.currentLanguage}|${state.selectedSessionId}|${summarySigPart(s)}`;
        if (sig === lastBarSig && container.childElementCount > 0) return;
        lastBarSig = sig;

        const hitRate = computeCacheHitRate(s.inTokens, s.cachedTokens).toFixed(1);
        const scopeLabel = s.source === 'remote_db'
            ? (dict.sessionScopeRemote || (isZh ? '远端会话累计' : 'Remote session'))
            : s.source === 'db_30d'
                ? (dict.sessionScopeDb30d || (isZh ? '近30天全会话累计' : '30d full session'))
                : (dict.sessionScopeWindow || (isZh ? '当前窗口' : 'Current window'));
        const breakdown = s.source !== 'window' && (s.inputCost > 0 || s.outputCost > 0 || s.cachedCost > 0)
            ? (dict.sessionCostBreakdown || (isZh ? '输入 {in} · 输出 {out} · 缓存 {cache}' : 'In {in} · Out {out} · Cache {cache}'))
                .replace('{in}', formatSessionCost(s.inputCost))
                .replace('{out}', formatSessionCost(s.outputCost))
                .replace('{cache}', formatSessionCost(s.cachedCost))
            : '';
        const escSid = escapeHtml(s.sessionId);
        const timeSpanText = s.firstTimestamp && s.lastTimestamp ? `${escapeHtml(s.firstTimestamp)} ~ ${escapeHtml(s.lastTimestamp)}` : '';
        const clearBtnHtml = state.selectedSessionId
            ? `<button type="button" data-session-clear="1" class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-medium bg-white dark:bg-[#1a1f30] border border-primary/30 text-primary hover:bg-primary/10 transition-colors cursor-pointer"><span class="material-symbols-outlined text-[13px]">close</span><span>${escapeHtml(dict.sessionClearFilter || (isZh ? '查看全部会话' : 'All Sessions'))}</span></button>`
            : '';

        container.innerHTML = `<div class="px-3 py-2.5 border-b border-primary/25 bg-primary/[0.04] dark:bg-primary/[0.08]">
  <div class="flex flex-wrap items-center justify-between gap-2 mb-2">
    <div class="flex flex-wrap items-center gap-2 min-w-0">
      <span class="inline-flex items-center gap-1 text-[10.5px] font-bold text-primary uppercase tracking-wider"><span class="material-symbols-outlined text-[14px]">forum</span><span>${escapeHtml(dict.sessionFocusTitle || (isZh ? '当前会话汇总' : 'Session Summary'))}</span></span>
      <span class="font-data-mono text-[11.5px] font-bold text-slate-800 dark:text-slate-100 bg-white/80 dark:bg-[#1a1f30] border border-outline-variant/40 px-2 py-0.5 rounded">${escSid}</span>
      <button type="button" data-session-copy="${escSid}" class="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded text-[10.5px] text-outline hover:text-primary hover:bg-primary/10 transition-colors cursor-pointer" title="${escapeHtml(dict.sessionCopyId || (isZh ? '复制会话 ID' : 'Copy session ID'))}"><span class="material-symbols-outlined text-[12px]">content_copy</span><span data-copy-label>${escapeHtml(dict.sessionCopyId || (isZh ? '复制' : 'Copy'))}</span></button>
      <span class="text-[10px] px-1.5 py-0.5 rounded bg-slate-200/70 dark:bg-white/10 text-slate-600 dark:text-slate-300 font-medium">${escapeHtml(scopeLabel)}</span>
      ${timeSpanText ? `<span class="text-[10px] text-outline font-data-mono">${timeSpanText}</span>` : ''}
    </div>
    ${clearBtnHtml}
  </div>
  <div class="grid grid-cols-2 lg:grid-cols-4 gap-2 text-[11px] font-data-mono">
    <div class="px-2.5 py-1.5 rounded-lg bg-white/75 dark:bg-[#1a1f30]/80 border border-outline-variant/30">
      <div class="text-[10px] font-sans text-outline mb-0.5">${escapeHtml(dict.sessionRequests || (isZh ? '请求次数' : 'Requests'))}</div>
      <div class="flex items-baseline gap-2 flex-wrap"><span class="text-[13px] font-bold text-slate-800 dark:text-white">${s.requestCount}</span><span class="text-[10px] text-emerald-600 dark:text-emerald-400">${escapeHtml(dict.sessionSuccessShort || (isZh ? '成功' : 'OK'))} ${s.successCount}</span>${s.errorCount > 0 ? `<span class="text-[10px] text-rose-500 font-semibold">${escapeHtml(dict.sessionErrorShort || (isZh ? '异常' : 'Err'))} ${s.errorCount}</span>` : ''}${s.compactCount > 0 ? `<span class="text-[10px] text-amber-600 dark:text-amber-400">${escapeHtml(dict.sessionCompactShort || (isZh ? '压缩' : 'Compact'))} ${s.compactCount}</span>` : ''}</div>
    </div>
    <div class="px-2.5 py-1.5 rounded-lg bg-white/75 dark:bg-[#1a1f30]/80 border border-outline-variant/30">
      <div class="text-[10px] font-sans text-outline mb-0.5">${escapeHtml(dict.sessionTotalCost || (isZh ? '消耗总金额' : 'Total Cost'))}</div>
      <div class="text-[13px] font-bold text-emerald-600 dark:text-emerald-400">${formatSessionCost(s.totalCost)}</div>
      ${breakdown ? `<div class="text-[9.5px] text-slate-500 dark:text-slate-400 truncate" title="${escapeHtml(breakdown)}">${escapeHtml(breakdown)}</div>` : ''}
    </div>
    <div class="px-2.5 py-1.5 rounded-lg bg-white/75 dark:bg-[#1a1f30]/80 border border-outline-variant/30">
      <div class="text-[10px] font-sans text-outline mb-0.5">${escapeHtml(dict.sessionTotalTokens || (isZh ? '消耗总 Token' : 'Total Tokens'))}</div>
      <div class="text-[13px] font-bold text-primary dark:text-primary-fixed-dim" title="${s.totalTokens.toLocaleString()}">${formatTokenCount(s.totalTokens, { lang })}</div>
      <div class="text-[9.5px] text-slate-500 dark:text-slate-400">↑ ${formatTokenCount(s.inTokens, { lang })} · ↓ ${formatTokenCount(s.outTokens, { lang })}</div>
    </div>
    <div class="px-2.5 py-1.5 rounded-lg bg-white/75 dark:bg-[#1a1f30]/80 border border-outline-variant/30">
      <div class="text-[10px] font-sans text-outline mb-0.5">${escapeHtml(dict.sessionCacheHit || (isZh ? '缓存命中' : 'Cache Hit'))}</div>
      <div class="flex items-baseline gap-2 flex-wrap"><span class="text-[13px] font-bold text-purple-600 dark:text-purple-400">${hitRate}%</span><span class="text-[10px] text-slate-600 dark:text-slate-300" title="${s.cachedTokens.toLocaleString()}">${formatTokenCount(s.cachedTokens, { lang })}</span><span class="text-[9.5px] text-outline">(${s.hitCount}${isZh ? '次' : ' hits'})</span></div>
    </div>
  </div>
</div>`;
        return;
    }

    const sourceLogs = filteredLogs.length > 0 ? filteredLogs : allLogs;
    const activeIds = collectUniqueSessionIds(sourceLogs).slice(0, MAX_SESSION_CHIPS);
    const items: SessionSummary[] = [];
    for (const sid of activeIds) {
        const s = getSessionSummary(sid);
        if (s) items.push(s);
    }

    if (items.length === 0) {
        if (lastBarSig !== 'empty-list') {
            lastBarSig = 'empty-list';
            container.innerHTML = '';
        }
        return;
    }

    const sig = `list|${state.currentLanguage}|${items.map(summarySigPart).join(',')}`;
    if (sig === lastBarSig && container.childElementCount > 0) return;
    lastBarSig = sig;

    const titleTmpl = dict.sessionSummaryBarTitle || (isZh ? '按会话消耗汇总 ({n} 个会话 · 近30天累计)' : 'Session Summary ({n} sessions · 30d total)');
    const totalShort = escapeHtml(dict.sessionTotalShort || (isZh ? '总' : 'Tot'));
    const cacheShort = escapeHtml(dict.sessionCacheShort || (isZh ? '缓' : 'C'));
    const chips = items.map(s => {
        const escSid = escapeHtml(s.sessionId);
        const hitRate = computeCacheHitRate(s.inTokens, s.cachedTokens).toFixed(1);
        const tip = escapeHtml(buildSessionTooltip(s, isZh));
        return `<button type="button" data-session-select="${escSid}" class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md bg-slate-100/80 dark:bg-white/[0.04] hover:bg-primary/10 hover:border-primary/40 border border-outline-variant/40 text-[11px] font-data-mono whitespace-nowrap transition-colors cursor-pointer" title="${tip}"><span class="font-semibold text-slate-800 dark:text-slate-100">${escSid}</span><span class="text-slate-400 dark:text-slate-500">×${s.requestCount}</span><span class="text-slate-300 dark:text-slate-600">·</span><span class="font-bold text-emerald-600 dark:text-emerald-400">${formatSessionCost(s.totalCost)}</span><span class="text-slate-300 dark:text-slate-600">·</span><span class="text-primary dark:text-primary-fixed-dim">${totalShort} ${formatTokenCount(s.totalTokens, { lang })}</span><span class="text-slate-300 dark:text-slate-600">·</span><span class="text-purple-600 dark:text-purple-400 font-semibold">${hitRate}%</span><span class="text-slate-500 dark:text-slate-400">(${cacheShort} ${formatTokenCount(s.cachedTokens, { lang })})</span></button>`;
    }).join('');

    container.innerHTML = `<div class="px-3 py-2 border-b border-outline-variant/30 bg-slate-50/40 dark:bg-white/[0.015]"><div class="text-[10px] font-bold text-outline dark:text-outline-variant/80 uppercase tracking-wider mb-1.5">${escapeHtml(titleTmpl.replace('{n}', String(items.length)))}</div><div class="flex flex-wrap items-center gap-1.5">${chips}</div></div>`;
}
