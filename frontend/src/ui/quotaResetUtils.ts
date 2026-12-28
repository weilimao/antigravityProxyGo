/**
 * quotaResetUtils 配额重置时间展示纯函数工具：
 * 供单账号配额进度条 (quotaBarsRenderer) 在相对倒计时后追加具体本地刷新时间点与悬停完整时间。
 * 无 DOM/Vue 依赖，支持注入 nowMs 以保证单元测试确定性。
 */

export interface QuotaResetDisplay {
    text: string;
    title: string;
}

export interface QuotaResetDict {
    resetStatus?: string;
    resetTimeMinutes?: string;
    resetTimeHours?: string;
    resetTimeDays?: string;
    absoluteResetTime?: string;
}

function padTwo(num: number): string {
    return String(num).padStart(2, '0');
}

function formatAbsoluteResetClock(target: Date, now: Date, isZH: boolean): string {
    const timePart = `${padTwo(target.getHours())}:${padTwo(target.getMinutes())}`;
    const isToday =
        now.getFullYear() === target.getFullYear() &&
        now.getMonth() === target.getMonth() &&
        now.getDate() === target.getDate();
    if (isToday) {
        return isZH ? `今天 ${timePart}` : `Today ${timePart}`;
    }
    const month = target.getMonth() + 1;
    const day = target.getDate();
    return isZH ? `${month}月${day}日 ${timePart}` : `${month}/${day} ${timePart}`;
}

/**
 * 格式化配额桶重置时间，返回主展示文案与完整本地时间 tooltip。
 * - 空值返回 null
 * - 非法日期字符串返回原始字符串且 title 为空，避免出现 NaN
 * - 已过期/到达重置时间仅返回 resetStatus，悬停 title 仍保留完整本地时间
 * - 未来时间在相对倒计时后追加具体刷新时间点（当天显示“今天 HH:mm”，非当天显示“M月D日 HH:mm”）
 */
export function formatQuotaResetDisplay(
    resetTime: string | number | Date | null | undefined,
    dict: QuotaResetDict | null | undefined,
    isZH: boolean,
    nowMs: number = Date.now()
): QuotaResetDisplay | null {
    if (resetTime === null || resetTime === undefined || resetTime === '') {
        return null;
    }
    if (typeof resetTime === 'string' && resetTime.trim() === '') {
        return null;
    }

    const d = dict || {};
    const target = resetTime instanceof Date ? resetTime : new Date(resetTime);
    const resetMs = target.getTime();
    if (!Number.isFinite(resetMs)) {
        return { text: String(resetTime), title: '' };
    }

    const fullLocal = target.toLocaleString(isZH ? 'zh-CN' : 'en-US');
    const titleTemplate = d.absoluteResetTime || (isZH ? '重置时间: {time}' : 'Reset Time: {time}');
    const title = titleTemplate.replace('{time}', fullLocal);

    const diffMs = resetMs - nowMs;
    if (diffMs <= 0) {
        return {
            text: d.resetStatus || (isZH ? '已重置' : 'Reset'),
            title,
        };
    }

    const diffMins = Math.round(diffMs / 60000);
    let relativeText: string;
    if (diffMins < 60) {
        relativeText = (d.resetTimeMinutes || (isZH ? '{minutes}分钟后重置' : 'Resets in {minutes}m'))
            .replace('{minutes}', String(diffMins));
    } else {
        const diffHours = Math.floor(diffMins / 60);
        const remMins = diffMins % 60;
        if (diffHours < 24) {
            relativeText = (d.resetTimeHours || (isZH ? '{hours}小时{minutes}分钟后重置' : 'Resets in {hours}h {minutes}m'))
                .replace('{hours}', String(diffHours))
                .replace('{minutes}', String(remMins));
        } else {
            const diffDays = Math.floor(diffHours / 24);
            const remHours = diffHours % 24;
            relativeText = (d.resetTimeDays || (isZH ? '{days}天{hours}小时后重置' : 'Resets in {days}d {hours}h'))
                .replace('{days}', String(diffDays))
                .replace('{hours}', String(remHours));
        }
    }

    const absText = formatAbsoluteResetClock(target, new Date(nowMs), isZH);
    const text = isZH ? `${relativeText}（${absText}）` : `${relativeText} (${absText})`;
    return { text, title };
}
