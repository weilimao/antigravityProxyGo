<template>
  <div
    v-if="visible"
    class="fixed inset-0 bg-slate-950/75 flex items-center justify-center z-50 p-4"
    @click.self="$emit('close')"
  >
    <div class="bg-white dark:bg-[#1e2538] rounded-2xl border border-outline-variant/60 shadow-2xl w-[700px] max-w-[95vw] max-h-[88vh] flex flex-col">
      <!-- Header -->
      <div class="px-6 py-4 border-b border-outline-variant/30 flex justify-between items-center rounded-t-2xl bg-slate-50/50 dark:bg-white/5">
        <div class="flex items-center gap-2 min-w-0">
          <span class="material-symbols-outlined text-primary text-[20px]">smart_toy</span>
          <span class="text-sm font-bold text-on-surface dark:text-white truncate">
            {{ t('hostingMcpTitle') }}
          </span>
          <span
            v-if="mcpInfo"
            :class="mcpInfo.status.running
              ? 'bg-emerald-500/10 border-emerald-500/25 text-emerald-600 dark:text-emerald-400'
              : 'bg-slate-500/10 border-slate-500/25 text-slate-500 dark:text-slate-400'"
            class="px-2 py-0.5 rounded-full border text-[10.5px] font-semibold"
          >
            {{ mcpInfo.status.running ? `运行中 :${mcpInfo.status.port}` : '未运行' }}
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
      <div class="p-6 overflow-y-auto flex-grow space-y-4 text-[12.5px]">
        <p class="text-[12px] text-outline dark:text-slate-300 leading-relaxed">
          {{ t('hostingMcpDesc') }}
        </p>

        <div v-if="feedbackMsg" :class="feedbackIsError ? 'bg-red-500/10 border-red-500/30 text-red-600 dark:text-red-400' : 'bg-emerald-500/10 border-emerald-500/30 text-emerald-700 dark:text-emerald-300'" class="px-3.5 py-2.5 rounded-xl border text-[12px]">
          {{ feedbackMsg }}
        </div>

        <!-- 服务开关与端口配置 -->
        <div class="p-4 rounded-xl bg-slate-50 dark:bg-[#141928] border border-outline-variant/35 space-y-3">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <label class="flex items-center gap-2 cursor-pointer select-none">
              <input v-model="enabledForm" type="checkbox" class="w-4 h-4 accent-primary rounded cursor-pointer" />
              <span class="font-bold text-on-surface dark:text-white">启用本地 MCP 服务（仅监听 127.0.0.1）</span>
            </label>

            <div class="flex items-center gap-2">
              <span class="text-[11.5px] text-outline">监听端口:</span>
              <input
                v-model.number="portForm"
                type="number"
                min="1024"
                max="65535"
                class="w-24 px-2.5 py-1 bg-white dark:bg-[#1e2538] border border-outline-variant/40 rounded-lg text-[12px] font-mono text-on-surface dark:text-white focus:outline-none focus:border-primary"
              />
              <button
                type="button"
                @click="saveConfig"
                :disabled="saving"
                class="px-3 py-1 bg-primary text-white hover:bg-primary/90 rounded-lg text-[11.5px] font-bold cursor-pointer disabled:opacity-50"
              >
                {{ saving ? '保存中...' : '应用配置' }}
              </button>
            </div>
          </div>

          <div v-if="mcpInfo?.status?.error" class="text-[11.5px] text-red-500">
            启动异常: {{ mcpInfo.status.error }}
          </div>

          <div v-if="mcpInfo" class="grid grid-cols-1 sm:grid-cols-2 gap-2 text-[11px] font-mono pt-1">
            <div class="px-2.5 py-1.5 rounded-lg bg-white dark:bg-[#1e2538] border border-outline-variant/25 flex items-center justify-between gap-2">
              <span class="truncate text-outline dark:text-slate-300">HTTP: {{ mcpInfo.status.mcpUrl }}</span>
              <button type="button" @click="copyText(mcpInfo.status.mcpUrl, 'HTTP MCP 地址')" class="text-primary hover:underline shrink-0 cursor-pointer">复制</button>
            </div>
            <div class="px-2.5 py-1.5 rounded-lg bg-white dark:bg-[#1e2538] border border-outline-variant/25 flex items-center justify-between gap-2">
              <span class="truncate text-outline dark:text-slate-300">SSE: {{ mcpInfo.status.sseUrl }}</span>
              <button type="button" @click="copyText(mcpInfo.status.sseUrl, 'SSE 地址')" class="text-primary hover:underline shrink-0 cursor-pointer">复制</button>
            </div>
          </div>
        </div>

        <!-- 一键接入 Antigravity -->
        <div class="p-4 rounded-xl bg-primary/5 dark:bg-primary/10 border border-primary/25 flex flex-wrap items-center justify-between gap-3">
          <div class="space-y-0.5 min-w-0">
            <div class="font-bold text-primary dark:text-primary-fixed-dim flex items-center gap-1.5">
              <span class="material-symbols-outlined text-[16px]">bolt</span>
              <span>Antigravity IDE 一键接入</span>
              <span v-if="mcpInfo?.antigravityInstalled" class="px-1.5 py-0.5 text-[10px] rounded bg-emerald-500/15 text-emerald-600 dark:text-emerald-400 border border-emerald-500/25">
                已配置
              </span>
            </div>
            <div class="text-[11px] font-mono text-outline dark:text-slate-300 truncate max-w-[420px]" :title="mcpInfo?.antigravityConfigPath">
              目标文件: {{ mcpInfo?.antigravityConfigPath || '~/.gemini/config/mcp_config.json' }}
            </div>
            <div
              v-if="mcpInfo?.antigravityConfigPaths && mcpInfo.antigravityConfigPaths.length > 1"
              class="text-[10.5px] font-mono text-outline/80 dark:text-slate-400 truncate max-w-[420px]"
              :title="mcpInfo.antigravityConfigPaths.slice(1).join('\n')"
            >
              同步兼容: {{ mcpInfo.antigravityConfigPaths.slice(1).join(', ') }}
            </div>
          </div>

          <div class="flex items-center gap-2">
            <button
              v-if="mcpInfo?.antigravityInstalled"
              type="button"
              @click="removeAntigravity"
              :disabled="installing"
              class="px-3 py-1.5 rounded-lg border border-red-500/30 text-red-500 hover:bg-red-500/10 text-[11.5px] font-semibold cursor-pointer disabled:opacity-50"
            >
              移除接入
            </button>
            <button
              type="button"
              @click="installAntigravity"
              :disabled="installing || !mcpInfo?.status?.running"
              class="px-3.5 py-1.5 rounded-lg bg-primary text-white hover:bg-primary/90 text-[11.5px] font-bold cursor-pointer disabled:opacity-50"
            >
              {{ mcpInfo?.antigravityInstalled ? '重新写入配置' : '一键写入 Antigravity 配置' }}
            </button>
          </div>
        </div>

        <!-- 客户端配置 JSON 片段 -->
        <div class="space-y-2">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div class="flex gap-1 bg-slate-200/70 dark:bg-white/5 p-1 rounded-lg text-[11px]">
              <button
                v-for="tab in clientTabs"
                :key="tab.id"
                type="button"
                @click="activeClientTab = tab.id"
                :class="activeClientTab === tab.id ? 'bg-white dark:bg-[#1a1f30] text-primary shadow-sm font-bold' : 'text-outline hover:text-on-surface dark:hover:text-white'"
                class="px-2.5 py-1 rounded-md cursor-pointer"
              >
                {{ tab.label }}
              </button>
            </div>
            <button
              type="button"
              @click="copyText(currentSnippet, 'MCP 配置 JSON')"
              class="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg bg-slate-100 dark:bg-white/10 hover:bg-slate-200 dark:hover:bg-white/15 text-[11px] font-semibold cursor-pointer"
            >
              <span class="material-symbols-outlined text-[14px]">content_copy</span>
              <span>复制配置 JSON</span>
            </button>
          </div>
          <pre class="p-3.5 rounded-xl bg-slate-900 dark:bg-[#0f1422] border border-outline-variant/40 text-slate-100 font-mono text-[11.5px] overflow-x-auto leading-relaxed">{{ currentSnippet }}</pre>
        </div>

        <!-- 对话示例提示词 -->
        <div class="p-3.5 rounded-xl bg-slate-50 dark:bg-white/5 border border-outline-variant/30 space-y-1.5">
          <div class="flex items-center justify-between">
            <span class="text-[11.5px] font-bold text-on-surface dark:text-white">对 AI 直接这样说（示例提示词）</span>
            <button type="button" @click="copyText(samplePrompt, '示例提示词')" class="text-[11px] text-primary hover:underline cursor-pointer">复制</button>
          </div>
          <div class="text-[11.5px] text-outline dark:text-slate-300 font-mono leading-relaxed select-all">
            {{ samplePrompt }}
          </div>
        </div>
      </div>

      <!-- Footer -->
      <div class="px-6 py-3.5 border-t border-outline-variant/30 flex justify-end items-center rounded-b-2xl bg-slate-50/50 dark:bg-white/5">
        <button
          type="button"
          @click="$emit('close')"
          class="px-4 py-1.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/50 rounded-lg text-[12px] font-medium text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-white/10 cursor-pointer"
        >
          关闭
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import i18n from '../../shared/i18n';
import { ipcRenderer } from '../../shared/ipc';
import type { HostingMCPStatusInfo } from '../../types/hosting';
import state from '../../ui/dashboardState';

const props = defineProps<{
  visible: boolean;
  mcpInfo: HostingMCPStatusInfo | null;
}>();

const emit = defineEmits<{
  (e: 'close'): void;
  (e: 'updated', info: HostingMCPStatusInfo): void;
}>();

const t = (key: string) => {
  const dict = i18n[state.currentLanguage || 'zh'] || i18n.zh;
  return dict[key] || key;
};

const enabledForm = ref(true);
const portForm = ref(18766);
const saving = ref(false);
const installing = ref(false);
const feedbackMsg = ref('');
const feedbackIsError = ref(false);
const activeClientTab = ref<'antigravity' | 'claude' | 'sse' | 'stdio'>('antigravity');

const clientTabs = [
  { id: 'antigravity', label: 'Antigravity' },
  { id: 'claude', label: 'Claude Code / Cursor' },
  { id: 'sse', label: 'SSE 兼容' },
  { id: 'stdio', label: 'Stdio (--mcp)' },
] as const;

const samplePrompt =
  '请连接 antigravity-hosting MCP，查看我的悠闲托管任务列表，帮指定任务编写一个 JS 前置检查脚本，用 hosting_test_prescript 试运行通过后写入并启用。';

watch(
  () => [props.visible, props.mcpInfo] as const,
  ([vis, info]) => {
    if (vis && info) {
      enabledForm.value = info.enabled;
      portForm.value = info.port || 18766;
      feedbackMsg.value = '';
      feedbackIsError.value = false;
    }
  },
  { immediate: true },
);

const currentSnippet = computed(() => {
  const mcpUrl = props.mcpInfo?.status?.mcpUrl || `http://127.0.0.1:${portForm.value || 18766}/mcp`;
  const sseUrl = props.mcpInfo?.status?.sseUrl || `http://127.0.0.1:${portForm.value || 18766}/sse`;
  const exePath = props.mcpInfo?.exePath || 'antigravity-proxy.exe';

  switch (activeClientTab.value) {
    case 'antigravity':
      return JSON.stringify({ mcpServers: { 'antigravity-hosting': { serverUrl: mcpUrl } } }, null, 2);
    case 'claude':
      return JSON.stringify({ mcpServers: { 'antigravity-hosting': { type: 'http', url: mcpUrl } } }, null, 2);
    case 'sse':
      return JSON.stringify({ mcpServers: { 'antigravity-hosting': { url: sseUrl } } }, null, 2);
    case 'stdio':
      return JSON.stringify({ mcpServers: { 'antigravity-hosting': { command: exePath, args: ['--mcp'] } } }, null, 2);
  }
});

async function saveConfig() {
  saving.value = true;
  feedbackMsg.value = '';
  try {
    const res = await ipcRenderer.invoke('hosting:mcp:save-config', {
      enabled: enabledForm.value,
      port: Number(portForm.value) || 18766,
    });
    if (!res?.success) {
      feedbackIsError.value = true;
      feedbackMsg.value = res?.error || '保存 MCP 配置失败';
      return;
    }
    if (res.mcp) emit('updated', res.mcp);
    feedbackIsError.value = false;
    feedbackMsg.value = 'MCP 服务配置已生效';
  } finally {
    saving.value = false;
  }
}

async function installAntigravity() {
  installing.value = true;
  feedbackMsg.value = '';
  try {
    const res = await ipcRenderer.invoke('hosting:mcp:install-antigravity');
    if (!res?.success) {
      feedbackIsError.value = true;
      feedbackMsg.value = res?.error || '写入 Antigravity MCP 配置失败';
      return;
    }
    if (res.mcp) emit('updated', res.mcp);
    feedbackIsError.value = false;
    const writtenList: string[] = Array.isArray(res.writtenPaths) && res.writtenPaths.length > 0
      ? res.writtenPaths
      : [res.mcp?.antigravityConfigPath || '~/.gemini/config/mcp_config.json'];
    feedbackMsg.value = `已写入 ${writtenList.join('、')}（原配置已自动 .bak 备份），在 Antigravity 刷新 MCP 后即可使用`;
  } finally {
    installing.value = false;
  }
}

async function removeAntigravity() {
  installing.value = true;
  feedbackMsg.value = '';
  try {
    const res = await ipcRenderer.invoke('hosting:mcp:remove-antigravity');
    if (!res?.success) {
      feedbackIsError.value = true;
      feedbackMsg.value = res?.error || '移除配置失败';
      return;
    }
    if (res.mcp) emit('updated', res.mcp);
    feedbackIsError.value = false;
    feedbackMsg.value = '已从 Antigravity MCP 配置中移除 antigravity-hosting';
  } finally {
    installing.value = false;
  }
}

async function copyText(text: string, label: string) {
  try {
    await navigator.clipboard.writeText(text);
    feedbackIsError.value = false;
    feedbackMsg.value = `已复制${label}到剪切板`;
  } catch {
    feedbackIsError.value = true;
    feedbackMsg.value = '复制失败，请手动选中复制';
  }
}
</script>
