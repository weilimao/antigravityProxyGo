import type {
  HostingTask,
  SlashCommandCategory,
  SlashCommandEntry,
  SlashCommandRef,
  SlashCommandSelection,
} from '../types/hosting';

export const SLASH_COMMAND_TYPE_SYSTEM = 'SLASH_COMMAND_TYPE_SYSTEM';
export const SLASH_COMMAND_TYPE_SKILL = 'SLASH_COMMAND_TYPE_SKILL';
export const SLASH_COMMAND_TYPE_WORKFLOW = 'SLASH_COMMAND_TYPE_WORKFLOW';

export const COMMAND_CATEGORY_ORDER: SlashCommandCategory[] = [
  'system',
  'workflow',
  'user',
  'plugin',
  'builtin',
  'other',
];

const SYSTEM_COMMAND_ZH_DESC: Record<string, string> = {
  goal: '持续审计、实现与验证直至一次性完成全部目标，避免中途停顿',
  plan: '先进行深入方案设计与步骤规划，再执行任务',
  boost: '调用 Boost 多智能体编排器处理复杂工程或研究任务',
  teamwork: '调用自主智能体团队协作攻克大型项目',
  'grill-me': '通过交互式追问对齐关键设计与边界决策',
  learn: '复盘近期经验或纠正，沉淀为可复用的 Skill 或规则',
  browser: '调用浏览器子智能体执行网页浏览与 UI 交互任务',
  schedule: '创建定时循环或一次性提醒任务',
  compact: '立即压缩当前对话历史以释放上下文窗口（新会话通常无效果）',
};

const SYSTEM_COMMAND_ICONS: Record<string, string> = {
  goal: 'timer',
  plan: 'ballot',
  boost: 'bolt',
  teamwork: 'graph_2',
  'grill-me': 'forum',
  learn: 'lightbulb_2',
  browser: 'language',
  schedule: 'schedule',
  compact: 'collapse_all',
};

export interface CategoryStyle {
  tileClass: string;
  badgeClass: string;
  iconClass: string;
  sectionIcon: string;
}

export interface PluginCommandGroup {
  pluginName: string;
  pluginLabel: string;
  items: SlashCommandEntry[];
}

export interface CommandMenuSection {
  category: SlashCommandCategory;
  items: SlashCommandEntry[];
  pluginGroups?: PluginCommandGroup[];
}

export interface TaskCommandBadgeInfo {
  label: string;
  icon: string;
  badgeClass: string;
  title: string;
  isGoal: boolean;
  isPlain: boolean;
}

export function isGoalSystemCommand(sel: Partial<SlashCommandSelection>): boolean {
  const name = (sel.slashCommand || '').trim().replace(/^\/+/, '').toLowerCase();
  if (name !== 'goal') return false;
  if ((sel.slashCommandPlugin || '').trim() !== '') return false;
  const type = (sel.slashCommandType || '').trim();
  return type === '' || type === SLASH_COMMAND_TYPE_SYSTEM;
}

/**
 * 兼容旧 enableGoal 字段与新 slashCommand 三列字段，解析为统一的选中状态。
 */
export function resolveTaskSlashSelection(
  task?: Pick<HostingTask, 'enableGoal' | 'slashCommand' | 'slashCommandType' | 'slashCommandPlugin'> | null
): SlashCommandSelection {
  if (!task) {
    return {
      slashCommand: 'goal',
      slashCommandType: SLASH_COMMAND_TYPE_SYSTEM,
      slashCommandPlugin: '',
      enableGoal: true,
    };
  }
  const name = (task.slashCommand || '').trim().replace(/^\/+/, '');
  if (name) {
    const rawType = (task.slashCommandType || '').trim();
    const rawPlugin = (task.slashCommandPlugin || '').trim();
    const isGoal = isGoalSystemCommand({
      slashCommand: name,
      slashCommandType: rawType,
      slashCommandPlugin: rawPlugin,
    });
    return {
      slashCommand: name,
      slashCommandType: isGoal ? SLASH_COMMAND_TYPE_SYSTEM : rawType,
      slashCommandPlugin: isGoal ? '' : rawPlugin,
      enableGoal: isGoal,
    };
  }
  if (task.enableGoal) {
    return {
      slashCommand: 'goal',
      slashCommandType: SLASH_COMMAND_TYPE_SYSTEM,
      slashCommandPlugin: '',
      enableGoal: true,
    };
  }
  return {
    slashCommand: '',
    slashCommandType: '',
    slashCommandPlugin: '',
    enableGoal: false,
  };
}

export function selectionFromEntry(entry: SlashCommandEntry | null): SlashCommandSelection {
  if (!entry) {
    return {
      slashCommand: '',
      slashCommandType: '',
      slashCommandPlugin: '',
      enableGoal: false,
    };
  }
  const isGoal = isGoalSystemCommand({
    slashCommand: entry.name,
    slashCommandType: entry.type,
    slashCommandPlugin: entry.pluginName || '',
  });
  return {
    slashCommand: entry.name,
    slashCommandType: entry.type,
    slashCommandPlugin: entry.pluginName || '',
    enableGoal: isGoal,
  };
}

export function findSlashCommandEntry(
  entries: SlashCommandEntry[],
  sel: SlashCommandSelection
): SlashCommandEntry | null {
  const wantName = (sel.slashCommand || '').trim().replace(/^\/+/, '');
  if (!wantName) return null;
  const wantType = (sel.slashCommandType || '').trim();
  const wantPlugin = (sel.slashCommandPlugin || '').trim();

  if (wantType && wantPlugin) {
    const exact = entries.find(
      (e) => e.name === wantName && e.type === wantType && (e.pluginName || '') === wantPlugin
    );
    if (exact) return exact;
  }
  if (wantPlugin) {
    const byPlugin = entries.find(
      (e) => e.name === wantName && (e.pluginName || '') === wantPlugin
    );
    if (byPlugin) return byPlugin;
  }
  if (wantType) {
    const nonPlugin = entries.find(
      (e) => e.name === wantName && e.type === wantType && !(e.pluginName || '')
    );
    if (nonPlugin) return nonPlugin;
    const anyType = entries.find((e) => e.name === wantName && e.type === wantType);
    if (anyType) return anyType;
  }
  const byName = entries.filter((e) => e.name === wantName);
  if (byName.length === 1) return byName[0];
  if (!wantPlugin) {
    return byName.find((e) => !(e.pluginName || '')) || null;
  }
  return null;
}

export function getCategoryLabel(category: SlashCommandCategory, isEn: boolean): string {
  switch (category) {
    case 'system':
      return isEn ? 'System' : '系统指令';
    case 'workflow':
      return isEn ? 'Workflows' : '工作流';
    case 'user':
      return isEn ? 'Custom' : '自定义';
    case 'plugin':
      return isEn ? 'Plugins' : '插件';
    case 'builtin':
      return isEn ? 'Built-in Skills' : '内置技能';
    default:
      return isEn ? 'Other' : '其他';
  }
}

export function getCategoryStyle(category: SlashCommandCategory): CategoryStyle {
  switch (category) {
    case 'system':
      return {
        tileClass: 'bg-primary/[0.12] text-primary dark:bg-primary/20 dark:text-primary-fixed-dim ring-1 ring-primary/20',
        badgeClass: 'bg-primary/10 text-primary dark:text-primary-fixed-dim border-primary/25',
        iconClass: 'text-primary dark:text-primary-fixed-dim',
        sectionIcon: 'bolt',
      };
    case 'workflow':
      return {
        tileClass: 'bg-blue-500/[0.12] text-blue-600 dark:bg-blue-500/20 dark:text-blue-300 ring-1 ring-blue-500/20',
        badgeClass: 'bg-blue-500/10 text-blue-600 dark:text-blue-300 border-blue-500/25',
        iconClass: 'text-blue-600 dark:text-blue-300',
        sectionIcon: 'account_tree',
      };
    case 'user':
      return {
        tileClass: 'bg-amber-500/[0.12] text-amber-700 dark:bg-amber-500/20 dark:text-amber-300 ring-1 ring-amber-500/25',
        badgeClass: 'bg-amber-500/10 text-amber-700 dark:text-amber-300 border-amber-500/25',
        iconClass: 'text-amber-700 dark:text-amber-300',
        sectionIcon: 'auto_fix_high',
      };
    case 'plugin':
      return {
        tileClass: 'bg-teal-500/[0.12] text-teal-700 dark:bg-teal-500/20 dark:text-teal-300 ring-1 ring-teal-500/20',
        badgeClass: 'bg-teal-500/10 text-teal-700 dark:text-teal-300 border-teal-500/25',
        iconClass: 'text-teal-700 dark:text-teal-300',
        sectionIcon: 'extension',
      };
    case 'builtin':
      return {
        tileClass: 'bg-indigo-500/[0.12] text-indigo-600 dark:bg-indigo-500/20 dark:text-indigo-300 ring-1 ring-indigo-500/20',
        badgeClass: 'bg-indigo-500/10 text-indigo-600 dark:text-indigo-300 border-indigo-500/25',
        iconClass: 'text-indigo-600 dark:text-indigo-300',
        sectionIcon: 'terminal',
      };
    default:
      return {
        tileClass: 'bg-slate-500/[0.12] text-slate-600 dark:bg-white/10 dark:text-slate-300 ring-1 ring-slate-500/20',
        badgeClass: 'bg-slate-500/10 text-slate-600 dark:text-slate-300 border-slate-500/20',
        iconClass: 'text-slate-500 dark:text-slate-300',
        sectionIcon: 'code',
      };
  }
}

export function getSlashCommandIcon(entry: Pick<SlashCommandEntry, 'name' | 'category' | 'icon'>): string {
  const icon = (entry.icon || '').trim();
  if (icon) return icon;
  if (entry.category === 'system') {
    return SYSTEM_COMMAND_ICONS[entry.name.toLowerCase()] || 'terminal';
  }
  return getCategoryStyle(entry.category).sectionIcon;
}

export function getCommandDescription(entry: Pick<SlashCommandEntry, 'name' | 'category' | 'description'>, isEn: boolean): string {
  if (!isEn && entry.category === 'system') {
    const zh = SYSTEM_COMMAND_ZH_DESC[entry.name.toLowerCase()];
    if (zh) return zh;
  }
  return (entry.description || '').trim();
}

export function countCommandsByCategory(entries: SlashCommandEntry[]): Record<'all' | SlashCommandCategory, number> {
  const counts: Record<'all' | SlashCommandCategory, number> = {
    all: entries.length,
    system: 0,
    workflow: 0,
    user: 0,
    plugin: 0,
    builtin: 0,
    other: 0,
  };
  for (const e of entries) {
    counts[e.category] = (counts[e.category] || 0) + 1;
  }
  return counts;
}

export function filterSlashCommands(
  entries: SlashCommandEntry[],
  categoryFilter: 'all' | SlashCommandCategory,
  rawQuery: string
): SlashCommandEntry[] {
  const q = (rawQuery || '').trim().toLowerCase().replace(/^\/+/, '');
  return entries.filter((entry) => {
    if (categoryFilter !== 'all' && entry.category !== categoryFilter) {
      return false;
    }
    if (!q) return true;
    const zhDesc = entry.category === 'system' ? (SYSTEM_COMMAND_ZH_DESC[entry.name.toLowerCase()] || '') : '';
    const haystack = [
      entry.name,
      `/${entry.name}`,
      entry.displayName || '',
      entry.title || '',
      entry.pluginName || '',
      entry.pluginLabel || '',
      entry.description || '',
      zhDesc,
    ]
      .join(' ')
      .toLowerCase();
    return haystack.includes(q);
  });
}

export function groupSlashCommandsForMenu(entries: SlashCommandEntry[]): CommandMenuSection[] {
  const buckets = new Map<SlashCommandCategory, SlashCommandEntry[]>();
  for (const entry of entries) {
    const list = buckets.get(entry.category);
    if (list) list.push(entry);
    else buckets.set(entry.category, [entry]);
  }

  const sections: CommandMenuSection[] = [];
  for (const cat of COMMAND_CATEGORY_ORDER) {
    const items = buckets.get(cat);
    if (!items || items.length === 0) continue;
    if (cat === 'plugin') {
      const pMap = new Map<string, PluginCommandGroup>();
      for (const item of items) {
        const key = item.pluginName || item.pluginLabel || 'plugin';
        const label = item.pluginLabel || item.pluginName || key;
        const grp = pMap.get(key);
        if (grp) grp.items.push(item);
        else pMap.set(key, { pluginName: key, pluginLabel: label, items: [item] });
      }
      const pluginGroups = Array.from(pMap.values()).sort((a, b) =>
        a.pluginLabel.toLowerCase().localeCompare(b.pluginLabel.toLowerCase())
      );
      sections.push({ category: cat, items, pluginGroups });
    } else {
      sections.push({ category: cat, items });
    }
  }
  return sections;
}

export function shouldDefaultCollapsePlugin(
  group: PluginCommandGroup,
  selected: SlashCommandSelection,
  hasSearchQuery: boolean
): boolean {
  if (hasSearchQuery) return false;
  if (group.items.length <= 5) return false;
  if (
    selected.slashCommand &&
    selected.slashCommandPlugin &&
    selected.slashCommandPlugin === group.pluginName
  ) {
    return false;
  }
  return true;
}

export function isCommandContextWarning(entry: Pick<SlashCommandEntry, 'name' | 'category' | 'hasText'>): boolean {
  return entry.category === 'system' && !entry.hasText;
}

export function buildFallbackGoalEntry(): SlashCommandEntry {
  return {
    key: 'system:goal',
    name: 'goal',
    title: 'goal',
    description: 'Run until the specified goal is completely finished.',
    category: 'system',
    type: SLASH_COMMAND_TYPE_SYSTEM,
    icon: 'timer',
    hasText: true,
    isFallback: true,
  };
}

export function mergeSlashCommandEntries(
  base: SlashCommandEntry[],
  incoming: SlashCommandEntry[]
): SlashCommandEntry[] {
  const map = new Map<string, SlashCommandEntry>();
  for (const e of base) map.set(e.key, e);
  for (const e of incoming) map.set(e.key, e);
  return Array.from(map.values());
}

/**
 * 为托管任务列表表格生成动态指令徽章（兼容历史 enableGoal 数据）。
 */
export interface ResolvedTaskCommandBadgeList {
  visible: TaskCommandBadgeInfo[];
  hiddenCount: number;
  overflowTitle: string;
}

export function isGoalSystemRef(ref: Partial<SlashCommandRef>): boolean {
  const name = (ref.name || '').trim().replace(/^\/+/, '').toLowerCase();
  if (name !== 'goal') return false;
  if ((ref.pluginName || '').trim() !== '') return false;
  const type = (ref.type || '').trim();
  return type === '' || type === SLASH_COMMAND_TYPE_SYSTEM;
}

export function slashCommandRefIdentity(ref: Partial<SlashCommandRef>): string {
  if (isGoalSystemRef(ref)) return 'system:goal';
  const name = (ref.name || '').trim().replace(/^\/+/, '').toLowerCase();
  const plugin = (ref.pluginName || '').trim().toLowerCase();
  return `${name}\u0000${plugin}`;
}

export function normalizeSlashCommandRefs(refs: SlashCommandRef[]): SlashCommandRef[] {
  const out: SlashCommandRef[] = [];
  const seen = new Set<string>();
  for (const raw of refs) {
    const name = (raw?.name || '').trim().replace(/^\/+/, '');
    if (!name) continue;
    const candidate: SlashCommandRef = {
      name,
      type: (raw?.type || '').trim(),
      pluginName: (raw?.pluginName || '').trim(),
    };
    const normalized: SlashCommandRef = isGoalSystemRef(candidate)
      ? { name: 'goal', type: SLASH_COMMAND_TYPE_SYSTEM, pluginName: '' }
      : candidate;
    const id = slashCommandRefIdentity(normalized);
    if (seen.has(id)) continue;
    seen.add(id);
    out.push(normalized);
  }
  return out;
}

export function refFromEntry(entry: SlashCommandEntry): SlashCommandRef {
  if (isGoalSystemRef({ name: entry.name, type: entry.type, pluginName: entry.pluginName })) {
    return { name: 'goal', type: SLASH_COMMAND_TYPE_SYSTEM, pluginName: '' };
  }
  return {
    name: entry.name,
    type: entry.type,
    pluginName: entry.pluginName || '',
  };
}

/**
 * 兼容历史 enableGoal、单指令 slashCommand 三列与多指令 slashCommands 数组，解析为归一化有序列表。
 */
export function resolveTaskSlashCommands(
  task?: Pick<HostingTask, 'enableGoal' | 'slashCommand' | 'slashCommandType' | 'slashCommandPlugin' | 'slashCommands'> | null
): SlashCommandRef[] {
  if (!task) {
    return [{ name: 'goal', type: SLASH_COMMAND_TYPE_SYSTEM, pluginName: '' }];
  }
  if (Array.isArray(task.slashCommands)) {
    return normalizeSlashCommandRefs(task.slashCommands);
  }
  const single = resolveTaskSlashSelection(task);
  if (!single.slashCommand) return [];
  return normalizeSlashCommandRefs([
    {
      name: single.slashCommand,
      type: single.slashCommandType,
      pluginName: single.slashCommandPlugin,
    },
  ]);
}

/**
 * 构造保存至后端的同步字段（多指令为主，首项镜像至旧三列，任一项为系统 /goal 则 enableGoal=true）。
 */
export function buildSaveSlashFields(refs: SlashCommandRef[]): {
  slashCommands: SlashCommandRef[];
  slashCommand: string;
  slashCommandType: string;
  slashCommandPlugin: string;
  enableGoal: boolean;
} {
  const normalized = normalizeSlashCommandRefs(refs);
  const first = normalized[0];
  return {
    slashCommands: normalized,
    slashCommand: first ? first.name : '',
    slashCommandType: first ? (first.type || '') : '',
    slashCommandPlugin: first ? (first.pluginName || '') : '',
    enableGoal: normalized.some((r) => isGoalSystemRef(r)),
  };
}

export function isRefSelected(selected: SlashCommandRef[], entry: SlashCommandEntry): boolean {
  const targetId = slashCommandRefIdentity(refFromEntry(entry));
  return selected.some((r) => slashCommandRefIdentity(r) === targetId);
}

export function toggleSlashCommandRef(current: SlashCommandRef[], entry: SlashCommandEntry): SlashCommandRef[] {
  const normalized = normalizeSlashCommandRefs(current);
  const targetRef = refFromEntry(entry);
  const targetId = slashCommandRefIdentity(targetRef);
  const exists = normalized.some((r) => slashCommandRefIdentity(r) === targetId);
  if (exists) {
    return normalized.filter((r) => slashCommandRefIdentity(r) !== targetId);
  }
  return [...normalized, targetRef];
}

export function removeSlashCommandRef(current: SlashCommandRef[], target: SlashCommandRef): SlashCommandRef[] {
  const targetId = slashCommandRefIdentity(target);
  return normalizeSlashCommandRefs(current).filter((r) => slashCommandRefIdentity(r) !== targetId);
}

export function findSlashCommandEntryForRef(
  entries: SlashCommandEntry[],
  ref: SlashCommandRef
): SlashCommandEntry | null {
  return findSlashCommandEntry(entries, {
    slashCommand: ref.name,
    slashCommandType: ref.type || '',
    slashCommandPlugin: ref.pluginName || '',
    enableGoal: isGoalSystemRef(ref),
  });
}

export function shouldDefaultCollapsePluginMulti(
  group: PluginCommandGroup,
  selected: SlashCommandRef[],
  hasSearchQuery: boolean
): boolean {
  if (hasSearchQuery) return false;
  if (group.items.length <= 5) return false;
  if (selected.some((r) => r.pluginName && r.pluginName === group.pluginName)) {
    return false;
  }
  return true;
}

export function buildSingleRefBadgeInfo(
  ref: SlashCommandRef,
  entries: SlashCommandEntry[],
  isEn: boolean
): TaskCommandBadgeInfo {
  if (isGoalSystemRef(ref)) {
    return {
      label: isEn ? '/goal Mode' : '/goal 长程托管',
      icon: 'timer',
      badgeClass: 'bg-primary/10 text-primary dark:text-primary-fixed-dim border-primary/20',
      title: SYSTEM_COMMAND_ZH_DESC.goal,
      isGoal: true,
      isPlain: false,
    };
  }
  const matched = findSlashCommandEntryForRef(entries, ref);
  const category: SlashCommandCategory = matched?.category || (
    ref.pluginName
      ? 'plugin'
      : (ref.type === SLASH_COMMAND_TYPE_SYSTEM ? 'system' : ref.type === SLASH_COMMAND_TYPE_WORKFLOW ? 'workflow' : 'other')
  );
  const style = getCategoryStyle(category);
  const icon = matched
    ? getSlashCommandIcon(matched)
    : (category === 'system' ? (SYSTEM_COMMAND_ICONS[ref.name.toLowerCase()] || 'terminal') : style.sectionIcon);
  const pluginLabel = matched?.pluginLabel || ref.pluginName;
  const desc = matched ? getCommandDescription(matched, isEn) : '';
  const titleParts = [`/${ref.name}`];
  if (pluginLabel) titleParts.push(`(${pluginLabel})`);
  if (desc) titleParts.push(`— ${desc}`);
  return {
    label: `/${ref.name}`,
    icon,
    badgeClass: style.badgeClass,
    title: titleParts.join(' '),
    isGoal: false,
    isPlain: false,
  };
}

/**
 * 为托管任务列表生成多指令徽章列表：最多直显 maxVisible 枚，超出部分折叠为 +N 溢出徽章并附带完整悬停说明。
 */
export function buildCommandBadgeList(
  task: Pick<HostingTask, 'enableGoal' | 'slashCommand' | 'slashCommandType' | 'slashCommandPlugin' | 'slashCommands'>,
  entries: SlashCommandEntry[],
  isEn: boolean,
  maxVisible = 2
): ResolvedTaskCommandBadgeList {
  const refs = resolveTaskSlashCommands(task);
  if (refs.length === 0) {
    return {
      visible: [buildCommandBadgeInfo({ enableGoal: false }, entries, isEn)],
      hiddenCount: 0,
      overflowTitle: '',
    };
  }
  const allBadges = refs.map((r) => buildSingleRefBadgeInfo(r, entries, isEn));
  if (allBadges.length <= maxVisible) {
    return { visible: allBadges, hiddenCount: 0, overflowTitle: '' };
  }
  return {
    visible: allBadges.slice(0, maxVisible),
    hiddenCount: allBadges.length - maxVisible,
    overflowTitle: allBadges.map((b) => b.title).join('\n'),
  };
}

export function buildCommandBadgeInfo(
  task: Pick<HostingTask, 'enableGoal' | 'slashCommand' | 'slashCommandType' | 'slashCommandPlugin'>,
  entries: SlashCommandEntry[],
  isEn: boolean
): TaskCommandBadgeInfo {
  const sel = resolveTaskSlashSelection(task);
  if (!sel.slashCommand) {
    return {
      label: isEn ? 'Standard Mode' : '普通对话模式',
      icon: 'chat',
      badgeClass: 'bg-slate-500/10 text-slate-600 dark:text-slate-300 border-slate-500/20',
      title: isEn ? 'Standard prompt without slash command' : '不挂载斜杠指令，直接派发 Prompt',
      isGoal: false,
      isPlain: true,
    };
  }
  if (isGoalSystemCommand(sel)) {
    return {
      label: isEn ? '/goal Mode' : '/goal 长程托管',
      icon: 'timer',
      badgeClass: 'bg-primary/10 text-primary dark:text-primary-fixed-dim border-primary/20',
      title: SYSTEM_COMMAND_ZH_DESC.goal,
      isGoal: true,
      isPlain: false,
    };
  }

  const matched = findSlashCommandEntry(entries, sel);
  const category: SlashCommandCategory = matched?.category || (sel.slashCommandPlugin ? 'plugin' : (sel.slashCommandType === SLASH_COMMAND_TYPE_SYSTEM ? 'system' : sel.slashCommandType === SLASH_COMMAND_TYPE_WORKFLOW ? 'workflow' : 'other'));
  const style = getCategoryStyle(category);
  const icon = matched
    ? getSlashCommandIcon(matched)
    : (category === 'system' ? (SYSTEM_COMMAND_ICONS[sel.slashCommand.toLowerCase()] || 'terminal') : style.sectionIcon);
  const pluginLabel = matched?.pluginLabel || sel.slashCommandPlugin;
  const desc = matched ? getCommandDescription(matched, isEn) : '';
  const titleParts = [`/${sel.slashCommand}`];
  if (pluginLabel) titleParts.push(`(${pluginLabel})`);
  if (desc) titleParts.push(`— ${desc}`);

  return {
    label: `/${sel.slashCommand}`,
    icon,
    badgeClass: style.badgeClass,
    title: titleParts.join(' '),
    isGoal: false,
    isPlain: false,
  };
}
