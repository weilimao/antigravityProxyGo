import type {
  ConversationTimePreset,
  ProjectBreakdownItem,
  SelectionItemMeta,
} from '../types/conversations';

const DAY_MS = 24 * 60 * 60 * 1000;

function parseLocalDateBoundary(dateStr: string, endOfDay: boolean): string {
  const trimmed = (dateStr || '').trim();
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(trimmed);
  if (!match) return '';
  const year = Number(match[1]);
  const month = Number(match[2]) - 1;
  const day = Number(match[3]);
  const dt = endOfDay
    ? new Date(year, month, day, 23, 59, 59, 999)
    : new Date(year, month, day, 0, 0, 0, 0);
  if (Number.isNaN(dt.getTime())) return '';
  return dt.toISOString();
}

/**
 * 将前端时间快捷预设或自定义起止日期转换为精确 RFC3339 (UTC ISO) 起止时间戳。
 */
export function resolveTimePresetRange(
  preset: ConversationTimePreset,
  customStartDate = '',
  customEndDate = '',
  now: Date = new Date()
): { startTime: string; endTime: string } {
  const nowMs = now.getTime();
  switch (preset) {
    case 'today': {
      const start = new Date(now.getFullYear(), now.getMonth(), now.getDate(), 0, 0, 0, 0);
      return { startTime: start.toISOString(), endTime: '' };
    }
    case 'last7d':
      return { startTime: new Date(nowMs - 7 * DAY_MS).toISOString(), endTime: '' };
    case 'last30d':
      return { startTime: new Date(nowMs - 30 * DAY_MS).toISOString(), endTime: '' };
    case 'older7d':
      return { startTime: '', endTime: new Date(nowMs - 7 * DAY_MS).toISOString() };
    case 'older30d':
      return { startTime: '', endTime: new Date(nowMs - 30 * DAY_MS).toISOString() };
    case 'older90d':
      return { startTime: '', endTime: new Date(nowMs - 90 * DAY_MS).toISOString() };
    case 'custom': {
      let startTime = parseLocalDateBoundary(customStartDate, false);
      let endTime = parseLocalDateBoundary(customEndDate, true);
      if (startTime && endTime && startTime > endTime) {
        const swappedStart = parseLocalDateBoundary(customEndDate, false);
        const swappedEnd = parseLocalDateBoundary(customStartDate, true);
        startTime = swappedStart;
        endTime = swappedEnd;
      }
      return { startTime, endTime };
    }
    case 'all':
    default:
      return { startTime: '', endTime: '' };
  }
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let val = bytes;
  let idx = 0;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  if (idx === 0) return `${Math.round(val)} B`;
  if (val >= 100) return `${val.toFixed(1)} ${units[idx]}`;
  return `${val.toFixed(2)} ${units[idx]}`;
}

export function formatConversationTime(raw?: string | null): string {
  if (!raw) return '-';
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return raw;
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function formatRelativeTime(raw?: string | null, lang = 'zh', now: Date = new Date()): string {
  if (!raw) return '-';
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return raw;
  const diffSec = Math.floor((now.getTime() - d.getTime()) / 1000);
  if (diffSec < 60) {
    return lang === 'en' ? 'just now' : '刚刚';
  }
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) {
    return lang === 'en' ? `${diffMin}m ago` : `${diffMin} 分钟前`;
  }
  const diffHour = Math.floor(diffMin / 60);
  if (diffHour < 24) {
    return lang === 'en' ? `${diffHour}h ago` : `${diffHour} 小时前`;
  }
  const diffDay = Math.floor(diffHour / 24);
  if (diffDay < 30) {
    return lang === 'en' ? `${diffDay}d ago` : `${diffDay} 天前`;
  }
  const diffMonth = Math.floor(diffDay / 30);
  return lang === 'en' ? `${diffMonth}mo ago` : `${diffMonth} 个月前`;
}

export function runStateLabel(runState: string, lang = 'zh'): string {
  switch (runState) {
    case 'RUN_STATE_RUNNING':
      return lang === 'en' ? 'Running' : '运行中';
    case 'RUN_STATE_CANCELLING':
      return lang === 'en' ? 'Cancelling' : '中止中';
    case 'RUN_STATE_IDLE':
    default:
      return lang === 'en' ? 'Idle' : '空闲';
  }
}

export function runStateBadgeClass(runState: string): string {
  switch (runState) {
    case 'RUN_STATE_RUNNING':
      return 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border-emerald-500/25';
    case 'RUN_STATE_CANCELLING':
      return 'bg-amber-500/10 text-amber-600 dark:text-amber-400 border-amber-500/25';
    case 'RUN_STATE_IDLE':
    default:
      return 'bg-slate-500/10 text-slate-600 dark:text-slate-300 border-slate-500/20';
  }
}

export interface SelectionSummary {
  count: number;
  runningCount: number;
  pinnedCount: number;
  estimatedBytes: number;
  breakdown: ProjectBreakdownItem[];
}

/**
 * 基于已知条目元数据汇总当前选中 ID 集合的体积、运行态计数、置顶数及所属项目分布。
 */
export function computeSelectionSummary(
  selectedIds: Iterable<string>,
  knownItemsById: Map<string, SelectionItemMeta>
): SelectionSummary {
  let count = 0;
  let runningCount = 0;
  let pinnedCount = 0;
  let estimatedBytes = 0;
  const breakdownMap = new Map<string, ProjectBreakdownItem>();

  for (const id of selectedIds) {
    if (!id) continue;
    count++;
    const item = knownItemsById.get(id);
    if (!item) continue;
    if (item.isRunning) runningCount++;
    if (item.pinned) pinnedCount++;
    estimatedBytes += item.sizeBytes || 0;

    const key = item.projectKey || '__unknown__';
    const existing = breakdownMap.get(key);
    if (existing) {
      existing.count++;
      existing.sizeBytes += item.sizeBytes || 0;
    } else {
      breakdownMap.set(key, {
        projectKey: key,
        projectName: item.projectName || key,
        count: 1,
        sizeBytes: item.sizeBytes || 0,
      });
    }
  }

  const breakdown = Array.from(breakdownMap.values()).sort(
    (a, b) => b.count - a.count || b.sizeBytes - a.sizeBytes
  );

  return { count, runningCount, pinnedCount, estimatedBytes, breakdown };
}
