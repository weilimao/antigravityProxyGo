import { computed, onMounted, onUnmounted, ref, type Ref } from 'vue';
import i18n from '../shared/i18n';
import { ipcRenderer, shell } from '../shared/ipc';
import type {
  BatchDeleteResult,
  ConversationArchiveFilter,
  ConversationClientSource,
  ConversationItem,
  ConversationListFilter,
  ConversationProjectGroup,
  ConversationRunStateFilter,
  ConversationSortBy,
  ConversationSourceCapabilities,
  ConversationSourceSummary,
  ConversationTimeField,
  ConversationTimePreset,
  ProjectBreakdownItem,
  SelectFilteredResult,
  SelectionItemMeta,
} from '../types/conversations';
import type { HubStatus } from '../types/hosting';
import {
  computeSelectionSummary,
  formatBytes,
  resolveTimePresetRange,
} from './conversationsHelpers';

export function useConversations(effectiveLang: Ref<string>) {
  const t = (key: string) => {
    const dict = i18n[effectiveLang.value] || i18n.zh;
    return dict[key] || key;
  };

  const activeSource = ref<ConversationClientSource>('app');
  const capabilities = ref<ConversationSourceCapabilities>({
    canArchive: true,
    canDelete: true,
    hasLiveStatus: true,
    hasPinned: true,
    cleanerAvailable: true,
    storagePath: '',
  });
  const sourceSummaries = ref<Record<ConversationClientSource, ConversationSourceSummary>>({
    app: { source: 'app', count: 0, totalSizeBytes: 0, exists: false, online: false, exact: false, storageDir: '' },
    ide: { source: 'ide', count: 0, totalSizeBytes: 0, exists: false, online: false, exact: false, storageDir: '' },
    cli: { source: 'cli', count: 0, totalSizeBytes: 0, exists: false, online: false, exact: false, storageDir: '' },
  });

  const hubStatus = ref<HubStatus>({ online: false, port: 0, pid: 0, version: '', userEmail: '' });
  const appHubOnline = ref(false);
  const projects = ref<ConversationProjectGroup[]>([]);
  const items = ref<ConversationItem[]>([]);
  const totalAll = ref(0);
  const totalFiltered = ref(0);
  const runningAll = ref(0);
  const totalSizeBytes = ref(0);
  const filteredSizeBytes = ref(0);

  const selectedProjectKey = ref('');
  const timeField = ref<ConversationTimeField>('updated');
  const timePreset = ref<ConversationTimePreset>('all');
  const customStartDate = ref('');
  const customEndDate = ref('');
  const keyword = ref('');
  const runStateFilter = ref<ConversationRunStateFilter>('all');
  const archiveFilter = ref<ConversationArchiveFilter>('all');
  const sortBy = ref<ConversationSortBy>('updated_desc');
  const page = ref(1);
  const pageSize = ref(20);

  const loading = ref(false);
  const selectingFiltered = ref(false);
  const mutating = ref(false);
  const bannerError = ref('');
  const bannerInfo = ref('');
  const copiedId = ref('');

  const skipPinned = ref(true);
  const selectedIds = ref<Set<string>>(new Set());
  const knownItemsById = new Map<string, SelectionItemMeta>();
  const crossPageSelection = ref<SelectFilteredResult | null>(null);

  const deleteModalVisible = ref(false);
  const deleting = ref(false);
  const deleteModalError = ref('');
  const deleteModalResult = ref<BatchDeleteResult | null>(null);
  const deleteTargetSingle = ref<ConversationItem | null>(null);

  let keywordTimer: ReturnType<typeof setTimeout> | null = null;
  let copyTimer: ReturnType<typeof setTimeout> | null = null;
  let listReqSeq = 0;

  const totalPages = computed(() => Math.max(1, Math.ceil(totalFiltered.value / Math.max(1, pageSize.value))));
  const selectedCount = computed(() => selectedIds.value.size);
  const selectedProject = computed(
    () => projects.value.find((p) => p.key === selectedProjectKey.value) || null
  );

  const hasActiveFilters = computed(
    () =>
      timePreset.value !== 'all' ||
      keyword.value.trim() !== '' ||
      runStateFilter.value !== 'all' ||
      archiveFilter.value !== 'all' ||
      sortBy.value !== 'updated_desc' ||
      timeField.value !== 'updated'
  );

  const selectablePageItems = computed(() => items.value.filter((it) => !it.isRunning));
  const isCurrentPageAllSelected = computed(
    () => selectablePageItems.value.length > 0 && selectablePageItems.value.every((it) => selectedIds.value.has(it.id))
  );

  const activeSelectionSummary = computed(() => {
    if (crossPageSelection.value && selectedIds.value.size === crossPageSelection.value.ids.length) {
      return {
        count: crossPageSelection.value.ids.length,
        runningCount: 0,
        pinnedCount: 0,
        estimatedBytes: crossPageSelection.value.totalSizeBytes,
        breakdown: crossPageSelection.value.projectBreakdown,
      };
    }
    return computeSelectionSummary(selectedIds.value, knownItemsById);
  });

  const deleteModalPayload = computed(() => {
    const single = deleteTargetSingle.value;
    if (single) {
      const bd: ProjectBreakdownItem[] = [
        {
          projectKey: single.projectKey,
          projectName: single.projectKey === '__unassigned__' ? t('convProjectUnassigned') : single.projectName,
          count: 1,
          sizeBytes: single.sizeBytes,
        },
      ];
      return {
        count: 1,
        runningCount: single.isRunning ? 1 : 0,
        pinnedCount: single.pinned ? 1 : 0,
        estimatedBytes: single.sizeBytes,
        breakdown: bd,
        singleTitle: single.displayTitle,
      };
    }
    const sum = activeSelectionSummary.value;
    return {
      count: sum.count,
      runningCount: sum.runningCount,
      pinnedCount: sum.pinnedCount,
      estimatedBytes: sum.estimatedBytes,
      breakdown: sum.breakdown,
      singleTitle: '',
    };
  });

  function buildCurrentFilter(forceRefresh = false): ConversationListFilter {
    const { startTime, endTime } = resolveTimePresetRange(timePreset.value, customStartDate.value, customEndDate.value);
    return {
      source: activeSource.value,
      projectKey: selectedProjectKey.value,
      timeField: timeField.value,
      startTime,
      endTime,
      keyword: keyword.value.trim(),
      runState: capabilities.value.hasLiveStatus ? runStateFilter.value : 'all',
      archiveFilter: capabilities.value.canArchive ? archiveFilter.value : 'all',
      sortBy: sortBy.value,
      page: page.value,
      pageSize: pageSize.value,
      forceRefresh,
    };
  }

  async function loadSourceSummaries() {
    try {
      const res = await ipcRenderer.invoke('conversations:source-summaries');
      if (!res?.success || !Array.isArray(res.summaries)) return;
      const next = { ...sourceSummaries.value };
      for (const s of res.summaries as ConversationSourceSummary[]) {
        if (s?.source && (s.source === 'app' || s.source === 'ide' || s.source === 'cli')) {
          // 若当前端已有更精确的实时计数且新回包仅为粗略磁盘估计，则保留精确计数
          if (next[s.source]?.exact && !s.exact) {
            continue;
          }
          next[s.source] = s;
        }
      }
      sourceSummaries.value = next;
    } catch {
      // 徽章摘要加载失败静默降级，不干扰主列表
    }
  }

  async function loadConversations(forceRefresh = false) {
    const reqSeq = ++listReqSeq;
    const targetSource = activeSource.value;
    loading.value = true;
    bannerError.value = '';
    try {
      const res = await ipcRenderer.invoke('conversations:list', buildCurrentFilter(forceRefresh));
      if (reqSeq !== listReqSeq) return;
      if (!res?.success || !res.data) {
        if (targetSource === 'app') {
          const statusRes = await ipcRenderer.invoke('conversations:status');
          if (reqSeq !== listReqSeq) return;
          if (statusRes?.success && statusRes.status) {
            hubStatus.value = statusRes.status;
            appHubOnline.value = Boolean(statusRes.status.online);
          }
        }
        bannerError.value = res?.error || t('convOfflineBanner');
        return;
      }
      const data = res.data;
      hubStatus.value = data.hubStatus;
      if (targetSource === 'app') {
        appHubOnline.value = Boolean(data.hubStatus?.online);
      }
      if (data.capabilities) {
        capabilities.value = data.capabilities;
      } else {
        capabilities.value = {
          canArchive: targetSource === 'app',
          canDelete: true,
          hasLiveStatus: targetSource === 'app',
          hasPinned: targetSource === 'app',
          cleanerAvailable: true,
          storagePath: '',
        };
      }
      projects.value = Array.isArray(data.projects) ? data.projects : [];
      items.value = Array.isArray(data.items) ? data.items : [];
      page.value = data.page || 1;
      pageSize.value = data.pageSize || 20;
      totalAll.value = data.totalAll || 0;
      totalFiltered.value = data.totalFiltered || 0;
      runningAll.value = data.runningAll || 0;
      totalSizeBytes.value = data.totalSizeBytes || 0;
      filteredSizeBytes.value = data.filteredSizeBytes || 0;

      sourceSummaries.value = {
        ...sourceSummaries.value,
        [targetSource]: {
          source: targetSource,
          count: totalAll.value,
          totalSizeBytes: totalSizeBytes.value,
          exists: Boolean(data.hubStatus?.online) || totalAll.value > 0,
          online: Boolean(data.hubStatus?.online),
          exact: true,
          storageDir: capabilities.value.storagePath || sourceSummaries.value[targetSource]?.storageDir || '',
        },
      };

      for (const it of items.value) {
        knownItemsById.set(it.id, it);
      }
    } catch (err: any) {
      if (reqSeq === listReqSeq) {
        bannerError.value = err?.message || '加载会话失败';
      }
    } finally {
      if (reqSeq === listReqSeq) {
        loading.value = false;
      }
    }
  }

  function handleSwitchSource(next: ConversationClientSource) {
    if (next === activeSource.value) return;
    activeSource.value = next;
    selectedProjectKey.value = '';
    page.value = 1;
    bannerError.value = '';
    bannerInfo.value = '';
    clearSelection();
    knownItemsById.clear();
    if (next !== 'app') {
      runStateFilter.value = 'all';
      archiveFilter.value = 'all';
    }
    capabilities.value = {
      canArchive: next === 'app',
      canDelete: true,
      hasLiveStatus: next === 'app',
      hasPinned: next === 'app',
      cleanerAvailable: true,
      storagePath: sourceSummaries.value[next]?.storageDir || '',
    };
    void loadConversations(false);
  }

  function clearSelection() {
    selectedIds.value = new Set();
    crossPageSelection.value = null;
  }

  function applyFilterReload(resetPage = true) {
    if (resetPage) page.value = 1;
    clearSelection();
    void loadConversations(false);
  }

  function handleSelectProject(key: string) {
    selectedProjectKey.value = key;
    applyFilterReload(true);
  }

  function onTimeFieldChange(val: ConversationTimeField) {
    timeField.value = val;
    applyFilterReload(true);
  }

  function onTimePresetChange(val: ConversationTimePreset) {
    timePreset.value = val;
    applyFilterReload(true);
  }

  function onCustomStartChange(val: string) {
    customStartDate.value = val;
    applyFilterReload(true);
  }

  function onCustomEndChange(val: string) {
    customEndDate.value = val;
    applyFilterReload(true);
  }

  function onKeywordInput(val: string) {
    keyword.value = val;
    page.value = 1;
    clearSelection();
    if (keywordTimer) clearTimeout(keywordTimer);
    keywordTimer = setTimeout(() => {
      void loadConversations(false);
    }, 220);
  }

  function onRunStateChange(val: ConversationRunStateFilter) {
    runStateFilter.value = val;
    applyFilterReload(true);
  }

  function onArchiveFilterChange(val: ConversationArchiveFilter) {
    archiveFilter.value = val;
    applyFilterReload(true);
  }

  function onSortByChange(val: ConversationSortBy) {
    sortBy.value = val;
    page.value = 1;
    void loadConversations(false);
  }

  function resetFilters() {
    timeField.value = 'updated';
    timePreset.value = 'all';
    customStartDate.value = '';
    customEndDate.value = '';
    keyword.value = '';
    runStateFilter.value = 'all';
    archiveFilter.value = 'all';
    sortBy.value = 'updated_desc';
    applyFilterReload(true);
  }

  function goPage(next: number) {
    const clamped = Math.max(1, Math.min(totalPages.value, next));
    if (clamped === page.value) return;
    page.value = clamped;
    void loadConversations(false);
  }

  function onPageSizeChange(nextSize: number) {
    pageSize.value = nextSize;
    page.value = 1;
    void loadConversations(false);
  }

  function toggleSelectOne(item: ConversationItem) {
    if (item.isRunning) return;
    const next = new Set(selectedIds.value);
    if (next.has(item.id)) next.delete(item.id);
    else next.add(item.id);
    selectedIds.value = next;
    crossPageSelection.value = null;
  }

  function selectCurrentPage() {
    const next = new Set(selectedIds.value);
    for (const it of selectablePageItems.value) {
      if (skipPinned.value && it.pinned) continue;
      next.add(it.id);
    }
    selectedIds.value = next;
    crossPageSelection.value = null;
  }

  function toggleCurrentPageAll() {
    const next = new Set(selectedIds.value);
    if (isCurrentPageAllSelected.value) {
      for (const it of selectablePageItems.value) next.delete(it.id);
    } else {
      for (const it of selectablePageItems.value) next.add(it.id);
    }
    selectedIds.value = next;
    crossPageSelection.value = null;
  }

  async function selectAllFiltered() {
    selectingFiltered.value = true;
    bannerError.value = '';
    try {
      const res = await ipcRenderer.invoke('conversations:select-filtered', {
        filter: buildCurrentFilter(false),
        skipPinned: skipPinned.value,
      });
      if (!res?.success || !res.selection) {
        bannerError.value = res?.error || '全选筛选结果失败';
        return;
      }
      const sel: SelectFilteredResult = res.selection;
      for (const meta of sel.items || []) {
        if (meta?.id) {
          knownItemsById.set(meta.id, meta);
        }
      }
      selectedIds.value = new Set(sel.ids || []);
      crossPageSelection.value = sel;
      if (sel.skippedRunningCount > 0 || sel.skippedPinnedCount > 0) {
        bannerInfo.value = `已跨页选中 ${sel.ids.length} 条可清理会话（自动跳过运行中 ${sel.skippedRunningCount} 条、置顶 ${sel.skippedPinnedCount} 条）`;
      }
    } finally {
      selectingFiltered.value = false;
    }
  }

  function openSingleDeleteModal(item: ConversationItem) {
    deleteTargetSingle.value = item;
    deleteModalError.value = '';
    deleteModalResult.value = null;
    deleteModalVisible.value = true;
  }

  function openBatchDeleteModal() {
    if (selectedIds.value.size === 0) return;
    deleteTargetSingle.value = null;
    deleteModalError.value = '';
    deleteModalResult.value = null;
    deleteModalVisible.value = true;
  }

  function closeDeleteModal() {
    if (deleting.value) return;
    deleteModalVisible.value = false;
    deleteModalError.value = '';
    deleteModalResult.value = null;
    deleteTargetSingle.value = null;
  }

  async function executeDelete(opts: { cancelRunning: boolean }) {
    deleting.value = true;
    deleteModalError.value = '';
    try {
      if (deleteTargetSingle.value) {
        const target = deleteTargetSingle.value;
        const res = await ipcRenderer.invoke('conversations:delete', {
          source: activeSource.value,
          conversationId: target.id,
          cancelRunning: opts.cancelRunning,
        });
        if (!res?.success) {
          deleteModalError.value = res?.error || '删除失败';
          return;
        }
        const next = new Set(selectedIds.value);
        next.delete(target.id);
        selectedIds.value = next;
        knownItemsById.delete(target.id);
        crossPageSelection.value = null;
        deleteModalVisible.value = false;
        deleteTargetSingle.value = null;
        bannerInfo.value = `已永久删除会话「${target.displayTitle}」（预计释放 ${formatBytes(res.result?.freedBytes || 0)}）`;
        await loadConversations(false);
        void loadSourceSummaries();
        return;
      }

      const res = await ipcRenderer.invoke('conversations:batch-delete', {
        source: activeSource.value,
        conversationIds: Array.from(selectedIds.value),
        cancelRunning: opts.cancelRunning,
        skipPinned: capabilities.value.hasPinned ? skipPinned.value : false,
      });
      if (!res?.success || !res.result) {
        deleteModalError.value = res?.error || '批量删除失败';
        return;
      }
      const result: BatchDeleteResult = res.result;
      for (const delId of result.deletedIds) knownItemsById.delete(delId);
      clearSelection();
      if (result.skippedItems.length === 0 && result.failedItems.length === 0) {
        deleteModalVisible.value = false;
        bannerInfo.value = `已批量删除 ${result.deletedIds.length} 条会话，预计释放 ${formatBytes(result.freedBytes)}`;
      } else {
        deleteModalResult.value = result;
      }
      await loadConversations(false);
      void loadSourceSummaries();
    } finally {
      deleting.value = false;
    }
  }

  async function handleToggleArchive(item: ConversationItem) {
    if (!capabilities.value.canArchive) return;
    mutating.value = true;
    bannerError.value = '';
    try {
      const res = await ipcRenderer.invoke('conversations:archive', {
        source: activeSource.value,
        conversationId: item.id,
        archived: !item.archived,
      });
      if (!res?.success) {
        bannerError.value = res?.error || '操作失败';
        return;
      }
      await loadConversations(false);
    } finally {
      mutating.value = false;
    }
  }

  async function handleBatchArchive(archived: boolean) {
    if (!capabilities.value.canArchive || selectedIds.value.size === 0) return;
    mutating.value = true;
    bannerError.value = '';
    try {
      const res = await ipcRenderer.invoke('conversations:archive', {
        source: activeSource.value,
        conversationIds: Array.from(selectedIds.value),
        archived,
      });
      if (!res?.success) {
        bannerError.value = res?.error || '批量归档失败';
        return;
      }
      bannerInfo.value = `已更新 ${res.result?.updatedIds?.length || 0} 条会话的归档状态`;
      clearSelection();
      await loadConversations(false);
    } finally {
      mutating.value = false;
    }
  }

  function handleOpenFolder(path: string) {
    if (path) shell.openPath(path);
  }

  async function copyConversationId(id: string) {
    try {
      await navigator.clipboard.writeText(id);
      copiedId.value = id;
      if (copyTimer) clearTimeout(copyTimer);
      copyTimer = setTimeout(() => {
        copiedId.value = '';
      }, 1500);
    } catch {
      // 忽略剪贴板权限错误
    }
  }

  onMounted(() => {
    void loadConversations(false);
    void loadSourceSummaries();
  });

  onUnmounted(() => {
    if (keywordTimer) clearTimeout(keywordTimer);
    if (copyTimer) clearTimeout(copyTimer);
  });

  return {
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
  };
}
