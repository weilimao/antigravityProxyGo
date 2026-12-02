<template>
  <BaseModal
    id="idleCompactModal"
    @close="closeIdleCompactModal"
    containerId="idleCompactModalContainer"
    closeBtnId="btnIdleCompactModalClose"
    title="超时自动压缩配置"
    titleI18n="idleCompactModalTitle"
    icon="compress"
    maxWidth="w-[540px] max-w-[95vw]"
    maxHeight="max-h-[85vh]"
    bodyClass="px-6 py-5 overflow-y-auto flex flex-col gap-4"
  >
    <!-- 启用开关 -->
    <div class="flex items-center justify-between gap-3 bg-slate-50/50 dark:bg-white/5 border border-outline-variant/30 rounded-lg px-3 py-2.5">
      <div>
        <div class="text-[13px] font-bold text-on-surface dark:text-white" data-i18n="idleCompactEnabledLabel">启用会话不活跃超时自动压缩</div>
        <div class="text-[11px] text-outline mt-0.5" data-i18n="idleCompactEnabledTip">默认关闭。开启后，当同一会话上下文达到门槛且超过不活跃时间再继续对话时，先用摘要模型压缩历史再转发主请求，减少云端缓存失效后的 0 命中额度消耗。</div>
      </div>
      <label class="relative inline-flex items-center cursor-pointer shrink-0">
        <input type="checkbox" id="idleCompactEnabledInput" class="sr-only peer" v-model="enabled" />
        <span class="text-[11px] font-medium text-outline mr-2 peer-checked:text-primary dark:peer-checked:text-primary-fixed-dim">{{ enabled ? '已启用' : '已停用' }}</span>
        <span class="relative inline-block w-7 h-3.5 bg-slate-300 dark:bg-white/10 rounded-full peer-checked:bg-primary transition-colors peer-checked:after:translate-x-3 after:content-[''] after:absolute after:top-0.5 after:left-0.5 after:w-3 after:h-3 after:bg-white dark:after:bg-slate-200 after:rounded-full after:shadow-sm after:transition-transform"></span>
      </label>
    </div>

    <!-- 触发上下文门槛 -->
    <div class="flex flex-col gap-1.5">
      <label class="text-[12px] font-medium text-on-surface dark:text-white flex items-center justify-between">
        <span data-i18n="idleCompactMinContextLabel">📏 触发上下文门槛 (Tokens)</span>
        <span class="text-[11px] text-outline font-normal">仅高于此值才进入时间阈值判断</span>
      </label>
      <div class="flex items-center gap-2 flex-wrap">
        <input type="number" id="idleCompactMinContextInput" min="1000" max="2000000" step="1000"
          v-model.number="minContextTokens"
          class="w-36 px-3 py-2 bg-white dark:bg-[#151b2b] border border-outline-variant/40 rounded-lg text-[13px] text-on-surface dark:text-white focus:outline-none focus:border-primary transition-all text-center font-mono" />
        <div class="flex items-center gap-1.5">
          <button type="button" v-for="preset in tokenPresets" :key="preset.value"
            @click="minContextTokens = preset.value"
            :class="minContextTokens === preset.value ? 'bg-primary/15 text-primary border-primary/40' : 'bg-slate-100 dark:bg-white/5 text-outline border-outline-variant/30 hover:border-primary/30'"
            class="px-2 py-1 text-[11px] font-medium rounded-md border cursor-pointer transition-colors">
            {{ preset.label }}
          </button>
        </div>
      </div>
      <div class="text-[11px] text-outline mt-0.5" data-i18n="idleCompactMinContextTip">短对话无需压缩（默认 40,000 Tokens，范围 1,000 ~ 2,000,000）。</div>
    </div>

    <!-- 不活跃时间阈值 -->
    <div class="flex flex-col gap-1.5">
      <label class="text-[12px] font-medium text-on-surface dark:text-white flex items-center justify-between">
        <span data-i18n="idleCompactThresholdSecsLabel">⏱️ 不活跃时间阈值 (秒)</span>
        <span class="text-[11px] text-outline font-normal">建议略长于云端缓存 TTL（约 5 分钟）</span>
      </label>
      <div class="flex items-center gap-2 flex-wrap">
        <input type="number" id="idleCompactThresholdSecsInput" min="30" max="86400" step="30"
          v-model.number="idleThresholdSecs"
          class="w-36 px-3 py-2 bg-white dark:bg-[#151b2b] border border-outline-variant/40 rounded-lg text-[13px] text-on-surface dark:text-white focus:outline-none focus:border-primary transition-all text-center font-mono" />
        <div class="flex items-center gap-1.5">
          <button type="button" v-for="preset in timePresets" :key="preset.value"
            @click="idleThresholdSecs = preset.value"
            :class="idleThresholdSecs === preset.value ? 'bg-primary/15 text-primary border-primary/40' : 'bg-slate-100 dark:bg-white/5 text-outline border-outline-variant/30 hover:border-primary/30'"
            class="px-2 py-1 text-[11px] font-medium rounded-md border cursor-pointer transition-colors">
            {{ preset.label }}
          </button>
        </div>
      </div>
      <div class="text-[11px] text-outline mt-0.5" data-i18n="idleCompactThresholdSecsTip">同一主会话距离上次对话超过该时长（默认 300 秒 = 5 分钟，范围 30 ~ 86400 秒）后再次发消息时触发。</div>
    </div>

    <!-- 摘要模型 (按当前号池动态获取) -->
    <div class="flex flex-col gap-1.5">
      <div class="flex items-center justify-between gap-2">
        <label class="text-[12px] font-medium text-on-surface dark:text-white" data-i18n="idleCompactSummaryModelLabel">🧠 摘要模型 (按号池实时获取 · 对齐官方 7 章节模板)</label>
        <button
          type="button"
          id="btnIdleCompactRefreshModels"
          @click="refreshIdleCompactPoolModels"
          :disabled="modelsLoading"
          class="inline-flex items-center gap-1 px-2 py-0.5 text-[11px] font-medium rounded border border-outline-variant/40 bg-slate-100 dark:bg-white/5 text-on-surface dark:text-slate-200 hover:border-primary/50 hover:text-primary transition-colors cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed shrink-0"
          title="从当前号池实时刷新可用模型列表"
        >
          <span class="material-symbols-outlined text-[13px]" :class="modelsLoading ? 'animate-spin' : ''">sync</span>
          <span data-i18n="idleCompactRefreshModelsBtn">{{ modelsLoading ? '刷新中...' : '刷新号池模型' }}</span>
        </button>
      </div>
      <select id="idleCompactSummaryModelSelect"
        v-model="summaryModelChoice"
        class="w-full px-3 py-2 bg-white dark:bg-[#151b2b] border border-outline-variant/40 rounded-lg text-[13px] text-on-surface dark:text-white focus:outline-none focus:border-primary transition-all cursor-pointer">
        <option value="follow-main" data-i18n="idleCompactFollowMainOption">跟随当前对话主模型（官方默认 · 兼容全部号池）</option>
        <optgroup v-if="poolModelGroups.gemini.length" label="号池 Gemini 模型">
          <option v-for="m in poolModelGroups.gemini" :key="'g-' + m.id" :value="m.id">
            {{ m.id }}{{ m.totalProbed ? ` (${m.supportedCount}/${m.totalProbed})` : '' }}
          </option>
        </optgroup>
        <optgroup v-if="poolModelGroups.claude.length" label="号池 Claude 模型">
          <option v-for="m in poolModelGroups.claude" :key="'c-' + m.id" :value="m.id">
            {{ m.id }}{{ m.totalProbed ? ` (${m.supportedCount}/${m.totalProbed})` : '' }}
          </option>
        </optgroup>
        <optgroup v-if="poolModelGroups.others.length" label="号池其他模型">
          <option v-for="m in poolModelGroups.others" :key="'o-' + m.id" :value="m.id">
            {{ m.id }}{{ m.totalProbed ? ` (${m.supportedCount}/${m.totalProbed})` : '' }}
          </option>
        </optgroup>
        <option value="custom">自定义模型 ID...</option>
      </select>
      <div v-if="modelsStatus"
        :class="modelsStatusTone === 'success' ? 'text-emerald-600 dark:text-emerald-400' : modelsStatusTone === 'warn' ? 'text-amber-500 dark:text-amber-400' : 'text-outline'"
        class="text-[10.5px] leading-snug">
        {{ modelsStatus }}
      </div>
      <input v-if="summaryModelChoice === 'custom'" type="text" id="idleCompactCustomModelInput"
        v-model="customSummaryModel"
        placeholder="输入自定义摘要模型 ID，留空则跟随当前对话主模型"
        class="w-full px-3 py-2 bg-white dark:bg-[#151b2b] border border-outline-variant/40 rounded-lg text-[13px] text-on-surface dark:text-white focus:outline-none focus:border-primary transition-all font-mono" />
      <div class="text-[11px] text-outline mt-0.5" data-i18n="idleCompactSummaryModelTip">摘要请求已对齐官方流式检查点与单账号指纹隔离；若指定模型在当前号池无可用账号，将自动回退当前对话主模型，失败时安全降级透传。</div>
    </div>

    <!-- 保留最近轮次 -->
    <div class="flex flex-col gap-1.5">
      <label class="text-[12px] font-medium text-on-surface dark:text-white" data-i18n="idleCompactKeepTurnsLabel">🔒 保留最近完整轮次</label>
      <div class="flex items-center gap-2">
        <input type="number" id="idleCompactKeepTurnsInput" min="1" max="10"
          v-model.number="keepRecentTurns"
          class="w-32 px-3 py-2 bg-white dark:bg-[#151b2b] border border-outline-variant/40 rounded-lg text-[13px] text-on-surface dark:text-white focus:outline-none focus:border-primary transition-all text-center font-mono" />
        <span class="text-[12px] text-outline">轮 (范围 1~10，默认 2 轮)</span>
      </div>
      <div class="text-[11px] text-outline mt-0.5" data-i18n="idleCompactKeepTurnsTip">最近 N 轮完整对话（含工具调用/结果配对与思维链签名）绝不压缩，确保当前工作面零失真。</div>
    </div>

    <template #footer>
      <button class="px-4 py-2 text-[13px] font-medium text-on-surface dark:text-white hover:bg-slate-100 dark:hover:bg-white/5 rounded-lg transition-colors border border-outline-variant/30 cursor-pointer" id="btnIdleCompactModalCancel">取消</button>
      <button class="px-4 py-2 text-[13px] font-bold text-white bg-primary hover:bg-primary/90 rounded-lg transition-colors shadow-sm cursor-pointer" id="btnIdleCompactModalSave">保存配置</button>
    </template>
  </BaseModal>
</template>

<script setup lang="ts">
import BaseModal from './BaseModal.vue';
import {
  closeIdleCompactModal,
  refreshIdleCompactPoolModels,
  idleCompactEnabled,
  idleCompactThresholdSecs,
  idleCompactMinContextTokens,
  idleCompactSummaryModelChoice,
  idleCompactCustomSummaryModel,
  idleCompactKeepRecentTurns,
  idleCompactPoolModelGroups,
  idleCompactModelsLoading,
  idleCompactModelsStatus,
  idleCompactModelsStatusTone,
} from '../../ui/idleCompactModal';

const enabled = idleCompactEnabled;
const idleThresholdSecs = idleCompactThresholdSecs;
const minContextTokens = idleCompactMinContextTokens;
const summaryModelChoice = idleCompactSummaryModelChoice;
const customSummaryModel = idleCompactCustomSummaryModel;
const keepRecentTurns = idleCompactKeepRecentTurns;
const poolModelGroups = idleCompactPoolModelGroups;
const modelsLoading = idleCompactModelsLoading;
const modelsStatus = idleCompactModelsStatus;
const modelsStatusTone = idleCompactModelsStatusTone;

const tokenPresets = [
  { label: '20K', value: 20000 },
  { label: '40K', value: 40000 },
  { label: '80K', value: 80000 },
  { label: '120K', value: 120000 },
];

const timePresets = [
  { label: '3m', value: 180 },
  { label: '5m', value: 300 },
  { label: '10m', value: 600 },
  { label: '30m', value: 1800 },
];
</script>
