// dashboardSessionStats.test.ts: 针对请求日志按会话消耗汇总纯逻辑的局部自动化单元测试
// 运行命令: npx tsx frontend/src/ui/__tests__/dashboardSessionStats.test.ts

import assert from 'node:assert';

const originalWindow = (globalThis as any).window;
const originalDocument = (globalThis as any).document;
const originalLocalStorage = (globalThis as any).localStorage;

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
if (typeof (globalThis as any).document === 'undefined') {
  (globalThis as any).document = {
    querySelector: () => null,
    getElementById: () => null,
  };
}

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
  const {
    formatSessionCost,
    computeCacheHitRate,
    computeInMemorySessionSummaries,
    mergeSessionSummary,
    resolveFocusedSessionId,
    buildSessionTooltip,
    computeRowSessionProgressMap,
    buildRowProgressTooltip,
  } = await import('../dashboardSessionStats');

  console.log('=== 开始运行 dashboardSessionStats 局部单元测试 ===\n');

  try {
    // 1. 金额分级精度格式化
    assert.strictEqual(formatSessionCost(0), '$0.0000');
    assert.strictEqual(formatSessionCost(-1), '$0.0000');
    assert.strictEqual(formatSessionCost(0.000042), '$0.000042');
    assert.strictEqual(formatSessionCost(0.0001), '$0.0001');
    assert.strictEqual(formatSessionCost(1.28456), '$1.2846');
    console.log('✓ 测试 1 通过: formatSessionCost 分级精度正确');

    // 2. 缓存命中率计算与钳位
    assert.strictEqual(computeCacheHitRate(0, 100), 0);
    assert.strictEqual(computeCacheHitRate(1000, 0), 0);
    assert.strictEqual(computeCacheHitRate(1000, 958), 95.8);
    assert.strictEqual(computeCacheHitRate(1000, 1500), 100);
    console.log('✓ 测试 2 通过: computeCacheHitRate 边界钳位正确');

    // 3. 内存兜底聚合
    const logs = [
      { sessionId: 'acc:ag:533b97a8', statusCode: 200, inTokens: 100000, outTokens: 500, cachedTokens: 90000, cost: 0.04, cacheStatus: 'HIT', timestamp: '12/26 09:40:00' },
      { sessionId: 'acc:ag:533b97a8', statusCode: 500, inTokens: 20000, outTokens: 100, cachedTokens: 0, cost: 0.01, cacheStatus: 'MISS', isCompact: true, timestamp: '12/26 09:45:00' },
      { sessionId: 'acc:ag:265d8e84', statusCode: 200, inTokens: 50000, outTokens: 2000, cachedTokens: 40000, cost: 0.03, cacheStatus: 'HIT', timestamp: '12/26 09:48:00' },
      { sessionId: '-', statusCode: 200, inTokens: 100, outTokens: 10, cachedTokens: 0, cost: 0.001, timestamp: '12/26 09:49:00' },
      { sessionId: '', statusCode: 200, inTokens: 100, outTokens: 10, cachedTokens: 0, cost: 0.001, timestamp: '12/26 09:49:01' },
    ];
    const mem = computeInMemorySessionSummaries(logs);
    assert.deepStrictEqual(Object.keys(mem).sort(), ['acc:ag:265d8e84', 'acc:ag:533b97a8']);
    const s1 = mem['acc:ag:533b97a8'];
    assert.strictEqual(s1.requestCount, 2);
    assert.strictEqual(s1.successCount, 1);
    assert.strictEqual(s1.errorCount, 1);
    assert.strictEqual(s1.hitCount, 1);
    assert.strictEqual(s1.compactCount, 1);
    assert.strictEqual(s1.inTokens, 120000);
    assert.strictEqual(s1.outTokens, 600);
    assert.strictEqual(s1.totalTokens, 120600);
    assert.strictEqual(s1.cachedTokens, 90000);
    assert.strictEqual(s1.totalCost, 0.05);
    assert.strictEqual(s1.firstTimestamp, '12/26 09:40:00');
    assert.strictEqual(s1.lastTimestamp, '12/26 09:45:00');
    assert.strictEqual(s1.source, 'window');
    console.log('✓ 测试 3 通过: computeInMemorySessionSummaries 聚合与过滤无效会话 ID 正确');

    // 4. DB 与内存合并防低估策略
    const fullDb = { ...s1, requestCount: 10, totalTokens: 900000, cachedTokens: 800000, totalCost: 0.42, inputCost: 0.2, outputCost: 0.1, cachedCost: 0.12 };
    const m1 = mergeSessionSummary(fullDb, s1, 'db_30d');
    assert.strictEqual(m1.needsRetry, false);
    assert.strictEqual(m1.summary?.source, 'db_30d');
    assert.strictEqual(m1.summary?.requestCount, 10);

    const laggingDb = { ...s1, requestCount: 1, totalTokens: 100500 };
    const m2 = mergeSessionSummary(laggingDb, s1, 'db_30d');
    assert.strictEqual(m2.needsRetry, true);
    assert.strictEqual(m2.summary?.source, 'window');
    assert.strictEqual(m2.summary?.requestCount, 2);

    const m3 = mergeSessionSummary(null, s1, 'db_30d');
    assert.strictEqual(m3.needsRetry, true);
    assert.strictEqual(m3.summary?.source, 'window');
    console.log('✓ 测试 4 通过: mergeSessionSummary 防低估与补拉判定正确');

    // 5. 聚焦会话判定与 Tooltip 文案
    assert.strictEqual(resolveFocusedSessionId('acc:ag:265d8e84', logs, ''), 'acc:ag:265d8e84');
    assert.strictEqual(resolveFocusedSessionId('', logs, '533b'), '');
    assert.strictEqual(resolveFocusedSessionId('', [logs[0], logs[1]], '533b'), 'acc:ag:533b97a8');
    assert.strictEqual(resolveFocusedSessionId('', [logs[0], logs[1]], ''), '');
    const tip = buildSessionTooltip(m1.summary!, true);
    assert.ok(tip.includes('近30天全会话累计'));
    assert.ok(tip.includes('$0.4200'));
    assert.ok(tip.includes('900,000'));
    console.log('✓ 测试 5 通过: resolveFocusedSessionId 与 buildSessionTooltip 正确');

    // 6. 逐行累计进度倒推：同会话递进扣减、多会话隔离与异常数据钳位
    const progressLogs = [
      { id: 'r118', sessionId: 'acc:ag:62957393', inTokens: 82544, outTokens: 42, cachedTokens: 79490, cost: 0.021747, cacheStatus: 'HIT' },
      { id: 'r66', sessionId: 'acc:ag:533b97a8', inTokens: 338641, outTokens: 2458, cachedTokens: 334916, cost: 0.097826, cacheStatus: 'HIT' },
      { id: 'r117', sessionId: 'acc:ag:62957393', inTokens: 81528, outTokens: 34, cachedTokens: 78593, cost: 0.021135, cacheStatus: 'HIT' },
      { id: 'r116', sessionId: 'acc:ag:62957393', inTokens: 78584, outTokens: 163, cachedTokens: 75755, cost: 0.022264, cacheStatus: 'HIT' },
    ];
    const summaryMap: Record<string, any> = {
      'acc:ag:62957393': {
        sessionId: 'acc:ag:62957393', requestCount: 118, successCount: 118, errorCount: 0, hitCount: 110, compactCount: 0,
        inTokens: 33000000, outTokens: 136500, totalTokens: 33136500, cachedTokens: 30393000,
        totalCost: 8.7438, inputCost: 2.0, outputCost: 0.5, cachedCost: 6.2438,
        firstTimestamp: '12/25 10:00:00', lastTimestamp: '12/26 10:09:54', source: 'db_30d',
      },
      'acc:ag:533b97a8': {
        sessionId: 'acc:ag:533b97a8', requestCount: 66, successCount: 66, errorCount: 0, hitCount: 62, compactCount: 0,
        inTokens: 13500000, outTokens: 188500, totalTokens: 13688500, cachedTokens: 12592500,
        totalCost: 4.3963, inputCost: 1.0, outputCost: 0.4, cachedCost: 2.9963,
        firstTimestamp: '12/25 12:00:00', lastTimestamp: '12/26 10:09:30', source: 'db_30d',
      },
    };
    const { byId, byRef } = computeRowSessionProgressMap(progressLogs, (sid) => summaryMap[sid] || null);
    const p118 = byId.get('r118')!;
    const p117 = byId.get('r117')!;
    const p116 = byId.get('r116')!;
    const p66 = byId.get('r66')!;
    assert.strictEqual(p118.seqIndex, 118);
    assert.strictEqual(p118.cumCost, 8.7438);
    assert.strictEqual(p118.cumTotalTokens, 33136500);
    assert.strictEqual(p117.seqIndex, 117);
    assert.strictEqual(p117.cumCost, 8.722053);
    assert.strictEqual(p117.cumInTokens, 33000000 - 82544);
    assert.strictEqual(p117.cumCachedTokens, 30393000 - 79490);
    assert.strictEqual(p116.seqIndex, 116);
    assert.strictEqual(p116.cumCost, 8.700918);
    assert.strictEqual(p116.cumHitCount, 108);
    // 多会话互不串值
    assert.strictEqual(p66.seqIndex, 66);
    assert.strictEqual(p66.cumCost, 4.3963);
    assert.strictEqual(byRef.get(progressLogs[0]), p118);

    // 异常数据钳位保护
    const overDeductLogs = [
      { id: 'x1', sessionId: 'acc:ag:tiny', inTokens: 500, outTokens: 50, cachedTokens: 600, cost: 2, cacheStatus: 'HIT' },
      { id: 'x2', sessionId: 'acc:ag:tiny', inTokens: 500, outTokens: 50, cachedTokens: 100, cost: 2, cacheStatus: 'HIT' },
    ];
    const tinySummary = {
      ...summaryMap['acc:ag:62957393'],
      sessionId: 'acc:ag:tiny', requestCount: 1, inTokens: 100, outTokens: 10, totalTokens: 110, cachedTokens: 200, totalCost: 1, hitCount: 0,
    };
    const { byId: clamped } = computeRowSessionProgressMap(overDeductLogs, () => tinySummary);
    assert.strictEqual(clamped.get('x1')!.cumCachedTokens, 100); // cachedTokens <= cumInTokens
    assert.strictEqual(clamped.get('x2')!.seqIndex, 1);
    assert.strictEqual(clamped.get('x2')!.cumCost, 0);
    assert.strictEqual(clamped.get('x2')!.cumTotalTokens, 0);

    const rowTip = buildRowProgressTooltip(p117, true);
    assert.ok(rowTip.includes('截至本条请求进度（第 117 / 118 次）'));
    assert.ok(rowTip.includes('$8.7221'));
    assert.ok(rowTip.includes('近30天全会话累计'));
    assert.ok(rowTip.includes('$8.7438'));
    console.log('✓ 测试 6 通过: computeRowSessionProgressMap 递进扣减、隔离与钳位及 Tooltip 正确');

    console.log('\n🎉 dashboardSessionStats 全部局部单元测试绿灯通过！\n');
  } finally {
    while (cleanups.length > 0) {
      cleanups.pop()?.();
    }
  }
}

runTests().catch((err) => {
  console.error('测试运行异常:', err);
  process.exit(1);
});
