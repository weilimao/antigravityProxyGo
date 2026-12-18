<template>
  <div
    v-if="visible"
    class="fixed inset-0 bg-slate-950/75 flex items-center justify-center z-50 p-4"
    @click.self="$emit('close')"
  >
    <div class="bg-white dark:bg-[#1e2538] rounded-2xl border border-outline-variant/60 shadow-2xl w-[720px] max-w-[95vw] max-h-[88vh] flex flex-col">
      <!-- Header -->
      <div class="px-6 py-4 border-b border-outline-variant/30 flex justify-between items-center rounded-t-2xl bg-slate-50/50 dark:bg-white/5">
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
      <div class="p-6 overflow-y-auto flex-grow space-y-4">
        <div v-if="errorMsg" class="px-3.5 py-2.5 rounded-xl bg-red-500/10 border border-red-500/30 text-red-600 dark:text-red-400 text-[12px] flex items-center gap-2">
          <span class="material-symbols-outlined text-[16px]">error</span>
          <span>{{ errorMsg }}</span>
        </div>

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

        <!-- 原生 /goal 长程托管开关 & 模型选择 -->
        <div class="grid grid-cols-1 md:grid-cols-2 gap-4 pt-1">
          <div class="p-3.5 rounded-xl bg-primary/5 dark:bg-primary/10 border border-primary/20 flex items-start gap-3">
            <input
              id="hostingEnableGoal"
              v-model="form.enableGoal"
              type="checkbox"
              class="mt-0.5 w-4 h-4 accent-primary rounded cursor-pointer flex-shrink-0"
            />
            <label for="hostingEnableGoal" class="cursor-pointer select-none">
              <div class="text-[12px] font-bold text-primary dark:text-primary-fixed-dim">
                {{ t('hostingLabelGoal') }}
              </div>
              <div class="text-[11px] text-outline dark:text-slate-300 leading-relaxed mt-0.5">
                {{ t('hostingGoalHint') }}
              </div>
            </label>
          </div>

          <div>
            <label class="block text-[11.5px] font-bold text-outline dark:text-outline-variant mb-1.5">
              {{ t('hostingLabelModel') }}
            </label>
            <select
              v-model="form.modelId"
              class="w-full px-3.5 py-2 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 rounded-xl text-[12.5px] text-on-surface dark:text-white focus:outline-none focus:border-primary cursor-pointer"
            >
              <option value="">{{ t('hostingModelDefault') }}</option>
              <option v-for="m in models" :key="m.modelId" :value="m.modelId">
                {{ m.label }} ({{ m.modelId }})
              </option>
            </select>
          </div>
        </div>

        <!-- 调度周期配置 -->
        <div class="grid grid-cols-1 md:grid-cols-2 gap-4 border-t border-outline-variant/20 pt-4">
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
                class="w-28 px-3 py-2 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 rounded-xl text-[12.5px] font-mono text-on-surface dark:text-white focus:outline-none focus:border-primary"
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

        <!-- 前置检查脚本 (JS，可选) -->
        <HostingPreScriptEditor
          v-model:enabled="form.preScriptEnabled"
          v-model:script="form.preScript"
          :taskId="form.id"
          :taskName="form.name"
          :workspaceUri="selectedWorkspaceUri === '__manual__' ? '' : form.workspaceUri"
          :workspacePath="form.workspacePath"
          :prompt="form.prompt"
        />

        <!-- 接收前置脚本返回结果派发给会话选项 -->
        <div
          v-if="form.preScriptEnabled"
          class="p-3 rounded-xl bg-primary/5 dark:bg-primary/10 border border-primary/20 flex items-start gap-2.5"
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

        <!-- 派发指令 Prompt -->
        <div>
          <div class="flex items-center justify-between mb-1.5">
            <label class="block text-[11.5px] font-bold text-outline dark:text-outline-variant">
              {{ t('hostingLabelPrompt') }}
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
            rows="4"
            :placeholder="t('hostingPlaceholderPrompt')"
            class="w-full px-3.5 py-2.5 bg-slate-50 dark:bg-[#141928] border border-outline-variant/40 rounded-xl text-[12.5px] text-on-surface dark:text-white focus:outline-none focus:border-primary leading-relaxed"
          ></textarea>
        </div>

        <!-- 启用状态 -->
        <div class="flex items-center gap-2.5 pt-1">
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

      <!-- Footer -->
      <div class="px-6 py-4 border-t border-outline-variant/30 flex justify-end gap-3 rounded-b-2xl bg-slate-50/50 dark:bg-white/5">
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
import { ref, watch } from 'vue';
import type { HostingTask, ModelOption, WorkspaceProject } from '../../types/hosting';
import i18n from '../../shared/i18n';
import state from '../../ui/dashboardState';
import HostingPreScriptEditor from '../hosting/HostingPreScriptEditor.vue';

const props = defineProps<{
  visible: boolean;
  task: HostingTask | null;
  workspaces: WorkspaceProject[];
  models: ModelOption[];
  loadingWorkspaces: boolean;
  saving: boolean;
}>();

const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'refresh-workspaces'): void;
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
  enableGoal: true,
  scheduleType: 'interval' as 'interval' | 'daily',
  dailyTime: '02:00',
  preScriptEnabled: false,
  preScript: '',
  preScriptInjectResult: false,
  enabled: true,
});

const intervalMinutes = ref(60);
const selectedWorkspaceUri = ref('');
const errorMsg = ref('');

watch(
  () => [props.visible, props.task] as const,
  ([vis, task]) => {
    if (!vis) return;
    errorMsg.value = '';
    if (task) {
      form.value = {
        id: task.id,
        name: task.name,
        workspaceUri: task.workspaceUri,
        workspacePath: task.workspacePath,
        prompt: task.prompt,
        modelId: task.modelId || '',
        enableGoal: task.enableGoal,
        scheduleType: task.scheduleType || 'interval',
        dailyTime: task.dailyTime || '02:00',
        preScriptEnabled: Boolean(task.preScriptEnabled),
        preScript: task.preScript || '',
        preScriptInjectResult: Boolean(task.preScriptInjectResult),
        enabled: task.enabled,
      };
      intervalMinutes.value = Math.max(1, Math.round((task.intervalSeconds || 3600) / 60));
      const matched = props.workspaces.find((w) => w.uri === task.workspaceUri || w.path === task.workspacePath);
      selectedWorkspaceUri.value = matched ? matched.uri : '__manual__';
    } else {
      const firstWs = props.workspaces[0];
      form.value = {
        id: 0,
        name: '',
        workspaceUri: firstWs ? firstWs.uri : '',
        workspacePath: firstWs ? firstWs.path : '',
        prompt: '请检查当前工作区工程中的所有待处理问题单、报错和未修复缺陷，制定完整修复计划并一次性全部修改并验证通过。',
        modelId: '',
        enableGoal: true,
        scheduleType: 'interval',
        dailyTime: '02:00',
        preScriptEnabled: false,
        preScript: '',
        preScriptInjectResult: false,
        enabled: true,
      };
      intervalMinutes.value = 60;
      selectedWorkspaceUri.value = firstWs ? firstWs.uri : '';
    }
  },
  { immediate: true }
);

function onSelectWorkspaceChange() {
  if (selectedWorkspaceUri.value === '__manual__') {
    form.value.workspaceUri = '';
    return;
  }
  const found = props.workspaces.find((w) => w.uri === selectedWorkspaceUri.value);
  if (found) {
    form.value.workspaceUri = found.uri;
    form.value.workspacePath = found.path;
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

  emit('save', {
    id: form.value.id,
    name: form.value.name.trim(),
    workspaceUri: selectedWorkspaceUri.value === '__manual__' ? '' : form.value.workspaceUri.trim(),
    workspacePath: form.value.workspacePath.trim(),
    prompt: form.value.prompt.trim(),
    modelId: form.value.modelId,
    enableGoal: form.value.enableGoal,
    scheduleType: form.value.scheduleType,
    intervalSeconds: Math.max(60, Math.round((intervalMinutes.value || 60) * 60)),
    dailyTime: form.value.dailyTime || '02:00',
    preScriptEnabled: form.value.preScriptEnabled,
    preScript: form.value.preScript,
    preScriptInjectResult: form.value.preScriptInjectResult,
    enabled: form.value.enabled,
  });
}
</script>
