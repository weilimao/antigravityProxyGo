/**
 * dashboardSessionStats.ts: 请求日志按会话维度消耗汇总与逐行累计进度模块。
 *
 * 职责:
 *   1. 纯函数: 会话内存兜底聚合、DB/内存合并防低估、金额分级格式化、缓存命中率计算、
 *      聚焦会话判定、逐行累计进度倒推 (RowSessionProgress) 与 Tooltip 拼装;
 *   2. 按需拉取: 仅当 statsRev 变更或出现未缓存新会话时通过 stats:session-summary IPC 查询 SQLite 30 天全量会话汇总,
 *      空闲期零 IPC; 若 DB 异步入库尚落后于内存环, 对同一 rev 最多触发 1 次 400ms 补拉;
 *   3. 顶部汇总条渲染已拆出至 dashboardSessionBar.ts，此处仅做 re-export 保持导入兼容。
 */

import { ipcRenderer } from '../shared/ipc';
import state from './dashboardState';
import { resetSessionSummaryBarSig } from './dashboardSessionBar';

export type SessionSummarySource = 'db_30d' | 'remote_db' | 'window';

export interface SessionSummary {
    sessionId: string;
    requestCount: number;
    successCount: number;
    errorCount: number;
    hitCount: number;
    compactCount: number;
    inTokens: number;
    outTokens: number;
    totalTokens: number;
    cachedTokens: number;
    totalCost: number;
    inputCost: number;
    outputCost: number;
    cachedCost: number;
    firstTimestamp: string;
    lastTimestamp: string;
    source: SessionSummarySource;
}

export interface RowSessionProgress {
    sessionId: string;
    seqIndex: number;        // 截至本条是该会话第几次请求（如 118、117、116）
    totalRequests: number;   // 该会话当前总请求次数（如 118）
    cumInTokens: number;
    cumOutTokens: number;
    cumTotalTokens: number;
    cumCachedTokens: number;
    cumCost: number;
    cumHitCount: number;
    summary: SessionSummary; // 该会话完整最新汇总
}

const DB_RETRY_DELAY_MS = 400;

function roundCost6(v: number): number {
    return Math.round(v * 1000000) / 1000000;
}

export function isValidSessionId(raw: unknown): raw is string {
    if (typeof raw !== 'string') return false;
    const trimmed = raw.trim();
    return trimmed.length > 0 && trimmed !== '-';
}

/**
 * formatSessionCost: 金额分级精度展示。
 * - cost === 0 或 cost >= 0.0001 -> 4 位小数 ($0.0000 / $1.2845)
 * - 0 < cost < 0.0001 -> 6 位小数 ($0.000042) 防止小额被截成 0
 */
export function formatSessionCost(cost: number): string {
    const val = typeof cost === 'number' && isFinite(cost) && cost > 0 ? cost : 0;
    if (val > 0 && val < 0.0001) {
        return `$${val.toFixed(6)}`;
    }
    return `$${val.toFixed(4)}`;
}

/**
 * computeCacheHitRate: 缓存命中率 (cachedTokens / inTokens * 100), 钳位至 [0, 100]。
 */
export function computeCacheHitRate(inTokens: number, cachedTokens: number): number {
    if (!inTokens || inTokens <= 0 || !cachedTokens || cachedTokens <= 0) return 0;
    return Math.min(100, (cachedTokens / inTokens) * 100);
}

/**
 * computeInMemorySessionSummaries: 基于原始未折叠请求日志数组做即时兜底聚合。
 * 注意: 不调用 mergeRetryRows, 真实反映每次请求消耗。
 */
export function computeInMemorySessionSummaries(logs: any[]): Record<string, SessionSummary> {
    const out: Record<string, SessionSummary> = {};
    if (!Array.isArray(logs) || logs.length === 0) return out;

    for (const log of logs) {
        if (!log || !isValidSessionId(log.sessionId)) continue;
        const sid = log.sessionId.trim();
        let entry = out[sid];
        if (!entry) {
            entry = {
                sessionId: sid,
                requestCount: 0,
                successCount: 0,
                errorCount: 0,
                hitCount: 0,
                compactCount: 0,
                inTokens: 0,
                outTokens: 0,
                totalTokens: 0,
                cachedTokens: 0,
                totalCost: 0,
                inputCost: 0,
                outputCost: 0,
                cachedCost: 0,
                firstTimestamp: '',
                lastTimestamp: '',
                source: 'window',
            };
            out[sid] = entry;
        }
        entry.requestCount += 1;
        const status = typeof log.statusCode === 'number' ? log.statusCode : 200;
        if (status >= 400) {
            entry.errorCount += 1;
        } else {
            entry.successCount += 1;
        }
        const cachedT = typeof log.cachedTokens === 'number' && log.cachedTokens > 0 ? log.cachedTokens : 0;
        const inT = typeof log.inTokens === 'number' && log.inTokens > 0 ? log.inTokens : 0;
        const outT = typeof log.outTokens === 'number' && log.outTokens > 0 ? log.outTokens : 0;
        if (log.cacheStatus === 'HIT' || cachedT > 0) {
            entry.hitCount += 1;
        }
        if (log.isCompact) {
            entry.compactCount += 1;
        }
        entry.inTokens += inT;
        entry.outTokens += outT;
        entry.totalTokens = entry.inTokens + entry.outTokens;
        entry.cachedTokens += cachedT;
        const cost = typeof log.cost === 'number' && isFinite(log.cost) ? log.cost : 0;
        entry.totalCost = roundCost6(entry.totalCost + cost);

        const ts = typeof log.timestamp === 'string' ? log.timestamp : '';
        if (ts) {
            if (!entry.lastTimestamp || ts > entry.lastTimestamp) entry.lastTimestamp = ts;
            if (!entry.firstTimestamp || ts < entry.firstTimestamp) entry.firstTimestamp = ts;
        }
    }

    return out;
}

/**
 * mergeSessionSummary: 合并后端 SQLite 全量摘要与前端内存兜底摘要。
 * 若 DB 异步落库尚未追平 (dbSummary.requestCount < memSummary.requestCount),
 * 当帧采用 memSummary 防低估并标记 needsRetry=true。
 */
export function mergeSessionSummary(
    dbSummary: Partial<SessionSummary> | null | undefined,
    memSummary: SessionSummary | null | undefined,
    dbScope: SessionSummarySource = 'db_30d'
): { summary: SessionSummary | null; needsRetry: boolean } {
    const hasDb = !!(dbSummary && typeof dbSummary.requestCount === 'number' && dbSummary.requestCount > 0);
    const hasMem = !!(memSummary && memSummary.requestCount > 0);

    if (!hasDb && !hasMem) return { summary: null, needsRetry: false };
    if (!hasDb && hasMem) return { summary: memSummary!, needsRetry: true };

    const normalizedDb: SessionSummary = {
        sessionId: dbSummary!.sessionId || memSummary?.sessionId || '',
        requestCount: dbSummary!.requestCount || 0,
        successCount: dbSummary!.successCount || 0,
        errorCount: dbSummary!.errorCount || 0,
        hitCount: dbSummary!.hitCount || 0,
        compactCount: dbSummary!.compactCount || 0,
        inTokens: dbSummary!.inTokens || 0,
        outTokens: dbSummary!.outTokens || 0,
        totalTokens: typeof dbSummary!.totalTokens === 'number'
            ? dbSummary!.totalTokens
            : (dbSummary!.inTokens || 0) + (dbSummary!.outTokens || 0),
        cachedTokens: dbSummary!.cachedTokens || 0,
        totalCost: dbSummary!.totalCost || 0,
        inputCost: dbSummary!.inputCost || 0,
        outputCost: dbSummary!.outputCost || 0,
        cachedCost: dbSummary!.cachedCost || 0,
        firstTimestamp: dbSummary!.firstTimestamp || memSummary?.firstTimestamp || '',
        lastTimestamp: dbSummary!.lastTimestamp || memSummary?.lastTimestamp || '',
        source: dbScope,
    };

    if (hasMem && normalizedDb.requestCount < memSummary!.requestCount) {
        return { summary: memSummary!, needsRetry: true };
    }

    return { summary: normalizedDb, needsRetry: false };
}

/**
 * resolveFocusedSessionId: 决定顶部汇总条是否进入「单会话聚焦横幅」模式。
 * 优先级: 显式选中的 selectedSessionId -> 搜索框非空且过滤结果仅含 1 个唯一有效会话 ID。
 */
export function resolveFocusedSessionId(
    selectedSessionId: string,
    filteredLogs: any[],
    searchQuery: string
): string {
    if (isValidSessionId(selectedSessionId)) {
        return selectedSessionId.trim();
    }
    if (!searchQuery || !searchQuery.trim() || !Array.isArray(filteredLogs) || filteredLogs.length === 0) {
        return '';
    }
    let onlySid = '';
    for (const log of filteredLogs) {
        if (!log || !isValidSessionId(log.sessionId)) continue;
        const sid = log.sessionId.trim();
        if (!onlySid) {
            onlySid = sid;
        } else if (onlySid !== sid) {
            return '';
        }
    }
    return onlySid;
}

/**
 * buildSessionTooltip: 生成会话 ID 单元格悬浮明细文案。
 */
export function buildSessionTooltip(summary: SessionSummary, isZh: boolean): string {
    const hitRate = computeCacheHitRate(summary.inTokens, summary.cachedTokens).toFixed(1);
    const scopeLabel = summary.source === 'remote_db'
        ? (isZh ? '远端会话累计' : 'Remote session')
        : summary.source === 'db_30d'
            ? (isZh ? '近30天全会话累计' : '30d full session')
            : (isZh ? '当前窗口' : 'Current window');
    const lines: string[] = [
        `${isZh ? '会话 ID' : 'Session ID'}: ${summary.sessionId} (${scopeLabel})`,
        `${isZh ? '请求次数' : 'Requests'}: ${summary.requestCount} (${isZh ? '成功' : 'OK'} ${summary.successCount} / ${isZh ? '异常' : 'Err'} ${summary.errorCount}${summary.compactCount > 0 ? ` / ${isZh ? '压缩' : 'Compact'} ${summary.compactCount}` : ''})`,
        `${isZh ? '消耗总金额' : 'Total Cost'}: ${formatSessionCost(summary.totalCost)}`,
    ];
    if (summary.source !== 'window' && (summary.inputCost > 0 || summary.outputCost > 0 || summary.cachedCost > 0)) {
        lines.push(`  ${isZh ? '输入' : 'In'}: ${formatSessionCost(summary.inputCost)} | ${isZh ? '输出' : 'Out'}: ${formatSessionCost(summary.outputCost)} | ${isZh ? '缓存' : 'Cache'}: ${formatSessionCost(summary.cachedCost)}`);
    }
    lines.push(`${isZh ? '总 Token' : 'Total Tokens'}: ${summary.totalTokens.toLocaleString()} (↑${summary.inTokens.toLocaleString()} / ↓${summary.outTokens.toLocaleString()})`);
    lines.push(`${isZh ? '缓存命中' : 'Cache Hit'}: ${hitRate}% (${summary.cachedTokens.toLocaleString()} Tokens · ${summary.hitCount}${isZh ? '次' : ' hits'})`);
    if (summary.firstTimestamp && summary.lastTimestamp) {
        lines.push(`${isZh ? '时间跨度' : 'Time Span'}: ${summary.firstTimestamp} ~ ${summary.lastTimestamp}`);
    }
    lines.push(isZh ? '点击按此会话筛选并置顶汇总' : 'Click to filter by this session');
    return lines.join('\n');
}

/**
 * computeRowSessionProgressMap: 从最新 (index 0) 到最早 (length - 1) 单次 O(N) 倒推每条请求
 * 截至该条完成时的累计会话进度（请求序号、累计金额、累计总 Token、累计缓存 Token 与命中次数）。
 */
export function computeRowSessionProgressMap(
    allRequests: any[],
    getSummary: (sid: string) => SessionSummary | null
): { byId: Map<string, RowSessionProgress>; byRef: WeakMap<object, RowSessionProgress> } {
    const byId = new Map<string, RowSessionProgress>();
    const byRef = new WeakMap<object, RowSessionProgress>();
    if (!Array.isArray(allRequests) || allRequests.length === 0) {
        return { byId, byRef };
    }

    interface Cursor {
        remReqs: number;
        remIn: number;
        remOut: number;
        remCached: number;
        remCost: number;
        remHits: number;
        summary: SessionSummary;
    }
    const cursors = new Map<string, Cursor>();

    for (const log of allRequests) {
        if (!log || typeof log !== 'object' || !isValidSessionId(log.sessionId)) continue;
        const sid = log.sessionId.trim();
        let cursor = cursors.get(sid);
        if (!cursor) {
            const summary = getSummary(sid);
            if (!summary) continue;
            cursor = {
                remReqs: summary.requestCount,
                remIn: summary.inTokens,
                remOut: summary.outTokens,
                remCached: summary.cachedTokens,
                remCost: summary.totalCost,
                remHits: summary.hitCount,
                summary,
            };
            cursors.set(sid, cursor);
        }

        const cumIn = Math.max(0, cursor.remIn);
        const cumOut = Math.max(0, cursor.remOut);
        const snap: RowSessionProgress = {
            sessionId: sid,
            seqIndex: Math.max(1, cursor.remReqs),
            totalRequests: cursor.summary.requestCount,
            cumInTokens: cumIn,
            cumOutTokens: cumOut,
            cumTotalTokens: cumIn + cumOut,
            cumCachedTokens: Math.min(cumIn, Math.max(0, cursor.remCached)),
            cumCost: Math.max(0, roundCost6(cursor.remCost)),
            cumHitCount: Math.max(0, cursor.remHits),
            summary: cursor.summary,
        };
        byRef.set(log, snap);
        if (typeof log.id === 'string' && log.id.length > 0) {
            byId.set(log.id, snap);
        }

        // 先快照再扣减本条贡献，供更早轮次使用
        const inT = typeof log.inTokens === 'number' && log.inTokens > 0 ? log.inTokens : 0;
        const outT = typeof log.outTokens === 'number' && log.outTokens > 0 ? log.outTokens : 0;
        const cachedT = typeof log.cachedTokens === 'number' && log.cachedTokens > 0 ? log.cachedTokens : 0;
        const costVal = typeof log.cost === 'number' && isFinite(log.cost) && log.cost > 0 ? log.cost : 0;
        cursor.remReqs -= 1;
        cursor.remIn -= inT;
        cursor.remOut -= outT;
        cursor.remCached -= cachedT;
        cursor.remCost = roundCost6(cursor.remCost - costVal);
        if (log.cacheStatus === 'HIT' || cachedT > 0) {
            cursor.remHits -= 1;
        }
    }

    return { byId, byRef };
}

/**
 * buildRowProgressTooltip: 顶部展示截至本条请求的累计进度，下方附完整整场会话汇总。
 */
export function buildRowProgressTooltip(progress: RowSessionProgress, isZh: boolean): string {
    const cumHitRate = computeCacheHitRate(progress.cumInTokens, progress.cumCachedTokens).toFixed(1);
    const lines: string[] = [
        isZh
            ? `截至本条请求进度（第 ${progress.seqIndex} / ${progress.totalRequests} 次）`
            : `Progress as of this request (#${progress.seqIndex} / ${progress.totalRequests})`,
        `${isZh ? '累计金额' : 'Cum Cost'}: ${formatSessionCost(progress.cumCost)}`,
        `${isZh ? '累计总 Token' : 'Cum Tokens'}: ${progress.cumTotalTokens.toLocaleString()} (↑${progress.cumInTokens.toLocaleString()} / ↓${progress.cumOutTokens.toLocaleString()})`,
        `${isZh ? '累计缓存命中' : 'Cum Cache Hit'}: ${cumHitRate}% (${progress.cumCachedTokens.toLocaleString()} Tokens · ${progress.cumHitCount}${isZh ? '次' : ' hits'})`,
        '────────────────────',
        buildSessionTooltip(progress.summary, isZh),
    ];
    return lines.join('\n');
}

// --- 运行时缓存与按需拉取 ---
let memSummaries: Record<string, SessionSummary> = {};
let dbSummaries: Record<string, SessionSummary> = {};
let dbScope: SessionSummarySource = 'db_30d';
let lastFetchSig = '';
let fetchToken = 0;
let retryTimer: ReturnType<typeof setTimeout> | null = null;
let lastRetriedRev = -1;
let rowProgressById = new Map<string, RowSessionProgress>();
let rowProgressByRef = new WeakMap<object, RowSessionProgress>();

export function getSessionSummary(sessionId: string | undefined | null): SessionSummary | null {
    if (!isValidSessionId(sessionId)) return null;
    const sid = sessionId.trim();
    const merged = mergeSessionSummary(dbSummaries[sid], memSummaries[sid], dbScope);
    return merged.summary;
}

export function rebuildRowSessionProgress(allRequests: any[]): void {
    const res = computeRowSessionProgressMap(allRequests, getSessionSummary);
    rowProgressById = res.byId;
    rowProgressByRef = res.byRef;
}

export function getRowSessionProgress(log: any): RowSessionProgress | null {
    if (!log || typeof log !== 'object') return null;
    const lookupId = (typeof log.__progressLogId === 'string' && log.__progressLogId.length > 0)
        ? log.__progressLogId
        : (typeof log.id === 'string' && log.id.length > 0 ? log.id : '');
    if (lookupId) {
        const hit = rowProgressById.get(lookupId);
        if (hit) return hit;
    }
    return rowProgressByRef.get(log) || null;
}

export function collectUniqueSessionIds(logs: any[]): string[] {
    const seen = new Set<string>();
    const ids: string[] = [];
    if (!Array.isArray(logs)) return ids;
    for (const log of logs) {
        if (!log || !isValidSessionId(log.sessionId)) continue;
        const sid = log.sessionId.trim();
        if (!seen.has(sid)) {
            seen.add(sid);
            ids.push(sid);
        }
    }
    return ids;
}

export function syncSessionSummariesForLogs(allRequests: any[], onUpdated: () => void): void {
    memSummaries = computeInMemorySessionSummaries(allRequests);
    rebuildRowSessionProgress(allRequests);
    const ids = collectUniqueSessionIds(allRequests);
    if (ids.length === 0) return;

    const sortedKey = ids.slice().sort().join(',');
    const rev = state.statsRev || 0;
    const modeKey = state.isRemoteMode ? 'remote' : 'local';
    const sig = `${rev}|${modeKey}|${sortedKey}`;
    if (sig === lastFetchSig) return;
    lastFetchSig = sig;

    const reqToken = ++fetchToken;
    ipcRenderer.invoke('stats:session-summary', ids).then((res: any) => {
        if (reqToken !== fetchToken || !res || typeof res !== 'object') return;
        const scope: SessionSummarySource = res.scope === 'remote_db' ? 'remote_db' : 'db_30d';
        const incoming = res.summaries && typeof res.summaries === 'object' ? res.summaries : {};
        dbScope = scope;

        let needsRetry = false;
        const nextDb: Record<string, SessionSummary> = { ...dbSummaries };
        for (const sid of ids) {
            if (incoming[sid]) {
                nextDb[sid] = incoming[sid];
            }
            const merged = mergeSessionSummary(nextDb[sid], memSummaries[sid], scope);
            if (merged.needsRetry) {
                needsRetry = true;
            }
        }
        dbSummaries = nextDb;
        rebuildRowSessionProgress(state.allRequests);
        resetSessionSummaryBarSig();
        onUpdated();

        if (needsRetry && lastRetriedRev !== rev) {
            lastRetriedRev = rev;
            if (retryTimer) clearTimeout(retryTimer);
            retryTimer = setTimeout(() => {
                retryTimer = null;
                if (lastFetchSig === sig) {
                    lastFetchSig = '';
                    syncSessionSummariesForLogs(state.allRequests, onUpdated);
                }
            }, DB_RETRY_DELAY_MS);
        }
    }).catch(() => {
        // DB 失败时保留内存兜底汇总，重置 sig 允许下次状态变更重试
        if (reqToken === fetchToken && lastFetchSig === sig) {
            lastFetchSig = '';
        }
    });
}

export function toggleSessionSelection(sessionId: string, onRender?: () => void): void {
    const sid = (sessionId || '').trim();
    if (!sid || sid === '-') return;
    state.selectedSessionId = state.selectedSessionId === sid ? '' : sid;
    state.currentPage = 1;
    resetSessionSummaryBarSig();
    if (onRender) onRender();
}

export function clearSessionSelection(onRender?: () => void): void {
    if (!state.selectedSessionId) return;
    state.selectedSessionId = '';
    state.currentPage = 1;
    resetSessionSummaryBarSig();
    if (onRender) onRender();
}

export { renderSessionSummaryBar, resetSessionSummaryBarSig } from './dashboardSessionBar';
