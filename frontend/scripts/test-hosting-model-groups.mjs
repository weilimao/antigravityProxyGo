import test from 'node:test';
import assert from 'node:assert/strict';
import { build } from 'esbuild';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const frontendRoot = path.resolve(__dirname, '..');
const tmpDir = mkdtempSync(path.join(tmpdir(), 'hosting-model-groups-test-'));
const outfile = path.join(tmpDir, 'hostingModelGroups.mjs');

let mod;

test.before(async () => {
  await build({
    entryPoints: [path.join(frontendRoot, 'src/ui/hostingModelGroups.ts')],
    bundle: true,
    format: 'esm',
    platform: 'node',
    outfile,
  });
  mod = await import(pathToFileURL(outfile).href);
});

test.after(() => {
  rmSync(tmpDir, { recursive: true, force: true });
});

test('buildHostingMenuModel uses catalog groups and orders thinking levels', () => {
  const catalog = {
    defaultModelId: 'MODEL_PLACEHOLDER_M532',
    models: [
      { label: 'Gemini Helium (Extra High)', modelId: 'MODEL_PLACEHOLDER_M559', tagTitle: 'New' },
      { label: 'Orchestrator (Neon)', modelId: 'MODEL_PLACEHOLDER_M537', tagTitle: 'New', isOrchestratorPreset: true },
    ],
    groups: [
      {
        groupKey: 'gemini-helium',
        displayName: 'Gemini Helium',
        tagTitle: 'New',
        variants: [
          { modelId: 'MODEL_PLACEHOLDER_M559', label: 'Gemini Helium (XHigh)', thinkingSuffix: 'xhigh', thinkingDisplayName: 'Extra High' },
          { modelId: 'MODEL_PLACEHOLDER_M558', label: 'Gemini Helium (Low)', thinkingSuffix: 'low', thinkingDisplayName: 'Low' },
          { modelId: 'MODEL_PLACEHOLDER_M556', label: 'Gemini Helium (High)', thinkingSuffix: 'high', thinkingDisplayName: 'High' },
          { modelId: 'MODEL_PLACEHOLDER_M557', label: 'Gemini Helium (Medium)', thinkingSuffix: 'medium', thinkingDisplayName: 'Medium' },
        ],
      },
    ],
    ungrouped: [],
    orchestrator: {
      executorModelId: 'MODEL_PLACEHOLDER_M669',
      executorLabel: 'Gemini Helium (Orchestrator)',
      presets: [
        { label: 'Orchestrator (Neon)', modelId: 'MODEL_PLACEHOLDER_M537', tagTitle: 'New', isOrchestratorPreset: true },
      ],
      planners: [
        {
          groupKey: 'claude-opus-5-5',
          displayName: 'Claude Opus 5.5',
          variants: [
            { modelId: 'MODEL_PLACEHOLDER_M402', label: 'Claude Opus 5.5 (High)', thinkingSuffix: 'high', thinkingDisplayName: 'High' },
            { modelId: 'MODEL_PLACEHOLDER_M400', label: 'Claude Opus 5.5 (Low)', thinkingSuffix: 'low', thinkingDisplayName: 'Low' },
          ],
        },
      ],
      source: 'presets+groups',
    },
  };

  const menu = mod.buildHostingMenuModel(catalog.models, catalog);
  assert.equal(menu.groups.length, 1);
  assert.deepEqual(
    menu.groups[0].variants.map((v) => v.thinkingDisplayName),
    ['Low', 'Medium', 'High', 'Extra High']
  );
  assert.equal(menu.groups[0].defaultVariantId, 'MODEL_PLACEHOLDER_M557');
  assert.deepEqual(
    menu.orchestrator.planners[0].variants.map((v) => v.thinkingDisplayName),
    ['Low', 'High']
  );

  // Standard selection hides placeholder enum from label
  const stdDisplay = mod.resolveHostingModelDisplay('MODEL_PLACEHOLDER_M559', '', menu, 'Default');
  assert.equal(stdDisplay.mode, 'standard');
  assert.equal(stdDisplay.label, 'Gemini Helium · Extra High');
  assert.ok(!stdDisplay.label.includes('MODEL_PLACEHOLDER_'));
  assert.ok(stdDisplay.title.includes('MODEL_PLACEHOLDER_M559'));

  // Orchestrator preset
  const presetDisplay = mod.resolveHostingModelDisplay('MODEL_PLACEHOLDER_M537', '', menu, 'Default');
  assert.equal(presetDisplay.mode, 'orchestrator-preset');
  assert.equal(presetDisplay.label, 'Orchestrator · Neon');

  // Custom Orchestrator combo
  const customDisplay = mod.resolveHostingModelDisplay('MODEL_PLACEHOLDER_M402', 'MODEL_PLACEHOLDER_M669', menu, 'Default');
  assert.equal(customDisplay.mode, 'orchestrator-custom');
  assert.equal(customDisplay.label, 'Orchestrator · Claude Opus 5.5 · High');
  assert.ok(customDisplay.title.includes('MODEL_PLACEHOLDER_M669'));
  assert.equal(mod.resolveOrchestratorSummary('MODEL_PLACEHOLDER_M402', 'MODEL_PLACEHOLDER_M669', menu), 'Claude Opus 5.5 High');

  // Legacy modelId preserved cleanly
  const legacyDisplay = mod.resolveHostingModelDisplay('MODEL_REMOVED_999', '', menu, 'Default');
  assert.equal(legacyDisplay.mode, 'legacy');
  assert.equal(legacyDisplay.label, 'MODEL_REMOVED_999');

  // Empty modelId falls back to defaultLabel
  const defDisplay = mod.resolveHostingModelDisplay('', '', menu, '跟随客户端默认推荐模型');
  assert.equal(defDisplay.mode, 'default');
  assert.equal(defDisplay.label, '跟随客户端默认推荐模型');
});

test('buildHostingMenuModel falls back gracefully when catalog is absent', () => {
  const flatModels = [
    { label: 'Gemini Neon (High) (MODEL_PLACEHOLDER_M532)', modelId: 'MODEL_PLACEHOLDER_M532' },
    { label: 'Gemini Neon (Low)', modelId: 'MODEL_PLACEHOLDER_M534' },
    { label: 'Orchestrator (Carbon)', modelId: 'MODEL_PLACEHOLDER_M667' },
    { label: 'Custom Solo Model', modelId: 'MODEL_SOLO' },
  ];

  const menu = mod.buildHostingMenuModel(flatModels, null);
  assert.equal(menu.groups.length, 1);
  assert.equal(menu.groups[0].displayName, 'Gemini Neon');
  assert.deepEqual(menu.groups[0].variants.map((v) => v.thinkingDisplayName), ['Low', 'High']);
  assert.equal(menu.orchestrator.presets.length, 1);
  assert.equal(menu.orchestrator.presets[0].label, 'Orchestrator (Carbon)');
  assert.equal(menu.ungrouped.length, 1);
  assert.equal(menu.ungrouped[0].modelId, 'MODEL_SOLO');
});
