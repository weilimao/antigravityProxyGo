// hostingCommands.test.ts: 针对 hostingCommands.ts 纯逻辑模块的局部单元测试
// 运行命令: npx tsx frontend/src/ui/__tests__/hostingCommands.test.ts

import assert from 'node:assert';
import type { SlashCommandEntry } from '../../types/hosting';
import {
  buildCommandBadgeInfo,
  buildCommandBadgeList,
  buildSaveSlashFields,
  countCommandsByCategory,
  filterSlashCommands,
  findSlashCommandEntry,
  groupSlashCommandsForMenu,
  isCommandContextWarning,
  isRefSelected,
  mergeSlashCommandEntries,
  normalizeSlashCommandRefs,
  removeSlashCommandRef,
  resolveTaskSlashCommands,
  resolveTaskSlashSelection,
  selectionFromEntry,
  shouldDefaultCollapsePlugin,
  shouldDefaultCollapsePluginMulti,
  toggleSlashCommandRef,
} from '../hostingCommands';

const sampleEntries: SlashCommandEntry[] = [
  { key: 'system:goal', name: 'goal', category: 'system', type: 'SLASH_COMMAND_TYPE_SYSTEM', icon: 'timer', description: 'Run until finished.', hasText: true },
  { key: 'system:plan', name: 'plan', category: 'system', type: 'SLASH_COMMAND_TYPE_SYSTEM', icon: 'ballot', description: 'Plan carefully.', hasText: true },
  { key: 'system:compact', name: 'compact', category: 'system', type: 'SLASH_COMMAND_TYPE_SYSTEM', icon: 'collapse_all', description: 'Compact conversation.', hasText: false },
  { key: 'user:kdocs', name: 'kdocs', category: 'user', type: 'SLASH_COMMAND_TYPE_SKILL', description: 'WPS 金山文档', hasText: true },
  { key: 'plugin:plug-a:check', name: 'check', category: 'plugin', type: 'SLASH_COMMAND_TYPE_SKILL', pluginName: 'plug-a', pluginLabel: 'Plugin A', description: 'Check A', hasText: true },
  { key: 'plugin:plug-b:check', name: 'check', category: 'plugin', type: 'SLASH_COMMAND_TYPE_SKILL', pluginName: 'plug-b', pluginLabel: 'Plugin B', description: 'Check B', hasText: true },
  ...Array.from({ length: 6 }, (_, i) => ({
    key: `plugin:cloudflare:cf-${i}`,
    name: `cf-${i}`,
    category: 'plugin' as const,
    type: 'SLASH_COMMAND_TYPE_SKILL',
    pluginName: 'cloudflare',
    pluginLabel: 'Cloudflare',
    description: `Cloudflare skill ${i}`,
    hasText: true,
  })),
];

// 1. 旧任务数据兼容解析
assert.deepStrictEqual(resolveTaskSlashSelection({ enableGoal: true }), {
  slashCommand: 'goal',
  slashCommandType: 'SLASH_COMMAND_TYPE_SYSTEM',
  slashCommandPlugin: '',
  enableGoal: true,
});
assert.deepStrictEqual(resolveTaskSlashSelection({ enableGoal: false }), {
  slashCommand: '',
  slashCommandType: '',
  slashCommandPlugin: '',
  enableGoal: false,
});
assert.deepStrictEqual(
  resolveTaskSlashSelection({
    enableGoal: true,
    slashCommand: 'plan',
    slashCommandType: 'SLASH_COMMAND_TYPE_SYSTEM',
    slashCommandPlugin: '',
  }),
  {
    slashCommand: 'plan',
    slashCommandType: 'SLASH_COMMAND_TYPE_SYSTEM',
    slashCommandPlugin: '',
    enableGoal: false,
  }
);
assert.deepStrictEqual(
  resolveTaskSlashSelection({
    enableGoal: true,
    slashCommand: 'goal',
    slashCommandType: 'SLASH_COMMAND_TYPE_SKILL',
    slashCommandPlugin: 'my-plugin',
  }),
  {
    slashCommand: 'goal',
    slashCommandType: 'SLASH_COMMAND_TYPE_SKILL',
    slashCommandPlugin: 'my-plugin',
    enableGoal: false,
  }
);

// 2. selectionFromEntry 与精确消歧匹配
const plugBSel = selectionFromEntry(sampleEntries[5]);
assert.strictEqual(plugBSel.enableGoal, false);
assert.strictEqual(plugBSel.slashCommandPlugin, 'plug-b');
assert.strictEqual(findSlashCommandEntry(sampleEntries, plugBSel)?.key, 'plugin:plug-b:check');
assert.strictEqual(selectionFromEntry(null).slashCommand, '');

// 3. 分类计数与关键词过滤（支持 / 前缀、插件名、中文描述）
const counts = countCommandsByCategory(sampleEntries);
assert.strictEqual(counts.all, 12);
assert.strictEqual(counts.system, 3);
assert.strictEqual(counts.user, 1);
assert.strictEqual(counts.plugin, 8);

assert.strictEqual(filterSlashCommands(sampleEntries, 'all', '/plan').length, 1);
assert.strictEqual(filterSlashCommands(sampleEntries, 'all', '金山文档')[0].name, 'kdocs');
assert.strictEqual(filterSlashCommands(sampleEntries, 'plugin', 'cloudflare').length, 6);
assert.strictEqual(filterSlashCommands(sampleEntries, 'system', '规划').length, 1);

// 4. 分组与大插件默认折叠规则
const sections = groupSlashCommandsForMenu(sampleEntries);
const pluginSection = sections.find((s) => s.category === 'plugin');
assert.ok(pluginSection?.pluginGroups && pluginSection.pluginGroups.length === 3);
const cfGroup = pluginSection!.pluginGroups!.find((g) => g.pluginName === 'cloudflare')!;
const plugAGroup = pluginSection!.pluginGroups!.find((g) => g.pluginName === 'plug-a')!;
assert.strictEqual(shouldDefaultCollapsePlugin(cfGroup, selectionFromEntry(null), false), true);
assert.strictEqual(shouldDefaultCollapsePlugin(cfGroup, selectionFromEntry(null), true), false);
assert.strictEqual(
  shouldDefaultCollapsePlugin(cfGroup, selectionFromEntry(cfGroup.items[0]), false),
  false
);
assert.strictEqual(shouldDefaultCollapsePlugin(plugAGroup, selectionFromEntry(null), false), false);

// 5. /compact 无 modelFacingText 上下文警示与徽章渲染
assert.strictEqual(isCommandContextWarning(sampleEntries[2]), true);
assert.strictEqual(isCommandContextWarning(sampleEntries[0]), false);

const goalBadge = buildCommandBadgeInfo({ enableGoal: true }, sampleEntries, false);
assert.strictEqual(goalBadge.isGoal, true);
assert.strictEqual(goalBadge.label, '/goal 长程托管');

const plainBadge = buildCommandBadgeInfo({ enableGoal: false }, sampleEntries, false);
assert.strictEqual(plainBadge.isPlain, true);
assert.strictEqual(plainBadge.label, '普通对话模式');

const plugBadge = buildCommandBadgeInfo(
  { enableGoal: false, slashCommand: 'check', slashCommandType: 'SLASH_COMMAND_TYPE_SKILL', slashCommandPlugin: 'plug-b' },
  sampleEntries,
  false
);
assert.strictEqual(plugBadge.label, '/check');
assert.ok(plugBadge.title.includes('Plugin B'));

// 6. 合并命令列表按 key 去重覆盖
const merged = mergeSlashCommandEntries(
  sampleEntries.slice(0, 2),
  [{ ...sampleEntries[0], description: 'Updated goal desc' }, sampleEntries[3]]
);
assert.strictEqual(merged.length, 3);
assert.strictEqual(merged.find((e) => e.key === 'system:goal')?.description, 'Updated goal desc');

// 7. 多选解析、去重保序、增删切换与保存载荷同步
assert.deepStrictEqual(resolveTaskSlashCommands({ enableGoal: true }), [
  { name: 'goal', type: 'SLASH_COMMAND_TYPE_SYSTEM', pluginName: '' },
]);
assert.deepStrictEqual(resolveTaskSlashCommands({ enableGoal: true, slashCommands: [] }), []);
assert.deepStrictEqual(
  normalizeSlashCommandRefs([
    { name: '/plan', type: 'SLASH_COMMAND_TYPE_SYSTEM' },
    { name: 'goal', type: '' },
    { name: 'PLAN', type: 'SLASH_COMMAND_TYPE_SYSTEM' },
    { name: 'check', type: 'SLASH_COMMAND_TYPE_SKILL', pluginName: 'plug-b' },
  ]),
  [
    { name: 'plan', type: 'SLASH_COMMAND_TYPE_SYSTEM', pluginName: '' },
    { name: 'goal', type: 'SLASH_COMMAND_TYPE_SYSTEM', pluginName: '' },
    { name: 'check', type: 'SLASH_COMMAND_TYPE_SKILL', pluginName: 'plug-b' },
  ]
);

let multi = toggleSlashCommandRef([], sampleEntries[0]); // + goal
multi = toggleSlashCommandRef(multi, sampleEntries[1]); // + plan
multi = toggleSlashCommandRef(multi, sampleEntries[5]); // + plug-b:check
assert.strictEqual(multi.length, 3);
assert.strictEqual(isRefSelected(multi, sampleEntries[5]), true);
assert.strictEqual(isRefSelected(multi, sampleEntries[4]), false); // plug-a:check 同名不可误判

const saveFields = buildSaveSlashFields(multi);
assert.strictEqual(saveFields.slashCommand, 'goal');
assert.strictEqual(saveFields.enableGoal, true);
assert.strictEqual(saveFields.slashCommands.length, 3);

multi = removeSlashCommandRef(multi, { name: 'goal', type: 'SLASH_COMMAND_TYPE_SYSTEM', pluginName: '' });
assert.strictEqual(buildSaveSlashFields(multi).enableGoal, false);
assert.strictEqual(buildSaveSlashFields(multi).slashCommand, 'plan');

// 8. 多选插件默认折叠与列表多徽章溢出 (+N)
assert.strictEqual(shouldDefaultCollapsePluginMulti(cfGroup, multi, false), true);
assert.strictEqual(
  shouldDefaultCollapsePluginMulti(
    cfGroup,
    [{ name: 'cf-3', type: 'SLASH_COMMAND_TYPE_SKILL', pluginName: 'cloudflare' }],
    false
  ),
  false
);

const badgeList = buildCommandBadgeList(
  {
    enableGoal: true,
    slashCommands: [
      { name: 'goal', type: 'SLASH_COMMAND_TYPE_SYSTEM' },
      { name: 'plan', type: 'SLASH_COMMAND_TYPE_SYSTEM' },
      { name: 'check', type: 'SLASH_COMMAND_TYPE_SKILL', pluginName: 'plug-b' },
    ],
  },
  sampleEntries,
  false,
  2
);
assert.strictEqual(badgeList.visible.length, 2);
assert.strictEqual(badgeList.hiddenCount, 1);
assert.ok(badgeList.overflowTitle.includes('Plugin B'));

console.log('hostingCommands.test.ts: ALL PASSED');
