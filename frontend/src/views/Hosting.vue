<template>
  <div class="flex flex-col gap-5 w-full" id="view-hosting">
    <!-- 顶部标题与操作栏 -->
    <div class="flex flex-col lg:flex-row lg:justify-between lg:items-end gap-4">
      <div>
        <h1 class="text-2xl font-bold text-on-surface dark:text-white flex items-center gap-2">
          <span class="material-symbols-outlined text-primary text-[26px]">coffee</span>
          <span data-i18n="hostingTitle">悠闲托管</span>
        </h1>
        <p class="text-xs text-outline dark:text-outline-variant mt-0.5" data-i18n="hostingDesc">
          定时向 Antigravity 桌面端工作区工程自动派发任务，并原生激活 /goal 长程托管模式一次性持续扫清问题单与改造任务
        </p>
      </div>

      <div class="flex flex-wrap items-center gap-3">
        <!-- 客户端连接状态徽章 -->
        <div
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
          <span>
            {{ hubStatus.online ? t('hostingClientOnline') : t('hostingClientOffline') }}
          </span>
          <span v-if="hubStatus.online && hubStatus.version" class="text-[11px] font-mono opacity-80">
            v{{ hubStatus.version }} · :{{ hubStatus.port }}
          </span>
          <span v-if="hubStatus.online && hubStatus.userEmail" class="hidden sm:inline text-[11px] opacity-80">
            ({{ hubStatus.userEmail }})
          </span>
        </div>

        <button
          type="button"
          @click="openMcpModal"
          class="flex items-center gap-1.5 px-3 py-1.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/50 rounded-lg text-[12.5px] font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-50 dark:hover:bg-white/5 transition-colors shadow-sm cursor-pointer"
          :title="mcpInfo?.status?.mcpUrl || ''"
        >
          <span
            class="w-2 h-2 rounded-full"
            :class="mcpInfo?.status?.running ? 'bg-emerald-500' : 'bg-slate-400'"
          ></span>
          <span>{{ t('hostingMcpBtn') }}</span>
        </button>

        <button
          type="button"
          @click="refreshAll"
          :disabled="loading"
          class="flex items-center gap-1.5 px-3 py-1.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/50 rounded-lg text-[12.5px] font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-50 dark:hover:bg-white/5 transition-colors shadow-sm cursor-pointer disabled:opacity-60"
        >
          <span class="material-symbols-outlined text-[16px]" :class="{ 'animate-spin': loading }">sync</span>
          <span data-i18n="hostingRefreshStatus">刷新状态与工作区</span>
        </button>

        <button
          type="button"
          @click="openCreateModal"
          class="flex items-center gap-1.5 px-4 py-1.5 bg-primary text-white hover:bg-primary/90 rounded-lg text-[12.5px] font-bold transition-colors shadow-sm cursor-pointer"
        >
          <span class="material-symbols-outlined text-[16px]">add_circle</span>
          <span data-i18n="hostingNewTask">新建托管任务</span>
        </button>
      </div>
    </div>

    <!-- 错误提示条 -->
    <div v-if="bannerError" class="px-4 py-2.5 rounded-xl bg-red-500/10 border border-red-500/25 text-red-600 dark:text-red-400 text-[12px] flex items-center justify-between">
      <div class="flex items-center gap-2">
        <span class="material-symbols-outlined text-[16px]">warning</span>
        <span>{{ bannerError }}</span>
      </div>
      <button type="button" @click="bannerError = ''" class="text-xs hover:underline cursor-pointer">关闭</button>
    </div>

    <!-- 会话详情 / 定位提示条 -->
    <div v-if="bannerInfo" class="px-4 py-2.5 rounded-xl bg-blue-500/10 border border-blue-500/25 text-blue-700 dark:text-blue-300 text-[12px] flex items-center justify-between gap-3">
      <div class="flex items-start gap-2">
        <span class="material-symbols-outlined text-[16px] mt-0.5">info</span>
        <span class="break-all">{{ bannerInfo }}</span>
      </div>
      <button type="button" @click="bannerInfo = ''" class="text-xs hover:underline cursor-pointer shrink-0">关闭</button>
    </div>

    <!-- 统计概览卡片 -->
    <div class="grid grid-cols-2 lg:grid-cols-4 gap-4">
      <div class="glass-card rounded-xl p-4 flex flex-col gap-1">
        <span class="text-[11px] font-medium text-outline dark:text-outline-variant" data-i18n="hostingStatTotal">托管任务总数</span>
        <span class="text-2xl font-bold text-on-surface dark:text-white font-mono">{{ tasks.length }}</span>
      </div>
      <div class="glass-card rounded-xl p-4 flex flex-col gap-1">
        <span class="text-[11px] font-medium text-outline dark:text-outline-variant" data-i18n="hostingStatEnabled">已启用调度</span>
        <span class="text-2xl font-bold text-primary dark:text-primary-fixed-dim font-mono">{{ enabledCount }}</span>
      </div>
      <div class="glass-card rounded-xl p-4 flex flex-col gap-1">
        <span class="text-[11px] font-medium text-outline dark:text-outline-variant" data-i18n="hostingStatRunning">当前运行中</span>
        <span class="text-2xl font-bold text-emerald-600 dark:text-emerald-400 font-mono">{{ runningCount }}</span>
      </div>
      <div class="glass-card rounded-xl p-4 flex flex-col gap-1">
        <span class="text-[11px] font-medium text-outline dark:text-outline-variant" data-i18n="hostingStatLogs">累计派发次数</span>
        <span class="text-2xl font-bold text-on-surface dark:text-white font-mono">{{ logsTotal }}</span>
      </div>
    </div>

    <!-- 主内容区：任务列表 / 执行日志 -->
    <div class="glass-card rounded-xl flex flex-col flex-1 min-h-[340px]">
      <div class="p-4 border-b border-outline-variant/30 flex flex-wrap justify-between items-center gap-3 bg-slate-50/50 dark:bg-white/5 rounded-t-xl">
        <div class="flex gap-1 bg-slate-200/70 dark:bg-white/5 p-1 rounded-lg text-[12px]">
          <button
            type="button"
            @click="activeTab = 'tasks'"
            :class="activeTab === 'tasks' ? 'bg-white dark:bg-[#1a1f30] text-primary dark:text-primary-fixed-dim shadow-sm font-bold' : 'text-outline hover:text-on-surface dark:hover:text-white font-medium'"
            class="px-3.5 py-1.5 rounded-md transition-all cursor-pointer"
          >
            <span data-i18n="hostingTabTasks">托管任务列表</span> ({{ tasks.length }})
          </button>
          <button
            type="button"
            @click="switchToLogsTab"
            :class="activeTab === 'logs' ? 'bg-white dark:bg-[#1a1f30] text-primary dark:text-primary-fixed-dim shadow-sm font-bold' : 'text-outline hover:text-on-surface dark:hover:text-white font-medium'"
            class="px-3.5 py-1.5 rounded-md transition-all cursor-pointer"
          >
            <span data-i18n="hostingTabLogs">执行派发日志</span> ({{ logsTotal }})
          </button>
        </div>

        <button
          v-if="activeTab === 'logs' && logs.length > 0"
          type="button"
          @click="handleClearLogs"
          class="flex items-center gap-1 px-3 py-1.5 bg-red-500/10 hover:bg-red-500/20 text-red-500 rounded-lg text-[12px] font-bold border border-red-500/20 transition-colors cursor-pointer"
        >
          <span class="material-symbols-outlined text-[15px]">delete_sweep</span>
          <span data-i18n="hostingClearLogs">清空日志</span>
        </button>
      </div>

      <!-- Tab 1: 托管任务列表 -->
      <div v-if="activeTab === 'tasks'" class="flex-grow overflow-x-auto">
        <table class="w-full text-left border-collapse text-[12.5px] min-w-[820px]">
          <thead>
            <tr class="border-b border-outline-variant/40 bg-slate-50/50 dark:bg-white/5 text-outline text-[11px] font-bold uppercase tracking-wider select-none">
              <th class="p-3.5 w-[18%]" data-i18n="hostingThName">任务名称</th>
              <th class="p-3.5 w-[24%]" data-i18n="hostingThWorkspace">目标工作区工程</th>
              <th class="p-3.5 w-[16%]" data-i18n="hostingThMode">执行模式 / 模型</th>
              <th class="p-3.5 w-[17%]" data-i18n="hostingThSchedule">调度频率 / 下次执行</th>
              <th class="p-3.5 w-[10%] text-center" data-i18n="hostingThStatus">最近状态</th>
              <th class="p-3.5 w-[7%] text-center" data-i18n="hostingThEnabled">启用</th>
              <th class="p-3.5 w-[8%] text-right" data-i18n="hostingThActions">操作</th>
            </tr>
          </thead>
          <tbody class="divide-y divide-outline-variant/20 text-on-surface dark:text-slate-200">
            <tr v-if="tasks.length === 0">
              <td colspan="7" class="py-14 text-center text-outline/70">
                <div class="flex flex-col items-center gap-2">
                  <span class="material-symbols-outlined text-[42px] opacity-40">coffee</span>
                  <span data-i18n="hostingEmptyTasks">暂无悠闲托管任务，点击右上角「新建托管任务」开始配置</span>
                </div>
              </td>
            </tr>
            <tr v-for="task in tasks" :key="task.id" class="hover:bg-slate-500/5 transition-colors">
              <td class="p-3.5 align-top">
                <div class="font-bold text-on-surface dark:text-white">{{ task.name }}</div>
                <div class="text-[11px] text-outline dark:text-slate-400 line-clamp-1 mt-0.5" :title="task.prompt">
                  {{ task.prompt }}
                </div>
              </td>
              <td class="p-3.5 align-top">
                <div class="flex items-center gap-1.5 font-semibold text-on-surface dark:text-slate-100">
                  <span class="material-symbols-outlined text-[15px] text-primary">folder_open</span>
                  <span class="truncate max-w-[200px]">{{ workspaceShortName(task.workspacePath) }}</span>
                  <span
                    v-if="isWorkspaceOpen(task.workspacePath)"
                    class="px-1.5 py-0.5 text-[10px] rounded bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border border-emerald-500/20 font-medium"
                  >
                    {{ t('hostingOpenTag') }}
                  </span>
                </div>
                <div class="text-[11px] font-mono text-outline dark:text-slate-400 truncate max-w-[260px] mt-0.5" :title="task.workspacePath">
                  {{ task.workspacePath }}
                </div>
              </td>
              <td class="p-3.5 align-top">
                <div class="flex flex-wrap items-center gap-1">
                  <span
                    v-for="(badge, bIdx) in commandBadgeList(task).visible"
                    :key="`${task.id}-cmd-${bIdx}`"
                    :class="badge.badgeClass"
                    class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-bold border max-w-[180px]"
                    :title="badge.title"
                  >
                    <span class="material-symbols-outlined text-[13px] shrink-0">{{ badge.icon }}</span>
                    <span class="truncate">{{ badge.label }}</span>
                  </span>
                  <span
                    v-if="commandBadgeList(task).hiddenCount > 0"
                    :title="commandBadgeList(task).overflowTitle"
                    class="inline-flex items-center px-1.5 py-0.5 rounded-md text-[10.5px] font-mono font-bold bg-slate-500/10 text-slate-600 dark:text-slate-300 border border-slate-500/20"
                  >
                    +{{ commandBadgeList(task).hiddenCount }}
                  </span>
                  <span
                    v-if="task.preScriptEnabled"
                    class="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded-md text-[10.5px] font-semibold bg-amber-500/10 text-amber-700 dark:text-amber-300 border border-amber-500/25"
                    :title="task.preScriptInjectResult ? t('hostingPreScriptInjectResult') : t('hostingPreScriptEnable')"
                  >
                    <span class="material-symbols-outlined text-[12px]">code</span>
                    <span>{{ t('hostingPreScriptBadge') }}</span>
                    <span v-if="task.preScriptInjectResult" class="opacity-80">· {{ t('hostingPreScriptInjectBadge') }}</span>
                  </span>
                  <span
                    v-if="task.aiPromptEnabled"
                    class="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded-md text-[10.5px] font-semibold bg-violet-500/10 text-violet-700 dark:text-violet-300 border border-violet-500/25"
                    :title="task.aiPromptModel ? `${t('hostingAIPromptToggle')} · ${task.aiPromptModel}` : t('hostingAIPromptToggle')"
                  >
                    <span class="material-symbols-outlined text-[12px]">auto_awesome</span>
                    <span>{{ t('hostingAIPromptBadge') }}</span>
                  </span>
                  <span
                    v-if="task.concurrencyPolicy === 'allow'"
                    class="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded-md text-[10.5px] font-semibold bg-emerald-500/10 text-emerald-700 dark:text-emerald-300 border border-emerald-500/25"
                    :title="t('hostingConcurrencyHintAllow')"
                  >
                    <span>{{ t('hostingConcurrencyBadgeAllow') }}</span>
                  </span>
                  <span
                    v-else-if="task.concurrencyPolicy === 'workspace'"
                    class="inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded-md text-[10.5px] font-semibold bg-slate-500/10 text-slate-600 dark:text-slate-300 border border-slate-500/25"
                    :title="t('hostingConcurrencyHintWorkspace')"
                  >
                    <span>{{ t('hostingConcurrencyBadgeWorkspace') }}</span>
                  </span>
                </div>
                <div class="text-[11px] text-outline dark:text-slate-400 mt-1 truncate max-w-[200px]" :title="modelDisplayInfo(task).title">
                  {{ modelDisplayInfo(task).label }}
                </div>
              </td>
              <td class="p-3.5 align-top">
                <div class="font-medium text-on-surface dark:text-slate-200">
                  {{ formatSchedule(task) }}
                </div>
                <div class="text-[11px] text-outline dark:text-slate-400 font-mono mt-0.5">
                  {{ task.enabled && task.nextRunTime ? '下次: ' + formatTime(task.nextRunTime) : '已暂停调度' }}
                </div>
              </td>
              <td class="p-3.5 text-center align-top">
                <span :class="statusBadgeClass(task.lastStatus)" class="inline-block px-2 py-0.5 rounded-full text-[11px] font-bold border">
                  {{ statusText(task.lastStatus) }}
                </span>
              </td>
              <td class="p-3.5 text-center align-top">
                <label class="relative inline-flex items-center cursor-pointer mt-0.5">
                  <input
                    type="checkbox"
                    :checked="task.enabled"
                    @change="handleToggle(task)"
                    class="sr-only peer"
                  />
                  <div class="w-9 h-5 bg-slate-200 dark:bg-slate-700 rounded-full peer peer-checked:after:translate-x-4 after:content-[''] after:absolute after:top-[2px] after:left-[2px] after:bg-white after:rounded-full after:h-4 after:w-4 after:transition-all peer-checked:bg-primary"></div>
                </label>
              </td>
              <td class="p-3.5 text-right align-top whitespace-nowrap">
                <div class="inline-flex items-center gap-1">
                  <button
                    v-if="task.lastStatus === 'running' || task.lastStatus === 'waiting'"
                    type="button"
                    @click="handleStopRun(task)"
                    :disabled="stoppingTaskId === task.id"
                    :title="t('hostingStopRun')"
                    class="p-1.5 rounded-lg text-amber-600 dark:text-amber-400 hover:bg-amber-500/10 transition-colors cursor-pointer disabled:opacity-50"
                  >
                    <span class="material-symbols-outlined text-[17px]">pause_circle</span>
                  </button>
                  <button
                    v-if="(task.lastStatus === 'running' || task.lastStatus === 'waiting') && task.lastCascadeId"
                    type="button"
                    @click="handleFocusCascade(task)"
                    :title="t('hostingFocusCascade')"
                    class="p-1.5 rounded-lg text-blue-600 dark:text-blue-400 hover:bg-blue-500/10 transition-colors cursor-pointer"
                  >
                    <span class="material-symbols-outlined text-[17px]">open_in_new</span>
                  </button>
                  <button
                    type="button"
                    @click="handleRunNow(task)"
                    :title="t('hostingRunNow')"
                    class="p-1.5 rounded-lg text-emerald-600 dark:text-emerald-400 hover:bg-emerald-500/10 transition-colors cursor-pointer"
                  >
                    <span class="material-symbols-outlined text-[17px]">play_arrow</span>
                  </button>
                  <button
                    type="button"
                    @click="openEditModal(task)"
                    :title="t('hostingEdit')"
                    class="p-1.5 rounded-lg text-primary dark:text-primary-fixed-dim hover:bg-primary/10 transition-colors cursor-pointer"
                  >
                    <span class="material-symbols-outlined text-[17px]">edit</span>
                  </button>
                  <button
                    type="button"
                    @click="handleDelete(task)"
                    :title="t('hostingDelete')"
                    class="p-1.5 rounded-lg text-red-500 hover:bg-red-500/10 transition-colors cursor-pointer"
                  >
                    <span class="material-symbols-outlined text-[17px]">delete</span>
                  </button>
                </div>
              </td>
            </tr>
          </tbody>
        </table>
      </div>

      <!-- Tab 2: 执行日志 -->
      <HostingLogsPanel
        v-else
        :logs="logs"
        :total="logsTotal"
        :page="logPage"
        :pageSize="logPageSize"
        @page-change="changeLogPage"
      />
    </div>

    <HostingTaskModal
      :visible="modalVisible"
      :task="editingTask"
      :workspaces="workspaces"
      :models="models"
      :modelCatalog="modelCatalog"
      :commands="modalCommands"
      :commandsOnline="commandsOnline"
      :commandsError="commandsError"
      :loadingCommands="loadingCommands"
      :loadingWorkspaces="loadingWorkspaces"
      :saving="savingTask"
      @close="modalVisible = false"
      @refresh-workspaces="fetchWorkspacesAndModels"
      @refresh-commands="onRefreshCommands"
      @save="handleSaveTask"
    />

    <HostingMCPModal
      :visible="mcpModalVisible"
      :mcpInfo="mcpInfo"
      @close="mcpModalVisible = false"
      @updated="mcpInfo = $event"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue';
import HostingLogsPanel from '../components/hosting/HostingLogsPanel.vue';
import HostingMCPModal from '../components/modals/HostingMCPModal.vue';
import HostingTaskModal from '../components/modals/HostingTaskModal.vue';
import i18n from '../shared/i18n';
import { ipcRenderer } from '../shared/ipc';
import type { HostingMCPStatusInfo, HostingRunLog, HostingTask, HubStatus, ModelCatalog, ModelOption, SlashCommandEntry, WorkspaceProject } from '../types/hosting';
import state from '../ui/dashboardState';
import { buildCommandBadgeList, buildFallbackGoalEntry, mergeSlashCommandEntries } from '../ui/hostingCommands';
import {
  formatHostingSchedule as formatSchedule,
  formatHostingTime as formatTime,
  statusBadgeClass,
  statusText,
} from '../ui/hostingHelpers';
import { buildHostingMenuModel, resolveHostingModelDisplay } from '../ui/hostingModelGroups';

const t = (key: string) => {
  const dict = i18n[state.currentLanguage || 'zh'] || i18n.zh;
  return dict[key] || key;
};

const hubStatus = ref<HubStatus>({ online: false, port: 0, pid: 0, version: '', userEmail: '' });
const workspaces = ref<WorkspaceProject[]>([]);
const models = ref<ModelOption[]>([]);
const modelCatalog = ref<ModelCatalog | null>(null);
const globalCommands = ref<SlashCommandEntry[]>([buildFallbackGoalEntry()]);
const modalCommands = ref<SlashCommandEntry[]>([buildFallbackGoalEntry()]);
const commandsOnline = ref(false);
const commandsError = ref('');
const loadingCommands = ref(false);
let commandsReqSeq = 0;
const hostingMenuModel = computed(() => buildHostingMenuModel(models.value, modelCatalog.value));
const tasks = ref<HostingTask[]>([]);
const logs = ref<HostingRunLog[]>([]);
const logsTotal = ref(0);
const logPage = ref(1);
const logPageSize = 15;

const activeTab = ref<'tasks' | 'logs'>('tasks');
const loading = ref(false);
const loadingWorkspaces = ref(false);
const savingTask = ref(false);
const stoppingTaskId = ref<number | null>(null);
const modalVisible = ref(false);
const mcpModalVisible = ref(false);
const mcpInfo = ref<HostingMCPStatusInfo | null>(null);
const editingTask = ref<HostingTask | null>(null);
const bannerError = ref('');
const bannerInfo = ref('');

let unbindUpdated: (() => void) | null = null;
let statusPollTimer: ReturnType<typeof setInterval> | null = null;

const enabledCount = computed(() => tasks.value.filter((item) => item.enabled).length);
const runningCount = computed(() => tasks.value.filter((item) => item.lastStatus === 'running' || item.lastStatus === 'waiting').length);

async function fetchStatus() {
  const res = await ipcRenderer.invoke('hosting:status');
  if (res?.success && res.status) {
    hubStatus.value = res.status;
  }
}

async function fetchMCPStatus() {
  const res = await ipcRenderer.invoke('hosting:mcp:get-status');
  if (res?.success && res.mcp) {
    mcpInfo.value = res.mcp;
  }
}

function openMcpModal() {
  mcpModalVisible.value = true;
  void fetchMCPStatus();
}

async function fetchCommands(workspaceUri = '', modelId = '') {
  const seq = ++commandsReqSeq;
  loadingCommands.value = true;
  try {
    const res = await ipcRenderer.invoke('hosting:commands:list', {
      workspaceUri,
      modelId,
    });
    if (seq !== commandsReqSeq) return;
    if (res?.success && Array.isArray(res.commands)) {
      const list = res.commands as SlashCommandEntry[];
      modalCommands.value = list;
      commandsOnline.value = Boolean(res.online);
      commandsError.value = res?.catalog?.error || '';
      if (!workspaceUri) {
        globalCommands.value = list;
      } else {
        globalCommands.value = mergeSlashCommandEntries(globalCommands.value, list);
      }
    }
  } catch (err: any) {
    if (seq !== commandsReqSeq) return;
    commandsOnline.value = false;
    commandsError.value = err?.message || '获取指令列表失败';
  } finally {
    if (seq === commandsReqSeq) {
      loadingCommands.value = false;
    }
  }
}

function onRefreshCommands(payload: { workspaceUri: string; modelId: string }) {
  void fetchCommands(payload.workspaceUri, payload.modelId);
}

async function fetchWorkspacesAndModels() {
  loadingWorkspaces.value = true;
  try {
    const [wsRes, modelRes] = await Promise.all([
      ipcRenderer.invoke('hosting:workspaces:list'),
      ipcRenderer.invoke('hosting:models:list'),
      fetchCommands(''),
    ]);
    if (wsRes?.success && Array.isArray(wsRes.workspaces)) {
      workspaces.value = wsRes.workspaces;
    }
    if (modelRes?.success && Array.isArray(modelRes.models)) {
      models.value = modelRes.models;
    }
    if (modelRes?.success && modelRes.catalog) {
      modelCatalog.value = modelRes.catalog as ModelCatalog;
    }
  } finally {
    loadingWorkspaces.value = false;
  }
}

async function fetchTasks() {
  const res = await ipcRenderer.invoke('hosting:tasks:list');
  if (res?.success && Array.isArray(res.tasks)) {
    tasks.value = res.tasks;
  }
}

async function fetchLogs() {
  const res = await ipcRenderer.invoke('hosting:logs:list', { page: logPage.value, pageSize: logPageSize });
  if (res?.success) {
    logs.value = Array.isArray(res.logs) ? res.logs : [];
    logsTotal.value = res.total || 0;
  }
}

async function refreshAll() {
  loading.value = true;
  bannerError.value = '';
  try {
    await Promise.all([fetchStatus(), fetchMCPStatus(), fetchWorkspacesAndModels(), fetchTasks(), fetchLogs()]);
  } catch (err: any) {
    bannerError.value = err?.message || '刷新失败';
  } finally {
    loading.value = false;
  }
}

function openCreateModal() {
  editingTask.value = null;
  modalVisible.value = true;
  if (workspaces.value.length === 0) {
    void fetchWorkspacesAndModels();
  } else {
    void fetchCommands(workspaces.value[0]?.uri || '', '');
  }
}

function openEditModal(task: HostingTask) {
  editingTask.value = { ...task };
  modalVisible.value = true;
  void fetchCommands(task.workspaceUri || '', task.modelId || '');
}

async function handleSaveTask(payload: Partial<HostingTask>) {
  savingTask.value = true;
  bannerError.value = '';
  try {
    const res = await ipcRenderer.invoke('hosting:tasks:save', payload);
    if (!res?.success) {
      bannerError.value = res?.error || '保存失败';
      return;
    }
    modalVisible.value = false;
    await fetchTasks();
  } finally {
    savingTask.value = false;
  }
}

async function handleToggle(task: HostingTask) {
  const res = await ipcRenderer.invoke('hosting:tasks:toggle', { id: task.id, enabled: !task.enabled });
  if (!res?.success) {
    bannerError.value = res?.error || '切换状态失败';
    return;
  }
  await fetchTasks();
}

async function handleRunNow(task: HostingTask) {
  bannerError.value = '';
  bannerInfo.value = '';
  const res = await ipcRenderer.invoke('hosting:tasks:run', { id: task.id });
  if (!res?.success) {
    bannerError.value = res?.error || '立即派发失败';
    return;
  }
  setTimeout(() => {
    void fetchTasks();
    void fetchLogs();
  }, 500);
}

async function handleStopRun(task: HostingTask) {
  bannerError.value = '';
  bannerInfo.value = '';
  stoppingTaskId.value = task.id;
  try {
    const res = await ipcRenderer.invoke('hosting:tasks:stop', { id: task.id });
    if (!res?.success) {
      bannerError.value = res?.error || '暂停本次任务失败';
      return;
    }
    await Promise.all([fetchTasks(), fetchLogs()]);
  } finally {
    stoppingTaskId.value = null;
  }
}

async function handleFocusCascade(task: HostingTask) {
  bannerError.value = '';
  bannerInfo.value = '';
  const res = await ipcRenderer.invoke('hosting:tasks:focus', { id: task.id });
  if (!res?.success) {
    bannerError.value = res?.error || '定位会话失败';
    return;
  }
  const f = res?.focus;
  if (f) {
    const parts: string[] = [];
    parts.push(f.windowFocused ? `已前置打开 Antigravity 工程窗口 (${f.workspacePath})` : `目标工程：${f.workspacePath}`);
    if (f.summary) parts.push(`会话标题：${f.summary}`);
    if (f.cascadeId) parts.push(`会话 ID：${f.cascadeId}`);
    if (f.waitingSummary) parts.push(`等待确认原因：${f.waitingSummary}`);
    bannerInfo.value = parts.join(' ｜ ');
  }
}

async function handleDelete(task: HostingTask) {
  const confirmed = typeof (window as any).$confirm === 'function'
    ? await (window as any).$confirm(`确定要删除托管任务「${task.name}」吗？`)
    : window.confirm(`确定要删除托管任务「${task.name}」吗？`);
  if (!confirmed) return;

  const res = await ipcRenderer.invoke('hosting:tasks:delete', { id: task.id });
  if (!res?.success) {
    bannerError.value = res?.error || '删除失败';
    return;
  }
  await fetchTasks();
}

async function handleClearLogs() {
  const res = await ipcRenderer.invoke('hosting:logs:clear');
  if (res?.success) {
    logPage.value = 1;
    await fetchLogs();
  }
}

function switchToLogsTab() {
  activeTab.value = 'logs';
  void fetchLogs();
}

function changeLogPage(nextPage: number) {
  logPage.value = nextPage;
  void fetchLogs();
}

function workspaceShortName(p: string): string {
  const parts = (p || '').split(/[\\/]/).filter(Boolean);
  return parts[parts.length - 1] || p || '-';
}

function isWorkspaceOpen(p: string): boolean {
  const norm = (p || '').toLowerCase();
  return workspaces.value.some((w) => w.isOpen && w.path.toLowerCase() === norm);
}

function modelDisplayInfo(task: HostingTask) {
  return resolveHostingModelDisplay(task.modelId, task.executionModelId, hostingMenuModel.value, t('hostingModelDefault'));
}

function commandBadgeList(task: HostingTask) {
  return buildCommandBadgeList(task, globalCommands.value, state.currentLanguage === 'en', 2);
}

onMounted(() => {
  void refreshAll();
  unbindUpdated = ipcRenderer.on('hosting:updated', (_event: any, payload?: any) => {
    if (payload && typeof payload.skipMessage === 'string' && payload.skipMessage) {
      if (payload.skipKind === 'prescript') {
        bannerInfo.value = payload.skipMessage;
      } else {
        bannerError.value = payload.skipMessage;
      }
    }
    void fetchTasks();
    void fetchLogs();
  });
  statusPollTimer = setInterval(() => {
    if (runningCount.value > 0) {
      void fetchTasks();
      if (activeTab.value === 'logs') {
        void fetchLogs();
      }
    }
  }, 5000);
});

onUnmounted(() => {
  if (unbindUpdated) {
    unbindUpdated();
    unbindUpdated = null;
  }
  if (statusPollTimer) {
    clearInterval(statusPollTimer);
    statusPollTimer = null;
  }
});
</script>
