// conversationsHelpers.test.ts: 针对会话管理时间预设计算、体积格式化、选择汇总与 i18n 零键冲突的局部测试
// 运行命令: npx tsx frontend/src/ui/__tests__/conversationsHelpers.test.ts

import assert from 'node:assert';
import {
  computeSelectionSummary,
  formatBytes,
  formatConversationTime,
  formatRelativeTime,
  resolveTimePresetRange,
  runStateBadgeClass,
  runStateLabel,
} from '../conversationsHelpers';
import { conversationsEn, conversationsZh } from '../../shared/i18n/conversations';
import { commonEn, commonZh } from '../../shared/i18n/common';
import { hostingEn, hostingZh } from '../../shared/i18n/hosting';
import type { ConversationItem, SelectionItemMeta } from '../../types/conversations';

const fixedNow = new Date('2026-12-25T10:00:00.000Z');

// 1. 时间快捷预设区间计算
{
  const all = resolveTimePresetRange('all', '', '', fixedNow);
  assert.strictEqual(all.startTime, '');
  assert.strictEqual(all.endTime, '');

  const last7 = resolveTimePresetRange('last7d', '', '', fixedNow);
  assert.strictEqual(last7.startTime, '2026-12-18T10:00:00.000Z');
  assert.strictEqual(last7.endTime, '');

  const older30 = resolveTimePresetRange('older30d', '', '', fixedNow);
  assert.strictEqual(older30.startTime, '');
  assert.strictEqual(older30.endTime, '2026-11-25T10:00:00.000Z');

  const older90 = resolveTimePresetRange('older90d', '', '', fixedNow);
  assert.strictEqual(older90.startTime, '');
  assert.strictEqual(older90.endTime, '2026-09-26T10:00:00.000Z');

  // 自定义日期起止倒置时自动交换
  const customSwapped = resolveTimePresetRange('custom', '2026-12-20', '2026-12-10', fixedNow);
  assert.ok(customSwapped.startTime !== '' && customSwapped.endTime !== '');
  assert.ok(new Date(customSwapped.startTime).getTime() < new Date(customSwapped.endTime).getTime());

  // 非法日期字符串优雅返回空边界
  const invalidCustom = resolveTimePresetRange('custom', 'invalid-date', '', fixedNow);
  assert.strictEqual(invalidCustom.startTime, '');
  assert.strictEqual(invalidCustom.endTime, '');
}

// 2. 磁盘字节与时间格式化
{
  assert.strictEqual(formatBytes(0), '0 B');
  assert.strictEqual(formatBytes(-5), '0 B');
  assert.strictEqual(formatBytes(512), '512 B');
  assert.strictEqual(formatBytes(2048), '2.00 KB');
  assert.strictEqual(formatBytes(5 * 1024 * 1024), '5.00 MB');
  assert.strictEqual(formatBytes(2.5 * 1024 * 1024 * 1024), '2.50 GB');

  assert.strictEqual(formatConversationTime(''), '-');
  assert.ok(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/.test(formatConversationTime('2026-12-25T08:30:00Z')));

  assert.strictEqual(formatRelativeTime('2026-12-25T09:59:30.000Z', 'zh', fixedNow), '刚刚');
  assert.strictEqual(formatRelativeTime('2026-12-25T09:55:00.000Z', 'zh', fixedNow), '5 分钟前');
  assert.strictEqual(formatRelativeTime('2026-12-23T10:00:00.000Z', 'en', fixedNow), '2d ago');

  assert.strictEqual(runStateLabel('RUN_STATE_RUNNING', 'zh'), '运行中');
  assert.strictEqual(runStateLabel('RUN_STATE_IDLE', 'en'), 'Idle');
  assert.ok(runStateBadgeClass('RUN_STATE_RUNNING').includes('emerald'));
}

// 3. 批量选择汇总与项目分布
{
  const items = new Map<string, ConversationItem>([
    [
      'c1',
      {
        id: 'c1',
        title: '任务 1',
        summary: '',
        displayTitle: '任务 1',
        projectId: 'p1',
        projectKey: 'path:a',
        projectName: 'proj-a',
        projectPath: 'E:\\proj-a',
        projectPathExists: true,
        projectIsVirtual: false,
        createTime: '2026-12-01T00:00:00Z',
        updateTime: '2026-12-02T00:00:00Z',
        effectiveUpdateTime: '2026-12-02T00:00:00Z',
        runState: 'RUN_STATE_IDLE',
        isRunning: false,
        archived: false,
        pinned: true,
        starred: false,
        sizeBytes: 1000,
      },
    ],
    [
      'c2',
      {
        id: 'c2',
        title: '任务 2',
        summary: '',
        displayTitle: '任务 2',
        projectId: 'p1',
        projectKey: 'path:a',
        projectName: 'proj-a',
        projectPath: 'E:\\proj-a',
        projectPathExists: true,
        projectIsVirtual: false,
        createTime: '2026-12-03T00:00:00Z',
        updateTime: '2026-12-04T00:00:00Z',
        effectiveUpdateTime: '2026-12-04T00:00:00Z',
        runState: 'RUN_STATE_RUNNING',
        isRunning: true,
        archived: false,
        pinned: false,
        starred: false,
        sizeBytes: 3000,
      },
    ],
    [
      'c3',
      {
        id: 'c3',
        title: '任务 3',
        summary: '',
        displayTitle: '任务 3',
        projectId: 'p2',
        projectKey: 'path:b',
        projectName: 'proj-b',
        projectPath: 'E:\\proj-b',
        projectPathExists: true,
        projectIsVirtual: false,
        createTime: '2026-12-05T00:00:00Z',
        updateTime: '2026-12-06T00:00:00Z',
        effectiveUpdateTime: '2026-12-06T00:00:00Z',
        runState: 'RUN_STATE_IDLE',
        isRunning: false,
        archived: true,
        pinned: false,
        starred: false,
        sizeBytes: 500,
      },
    ],
  ]);

  const summary = computeSelectionSummary(['c1', 'c2', 'c3'], items);
  assert.strictEqual(summary.count, 3);
  assert.strictEqual(summary.runningCount, 1);
  assert.strictEqual(summary.pinnedCount, 1);
  assert.strictEqual(summary.estimatedBytes, 4500);
  assert.strictEqual(summary.breakdown.length, 2);
  assert.strictEqual(summary.breakdown[0].projectName, 'proj-a');
  assert.strictEqual(summary.breakdown[0].count, 2);
  assert.strictEqual(summary.breakdown[0].sizeBytes, 4000);

  // 跨页全选后反选第 1 页条目：依赖 SelectFiltered 返回的轻量 SelectionItemMeta 仍可精确汇总剩余跨页体积
  const crossPageMeta = new Map<string, SelectionItemMeta>([
    ['page1-a', { id: 'page1-a', projectKey: 'path:a', projectName: 'proj-a', sizeBytes: 1024, isRunning: false, pinned: false }],
    ['page2-b', { id: 'page2-b', projectKey: 'path:b', projectName: 'proj-b', sizeBytes: 4096, isRunning: false, pinned: false }],
    ['page3-c', { id: 'page3-c', projectKey: 'path:b', projectName: 'proj-b', sizeBytes: 2048, isRunning: false, pinned: false }],
  ]);
  const afterUncheckPage1 = computeSelectionSummary(['page2-b', 'page3-c'], crossPageMeta);
  assert.strictEqual(afterUncheckPage1.count, 2);
  assert.strictEqual(afterUncheckPage1.estimatedBytes, 6144);
  assert.strictEqual(afterUncheckPage1.breakdown.length, 1);
  assert.strictEqual(afterUncheckPage1.breakdown[0].projectName, 'proj-b');
  assert.strictEqual(afterUncheckPage1.breakdown[0].sizeBytes, 6144);
}

// 4. i18n 中英文键对称性与零冲突断言
{
  const zhKeys = Object.keys(conversationsZh).sort();
  const enKeys = Object.keys(conversationsEn).sort();
  assert.deepStrictEqual(zhKeys, enKeys, 'conversationsZh 与 conversationsEn 键集合必须完全一致');
  assert.ok(commonZh.navConversations && commonEn.navConversations, 'common 中必须存在 navConversations');

  const existingKeys = new Set([
    ...Object.keys(commonZh),
    ...Object.keys(commonEn),
    ...Object.keys(hostingZh),
    ...Object.keys(hostingEn),
  ]);
  for (const k of zhKeys) {
    assert.ok(!existingKeys.has(k), `i18n 键冲突: ${k}`);
  }
}

console.log('PASS conversationsHelpers.test.ts');
