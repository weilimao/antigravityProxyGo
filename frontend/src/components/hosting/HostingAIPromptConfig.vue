<template>
  <div class="shrink-0 mb-2.5 p-3 rounded-xl bg-primary/5 dark:bg-primary/10 border border-primary/20 space-y-2.5">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2 min-w-0">
        <input
          id="hostingAIPromptEnabled"
          :checked="enabled"
          @change="onToggleEnabled"
          type="checkbox"
          class="w-4 h-4 accent-primary rounded cursor-pointer shrink-0"
        />
        <label
          for="hostingAIPromptEnabled"
          class="text-[11.5px] font-bold text-primary dark:text-primary-fixed-dim cursor-pointer select-none flex items-center gap-1.5"
        >
          <span class="material-symbols-outlined text-[15px]">auto_awesome</span>
          <span>{{ t('hostingAIPromptToggle') }}</span>
        </label>
      </div>

      <button
        v-if="enabled"
        type="button"
        @click="handlePreview"
        :disabled="previewing || !model.trim()"
        class="inline-flex items-center gap-1 px-2.5 py-0.5 rounded-md bg-primary text-white hover:bg-primary/90 text-[11px] font-semibold transition-colors cursor-pointer disabled:opacity-50"
      >
        <span class="material-symbols-outlined text-[13px]" :class="{ 'animate-spin': previewing }">
          {{ previewing ? 'sync' : 'play_arrow' }}
        </span>
        <span>{{ previewing ? t('hostingAIPromptPreviewing') : t('hostingAIPromptPreviewBtn') }}</span>
      </button>
    </div>

    <div class="text-[10.5px] text-outline dark:text-slate-300 leading-relaxed">
      {{ t('hostingAIPromptHint') }}
    </div>

    <div v-if="enabled" class="space-y-2.5 pt-1 border-t border-primary/15">
      <div class="grid grid-cols-1 sm:grid-cols-[minmax(0,1fr)_185px] gap-2.5">
        <div class="min-w-0">
          <label class="block text-[11px] font-bold text-outline dark:text-outline-variant mb-1">
            {{ t('hostingAIPromptModelLabel') }} <span class="text-red-500">*</span>
          </label>
          <ModelSearchSelect
            :model-value="model"
            :options="relayModelOptions"
            :allow-custom="true"
            :refresh-on-open="true"
            :placeholder="t('hostingAIPromptModelPlaceholder')"
            @update:model-value="$emit('update:model', $event)"
            @refresh="fetchRelayModelOptions"
            class="w-full"
          />
        </div>

        <div>
          <label class="block text-[11px] font-bold text-outline dark:text-outline-variant mb-1">
            {{ t('hostingAIPromptFallbackLabel') }}
          </label>
          <select
            :value="fallback"
            @change="$emit('update:fallback', ($event.target as HTMLSelectElement).value as HostingAIPromptFallback)"
            class="w-full px-2.5 py-1.5 bg-white dark:bg-[#141928] border border-outline-variant/50 rounded-md text-[12px] text-on-surface dark:text-white focus:outline-none focus:border-primary cursor-pointer"
          >
            <option value="fallback">{{ t('hostingAIPromptFallbackUseBase') }}</option>
            <option value="skip">{{ t('hostingAIPromptFallbackSkip') }}</option>
          </select>
        </div>
      </div>

      <label
        v-if="hasPreScriptSample"
        class="inline-flex items-center gap-1.5 text-[11px] text-on-surface dark:text-slate-300 cursor-pointer select-none"
      >
        <input
          v-model="includePreScriptSample"
          type="checkbox"
          class="w-3.5 h-3.5 accent-primary rounded cursor-pointer"
        />
        <span>{{ t('hostingAIPromptIncludeSample') }}</span>
      </label>

      <div
        v-if="previewError"
        class="px-3 py-2 rounded-lg bg-red-500/10 border border-red-500/30 text-red-600 dark:text-red-400 text-[11.5px] flex items-start gap-1.5"
      >
        <span class="material-symbols-outlined text-[14px] mt-0.5 shrink-0">error</span>
        <span class="break-all">{{ previewError }}</span>
      </div>

      <div
        v-if="previewResult"
        class="px-3 py-2 rounded-lg bg-white dark:bg-[#141928] border border-emerald-500/30 space-y-1.5"
      >
        <div class="flex flex-wrap items-center justify-between gap-2 text-[10.5px]">
          <span class="font-bold text-emerald-600 dark:text-emerald-400 font-mono">
            {{ previewResult.model }} · {{ previewResult.durationMs }} ms
          </span>
          <button
            type="button"
            @click="applyPreview"
            class="px-2 py-0.5 rounded bg-emerald-500/10 hover:bg-emerald-500/20 text-emerald-700 dark:text-emerald-300 border border-emerald-500/25 font-semibold cursor-pointer"
          >
            {{ t('hostingAIPromptApplyBtn') }}
          </button>
        </div>
        <div class="text-[11.5px] text-on-surface dark:text-slate-200 whitespace-pre-wrap break-words max-h-36 overflow-y-auto leading-relaxed font-mono">{{ previewResult.prompt }}</div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import i18n from '../../shared/i18n';
import { ipcRenderer } from '../../shared/ipc';
import type { AIPromptPreviewResult, HostingAIPromptFallback, PreScriptTestResult, SlashCommandRef } from '../../types/hosting';
import state from '../../ui/dashboardState';
import ModelSearchSelect from '../settings/agent-config/ModelSearchSelect.vue';

const props = defineProps<{
  enabled: boolean;
  model: string;
  fallback: HostingAIPromptFallback;
  taskName: string;
  workspaceUri: string;
  workspacePath: string;
  enableGoal: boolean;
  slashCommand?: string;
  slashCommandType?: string;
  slashCommandPlugin?: string;
  slashCommands?: SlashCommandRef[];
  prompt: string;
  preScriptEnabled: boolean;
  preScriptInjectResult: boolean;
  preScriptTestResult: PreScriptTestResult | null;
}>();

const emit = defineEmits<{
  (e: 'update:enabled', val: boolean): void;
  (e: 'update:model', val: string): void;
  (e: 'update:fallback', val: HostingAIPromptFallback): void;
  (e: 'apply-preview', text: string): void;
}>();

const t = (key: string) => {
  const dict = i18n[state.currentLanguage || 'zh'] || i18n.zh;
  return dict[key] || key;
};

const relayModelOptions = ref<string[]>([]);
const includePreScriptSample = ref(true);
const previewing = ref(false);
const previewError = ref('');
const previewResult = ref<AIPromptPreviewResult | null>(null);

const hasPreScriptSample = computed(() =>
  Boolean(
    props.preScriptEnabled &&
    props.preScriptInjectResult &&
    props.preScriptTestResult &&
    !props.preScriptTestResult.error &&
    (props.preScriptTestResult.outputText || props.preScriptTestResult.reason)
  )
);

async function fetchRelayModelOptions() {
  try {
    const mappings = await ipcRenderer.invoke('relay:get-model-mapping');
    if (!Array.isArray(mappings)) {
      relayModelOptions.value = [];
      return;
    }
    const seen = new Set<string>();
    const options: string[] = [];
    for (const item of mappings) {
      const name = typeof item?.clientModel === 'string' ? item.clientModel.trim() : '';
      if (name && !seen.has(name)) {
        seen.add(name);
        options.push(name);
      }
    }
    relayModelOptions.value = options;
  } catch {
    relayModelOptions.value = [];
  }
}

watch(
  () => props.enabled,
  (isOn) => {
    if (isOn && relayModelOptions.value.length === 0) {
      void fetchRelayModelOptions();
    }
    if (!isOn) {
      previewError.value = '';
      previewResult.value = null;
    }
  },
  { immediate: true }
);

function onToggleEnabled(event: Event) {
  const checked = (event.target as HTMLInputElement).checked;
  emit('update:enabled', checked);
  if (checked) {
    void fetchRelayModelOptions();
  }
}

async function handlePreview() {
  if (!props.model.trim()) {
    previewError.value = '请先选择推理模型';
    return;
  }
  previewing.value = true;
  previewError.value = '';
  previewResult.value = null;
  try {
    const useSample = includePreScriptSample.value && hasPreScriptSample.value;
    const res = await ipcRenderer.invoke('hosting:prompt:preview', {
      model: props.model.trim(),
      taskName: props.taskName,
      workspaceUri: props.workspaceUri,
      workspacePath: props.workspacePath,
      enableGoal: props.enableGoal,
      slashCommand: props.slashCommand || '',
      slashCommandType: props.slashCommandType || '',
      slashCommandPlugin: props.slashCommandPlugin || '',
      ...(Array.isArray(props.slashCommands) ? { slashCommands: props.slashCommands } : {}),
      prompt: props.prompt,
      preScriptEnabled: props.preScriptEnabled,
      preScriptInjectResult: props.preScriptInjectResult,
      preScriptReason: useSample ? (props.preScriptTestResult?.reason || '') : '',
      preScriptOutput: useSample ? (props.preScriptTestResult?.outputText || '') : '',
    });
    if (res?.success && res.result) {
      previewResult.value = res.result as AIPromptPreviewResult;
    } else {
      previewError.value = res?.error || '试生成预览失败';
    }
  } catch (err: any) {
    previewError.value = err?.message || '试生成预览异常';
  } finally {
    previewing.value = false;
  }
}

function applyPreview() {
  if (!previewResult.value?.prompt) return;
  emit('apply-preview', previewResult.value.prompt);
}
</script>
