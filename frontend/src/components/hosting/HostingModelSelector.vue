<template>
  <div ref="rootRef" class="relative w-full">
    <button
      ref="triggerRef"
      type="button"
      :title="display.title"
      @click="toggleMenu"
      @keydown.esc.stop.prevent="closeMenu"
      class="w-full px-3 py-2 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 hover:border-primary/60 rounded-xl text-[12.5px] text-on-surface dark:text-white focus:outline-none focus:border-primary cursor-pointer flex items-center justify-between gap-2 transition-colors"
    >
      <span class="flex items-center gap-1.5 min-w-0">
        <span
          class="material-symbols-outlined text-[15px] shrink-0"
          :class="display.mode === 'orchestrator-custom' || display.mode === 'orchestrator-preset' ? 'text-primary' : 'text-outline dark:text-slate-400'"
        >
          {{ triggerIcon }}
        </span>
        <span class="truncate">{{ display.label }}</span>
        <span
          v-if="display.mode === 'legacy'"
          class="shrink-0 px-1.5 py-0.5 text-[10px] rounded bg-amber-500/10 text-amber-700 dark:text-amber-300 border border-amber-500/25 font-medium"
        >
          {{ t('hostingModelLegacyTag') }}
        </span>
        <span
          v-else-if="display.tagTitle"
          class="shrink-0 px-1.5 py-0.5 text-[10px] leading-none rounded-full bg-slate-200/80 dark:bg-white/10 text-slate-600 dark:text-slate-300 font-medium"
        >
          {{ display.tagTitle }}
        </span>
      </span>
      <span
        class="material-symbols-outlined text-[18px] text-outline shrink-0 transition-transform"
        :class="{ 'rotate-180': open }"
      >
        expand_more
      </span>
    </button>

    <Teleport to="body">
      <div v-if="open" ref="portalRef" class="fixed inset-0 z-[80] pointer-events-none">
        <!-- 一级主菜单 -->
        <div
          ref="mainMenuRef"
          :style="mainMenuStyle"
          class="pointer-events-auto fixed w-[308px] max-w-[calc(100vw-24px)] max-h-[min(440px,calc(100vh-24px))] overflow-y-auto bg-white dark:bg-[#1a2135] border border-outline-variant/60 dark:border-white/15 rounded-xl shadow-2xl py-1.5 select-none"
        >
          <!-- 默认推荐 -->
          <button
            type="button"
            @mouseenter="clearSubmenus"
            @click="choose('', '')"
            class="w-full px-3 py-2 text-left text-[12.5px] flex items-center justify-between gap-2 hover:bg-slate-100 dark:hover:bg-white/10 transition-colors cursor-pointer"
            :class="!modelId ? 'text-primary font-semibold bg-primary/5 dark:bg-primary/10' : 'text-on-surface dark:text-slate-100'"
          >
            <span class="truncate">{{ defaultLabel }}</span>
            <span v-if="!modelId" class="material-symbols-outlined text-[16px] text-primary shrink-0">check</span>
          </button>

          <div
            v-if="hasAnyModel"
            class="my-1 border-t border-outline-variant/25 dark:border-white/10"
          ></div>

          <div
            v-if="!hasAnyModel"
            class="px-3 py-4 text-center text-[11.5px] text-outline dark:text-slate-400"
          >
            {{ t('hostingModelNoModels') }}
          </div>

          <!-- 普通分组模型 -->
          <div
            v-for="group in menu.groups"
            :key="group.groupKey"
            @mouseenter="openStandardGroup($event, group)"
            @click="handleStandardGroupClick($event, group)"
            class="px-3 py-2 text-[12.5px] flex items-center justify-between gap-2 cursor-pointer transition-colors"
            :class="hoveredStandardGroup?.groupKey === group.groupKey
              ? 'bg-slate-100 dark:bg-white/10'
              : 'hover:bg-slate-100 dark:hover:bg-white/10'"
          >
            <span class="flex items-center gap-1.5 min-w-0">
              <span class="material-symbols-outlined text-[15px] text-primary/80 shrink-0">auto_awesome</span>
              <span class="font-medium text-on-surface dark:text-slate-100 truncate">{{ group.displayName }}</span>
              <span class="text-[11.5px] text-outline dark:text-slate-400 truncate">
                {{ groupDisplayVariant(group, false)?.thinkingDisplayName || '' }}
              </span>
              <span
                v-if="group.tagTitle"
                class="shrink-0 px-1.5 py-0.5 text-[10px] leading-none rounded-full bg-slate-200/80 dark:bg-white/10 text-slate-600 dark:text-slate-300 font-medium"
              >
                {{ group.tagTitle }}
              </span>
            </span>
            <span class="flex items-center gap-1 shrink-0">
              <span v-if="isStandardGroupSelected(group)" class="material-symbols-outlined text-[15px] text-primary">check</span>
              <span class="material-symbols-outlined text-[16px] text-outline/80">chevron_right</span>
            </span>
          </div>

          <!-- Orchestrator 入口 -->
          <template v-if="hasOrchestrator">
            <div class="my-1 border-t border-outline-variant/25 dark:border-white/10"></div>
            <div
              @mouseenter="openOrchestratorMenu($event)"
              @click="openOrchestratorMenu($event)"
              class="px-3 py-2 text-[12.5px] flex items-center justify-between gap-2 cursor-pointer transition-colors"
              :class="orchestratorMenuOpen
                ? 'bg-slate-100 dark:bg-white/10'
                : 'hover:bg-slate-100 dark:hover:bg-white/10'"
            >
              <span class="flex items-center gap-1.5 min-w-0">
                <span class="font-semibold text-on-surface dark:text-slate-100 shrink-0">{{ t('hostingModelOrchestrator') }}</span>
                <span v-if="orchestratorSummary" class="text-[11.5px] text-outline dark:text-slate-400 truncate">
                  {{ orchestratorSummary }}
                </span>
                <span
                  v-if="orchestratorTag"
                  class="shrink-0 px-1.5 py-0.5 text-[10px] leading-none rounded-full bg-slate-200/80 dark:bg-white/10 text-slate-600 dark:text-slate-300 font-medium"
                >
                  {{ orchestratorTag }}
                </span>
              </span>
              <span class="flex items-center gap-1 shrink-0">
                <span v-if="isOrchestratorSelected" class="material-symbols-outlined text-[15px] text-primary">check</span>
                <span class="material-symbols-outlined text-[16px] text-outline/80">chevron_right</span>
              </span>
            </div>
          </template>

          <!-- 未归组的普通模型 -->
          <template v-if="menu.ungrouped.length > 0">
            <div class="my-1 border-t border-outline-variant/25 dark:border-white/10"></div>
            <button
              v-for="item in menu.ungrouped"
              :key="item.modelId"
              type="button"
              :title="`${item.label} (${item.modelId})`"
              @mouseenter="clearSubmenus"
              @click="choose(item.modelId, '')"
              class="w-full px-3 py-2 text-left text-[12.5px] flex items-center justify-between gap-2 hover:bg-slate-100 dark:hover:bg-white/10 transition-colors cursor-pointer"
              :class="!executionModelId && modelId === item.modelId ? 'text-primary font-semibold' : 'text-on-surface dark:text-slate-100'"
            >
              <span class="truncate">{{ item.label }}</span>
              <span v-if="!executionModelId && modelId === item.modelId" class="material-symbols-outlined text-[15px] text-primary shrink-0">check</span>
            </button>
          </template>
        </div>

        <!-- 二级菜单：普通模型思考深度 -->
        <div
          v-if="hoveredStandardGroup"
          :style="subMenuStyle"
          class="pointer-events-auto fixed w-[160px] max-h-[min(320px,calc(100vh-24px))] overflow-y-auto bg-white dark:bg-[#1a2135] border border-outline-variant/60 dark:border-white/15 rounded-xl shadow-2xl py-1.5 select-none"
        >
          <button
            v-for="v in hoveredStandardGroup.variants"
            :key="v.modelId"
            type="button"
            :title="`${v.label} (${v.modelId})`"
            @click="choose(v.modelId, '')"
            class="w-full px-3 py-1.5 text-left text-[12.5px] flex items-center justify-between gap-2 hover:bg-slate-100 dark:hover:bg-white/10 transition-colors cursor-pointer"
            :class="!executionModelId && modelId === v.modelId ? 'text-primary font-semibold bg-primary/5 dark:bg-primary/10' : 'text-on-surface dark:text-slate-100'"
          >
            <span>{{ v.thinkingDisplayName }}</span>
            <span v-if="!executionModelId && modelId === v.modelId" class="material-symbols-outlined text-[15px] text-primary shrink-0">check</span>
          </button>
        </div>

        <!-- 二级菜单：Orchestrator（可组合 Planner + 官方预设） -->
        <div
          v-if="orchestratorMenuOpen"
          :style="subMenuStyle"
          class="pointer-events-auto fixed w-[250px] max-w-[calc(100vw-24px)] max-h-[min(400px,calc(100vh-24px))] overflow-y-auto bg-white dark:bg-[#1a2135] border border-outline-variant/60 dark:border-white/15 rounded-xl shadow-2xl py-1.5 select-none"
        >
          <template v-if="menu.orchestrator.planners.length > 0">
            <div class="px-3 py-1 text-[10.5px] font-semibold text-outline dark:text-slate-400 flex items-center justify-between gap-2">
              <span>{{ t('hostingModelOrchestratorPlanners') }}</span>
              <span
                v-if="menu.orchestrator.executorLabel"
                class="truncate max-w-[120px] opacity-80 font-normal"
                :title="`${t('hostingModelOrchestratorExecutorPrefix')}: ${menu.orchestrator.executorLabel} (${menu.orchestrator.executorModelId})`"
              >
                {{ menu.orchestrator.executorLabel }}
              </span>
            </div>
            <div
              v-for="planner in menu.orchestrator.planners"
              :key="planner.groupKey"
              @mouseenter="openOrchestratorPlanner($event, planner)"
              @click="handleOrchestratorPlannerClick($event, planner)"
              class="px-3 py-2 text-[12.5px] flex items-center justify-between gap-2 cursor-pointer transition-colors"
              :class="hoveredPlannerGroup?.groupKey === planner.groupKey
                ? 'bg-slate-100 dark:bg-white/10'
                : 'hover:bg-slate-100 dark:hover:bg-white/10'"
            >
              <span class="flex items-center gap-1.5 min-w-0">
                <span class="material-symbols-outlined text-[15px] text-primary/80 shrink-0">auto_awesome</span>
                <span class="font-medium text-on-surface dark:text-slate-100 truncate">{{ planner.displayName }}</span>
                <span class="text-[11.5px] text-outline dark:text-slate-400 truncate">
                  {{ groupDisplayVariant(planner, true)?.thinkingDisplayName || '' }}
                </span>
              </span>
              <span class="flex items-center gap-1 shrink-0">
                <span v-if="isPlannerGroupSelected(planner)" class="material-symbols-outlined text-[15px] text-primary">check</span>
                <span class="material-symbols-outlined text-[16px] text-outline/80">chevron_right</span>
              </span>
            </div>
          </template>

          <template v-if="menu.orchestrator.presets.length > 0">
            <div
              v-if="menu.orchestrator.planners.length > 0"
              class="my-1 border-t border-outline-variant/25 dark:border-white/10"
            ></div>
            <div class="px-3 py-1 text-[10.5px] font-semibold text-outline dark:text-slate-400">
              {{ t('hostingModelOrchestratorPresets') }}
            </div>
            <button
              v-for="preset in menu.orchestrator.presets"
              :key="preset.modelId"
              type="button"
              :title="`${preset.label} (${preset.modelId})`"
              @mouseenter="hoveredPlannerGroup = null"
              @click="choose(preset.modelId, '')"
              class="w-full px-3 py-1.5 text-left text-[12px] flex items-center justify-between gap-2 hover:bg-slate-100 dark:hover:bg-white/10 transition-colors cursor-pointer"
              :class="!executionModelId && modelId === preset.modelId ? 'text-primary font-semibold bg-primary/5 dark:bg-primary/10' : 'text-on-surface dark:text-slate-100'"
            >
              <span class="flex items-center gap-1.5 min-w-0">
                <span class="truncate">{{ formatPresetDisplayLabel(preset.label) }}</span>
                <span
                  v-if="preset.tagTitle"
                  class="shrink-0 px-1.5 py-0.5 text-[10px] leading-none rounded-full bg-slate-200/80 dark:bg-white/10 text-slate-600 dark:text-slate-300 font-medium"
                >
                  {{ preset.tagTitle }}
                </span>
              </span>
              <span v-if="!executionModelId && modelId === preset.modelId" class="material-symbols-outlined text-[15px] text-primary shrink-0">check</span>
            </button>
          </template>
        </div>

        <!-- 三级菜单：Orchestrator Planner 思考深度 -->
        <div
          v-if="orchestratorMenuOpen && hoveredPlannerGroup"
          :style="thirdMenuStyle"
          class="pointer-events-auto fixed w-[160px] max-h-[min(320px,calc(100vh-24px))] overflow-y-auto bg-white dark:bg-[#1a2135] border border-outline-variant/60 dark:border-white/15 rounded-xl shadow-2xl py-1.5 select-none"
        >
          <button
            v-for="v in hoveredPlannerGroup.variants"
            :key="v.modelId"
            type="button"
            :title="`${v.label} (${v.modelId} / exec: ${menu.orchestrator.executorModelId})`"
            @click="choose(v.modelId, menu.orchestrator.executorModelId || '')"
            class="w-full px-3 py-1.5 text-left text-[12.5px] flex items-center justify-between gap-2 hover:bg-slate-100 dark:hover:bg-white/10 transition-colors cursor-pointer"
            :class="Boolean(executionModelId) && modelId === v.modelId ? 'text-primary font-semibold bg-primary/5 dark:bg-primary/10' : 'text-on-surface dark:text-slate-100'"
          >
            <span>{{ v.thinkingDisplayName }}</span>
            <span v-if="Boolean(executionModelId) && modelId === v.modelId" class="material-symbols-outlined text-[15px] text-primary shrink-0">check</span>
          </button>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref } from 'vue';
import i18n from '../../shared/i18n';
import type { ModelCatalog, ModelGroup, ModelOption, ModelVariant } from '../../types/hosting';
import state from '../../ui/dashboardState';
import {
  buildHostingMenuModel,
  formatPresetDisplayLabel,
  getGroupDisplayVariant,
  resolveHostingModelDisplay,
  resolveOrchestratorSummary,
} from '../../ui/hostingModelGroups';

const props = defineProps<{
  modelId: string;
  executionModelId?: string;
  models: ModelOption[];
  catalog?: ModelCatalog | null;
  defaultLabel: string;
}>();

const emit = defineEmits<{
  (e: 'select', payload: { modelId: string; executionModelId: string }): void;
}>();

const t = (key: string) => {
  const dict = i18n[state.currentLanguage || 'zh'] || i18n.zh;
  return dict[key] || key;
};

const rootRef = ref<HTMLElement | null>(null);
const triggerRef = ref<HTMLElement | null>(null);
const portalRef = ref<HTMLElement | null>(null);
const mainMenuRef = ref<HTMLElement | null>(null);

const open = ref(false);
const hoveredStandardGroup = ref<ModelGroup | null>(null);
const orchestratorMenuOpen = ref(false);
const hoveredPlannerGroup = ref<ModelGroup | null>(null);

const mainPos = ref({ top: 0, left: 0 });
const subPos = ref({ top: 0, left: 0 });
const thirdPos = ref({ top: 0, left: 0 });

const menu = computed(() => buildHostingMenuModel(props.models, props.catalog));
const display = computed(() => resolveHostingModelDisplay(props.modelId, props.executionModelId, menu.value, props.defaultLabel));
const hasOrchestrator = computed(() => menu.value.orchestrator.presets.length > 0 || menu.value.orchestrator.planners.length > 0);
const hasAnyModel = computed(() => menu.value.groups.length > 0 || menu.value.ungrouped.length > 0 || hasOrchestrator.value);
const orchestratorSummary = computed(() => resolveOrchestratorSummary(props.modelId, props.executionModelId, menu.value));
const orchestratorTag = computed(() => menu.value.orchestrator.presets[0]?.tagTitle || '');
const isOrchestratorSelected = computed(() => display.value.mode === 'orchestrator-preset' || display.value.mode === 'orchestrator-custom');

const triggerIcon = computed(() => {
  if (display.value.mode === 'orchestrator-preset' || display.value.mode === 'orchestrator-custom') return 'hub';
  if (display.value.mode === 'default') return 'tune';
  if (display.value.mode === 'legacy') return 'warning';
  return 'auto_awesome';
});

const mainMenuStyle = computed(() => ({
  top: `${mainPos.value.top}px`,
  left: `${mainPos.value.left}px`,
}));
const subMenuStyle = computed(() => ({
  top: `${subPos.value.top}px`,
  left: `${subPos.value.left}px`,
}));
const thirdMenuStyle = computed(() => ({
  top: `${thirdPos.value.top}px`,
  left: `${thirdPos.value.left}px`,
}));

function clampPosition(top: number, left: number, width: number, estimatedHeight: number): { top: number; left: number } {
  const pad = 12;
  const maxLeft = Math.max(pad, window.innerWidth - width - pad);
  const maxTop = Math.max(pad, window.innerHeight - estimatedHeight - pad);
  return {
    top: Math.max(pad, Math.min(top, maxTop)),
    left: Math.max(pad, Math.min(left, maxLeft)),
  };
}

function positionSubmenu(anchorEl: HTMLElement | null, width: number, estimatedHeight: number): { top: number; left: number } {
  if (!anchorEl) return { top: mainPos.value.top, left: mainPos.value.left + 312 };
  const rect = anchorEl.getBoundingClientRect();
  let left = rect.right + 4;
  if (left + width > window.innerWidth - 12 && rect.left - width - 4 >= 12) {
    left = rect.left - width - 4;
  }
  return clampPosition(rect.top - 4, left, width, estimatedHeight);
}

function updateMainPosition() {
  if (!triggerRef.value) return;
  const rect = triggerRef.value.getBoundingClientRect();
  const menuHeight = mainMenuRef.value?.offsetHeight || 340;
  const menuWidth = mainMenuRef.value?.offsetWidth || 308;
  let top = rect.bottom + 6;
  if (top + menuHeight > window.innerHeight - 12 && rect.top - menuHeight - 6 >= 12) {
    top = rect.top - menuHeight - 6;
  }
  mainPos.value = clampPosition(top, rect.left, menuWidth, menuHeight);
}

function clearSubmenus() {
  hoveredStandardGroup.value = null;
  orchestratorMenuOpen.value = false;
  hoveredPlannerGroup.value = null;
}

function toggleMenu() {
  if (open.value) {
    closeMenu();
    return;
  }
  open.value = true;
  clearSubmenus();
  void nextTick(() => {
    updateMainPosition();
    document.addEventListener('mousedown', onOutsideMouseDown, true);
    document.addEventListener('keydown', onKeyDown, true);
    document.addEventListener('scroll', onOutsideScroll, true);
    window.addEventListener('resize', closeMenu);
  });
}

function closeMenu() {
  open.value = false;
  clearSubmenus();
  document.removeEventListener('mousedown', onOutsideMouseDown, true);
  document.removeEventListener('keydown', onKeyDown, true);
  document.removeEventListener('scroll', onOutsideScroll, true);
  window.removeEventListener('resize', closeMenu);
}

function onOutsideScroll(event: Event) {
  const target = event.target as Node | null;
  if (target && portalRef.value?.contains(target)) return;
  closeMenu();
}

function onOutsideMouseDown(event: MouseEvent) {
  const target = event.target as Node | null;
  if (!target) return;
  if (rootRef.value?.contains(target)) return;
  if (portalRef.value?.contains(target)) return;
  closeMenu();
}

function onKeyDown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    closeMenu();
  }
}

function groupDisplayVariant(group: ModelGroup, isOrchestrator: boolean): ModelVariant | null {
  const matchesMode = isOrchestrator
    ? Boolean(props.executionModelId)
    : !props.executionModelId;
  return getGroupDisplayVariant(group, props.modelId, matchesMode);
}

function isStandardGroupSelected(group: ModelGroup): boolean {
  return !props.executionModelId && group.variants.some((v) => v.modelId === props.modelId);
}

function isPlannerGroupSelected(group: ModelGroup): boolean {
  return Boolean(props.executionModelId) && group.variants.some((v) => v.modelId === props.modelId);
}

function openStandardGroup(event: MouseEvent, group: ModelGroup) {
  orchestratorMenuOpen.value = false;
  hoveredPlannerGroup.value = null;
  hoveredStandardGroup.value = group;
  subPos.value = positionSubmenu(event.currentTarget as HTMLElement | null, 160, group.variants.length * 34 + 16);
}

function handleStandardGroupClick(event: MouseEvent, group: ModelGroup) {
  if (hoveredStandardGroup.value?.groupKey !== group.groupKey) {
    openStandardGroup(event, group);
    return;
  }
  const targetVar = groupDisplayVariant(group, false);
  if (targetVar) choose(targetVar.modelId, '');
}

function openOrchestratorMenu(event: MouseEvent) {
  hoveredStandardGroup.value = null;
  orchestratorMenuOpen.value = true;
  hoveredPlannerGroup.value = null;
  const estItems = menu.value.orchestrator.planners.length + menu.value.orchestrator.presets.length + 2;
  subPos.value = positionSubmenu(event.currentTarget as HTMLElement | null, 250, Math.min(400, estItems * 36 + 16));
}

function openOrchestratorPlanner(event: MouseEvent, planner: ModelGroup) {
  hoveredPlannerGroup.value = planner;
  thirdPos.value = positionSubmenu(event.currentTarget as HTMLElement | null, 160, planner.variants.length * 34 + 16);
}

function handleOrchestratorPlannerClick(event: MouseEvent, planner: ModelGroup) {
  if (hoveredPlannerGroup.value?.groupKey !== planner.groupKey) {
    openOrchestratorPlanner(event, planner);
    return;
  }
  const targetVar = groupDisplayVariant(planner, true);
  if (targetVar) choose(targetVar.modelId, menu.value.orchestrator.executorModelId || '');
}

function choose(modelId: string, executionModelId: string) {
  emit('select', { modelId, executionModelId });
  closeMenu();
}

onBeforeUnmount(() => {
  closeMenu();
});
</script>
