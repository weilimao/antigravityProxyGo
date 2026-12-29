<template>
  <div
    v-if="visible"
    class="fixed inset-0 bg-slate-950/75 flex items-center justify-center z-50 p-4"
    @click.self="$emit('close')"
  >
    <div class="bg-white dark:bg-[#1e2538] rounded-2xl border border-outline-variant/60 shadow-2xl w-[1520px] max-w-[96vw] max-h-[90vh] flex flex-col">
      <!-- Header -->
      <div class="shrink-0 px-6 py-4 border-b border-outline-variant/30 flex justify-between items-center rounded-t-2xl bg-slate-50/50 dark:bg-white/5">
        <div class="flex items-center gap-2 min-w-0">
          <span class="material-symbols-outlined text-primary text-[20px]">coffee</span>
          <span class="text-sm font-bold text-on-surface dark:text-white truncate">
            {{ task ? t('hostingModalTitleEdit') : t('hostingModalTitleNew') }}
          </span>
        </div>
        <button
          type="button"
          @click="$emit('close')"
          class="text-outline hover:text-primary transition-colors flex items-center justify-center p-1 rounded-full hover:bg-slate-100 dark:hover:bg-white/5 cursor-pointer"
        >
          <span class="material-symbols-outlined text-[18px]">close</span>
        </button>
      </div>

      <!-- Body -->
      <div class="flex-1 min-h-0 flex flex-col overflow-hidden">
        <div v-if="errorMsg" class="shrink-0 mx-6 mt-4 px-3.5 py-2.5 rounded-xl bg-red-500/10 border border-red-500/30 text-red-600 dark:text-red-400 text-[12px] flex items-center gap-2">
          <span class="material-symbols-outlined text-[16px]">error</span>
          <span>{{ errorMsg }}</span>
        </div>

        <div class="flex-1 min-h-0 overflow-y-auto xl:overflow-hidden grid grid-cols-1 lg:grid-cols-[350px_minmax(0,1fr)] xl:grid-cols-[350px_minmax(0,1fr)_minmax(0,1.15fr)] xl:grid-rows-[minmax(0,1fr)]">
          <!-- 左栏：基础与调度配置 -->
          <div class="p-5 space-y-4 xl:overflow-y-auto xl:min-h-0">
            <!-- 任务名称 -->
            <div>
              <label class="block text-[11.5px] font-bold text-outline dark:text-outline-variant mb-1.5">
                {{ t('hostingLabelName') }} <span class="text-red-500">*</span>
              </label>
              <input
                v-model="form.name"
                type="text"
                :placeholder="t('hostingPlaceholderName')"
                class="w-full px-3.5 py-2 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 rounded-xl text-[12.5px] text-on-surface dark:text-white focus:outline-none focus:border-primary"
              />
            </div>

            <!-- 选择工作区工程 -->
            <div>
              <div class="flex items-center justify-between mb-1.5">
                <label class="block text-[11.5px] font-bold text-outline dark:text-outline-variant">
                  {{ t('hostingLabelWorkspace') }} <span class="text-red-500">*</span>
                </label>
                <button
                  type="button"
                  @click="$emit('refresh-workspaces')"
                  :disabled="loadingWorkspaces"
                  class="flex items-center gap-1 text-[11px] font-semibold text-primary dark:text-primary-fixed-dim hover:underline cursor-pointer disabled:opacity-50"
                >
                  <span class="material-symbols-outlined text-[14px]" :class="{ 'animate-spin': loadingWorkspaces }">sync</span>
                  <span>{{ t('hostingWorkspaceRefresh') }}</span>
                </button>
              </div>

              <select
                v-model="selectedWorkspaceUri"
                @change="onSelectWorkspaceChange"
                class="w-full px-3.5 py-2 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 rounded-xl text-[12.5px] text-on-surface dark:text-white focus:outline-none focus:border-primary cursor-pointer"
              >
                <option value="" disabled>-- 请从 Antigravity 工作区工程中选择 --</option>
                <option v-for="ws in workspaces" :key="ws.uri" :value="ws.uri">
                  {{ ws.isOpen ? '🟢 [打开中] ' : '' }}{{ ws.name }} — {{ ws.path }}
                </option>
                <option value="__manual__">✍️ 手动指定本地工程路径...</option>
              </select>

              <input
                v-if="selectedWorkspaceUri === '__manual__' || (!selectedWorkspaceUri && form.workspacePath)"
                v-model="form.workspacePath"
                type="text"
                :placeholder="t('hostingManualWorkspacePlaceholder')"
                class="mt-2 w-full px-3.5 py-2 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 rounded-xl text-[12px] font-mono text-on-surface dark:text-white focus:outline-none focus:border-primary"
              />
              <div v-else-if="form.workspacePath" class="mt-1.5 text-[11px] text-outline dark:text-slate-400 font-mono truncate px-1">
                {{ form.workspacePath }}
              </div>
            </div>

            <!-- Antigravity 斜杠指令多选（系统/工作流/自定义/插件指令） -->
            <HostingCommandSelector
              :selected="form.slashCommands"
              :commands="commands"
              :online="commandsOnline"
              :error="commandsError"
              :loading="loadingCommands"
              @update:selected="onUpdateCommands"
              @refresh="emitRefreshCommands"
            />

            <!-- 并发策略 -->
            <div>
              <label class="block text-[11.5px] font-bold text-outline dark:text-outline-variant mb-1.5">
                {{ t('hostingLabelConcurrency') }}
              </label>
              <select
                v-model="form.concurrencyPolicy"
                class="w-full px-3.5 py-2 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 rounded-xl text-[12.5px] text-on-surface dark:text-white focus:outline-none focus:border-primary cursor-pointer"
              >
                <option value="self">{{ t('hostingConcurrencySelf') }}</option>
                <option value="allow">{{ t('hostingConcurrencyAllow') }}</option>
                <option value="workspace">{{ t('hostingConcurrencyWorkspace') }}</option>
              </select>
              <div class="mt-1.5 text-[11px] text-outline dark:text-slate-400 leading-relaxed px-0.5">
                {{ concurrencyPolicyHint }}
              </div>
            </div>

            <!-- 指定执行模型（独占整行，分组与 Orchestrator 级联选择） -->
            <div>
              <label class="block text-[11.5px] font-bold text-outline dark:text-outline-variant mb-1.5">
                {{ t('hostingLabelModel') }}
              </label>
              <HostingModelSelector
                :model-id="form.modelId"
                :execution-model-id="form.executionModelId"
                :models="models"
                :catalog="modelCatalog"
                :default-label="t('hostingModelDefault')"
                @select="onSelectModel"
              />
            </div>

            <!-- 调度周期配置 -->
            <div class="space-y-4 border-t border-outline-variant/20 pt-4">
              <div>
                <label class="block text-[11.5px] font-bold text-outline dark:text-outline-variant mb-1.5">
                  {{ t('hostingLabelScheduleType') }}
                </label>
                <select
                  v-model="form.scheduleType"
                  class="w-full px-3.5 py-2 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 rounded-xl text-[12.5px] text-on-surface dark:text-white focus:outline-none focus:border-primary cursor-pointer"
                >
                  <option value="interval">{{ t('hostingScheduleInterval') }}</option>
                  <option value="daily">{{ t('hostingScheduleDaily') }}</option>
                </select>
              </div>

              <div v-if="form.scheduleType === 'interval'">
                <label class="block text-[11.5px] font-bold text-outline dark:text-outline-variant mb-1.5">
                  {{ t('hostingLabelIntervalMinutes') }}
                </label>
                <div class="flex items-center gap-2">
                  <input
                    v-model.number="intervalMinutes"
                    type="number"
                    min="1"
                    step="1"
                    class="w-24 shrink-0 px-3 py-2 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 rounded-xl text-[12.5px] font-mono text-on-surface dark:text-white focus:outline-none focus:border-primary"
                  />
                  <div class="flex flex-wrap gap-1">
                    <button
                      v-for="preset in intervalPresets"
                      :key="preset.minutes"
                      type="button"
                      @click="intervalMinutes = preset.minutes"
                      :class="intervalMinutes === preset.minutes ? 'bg-primary text-white border-primary' : 'bg-slate-100 dark:bg-white/5 text-outline border-outline-variant/30 hover:text-primary'"
                      class="px-2 py-1 text-[11px] font-medium rounded-lg border transition-colors cursor-pointer"
                    >
                      {{ preset.label }}
                    </button>
                  </div>
                </div>
              </div>

              <div v-else>
                <label class="block text-[11.5px] font-bold text-outline dark:text-outline-variant mb-1.5">
                  {{ t('hostingLabelDailyTime') }}
                </label>
                <input
                  v-model="form.dailyTime"
                  type="time"
                  class="w-full px-3.5 py-2 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 rounded-xl text-[12.5px] font-mono text-on-surface dark:text-white focus:outline-none focus:border-primary"
                />
              </div>
            </div>

            <!-- 启用状态 -->
            <div class="flex items-center gap-2.5 pt-2 border-t border-outline-variant/20">
              <input
                id="hostingTaskEnabled"
                v-model="form.enabled"
                type="checkbox"
                class="w-4 h-4 accent-primary rounded cursor-pointer"
              />
              <label for="hostingTaskEnabled" class="text-[12px] font-medium text-on-surface dark:text-slate-200 cursor-pointer select-none">
                {{ t('hostingLabelEnabled') }}
              </label>
            </div>
          </div>

          <!-- 中栏：前置检查脚本与结果注入 -->
          <div class="p-5 flex flex-col gap-4 xl:overflow-y-auto xl:min-h-0 border-t lg:border-t-0 lg:border-l border-outline-variant/25">
            <!-- 前置检查脚本 (JS，可选) -->
            <HostingPreScriptEditor
              v-model:enabled="form.preScriptEnabled"
              v-model:script="form.preScript"
              :taskId="form.id"
              :taskName="form.name"
              :workspaceUri="selectedWorkspaceUri === '__manual__' ? '' : form.workspaceUri"
              :workspacePath="form.workspacePath"
              :prompt="form.prompt"
              :noTopBorder="true"
              :fillHeight="true"
              @update:testResult="preScriptTestResult = $event"
            />

            <!-- 接收前置脚本返回结果派发给会话选项 -->
            <div
              v-if="form.preScriptEnabled"
              class="shrink-0 p-3 rounded-xl bg-primary/5 dark:bg-primary/10 border border-primary/20 flex items-start gap-2.5"
            >
              <input
                id="hostingPreScriptInjectResult"
                v-model="form.preScriptInjectResult"
                type="checkbox"
                class="mt-0.5 w-4 h-4 accent-primary rounded cursor-pointer flex-shrink-0"
              />
              <label for="hostingPreScriptInjectResult" class="cursor-pointer select-none space-y-0.5">
                <div class="text-[12px] font-bold text-on-surface dark:text-white">
                  {{ t('hostingPreScriptInjectResult') }}
                </div>
                <div class="text-[11px] text-outline dark:text-slate-300 leading-relaxed">
                  {{ t('hostingPreScriptInjectHint') }}
                </div>
              </label>
            </div>
          </div>

          <!-- 右栏：派发任务指令 Prompt（独占整列） -->
          <div class="p-5 flex flex-col min-h-[280px] xl:min-h-0 xl:overflow-y-auto border-t xl:border-t-0 xl:border-l border-outline-variant/25 lg:col-span-2 xl:col-span-1">
            <HostingAIPromptConfig
              v-model:enabled="form.aiPromptEnabled"
              v-model:model="form.aiPromptModel"
              v-model:fallback="form.aiPromptFallback"
              :taskName="form.name"
              :workspaceUri="selectedWorkspaceUri === '__manual__' ? '' : form.workspaceUri"
              :workspacePath="form.workspacePath"
              :enableGoal="syncedSlashFields.enableGoal"
              :slashCommand="syncedSlashFields.slashCommand"
              :slashCommandType="syncedSlashFields.slashCommandType"
              :slashCommandPlugin="syncedSlashFields.slashCommandPlugin"
              :slashCommands="syncedSlashFields.slashCommands"
              :prompt="form.prompt"
              :preScriptEnabled="form.preScriptEnabled"
              :preScriptInjectResult="form.preScriptInjectResult"
              :preScriptTestResult="preScriptTestResult"
              @apply-preview="form.prompt = $event"
            />

            <div class="flex flex-wrap items-center justify-between gap-2 mb-1.5 shrink-0">
              <label class="block text-[11.5px] font-bold text-outline dark:text-outline-variant">
                {{ form.aiPromptEnabled ? t('hostingPromptBaseLabel') : t('hostingLabelPrompt') }}
                <span v-if="!(form.preScriptEnabled && form.preScriptInjectResult)" class="text-red-500">*</span>
              </label>
              <div class="flex items-center gap-2 text-[11px]">
                <button
                  type="button"
                  @click="applyPreset('sweep')"
                  class="text-primary dark:text-primary-fixed-dim hover:underline font-medium cursor-pointer"
                >
                  {{ t('hostingPresetSweep') }}
                </button>
                <span class="text-outline/30">|</span>
                <button
                  type="button"
                  @click="applyPreset('review')"
                  class="text-outline hover:text-primary hover:underline font-medium cursor-pointer"
                >
                  {{ t('hostingPresetReview') }}
                </button>
              </div>
            </div>
            <textarea
              v-model="form.prompt"
              rows="12"
              :placeholder="form.aiPromptEnabled ? t('hostingPlaceholderPromptBase') : t('hostingPlaceholderPrompt')"
              class="w-full flex-1 min-h-[180px] xl:min-h-0 resize-y xl:resize-none px-3.5 py-2.5 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 rounded-xl text-[12.5px] text-on-surface dark:text-white focus:outline-none focus:border-primary leading-relaxed"
            ></textarea>
          </div>
        </div>
      </div>

      <!-- Footer -->
      <div class="shrink-0 px-6 py-4 border-t border-outline-variant/30 flex justify-end gap-3 rounded-b-2xl bg-slate-50/50 dark:bg-white/5">
        <button
          type="button"
          @click="$emit('close')"
          class="px-4 py-1.5 text-[12px] font-bold bg-slate-100 hover:bg-slate-200 dark:bg-white/5 dark:hover:bg-white/10 text-on-surface dark:text-white rounded-lg border border-outline-variant/40 transition-colors cursor-pointer"
        >
          {{ t('btnCancel') }}
        </button>
        <button
          type="button"
          @click="handleSubmit"
          :disabled="saving"
          class="px-5 py-1.5 bg-primary text-white hover:bg-primary/90 rounded-lg text-[12px] font-bold transition-all shadow-sm cursor-pointer disabled:opacity-60"
        >
          {{ saving ? '保存中...' : t('btnSaveTask') }}
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import type {
  HostingAIPromptFallback,
  HostingConcurrencyPolicy,
  HostingTask,
  ModelCatalog,
  ModelOption,
  PreScriptTestResult,
  SlashCommandEntry,
  SlashCommandRef,
  WorkspaceProject,
} from '../../types/hosting';
import i18n from '../../shared/i18n';
import state from '../../ui/dashboardState';
import { buildSaveSlashFields, resolveTaskSlashCommands } from '../../ui/hostingCommands';
import HostingAIPromptConfig from '../hosting/HostingAIPromptConfig.vue';
import HostingCommandSelector from '../hosting/HostingCommandSelector.vue';
import HostingModelSelector from '../hosting/HostingModelSelector.vue';
import HostingPreScriptEditor from '../hosting/HostingPreScriptEditor.vue';

const props = defineProps<{
  visible: boolean;
  task: HostingTask | null;
  workspaces: WorkspaceProject[];
  models: ModelOption[];
  modelCatalog?: ModelCatalog | null;
  commands: SlashCommandEntry[];
  commandsOnline: boolean;
  commandsError?: string;
  loadingCommands?: boolean;
  loadingWorkspaces: boolean;
  saving: boolean;
}>();

const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'refresh-workspaces'): void;
  (e: 'refresh-commands', payload: { workspaceUri: string; modelId: string }): void;
  (e: 'save', payload: Partial<HostingTask>): void;
}>();

const t = (key: string) => {
  const dict = i18n[state.currentLanguage || 'zh'] || i18n.zh;
  return dict[key] || key;
};

const intervalPresets = [
  { label: '30m', minutes: 30 },
  { label: '1h', minutes: 60 },
  { label: '4h', minutes: 240 },
  { label: '12h', minutes: 720 },
  { label: '24h', minutes: 1440 },
];

const form = ref({
  id: 0,
  name: '',
  workspaceUri: '',
  workspacePath: '',
  prompt: '',
  modelId: '',
  executionModelId: '',
  slashCommands: [{ name: 'goal', type: 'SLASH_COMMAND_TYPE_SYSTEM', pluginName: '' }] as SlashCommandRef[],
  scheduleType: 'interval' as 'interval' | 'daily',
  dailyTime: '02:00',
  preScriptEnabled: false,
  preScript: '',
  preScriptInjectResult: false,
  concurrencyPolicy: 'self' as HostingConcurrencyPolicy,
  aiPromptEnabled: false,
  aiPromptModel: '',
  aiPromptFallback: 'fallback' as HostingAIPromptFallback,
  enabled: true,
});

const intervalMinutes = ref(60);
const selectedWorkspaceUri = ref('');
const errorMsg = ref('');
const preScriptTestResult = ref<PreScriptTestResult | null>(null);

const syncedSlashFields = computed(() => buildSaveSlashFields(form.value.slashCommands));

const concurrencyPolicyHint = computed(() => {
  if (form.value.concurrencyPolicy === 'allow') return t('hostingConcurrencyHintAllow');
  if (form.value.concurrencyPolicy === 'workspace') return t('hostingConcurrencyHintWorkspace');
  return t('hostingConcurrencyHintSelf');
});

watch(
  () => [props.visible, props.task] as const,
  ([vis, task]) => {
    if (!vis) return;
    errorMsg.value = '';
    preScriptTestResult.value = null;
    if (task) {
      const resolvedCmds = resolveTaskSlashCommands(task);
      form.value = {
        id: task.id,
        name: task.name,
        workspaceUri: task.workspaceUri,
        workspacePath: task.workspacePath,
        prompt: task.prompt,
        modelId: task.modelId || '',
        executionModelId: task.modelId ? (task.executionModelId || '') : '',
        slashCommands: resolvedCmds,
        scheduleType: task.scheduleType || 'interval',
        dailyTime: task.dailyTime || '02:00',
        preScriptEnabled: Boolean(task.preScriptEnabled),
        preScript: task.preScript || '',
        preScriptInjectResult: Boolean(task.preScriptInjectResult),
        concurrencyPolicy: (task.concurrencyPolicy === 'allow' || task.concurrencyPolicy === 'workspace' ? task.concurrencyPolicy : 'self') as HostingConcurrencyPolicy,
        aiPromptEnabled: Boolean(task.aiPromptEnabled),
        aiPromptModel: task.aiPromptModel || '',
        aiPromptFallback: (task.aiPromptFallback === 'skip' ? 'skip' : 'fallback') as HostingAIPromptFallback,
        enabled: task.enabled,
      };
      intervalMinutes.value = Math.max(1, Math.round((task.intervalSeconds || 3600) / 60));
      const matched = props.workspaces.find((w) => w.uri === task.workspaceUri || w.path === task.workspacePath);
      selectedWorkspaceUri.value = matched ? matched.uri : '__manual__';
    } else {
      const firstWs = props.workspaces[0];
      const defaultCmds = resolveTaskSlashCommands(null);
      form.value = {
        id: 0,
        name: '',
        workspaceUri: firstWs ? firstWs.uri : '',
        workspacePath: firstWs ? firstWs.path : '',
        prompt: '请检查当前工作区工程中的所有待处理问题单、报错和未修复缺陷，制定完整修复计划并一次性全部修改并验证通过。',
        modelId: '',
        executionModelId: '',
        slashCommands: defaultCmds,
        scheduleType: 'interval',
        dailyTime: '02:00',
        preScriptEnabled: false,
        preScript: '',
        preScriptInjectResult: false,
        concurrencyPolicy: 'self' as HostingConcurrencyPolicy,
        aiPromptEnabled: false,
        aiPromptModel: '',
        aiPromptFallback: 'fallback' as HostingAIPromptFallback,
        enabled: true,
      };
      intervalMinutes.value = 60;
      selectedWorkspaceUri.value = firstWs ? firstWs.uri : '';
    }
  },
  { immediate: true }
);

function onUpdateCommands(list: SlashCommandRef[]) {
  form.value.slashCommands = list;
}

function emitRefreshCommands() {
  emit('refresh-commands', {
    workspaceUri: selectedWorkspaceUri.value === '__manual__' ? '' : form.value.workspaceUri.trim(),
    modelId: form.value.modelId,
  });
}

function onSelectModel(payload: { modelId: string; executionModelId: string }) {
  form.value.modelId = payload.modelId;
  form.value.executionModelId = payload.modelId ? payload.executionModelId : '';
}

function onSelectWorkspaceChange() {
  if (selectedWorkspaceUri.value === '__manual__') {
    form.value.workspaceUri = '';
    emitRefreshCommands();
    return;
  }
  const found = props.workspaces.find((w) => w.uri === selectedWorkspaceUri.value);
  if (found) {
    form.value.workspaceUri = found.uri;
    form.value.workspacePath = found.path;
    emitRefreshCommands();
  }
}

function applyPreset(kind: 'sweep' | 'review') {
  if (kind === 'sweep') {
    form.value.prompt = '请全面检索当前工作区工程中的问题单、TODO、编译或测试错误，逐一制定方案、完成代码修改并执行验证测试，直到全部问题解决。';
  } else {
    form.value.prompt = '请对当前工作区工程进行全量代码体检与测试巡检，修复发现的潜在缺陷、边界异常与失败用例，并输出修改总结。';
  }
}

function handleSubmit() {
  errorMsg.value = '';
  if (!form.value.name.trim()) {
    errorMsg.value = '请输入托管任务名称';
    return;
  }
  if (!form.value.workspaceUri.trim() && !form.value.workspacePath.trim()) {
    errorMsg.value = '请选择目标 Antigravity 工作区工程';
    return;
  }
  if (!form.value.prompt.trim() && !(form.value.preScriptEnabled && form.value.preScriptInjectResult)) {
    errorMsg.value = '请输入派发任务指令';
    return;
  }
  if (form.value.preScriptEnabled && !form.value.preScript.trim()) {
    errorMsg.value = '启用前置检查脚本时脚本内容不能为空';
    return;
  }
  if (form.value.aiPromptEnabled && !form.value.aiPromptModel.trim()) {
    errorMsg.value = '启用 AI 动态生成派发指令时请选择推理模型';
    return;
  }

  emit('save', {
    id: form.value.id,
    name: form.value.name.trim(),
    workspaceUri: selectedWorkspaceUri.value === '__manual__' ? '' : form.value.workspaceUri.trim(),
    workspacePath: form.value.workspacePath.trim(),
    prompt: form.value.prompt.trim(),
    modelId: form.value.modelId,
    executionModelId: form.value.modelId ? form.value.executionModelId : '',
    ...syncedSlashFields.value,
    scheduleType: form.value.scheduleType,
    intervalSeconds: Math.max(60, Math.round((intervalMinutes.value || 60) * 60)),
    dailyTime: form.value.dailyTime || '02:00',
    preScriptEnabled: form.value.preScriptEnabled,
    preScript: form.value.preScript,
    preScriptInjectResult: form.value.preScriptInjectResult,
    concurrencyPolicy: form.value.concurrencyPolicy,
    aiPromptEnabled: form.value.aiPromptEnabled,
    aiPromptModel: form.value.aiPromptModel.trim(),
    aiPromptFallback: form.value.aiPromptFallback,
    enabled: form.value.enabled,
  });
}
</script>
