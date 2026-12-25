<template>
  <div class="flex flex-col flex-1">
    <!-- 会话列表表格 -->
    <div class="flex-grow overflow-x-auto">
      <table class="w-full text-left border-collapse text-[12.5px] min-w-[780px]">
        <thead>
          <tr class="border-b border-outline-variant/40 bg-slate-50/50 dark:bg-white/5 text-outline text-[11px] font-bold uppercase tracking-wider select-none">
            <th class="p-3 w-[36px] text-center">
              <input
                type="checkbox"
                :checked="isCurrentPageAllSelected"
                :disabled="items.length === 0"
                @change="$emit('toggle-page-all')"
                class="w-4 h-4 accent-primary rounded cursor-pointer"
              />
            </th>
            <th class="p-3 w-[34%]">{{ t('convThTitle') }}</th>
            <th class="p-3 w-[22%]">{{ t('convThProject') }}</th>
            <th class="p-3 w-[9%] text-center">{{ t('convThStatus') }}</th>
            <th class="p-3 w-[10%] text-right">{{ t('convThSize') }}</th>
            <th class="p-3 w-[15%]">{{ t('convThTime') }}</th>
            <th class="p-3 w-[10%] text-right">{{ t('convThActions') }}</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-outline-variant/20 text-on-surface dark:text-slate-200">
          <tr v-if="loading && items.length === 0">
            <td colspan="7" class="py-16 text-center text-outline">
              <div class="flex flex-col items-center gap-2">
                <span class="material-symbols-outlined text-[32px] animate-spin text-primary">sync</span>
                <span>{{ t('convLoadingList') }}</span>
              </div>
            </td>
          </tr>
          <tr v-else-if="items.length === 0">
            <td colspan="7" class="py-16 text-center text-outline/70">
              <div class="flex flex-col items-center gap-2">
                <span class="material-symbols-outlined text-[42px] opacity-40">forum</span>
                <span>{{ t('convEmptyList') }}</span>
              </div>
            </td>
          </tr>
          <tr
            v-for="item in items"
            :key="item.id"
            :class="selectedIds.has(item.id) ? 'bg-primary/[0.04]' : 'hover:bg-slate-500/5'"
            class="transition-colors"
          >
            <td class="p-3 text-center align-top">
              <input
                type="checkbox"
                :checked="selectedIds.has(item.id)"
                :disabled="item.isRunning"
                :title="item.isRunning ? t('convStateRunning') : ''"
                @change="$emit('toggle-one', item)"
                class="w-4 h-4 accent-primary rounded cursor-pointer disabled:opacity-35 disabled:cursor-not-allowed mt-0.5"
              />
            </td>
            <td class="p-3 align-top">
              <div class="flex items-start gap-1.5 flex-wrap">
                <span class="font-bold text-on-surface dark:text-white break-words leading-snug" :title="item.displayTitle">
                  {{ item.displayTitle }}
                </span>
              </div>
              <div
                v-if="item.title && item.summary && item.title !== item.summary"
                class="text-[11px] text-outline dark:text-slate-400 line-clamp-1 mt-0.5"
                :title="item.summary"
              >
                {{ item.summary }}
              </div>
              <div class="flex flex-wrap items-center gap-1.5 mt-1">
                <span
                  v-if="item.pinned"
                  class="inline-flex items-center gap-0.5 px-1.5 py-0.2 rounded text-[10px] font-semibold bg-amber-500/10 text-amber-600 dark:text-amber-400 border border-amber-500/20"
                >
                  <span class="material-symbols-outlined text-[11px]">push_pin</span>
                  {{ t('convPinnedBadge') }}
                </span>
                <span
                  v-if="item.archived"
                  class="inline-flex items-center gap-0.5 px-1.5 py-0.2 rounded text-[10px] font-semibold bg-slate-500/10 text-slate-500 dark:text-slate-400 border border-slate-500/20"
                >
                  {{ t('convArchivedBadge') }}
                </span>
                <span
                  v-if="item.hostingTaskName"
                  class="inline-flex items-center gap-0.5 px-1.5 py-0.2 rounded text-[10px] font-semibold bg-primary/10 text-primary dark:text-primary-fixed-dim border border-primary/20"
                  :title="item.hostingTaskName"
                >
                  <span class="material-symbols-outlined text-[11px]">coffee</span>
                  {{ t('convHostingRefBadge') }}: {{ item.hostingTaskName }}
                </span>
                <button
                  type="button"
                  @click="$emit('copy-id', item.id)"
                  :title="t('convCopyId')"
                  class="inline-flex items-center gap-0.5 text-[10.5px] font-mono text-outline/75 hover:text-primary transition-colors cursor-pointer"
                >
                  <span>{{ item.id.slice(0, 8) }}</span>
                  <span class="material-symbols-outlined text-[12px]">{{ copiedId === item.id ? 'check' : 'content_copy' }}</span>
                </button>
              </div>
            </td>
            <td class="p-3 align-top">
              <div class="flex items-center gap-1 font-medium text-on-surface dark:text-slate-100">
                <button
                  type="button"
                  @click="$emit('select-project', item.projectKey)"
                  class="truncate max-w-[180px] text-left hover:text-primary dark:hover:text-primary-fixed-dim hover:underline transition-colors cursor-pointer"
                  :title="`${item.projectName} · ${t('convProjectClickFilter')}`"
                >
                  {{ item.projectKey === '__unassigned__' ? t('convProjectUnassigned') : item.projectName }}
                </button>
                <button
                  v-if="item.projectPath && item.projectPathExists"
                  type="button"
                  @click="$emit('open-path', item.projectPath)"
                  :title="t('convOpenFolder')"
                  class="text-outline hover:text-primary transition-colors cursor-pointer shrink-0"
                >
                  <span class="material-symbols-outlined text-[14px]">folder_open</span>
                </button>
              </div>
              <div v-if="item.projectPath" class="text-[10.5px] font-mono text-outline truncate max-w-[210px] mt-0.5" :title="item.projectPath">
                {{ item.projectPath }}
              </div>
              <span
                v-if="!item.projectIsVirtual && !item.projectPathExists && item.projectPath"
                class="inline-block mt-0.5 px-1.5 py-0.2 rounded text-[9.5px] bg-amber-500/10 text-amber-600 dark:text-amber-400 border border-amber-500/20"
              >
                {{ t('convProjectMissingPath') }}
              </span>
            </td>
            <td class="p-3 text-center align-top">
              <span :class="runStateBadgeClass(item.runState)" class="inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] font-bold border whitespace-nowrap">
                <span v-if="item.isRunning" class="w-1.5 h-1.5 rounded-full bg-emerald-500 animate-pulse"></span>
                <span>{{ runStateLabel(item.runState, lang) }}</span>
              </span>
            </td>
            <td class="p-3 text-right align-top font-mono text-[11.5px] whitespace-nowrap">
              {{ formatBytes(item.sizeBytes) }}
            </td>
            <td class="p-3 align-top whitespace-nowrap">
              <div class="text-[11.5px] font-mono text-on-surface dark:text-slate-200" :title="item.effectiveUpdateTime">
                {{ formatConversationTime(item.effectiveUpdateTime) }}
              </div>
              <div class="text-[10.5px] text-outline mt-0.5" :title="item.createTime">
                {{ formatRelativeTime(item.effectiveUpdateTime, lang) }} · {{ formatConversationTime(item.createTime).slice(0, 10) }}
              </div>
            </td>
            <td class="p-3 text-right align-top whitespace-nowrap">
              <div class="inline-flex items-center gap-1">
                <button
                  v-if="canArchive"
                  type="button"
                  @click="$emit('toggle-archive', item)"
                  :disabled="mutating"
                  :title="item.archived ? t('convActionUnarchive') : t('convActionArchive')"
                  class="p-1.5 rounded-lg text-outline hover:text-primary hover:bg-primary/10 transition-colors cursor-pointer disabled:opacity-40"
                >
                  <span class="material-symbols-outlined text-[17px]">{{ item.archived ? 'unarchive' : 'archive' }}</span>
                </button>
                <button
                  type="button"
                  @click="$emit('delete-one', item)"
                  :disabled="mutating || !canDelete"
                  :title="canDelete ? t('convActionDelete') : t('convCleanerMissing')"
                  class="p-1.5 rounded-lg text-red-500 hover:bg-red-500/10 transition-colors cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed"
                >
                  <span class="material-symbols-outlined text-[17px]">delete</span>
                </button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- 底部分页栏 -->
    <div class="px-4 py-3 border-t border-outline-variant/30 flex flex-wrap items-center justify-between gap-3 text-[12px] text-outline bg-slate-50/40 dark:bg-white/[0.02] rounded-b-xl">
      <div class="flex items-center gap-2">
        <span>
          {{
            t('convPageInfo')
              .replace('{page}', String(page))
              .replace('{totalPages}', String(totalPages))
              .replace('{total}', String(totalFiltered))
          }}
        </span>
        <select
          :value="pageSize"
          @change="$emit('page-size-change', Number(($event.target as HTMLSelectElement).value))"
          class="px-2 py-0.5 rounded-md bg-white dark:bg-[#141928] border border-outline-variant/40 text-[11.5px] text-on-surface dark:text-white cursor-pointer"
        >
          <option :value="20">20 / {{ lang === 'en' ? 'page' : '页' }}</option>
          <option :value="50">50 / {{ lang === 'en' ? 'page' : '页' }}</option>
          <option :value="100">100 / {{ lang === 'en' ? 'page' : '页' }}</option>
        </select>
      </div>

      <div class="flex items-center gap-2">
        <button
          type="button"
          @click="$emit('page-change', page - 1)"
          :disabled="page <= 1 || loading"
          class="px-3 py-1 rounded-lg border border-outline-variant/40 bg-white dark:bg-[#141928] text-on-surface dark:text-slate-200 hover:border-primary hover:text-primary transition-colors cursor-pointer disabled:opacity-40"
        >
          {{ t('convPrevPage') }}
        </button>
        <button
          type="button"
          @click="$emit('page-change', page + 1)"
          :disabled="page >= totalPages || loading"
          class="px-3 py-1 rounded-lg border border-outline-variant/40 bg-white dark:bg-[#141928] text-on-surface dark:text-slate-200 hover:border-primary hover:text-primary transition-colors cursor-pointer disabled:opacity-40"
        >
          {{ t('convNextPage') }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import i18n from '../../shared/i18n';
import type { ConversationItem } from '../../types/conversations';
import {
  formatBytes,
  formatConversationTime,
  formatRelativeTime,
  runStateBadgeClass,
  runStateLabel,
} from '../../ui/conversationsHelpers';

const props = defineProps<{
  items: ConversationItem[];
  selectedIds: Set<string>;
  isCurrentPageAllSelected: boolean;
  loading: boolean;
  mutating: boolean;
  copiedId: string;
  page: number;
  pageSize: number;
  totalPages: number;
  totalFiltered: number;
  canArchive?: boolean;
  canDelete?: boolean;
  lang: string;
}>();

defineEmits<{
  (e: 'toggle-page-all'): void;
  (e: 'toggle-one', item: ConversationItem): void;
  (e: 'copy-id', id: string): void;
  (e: 'select-project', projectKey: string): void;
  (e: 'open-path', path: string): void;
  (e: 'toggle-archive', item: ConversationItem): void;
  (e: 'delete-one', item: ConversationItem): void;
  (e: 'page-change', nextPage: number): void;
  (e: 'page-size-change', nextSize: number): void;
}>();

const t = (key: string) => {
  const dict = i18n[props.lang || 'zh'] || i18n.zh;
  return dict[key] || key;
};
</script>
