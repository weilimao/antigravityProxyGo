<template>
  <div class="flex flex-col gap-5 w-full" id="view-conversations">
    <!-- 顶部标题与操作栏 -->
    <div class="flex flex-col lg:flex-row lg:justify-between lg:items-end gap-4">
      <div>
        <h1 class="text-2xl font-bold text-on-surface dark:text-white flex items-center gap-2">
          <span class="material-symbols-outlined text-primary text-[26px]">forum</span>
          <span data-i18n="convTitle">{{ t('convTitle') }}</span>
        </h1>
        <p class="text-xs text-outline dark:text-outline-variant mt-0.5" data-i18n="convDesc">
          {{ t('convDesc') }}
        </p>
      </div>

      <div class="flex flex-wrap items-center gap-3">
        <!-- App 端在线连接徽章 -->
        <div
          v-if="activeSource === 'app'"
          :class="hubStatus.online
            ? 'bg-emerald-500/10 border-emerald-500/25 text-emerald-600 dark:text-emerald-400'
            : 'bg-amber-500/10 border-amber-500/25 text-amber-600 dark:text-amber-400'"
          class="flex items-center gap-2 px-3 py-1.5 rounded-xl border text-[12px] font-semibold"
          :title="hubStatus.error || ''"
        >
          <span
            class="w-2 h-2 rounded-full"
            :class="hubStatus.online ? 'bg-emerald-500 animate-pulse' : 'bg-amber-500'"
          ></span>
          <span>{{ hubStatus.online ? t('convClientOnline') : t('convClientOffline') }}</span>
          <span v-if="hubStatus.online && hubStatus.version" class="text-[11px] font-mono opacity-80">
            v{{ hubStatus.version }} · :{{ hubStatus.port }}
          </span>
          <span v-if="hubStatus.online && hubStatus.userEmail" class="hidden sm:inline text-[11px] opacity-80">
            ({{ hubStatus.userEmail }})
          </span>
        </div>

        <!-- IDE / CLI 本地库状态徽章 -->
        <div
          v-else
          :class="hubStatus.online
            ? 'bg-emerald-500/10 border-emerald-500/25 text-emerald-600 dark:text-emerald-400'
            : 'bg-slate-500/10 border-slate-500/25 text-slate-600 dark:text-slate-300'"
          class="flex items-center gap-2 px-3 py-1.5 rounded-xl border text-[12px] font-semibold"
          :title="capabilities.storagePath || hubStatus.error || ''"
        >
          <span
            class="w-2 h-2 rounded-full"
            :class="hubStatus.online ? 'bg-emerald-500' : 'bg-slate-400'"
          ></span>
          <span>{{ hubStatus.online ? t('convLocalStoreReady') : t('convLocalStoreMissing') }}</span>
          <span
            :class="capabilities.cleanerAvailable ? 'text-emerald-600 dark:text-emerald-400' : 'text-amber-600 dark:text-amber-400'"
            class="text-[11px] opacity-85"
          >
            · {{ capabilities.cleanerAvailable ? t('convCleanerReady') : t('convCleanerMissing') }}
          </span>
        </div>

        <button
          type="button"
          @click="loadConversations(true); loadSourceSummaries()"
          :disabled="loading"
          class="flex items-center gap-1.5 px-3.5 py-1.5 bg-primary text-white hover:bg-primary/90 rounded-lg text-[12.5px] font-bold transition-colors shadow-sm cursor-pointer disabled:opacity-60"
        >
          <span class="material-symbols-outlined text-[16px]" :class="{ 'animate-spin': loading }">sync</span>
          <span>{{ loading ? t('convRefreshing') : t('convRefresh') }}</span>
        </button>
      </div>
    </div>

    <!-- 三端切换 Tab（App / IDE / CLI） -->
    <ConversationSourceTabs
      :activeSource="activeSource"
      :summaries="sourceSummaries"
      :appOnline="appHubOnline"
      :lang="effectiveLang"
      @select="handleSwitchSource"
    />

    <!-- 离线 / 清理工具缺失 / 错误 / 信息提示条 -->
    <div v-if="activeSource === 'app' && !hubStatus.online && !loading && !bannerError" class="px-4 py-3 rounded-xl bg-amber-500/10 border border-amber-500/25 text-amber-700 dark:text-amber-300 text-[12px] flex items-center gap-2">
      <span class="material-symbols-outlined text-[18px]">portable_wifi_off</span>
      <span>{{ hubStatus.error || t('convOfflineBanner') }}</span>
    </div>

    <div v-else-if="activeSource !== 'app' && !capabilities.cleanerAvailable && !loading && !bannerError" class="px-4 py-2.5 rounded-xl bg-amber-500/10 border border-amber-500/25 text-amber-700 dark:text-amber-300 text-[12px] flex items-center gap-2">
      <span class="material-symbols-outlined text-[18px]">info</span>
      <span>{{ t('convCleanerUnavailableWarn') }}</span>
    </div>

    <div v-if="bannerError" class="px-4 py-2.5 rounded-xl bg-red-500/10 border border-red-500/25 text-red-600 dark:text-red-400 text-[12px] flex items-center justify-between gap-3">
      <div class="flex items-center gap-2">
        <span class="material-symbols-outlined text-[16px]">warning</span>
        <span>{{ bannerError }}</span>
      </div>
      <button type="button" @click="bannerError = ''" class="text-xs hover:underline cursor-pointer shrink-0">{{ t('btnClose') }}</button>
    </div>

    <div v-if="bannerInfo" class="px-4 py-2.5 rounded-xl bg-blue-500/10 border border-blue-500/25 text-blue-700 dark:text-blue-300 text-[12px] flex items-center justify-between gap-3">
      <div class="flex items-center gap-2">
        <span class="material-symbols-outlined text-[16px]">info</span>
        <span>{{ bannerInfo }}</span>
      </div>
      <button type="button" @click="bannerInfo = ''" class="text-xs hover:underline cursor-pointer shrink-0">{{ t('btnClose') }}</button>
    </div>

    <!-- 统计概览卡片 -->
    <div class="grid grid-cols-2 lg:grid-cols-4 gap-4">
      <div class="glass-card rounded-xl p-4 flex flex-col gap-1">
        <span class="text-[11px] font-medium text-outline dark:text-outline-variant">{{ t('convStatTotal') }}</span>
        <span class="text-2xl font-bold text-on-surface dark:text-white font-mono">{{ totalAll }}</span>
      </div>
      <div class="glass-card rounded-xl p-4 flex flex-col gap-1">
        <span class="text-[11px] font-medium text-outline dark:text-outline-variant">{{ t('convStatFiltered') }}</span>
        <div class="flex items-baseline gap-2">
          <span class="text-2xl font-bold text-primary dark:text-primary-fixed-dim font-mono">{{ totalFiltered }}</span>
          <span v-if="filteredSizeBytes > 0" class="text-[11px] font-mono text-outline">{{ formatBytes(filteredSizeBytes) }}</span>
        </div>
      </div>
      <div class="glass-card rounded-xl p-4 flex flex-col gap-1">
        <span class="text-[11px] font-medium text-outline dark:text-outline-variant">{{ t('convStatRunning') }}</span>
        <span class="text-2xl font-bold text-emerald-600 dark:text-emerald-400 font-mono">{{ runningAll }}</span>
      </div>
      <div class="glass-card rounded-xl p-4 flex flex-col gap-1">
        <span class="text-[11px] font-medium text-outline dark:text-outline-variant">{{ t('convStatDiskSize') }}</span>
        <span class="text-2xl font-bold text-on-surface dark:text-white font-mono">{{ formatBytes(totalSizeBytes) }}</span>
      </div>
    </div>

    <!-- 双栏主体：左侧工作区项目 + 右侧筛选与会话表格 -->
    <div class="flex flex-col lg:flex-row gap-4 items-start flex-1 min-h-[420px]">
      <ConversationProjectSidebar
        :projects="projects"
        :selectedProjectKey="selectedProjectKey"
        :totalAll="totalAll"
        :totalSizeBytes="totalSizeBytes"
        :runningAll="runningAll"
        :lang="effectiveLang"
        @select="handleSelectProject"
        @open-path="handleOpenFolder"
      />

      <section class="glass-card rounded-xl flex flex-col flex-1 min-w-0 w-full">
        <!-- 当前选中项目文件夹上下文栏 -->
        <div
          v-if="selectedProject"
          class="px-4 py-2.5 border-b border-primary/20 bg-primary/[0.04] dark:bg-primary/10 rounded-t-xl flex flex-wrap items-center justify-between gap-2 text-[12px]"
        >
          <div class="flex items-center gap-2 min-w-0">
            <span class="material-symbols-outlined text-primary text-[18px] shrink-0">folder_open</span>
            <span class="text-outline text-[11px] shrink-0">{{ t('convProjectViewing') }}:</span>
            <span class="font-bold text-on-surface dark:text-white truncate">
              {{ selectedProject.isUnassigned ? t('convProjectUnassigned') : selectedProject.name }}
            </span>
            <span
              v-if="selectedProject.isOpen"
              class="px-1.5 py-0.2 rounded text-[10px] font-medium bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border border-emerald-500/20 shrink-0"
            >
              {{ t('convProjectOpenTag') }}
            </span>
            <span
              v-if="selectedProject.path"
              class="hidden md:inline text-[11px] font-mono text-outline truncate max-w-[380px]"
              :title="selectedProject.path"
            >
              {{ selectedProject.path }}
            </span>
          </div>
          <div class="flex items-center gap-2 shrink-0">
            <button
              v-if="selectedProject.path && selectedProject.pathExists"
              type="button"
              @click="handleOpenFolder(selectedProject.path)"
              class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-outline-variant/40 bg-white dark:bg-[#141928] text-[11px] text-on-surface dark:text-slate-200 hover:border-primary hover:text-primary transition-colors cursor-pointer"
            >
              <span class="material-symbols-outlined text-[13px]">open_in_new</span>
              <span>{{ t('convOpenFolder') }}</span>
            </button>
            <button
              type="button"
              @click="handleSelectProject('')"
              class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md border border-primary/30 text-[11px] font-semibold text-primary dark:text-primary-fixed-dim hover:bg-primary/10 transition-colors cursor-pointer"
            >
              <span class="material-symbols-outlined text-[13px]">close</span>
              <span>{{ t('convBackToAllProjects') }}</span>
            </button>
          </div>
        </div>

        <ConversationFilterBar
          :timeField="timeField"
          :timePreset="timePreset"
          :customStartDate="customStartDate"
          :customEndDate="customEndDate"
          :keyword="keyword"
          :runState="runStateFilter"
          :archiveFilter="archiveFilter"
          :sortBy="sortBy"
          :hasActiveFilters="hasActiveFilters"
          :canArchive="capabilities.canArchive"
          :hasLiveStatus="capabilities.hasLiveStatus"
          :lang="effectiveLang"
          @update:timeField="onTimeFieldChange"
          @update:timePreset="onTimePresetChange"
          @update:customStartDate="onCustomStartChange"
          @update:customEndDate="onCustomEndChange"
          @update:keyword="onKeywordInput"
          @update:runState="onRunStateChange"
          @update:archiveFilter="onArchiveFilterChange"
          @update:sortBy="onSortByChange"
          @reset="resetFilters"
        />

        <!-- 批量选择与操作条 -->
        <div class="px-4 py-2.5 border-b border-outline-variant/25 flex flex-wrap items-center justify-between gap-2.5 text-[12px] bg-white/40 dark:bg-white/[0.02]">
          <div class="flex flex-wrap items-center gap-2">
            <button
              type="button"
              @click="selectCurrentPage"
              :disabled="items.length === 0"
              class="px-2.5 py-1 rounded-md border border-outline-variant/40 text-on-surface dark:text-slate-200 hover:border-primary hover:text-primary transition-colors cursor-pointer disabled:opacity-40"
            >
              {{ t('convSelectPage') }}
            </button>
            <button
              type="button"
              @click="selectAllFiltered"
              :disabled="totalFiltered === 0 || selectingFiltered"
              class="px-2.5 py-1 rounded-md border border-primary/30 bg-primary/5 text-primary dark:text-primary-fixed-dim hover:bg-primary/10 font-semibold transition-colors cursor-pointer disabled:opacity-40"
            >
              {{ t('convSelectAllFiltered') }} ({{ totalFiltered }})
            </button>
            <button
              v-if="selectedCount > 0"
              type="button"
              @click="clearSelection"
              class="px-2 py-1 rounded-md text-outline hover:text-primary transition-colors cursor-pointer"
            >
              {{ t('convClearSelection') }}
            </button>
            <label
              v-if="capabilities.hasPinned"
              class="flex items-center gap-1.5 text-[11.5px] text-outline cursor-pointer select-none ml-1"
            >
              <input v-model="skipPinned" type="checkbox" class="w-3.5 h-3.5 accent-primary rounded cursor-pointer" />
              <span>{{ t('convSkipPinnedLabel') }}</span>
            </label>
          </div>

          <div class="flex flex-wrap items-center gap-2">
            <span v-if="selectedCount > 0" class="text-[11.5px] font-semibold text-primary dark:text-primary-fixed-dim">
              {{
                t('convSelectedSummary')
                  .replace('{count}', String(selectedCount))
                  .replace('{size}', formatBytes(activeSelectionSummary.estimatedBytes))
              }}
            </span>
            <button
              v-if="selectedCount > 0 && capabilities.canArchive"
              type="button"
              @click="handleBatchArchive(archiveFilter !== 'archived')"
              :disabled="mutating"
              class="flex items-center gap-1 px-2.5 py-1 rounded-lg bg-slate-500/10 hover:bg-slate-500/20 text-on-surface dark:text-slate-200 border border-outline-variant/30 font-medium transition-colors cursor-pointer disabled:opacity-50"
            >
              <span class="material-symbols-outlined text-[15px]">{{ archiveFilter === 'archived' ? 'unarchive' : 'archive' }}</span>
              <span>{{ archiveFilter === 'archived' ? t('convBatchUnarchive') : t('convBatchArchive') }}</span>
            </button>
            <button
              v-if="selectedCount > 0"
              type="button"
              @click="openBatchDeleteModal"
              :disabled="mutating || !capabilities.canDelete"
              class="flex items-center gap-1 px-3 py-1 rounded-lg bg-red-500 hover:bg-red-600 text-white font-bold transition-colors shadow-sm cursor-pointer disabled:opacity-50"
            >
              <span class="material-symbols-outlined text-[15px]">delete_sweep</span>
              <span>{{ t('convBatchDelete') }}</span>
            </button>
          </div>
        </div>

        <ConversationTable
          :items="items"
          :selectedIds="selectedIds"
          :isCurrentPageAllSelected="isCurrentPageAllSelected"
          :loading="loading"
          :mutating="mutating"
          :copiedId="copiedId"
          :page="page"
          :pageSize="pageSize"
          :totalPages="totalPages"
          :totalFiltered="totalFiltered"
          :canArchive="capabilities.canArchive"
          :canDelete="capabilities.canDelete"
          :lang="effectiveLang"
          @toggle-page-all="toggleCurrentPageAll"
          @toggle-one="toggleSelectOne"
          @copy-id="copyConversationId"
          @select-project="handleSelectProject"
          @open-path="handleOpenFolder"
          @toggle-archive="handleToggleArchive"
          @delete-one="openSingleDeleteModal"
          @page-change="goPage"
          @page-size-change="onPageSizeChange"
        />
      </section>
    </div>

    <ConversationDeleteModal
      :visible="deleteModalVisible"
      :deleting="deleting"
      :source="activeSource"
      :count="deleteModalPayload.count"
      :runningCount="deleteModalPayload.runningCount"
      :pinnedCount="deleteModalPayload.pinnedCount"
      :skipPinned="capabilities.hasPinned && skipPinned"
      :estimatedBytes="deleteModalPayload.estimatedBytes"
      :breakdown="deleteModalPayload.breakdown"
      :singleTitle="deleteModalPayload.singleTitle"
      :errorMessage="deleteModalError"
      :result="deleteModalResult"
      :lang="effectiveLang"
      @close="closeDeleteModal"
      @confirm="executeDelete"
    />
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue';
import ConversationDeleteModal from '../components/conversations/ConversationDeleteModal.vue';
import ConversationFilterBar from '../components/conversations/ConversationFilterBar.vue';
import ConversationProjectSidebar from '../components/conversations/ConversationProjectSidebar.vue';
import ConversationSourceTabs from '../components/conversations/ConversationSourceTabs.vue';
import ConversationTable from '../components/conversations/ConversationTable.vue';
import { formatBytes } from '../ui/conversationsHelpers';
import state from '../ui/dashboardState';
import { useConversations } from '../ui/useConversations';

const props = defineProps<{ lang?: string }>();
const effectiveLang = computed(() => props.lang || state.currentLanguage || 'zh');

const {
  t,
  activeSource,
  capabilities,
  sourceSummaries,
  appHubOnline,
  hubStatus,
  projects,
  items,
  totalAll,
  totalFiltered,
  runningAll,
  totalSizeBytes,
  filteredSizeBytes,
  selectedProjectKey,
  selectedProject,
  timeField,
  timePreset,
  customStartDate,
  customEndDate,
  keyword,
  runStateFilter,
  archiveFilter,
  sortBy,
  page,
  pageSize,
  totalPages,
  loading,
  selectingFiltered,
  mutating,
  bannerError,
  bannerInfo,
  copiedId,
  skipPinned,
  selectedIds,
  selectedCount,
  hasActiveFilters,
  isCurrentPageAllSelected,
  activeSelectionSummary,
  deleteModalVisible,
  deleting,
  deleteModalError,
  deleteModalResult,
  deleteModalPayload,
  loadConversations,
  loadSourceSummaries,
  handleSwitchSource,
  clearSelection,
  handleSelectProject,
  onTimeFieldChange,
  onTimePresetChange,
  onCustomStartChange,
  onCustomEndChange,
  onKeywordInput,
  onRunStateChange,
  onArchiveFilterChange,
  onSortByChange,
  resetFilters,
  goPage,
  onPageSizeChange,
  toggleSelectOne,
  selectCurrentPage,
  toggleCurrentPageAll,
  selectAllFiltered,
  openSingleDeleteModal,
  openBatchDeleteModal,
  closeDeleteModal,
  executeDelete,
  handleToggleArchive,
  handleBatchArchive,
  handleOpenFolder,
  copyConversationId,
} = useConversations(effectiveLang);
</script>
