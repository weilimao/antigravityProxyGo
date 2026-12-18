<template>
  <div class="flex-grow flex flex-col">
    <div class="flex-grow overflow-x-auto">
      <table class="w-full text-left border-collapse text-[12px] min-w-[780px]">
        <thead>
          <tr class="border-b border-outline-variant/40 bg-slate-50/50 dark:bg-white/5 text-outline text-[11px] font-bold uppercase tracking-wider select-none">
            <th class="p-3.5 w-[16%]" data-i18n="hostingLogTime">派发时间</th>
            <th class="p-3.5 w-[15%]" data-i18n="hostingLogTask">任务名称</th>
            <th class="p-3.5 w-[18%]" data-i18n="hostingLogWorkspace">工作区工程</th>
            <th class="p-3.5 w-[9%] text-center" data-i18n="hostingLogSource">触发来源</th>
            <th class="p-3.5 w-[14%]" data-i18n="hostingLogCascade">会话 ID</th>
            <th class="p-3.5 w-[9%] text-center" data-i18n="hostingLogStatus">状态</th>
            <th class="p-3.5 w-[19%]" data-i18n="hostingLogMessage">执行详情</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-outline-variant/20 text-on-surface dark:text-slate-200">
          <tr v-if="logs.length === 0">
            <td colspan="7" class="py-14 text-center text-outline/70" data-i18n="hostingEmptyLogs">
              暂无派发执行日志
            </td>
          </tr>
          <tr v-for="item in logs" :key="item.id" class="hover:bg-slate-500/5 transition-colors">
            <td class="p-3.5 font-mono text-[11px] text-outline dark:text-slate-400">{{ formatTime(item.startedAt) }}</td>
            <td class="p-3.5 font-semibold">{{ item.taskName }}</td>
            <td class="p-3.5 font-mono text-[11px] truncate max-w-[200px]" :title="item.workspacePath">{{ item.workspacePath }}</td>
            <td class="p-3.5 text-center">
              <span class="px-2 py-0.5 rounded bg-slate-500/10 text-[11px] font-medium">
                {{ item.triggerSource === 'manual' ? '手动' : '定时' }}
              </span>
            </td>
            <td class="p-3.5 font-mono text-[11px] text-primary dark:text-primary-fixed-dim truncate max-w-[140px]" :title="item.cascadeId">
              {{ item.cascadeId || '-' }}
            </td>
            <td class="p-3.5 text-center">
              <span :class="statusBadgeClass(item.status)" class="inline-block px-2 py-0.5 rounded-full text-[11px] font-bold border">
                {{ statusText(item.status) }}
              </span>
            </td>
            <td class="p-3.5 text-[11.5px] text-outline dark:text-slate-300 break-words">{{ item.message }}</td>
          </tr>
        </tbody>
      </table>
    </div>

    <div v-if="total > pageSize" class="p-3 border-t border-outline-variant/30 flex justify-between items-center text-[12px] text-outline">
      <span>共 {{ total }} 条记录</span>
      <div class="flex items-center gap-2">
        <button
          type="button"
          :disabled="page <= 1"
          @click="$emit('page-change', page - 1)"
          class="px-2.5 py-1 bg-slate-100 dark:bg-white/5 rounded border border-outline-variant/30 cursor-pointer disabled:opacity-40"
        >
          上一页
        </button>
        <span>{{ page }} / {{ Math.max(1, Math.ceil(total / pageSize)) }}</span>
        <button
          type="button"
          :disabled="page * pageSize >= total"
          @click="$emit('page-change', page + 1)"
          class="px-2.5 py-1 bg-slate-100 dark:bg-white/5 rounded border border-outline-variant/30 cursor-pointer disabled:opacity-40"
        >
          下一页
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import type { HostingRunLog } from '../../types/hosting';
import { formatHostingTime as formatTime, statusBadgeClass, statusText } from '../../ui/hostingHelpers';

defineProps<{
  logs: HostingRunLog[];
  total: number;
  page: number;
  pageSize: number;
}>();

defineEmits<{
  (e: 'page-change', page: number): void;
}>();
</script>
