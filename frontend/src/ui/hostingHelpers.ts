import type { HostingTask } from '../types/hosting';

export function formatHostingSchedule(task: HostingTask): string {
  if (task.scheduleType === 'daily') {
    return `每天 ${task.dailyTime || '02:00'}`;
  }
  const mins = Math.max(1, Math.round((task.intervalSeconds || 3600) / 60));
  if (mins >= 60 && mins % 60 === 0) {
    return `每 ${mins / 60} 小时`;
  }
  return `每 ${mins} 分钟`;
}

export function formatHostingTime(raw?: string | null): string {
  if (!raw) return '-';
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return raw;
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

export function statusBadgeClass(status: string): string {
  switch (status) {
    case 'running':
    case 'dispatched':
      return 'bg-blue-500/10 text-blue-600 dark:text-blue-400 border-blue-500/25';
    case 'waiting':
      return 'bg-amber-500/10 text-amber-600 dark:text-amber-400 border-amber-500/25';
    case 'success':
    case 'completed':
      return 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border-emerald-500/25';
    case 'paused':
    case 'stopped':
    case 'cancelled':
      return 'bg-slate-500/10 text-slate-600 dark:text-slate-300 border-slate-500/25';
    case 'skipped':
      return 'bg-amber-500/10 text-amber-600 dark:text-amber-400 border-amber-500/25';
    case 'failed':
      return 'bg-red-500/10 text-red-600 dark:text-red-400 border-red-500/25';
    default:
      return 'bg-slate-500/10 text-slate-500 border-slate-500/20';
  }
}

export function statusText(status: string): string {
  switch (status) {
    case 'running':
      return '执行中';
    case 'dispatched':
      return '已派发';
    case 'waiting':
      return '等待确认';
    case 'success':
    case 'completed':
      return '已完成';
    case 'paused':
    case 'stopped':
    case 'cancelled':
      return '已暂停';
    case 'skipped':
      return '已跳过';
    case 'failed':
      return '失败';
    default:
      return '待调度';
  }
}
