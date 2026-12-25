import test from 'node:test';
import assert from 'node:assert/strict';
import { build } from 'esbuild';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));

async function loadBenchmarkStateModule() {
    const tmp = mkdtempSync(path.join(tmpdir(), 'bench-state-test-'));
    const outfile = path.join(tmp, 'dashboardBenchmarkState.mjs');
    try {
        await build({
            entryPoints: [path.join(__dirname, 'dashboardBenchmarkState.ts')],
            bundle: true,
            format: 'esm',
            platform: 'node',
            outfile,
            logLevel: 'silent',
        });
        const mod = await import(pathToFileURL(outfile).href);
        return { mod, cleanup: () => rmSync(tmp, { recursive: true, force: true }) };
    } catch (err) {
        rmSync(tmp, { recursive: true, force: true });
        throw err;
    }
}

// 与 dashboardBenchmark.ts 完全对齐的纯函数逻辑测试
function parseBenchmarkStatusCode(r) {
    if (r && typeof r.statusCode === 'number' && r.statusCode > 0) {
        return { code: r.statusCode, label: `${r.statusCode}`, text: `HTTP ${r.statusCode}` };
    }
    const err = String(r?.error || '');
    if (err) {
        const m = err.match(/(?:HTTP\s*|code\s*[:=]\s*)(\d{3})/i) || err.match(/\b([45]\d{2})\b/);
        if (m) {
            const num = parseInt(m[1], 10);
            return { code: num, label: `${num}`, text: `HTTP ${num}` };
        }
        if (/timeout|deadline exceeded/i.test(err)) {
            return { code: 504, label: '504', text: '504 (超时)' };
        }
    }
    return { code: 0, label: '', text: '' };
}

function computeMetricDisplay(r, isZh = true) {
    const st = r?.status || 'ok';
    const statusInfo = parseBenchmarkStatusCode(r);
    const colLabel = st === 'error' ? (isZh ? '状态' : 'Status') : (isZh ? '首帧' : 'TTFT');
    let ttftShown = '';
    let totalShown = '';
    let badgeLabel = '';

    if (st === 'pending') {
        ttftShown = isZh ? '测速中...' : 'running...';
        totalShown = '--';
    } else if (st === 'error') {
        badgeLabel = statusInfo.label || 'ERR';
        if (statusInfo.text) {
            ttftShown = `${statusInfo.text} (${isZh ? '失败' : 'fail'})`;
        } else {
            ttftShown = isZh ? '失败' : 'fail';
        }
        totalShown = '-';
    } else {
        ttftShown = `${r.ttftMs}ms`;
        totalShown = `${r.totalMs}ms`;
    }

    return { colLabel, ttftShown, totalShown, badgeLabel, statusInfo };
}

test('Case 1: 后端显式返回 statusCode=500 时的解析', () => {
    const res = parseBenchmarkStatusCode({
        model: 'test-model',
        status: 'error',
        statusCode: 500,
        error: 'HTTP 500: Internal Server Error'
    });
    assert.equal(res.code, 500);
    assert.equal(res.label, '500');
    assert.equal(res.text, 'HTTP 500');
});

test('Case 2: 存量旧记录无 statusCode 字段，从 error 正则回退提取 404', () => {
    const res = parseBenchmarkStatusCode({
        model: 'nvidia/deepseek',
        status: 'error',
        error: 'HTTP 404: {"error":{"message":"model not found"}}'
    });
    assert.equal(res.code, 404);
    assert.equal(res.label, '404');
    assert.equal(res.text, 'HTTP 404');
});

test('Case 3: 429 配额用尽 / 限流错误提取', () => {
    const res = parseBenchmarkStatusCode({
        model: 'workbuddy/ds',
        status: 'error',
        statusCode: 429,
        error: 'HTTP 429: Active accounts quota exhausted'
    });
    assert.equal(res.code, 429);
    assert.equal(res.label, '429');
    assert.equal(res.text, 'HTTP 429');
});

test('Case 4: 请求超时 (context deadline exceeded) 映射 504', () => {
    const res = parseBenchmarkStatusCode({
        model: 'slow-model',
        status: 'error',
        error: 'Post "http://127.0.0.1:18444/route": context deadline exceeded'
    });
    assert.equal(res.code, 504);
    assert.equal(res.label, '504');
    assert.equal(res.text, '504 (超时)');
});

test('Case 5: 成功状态 200 正常输出', () => {
    const res = parseBenchmarkStatusCode({
        model: 'fast-model',
        status: 'ok',
        statusCode: 200,
        ttftMs: 311,
        totalMs: 240
    });
    assert.equal(res.code, 200);
    assert.equal(res.label, '200');
    assert.equal(res.text, 'HTTP 200');
});

test('Case 6: 卡片第二行指标与 Badge 渲染计算 (中文环境 - 错误态)', () => {
    const metric = computeMetricDisplay({
        model: 'minimax',
        status: 'error',
        statusCode: 502,
        error: 'HTTP 502: Bad Gateway'
    }, true);
    assert.equal(metric.colLabel, '状态');
    assert.equal(metric.ttftShown, 'HTTP 502 (失败)');
    assert.equal(metric.totalShown, '-');
    assert.equal(metric.badgeLabel, '502');
});

test('Case 7: 卡片第二行指标与 Badge 渲染计算 (英文环境 - 错误态)', () => {
    const metric = computeMetricDisplay({
        model: 'minimax',
        status: 'error',
        statusCode: 401,
        error: 'HTTP 401: Unauthorized'
    }, false);
    assert.equal(metric.colLabel, 'Status');
    assert.equal(metric.ttftShown, 'HTTP 401 (fail)');
    assert.equal(metric.totalShown, '-');
    assert.equal(metric.badgeLabel, '401');
});

test('Case 8: 成功态正常渲染首帧与耗时 (不展示错误 Badge)', () => {
    const metric = computeMetricDisplay({
        model: 'minimax',
        status: 'ok',
        statusCode: 200,
        ttftMs: 598,
        totalMs: 70
    }, true);
    assert.equal(metric.colLabel, '首帧');
    assert.equal(metric.ttftShown, '598ms');
    assert.equal(metric.totalShown, '70ms');
    assert.equal(metric.badgeLabel, '');
});

test('Case 9: 保存新增模型后仅将新增模型置为 pendingModels，旧模型保留结果且不转圈', async (t) => {
    const { mod, cleanup } = await loadBenchmarkStateModule();
    t.after(cleanup);

    const oldData = {
        config: {
            enabled: true,
            models: ['old-fast', 'old-504'],
            intervalMinutes: 10,
            prompt: 'Hi',
            timeoutMs: 300000,
        },
        results: [
            { model: 'old-fast', ttftMs: 1200, totalMs: 320, status: 'ok', statusCode: 200 },
            { model: 'old-504', ttftMs: 0, totalMs: 0, status: 'error', statusCode: 504 },
        ],
        pendingModels: [],
        lastRun: '2026-12-25T17:18:15+08:00',
        running: false,
    };

    const payload = {
        enabled: true,
        models: ['old-fast', 'old-504', 'new-glm'],
        intervalMinutes: 10,
        prompt: 'Hi',
        timeoutMs: 300000,
    };

    const res = {
        success: true,
        config: payload,
        addedModels: ['new-glm'],
        results: oldData.results,
        pendingModels: ['new-glm'],
        lastRun: '2026-12-25T17:18:15+08:00',
        running: false,
    };

    const next = mod.buildSaveOptimisticState(oldData, payload, res);
    assert.deepEqual(next.pendingModels, ['new-glm']);
    assert.equal(next.running, false);
    assert.equal(next.lastRun, '2026-12-25T17:18:15+08:00');
    assert.equal(next.results.length, 2);

    const pendingSet = new Set(next.pendingModels);
    const retestingSet = new Set();
    assert.equal(mod.isModelCurrentlyTesting('new-glm', 'pending', pendingSet, retestingSet, next.running), true);
    assert.equal(mod.isModelCurrentlyTesting('old-fast', 'ok', pendingSet, retestingSet, next.running), false);
    assert.equal(mod.isModelCurrentlyTesting('old-504', 'error', pendingSet, retestingSet, next.running), false);
});

test('Case 10: 仅删除旧模型或修改参数（无新增模型）时不进入测速态且立即裁剪旧结果', async (t) => {
    const { mod, cleanup } = await loadBenchmarkStateModule();
    t.after(cleanup);

    const oldData = {
        config: { enabled: true, models: ['m1', 'm2'], intervalMinutes: 10, prompt: 'Hi', timeoutMs: 300000 },
        results: [
            { model: 'm1', ttftMs: 500, totalMs: 200, status: 'ok', statusCode: 200 },
            { model: 'm2', ttftMs: 800, totalMs: 300, status: 'ok', statusCode: 200 },
        ],
        pendingModels: [],
        lastRun: '2026-12-25T17:18:15+08:00',
        running: false,
    };

    const payload = { enabled: true, models: ['m1'], intervalMinutes: 15, prompt: 'Hi', timeoutMs: 60000 };
    const next = mod.buildSaveOptimisticState(oldData, payload, { success: true, config: payload });
    assert.deepEqual(next.pendingModels, []);
    assert.equal(next.running, false);
    assert.deepEqual(next.results.map((r) => r.model), ['m1']);
});

test('Case 11: 清空全部模型保存后立即回到空态，且单模型重测与增量测速并存互不干扰', async (t) => {
    const { mod, cleanup } = await loadBenchmarkStateModule();
    t.after(cleanup);

    const cleared = mod.buildSaveOptimisticState(
        { config: { models: ['m1'] }, results: [{ model: 'm1' }], pendingModels: ['m1'], running: true },
        { enabled: true, models: [], intervalMinutes: 10, prompt: 'Hi', timeoutMs: 30000 },
        { success: true, config: { models: [] }, lastRun: '' }
    );
    assert.deepEqual(cleared.results, []);
    assert.deepEqual(cleared.pendingModels, []);
    assert.equal(cleared.running, false);

    // 增量测 new-a 时，用户点击重测 old-b 两者都应处于测速中，未点的 old-c 不转圈
    const pendingSet = new Set(['new-a']);
    const retestingSet = new Set(['old-b']);
    assert.equal(mod.isModelCurrentlyTesting('new-a', 'pending', pendingSet, retestingSet, false), true);
    assert.equal(mod.isModelCurrentlyTesting('old-b', 'ok', pendingSet, retestingSet, false), true);
    assert.equal(mod.isModelCurrentlyTesting('old-c', 'ok', pendingSet, retestingSet, false), false);
});
