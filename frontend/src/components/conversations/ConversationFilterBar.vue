<template>
  <div class="p-4 border-b border-outline-variant/30 bg-slate-50/50 dark:bg-white/5 space-y-3 rounded-t-xl">
    <!-- 第一行：时间基准 + 快捷时间预设胶囊 -->
    <div class="flex flex-wrap items-center gap-2">
      <select
        :value="timeField"
        @change="$emit('update:timeField', ($event.target as HTMLSelectElement).value as ConversationTimeField)"
        class="px-2.5 py-1.5 rounded-lg bg-white dark:bg-[#141928] border border-outline-variant/40 text-[12px] font-medium text-on-surface dark:text-white focus:outline-none focus:border-primary cursor-pointer"
      >
        <option value="updated">{{ t('convTimeFieldUpdated') }}</option>
        <option value="created">{{ t('convTimeFieldCreated') }}</option>
      </select>

      <div class="flex flex-wrap items-center gap-1.5">
        <button
          v-for="p in presets"
          :key="p.key"
          type="button"
          @click="$emit('update:timePreset', p.key)"
          :class="timePreset === p.key
            ? 'bg-primary text-white border-primary shadow-sm font-bold'
            : 'bg-white dark:bg-[#141928] text-outline hover:text-on-surface dark:hover:text-white border-outline-variant/40 font-medium'"
          class="px-2.5 py-1 rounded-lg border text-[11.5px] transition-all cursor-pointer whitespace-nowrap"
        >
          {{ t(p.i18nKey) }}
        </button>
      </div>
    </div>

    <!-- 自定义起止日期选择器 -->
    <div v-if="timePreset === 'custom'" class="flex flex-wrap items-center gap-2.5 pt-0.5 text-[12px]">
      <label class="flex items-center gap-1.5 text-outline">
        <span>{{ t('convCustomStartLabel') }}</span>
        <input
          type="date"
          :value="customStartDate"
          @input="$emit('update:customStartDate', ($event.target as HTMLInputElement).value)"
          class="px-2.5 py-1 rounded-lg bg-white dark:bg-[#141928] border border-outline-variant/40 text-on-surface dark:text-white font-mono text-[12px] focus:outline-none focus:border-primary"
        />
      </label>
      <span class="text-outline">~</span>
      <label class="flex items-center gap-1.5 text-outline">
        <span>{{ t('convCustomEndLabel') }}</span>
        <input
          type="date"
          :value="customEndDate"
          @input="$emit('update:customEndDate', ($event.target as HTMLInputElement).value)"
          class="px-2.5 py-1 rounded-lg bg-white dark:bg-[#141928] border border-outline-variant/40 text-on-surface dark:text-white font-mono text-[12px] focus:outline-none focus:border-primary"
        />
      </label>
    </div>

    <!-- 第二行：搜索 + 状态 + 归档 + 排序 + 重置 -->
    <div class="flex flex-wrap items-center gap-2">
      <div class="relative flex-1 min-w-[200px]">
        <span class="material-symbols-outlined text-[16px] text-outline absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none">search</span>
        <input
          :value="keyword"
          @input="$emit('update:keyword', ($event.target as HTMLInputElement).value)"
          type="text"
          :placeholder="t('convSearchPlaceholder')"
          class="w-full pl-8 pr-7 py-1.5 text-[12px] rounded-lg bg-white dark:bg-[#141928] border border-outline-variant/40 text-on-surface dark:text-white placeholder:text-outline/60 focus:outline-none focus:border-primary"
        />
        <button
          v-if="keyword"
          type="button"
          @click="$emit('update:keyword', '')"
          class="absolute right-2 top-1/2 -translate-y-1/2 text-outline hover:text-primary cursor-pointer"
        >
          <span class="material-symbols-outlined text-[15px]">close</span>
        </button>
      </div>

      <select
        v-if="hasLiveStatus"
        :value="runState"
        @change="$emit('update:runState', ($event.target as HTMLSelectElement).value as ConversationRunStateFilter)"
        class="px-2.5 py-1.5 rounded-lg bg-white dark:bg-[#141928] border border-outline-variant/40 text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary cursor-pointer"
      >
        <option value="all">{{ t('convStateAll') }}</option>
        <option value="idle">{{ t('convStateIdle') }}</option>
        <option value="running">{{ t('convStateRunning') }}</option>
      </select>

      <select
        v-if="canArchive"
        :value="archiveFilter"
        @change="$emit('update:archiveFilter', ($event.target as HTMLSelectElement).value as ConversationArchiveFilter)"
        class="px-2.5 py-1.5 rounded-lg bg-white dark:bg-[#141928] border border-outline-variant/40 text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary cursor-pointer"
      >
        <option value="all">{{ t('convArchiveAll') }}</option>
        <option value="active">{{ t('convArchiveActive') }}</option>
        <option value="archived">{{ t('convArchiveOnly') }}</option>
      </select>

      <select
        :value="sortBy"
        @change="$emit('update:sortBy', ($event.target as HTMLSelectElement).value as ConversationSortBy)"
        class="px-2.5 py-1.5 rounded-lg bg-white dark:bg-[#141928] border border-outline-variant/40 text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary cursor-pointer"
      >
        <option value="updated_desc">{{ t('convSortUpdatedDesc') }}</option>
        <option value="updated_asc">{{ t('convSortUpdatedAsc') }}</option>
        <option value="created_desc">{{ t('convSortCreatedDesc') }}</option>
        <option value="created_asc">{{ t('convSortCreatedAsc') }}</option>
        <option value="size_desc">{{ t('convSortSizeDesc') }}</option>
      </select>

      <button
        v-if="hasActiveFilters"
        type="button"
        @click="$emit('reset')"
        class="flex items-center gap-1 px-2.5 py-1.5 rounded-lg border border-outline-variant/40 text-[12px] text-outline hover:text-primary hover:border-primary/40 bg-white dark:bg-[#141928] transition-colors cursor-pointer"
      >
        <span class="material-symbols-outlined text-[15px]">filter_alt_off</span>
        <span>{{ t('convResetFilters') }}</span>
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import i18n from '../../shared/i18n';
import type {
  ConversationArchiveFilter,
  ConversationRunStateFilter,
  ConversationSortBy,
  ConversationTimeField,
  ConversationTimePreset,
} from '../../types/conversations';

const props = defineProps<{
  timeField: ConversationTimeField;
  timePreset: ConversationTimePreset;
  customStartDate: string;
  customEndDate: string;
  keyword: string;
  runState: ConversationRunStateFilter;
  archiveFilter: ConversationArchiveFilter;
  sortBy: ConversationSortBy;
  hasActiveFilters: boolean;
  canArchive?: boolean;
  hasLiveStatus?: boolean;
  lang: string;
}>();

defineEmits<{
  (e: 'update:timeField', val: ConversationTimeField): void;
  (e: 'update:timePreset', val: ConversationTimePreset): void;
  (e: 'update:customStartDate', val: string): void;
  (e: 'update:customEndDate', val: string): void;
  (e: 'update:keyword', val: string): void;
  (e: 'update:runState', val: ConversationRunStateFilter): void;
  (e: 'update:archiveFilter', val: ConversationArchiveFilter): void;
  (e: 'update:sortBy', val: ConversationSortBy): void;
  (e: 'reset'): void;
}>();

const presets: Array<{ key: ConversationTimePreset; i18nKey: string }> = [
  { key: 'all', i18nKey: 'convPresetAll' },
  { key: 'today', i18nKey: 'convPresetToday' },
  { key: 'last7d', i18nKey: 'convPresetLast7d' },
  { key: 'last30d', i18nKey: 'convPresetLast30d' },
  { key: 'older7d', i18nKey: 'convPresetOlder7d' },
  { key: 'older30d', i18nKey: 'convPresetOlder30d' },
  { key: 'older90d', i18nKey: 'convPresetOlder90d' },
  { key: 'custom', i18nKey: 'convPresetCustom' },
];

const t = (key: string) => {
  const dict = i18n[props.lang || 'zh'] || i18n.zh;
  return dict[key] || key;
};
</script>
