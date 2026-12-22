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
}

export type HostingConcurrencyPolicy = 'self' | 'allow' | 'workspace';

export interface HostingTask {
  id: number;
  name: string;
  workspaceUri: string;
  workspacePath: string;
  prompt: string;
  modelId: string;
  enableGoal: boolean;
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
  enabled: boolean;
  createdAt?: string;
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
