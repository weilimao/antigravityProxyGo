<template>
  <div
    v-if="visible"
    class="fixed inset-0 bg-slate-950/75 flex items-center justify-center z-50 p-4"
    @click.self="handleClose"
  >
    <div class="bg-white dark:bg-[#1e2538] rounded-2xl border border-outline-variant/60 shadow-2xl w-[560px] max-w-[95vw] max-h-[86vh] flex flex-col">
      <!-- Header -->
      <div class="px-6 py-4 border-b border-outline-variant/30 flex justify-between items-center rounded-t-2xl bg-slate-50/50 dark:bg-white/5">
        <div class="flex items-center gap-2 min-w-0">
          <span class="material-symbols-outlined text-red-500 text-[22px]">delete_forever</span>
          <span class="text-sm font-bold text-on-surface dark:text-white truncate">
            {{ result ? t('convDeleteDoneTitle') : t('convDeleteModalTitle') }}
          </span>
        </div>
        <button
          type="button"
          :disabled="deleting"
          @click="handleClose"
          class="text-outline hover:text-primary transition-colors flex items-center justify-center p-1 rounded-full hover:bg-slate-100 dark:hover:bg-white/5 cursor-pointer disabled:opacity-40"
        >
          <span class="material-symbols-outlined text-[18px]">close</span>
        </button>
      </div>

      <!-- Body -->
      <div class="p-6 overflow-y-auto flex-grow space-y-4 text-[12.5px]">
        <!-- 执行前确认视图 -->
        <template v-if="!result">
          <div class="px-3.5 py-2.5 rounded-xl bg-red-500/10 border border-red-500/25 text-red-600 dark:text-red-400 text-[12px] flex items-start gap-2">
            <span class="material-symbols-outlined text-[18px] shrink-0 mt-0.5">warning</span>
            <span class="leading-relaxed">{{ source && source !== 'app' ? t('convDeleteModalWarnLocal') : t('convDeleteModalWarn') }}</span>
          </div>

          <div v-if="singleTitle" class="px-3.5 py-2.5 rounded-xl bg-slate-50 dark:bg-[#141928] border border-outline-variant/35">
            <div class="text-[11px] text-outline mb-0.5">{{ t('convThTitle') }}</div>
            <div class="font-bold text-on-surface dark:text-white break-words">{{ singleTitle }}</div>
          </div>

          <!-- 数量与预计释放体积 -->
          <div class="grid grid-cols-2 gap-3">
            <div class="p-3 rounded-xl bg-slate-50 dark:bg-[#141928] border border-outline-variant/35">
              <div class="text-[11px] text-outline">{{ t('convDeleteCountLabel') }}</div>
              <div class="text-xl font-bold font-mono text-red-500 mt-0.5">{{ count }}</div>
            </div>
            <div class="p-3 rounded-xl bg-slate-50 dark:bg-[#141928] border border-outline-variant/35">
              <div class="text-[11px] text-outline">{{ t('convDeleteSizeLabel') }}</div>
              <div class="text-xl font-bold font-mono text-on-surface dark:text-white mt-0.5">{{ formatBytes(estimatedBytes) }}</div>
            </div>
          </div>

          <!-- 涉及项目分布 -->
          <div v-if="breakdown.length > 0" class="space-y-1.5">
            <div class="text-[11.5px] font-semibold text-outline">{{ t('convDeleteProjectsLabel') }}</div>
            <div class="flex flex-wrap gap-1.5 max-h-28 overflow-y-auto">
              <span
                v-for="item in breakdown"
                :key="item.projectKey"
                class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-[11.5px] bg-slate-100 dark:bg-white/5 border border-outline-variant/30 text-on-surface dark:text-slate-200"
              >
                <span class="truncate max-w-[180px] font-medium">{{ item.projectName }}</span>
                <span class="font-mono font-bold text-primary">{{ item.count }}</span>
                <span v-if="item.sizeBytes > 0" class="font-mono text-[10.5px] text-outline">({{ formatBytes(item.sizeBytes) }})</span>
              </span>
            </div>
          </div>

          <!-- 运行中会话警告 -->
          <div v-if="runningCount > 0" class="p-3.5 rounded-xl bg-amber-500/10 border border-amber-500/30 space-y-2.5">
            <div class="text-[12px] text-amber-700 dark:text-amber-300 leading-relaxed">
              {{ t('convDeleteRunningWarn').replace('{count}', String(runningCount)) }}
            </div>
            <label class="flex items-center gap-2 cursor-pointer select-none text-[12px] font-semibold text-on-surface dark:text-white">
              <input v-model="cancelRunning" type="checkbox" class="w-4 h-4 accent-red-500 rounded cursor-pointer" />
              <span>{{ t('convDeleteCancelRunningCheck') }}</span>
            </label>
          </div>

          <!-- 置顶保护提示 -->
          <div v-if="!singleTitle && skipPinned && pinnedCount > 0" class="px-3 py-2 rounded-lg bg-blue-500/10 border border-blue-500/20 text-blue-700 dark:text-blue-300 text-[11.5px] flex items-center gap-1.5">
            <span class="material-symbols-outlined text-[15px]">push_pin</span>
            <span>{{ t('convDeleteSkipPinnedHint') }}</span>
          </div>

          <div v-if="errorMessage" class="px-3.5 py-2.5 rounded-xl bg-red-500/10 border border-red-500/30 text-red-600 dark:text-red-400 text-[12px]">
            {{ errorMessage }}
          </div>
        </template>

        <!-- 执行后汇总结果视图 -->
        <template v-else>
          <div class="px-3.5 py-3 rounded-xl bg-emerald-500/10 border border-emerald-500/25 text-emerald-700 dark:text-emerald-300 text-[12.5px] font-semibold">
            {{
              t('convDeleteDoneSummary')
                .replace('{deleted}', String(result.deletedIds.length))
                .replace('{skipped}', String(result.skippedItems.length))
                .replace('{failed}', String(result.failedItems.length))
                .replace('{size}', formatBytes(result.freedBytes))
            }}
          </div>

          <div v-if="result.skippedItems.length > 0" class="space-y-1.5">
            <div class="text-[11.5px] font-bold text-amber-600 dark:text-amber-400">
              {{ t('convDeleteSkippedList') }} ({{ result.skippedItems.length }})
            </div>
            <div class="max-h-32 overflow-y-auto space-y-1">
              <div
                v-for="sk in result.skippedItems"
                :key="sk.id"
                class="px-3 py-1.5 rounded-lg bg-amber-500/5 border border-amber-500/20 text-[11.5px] flex justify-between gap-2"
              >
                <span class="truncate font-medium text-on-surface dark:text-slate-200">{{ sk.title || sk.id }}</span>
                <span class="shrink-0 text-amber-600 dark:text-amber-400">{{ sk.reason }}</span>
              </div>
            </div>
          </div>

          <div v-if="result.failedItems.length > 0" class="space-y-1.5">
            <div class="text-[11.5px] font-bold text-red-500">
              {{ t('convDeleteFailedList') }} ({{ result.failedItems.length }})
            </div>
            <div class="max-h-36 overflow-y-auto space-y-1">
              <div
                v-for="fl in result.failedItems"
                :key="fl.id"
                class="px-3 py-1.5 rounded-lg bg-red-500/5 border border-red-500/20 text-[11.5px] space-y-0.5"
              >
                <div class="font-medium text-on-surface dark:text-slate-200 truncate">{{ fl.title || fl.id }}</div>
                <div class="text-[11px] text-red-500 break-all">{{ fl.error }}</div>
              </div>
            </div>
          </div>
        </template>
      </div>

      <!-- Footer -->
      <div class="px-6 py-4 border-t border-outline-variant/30 flex justify-end gap-3 rounded-b-2xl bg-slate-50/50 dark:bg-white/5">
        <template v-if="!result">
          <button
            type="button"
            :disabled="deleting"
            @click="handleClose"
            class="px-4 py-1.5 rounded-lg border border-outline-variant/40 text-[12.5px] font-medium text-on-surface dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-white/5 transition-colors cursor-pointer disabled:opacity-50"
          >
            {{ t('btnCancel') }}
          </button>
          <button
            type="button"
            :disabled="deleting || count === 0"
            @click="$emit('confirm', { cancelRunning })"
            class="flex items-center gap-1.5 px-4 py-1.5 rounded-lg bg-red-500 hover:bg-red-600 text-white text-[12.5px] font-bold transition-colors shadow-sm cursor-pointer disabled:opacity-50"
          >
            <span v-if="deleting" class="material-symbols-outlined text-[16px] animate-spin">sync</span>
            <span v-else class="material-symbols-outlined text-[16px]">delete_forever</span>
            <span>{{ deleting ? t('convDeletingBtn') : t('convDeleteConfirmBtn') }}</span>
          </button>
        </template>
        <template v-else>
          <button
            type="button"
            @click="handleClose"
            class="px-4 py-1.5 rounded-lg bg-primary hover:bg-primary/90 text-white text-[12.5px] font-bold transition-colors cursor-pointer"
          >
            {{ t('btnClose') }}
          </button>
        </template>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue';
import i18n from '../../shared/i18n';
import type { BatchDeleteResult, ConversationClientSource, ProjectBreakdownItem } from '../../types/conversations';
import { formatBytes } from '../../ui/conversationsHelpers';

const props = defineProps<{
  visible: boolean;
  deleting: boolean;
  source?: ConversationClientSource;
  count: number;
  runningCount: number;
  pinnedCount: number;
  skipPinned: boolean;
  estimatedBytes: number;
  breakdown: ProjectBreakdownItem[];
  singleTitle?: string;
  errorMessage?: string;
  result?: BatchDeleteResult | null;
  lang: string;
}>();

const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'confirm', payload: { cancelRunning: boolean }): void;
}>();

const cancelRunning = ref(false);

watch(
  () => props.visible,
  (open) => {
    if (open) {
      cancelRunning.value = false;
    }
  }
);

const t = (key: string) => {
  const dict = i18n[props.lang || 'zh'] || i18n.zh;
  return dict[key] || key;
};

function handleClose() {
  if (props.deleting) return;
  emit('close');
}
</script>
