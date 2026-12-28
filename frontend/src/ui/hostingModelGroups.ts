import type { ModelCatalog, ModelGroup, ModelOption, ModelVariant, OrchestratorCatalog } from '../types/hosting';

export interface HostingMenuModel {
  defaultModelId: string;
  groups: ModelGroup[];
  ungrouped: ModelOption[];
  orchestrator: OrchestratorCatalog;
  flatModels: ModelOption[];
}

export interface HostingModelDisplay {
  label: string;
  title: string;
  mode: 'default' | 'standard' | 'orchestrator-preset' | 'orchestrator-custom' | 'legacy';
  tagTitle?: string;
  groupKey?: string;
  effortLabel?: string;
}

const THINKING_ORDER: Record<string, number> = {
  low: 1,
  medium: 2,
  high: 3,
  xhigh: 4,
  'extra high': 4,
  max: 5,
};

const LABEL_EFFORT_RE = /^(.*?)\s*\((Low|Medium|High|Extra High|XHigh|Max)\)\s*$/i;
const PLACEHOLDER_SUFFIX_RE = /\s*\(MODEL_PLACEHOLDER_[^)]+\)\s*$/i;

export function stripPlaceholderEnum(raw: string): string {
  return (raw || '').replace(PLACEHOLDER_SUFFIX_RE, '').trim();
}

function normalizeEffortDisplay(raw: string): { suffix: string; display: string } {
  const s = (raw || '').trim().toLowerCase();
  if (s === 'xhigh' || s === 'extra high') {
    return { suffix: 'xhigh', display: 'Extra High' };
  }
  if (s === 'low') return { suffix: 'low', display: 'Low' };
  if (s === 'medium') return { suffix: 'medium', display: 'Medium' };
  if (s === 'high') return { suffix: 'high', display: 'High' };
  if (s === 'max') return { suffix: 'max', display: 'Max' };
  const trimmed = (raw || '').trim();
  return { suffix: s, display: trimmed || raw };
}

function sortVariants(variants: ModelVariant[]): ModelVariant[] {
  return [...variants].sort((a, b) => {
    const oa = THINKING_ORDER[a.thinkingSuffix.toLowerCase()] ?? THINKING_ORDER[a.thinkingDisplayName.toLowerCase()] ?? 99;
    const ob = THINKING_ORDER[b.thinkingSuffix.toLowerCase()] ?? THINKING_ORDER[b.thinkingDisplayName.toLowerCase()] ?? 99;
    if (oa !== ob) return oa - ob;
    return a.thinkingDisplayName.localeCompare(b.thinkingDisplayName);
  });
}

function isPresetOrchestrator(opt: ModelOption): boolean {
  if (opt.isOrchestratorPreset) return true;
  if ((opt.modelKey || '').toLowerCase().includes('orchestrator')) return true;
  return opt.label.trim().toLowerCase().startsWith('orchestrator');
}

function pickDefaultVariantID(variants: ModelVariant[], defaultModelID: string): string {
  const med = variants.find((v) => v.thinkingSuffix.toLowerCase() === 'medium');
  if (med) return med.modelId;
  if (defaultModelID) {
    const def = variants.find((v) => v.modelId === defaultModelID);
    if (def) return def.modelId;
  }
  return variants[0]?.modelId || '';
}

function inferGroupsFromFlatModels(models: ModelOption[]): HostingMenuModel {
  const groupMap = new Map<string, ModelGroup>();
  const groupOrder: string[] = [];
  const ungrouped: ModelOption[] = [];
  const presets: ModelOption[] = [];

  for (const rawOpt of models || []) {
    const cleanLabel = stripPlaceholderEnum(rawOpt.label);
    const opt: ModelOption = { ...rawOpt, label: cleanLabel };
    if (isPresetOrchestrator(opt)) {
      presets.push({ ...opt, isOrchestratorPreset: true });
      continue;
    }

    const match = cleanLabel.match(LABEL_EFFORT_RE);
    if (!match) {
      ungrouped.push(opt);
      continue;
    }

    const displayName = match[1].trim();
    const groupKey = displayName.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');
    const effort = normalizeEffortDisplay(match[2]);
    const variant: ModelVariant = {
      modelId: opt.modelId,
      alias: opt.alias,
      modelKey: opt.modelKey,
      label: cleanLabel,
      thinkingSuffix: effort.suffix,
      thinkingDisplayName: effort.display,
      thinkingLevel: opt.thinkingLevel,
      tagTitle: opt.tagTitle,
      tagDescription: opt.tagDescription,
    };

    const existing = groupMap.get(groupKey);
    if (existing) {
      existing.variants.push(variant);
      if (!existing.tagTitle && opt.tagTitle) existing.tagTitle = opt.tagTitle;
      if (!existing.tagDescription && opt.tagDescription) existing.tagDescription = opt.tagDescription;
    } else {
      groupMap.set(groupKey, {
        groupKey,
        displayName,
        tagTitle: opt.tagTitle,
        tagDescription: opt.tagDescription,
        variants: [variant],
      });
      groupOrder.push(groupKey);
    }
  }

  const groups: ModelGroup[] = groupOrder.map((k) => {
    const g = groupMap.get(k)!;
    const sorted = sortVariants(g.variants);
    return {
      ...g,
      variants: sorted,
      defaultVariantId: pickDefaultVariantID(sorted, ''),
    };
  });

  return {
    defaultModelId: models[0]?.modelId || '',
    groups,
    ungrouped,
    orchestrator: {
      presets,
      planners: [],
      defaultPlannerModelId: presets[0]?.modelId || '',
      source: 'presets',
    },
    flatModels: (models || []).map((m) => ({ ...m, label: stripPlaceholderEnum(m.label) })),
  };
}

/**
 * 将后端返回的 ModelCatalog（或兼容旧版扁平 ModelOption[]）整理为三级菜单数据结构。
 */
export function buildHostingMenuModel(models: ModelOption[], catalog?: ModelCatalog | null): HostingMenuModel {
  if (!catalog || (!catalog.groups?.length && !catalog.orchestrator?.presets?.length && !catalog.ungrouped?.length)) {
    return inferGroupsFromFlatModels(models || []);
  }

  const cleanGroups = (catalog.groups || []).map((g) => {
    const sorted = sortVariants(g.variants || []);
    return {
      ...g,
      variants: sorted,
      defaultVariantId: g.defaultVariantId || pickDefaultVariantID(sorted, catalog.defaultModelId || ''),
    };
  });

  const cleanPlanners = (catalog.orchestrator?.planners || []).map((g) => {
    const sorted = sortVariants(g.variants || []);
    return {
      ...g,
      variants: sorted,
      defaultVariantId: g.defaultVariantId || pickDefaultVariantID(sorted, ''),
    };
  });

  const cleanPresets = (catalog.orchestrator?.presets || []).map((p) => ({
    ...p,
    label: stripPlaceholderEnum(p.label),
    isOrchestratorPreset: true,
  }));

  const cleanUngrouped = (catalog.ungrouped || []).map((u) => ({
    ...u,
    label: stripPlaceholderEnum(u.label),
  }));

  const flatSource = catalog.models?.length ? catalog.models : (models || []);

  return {
    defaultModelId: catalog.defaultModelId || flatSource[0]?.modelId || '',
    groups: cleanGroups,
    ungrouped: cleanUngrouped,
    orchestrator: {
      executorModelId: catalog.orchestrator?.executorModelId || '',
      executorLabel: catalog.orchestrator?.executorLabel || '',
      presets: cleanPresets,
      planners: cleanPlanners,
      defaultPlannerModelId: catalog.orchestrator?.defaultPlannerModelId || cleanPresets[0]?.modelId || '',
      source: catalog.orchestrator?.source || 'presets',
    },
    flatModels: flatSource.map((m) => ({ ...m, label: stripPlaceholderEnum(m.label) })),
  };
}

/**
 * 计算某个模型族行当前应展示的变体（若当前选中该族则返回选中档位，否则返回默认档位）。
 */
export function getGroupDisplayVariant(
  group: ModelGroup,
  activeModelId: string,
  activeMatchesGroupMode: boolean
): ModelVariant | null {
  if (activeMatchesGroupMode && activeModelId) {
    const active = group.variants.find((v) => v.modelId === activeModelId);
    if (active) return active;
  }
  if (group.defaultVariantId) {
    const def = group.variants.find((v) => v.modelId === group.defaultVariantId);
    if (def) return def;
  }
  return group.variants[0] || null;
}

export function findVariantInGroups(groups: ModelGroup[], modelId: string): { group: ModelGroup; variant: ModelVariant } | null {
  for (const group of groups) {
    const variant = group.variants.find((v) => v.modelId === modelId);
    if (variant) return { group, variant };
  }
  return null;
}

export function formatPresetDisplayLabel(rawLabel: string): string {
  const clean = stripPlaceholderEnum(rawLabel);
  const m = clean.match(/^Orchestrator\s*\((.+)\)\s*$/i);
  if (m) {
    return `Orchestrator · ${m[1].trim()}`;
  }
  return clean;
}

/**
 * 生成触发器按钮与任务列表中的人类可读模型文案（隐藏 MODEL_PLACEHOLDER_Mxxx，技术 ID 仅保留在 title）。
 */
export function resolveHostingModelDisplay(
  modelId: string,
  executionModelId: string | undefined,
  menu: HostingMenuModel,
  defaultLabel: string
): HostingModelDisplay {
  const id = (modelId || '').trim();
  const execId = (executionModelId || '').trim();

  if (!id) {
    return {
      label: defaultLabel,
      title: defaultLabel,
      mode: 'default',
    };
  }

  if (execId) {
    const plannerMatch = findVariantInGroups(menu.orchestrator.planners, id) || findVariantInGroups(menu.groups, id);
    if (plannerMatch) {
      const label = `Orchestrator · ${plannerMatch.group.displayName} · ${plannerMatch.variant.thinkingDisplayName}`;
      return {
        label,
        title: `${label} (${plannerMatch.variant.modelId} / exec: ${execId})`,
        mode: 'orchestrator-custom',
        tagTitle: plannerMatch.variant.tagTitle || plannerMatch.group.tagTitle || 'New',
        groupKey: plannerMatch.group.groupKey,
        effortLabel: plannerMatch.variant.thinkingDisplayName,
      };
    }
    const flat = menu.flatModels.find((m) => m.modelId === id);
    const baseName = flat ? stripPlaceholderEnum(flat.label) : id;
    const label = `Orchestrator · ${baseName}`;
    return {
      label,
      title: `${label} (${id} / exec: ${execId})`,
      mode: 'orchestrator-custom',
      tagTitle: flat?.tagTitle,
    };
  }

  const preset = menu.orchestrator.presets.find((p) => p.modelId === id);
  if (preset) {
    const label = formatPresetDisplayLabel(preset.label);
    return {
      label,
      title: `${preset.label} (${preset.modelId})`,
      mode: 'orchestrator-preset',
      tagTitle: preset.tagTitle,
    };
  }

  const stdMatch = findVariantInGroups(menu.groups, id);
  if (stdMatch) {
    const label = `${stdMatch.group.displayName} · ${stdMatch.variant.thinkingDisplayName}`;
    return {
      label,
      title: `${stdMatch.variant.label} (${stdMatch.variant.modelId})`,
      mode: 'standard',
      tagTitle: stdMatch.variant.tagTitle || stdMatch.group.tagTitle,
      groupKey: stdMatch.group.groupKey,
      effortLabel: stdMatch.variant.thinkingDisplayName,
    };
  }

  const ungrouped = menu.ungrouped.find((u) => u.modelId === id) || menu.flatModels.find((m) => m.modelId === id);
  if (ungrouped) {
    const label = stripPlaceholderEnum(ungrouped.label);
    return {
      label,
      title: `${label} (${ungrouped.modelId})`,
      mode: 'standard',
      tagTitle: ungrouped.tagTitle,
    };
  }

  return {
    label: id,
    title: id,
    mode: 'legacy',
  };
}

/**
 * 为 Orchestrator 主菜单行生成右侧摘要文案（如当前选中的 "Gemini Neon · High" 或默认预设名）。
 */
export function resolveOrchestratorSummary(
  modelId: string,
  executionModelId: string | undefined,
  menu: HostingMenuModel
): string {
  const execId = (executionModelId || '').trim();
  const id = (modelId || '').trim();

  if (execId) {
    const match = findVariantInGroups(menu.orchestrator.planners, id) || findVariantInGroups(menu.groups, id);
    if (match) return `${match.group.displayName} ${match.variant.thinkingDisplayName}`;
  }
  const preset = menu.orchestrator.presets.find((p) => p.modelId === id);
  if (preset) {
    const m = stripPlaceholderEnum(preset.label).match(/^Orchestrator\s*\((.+)\)\s*$/i);
    if (m) return m[1].trim();
    return stripPlaceholderEnum(preset.label);
  }
  if (menu.orchestrator.presets.length > 0) {
    const first = menu.orchestrator.presets[0];
    const m = stripPlaceholderEnum(first.label).match(/^Orchestrator\s*\((.+)\)\s*$/i);
    return m ? m[1].trim() : stripPlaceholderEnum(first.label);
  }
  const firstPlanner = menu.orchestrator.planners[0];
  if (firstPlanner) {
    const defVar = getGroupDisplayVariant(firstPlanner, '', false);
    return defVar ? `${firstPlanner.displayName} ${defVar.thinkingDisplayName}` : firstPlanner.displayName;
  }
  return '';
}
