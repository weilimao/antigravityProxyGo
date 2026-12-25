import test from 'node:test';
import assert from 'node:assert/strict';
import { build } from 'esbuild';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const frontendRoot = path.resolve(__dirname, '..');
const tmpDir = mkdtempSync(path.join(tmpdir(), 'banked-reset-utils-test-'));
const outfile = path.join(tmpDir, 'bankedResetUtils.mjs');
const sectionOutfile = path.join(tmpDir, 'bankedResetSection.mjs');

let utils;
let sectionMod;
const openedModalCalls = [];

test.before(async () => {
    await build({
        entryPoints: [path.join(frontendRoot, 'src/ui/bankedResetUtils.ts')],
        bundle: true,
        format: 'esm',
        platform: 'node',
        outfile,
    });
    await build({
        entryPoints: [path.join(frontendRoot, 'src/ui/bankedResetSection.ts')],
        bundle: true,
        format: 'esm',
        platform: 'node',
        outfile: sectionOutfile,
        plugins: [
            {
                name: 'stub-ui-deps',
                setup(pluginBuild) {
                    pluginBuild.onResolve({ filter: /^\.\/bankedResetModal$/ }, () => ({
                        path: 'stub:bankedResetModal',
                        namespace: 'stub',
                    }));
                    pluginBuild.onResolve({ filter: /^\.\/accountCardHelpers$/ }, () => ({
                        path: 'stub:accountCardHelpers',
                        namespace: 'stub',
                    }));
                    pluginBuild.onLoad({ filter: /^stub:bankedResetModal$/, namespace: 'stub' }, () => ({
                        contents: `
                            export function openBankedResetModal(opts) {
                                if (Array.isArray(globalThis.__testOpenedBankedResetModals)) {
                                    globalThis.__testOpenedBankedResetModals.push(opts);
                                }
                            }
                        `,
                        loader: 'js',
                    }));
                    pluginBuild.onLoad({ filter: /^stub:accountCardHelpers$/, namespace: 'stub' }, () => ({
                        contents: `
                            export function escapeHtml(str) {
                                return String(str ?? '')
                                    .replace(/&/g, '&amp;')
                                    .replace(/</g, '&lt;')
                                    .replace(/>/g, '&gt;')
                                    .replace(/"/g, '&quot;')
                                    .replace(/'/g, '&#39;');
                            }
                        `,
                        loader: 'js',
                    }));
                },
            },
        ],
    });
    globalThis.__testOpenedBankedResetModals = openedModalCalls;
    utils = await import(pathToFileURL(outfile).href);
    sectionMod = await import(pathToFileURL(sectionOutfile).href);
});

test.after(() => {
    delete globalThis.__testOpenedBankedResetModals;
    rmSync(tmpDir, { recursive: true, force: true });
});

test('sortBankedResets & getTotalBankedResetCount & findNextClaimableReset', () => {
    const input = [
        { resetId: 'zero-item', remainingCount: 0, claimable: true, expireTime: '2026-12-26T00:00:00Z' },
        { resetId: 'no-exp', remainingCount: 2, claimable: true },
        { resetId: 'later-locked', remainingCount: 1, claimable: false, expireTime: '2027-01-05T00:00:00Z', ineligibleReason: 'USAGE_BELOW_THRESHOLD' },
        { resetId: 'soonest-claimable', remainingCount: 1, claimable: true, expireTime: '2026-12-27T00:00:00Z', bucketIds: ['gemini-weekly', 'gemini-5h'] },
    ];

    const sorted = utils.sortBankedResets(input);
    assert.equal(sorted.length, 3);
    assert.deepEqual(sorted.map(x => x.resetId), ['soonest-claimable', 'later-locked', 'no-exp']);
    assert.equal(utils.getTotalBankedResetCount(input), 4);

    const next = utils.findNextClaimableReset(input);
    assert.equal(next?.resetId, 'soonest-claimable');
});

test('getCoveredBucketIdSet & getCoverageGroupNames', () => {
    const resets = [
        { resetId: 'r1', remainingCount: 1, claimable: true, bucketIds: ['gemini-weekly', 'gemini-5h'] },
    ];
    const buckets = [
        { bucketId: 'gemini-weekly', group: 'Gemini Models', remainingFraction: 0.1 },
        { bucketId: 'gemini-5h', group: 'Gemini Models', remainingFraction: 0.0 },
        { bucketId: 'claude-weekly', group: 'Claude and GPT models', remainingFraction: 0.5 },
    ];

    const covered = utils.getCoveredBucketIdSet(resets);
    assert.equal(covered.has('gemini-weekly'), true);
    assert.equal(covered.has('claude-weekly'), false);

    const groups = utils.getCoverageGroupNames(resets[0].bucketIds, buckets);
    assert.deepEqual(groups, ['Gemini Models']);
});

test('hasQuotaToSpare 边界判定 (20% 防浪费阈值)', () => {
    const bucketIds = ['gemini-weekly', 'gemini-5h'];

    // 全部 >= 0.2 -> 触发警示
    assert.equal(
        utils.hasQuotaToSpare(bucketIds, [
            { bucketId: 'gemini-weekly', remainingFraction: 0.2 },
            { bucketId: 'gemini-5h', remainingFraction: 0.85 },
        ]),
        true
    );

    // 任一桶低于 20% (19.99%) -> 不触发警示
    assert.equal(
        utils.hasQuotaToSpare(bucketIds, [
            { bucketId: 'gemini-weekly', remainingFraction: 0.9 },
            { bucketId: 'gemini-5h', remainingFraction: 0.1999 },
        ]),
        false
    );

    // 未匹配到桶时不误报
    assert.equal(utils.hasQuotaToSpare(['unknown-bucket'], [{ bucketId: 'gemini-weekly', remainingFraction: 0.9 }]), false);
});

test('formatBankedResetExpiry 48h 临期判定与文案格式', () => {
    const nowMs = Date.parse('2026-12-25T12:00:00Z');
    const soon = utils.formatBankedResetExpiry('2026-12-27T06:00:00Z', nowMs, true);
    assert.ok(soon);
    assert.equal(soon.isExpiringSoon, true);
    assert.equal(soon.daysLeft, 2);

    const far = utils.formatBankedResetExpiry('2027-01-05T12:00:00Z', nowMs, false);
    assert.ok(far);
    assert.equal(far.isExpiringSoon, false);
    assert.equal(far.daysLeft, 11);
    assert.equal(far.dateText, '2027-01-05');

    assert.equal(utils.formatBankedResetExpiry('', nowMs, true), null);
});

test('getIneligibleReasonText & generateIdempotentRequestId', () => {
    assert.match(utils.getIneligibleReasonText('USAGE_BELOW_THRESHOLD', true), /100%/);
    assert.match(utils.getIneligibleReasonText('PLAN_MANAGER_ONLY', true), /家庭方案管理员/);
    assert.match(utils.getIneligibleReasonText('PLAN_MANAGER_ONLY', false), /family plan manager/i);
    assert.match(utils.getIneligibleReasonText('UNKNOWN_REASON', false), /cannot be used/i);

    const id1 = utils.generateIdempotentRequestId();
    const id2 = utils.generateIdempotentRequestId();
    const uuidV4Re = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i;
    assert.match(id1, uuidV4Re);
    assert.match(id2, uuidV4Re);
    assert.notEqual(id1, id2);
});

test('resolveBankedResetCardSummary 三态判定 (empty / ineligible / claimable)', () => {
    const emptyFromNull = utils.resolveBankedResetCardSummary(null);
    assert.equal(emptyFromNull.state, 'empty');
    assert.equal(emptyFromNull.totalCount, 0);
    assert.equal(emptyFromNull.primaryReset, null);

    const emptyFromZero = utils.resolveBankedResetCardSummary([
        { resetId: 'zero-voucher', remainingCount: 0, claimable: true },
    ]);
    assert.equal(emptyFromZero.state, 'empty');
    assert.equal(emptyFromZero.totalCount, 0);

    const ineligible = utils.resolveBankedResetCardSummary([
        { resetId: 'locked-1', remainingCount: 2, claimable: false, ineligibleReason: 'USAGE_BELOW_THRESHOLD' },
    ]);
    assert.equal(ineligible.state, 'ineligible');
    assert.equal(ineligible.totalCount, 2);
    assert.equal(ineligible.primaryReset?.resetId, 'locked-1');
    assert.equal(ineligible.nextClaimable, null);

    const claimable = utils.resolveBankedResetCardSummary([
        { resetId: 'locked-soon', remainingCount: 1, claimable: false, expireTime: '2026-12-26T00:00:00Z' },
        { resetId: 'ok-voucher', remainingCount: 2, claimable: true, expireTime: '2026-12-28T00:00:00Z' },
    ]);
    assert.equal(claimable.state, 'claimable');
    assert.equal(claimable.totalCount, 3);
    assert.equal(claimable.nextClaimable?.resetId, 'ok-voucher');
    assert.equal(claimable.primaryReset?.resetId, 'ok-voucher');
});

test('renderBankedResetsSection 三态 DOM 渲染契约 (含 0 券常驻展示与禁用守卫)', () => {
    class MockElement {
        constructor(tagName) {
            this.tagName = String(tagName).toUpperCase();
            this.attrs = new Map();
            this.children = [];
            this.className = '';
            this.innerHTML = '';
            this.disabled = false;
            this.title = '';
            this.type = '';
            this.onclick = null;
        }
        setAttribute(k, v) {
            this.attrs.set(k, String(v));
        }
        getAttribute(k) {
            return this.attrs.has(k) ? this.attrs.get(k) : null;
        }
        appendChild(child) {
            this.children.push(child);
            return child;
        }
        findFirst(predicate) {
            if (predicate(this)) return this;
            for (const c of this.children) {
                const hit = c.findFirst(predicate);
                if (hit) return hit;
            }
            return null;
        }
        collectInnerHTML() {
            return [this.innerHTML, ...this.children.map(c => c.collectInnerHTML())].join(' ');
        }
    }

    const prevDocument = globalThis.document;
    globalThis.document = {
        createElement: (tag) => new MockElement(tag),
    };
    openedModalCalls.length = 0;

    try {
        // 1. empty 态：0 券必须常驻渲染，按钮禁用且无 onclick 处理器
        const emptyContainer = new MockElement('div');
        sectionMod.renderBankedResetsSection({
            containerEl: emptyContainer,
            accountId: 'acc-empty',
            accountEmail: 'empty@example.com',
            bankedResets: [],
            buckets: [{ bucketId: 'gemini-weekly', group: 'Gemini Models', remainingFraction: 0.9 }],
            isZH: true,
            dict: {},
            onAfterClaim: () => {},
        });
        const emptyCard = emptyContainer.findFirst(el => el.getAttribute('data-banked-resets-card') === 'acc-empty');
        assert.ok(emptyCard, '0 券时应常驻渲染储备重置卡片条');
        assert.equal(emptyCard.getAttribute('data-banked-reset-state'), 'empty');
        const emptyBtn = emptyCard.findFirst(el => el.getAttribute('data-banked-reset-btn') === 'acc-empty');
        assert.ok(emptyBtn);
        assert.equal(emptyBtn.disabled, true);
        assert.equal(emptyBtn.onclick, null);
        assert.equal(emptyBtn.getAttribute('data-banked-reset-state'), 'empty');
        const emptyHtml = emptyCard.collectInnerHTML();
        assert.match(emptyHtml, /储备重置/);
        assert.match(emptyHtml, /0 次/);
        assert.match(emptyHtml, /官方未发放/);

        // 2. ineligible 态：有券但受限，禁用按钮并展示不可用原因
        const lockedContainer = new MockElement('div');
        sectionMod.renderBankedResetsSection({
            containerEl: lockedContainer,
            accountId: 'acc-locked',
            accountEmail: 'locked@example.com',
            bankedResets: [
                {
                    resetId: 'voucher-locked',
                    remainingCount: 1,
                    claimable: false,
                    ineligibleReason: 'USAGE_BELOW_THRESHOLD',
                    bucketIds: ['gemini-weekly'],
                },
            ],
            buckets: [{ bucketId: 'gemini-weekly', group: 'Gemini Models', remainingFraction: 1.0 }],
            isZH: true,
            dict: {},
            onAfterClaim: () => {},
        });
        const lockedCard = lockedContainer.findFirst(el => el.getAttribute('data-banked-resets-card') === 'acc-locked');
        assert.ok(lockedCard);
        assert.equal(lockedCard.getAttribute('data-banked-reset-state'), 'ineligible');
        const lockedBtn = lockedCard.findFirst(el => el.getAttribute('data-banked-reset-btn') === 'acc-locked');
        assert.equal(lockedBtn.disabled, true);
        assert.equal(lockedBtn.onclick, null);
        assert.match(lockedCard.collectInnerHTML(), /100%/);

        // 3. claimable 态：按钮可点并触发二次确认弹窗
        const claimableContainer = new MockElement('div');
        sectionMod.renderBankedResetsSection({
            containerEl: claimableContainer,
            accountId: 'acc-ok',
            accountEmail: 'ok@example.com',
            bankedResets: [
                {
                    resetId: 'voucher-ok',
                    displayLabel: 'Holiday Reset',
                    remainingCount: 2,
                    claimable: true,
                    bucketIds: ['gemini-weekly', 'gemini-5h'],
                },
            ],
            buckets: [
                { bucketId: 'gemini-weekly', group: 'Gemini Models', remainingFraction: 0.5 },
                { bucketId: 'gemini-5h', group: 'Gemini Models', remainingFraction: 0.4 },
            ],
            isZH: true,
            dict: {},
            onAfterClaim: () => {},
        });
        const okCard = claimableContainer.findFirst(el => el.getAttribute('data-banked-resets-card') === 'acc-ok');
        assert.ok(okCard);
        assert.equal(okCard.getAttribute('data-banked-reset-state'), 'claimable');
        const okBtn = okCard.findFirst(el => el.getAttribute('data-banked-reset-btn') === 'acc-ok');
        assert.equal(okBtn.disabled, false);
        assert.equal(typeof okBtn.onclick, 'function');
        okBtn.onclick();
        assert.equal(openedModalCalls.length, 1);
        assert.equal(openedModalCalls[0].accountId, 'acc-ok');
        assert.equal(openedModalCalls[0].totalAvailableCount, 2);
        assert.equal(openedModalCalls[0].quotaToSpare, true);
        assert.deepEqual(openedModalCalls[0].coverageGroups, ['Gemini Models']);
    } finally {
        if (prevDocument === undefined) {
            delete globalThis.document;
        } else {
            globalThis.document = prevDocument;
        }
    }
});
