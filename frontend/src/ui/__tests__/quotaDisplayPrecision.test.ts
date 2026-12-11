// quotaDisplayPrecision.test.ts: 针对配额百分比高精度保留两位小数（整数仅显整数）与渲染汇总逻辑的局部测试
// 运行命令: npx tsx frontend/src/ui/__tests__/quotaDisplayPrecision.test.ts

import assert from 'node:assert';

const originalWindow = (globalThis as any).window;
const originalDocument = (globalThis as any).document;
const originalLocalStorage = (globalThis as any).localStorage;

function createClassList(initial: string[] = []) {
  const set = new Set<string>(initial);
  return {
    add: (...cls: string[]) => cls.forEach((c) => set.add(c)),
    remove: (...cls: string[]) => cls.forEach((c) => set.delete(c)),
    contains: (c: string) => set.has(c),
    toggle: (c: string, force?: boolean) => {
      if (force === undefined) {
        if (set.has(c)) { set.delete(c); return false; }
        set.add(c); return true;
      }
      if (force) set.add(c); else set.delete(c);
      return force;
    },
    toArray: () => Array.from(set),
  };
}

function makeElement(id = '', initialClasses: string[] = []) {
  const children: any[] = [];
  let innerHTMLVal = '';
  const el: any = {
    id,
    className: initialClasses.join(' '),
    classList: createClassList(initialClasses),
    textContent: '',
    title: '',
    children,
    style: {},
    checked: false,
    disabled: false,
    appendChild: (child: any) => { children.push(child); return child; },
    addEventListener: () => {},
    setAttribute: () => {},
    querySelector: () => null,
    querySelectorAll: () => [],
    closest: () => null,
    get innerHTML() { return innerHTMLVal; },
    set innerHTML(v: string) {
      innerHTMLVal = v;
      if (v === '') children.length = 0;
    },
  };
  return el;
}

const domMap = new Map<string, any>();

if (typeof (globalThis as any).window === 'undefined') {
  (globalThis as any).window = globalThis;
}
if (typeof (globalThis as any).localStorage === 'undefined') {
  (globalThis as any).localStorage = {
    getItem: () => null,
    setItem: () => {},
    removeItem: () => {},
    clear: () => {},
  };
}
(globalThis as any).document = {
  documentElement: makeElement('html'),
  getElementById: (id: string) => domMap.get(id) || null,
  querySelector: () => null,
  querySelectorAll: () => [],
  createElement: () => makeElement(),
  addEventListener: () => {},
};

const cleanups: (() => void)[] = [];
cleanups.push(() => {
  if (originalWindow === undefined) delete (globalThis as any).window;
  else (globalThis as any).window = originalWindow;
  if (originalDocument === undefined) delete (globalThis as any).document;
  else (globalThis as any).document = originalDocument;
  if (originalLocalStorage === undefined) delete (globalThis as any).localStorage;
  else (globalThis as any).localStorage = originalLocalStorage;
});

async function runTests() {
  const { resolveBucketPercent, formatQuotaPercent } = await import('../quotaPercentUtils');
  const { renderQuotaBars } = await import('../quotaBarsRenderer');
  const { updateAggregateQuotaUI } = await import('../aggregateQuotaUI');
  const { default: state } = await import('../dashboardState');

  const origStateSnapshot = {
    isRemoteMode: state.isRemoteMode,
    remoteStats: state.remoteStats,
    currentActiveChannel: state.currentActiveChannel,
    lastBackendData: state.lastBackendData,
    currentAccountsList: state.currentAccountsList,
    quotaCache: state.quotaCache,
    currentLanguage: state.currentLanguage,
  };
  cleanups.push(() => {
    Object.assign(state, origStateSnapshot);
    domMap.clear();
  });

  console.log('=== 开始运行 quotaDisplayPrecision 局部单元测试与业务测试 ===\n');

  // 1. 单元测试：formatQuotaPercent 整数去零、小数保留两位（含末尾0）与 IEEE754 精度免疫
  assert.strictEqual(formatQuotaPercent(0.9917402 * 100), '99.17');
  assert.strictEqual(formatQuotaPercent(0.96696085 * 100), '96.70');
  assert.strictEqual(formatQuotaPercent(0.8987983 * 100), '89.88');
  assert.strictEqual(formatQuotaPercent(0.9999808 * 100), '100');
  assert.strictEqual(formatQuotaPercent(1 * 100), '100');
  assert.strictEqual(formatQuotaPercent(0 * 100), '0');
  assert.strictEqual(formatQuotaPercent(0.5 * 100), '50');
  assert.strictEqual(formatQuotaPercent(0.14 * 100), '14');
  assert.strictEqual(formatQuotaPercent(0.29 * 100), '29');
  assert.strictEqual(formatQuotaPercent(0.57 * 100), '57');
  assert.strictEqual(formatQuotaPercent(50.04), '50.04');
  assert.strictEqual(formatQuotaPercent(50.004), '50');
  assert.strictEqual(formatQuotaPercent(-5), '0');
  assert.strictEqual(formatQuotaPercent(120), '100');
  assert.strictEqual(formatQuotaPercent(Number.NaN), '0');
  console.log('✓ 用例 1 通过: formatQuotaPercent 满足“整数只显整数、非整数保留两位小数”及边界钳位');

  // 2. 单元测试：resolveBucketPercent 优先级、兼容兜底与钳位
  assert.strictEqual(
    resolveBucketPercent({ remainingFraction: 0.9917402, remainPercent: 99 }).toFixed(5),
    '99.17402'
  );
  assert.strictEqual(resolveBucketPercent({ remainPercent: 80 }), 80);
  assert.strictEqual(resolveBucketPercent({ remainingFraction: 0, remainPercent: 75 }), 75);
  assert.strictEqual(resolveBucketPercent({ remainingFraction: 0, remainPercent: 0 }), 0);
  assert.strictEqual(resolveBucketPercent({ remainingFraction: -0.2, remainPercent: 0 }), 0);
  assert.strictEqual(resolveBucketPercent({ remainingFraction: 1.5, remainPercent: 100 }), 100);
  assert.strictEqual(resolveBucketPercent(null), 0);
  console.log('✓ 用例 2 通过: resolveBucketPercent 优先采用 remainingFraction 并兼容旧桩数据');

  // 3. 业务测试：renderQuotaBars 分组路径（完整对齐用户实测响应体）
  state.currentLanguage = 'zh';
  state.currentAccountsList = [
    { id: 'acc-ag-1', email: 'test@example.com', provider: 'antigravity', enabled: true },
  ];
  const containerGrouped = makeElement('quotaBars-acc-ag-1');
  const groupedBuckets = [
    {
      modelId: 'Weekly Limit Remaining',
      group: 'Gemini Models',
      remainingFraction: 0.9917402,
      remainPercent: 99,
      resetTime: '2026-12-13T04:50:00Z',
    },
    {
      modelId: 'Five Hour Limit Remaining',
      group: 'Gemini Models',
      remainingFraction: 0.96696085,
      remainPercent: 97,
      resetTime: '2026-12-06T09:50:00Z',
    },
    {
      modelId: 'Weekly Limit Remaining',
      group: 'Claude and GPT models',
      remainingFraction: 0.8987983,
      remainPercent: 90,
      resetTime: '2026-12-08T09:21:04Z',
    },
    {
      modelId: 'Five Hour Limit Remaining',
      group: 'Claude and GPT models',
      remainingFraction: 0.9999808,
      remainPercent: 100,
      resetTime: '2026-12-06T09:56:28Z',
    },
  ];
  renderQuotaBars(containerGrouped, groupedBuckets, {});
  assert.strictEqual(containerGrouped.children.length, 2, '应渲染 2 个配额分组容器');
  const geminiRowsHtml = containerGrouped.children[0].children
    .slice(1)
    .map((r: any) => r.innerHTML)
    .join('\n');
  const claudeRowsHtml = containerGrouped.children[1].children
    .slice(1)
    .map((r: any) => r.innerHTML)
    .join('\n');
  assert.ok(geminiRowsHtml.includes('99.17%') && geminiRowsHtml.includes('width: 99.17%'));
  assert.ok(geminiRowsHtml.includes('96.70%') && geminiRowsHtml.includes('width: 96.70%'));
  assert.ok(claudeRowsHtml.includes('89.88%') && claudeRowsHtml.includes('width: 89.88%'));
  assert.ok(claudeRowsHtml.includes('100%') && !claudeRowsHtml.includes('100.00%'));
  console.log('✓ 用例 3 通过: renderQuotaBars 分组渲染正确展示 99.17%、96.70%、89.88%、100%');

  // 4. 业务测试：renderQuotaBars 非分组路径 + 阈值配色
  const containerUngrouped = makeElement('quotaBars-acc-ag-1');
  renderQuotaBars(
    containerUngrouped,
    [
      { modelId: 'Model A', remainingFraction: 0.451234, remainPercent: 45 },
      { modelId: 'Model B', remainingFraction: 0.123456, remainPercent: 12 },
      { modelId: 'Model C', remainingFraction: 1.0, remainPercent: 100 },
    ],
    {}
  );
  assert.strictEqual(containerUngrouped.children.length, 3);
  assert.ok(containerUngrouped.children[0].innerHTML.includes('45.12%') && containerUngrouped.children[0].innerHTML.includes('bg-amber-400'));
  assert.ok(containerUngrouped.children[1].innerHTML.includes('12.35%') && containerUngrouped.children[1].innerHTML.includes('bg-red-500'));
  assert.ok(containerUngrouped.children[2].innerHTML.includes('100%') && containerUngrouped.children[2].innerHTML.includes('bg-emerald-500'));
  console.log('✓ 用例 4 通过: renderQuotaBars 非分组路径正确展示两位小数、整数及颜色分级');

  // 5. 业务测试：updateAggregateQuotaUI 本地号池聚合计算保留高精度小数与整数极简显示
  const panel = makeElement('aggregate-quota-panel', ['hidden', 'glass-card', 'flex-col']);
  const grid = makeElement('aggregate-quota-grid');
  const info = makeElement('aggregate-quota-info');
  domMap.set('aggregate-quota-panel', panel);
  domMap.set('aggregate-quota-grid', grid);
  domMap.set('aggregate-quota-info', info);

  state.isRemoteMode = false;
  state.remoteStats = null;
  state.currentActiveChannel = 'antigravity';
  state.lastBackendData = { poolMode: true, activeChannel: 'antigravity' };
  state.currentAccountsList = [
    { id: 'acc-1', email: 'u1@example.com', provider: 'antigravity', enabled: true },
    { id: 'acc-2', email: 'u2@example.com', provider: 'antigravity', enabled: true },
  ];
  state.quotaCache = {
    'acc-1': [
      { group: 'Gemini Models', modelId: 'Weekly Limit Remaining', remainingFraction: 0.9917402, remainPercent: 99 },
      { group: 'Gemini Models', modelId: 'Five Hour Limit Remaining', remainingFraction: 1.0, remainPercent: 100 },
    ],
    'acc-2': [
      { group: 'Gemini Models', modelId: 'Weekly Limit Remaining', remainingFraction: 0.96696085, remainPercent: 97 },
      { group: 'Gemini Models', modelId: 'Five Hour Limit Remaining', remainingFraction: 0.5, remainPercent: 50 },
    ],
  };

  updateAggregateQuotaUI();
  assert.strictEqual(grid.children.length, 4);
  // (99.17402 + 96.696085) / 2 = 97.9350525 -> 97.94%
  assert.ok(grid.children[0].innerHTML.includes('97.94%') && grid.children[0].innerHTML.includes('width: 97.94%;'));
  // (100 + 50) / 2 = 75 -> 75%
  assert.ok(grid.children[1].innerHTML.includes('75%') && !grid.children[1].innerHTML.includes('75.00%'));
  console.log('✓ 用例 5 通过: updateAggregateQuotaUI 本地聚合均值精确保留两位小数且整数不带 .00');

  console.log('\n>>> quotaDisplayPrecision 全部局部测试用例绿灯通过！ <<<');
}

(async () => {
  try {
    await runTests();
  } catch (err) {
    console.error('❌ 测试执行失败:', err);
    process.exitCode = 1;
  } finally {
    for (let i = cleanups.length - 1; i >= 0; i--) {
      cleanups[i]();
    }
  }
})();
