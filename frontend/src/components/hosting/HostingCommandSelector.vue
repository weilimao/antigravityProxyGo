<template>
  <div ref="rootRef" class="relative w-full">
    <!-- 顶部标签与状态栏 -->
    <div class="flex items-center justify-between gap-2 mb-1.5">
      <label class="block text-[11.5px] font-bold text-outline dark:text-outline-variant">
        {{ t('hostingLabelCommand') }}
      </label>
      <div class="flex items-center gap-1.5">
        <span
          v-if="!online"
          :title="error || t('hostingCommandOfflineHint')"
          class="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-md bg-amber-500/10 text-amber-700 dark:text-amber-300 border border-amber-500/25 text-[10px] font-semibold"
        >
          <span class="w-1.5 h-1.5 rounded-full bg-amber-500"></span>
          <span>{{ t('hostingCommandOfflineTag') }}</span>
        </span>
        <span
          v-else-if="commands.length > 0"
          class="text-[10.5px] font-medium text-outline dark:text-slate-400 tabular-nums"
        >
          {{ commands.length }} {{ t('hostingCommandCountSuffix') }}
        </span>
        <button
          type="button"
          :disabled="loading"
          :title="t('hostingCommandRefresh')"
          @click.stop="$emit('refresh')"
          class="p-0.5 rounded-md text-outline hover:text-primary hover:bg-primary/10 transition-colors cursor-pointer disabled:opacity-50"
        >
          <span class="material-symbols-outlined text-[14px]" :class="{ 'animate-spin': loading }">sync</span>
        </button>
      </div>
    </div>

    <!-- 触发卡片按钮 -->
    <button
      ref="triggerRef"
      type="button"
      :title="triggerTooltip"
      @click="toggleMenu"
      @keydown.down.prevent="openMenu"
      @keydown.esc.stop.prevent="closeMenu"
      class="group w-full p-2.5 rounded-xl border text-left flex items-center gap-2.5 transition-all cursor-pointer focus:outline-none"
      :class="triggerClass"
    >
      <div
        class="w-9 h-9 rounded-lg flex items-center justify-center shrink-0 transition-transform group-hover:scale-[1.03]"
        :class="triggerIconTileClass"
      >
        <span class="material-symbols-outlined text-[19px]">{{ triggerIcon }}</span>
      </div>

      <div class="flex-1 min-w-0">
        <!-- 0 或 1 项：紧凑单卡视图 -->
        <template v-if="selectedList.length <= 1">
          <div class="flex items-center gap-1.5 min-w-0">
            <span
              class="text-[12.5px] font-bold truncate"
              :class="hasSelection ? 'font-mono text-on-surface dark:text-white' : 'text-on-surface/85 dark:text-slate-200'"
            >
              {{ triggerTitle }}
            </span>
            <span
              v-if="triggerBadgeText"
              class="shrink-0 px-1.5 py-0.5 rounded-full text-[9.5px] leading-none font-semibold border"
              :class="triggerBadgeClass"
            >
              {{ triggerBadgeText }}
            </span>
            <span
              v-if="selectedIsContextWarn"
              :title="t('hostingCommandContextWarnTitle')"
              class="shrink-0 px-1.5 py-0.5 rounded-full text-[9.5px] leading-none font-semibold bg-amber-500/[0.12] text-amber-700 dark:text-amber-300 border border-amber-500/25"
            >
              {{ t('hostingCommandContextWarnTag') }}
            </span>
          </div>
          <div class="text-[11px] text-outline dark:text-slate-400 truncate mt-0.5 leading-snug">
            {{ triggerDescription }}
          </div>
        </template>

        <!-- 2 项及以上：多选汇总 + 彩色可移除 Chip -->
        <template v-else>
          <div class="flex items-center gap-1.5 min-w-0">
            <span class="text-[12px] font-bold text-on-surface dark:text-white truncate">
              {{ selectedList.length }} {{ t('hostingCommandMultiSelectedSuffix') }}
            </span>
            <span
              v-if="hasAnyContextWarn"
              :title="t('hostingCommandContextWarnTitle')"
              class="shrink-0 px-1.5 py-0.5 rounded-full text-[9.5px] leading-none font-semibold bg-amber-500/[0.12] text-amber-700 dark:text-amber-300 border border-amber-500/25"
            >
              {{ t('hostingCommandContextWarnTag') }}
            </span>
          </div>
          <div class="flex flex-wrap gap-1 mt-1.5">
            <span
              v-for="item in selectedMetaList"
              :key="item.id"
              :title="item.tooltip"
              :class="item.chipClass"
              class="inline-flex items-center gap-1 pl-1.5 pr-1 py-0.5 rounded-md text-[10.5px] leading-none font-mono font-semibold border max-w-full"
            >
              <span class="material-symbols-outlined text-[11px] shrink-0">{{ item.icon }}</span>
              <span class="truncate max-w-[110px]">/{{ item.ref.name }}</span>
              <span
                role="button"
                tabindex="-1"
                :title="t('hostingCommandRemoveOne')"
                @click.stop="removeOne(item.ref)"
                class="rounded hover:bg-black/10 dark:hover:bg-white/15 p-0.5 -mr-0.5 transition-colors flex items-center justify-center"
              >
                <span class="material-symbols-outlined text-[11px]">close</span>
              </span>
            </span>
          </div>
        </template>
      </div>

      <div class="flex items-center gap-0.5 shrink-0">
        <span
          v-if="hasSelection"
          role="button"
          tabindex="-1"
          :title="t('hostingCommandClear')"
          @click.stop="selectNone"
          class="p-1 rounded-md text-outline/70 hover:text-on-surface dark:hover:text-white hover:bg-slate-200/70 dark:hover:bg-white/10 transition-colors"
        >
          <span class="material-symbols-outlined text-[15px]">close</span>
        </span>
        <span
          class="material-symbols-outlined text-[18px] text-outline transition-transform duration-150"
          :class="{ 'rotate-180 text-primary': open }"
        >
          expand_more
        </span>
      </div>
    </button>

    <!-- 浮层指令面板 -->
    <Teleport to="body">
      <div v-if="open" ref="portalRef" class="fixed inset-0 z-[80] pointer-events-none">
        <div
          ref="menuRef"
          :style="menuStyle"
          class="pointer-events-auto fixed w-[420px] max-w-[calc(100vw-24px)] flex flex-col bg-white/95 dark:bg-[#181f33]/95 backdrop-blur-md border border-outline-variant/60 dark:border-white/15 rounded-2xl shadow-2xl overflow-hidden select-none"
        >
          <!-- 搜索栏 -->
          <div class="p-2.5 border-b border-outline-variant/25 dark:border-white/10 bg-slate-50/70 dark:bg-white/[0.03] space-y-2 shrink-0">
            <div class="flex items-center gap-1.5 px-2.5 py-1.5 rounded-xl bg-white dark:bg-[#111726] border border-outline-variant/50 dark:border-white/15 focus-within:border-primary focus-within:ring-2 focus-within:ring-primary/15 transition-all">
              <span class="material-symbols-outlined text-[16px] text-outline shrink-0">search</span>
              <input
                ref="searchInputRef"
                v-model="searchQuery"
                type="text"
                :placeholder="t('hostingCommandSearchPlaceholder')"
                @keydown="onMenuKeydown"
                class="flex-1 min-w-0 bg-transparent text-[12px] text-on-surface dark:text-white placeholder:text-outline/70 focus:outline-none"
              />
              <button
                v-if="searchQuery"
                type="button"
                @click="searchQuery = ''"
                class="p-0.5 rounded text-outline hover:text-on-surface dark:hover:text-white cursor-pointer"
              >
                <span class="material-symbols-outlined text-[14px]">close</span>
              </button>
              <button
                type="button"
                :disabled="loading"
                :title="t('hostingCommandRefresh')"
                @click="$emit('refresh')"
                class="p-0.5 rounded text-outline hover:text-primary hover:bg-primary/10 transition-colors cursor-pointer disabled:opacity-50"
              >
                <span class="material-symbols-outlined text-[15px]" :class="{ 'animate-spin': loading }">sync</span>
              </button>
            </div>

            <!-- 分类胶囊筛选 -->
            <div class="flex items-center gap-1 overflow-x-auto pb-0.5 no-scrollbar">
              <button
                v-for="tab in categoryTabs"
                :key="tab.key"
                type="button"
                @click="activeCategory = tab.key"
                class="shrink-0 px-2 py-1 rounded-lg text-[10.5px] font-semibold transition-all cursor-pointer flex items-center gap-1"
                :class="activeCategory === tab.key
                  ? 'bg-primary text-white shadow-sm'
                  : 'bg-slate-200/60 dark:bg-white/[0.06] text-slate-600 dark:text-slate-300 hover:bg-slate-200 dark:hover:bg-white/10'"
              >
                <span>{{ tab.label }}</span>
                <span
                  class="tabular-nums text-[9.5px] px-1 rounded-full"
                  :class="activeCategory === tab.key ? 'bg-white/25 text-white' : 'bg-black/5 dark:bg-white/10 text-outline dark:text-slate-400'"
                >
                  {{ tab.count }}
                </span>
              </button>
            </div>
          </div>

          <!-- 已选顺序预览条 -->
          <div
            v-if="hasSelection"
            class="shrink-0 px-2.5 py-1.5 bg-primary/[0.04] dark:bg-primary/10 border-b border-primary/15 flex items-start gap-2"
          >
            <span class="shrink-0 text-[10px] font-bold text-primary dark:text-primary-fixed-dim mt-1">
              {{ t('hostingCommandSelectedOrderLabel') }}
            </span>
            <div class="flex-1 min-w-0 flex flex-wrap gap-1 max-h-[58px] overflow-y-auto">
              <span
                v-for="(item, idx) in selectedMetaList"
                :key="item.id"
                :title="item.tooltip"
                :class="item.chipClass"
                class="inline-flex items-center gap-1 pl-1 pr-0.5 py-0.5 rounded-md text-[10.5px] leading-none font-mono font-semibold border"
              >
                <span class="w-3.5 h-3.5 rounded bg-black/10 dark:bg-white/15 text-[9px] font-sans font-bold flex items-center justify-center shrink-0 tabular-nums">
                  {{ idx + 1 }}
                </span>
                <span class="truncate max-w-[120px]">/{{ item.ref.name }}</span>
                <button
                  type="button"
                  :title="t('hostingCommandRemoveOne')"
                  @click.stop="removeOne(item.ref)"
                  class="rounded p-0.5 hover:bg-black/10 dark:hover:bg-white/15 transition-colors cursor-pointer flex items-center justify-center"
                >
                  <span class="material-symbols-outlined text-[11px]">close</span>
                </button>
              </span>
            </div>
            <button
              type="button"
              @click.stop="selectNone"
              class="shrink-0 text-[10.5px] font-semibold text-outline hover:text-red-500 transition-colors cursor-pointer mt-0.5"
            >
              {{ t('hostingCommandClearShort') }}
            </button>
          </div>

          <!-- 离线提示条 -->
          <div
            v-if="!online"
            class="shrink-0 px-3 py-2 bg-amber-500/10 border-b border-amber-500/20 text-amber-700 dark:text-amber-300 text-[11px] flex items-start gap-2"
          >
            <span class="material-symbols-outlined text-[15px] mt-0.5 shrink-0">cloud_off</span>
            <span class="leading-relaxed">{{ t('hostingCommandOfflineHint') }}</span>
          </div>

          <!-- 列表区域 -->
          <div ref="listRef" class="overflow-y-auto max-h-[320px] p-1.5 space-y-1">
            <!-- 置顶：无（普通对话模式） -->
            <button
              v-if="showNoneOption"
              type="button"
              :data-flat-key="NONE_FLAT_KEY"
              @mouseenter="activeFlatKey = NONE_FLAT_KEY"
              @click="selectNone"
              class="w-full px-2.5 py-2 rounded-xl text-left flex items-center gap-2.5 transition-all cursor-pointer"
              :class="itemRowClass(!hasSelection, activeFlatKey === NONE_FLAT_KEY)"
            >
              <div class="w-7 h-7 rounded-lg bg-slate-500/10 text-slate-500 dark:text-slate-300 ring-1 ring-slate-500/15 flex items-center justify-center shrink-0">
                <span class="material-symbols-outlined text-[16px]">chat_bubble_outline</span>
              </div>
              <div class="flex-1 min-w-0">
                <div class="text-[12px] font-semibold text-on-surface dark:text-slate-100 truncate">
                  {{ t('hostingCommandNoneTitle') }}
                </div>
                <div class="text-[10.5px] text-outline dark:text-slate-400 truncate">
                  {{ t('hostingCommandNoneDesc') }}
                </div>
              </div>
              <span v-if="!hasSelection" class="material-symbols-outlined text-[17px] text-primary shrink-0">check_circle</span>
            </button>

            <div
              v-if="showNoneOption && sections.length > 0"
              class="mx-2 my-1 border-t border-outline-variant/20 dark:border-white/10"
            ></div>

            <!-- 空搜索结果 -->
            <div
              v-if="sections.length === 0 && !showNoneOption"
              class="py-10 text-center text-[12px] text-outline dark:text-slate-400 flex flex-col items-center gap-1.5"
            >
              <span class="material-symbols-outlined text-[28px] opacity-40">search_off</span>
              <span>{{ t('hostingCommandEmptySearch') }}</span>
            </div>

            <!-- 分组列表 -->
            <div v-for="section in sections" :key="section.category" class="space-y-0.5">
              <div class="sticky top-0 z-10 px-2.5 py-1 flex items-center gap-1.5 text-[10.5px] font-bold text-outline dark:text-slate-400 bg-white/95 dark:bg-[#181f33]/95 backdrop-blur-sm">
                <span class="material-symbols-outlined text-[13px]" :class="getCategoryStyle(section.category).iconClass">
                  {{ getCategoryStyle(section.category).sectionIcon }}
                </span>
                <span>{{ getCategoryLabel(section.category, isEn) }}</span>
                <span class="text-[9.5px] font-mono opacity-70 tabular-nums">({{ section.items.length }})</span>
              </div>

              <!-- 插件分组（支持折叠/展开） -->
              <template v-if="section.category === 'plugin' && section.pluginGroups">
                <div v-for="pGroup in section.pluginGroups" :key="pGroup.pluginName" class="space-y-0.5">
                  <button
                    type="button"
                    @click="togglePluginGroup(pGroup)"
                    class="w-full px-2.5 py-1.5 rounded-lg flex items-center justify-between gap-2 text-left hover:bg-slate-100/80 dark:hover:bg-white/[0.06] transition-colors cursor-pointer"
                  >
                    <span class="flex items-center gap-1.5 min-w-0">
                      <span class="w-1.5 h-1.5 rounded-full bg-teal-500/80 shrink-0"></span>
                      <span class="text-[11px] font-semibold text-slate-700 dark:text-slate-200 truncate">
                        {{ pGroup.pluginLabel }}
                      </span>
                      <span class="text-[10px] px-1.5 py-0.5 rounded-full bg-teal-500/10 text-teal-700 dark:text-teal-300 font-mono tabular-nums shrink-0">
                        {{ pGroup.items.length }}
                      </span>
                    </span>
                    <span
                      class="material-symbols-outlined text-[15px] text-outline transition-transform duration-150 shrink-0"
                      :class="{ '-rotate-90': isPluginCollapsed(pGroup) }"
                    >
                      expand_more
                    </span>
                  </button>

                  <div v-if="!isPluginCollapsed(pGroup)" class="pl-2 space-y-0.5">
                    <button
                      v-for="entry in pGroup.items"
                      :key="entry.key"
                      type="button"
                      :data-flat-key="entry.key"
                      :title="buildEntryTooltip(entry)"
                      @mouseenter="activeFlatKey = entry.key"
                      @click="toggleEntry(entry)"
                      class="w-full px-2.5 py-2 rounded-xl text-left flex items-center gap-2.5 transition-all cursor-pointer"
                      :class="itemRowClass(isEntrySelected(entry), activeFlatKey === entry.key)"
                    >
                      <div
                        class="w-7 h-7 rounded-lg flex items-center justify-center shrink-0"
                        :class="getCategoryStyle(entry.category).tileClass"
                      >
                        <span class="material-symbols-outlined text-[15px]">{{ getSlashCommandIcon(entry) }}</span>
                      </div>
                      <div class="flex-1 min-w-0">
                        <div class="flex items-center gap-1.5 min-w-0">
                          <span class="text-[12px] font-mono font-semibold text-on-surface dark:text-slate-100 truncate">
                            /{{ entry.name }}
                          </span>
                          <span class="shrink-0 px-1.5 py-0.5 rounded-full text-[9.5px] leading-none font-medium border bg-teal-500/10 text-teal-700 dark:text-teal-300 border-teal-500/20 max-w-[110px] truncate">
                            {{ entry.pluginLabel || entry.pluginName }}
                          </span>
                        </div>
                        <div v-if="entryDesc(entry)" class="text-[10.5px] text-outline dark:text-slate-400 truncate mt-0.5">
                          {{ entryDesc(entry) }}
                        </div>
                      </div>
                      <span
                        class="w-[18px] h-[18px] rounded-[5px] border flex items-center justify-center shrink-0 transition-all"
                        :class="isEntrySelected(entry)
                          ? 'bg-primary border-primary text-white shadow-sm'
                          : 'border-outline-variant/60 dark:border-white/25 bg-white/70 dark:bg-white/[0.03]'"
                      >
                        <span v-if="isEntrySelected(entry)" class="material-symbols-outlined text-[13px] font-bold">check</span>
                      </span>
                    </button>
                  </div>
                </div>
              </template>

              <!-- 其他分组（系统/工作流/自定义/内置） -->
              <template v-else>
                <button
                  v-for="entry in section.items"
                  :key="entry.key"
                  type="button"
                  :data-flat-key="entry.key"
                  :title="buildEntryTooltip(entry)"
                  @mouseenter="activeFlatKey = entry.key"
                  @click="toggleEntry(entry)"
                  class="w-full px-2.5 py-2 rounded-xl text-left flex items-center gap-2.5 transition-all cursor-pointer"
                  :class="itemRowClass(isEntrySelected(entry), activeFlatKey === entry.key)"
                >
                  <div
                    class="w-7 h-7 rounded-lg flex items-center justify-center shrink-0"
                    :class="getCategoryStyle(entry.category).tileClass"
                  >
                    <span class="material-symbols-outlined text-[15px]">{{ getSlashCommandIcon(entry) }}</span>
                  </div>
                  <div class="flex-1 min-w-0">
                    <div class="flex items-center gap-1.5 min-w-0">
                      <span class="text-[12px] font-mono font-semibold text-on-surface dark:text-slate-100 truncate">
                        /{{ entry.name }}
                      </span>
                      <span
                        v-if="isGoalEntry(entry)"
                        class="shrink-0 px-1.5 py-0.5 rounded-full text-[9.5px] leading-none font-bold bg-primary text-white"
                      >
                        {{ t('hostingCommandRecommendedTag') }}
                      </span>
                      <span
                        v-else-if="isCommandContextWarning(entry)"
                        :title="t('hostingCommandContextWarnTitle')"
                        class="shrink-0 px-1.5 py-0.5 rounded-full text-[9.5px] leading-none font-semibold bg-amber-500/[0.12] text-amber-700 dark:text-amber-300 border border-amber-500/25"
                      >
                        {{ t('hostingCommandContextWarnTag') }}
                      </span>
                    </div>
                    <div v-if="entryDesc(entry)" class="text-[10.5px] text-outline dark:text-slate-400 truncate mt-0.5">
                      {{ entryDesc(entry) }}
                    </div>
                  </div>
                  <span
                    class="w-[18px] h-[18px] rounded-[5px] border flex items-center justify-center shrink-0 transition-all"
                    :class="isEntrySelected(entry)
                      ? 'bg-primary border-primary text-white shadow-sm'
                      : 'border-outline-variant/60 dark:border-white/25 bg-white/70 dark:bg-white/[0.03]'"
                  >
                    <span v-if="isEntrySelected(entry)" class="material-symbols-outlined text-[13px] font-bold">check</span>
                  </span>
                </button>
              </template>
            </div>
          </div>

          <!-- 底部信息栏 -->
          <div class="shrink-0 px-3 py-1.5 border-t border-outline-variant/25 dark:border-white/10 bg-slate-50/70 dark:bg-white/[0.03] flex items-center justify-between gap-2 text-[10px] text-outline dark:text-slate-400">
            <span class="truncate">{{ online ? t('hostingCommandFooterOnline') : t('hostingCommandFooterOffline') }}</span>
            <div class="flex items-center gap-2 shrink-0">
              <span class="hidden sm:inline opacity-80">{{ t('hostingCommandFooterKeys') }}</span>
              <button
                type="button"
                @click="closeMenu"
                class="px-2.5 py-1 rounded-lg bg-primary text-white hover:bg-primary/90 text-[10.5px] font-bold transition-colors cursor-pointer"
              >
                {{ t('hostingCommandDone') }}
              </button>
            </div>
          </div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';
import i18n from '../../shared/i18n';
import type { SlashCommandCategory, SlashCommandEntry, SlashCommandRef } from '../../types/hosting';
import state from '../../ui/dashboardState';
import {
  buildSingleRefBadgeInfo,
  COMMAND_CATEGORY_ORDER,
  countCommandsByCategory,
  filterSlashCommands,
  findSlashCommandEntryForRef,
  getCategoryLabel,
  getCategoryStyle,
  getCommandDescription,
  getSlashCommandIcon,
  groupSlashCommandsForMenu,
  isCommandContextWarning,
  isGoalSystemRef,
  isRefSelected,
  normalizeSlashCommandRefs,
  removeSlashCommandRef,
  shouldDefaultCollapsePluginMulti,
  slashCommandRefIdentity,
  toggleSlashCommandRef,
  type PluginCommandGroup,
} from '../../ui/hostingCommands';

const NONE_FLAT_KEY = '__none__';

const props = defineProps<{
  selected: SlashCommandRef[];
  commands: SlashCommandEntry[];
  online: boolean;
  error?: string;
  loading?: boolean;
}>();

const emit = defineEmits<{
  (e: 'update:selected', value: SlashCommandRef[]): void;
  (e: 'refresh'): void;
}>();

const isEn = computed(() => state.currentLanguage === 'en');
const t = (key: string) => {
  const dict = i18n[state.currentLanguage || 'zh'] || i18n.zh;
  return dict[key] || key;
};

const rootRef = ref<HTMLElement | null>(null);
const triggerRef = ref<HTMLElement | null>(null);
const portalRef = ref<HTMLElement | null>(null);
const menuRef = ref<HTMLElement | null>(null);
const listRef = ref<HTMLElement | null>(null);
const searchInputRef = ref<HTMLInputElement | null>(null);

const open = ref(false);
const searchQuery = ref('');
const activeCategory = ref<'all' | SlashCommandCategory>('all');
const activeFlatKey = ref(NONE_FLAT_KEY);
const pluginCollapseOverrides = ref<Record<string, boolean>>({});
const menuPos = ref({ top: 0, left: 0 });

const selectedList = computed(() => normalizeSlashCommandRefs(props.selected || []));
const hasSelection = computed(() => selectedList.value.length > 0);
const primaryRef = computed<SlashCommandRef | null>(() => selectedList.value[0] || null);
const selectedEntry = computed(() =>
  primaryRef.value ? findSlashCommandEntryForRef(props.commands, primaryRef.value) : null
);
const selectedMetaList = computed(() =>
  selectedList.value.map((ref) => {
    const entry = findSlashCommandEntryForRef(props.commands, ref);
    const badge = buildSingleRefBadgeInfo(ref, props.commands, isEn.value);
    return {
      id: slashCommandRefIdentity(ref),
      ref,
      entry,
      icon: badge.icon,
      chipClass: badge.badgeClass,
      tooltip: badge.title,
      isContextWarn: entry ? isCommandContextWarning(entry) : false,
    };
  })
);
const counts = computed(() => countCommandsByCategory(props.commands));
const filtered = computed(() => filterSlashCommands(props.commands, activeCategory.value, searchQuery.value));
const sections = computed(() => groupSlashCommandsForMenu(filtered.value));

const categoryTabs = computed(() => {
  const tabs: { key: 'all' | SlashCommandCategory; label: string; count: number }[] = [
    { key: 'all', label: isEn.value ? 'All' : '全部', count: counts.value.all },
  ];
  for (const cat of COMMAND_CATEGORY_ORDER) {
    if (counts.value[cat] > 0) {
      tabs.push({ key: cat, label: getCategoryLabel(cat, isEn.value), count: counts.value[cat] });
    }
  }
  return tabs;
});

const showNoneOption = computed(() => {
  if (activeCategory.value !== 'all') return false;
  const q = searchQuery.value.trim().toLowerCase();
  if (!q) return true;
  return ['无', '普通', 'none', 'standard', 'plain', 'default'].some((kw) => kw.includes(q) || q.includes(kw));
});

const triggerClass = computed(() => {
  if (!hasSelection.value) {
    return 'bg-slate-50 dark:bg-[#141928] border-outline-variant/45 hover:border-primary/50 focus:border-primary';
  }
  if (open.value) {
    return 'bg-primary/[0.07] dark:bg-primary/15 border-primary ring-2 ring-primary/15';
  }
  return 'bg-primary/[0.05] dark:bg-primary/10 border-primary/25 hover:border-primary/55';
});

const triggerIconTileClass = computed(() => {
  if (!hasSelection.value) {
    return 'bg-slate-200/70 dark:bg-white/10 text-slate-500 dark:text-slate-300';
  }
  if (selectedList.value.length > 1) {
    return getCategoryStyle('system').tileClass;
  }
  const cat = selectedEntry.value?.category || (primaryRef.value?.pluginName ? 'plugin' : 'system');
  return getCategoryStyle(cat).tileClass;
});

const triggerIcon = computed(() => {
  if (!hasSelection.value) return 'chat_bubble_outline';
  if (selectedList.value.length > 1) return 'layers';
  if (selectedEntry.value) return getSlashCommandIcon(selectedEntry.value);
  return primaryRef.value && isGoalSystemRef(primaryRef.value) ? 'timer' : 'terminal';
});

const triggerTitle = computed(() => {
  if (!primaryRef.value) return t('hostingCommandNoneTitle');
  return `/${primaryRef.value.name}`;
});

const triggerBadgeText = computed(() => {
  if (!primaryRef.value) return '';
  if (isGoalSystemRef(primaryRef.value)) return t('hostingCommandRecommendedTag');
  if (selectedEntry.value?.pluginLabel) return selectedEntry.value.pluginLabel;
  if (primaryRef.value.pluginName) return primaryRef.value.pluginName;
  if (selectedEntry.value) return getCategoryLabel(selectedEntry.value.category, isEn.value);
  return '';
});

const triggerBadgeClass = computed(() => {
  if (primaryRef.value && isGoalSystemRef(primaryRef.value)) {
    return 'bg-primary text-white border-primary';
  }
  const cat = selectedEntry.value?.category || (primaryRef.value?.pluginName ? 'plugin' : 'system');
  return getCategoryStyle(cat).badgeClass;
});

const selectedIsContextWarn = computed(() =>
  selectedEntry.value ? isCommandContextWarning(selectedEntry.value) : false
);

const hasAnyContextWarn = computed(() => selectedMetaList.value.some((it) => it.isContextWarn));

const triggerDescription = computed(() => {
  if (!primaryRef.value) return t('hostingCommandNoneDesc');
  if (selectedEntry.value) {
    const desc = getCommandDescription(selectedEntry.value, isEn.value);
    if (desc) return desc;
  }
  if (isGoalSystemRef(primaryRef.value)) {
    return t('hostingGoalHint');
  }
  return primaryRef.value.pluginName
    ? `${primaryRef.value.pluginName} · /${primaryRef.value.name}`
    : `/${primaryRef.value.name}`;
});

const triggerTooltip = computed(() => {
  if (!hasSelection.value) return t('hostingCommandNoneDesc');
  if (selectedMetaList.value.length > 1) {
    return selectedMetaList.value.map((m, idx) => `${idx + 1}. ${m.tooltip}`).join('\n');
  }
  return selectedMetaList.value[0]?.tooltip || '';
});

const menuStyle = computed(() => ({
  top: `${menuPos.value.top}px`,
  left: `${menuPos.value.left}px`,
}));

const navigableItems = computed<{ key: string; entry: SlashCommandEntry | null }[]>(() => {
  const out: { key: string; entry: SlashCommandEntry | null }[] = [];
  if (showNoneOption.value) {
    out.push({ key: NONE_FLAT_KEY, entry: null });
  }
  for (const section of sections.value) {
    if (section.category === 'plugin' && section.pluginGroups) {
      for (const pGroup of section.pluginGroups) {
        if (isPluginCollapsed(pGroup)) continue;
        for (const entry of pGroup.items) {
          out.push({ key: entry.key, entry });
        }
      }
    } else {
      for (const entry of section.items) {
        out.push({ key: entry.key, entry });
      }
    }
  }
  return out;
});

watch(navigableItems, (list) => {
  if (list.length === 0) {
    activeFlatKey.value = '';
    return;
  }
  if (!list.some((it) => it.key === activeFlatKey.value)) {
    activeFlatKey.value = list[0].key;
  }
});

function isPluginCollapsed(group: PluginCommandGroup): boolean {
  const hasQuery = searchQuery.value.trim().length > 0;
  if (hasQuery) return false;
  const override = pluginCollapseOverrides.value[group.pluginName];
  if (typeof override === 'boolean') return override;
  return shouldDefaultCollapsePluginMulti(group, selectedList.value, false);
}

function togglePluginGroup(group: PluginCommandGroup) {
  const current = isPluginCollapsed(group);
  pluginCollapseOverrides.value = {
    ...pluginCollapseOverrides.value,
    [group.pluginName]: !current,
  };
}

function isGoalEntry(entry: SlashCommandEntry): boolean {
  return isGoalSystemRef({
    name: entry.name,
    type: entry.type,
    pluginName: entry.pluginName || '',
  });
}

function isEntrySelected(entry: SlashCommandEntry): boolean {
  return isRefSelected(selectedList.value, entry);
}

function entryDesc(entry: SlashCommandEntry): string {
  return getCommandDescription(entry, isEn.value);
}

function buildEntryTooltip(entry: SlashCommandEntry): string {
  const parts = [`/${entry.name}`];
  if (entry.pluginLabel) parts.push(`[${entry.pluginLabel}]`);
  const desc = entryDesc(entry);
  if (desc) parts.push(`\n${desc}`);
  return parts.join(' ');
}

function itemRowClass(selected: boolean, active: boolean): string {
  if (selected && active) return 'bg-primary/[0.14] ring-1 ring-primary/35';
  if (selected) return 'bg-primary/[0.08] ring-1 ring-primary/20';
  if (active) return 'bg-slate-100 dark:bg-white/[0.08]';
  return 'hover:bg-slate-100/80 dark:hover:bg-white/[0.06]';
}

function updatePosition() {
  if (!triggerRef.value) return;
  const rect = triggerRef.value.getBoundingClientRect();
  const estWidth = Math.min(420, window.innerWidth - 24);
  const estHeight = menuRef.value?.offsetHeight || 480;
  const pad = 12;
  let top = rect.bottom + 6;
  if (top + estHeight > window.innerHeight - pad && rect.top - estHeight - 6 >= pad) {
    top = rect.top - estHeight - 6;
  }
  const maxTop = Math.max(pad, window.innerHeight - estHeight - pad);
  const maxLeft = Math.max(pad, window.innerWidth - estWidth - pad);
  menuPos.value = {
    top: Math.max(pad, Math.min(top, maxTop)),
    left: Math.max(pad, Math.min(rect.left, maxLeft)),
  };
}

function openMenu() {
  if (open.value) return;
  open.value = true;
  searchQuery.value = '';
  activeCategory.value = 'all';
  pluginCollapseOverrides.value = {};
  activeFlatKey.value = selectedEntry.value?.key || NONE_FLAT_KEY;
  void nextTick(() => {
    updatePosition();
    searchInputRef.value?.focus();
    document.addEventListener('mousedown', onOutsideMouseDown, true);
    document.addEventListener('keydown', onGlobalKeyDown, true);
    document.addEventListener('scroll', onOutsideScroll, true);
    window.addEventListener('resize', closeMenu);
  });
}

function toggleMenu() {
  if (open.value) closeMenu();
  else openMenu();
}

function closeMenu() {
  if (!open.value) return;
  open.value = false;
  document.removeEventListener('mousedown', onOutsideMouseDown, true);
  document.removeEventListener('keydown', onGlobalKeyDown, true);
  document.removeEventListener('scroll', onOutsideScroll, true);
  window.removeEventListener('resize', closeMenu);
}

function onOutsideMouseDown(event: MouseEvent) {
  const target = event.target as Node | null;
  if (!target) return;
  if (rootRef.value?.contains(target)) return;
  if (portalRef.value?.contains(target)) return;
  closeMenu();
}

function onOutsideScroll(event: Event) {
  const target = event.target as Node | null;
  if (target && portalRef.value?.contains(target)) return;
  closeMenu();
}

function onGlobalKeyDown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    closeMenu();
  }
}

function onMenuKeydown(event: KeyboardEvent) {
  const items = navigableItems.value;
  if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
    event.preventDefault();
    if (items.length === 0) return;
    const idx = items.findIndex((it) => it.key === activeFlatKey.value);
    const nextIdx =
      event.key === 'ArrowDown'
        ? (idx + 1 + items.length) % items.length
        : (idx - 1 + items.length) % items.length;
    activeFlatKey.value = items[nextIdx].key;
    void nextTick(() => {
      const el = listRef.value?.querySelector(`[data-flat-key="${CSS.escape(activeFlatKey.value)}"]`) as HTMLElement | null;
      el?.scrollIntoView({ block: 'nearest' });
    });
  } else if (event.key === 'Enter') {
    event.preventDefault();
    const hit = items.find((it) => it.key === activeFlatKey.value);
    if (!hit) return;
    if (hit.entry) toggleEntry(hit.entry);
    else selectNone();
  }
}

function toggleEntry(entry: SlashCommandEntry) {
  emit('update:selected', toggleSlashCommandRef(selectedList.value, entry));
  void nextTick(() => updatePosition());
}

function removeOne(ref: SlashCommandRef) {
  emit('update:selected', removeSlashCommandRef(selectedList.value, ref));
  if (open.value) {
    void nextTick(() => updatePosition());
  }
}

function selectNone() {
  emit('update:selected', []);
  if (open.value) {
    void nextTick(() => updatePosition());
  }
}

onBeforeUnmount(() => {
  closeMenu();
});
</script>
