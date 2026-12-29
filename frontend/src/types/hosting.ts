export interface HubStatus {
  online: boolean;
  port: number;
  pid: number;
  version: string;
  userEmail: string;
  error?: string;
}

export interface WorkspaceProject {
  uri: string;
  path: string;
  name: string;
  projectId?: string;
  source: 'open' | 'trajectory' | 'project' | 'recent' | string;
  isOpen: boolean;
  activeRuns: number;
  lastModified?: string;
}

export interface ModelOption {
  label: string;
  modelId: string;
  alias?: string;
  modelKey?: string;
  tagTitle?: string;
  tagDescription?: string;
  thinkingLevel?: number;
  isOrchestratorPreset?: boolean;
}

export interface ModelVariant {
  modelId: string;
  alias?: string;
  modelKey?: string;
  label: string;
  thinkingSuffix: string;
  thinkingDisplayName: string;
  thinkingLevel?: number;
  tagTitle?: string;
  tagDescription?: string;
}

export interface ModelGroup {
  groupKey: string;
  displayName: string;
  tagTitle?: string;
  tagDescription?: string;
  defaultVariantId?: string;
  variants: ModelVariant[];
}

export interface OrchestratorCatalog {
  executorModelId?: string;
  executorLabel?: string;
  presets: ModelOption[];
  planners: ModelGroup[];
  defaultPlannerModelId?: string;
  source: string;
}

export interface ModelCatalog {
  defaultModelId?: string;
  models: ModelOption[];
  groups: ModelGroup[];
  ungrouped: ModelOption[];
  orchestrator: OrchestratorCatalog;
}

export type SlashCommandCategory = 'system' | 'workflow' | 'user' | 'plugin' | 'builtin' | 'other';

export interface SlashCommandEntry {
  key: string;
  name: string;
  displayName?: string;
  title?: string;
  description?: string;
  category: SlashCommandCategory;
  type: string;
  icon?: string;
  pluginName?: string;
  pluginLabel?: string;
  definitionPath?: string;
  hasText: boolean;
  isFallback?: boolean;
}

export interface SlashCommandCatalog {
  online: boolean;
  error?: string;
  workspaceUri?: string;
  commands: SlashCommandEntry[];
  fetchedAt: string;
}

export interface SlashCommandRef {
  name: string;
  type?: string;
  pluginName?: string;
}

export interface SlashCommandSelection {
  slashCommand: string;
  slashCommandType: string;
  slashCommandPlugin: string;
  enableGoal: boolean;
}

export type HostingConcurrencyPolicy = 'self' | 'allow' | 'workspace';

export type HostingAIPromptFallback = 'fallback' | 'skip';

export interface HostingTask {
  id: number;
  name: string;
  workspaceUri: string;
  workspacePath: string;
  prompt: string;
  modelId: string;
  executionModelId?: string;
  enableGoal: boolean;
  slashCommand?: string;
  slashCommandType?: string;
  slashCommandPlugin?: string;
  slashCommands?: SlashCommandRef[];
  scheduleType: 'interval' | 'daily';
  intervalSeconds: number;
  dailyTime: string;
  nextRunTime?: string | null;
  lastRunTime?: string | null;
  lastCascadeId: string;
  lastStatus: string;
  preScriptEnabled: boolean;
  preScript: string;
  preScriptInjectResult: boolean;
  concurrencyPolicy?: HostingConcurrencyPolicy;
  aiPromptEnabled?: boolean;
  aiPromptModel?: string;
  aiPromptFallback?: HostingAIPromptFallback;
  enabled: boolean;
  createdAt?: string;
}

export interface AIPromptPreviewResult {
  prompt: string;
  model: string;
  durationMs: number;
}

export interface PreScriptTestResult {
  proceed: boolean;
  reason?: string;
  data?: unknown;
  outputText?: string;
  logs: string[];
  rawValue?: unknown;
  durationMs: number;
  error?: string;
}

export interface HostingRunLog {
  id: number;
  taskId: number;
  taskName: string;
  workspacePath: string;
  cascadeId: string;
  triggerSource: 'timer' | 'manual' | string;
  status: 'dispatched' | 'waiting' | 'completed' | 'paused' | 'skipped' | 'failed' | string;
  message: string;
  startedAt: string;
  finishedAt: string;
}

export interface HostingFocusInfo {
  cascadeId: string;
  summary: string;
  status: string;
  isWaitingUser: boolean;
  waitingSummary?: string;
  workspacePath: string;
  windowFocused: boolean;
}

export interface HostingMCPServerStatus {
  running: boolean;
  port: number;
  baseUrl: string;
  mcpUrl: string;
  sseUrl: string;
  error?: string;
}

export interface HostingMCPStatusInfo {
  enabled: boolean;
  port: number;
  status: HostingMCPServerStatus;
  exePath: string;
  antigravityConfigPath: string;
  antigravityConfigPaths?: string[];
  antigravityInstalled: boolean;
}
