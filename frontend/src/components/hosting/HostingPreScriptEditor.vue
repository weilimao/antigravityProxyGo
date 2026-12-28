<template>
  <div :class="[noTopBorder ? '' : 'border-t border-outline-variant/20 pt-4', fillHeight && enabled ? 'flex flex-col flex-1' : '']">
    <div class="shrink-0 flex flex-wrap items-center justify-between gap-2 mb-2">
      <div class="flex items-center gap-2">
        <input
          id="hostingPreScriptEnabled"
          :checked="enabled"
          @change="onToggleEnabled"
          type="checkbox"
          class="w-4 h-4 accent-primary rounded cursor-pointer"
        />
        <label
          for="hostingPreScriptEnabled"
          class="text-[11.5px] font-bold text-on-surface dark:text-slate-200 cursor-pointer select-none flex items-center gap-1.5"
        >
          <span class="material-symbols-outlined text-[15px] text-primary">code</span>
          <span>{{ t('hostingLabelPreScript') }}</span>
        </label>
      </div>

      <div v-if="enabled" class="flex items-center gap-2 text-[11px]">
        <button
          type="button"
          @click="applyTemplate('http')"
          class="text-primary dark:text-primary-fixed-dim hover:underline font-medium cursor-pointer"
        >
          {{ t('hostingPreScriptTemplateHttp') }}
        </button>
        <span class="text-outline/30">|</span>
        <button
          type="button"
          @click="applyTemplate('git')"
          class="text-outline hover:text-primary hover:underline font-medium cursor-pointer"
        >
          {{ t('hostingPreScriptTemplateGit') }}
        </button>
        <span class="text-outline/30">|</span>
        <button
          type="button"
          @click="previewVisible = true"
          class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-slate-200/70 dark:bg-white/10 hover:bg-slate-300/70 dark:hover:bg-white/15 text-on-surface dark:text-slate-200 border border-outline-variant/40 font-semibold transition-colors cursor-pointer"
        >
          <span class="material-symbols-outlined text-[13px]">visibility</span>
          <span>{{ t('hostingPreScriptPreview') }}</span>
        </button>
        <button
          type="button"
          @click="handleTestRun"
          :disabled="testing"
          class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md bg-primary/10 hover:bg-primary/20 text-primary dark:text-primary-fixed-dim border border-primary/25 font-semibold transition-colors cursor-pointer disabled:opacity-50"
        >
          <span class="material-symbols-outlined text-[13px]" :class="{ 'animate-spin': testing }">
            {{ testing ? 'sync' : 'play_arrow' }}
          </span>
          <span>{{ testing ? t('hostingPreScriptTesting') : t('hostingPreScriptTest') }}</span>
        </button>
      </div>
    </div>

    <div class="shrink-0 text-[11px] text-outline dark:text-slate-400 mb-2">
      {{ t('hostingPreScriptHint') }}
      <span class="text-primary dark:text-primary-fixed-dim">（也可通过「AI MCP 接入」让 AI 自动编写、试运行并写入此脚本）</span>
    </div>

    <div v-if="enabled" :class="fillHeight ? 'flex-1 flex flex-col gap-2' : 'space-y-2'">
      <textarea
        :value="script"
        @input="$emit('update:script', ($event.target as HTMLTextAreaElement).value)"
        @keydown.tab.prevent="onTabIndent"
        rows="7"
        spellcheck="false"
        placeholder="// 返回 true 才派发任务，返回 false 则跳过本轮&#10;const res = http.get('http://127.0.0.1:8080/api/bugs?projectId=20&status=new');&#10;const data = res.json();&#10;console.log('待处理数量:', data.total);&#10;return res.ok && data.total > 0;"
        :class="[
          fillHeight ? 'flex-1 min-h-[220px] resize-y' : 'min-h-[160px] resize-y',
          'w-full px-3.5 py-2.5 bg-slate-900 dark:bg-[#0f1422] border border-outline-variant/40 rounded-xl text-[12px] font-mono text-slate-100 focus:outline-none focus:border-primary leading-relaxed'
        ]"
      ></textarea>

      <div class="shrink-0 px-3 py-2 rounded-lg bg-slate-50 dark:bg-white/5 border border-outline-variant/30 text-[10.5px] text-outline dark:text-slate-400 font-mono leading-relaxed">
        可用对象: <span class="text-on-surface dark:text-slate-200">ctx</span> (taskId, taskName, workspacePath, triggerSource) ·
        <span class="text-on-surface dark:text-slate-200">http.get/post/request</span> ·
        <span class="text-on-surface dark:text-slate-200">fs.exists/readText</span> ·
        <span class="text-on-surface dark:text-slate-200">exec(cmd, args)</span> ·
        <span class="text-on-surface dark:text-slate-200">console.log(...)</span> ·
        返回 <span class="text-emerald-600 dark:text-emerald-400">true/false</span> 或 <span class="text-primary">{ proceed: boolean, reason?: string, data?: any }</span>
      </div>

      <!-- 试运行结果预览 -->
      <div
        v-if="testResult"
        :class="testResult.error
          ? 'bg-red-500/10 border-red-500/30 text-red-600 dark:text-red-400'
          : (testResult.proceed
            ? 'bg-emerald-500/10 border-emerald-500/30 text-emerald-700 dark:text-emerald-300'
            : 'bg-amber-500/10 border-amber-500/30 text-amber-700 dark:text-amber-300')"
        class="shrink-0 px-3.5 py-2.5 rounded-xl border text-[11.5px] space-y-1.5"
      >
        <div class="flex items-center justify-between gap-2 font-bold">
          <span>
            <template v-if="testResult.error">❌ 执行异常: {{ testResult.error }}</template>
            <template v-else-if="testResult.proceed">✅ 返回 true（满足条件，将派发给 Antigravity）</template>
            <template v-else>⏭️ 返回 false（未满足条件，本轮将跳过）</template>
          </span>
          <span class="font-mono text-[10.5px] opacity-80">{{ testResult.durationMs }} ms</span>
        </div>
        <div v-if="testResult.reason && !testResult.error" class="text-[11px] opacity-90">
          原因说明: {{ testResult.reason }}
        </div>
        <div
          v-if="testResult.outputText && !testResult.error"
          class="mt-1 space-y-1"
        >
          <div class="text-[10.5px] font-semibold opacity-85">
            脚本返回内容预览（勾选下方「接收脚本结果」后将带入会话指令）：
          </div>
          <div class="p-2 rounded-lg bg-black/5 dark:bg-black/30 font-mono text-[11px] whitespace-pre-wrap break-all max-h-32 overflow-y-auto">{{ testResult.outputText }}</div>
        </div>
        <div
          v-if="testResult.logs && testResult.logs.length > 0"
          class="mt-1 p-2 rounded-lg bg-black/5 dark:bg-black/30 font-mono text-[11px] whitespace-pre-wrap break-all max-h-28 overflow-y-auto"
        >{{ testResult.logs.join('\n') }}</div>
      </div>
    </div>

    <HostingPreScriptPreviewModal
      :visible="previewVisible"
      :script="script"
      :taskName="taskName"
      @close="previewVisible = false"
      @update:script="$emit('update:script', $event)"
    />
  </div>
</template>

<script setup lang="ts">
import { ref } from 'vue';
import i18n from '../../shared/i18n';
import { ipcRenderer } from '../../shared/ipc';
import type { PreScriptTestResult } from '../../types/hosting';
import state from '../../ui/dashboardState';
import HostingPreScriptPreviewModal from '../modals/HostingPreScriptPreviewModal.vue';

const props = defineProps<{
  enabled: boolean;
  script: string;
  taskId: number;
  taskName: string;
  workspaceUri: string;
  workspacePath: string;
  prompt: string;
  noTopBorder?: boolean;
  fillHeight?: boolean;
}>();

const emit = defineEmits<{
  (e: 'update:enabled', val: boolean): void;
  (e: 'update:script', val: string): void;
  (e: 'update:testResult', val: PreScriptTestResult | null): void;
}>();

const t = (key: string) => {
  const dict = i18n[state.currentLanguage || 'zh'] || i18n.zh;
  return dict[key] || key;
};

const testing = ref(false);
const testResult = ref<PreScriptTestResult | null>(null);
const previewVisible = ref(false);

const httpTemplate = `// 示例：查询接口判断是否有新 Bug 单，有才派发给 Antigravity
const res = http.get("http://127.0.0.1:8080/api/bugs?projectId=20&status=new");
if (!res.ok) {
  return { proceed: false, reason: "接口响应异常 HTTP " + res.status };
}
const data = res.json();
const count = Array.isArray(data.items) ? data.items.length : (data.total || 0);
console.log("检测到待处理 Bug 数量:", count);
if (count <= 0) {
  return { proceed: false, reason: "暂无新的 Bug 单" };
}
return { proceed: true, reason: "发现 " + count + " 条新 Bug 单", data: data.items || data };`;

const gitTemplate = `// 示例：检查目标工作区是否存在未提交变更或特定标记文件
const git = exec("git", ["status", "--porcelain"]);
console.log("git status:", git.stdout || "(clean)");
if (!git.ok) {
  return { proceed: false, reason: "git 检查失败: " + git.stderr };
}
const changed = git.stdout.trim().length > 0;
return { proceed: changed, reason: changed ? "检测到代码变更" : "工作区干净，跳过本轮" };`;

function onToggleEnabled(event: Event) {
  const checked = (event.target as HTMLInputElement).checked;
  emit('update:enabled', checked);
  if (checked && !props.script.trim()) {
    emit('update:script', httpTemplate);
  }
}

function applyTemplate(kind: 'http' | 'git') {
  testResult.value = null;
  emit('update:testResult', null);
  emit('update:script', kind === 'http' ? httpTemplate : gitTemplate);
}

function onTabIndent(event: KeyboardEvent) {
  const el = event.target as HTMLTextAreaElement;
  const start = el.selectionStart;
  const end = el.selectionEnd;
  const val = el.value;
  const nextVal = val.substring(0, start) + '  ' + val.substring(end);
  emit('update:script', nextVal);
  requestAnimationFrame(() => {
    el.selectionStart = el.selectionEnd = start + 2;
  });
}

async function handleTestRun() {
  testing.value = true;
  testResult.value = null;
  emit('update:testResult', null);
  try {
    const res = await ipcRenderer.invoke('hosting:tasks:test-script', {
      taskId: props.taskId,
      taskName: props.taskName,
      workspaceUri: props.workspaceUri,
      workspacePath: props.workspacePath,
      prompt: props.prompt,
      script: props.script,
    });
    if (res?.success && res.result) {
      testResult.value = res.result as PreScriptTestResult;
    } else {
      testResult.value = {
        proceed: false,
        logs: [],
        durationMs: 0,
        error: res?.error || '试运行调用失败',
      };
    }
    emit('update:testResult', testResult.value);
  } catch (err: any) {
    testResult.value = {
      proceed: false,
      logs: [],
      durationMs: 0,
      error: err?.message || '试运行异常',
    };
    emit('update:testResult', testResult.value);
  } finally {
    testing.value = false;
  }
}
</script>
