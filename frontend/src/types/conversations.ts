import type { HubStatus } from './hosting';

export type ConversationClientSource = 'app' | 'ide' | 'cli';

export interface ConversationSourceCapabilities {
  canArchive: boolean;
  canDelete: boolean;
  hasLiveStatus: boolean;
  hasPinned: boolean;
  cleanerAvailable: boolean;
  storagePath: string;
}

export interface ConversationSourceSummary {
  source: ConversationClientSource;
  count: number;
  totalSizeBytes: number;
  exists: boolean;
  online: boolean;
  exact: boolean;
  storageDir: string;
}

export type ConversationTimeField = 'updated' | 'created';

export type ConversationTimePreset =
  | 'all'
  | 'today'
  | 'last7d'
  | 'last30d'
  | 'older7d'
  | 'older30d'
  | 'older90d'
  | 'custom';

export type ConversationRunStateFilter = 'all' | 'idle' | 'running';
export type ConversationArchiveFilter = 'all' | 'active' | 'archived';
export type ConversationSortBy =
  | 'updated_desc'
  | 'updated_asc'
  | 'created_desc'
  | 'created_asc'
  | 'size_desc';

export interface ConversationProjectGroup {
  key: string;
  name: string;
  path: string;
  uri: string;
  projectIds: string[];
  pathExists: boolean;
  isOpen?: boolean;
  isVirtual: boolean;
  isUnassigned: boolean;
  conversationCount: number;
  runningCount: number;
  totalSizeBytes: number;
  lastActiveTime: string;
}

export interface ConversationItem {
  id: string;
  source?: ConversationClientSource;
  title: string;
  summary: string;
  displayTitle: string;
  projectId: string;
  projectKey: string;
  projectName: string;
  projectPath: string;
  projectPathExists: boolean;
  projectIsVirtual: boolean;
  createTime: string;
  updateTime: string;
  effectiveUpdateTime: string;
  runState: string;
  isRunning: boolean;
  archived: boolean;
  pinned: boolean;
  starred: boolean;
  tags?: string[];
  sizeBytes: number;
  hostingTaskName?: string;
}

export interface ConversationListFilter {
  source?: ConversationClientSource;
  projectKey: string;
  timeField: ConversationTimeField;
  startTime: string;
  endTime: string;
  keyword: string;
  runState: ConversationRunStateFilter;
  archiveFilter: ConversationArchiveFilter;
  sortBy: ConversationSortBy;
  page: number;
  pageSize: number;
  forceRefresh?: boolean;
}

export interface ConversationListResult {
  source?: ConversationClientSource;
  capabilities?: ConversationSourceCapabilities;
  hubStatus: HubStatus;
  projects: ConversationProjectGroup[];
  items: ConversationItem[];
  page: number;
  pageSize: number;
  totalAll: number;
  totalFiltered: number;
  runningAll: number;
  archivedAll: number;
  totalSizeBytes: number;
  filteredSizeBytes: number;
  cachedAt: string;
  fromCache: boolean;
}

export interface ProjectBreakdownItem {
  projectKey: string;
  projectName: string;
  count: number;
  sizeBytes: number;
}

export interface SelectionItemMeta {
  id: string;
  projectKey: string;
  projectName: string;
  sizeBytes: number;
  isRunning: boolean;
  pinned: boolean;
}

export interface SelectFilteredResult {
  ids: string[];
  items?: SelectionItemMeta[];
  totalMatched: number;
  skippedRunningCount: number;
  skippedPinnedCount: number;
  totalSizeBytes: number;
  projectBreakdown: ProjectBreakdownItem[];
}

export interface DeleteConversationResult {
  conversationId: string;
  freedBytes: number;
}

export interface BatchDeleteSkipped {
  id: string;
  title?: string;
  reason: string;
}

export interface BatchDeleteFailure {
  id: string;
  title?: string;
  error: string;
}

export interface BatchDeleteResult {
  deletedIds: string[];
  skippedItems: BatchDeleteSkipped[];
  failedItems: BatchDeleteFailure[];
  freedBytes: number;
}

export interface ArchiveConversationsResult {
  updatedIds: string[];
  failedItems: BatchDeleteFailure[];
}
