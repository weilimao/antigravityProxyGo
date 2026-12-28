// quotaResetDisplay.test.ts: 针对配额刷新具体时间点展示与 renderQuotaBars 集成渲染的局部测试
// 运行命令: npx tsx frontend/src/ui/__tests__/quotaResetDisplay.test.ts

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
  const attrs = new Map<string, string>();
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
    setAttribute: (k: string, v: string) => { attrs.set(k, String(v)); },
    getAttribute: (k: string) => attrs.get(k) ?? null,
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

function formatExpectedClock(d: Date): string {
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

async function runTests() {
  const { formatQuotaResetDisplay } = await import('../quotaResetUtils');
  const { renderQuotaBars } = await import('../quotaBarsRenderer');
  const { default: i18n } = await import('../../shared/i18n');
  const { default: state } = await import('../dashboardState');

  const origStateSnapshot = {
    currentLanguage: state.currentLanguage,
    currentAccountsList: state.currentAccountsList,
    quotaCache: state.quotaCache,
    bankedResetsCache: state.bankedResetsCache,
  };
  cleanups.push(() => {
    Object.assign(state, origStateSnapshot);
    domMap.clear();
  });

  console.log('=== 开始运行 quotaResetDisplay 局部单元测试与业务测试 ===\n');

  const zhDict = i18n.zh;
  const enDict = i18n.en;

  // 1. 空值与非法日期防御
  assert.strictEqual(formatQuotaResetDisplay(null, zhDict, true), null);
  assert.strictEqual(formatQuotaResetDisplay(undefined, zhDict, true), null);
  assert.strictEqual(formatQuotaResetDisplay('', zhDict, true), null);
  assert.strictEqual(formatQuotaResetDisplay('   ', zhDict, true), null);
  const invalidRes = formatQuotaResetDisplay('not-a-valid-date', zhDict, true);
  assert.ok(invalidRes && !invalidRes.text.includes('NaN') && invalidRes.text === 'not-a-valid-date');
  assert.strictEqual(invalidRes.title, '');
  console.log('✓ 用例 1 通过: 空值返回 null 且非法日期不出现 NaN');

  // 2. <60 分钟：同日与跨午夜零点（确保零点输出 00:xx 而非 24:xx）
  const baseDay = new Date(2026, 11, 28, 10, 0, 0);
  const plus30m = new Date(baseDay.getTime() + 30 * 60000);
  const res30mZh = formatQuotaResetDisplay(plus30m, zhDict, true, baseDay.getTime());
  assert.strictEqual(res30mZh?.text, `30分钟后重置（今天 ${formatExpectedClock(plus30m)}）`);
  assert.ok(res30mZh?.title.includes('2026'));

  const beforeMidnight = new Date(2026, 11, 28, 23, 45, 0);
  const afterMidnight = new Date(2026, 11, 29, 0, 15, 0);
  const resMidnightZh = formatQuotaResetDisplay(afterMidnight, zhDict, true, beforeMidnight.getTime());
  assert.strictEqual(resMidnightZh?.text, '30分钟后重置（12月29日 00:15）');
  const resMidnightEn = formatQuotaResetDisplay(afterMidnight, enDict, false, beforeMidnight.getTime());
  assert.strictEqual(resMidnightEn?.text, 'Resets in 30m (12/29 00:15)');
  console.log('✓ 用例 2 通过: <60 分钟同日与跨午夜零点（00:15）格式正确');

  // 3. 60 分钟 ~ 24 小时：同日与跨日
  const plus4h53m = new Date(baseDay.getTime() + (4 * 60 + 53) * 60000);
  const res5hZh = formatQuotaResetDisplay(plus4h53m, zhDict, true, baseDay.getTime());
  assert.strictEqual(res5hZh?.text, '4小时53分钟后重置（今天 14:53）');

  const res5hEn = formatQuotaResetDisplay(plus4h53m, enDict, false, baseDay.getTime());
  assert.strictEqual(res5hEn?.text, 'Resets in 4h 53m (Today 14:53)');

  const eveningNow = new Date(2026, 11, 28, 22, 0, 0);
  const nextMorning = new Date(2026, 11, 29, 3, 20, 0);
  const resCrossDay = formatQuotaResetDisplay(nextMorning, zhDict, true, eveningNow.getTime());
  assert.strictEqual(resCrossDay?.text, '5小时20分钟后重置（12月29日 03:20）');
  console.log('✓ 用例 3 通过: 60 分钟 ~ 24 小时同日与跨日中英文格式正确');

  // 4. >=24 小时跨年（模拟截图场景：2026-12-28 -> 2027-01-04）
  const nextYearTarget = new Date(2027, 0, 4, 9, 12, 5);
  const now2026 = new Date(2026, 11, 28, 10, 12, 5);
  const resWeekZh = formatQuotaResetDisplay(nextYearTarget, zhDict, true, now2026.getTime());
  assert.strictEqual(resWeekZh?.text, '6天23小时后重置（1月4日 09:12）');
  assert.ok(resWeekZh?.title.includes('2027') && resWeekZh?.title.includes('09:12:05'));

  const resWeekEn = formatQuotaResetDisplay(nextYearTarget, enDict, false, now2026.getTime());
  assert.strictEqual(resWeekEn?.text, 'Resets in 6d 23h (1/4 09:12)');
  assert.ok(resWeekEn?.title.includes('2027'));
  console.log('✓ 用例 4 通过: >=24 小时跨年场景主文案与 tooltip 年份完整');

  // 5. 已过期/到达重置时间
  const pastTarget = new Date(baseDay.getTime() - 5 * 60000);
  const resPastZh = formatQuotaResetDisplay(pastTarget, zhDict, true, baseDay.getTime());
  assert.strictEqual(resPastZh?.text, zhDict.resetStatus);
  assert.ok(resPastZh?.title.includes('2026') && !resPastZh?.text.includes('（'));
  const resExactZero = formatQuotaResetDisplay(baseDay, enDict, false, baseDay.getTime());
  assert.strictEqual(resExactZero?.text, enDict.resetStatus);
  console.log('✓ 用例 5 通过: 已过期/刚好归零时仅显示 resetStatus 且保留完整 title');

  // 6. 业务集成测试：renderQuotaBars 分组路径同时兼容百分比高精度、冷却徽标与储备重置
  state.currentLanguage = 'zh';
  state.currentAccountsList = [
    { id: 'acc-ag-reset', email: 'weilimao96@gmail.com', provider: 'antigravity', enabled: true },
  ];
  state.bankedResetsCache = {
    'acc-ag-reset': [],
  };

  const nowMs = Date.now();
  const futureWeek = new Date(nowMs + (6 * 24 + 23) * 3600000);
  const future5h = new Date(nowMs + (4 * 60 + 53) * 60000);
  const futureArgon = new Date(nowMs + (5 * 24 + 4) * 3600000);
  const cooldownUntil = nowMs + 3 * 24 * 3600000;

  const expectedWeek = formatQuotaResetDisplay(futureWeek.toISOString(), zhDict, true, nowMs);
  const expected5h = formatQuotaResetDisplay(future5h.toISOString(), zhDict, true, nowMs);
  const expectedArgon = formatQuotaResetDisplay(futureArgon.toISOString(), zhDict, true, nowMs);

  const containerGrouped = makeElement('quotaBars-acc-ag-reset');
  renderQuotaBars(
    containerGrouped,
    [
      {
        modelId: 'Weekly Limit Remaining',
        group: 'Gemini Models',
        remainingFraction: 0.9917402,
        remainPercent: 99,
        resetTime: futureWeek.toISOString(),
      },
      {
        modelId: 'Five Hour Limit Remaining',
        group: 'Gemini Models',
        remainingFraction: 1.0,
        remainPercent: 100,
        resetTime: future5h.toISOString(),
      },
      {
        modelId: 'Weekly Limit Remaining',
        group: 'Claude and GPT models',
        remainingFraction: 0,
        remainPercent: 0,
        resetTime: futureArgon.toISOString(),
      },
      {
        modelId: 'Weekly Limit Remaining',
        group: 'Gemini 4 Argon',
        remainingFraction: 0.5,
        remainPercent: 50,
        resetTime: futureArgon.toISOString(),
      },
    ],
    { claude: cooldownUntil }
  );

  // 3 个分组容器 + 1 个常驻「储备重置」区域
  assert.strictEqual(containerGrouped.children.length, 4, '应渲染 3 个分组容器和 1 个储备重置区域');
  const geminiHtml = containerGrouped.children[0].children.slice(1).map((r: any) => r.innerHTML).join('\n');
  const claudeHeaderHtml = containerGrouped.children[1].children[0].innerHTML;
  const claudeRowHtml = containerGrouped.children[1].children[1].innerHTML;
  const argonRowHtml = containerGrouped.children[2].children[1].innerHTML;
  const bankedEl = containerGrouped.children[3];

  assert.ok(geminiHtml.includes('99.17%') && geminiHtml.includes('100%') && !geminiHtml.includes('100.00%'));
  assert.ok(expectedWeek && geminiHtml.includes(expectedWeek.text) && geminiHtml.includes(`title="${expectedWeek.title}"`));
  assert.ok(expected5h && geminiHtml.includes(expected5h.text) && geminiHtml.includes(`title="${expected5h.title}"`));
  assert.ok(claudeHeaderHtml.includes('恢复'));
  assert.ok(expectedArgon && claudeRowHtml.includes(expectedArgon.text));
  assert.ok(expectedArgon && argonRowHtml.includes(expectedArgon.text));
  assert.strictEqual(bankedEl.getAttribute('data-banked-reset-state'), 'empty');
  console.log('✓ 用例 6 通过: renderQuotaBars 分组路径（Gemini / Claude / Argon）完整渲染刷新时间且无回归');

  // 7. 业务集成测试：非分组路径保持 "重置于:" 原样不变，且 modelId 特殊字符被转义
  const containerUngrouped = makeElement('quotaBars-acc-ag-reset');
  renderQuotaBars(
    containerUngrouped,
    [
      {
        modelId: 'Model <script> & "test"',
        remainingFraction: 0.75,
        remainPercent: 75,
        resetTime: future5h.toISOString(),
      },
    ],
    {}
  );
  const ungroupedHtml = containerUngrouped.children[0].innerHTML;
  assert.ok(ungroupedHtml.includes('重置于: '));
  assert.ok(!ungroupedHtml.includes('<script>') && ungroupedHtml.includes('&lt;script&gt; &amp; &quot;test&quot;'));
  console.log('✓ 用例 7 通过: 非分组路径保持“重置于:”原样输出且 HTML 特殊字符已安全转义');

  console.log('\n>>> quotaResetDisplay 全部局部测试用例绿灯通过！ <<<');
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
