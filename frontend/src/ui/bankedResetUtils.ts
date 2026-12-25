/**
 * bankedResetUtils: Antigravity 官方「储备重置 (Banked Resets)」纯函数计算层。
 * 无 DOM/Vue 依赖，负责排序、覆盖范围匹配、≥20% 防浪费阈值判定、到期计算、
 * 不可用原因映射与 RFC 4122 UUIDv4 幂等 requestId 生成，逻辑与官方客户端 $Sc/YSc/cTc/eTc 对齐。
 */

export interface BankedQuotaReset {
    resetId: string;
    displayLabel?: string;
    expireTime?: string;
    claimable: boolean;
    ineligibleReason?: string;
    remainingCount: number;
    bucketIds?: string[];
}

export interface QuotaBucketLike {
    bucketId?: string;
    modelId?: string;
    group?: string;
    remainingFraction?: number;
    remainPercent?: number;
}

export interface BankedResetExpiryInfo {
    dateText: string;
    daysLeft: number;
    isExpiringSoon: boolean;
}

export type BankedResetCardState = 'claimable' | 'ineligible' | 'empty';

export interface BankedResetCardSummary {
    state: BankedResetCardState;
    totalCount: number;
    primaryReset: BankedQuotaReset | null;
    nextClaimable: BankedQuotaReset | null;
    sorted: BankedQuotaReset[];
}

const EXPIRING_SOON_MS = 48 * 60 * 60 * 1000; // 48 小时，与官方 1728E5 一致
const DAY_MS = 24 * 60 * 60 * 1000;

function parseExpireTimeMs(expireTime?: string): number {
    if (!expireTime || typeof expireTime !== 'string') {
        return Number.POSITIVE_INFINITY;
    }
    const ms = Date.parse(expireTime);
    return Number.isNaN(ms) ? Number.POSITIVE_INFINITY : ms;
}

/**
 * 过滤掉无效/次数归零的重置券，并按「最快过期优先 + resetId 升序」稳定排序。
 */
export function sortBankedResets(resets: BankedQuotaReset[] | null | undefined): BankedQuotaReset[] {
    if (!Array.isArray(resets) || resets.length === 0) {
        return [];
    }
    return resets
        .filter(r => r && typeof r.resetId === 'string' && r.resetId.trim() !== '' && Number(r.remainingCount) > 0)
        .slice()
        .sort((a, b) => {
            const ta = parseExpireTimeMs(a.expireTime);
            const tb = parseExpireTimeMs(b.expireTime);
            if (ta !== tb) {
                return ta < tb ? -1 : 1;
            }
            return a.resetId < b.resetId ? -1 : a.resetId > b.resetId ? 1 : 0;
        });
}

/**
 * 统计账号当前可用的储备重置总次数。
 */
export function getTotalBankedResetCount(resets: BankedQuotaReset[] | null | undefined): number {
    return sortBankedResets(resets).reduce((sum, item) => sum + Math.max(0, Math.floor(Number(item.remainingCount) || 0)), 0);
}

/**
 * 选出优先级最高（最快过期）且当前处于 claimable === true 的重置券。
 */
export function findNextClaimableReset(resets: BankedQuotaReset[] | null | undefined): BankedQuotaReset | null {
    const sorted = sortBankedResets(resets);
    return sorted.find(r => r.claimable === true) || null;
}

/**
 * 统一归类单账号卡片的储备重置展示态：
 * - claimable: 存在可立即兑换的有效重置券
 * - ineligible: 存在有效重置券但当前全部不满足兑换条件
 * - empty: 官方未发放或所有重置券剩余次数已归零
 */
export function resolveBankedResetCardSummary(resets: BankedQuotaReset[] | null | undefined): BankedResetCardSummary {
    const sorted = sortBankedResets(resets);
    const totalCount = getTotalBankedResetCount(sorted);
    if (sorted.length === 0 || totalCount <= 0) {
        return {
            state: 'empty',
            totalCount: 0,
            primaryReset: null,
            nextClaimable: null,
            sorted: [],
        };
    }

    const nextClaimable = sorted.find(r => r.claimable === true) || null;
    if (nextClaimable) {
        return {
            state: 'claimable',
            totalCount,
            primaryReset: nextClaimable,
            nextClaimable,
            sorted,
        };
    }

    return {
        state: 'ineligible',
        totalCount,
        primaryReset: sorted[0],
        nextClaimable: null,
        sorted,
    };
}

/**
 * 汇总所有有效重置券覆盖的 bucketId 集合，用于标记配额分组「适用储备重置」。
 */
export function getCoveredBucketIdSet(resets: BankedQuotaReset[] | null | undefined): Set<string> {
    const set = new Set<string>();
    for (const r of sortBankedResets(resets)) {
        if (Array.isArray(r.bucketIds)) {
            for (const bid of r.bucketIds) {
                const trimmed = String(bid || '').trim();
                if (trimmed) {
                    set.add(trimmed);
                }
            }
        }
    }
    return set;
}

/**
 * 根据重置券 bucketIds 匹配账号当前配额桶，解析出受覆盖的配额分组显示名列表。
 */
export function getCoverageGroupNames(
    bucketIds: string[] | undefined,
    buckets: QuotaBucketLike[] | null | undefined
): string[] {
    if (!Array.isArray(bucketIds) || bucketIds.length === 0 || !Array.isArray(buckets) || buckets.length === 0) {
        return [];
    }
    const idSet = new Set(bucketIds.map(id => String(id || '').trim()).filter(Boolean));
    const groups: string[] = [];
    const seen = new Set<string>();
    for (const b of buckets) {
        const bid = String(b?.bucketId || '').trim();
        if (!bid || !idSet.has(bid)) {
            continue;
        }
        const label = String(b.group || b.modelId || '').trim();
        if (label && !seen.has(label)) {
            seen.add(label);
            groups.push(label);
        }
    }
    return groups;
}

/**
 * 判定受覆盖配额桶是否全部仍有 >= threshold（默认 20%）的剩余配额，
 * 用于在二次确认弹窗展示防浪费警示（对齐官方客户端 YSc 逻辑）。
 */
export function hasQuotaToSpare(
    bucketIds: string[] | undefined,
    buckets: QuotaBucketLike[] | null | undefined,
    threshold: number = 0.2
): boolean {
    if (!Array.isArray(bucketIds) || bucketIds.length === 0 || !Array.isArray(buckets) || buckets.length === 0) {
        return false;
    }
    const fractionById = new Map<string, number>();
    for (const b of buckets) {
        const bid = String(b?.bucketId || '').trim();
        if (!bid) continue;
        if (typeof b.remainingFraction === 'number' && Number.isFinite(b.remainingFraction)) {
            fractionById.set(bid, b.remainingFraction);
        } else if (typeof b.remainPercent === 'number' && Number.isFinite(b.remainPercent)) {
            fractionById.set(bid, b.remainPercent / 100);
        }
    }
    if (fractionById.size === 0) {
        return false;
    }
    return bucketIds.every(rawId => {
        const bid = String(rawId || '').trim();
        if (!bid) return false;
        const frac = fractionById.get(bid);
        return frac !== undefined && frac >= threshold;
    });
}

/**
 * 计算到期日期文本与临期状态（48 小时内到期标为 isExpiringSoon）。
 */
export function formatBankedResetExpiry(
    expireTime: string | undefined,
    nowMs: number = Date.now(),
    isZH: boolean = true
): BankedResetExpiryInfo | null {
    const expireMs = parseExpireTimeMs(expireTime);
    if (!Number.isFinite(expireMs)) {
        return null;
    }
    const diffMs = expireMs - nowMs;
    const daysLeft = Math.max(Math.ceil(diffMs / DAY_MS), 0);
    const d = new Date(expireMs);
    const pad = (n: number) => String(n).padStart(2, '0');
    const dateText = isZH
        ? `${d.getMonth() + 1}月${d.getDate()}日`
        : `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
    return {
        dateText,
        daysLeft,
        isExpiringSoon: diffMs > 0 && diffMs <= EXPIRING_SOON_MS,
    };
}

/**
 * 将后端规整后的 ineligibleReason 映射为中英文提示文案。
 */
export function getIneligibleReasonText(
    reason: string | undefined,
    isZH: boolean,
    dict?: Record<string, string>
): string {
    const normalized = String(reason || '').trim().toUpperCase();
    if (normalized === 'USAGE_BELOW_THRESHOLD' || normalized.endsWith('_USAGE_BELOW_THRESHOLD')) {
        return dict?.bankedResetReasonBelowThreshold || (isZH
            ? '当前用量无需重置（适用限额已达到 100%）'
            : 'Usage currently does not need a reset (covered limits are at 100%).');
    }
    if (normalized === 'PLAN_MANAGER_ONLY' || normalized.endsWith('_PLAN_MANAGER_ONLY')) {
        return dict?.bankedResetReasonPlanManagerOnly || (isZH
            ? '只有 Google One 家庭方案管理员才能兑换储备重置'
            : 'Only your Google One family plan manager can redeem banked resets.');
    }
    return dict?.bankedResetReasonUnavailable || (isZH
        ? '当前暂时无法使用储备重置'
        : 'Banked resets cannot be used right now.');
}

/**
 * 获取展示名称（空值回退为官方默认「Gemini 配额重置」）。
 */
export function getBankedResetDisplayName(
    reset: BankedQuotaReset,
    isZH: boolean,
    dict?: Record<string, string>
): string {
    const label = String(reset.displayLabel || '').trim();
    if (label) return label;
    return dict?.bankedResetDefaultName || (isZH ? 'Gemini 配额重置' : 'Gemini quota reset');
}

/**
 * 生成标准 RFC 4122 UUIDv4 幂等 requestId（对齐官方 crypto.randomUUID）。
 */
export function generateIdempotentRequestId(): string {
    const cryptoObj = (globalThis as any).crypto;
    if (cryptoObj && typeof cryptoObj.randomUUID === 'function') {
        return cryptoObj.randomUUID();
    }
    const bytes = new Uint8Array(16);
    if (cryptoObj && typeof cryptoObj.getRandomValues === 'function') {
        cryptoObj.getRandomValues(bytes);
    } else {
        for (let i = 0; i < 16; i++) {
            bytes[i] = Math.floor(Math.random() * 256);
        }
    }
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    const hex = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('');
    return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
