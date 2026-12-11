/**
 * quotaPercentUtils 配额百分比提取与格式化纯函数工具：
 * 供单账号配额进度条 (quotaBarsRenderer) 与聚合额度汇总面板 (aggregateQuotaUI) 共用。
 */

export interface QuotaPercentBucket {
    remainingFraction?: number;
    remainPercent?: number;
}

/**
 * 从配额桶提取 [0, 100] 区间内的精确剩余百分比数值。
 * 优先使用后端透传的高精度 remainingFraction * 100；仅当其不可用
 * （或仅提供 remainPercent > 0 的测试桩对象）时回退至 remainPercent。
 */
export function resolveBucketPercent(bucket: QuotaPercentBucket | null | undefined): number {
    if (!bucket) return 0;
    const frac = bucket.remainingFraction;
    const pct = bucket.remainPercent;
    let raw = 0;

    if (
        typeof frac === 'number' &&
        Number.isFinite(frac) &&
        !(frac === 0 && typeof pct === 'number' && Number.isFinite(pct) && pct > 0)
    ) {
        raw = frac * 100;
    } else if (typeof pct === 'number' && Number.isFinite(pct)) {
        raw = pct;
    }

    return Math.max(0, Math.min(100, raw));
}

/**
 * 将百分比数值格式化为展示文本（不含 % 符号）：
 * 四舍五入保留两位小数；若结果等价于整数（以 .00 结尾），则仅显示整数（如 100、57、0），
 * 否则保留两位小数（如 99.17、96.70、89.88）。
 */
export function formatQuotaPercent(percent: number): string {
    const clamped = Number.isFinite(percent) ? Math.max(0, Math.min(100, percent)) : 0;
    const fixed = clamped.toFixed(2);
    return fixed.endsWith('.00') ? fixed.slice(0, -3) : fixed;
}
