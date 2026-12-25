/**
 * dashboardBenchmarkState.ts: 模型测速配置保存后的前端状态归并纯函数模块。
 *
 * 与 dashboardBenchmark.ts 解耦，供生产渲染与单元测试共同复用：
 * 1. 计算本次保存新增的模型列表（去空、去重、保序）；
 * 2. 构造保存成功后的最新 benchmarkData（仅将新增及原本在测模型置为 pendingModels，
 *    不把未改动的旧模型置为转圈态，也不强制覆盖 running/lastRun）；
 * 3. 精准判定单张模型卡片是否处于探测中。
 */

export interface BenchmarkSavePayload {
    enabled: boolean;
    models: string[];
    intervalMinutes: number;
    prompt: string;
    timeoutMs: number;
}

export interface BenchmarkSaveResponse {
    success?: boolean;
    config?: Partial<BenchmarkSavePayload>;
    addedModels?: string[];
    results?: any[];
    pendingModels?: string[];
    lastRun?: string;
    running?: boolean;
}

/** 计算新配置相对旧配置新增的模型列表（去空、去重、保序）。 */
export function diffAddedModels(oldModels: string[], newModels: string[]): string[] {
    const oldSet = new Set(
        (Array.isArray(oldModels) ? oldModels : [])
            .map((m) => String(m || '').trim())
            .filter(Boolean)
    );
    const seen = new Set<string>();
    const added: string[] = [];
    for (const raw of Array.isArray(newModels) ? newModels : []) {
        const m = String(raw || '').trim();
        if (!m || oldSet.has(m) || seen.has(m)) continue;
        seen.add(m);
        added.push(m);
    }
    return added;
}

/** 归并配置保存成功后的本地卡片状态，仅对新增模型进入测速态，原有模型保持现状。 */
export function buildSaveOptimisticState(
    oldData: any,
    payload: BenchmarkSavePayload,
    res: BenchmarkSaveResponse | null | undefined
): any {
    const prev = oldData || {};
    const nextConfig = {
        ...payload,
        ...(res?.config || {}),
    };
    const nextModels: string[] = Array.isArray(nextConfig.models)
        ? nextConfig.models
        : (Array.isArray(payload.models) ? payload.models : []);
    const modelSet = new Set<string>(nextModels);

    if (nextModels.length === 0) {
        return {
            ...prev,
            config: { ...nextConfig, models: [] },
            results: [],
            pendingModels: [],
            lastRun: res?.lastRun ?? '',
            running: false,
        };
    }

    const oldModels: string[] = Array.isArray(prev?.config?.models) ? prev.config.models : [];
    const addedModels: string[] = Array.isArray(res?.addedModels)
        ? res.addedModels
        : diffAddedModels(oldModels, nextModels);

    const nextResults = Array.isArray(res?.results)
        ? res.results
        : (Array.isArray(prev.results)
            ? prev.results.filter((r: any) => r && modelSet.has(r.model))
            : []);

    let nextPending: string[];
    if (Array.isArray(res?.pendingModels)) {
        nextPending = res.pendingModels.filter((m) => modelSet.has(m));
    } else {
        const prevPending: string[] = Array.isArray(prev.pendingModels)
            ? prev.pendingModels.filter((m: string) => modelSet.has(m))
            : [];
        nextPending = Array.from(new Set([...prevPending, ...addedModels]));
    }

    return {
        ...prev,
        config: { ...nextConfig, models: nextModels },
        results: nextResults,
        pendingModels: nextPending,
        lastRun: res?.lastRun !== undefined ? res.lastRun : prev.lastRun,
        running: typeof res?.running === 'boolean' ? res.running : !!prev.running,
    };
}

/** 精准判定单个模型卡片是否正处于探测中（支持全量/增量/单模型并发互不干扰）。 */
export function isModelCurrentlyTesting(
    model: string,
    status: string,
    pendingSet: Set<string>,
    retestingSet: Set<string>,
    globalRunning: boolean
): boolean {
    if (pendingSet.has(model) || retestingSet.has(model)) {
        return true;
    }
    return pendingSet.size === 0 && globalRunning && status === 'pending';
}
