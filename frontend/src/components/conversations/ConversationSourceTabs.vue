<template>
  <div class="space-y-2.5">
    <!-- 三端切换 Tab 卡片栏 -->
    <div class="grid grid-cols-1 md:grid-cols-3 gap-3" role="tablist">
      <button
        v-for="tab in tabs"
        :key="tab.key"
        type="button"
        role="tab"
        :aria-selected="activeSource === tab.key"
        @click="$emit('select', tab.key)"
        :class="activeSource === tab.key
          ? 'border-primary bg-primary/[0.07] dark:bg-primary/15 shadow-sm ring-1 ring-primary/20'
          : 'border-outline-variant/35 bg-white/75 dark:bg-[#141928]/70 hover:border-primary/40 hover:bg-white dark:hover:bg-[#192033]'"
        class="glass-card rounded-xl px-4 py-3 border text-left transition-all cursor-pointer flex items-center justify-between gap-3"
      >
        <div class="flex items-center gap-3 min-w-0">
          <div
            :class="activeSource === tab.key
              ? 'bg-primary text-white shadow-sm'
              : 'bg-slate-100 dark:bg-white/10 text-outline dark:text-slate-300'"
            class="w-9 h-9 rounded-lg flex items-center justify-center shrink-0 transition-colors"
          >
            <span class="material-symbols-outlined text-[20px]">{{ tab.icon }}</span>
          </div>
          <div class="min-w-0">
            <div class="flex items-center gap-1.5">
              <span
                :class="activeSource === tab.key ? 'text-primary dark:text-primary-fixed-dim' : 'text-on-surface dark:text-white'"
                class="text-[13.5px] font-bold truncate"
              >
                {{ t(tab.labelKey) }}
              </span>
              <span
                class="w-1.5 h-1.5 rounded-full shrink-0"
                :class="statusDotClass(tab.key)"
              ></span>
            </div>
            <div class="text-[11px] text-outline truncate mt-0.5">
              {{ t(tab.subKey) }}
            </div>
          </div>
        </div>

        <div class="flex flex-col items-end shrink-0">
          <span
            :class="activeSource === tab.key
              ? 'bg-primary/15 text-primary dark:text-primary-fixed-dim'
              : 'bg-slate-200/75 dark:bg-white/10 text-on-surface dark:text-slate-200'"
            class="px-2 py-0.5 rounded-full text-[11.5px] font-mono font-bold"
          >
            {{ summaryFor(tab.key).count }}
          </span>
          <span class="text-[10.5px] font-mono text-outline mt-1">
            {{ formatBytes(summaryFor(tab.key).totalSizeBytes) }}
          </span>
        </div>
      </button>
    </div>

    <!-- IDE / CLI 数据源说明条 -->
    <div
      v-if="activeSource !== 'app'"
      class="px-3.5 py-2 rounded-xl bg-slate-500/[0.06] dark:bg-white/[0.04] border border-outline-variant/25 text-[11.5px] text-outline dark:text-slate-300 flex items-center gap-2"
    >
      <span class="material-symbols-outlined text-[16px] text-primary shrink-0">info</span>
      <span class="leading-relaxed">
        {{ activeSource === 'ide' ? t('convTabIDEHint') : t('convTabCLIHint') }}
      </span>
    </div>
  </div>
</template>

<script setup lang="ts">
import i18n from '../../shared/i18n';
import type {
  ConversationClientSource,
  ConversationSourceSummary,
} from '../../types/conversations';
import { formatBytes } from '../../ui/conversationsHelpers';

const props = defineProps<{
  activeSource: ConversationClientSource;
  summaries: Record<ConversationClientSource, ConversationSourceSummary>;
  appOnline: boolean;
  lang: string;
}>();

defineEmits<{
  (e: 'select', source: ConversationClientSource): void;
}>();

const tabs: Array<{
  key: ConversationClientSource;
  icon: string;
  labelKey: string;
  subKey: string;
}> = [
  { key: 'app', icon: 'desktop_windows', labelKey: 'convTabApp', subKey: 'convTabAppSub' },
  { key: 'ide', icon: 'code', labelKey: 'convTabIDE', subKey: 'convTabIDESub' },
  { key: 'cli', icon: 'terminal', labelKey: 'convTabCLI', subKey: 'convTabCLISub' },
];

const t = (key: string) => {
  const dict = i18n[props.lang || 'zh'] || i18n.zh;
  return dict[key] || key;
};

function summaryFor(src: ConversationClientSource): ConversationSourceSummary {
  return (
    props.summaries[src] || {
      source: src,
      count: 0,
      totalSizeBytes: 0,
      exists: false,
      online: false,
      exact: false,
      storageDir: '',
    }
  );
}

function statusDotClass(src: ConversationClientSource): string {
  if (src === 'app') {
    return props.appOnline ? 'bg-emerald-500 animate-pulse' : 'bg-amber-500';
  }
  const s = summaryFor(src);
  return s.exists ? 'bg-emerald-500' : 'bg-slate-400';
}
</script>
