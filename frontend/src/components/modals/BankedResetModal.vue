<template>
  <BaseModal
    id="bankedResetModal"
    containerId="bankedResetModalContainer"
    closeBtnId="bankedResetCloseBtn"
    icon="redeem"
    iconClass="text-emerald-500 text-[20px]"
    maxWidth="w-[460px] max-w-[92vw]"
    maxHeight="max-h-[85vh]"
  >
    <template #header-title>
      <span class="text-sm font-bold text-on-surface dark:text-white" data-i18n="bankedResetModalTitle">要使用 1 次储备重置吗？</span>
      <span class="text-[11px] font-medium text-emerald-600 dark:text-emerald-400 bg-emerald-500/10 border border-emerald-500/20 px-1.5 py-0.5 rounded-md truncate max-w-[180px]" id="bankedResetAccountBadge"></span>
    </template>

    <div class="flex flex-col gap-3">
      <!-- 兑换详情信息卡片 -->
      <div class="bg-slate-50 dark:bg-slate-900/40 border border-outline-variant/25 rounded-xl p-3.5 flex flex-col gap-2 text-[12px]">
        <div class="flex items-center justify-between gap-2">
          <span class="text-outline dark:text-outline-variant" data-i18n="bankedResetLabelName">消耗重置券</span>
          <span class="font-bold text-on-surface dark:text-white text-right truncate max-w-[260px]" id="bankedResetName">-</span>
        </div>
        <div class="flex items-center justify-between gap-2">
          <span class="text-outline dark:text-outline-variant" data-i18n="bankedResetLabelCoverage">恢复配额范围</span>
          <span class="font-bold text-emerald-600 dark:text-emerald-400 text-right" id="bankedResetCoverage">-</span>
        </div>
        <div class="flex items-center justify-between gap-2 hidden" id="bankedResetExpiryRow">
          <span class="text-outline dark:text-outline-variant" data-i18n="bankedResetLabelExpiry">过期时间</span>
          <span class="font-medium text-on-surface dark:text-white text-right" id="bankedResetExpiry">-</span>
        </div>
        <div class="flex items-center justify-between gap-2 pt-1.5 border-t border-outline-variant/20">
          <span class="text-outline dark:text-outline-variant" data-i18n="bankedResetLabelAfterRemaining">使用后剩余次数</span>
          <span class="font-bold text-on-surface dark:text-white" id="bankedResetAfterCount">-</span>
        </div>
      </div>

      <!-- 防浪费警示：当适用配额桶均剩余 >= 20% 时展示 -->
      <div id="bankedResetSpareWarning" class="hidden rounded-xl bg-amber-500/10 dark:bg-amber-500/10 border border-amber-500/30 px-3 py-2.5 text-[11px] text-amber-700 dark:text-amber-300 flex items-start gap-2 leading-relaxed">
        <span class="material-symbols-outlined text-amber-500 text-[16px] flex-shrink-0 mt-0.5">warning</span>
        <span id="bankedResetSpareWarningText" data-i18n="bankedResetQuotaToSpareWarning">当前适用配额均至少剩余 20%。未使用的配额不会结转，确定现在使用吗？</span>
      </div>

      <!-- 不可逆操作说明 -->
      <p class="text-[11px] text-outline dark:text-outline-variant leading-relaxed" id="bankedResetHintText" data-i18n="bankedResetConfirmHint">
        确认后将向官方接口兑换 1 次最快过期的储备重置，对应模型限额会立即恢复至 100%。该操作不可撤销。
      </p>

      <!-- 错误提示区 -->
      <div id="bankedResetErrorBox" class="hidden rounded-xl bg-red-500/10 border border-red-500/30 px-3 py-2 text-[11px] text-red-600 dark:text-red-400 flex items-start gap-2 leading-relaxed">
        <span class="material-symbols-outlined text-red-500 text-[15px] flex-shrink-0 mt-0.5">error</span>
        <span id="bankedResetErrorText"></span>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-end items-center w-full gap-2">
        <button
          type="button"
          class="px-4 py-1.5 text-[12px] font-bold bg-slate-100 hover:bg-slate-200 dark:bg-white/5 dark:hover:bg-white/10 text-on-surface dark:text-white rounded-lg transition-colors border border-outline-variant/40 cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed"
          id="bankedResetCancelBtn"
          data-i18n="cancel"
        >取消</button>
        <button
          type="button"
          class="px-4 py-1.5 text-[12px] font-bold bg-emerald-600 hover:bg-emerald-700 text-white rounded-lg transition-colors border border-emerald-500/40 cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed flex items-center gap-1.5"
          id="bankedResetConfirmBtn"
        >
          <span class="material-symbols-outlined text-[15px]" id="bankedResetConfirmIcon">restart_alt</span>
          <span id="bankedResetConfirmText" data-i18n="bankedResetConfirmBtn">确认重置</span>
        </button>
      </div>
    </template>
  </BaseModal>
</template>

<script setup lang="ts">
import BaseModal from './BaseModal.vue';
</script>
