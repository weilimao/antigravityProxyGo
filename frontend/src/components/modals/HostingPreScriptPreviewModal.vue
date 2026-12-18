<template>
  <Teleport to="body">
    <div
      v-if="visible"
      class="fixed inset-0 bg-slate-950/80 flex items-center justify-center z-[60] p-4"
      @click.self="$emit('close')"
    >
      <div class="bg-white dark:bg-[#1e2538] rounded-2xl border border-outline-variant/60 shadow-2xl w-[860px] max-w-[95vw] max-h-[90vh] flex flex-col">
        <!-- Header -->
        <div class="px-5 py-3.5 border-b border-outline-variant/30 flex justify-between items-center rounded-t-2xl bg-slate-50/50 dark:bg-white/5">
          <div class="flex items-center gap-2 min-w-0">
            <span class="material-symbols-outlined text-primary text-[20px]">code</span>
            <span class="text-sm font-bold text-on-surface dark:text-white truncate">
              {{ title || t('hostingPreScriptPreviewTitle') }}
            </span>
            <span
              v-if="taskName"
              class="px-2 py-0.5 rounded-full bg-primary/10 text-primary dark:text-primary-fixed-dim border border-primary/20 text-[10.5px] font-semibold truncate max-w-[260px]"
            >
              {{ taskName }}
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
        <div class="p-4 overflow-y-auto flex-grow">
          <CodeEditor
            :modelValue="script"
            @update:modelValue="$emit('update:script', $event)"
            fileName="prescript.js"
            language="JavaScript"
            engineLabel="JavaScript (Goja ES5.1+)"
            placeholder="// 在此编写前置检查脚本..."
            :initialExpanded="true"
          />
        </div>

        <!-- Footer -->
        <div class="px-5 py-3 border-t border-outline-variant/30 flex items-center justify-between gap-3 rounded-b-2xl bg-slate-50/50 dark:bg-white/5">
          <span class="text-[11px] text-outline dark:text-slate-400">
            支持语法高亮、行号定位、一键复制及点击右上角「编辑代码」即时修改并同步
          </span>
          <button
            type="button"
            @click="$emit('close')"
            class="px-4 py-1.5 bg-white dark:bg-[#1a1f30] border border-outline-variant/50 rounded-lg text-[12px] font-semibold text-slate-700 dark:text-slate-200 hover:bg-slate-100 dark:hover:bg-white/10 cursor-pointer"
          >
            关闭
          </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import i18n from '../../shared/i18n';
import state from '../../ui/dashboardState';
import CodeEditor from '../common/CodeEditor.vue';

defineProps<{
  visible: boolean;
  script: string;
  taskName?: string;
  title?: string;
}>();

defineEmits<{
  (e: 'close'): void;
  (e: 'update:script', value: string): void;
}>();

const t = (key: string) => {
  const dict = i18n[state.currentLanguage || 'zh'] || i18n.zh;
  return dict[key] || key;
};
</script>
