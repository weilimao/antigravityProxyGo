<template>
  <aside class="glass-card rounded-xl flex flex-col w-full lg:w-[290px] xl:w-[310px] shrink-0 overflow-hidden max-h-[360px] lg:max-h-[calc(100vh-220px)] lg:sticky lg:top-0">
    <!-- 侧边栏头部 -->
    <div class="p-3.5 border-b border-outline-variant/30 bg-slate-50/50 dark:bg-white/5 space-y-2.5 shrink-0">
      <div class="flex items-center justify-between gap-2">
        <div class="flex items-center gap-1.5 text-[13px] font-bold text-on-surface dark:text-white">
          <span class="material-symbols-outlined text-primary text-[18px]">workspaces</span>
          <span>{{ t('convProjectsTitle') }}</span>
          <span class="text-[11px] font-mono text-outline font-normal">({{ projects.length }})</span>
        </div>
        <label class="flex items-center gap-1 text-[11px] text-outline cursor-pointer select-none">
          <input v-model="onlyNonEmpty" type="checkbox" class="w-3.5 h-3.5 accent-primary rounded cursor-pointer" />
          <span>{{ t('convProjectOnlyNonEmpty') }}</span>
        </label>
      </div>

      <div class="relative">
        <span class="material-symbols-outlined text-[16px] text-outline absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none">search</span>
        <input
          v-model="searchText"
          type="text"
          :placeholder="t('convProjectSearchPlaceholder')"
          class="w-full pl-8 pr-7 py-1.5 text-[12px] rounded-lg bg-white dark:bg-[#141928] border border-outline-variant/40 text-on-surface dark:text-white placeholder:text-outline/60 focus:outline-none focus:border-primary"
        />
        <button
          v-if="searchText"
          type="button"
          @click="searchText = ''"
          class="absolute right-2 top-1/2 -translate-y-1/2 text-outline hover:text-primary cursor-pointer"
        >
          <span class="material-symbols-outlined text-[15px]">close</span>
        </button>
      </div>
    </div>

    <!-- 项目列表 -->
    <div class="flex-1 overflow-y-auto p-2 space-y-1">
      <!-- 全部项目 -->
      <button
        type="button"
        @click="$emit('select', '')"
        :class="selectedProjectKey === ''
          ? 'bg-primary/10 border-primary/30 text-primary dark:text-primary-fixed-dim'
          : 'border-transparent text-on-surface dark:text-slate-200 hover:bg-slate-500/5'"
        class="w-full text-left px-3 py-2.5 rounded-lg border transition-all cursor-pointer flex items-center justify-between gap-2"
      >
        <div class="flex items-center gap-2 min-w-0">
          <span class="material-symbols-outlined text-[18px] shrink-0">all_inbox</span>
          <div class="min-w-0">
            <div class="text-[12.5px] font-bold truncate">{{ t('convProjectAll') }}</div>
            <div class="text-[10.5px] text-outline font-mono">{{ formatBytes(totalSizeBytes) }}</div>
          </div>
        </div>
        <div class="flex items-center gap-1.5 shrink-0">
          <span v-if="runningAll > 0" class="w-2 h-2 rounded-full bg-emerald-500 animate-pulse" :title="`${runningAll} ${t('convStateRunning')}`"></span>
          <span class="px-2 py-0.5 rounded-full text-[11px] font-mono font-bold bg-slate-200/80 dark:bg-white/10 text-on-surface dark:text-white">
            {{ totalAll }}
          </span>
        </div>
      </button>

      <!-- 具体工作区项目 -->
      <div
        v-for="proj in visibleProjects"
        :key="proj.key"
        @click="$emit('select', proj.key)"
        :class="selectedProjectKey === proj.key
          ? 'bg-primary/10 border-primary/30'
          : 'border-transparent hover:bg-slate-500/5'"
        class="group w-full text-left px-3 py-2 rounded-lg border transition-all cursor-pointer flex flex-col gap-1"
      >
        <div class="flex items-center justify-between gap-2">
          <div class="flex items-center gap-1.5 min-w-0">
            <span
              class="material-symbols-outlined text-[16px] shrink-0"
              :class="projectIconClass(proj)"
            >{{ projectIcon(proj) }}</span>
            <span
              class="text-[12.5px] font-semibold truncate"
              :class="selectedProjectKey === proj.key ? 'text-primary dark:text-primary-fixed-dim' : 'text-on-surface dark:text-slate-100'"
              :title="displayProjectName(proj)"
            >
              {{ displayProjectName(proj) }}
            </span>
          </div>

          <div class="flex items-center gap-1 shrink-0">
            <button
              v-if="proj.path && proj.pathExists"
              type="button"
              @click.stop="$emit('open-path', proj.path)"
              :title="t('convOpenFolder')"
              class="opacity-0 group-hover:opacity-100 p-0.5 rounded text-outline hover:text-primary transition-opacity cursor-pointer"
            >
              <span class="material-symbols-outlined text-[14px]">open_in_new</span>
            </button>
            <span
              v-if="proj.runningCount > 0"
              class="w-2 h-2 rounded-full bg-emerald-500 animate-pulse"
              :title="`${proj.runningCount} ${t('convStateRunning')}`"
            ></span>
            <span
              :class="proj.conversationCount > 0
                ? 'bg-slate-200/80 dark:bg-white/10 text-on-surface dark:text-white'
                : 'bg-slate-100 dark:bg-white/5 text-outline/60'"
              class="px-1.5 py-0.5 rounded-full text-[10.5px] font-mono font-semibold"
            >
              {{ proj.conversationCount }}
            </span>
          </div>
        </div>

        <div class="flex items-center justify-between gap-2 text-[10.5px] text-outline">
          <span
            v-if="proj.path"
            class="truncate font-mono opacity-80"
            :title="proj.path"
          >{{ proj.path }}</span>
          <span v-else class="truncate opacity-70">
            {{ proj.isUnassigned ? t('convProjectUnassigned') : t('convProjectVirtual') }}
          </span>
          <span v-if="proj.totalSizeBytes > 0" class="shrink-0 font-mono opacity-80">
            {{ formatBytes(proj.totalSizeBytes) }}
          </span>
        </div>

        <div v-if="proj.isOpen || (!proj.isVirtual && !proj.pathExists) || (proj.projectIds?.length || 0) > 1" class="flex flex-wrap items-center gap-1">
          <span
            v-if="proj.isOpen"
            class="px-1.5 py-0.2 rounded text-[9.5px] font-medium bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border border-emerald-500/20"
          >
            {{ t('convProjectOpenTag') }}
          </span>
          <span
            v-if="!proj.isVirtual && !proj.pathExists"
            class="px-1.5 py-0.2 rounded text-[9.5px] font-medium bg-amber-500/10 text-amber-600 dark:text-amber-400 border border-amber-500/20"
          >
            {{ t('convProjectMissingPath') }}
          </span>
          <span
            v-if="(proj.projectIds?.length || 0) > 1"
            class="px-1.5 py-0.2 rounded text-[9.5px] font-mono bg-blue-500/10 text-blue-600 dark:text-blue-400 border border-blue-500/20"
            :title="(proj.projectIds || []).join(', ')"
          >
            {{ proj.projectIds?.length || 0 }} IDs
          </span>
        </div>
      </div>
    </div>
  </aside>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue';
import i18n from '../../shared/i18n';
import type { ConversationProjectGroup } from '../../types/conversations';
import { formatBytes } from '../../ui/conversationsHelpers';

const props = defineProps<{
  projects: ConversationProjectGroup[];
  selectedProjectKey: string;
  totalAll: number;
  totalSizeBytes: number;
  runningAll: number;
  lang: string;
}>();

defineEmits<{
  (e: 'select', key: string): void;
  (e: 'open-path', path: string): void;
}>();

const searchText = ref('');
const onlyNonEmpty = ref(true);

const t = (key: string) => {
  const dict = i18n[props.lang || 'zh'] || i18n.zh;
  return dict[key] || key;
};

const visibleProjects = computed(() => {
  const kw = searchText.value.trim().toLowerCase();
  const list = Array.isArray(props.projects) ? props.projects : [];
  return list.filter((p) => {
    if (!p) return false;
    if (onlyNonEmpty.value && (p.conversationCount || 0) === 0 && p.key !== props.selectedProjectKey) {
      return false;
    }
    if (!kw) return true;
    return (
      (p.name || '').toLowerCase().includes(kw) ||
      (p.path || '').toLowerCase().includes(kw) ||
      (p.key || '').toLowerCase().includes(kw)
    );
  });
});

function displayProjectName(proj: ConversationProjectGroup): string {
  if (proj.isUnassigned) return t('convProjectUnassigned');
  return proj.name || proj.key;
}

function projectIcon(proj: ConversationProjectGroup): string {
  if (proj.isUnassigned) return 'help_outline';
  if (proj.isVirtual) return 'category';
  if (!proj.pathExists) return 'folder_off';
  return 'folder_open';
}

function projectIconClass(proj: ConversationProjectGroup): string {
  if (proj.isUnassigned || proj.isVirtual) return 'text-slate-400';
  if (!proj.pathExists) return 'text-amber-500';
  return 'text-primary';
}
</script>
