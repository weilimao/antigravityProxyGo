package conversations

import (
	"context"
	"time"

	"antigravity-proxy/internal/hosting"
)

const (
	// UnassignedProjectKey 归集 metadata.projectId 为空的历史会话。
	UnassignedProjectKey = "__unassigned__"

	RunStateIdle       = "RUN_STATE_IDLE"
	RunStateRunning    = "RUN_STATE_RUNNING"
	RunStateCancelling = "RUN_STATE_CANCELLING"

	DefaultPageSize          = 20
	MaxPageSize              = 200
	defaultSnapshotTTL       = 60 * time.Second
	defaultDeleteConcurrency = 4
	defaultCancelWaitDur     = 300 * time.Millisecond
)

// HubBridge 抽象本地 Antigravity Hub 发现、原生项目查询、工作区状态查询与运行态会话中止能力，实现接口驱动解耦。
type HubBridge interface {
	DiscoverHub(ctx context.Context) (*hosting.HubInstance, error)
	GetHubStatus(ctx context.Context) hosting.HubStatus
	ListRegisteredProjects(ctx context.Context) ([]hosting.RegisteredProject, error)
	ListWorkspaces(ctx context.Context) ([]hosting.WorkspaceProject, error)
	CancelCascade(ctx context.Context, cascadeID string) error
}

// HostingTaskRefProvider 返回 map[cascadeID]taskName，用于列表标注被「悠闲托管」任务引用的会话。
type HostingTaskRefProvider func() (map[string]string, error)

// ProjectGroup 表示聚合后的工作区/项目分组（同一本地目录的多个编码变体 projectId 合并为一组）。
type ProjectGroup struct {
	Key               string   `json:"key"`
	Name              string   `json:"name"`
	Path              string   `json:"path"`
	URI               string   `json:"uri"`
	ProjectIDs        []string `json:"projectIds"`
	PathExists        bool     `json:"pathExists"`
	IsOpen            bool     `json:"isOpen"`
	IsVirtual         bool     `json:"isVirtual"`
	IsUnassigned      bool     `json:"isUnassigned"`
	ConversationCount int      `json:"conversationCount"`
	RunningCount      int      `json:"runningCount"`
	TotalSizeBytes    int64    `json:"totalSizeBytes"`
	LastActiveTime    string   `json:"lastActiveTime"`
}

// ConversationItem 表示面向前端展示与筛选的单条 Antigravity 本地会话记录。
type ConversationItem struct {
	ID                  string       `json:"id"`
	Source              ClientSource `json:"source,omitempty"`
	Title               string       `json:"title"`
	Summary             string   `json:"summary"`
	DisplayTitle        string   `json:"displayTitle"`
	ProjectID           string   `json:"projectId"`
	ProjectKey          string   `json:"projectKey"`
	ProjectName         string   `json:"projectName"`
	ProjectPath         string   `json:"projectPath"`
	ProjectPathExists   bool     `json:"projectPathExists"`
	ProjectIsVirtual    bool     `json:"projectIsVirtual"`
	CreateTime          string   `json:"createTime"`
	UpdateTime          string   `json:"updateTime"`
	EffectiveUpdateTime string   `json:"effectiveUpdateTime"`
	RunState            string   `json:"runState"`
	IsRunning           bool     `json:"isRunning"`
	Archived            bool     `json:"archived"`
	Pinned              bool     `json:"pinned"`
	Starred             bool     `json:"starred"`
	Tags                []string `json:"tags,omitempty"`
	SizeBytes           int64    `json:"sizeBytes"`
	HostingTaskName     string   `json:"hostingTaskName,omitempty"`
}

// ListFilter 定义会话列表的多维查询、时间筛选、排序与分页参数。
type ListFilter struct {
	Source        ClientSource `json:"source,omitempty"` // "app" (default) | "ide" | "cli"
	ProjectKey    string       `json:"projectKey"`
	TimeField     string `json:"timeField"`     // "updated" (default) | "created"
	StartTime     string `json:"startTime"`     // RFC3339 inclusive lower bound
	EndTime       string `json:"endTime"`       // RFC3339 inclusive upper bound
	Keyword       string `json:"keyword"`       // 匹配 title / summary / id
	RunState      string `json:"runState"`      // "all" | "idle" | "running"
	ArchiveFilter string `json:"archiveFilter"` // "all" | "active" | "archived"
	SortBy        string `json:"sortBy"`        // "updated_desc" | "updated_asc" | "created_desc" | "created_asc" | "size_desc"
	Page          int    `json:"page"`
	PageSize      int    `json:"pageSize"`
	ForceRefresh  bool   `json:"forceRefresh"`
}

// ListResult 返回会话管理页所需的完整视图数据（客户端状态、工作区分组、当前页条目与汇总指标）。
type ListResult struct {
	Source            ClientSource       `json:"source"`
	Capabilities      SourceCapabilities `json:"capabilities"`
	HubStatus         hosting.HubStatus  `json:"hubStatus"`
	Projects          []ProjectGroup     `json:"projects"`
	Items             []ConversationItem `json:"items"`
	Page              int                `json:"page"`
	PageSize          int                `json:"pageSize"`
	TotalAll          int                `json:"totalAll"`
	TotalFiltered     int                `json:"totalFiltered"`
	RunningAll        int                `json:"runningAll"`
	ArchivedAll       int                `json:"archivedAll"`
	TotalSizeBytes    int64              `json:"totalSizeBytes"`
	FilteredSizeBytes int64              `json:"filteredSizeBytes"`
	CachedAt          string             `json:"cachedAt"`
	FromCache         bool               `json:"fromCache"`
}

// SelectFilteredRequest 用于跨页选中当前筛选命中的全部可删会话。
type SelectFilteredRequest struct {
	Filter     ListFilter `json:"filter"`
	SkipPinned bool       `json:"skipPinned"`
}

// ProjectBreakdownItem 展示待删会话按项目维度的分布统计。
type ProjectBreakdownItem struct {
	ProjectKey  string `json:"projectKey"`
	ProjectName string `json:"projectName"`
	Count       int    `json:"count"`
	SizeBytes   int64  `json:"sizeBytes"`
}

// SelectionItemMeta 承载跨页选中项的轻量元数据，供前端局部反选后仍能精确重算体积与项目分布。
type SelectionItemMeta struct {
	ID          string `json:"id"`
	ProjectKey  string `json:"projectKey"`
	ProjectName string `json:"projectName"`
	SizeBytes   int64  `json:"sizeBytes"`
	IsRunning   bool   `json:"isRunning"`
	Pinned      bool   `json:"pinned"`
}

// SelectFilteredResult 返回跨页全选后的候选 ID、轻量元数据、自动跳过统计及预计释放空间。
type SelectFilteredResult struct {
	IDs                 []string               `json:"ids"`
	Items               []SelectionItemMeta    `json:"items"`
	TotalMatched        int                    `json:"totalMatched"`
	SkippedRunningCount int                    `json:"skippedRunningCount"`
	SkippedPinnedCount  int                    `json:"skippedPinnedCount"`
	TotalSizeBytes      int64                  `json:"totalSizeBytes"`
	ProjectBreakdown    []ProjectBreakdownItem `json:"projectBreakdown"`
}

// DeleteRequest 定义单条永久删除入参。
type DeleteRequest struct {
	Source         ClientSource `json:"source,omitempty"`
	ConversationID string       `json:"conversationId"`
	CancelRunning  bool         `json:"cancelRunning"`
}

// DeleteResult 返回单条删除结果与释放体积。
type DeleteResult struct {
	ConversationID string `json:"conversationId"`
	FreedBytes     int64  `json:"freedBytes"`
}

// BatchDeleteRequest 定义批量永久删除入参。
type BatchDeleteRequest struct {
	Source          ClientSource `json:"source,omitempty"`
	ConversationIDs []string     `json:"conversationIds"`
	CancelRunning   bool         `json:"cancelRunning"`
	SkipPinned      bool         `json:"skipPinned"`
}

// BatchDeleteSkipped 记录批量删除中被安全策略自动跳过的会话。
type BatchDeleteSkipped struct {
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Reason string `json:"reason"`
}

// BatchDeleteFailure 记录批量删除中单条调用失败的错误详情。
type BatchDeleteFailure struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Error string `json:"error"`
}

// BatchDeleteResult 返回批量删除汇总结果。
type BatchDeleteResult struct {
	DeletedIDs   []string             `json:"deletedIds"`
	SkippedItems []BatchDeleteSkipped `json:"skippedItems"`
	FailedItems  []BatchDeleteFailure `json:"failedItems"`
	FreedBytes   int64                `json:"freedBytes"`
}

// ArchiveRequest 定义单条或批量归档/取消归档请求。
type ArchiveRequest struct {
	Source          ClientSource `json:"source,omitempty"`
	ConversationID  string       `json:"conversationId,omitempty"`
	ConversationIDs []string     `json:"conversationIds,omitempty"`
	Archived        bool         `json:"archived"`
}

// ArchiveResult 返回归档/取消归档执行结果。
type ArchiveResult struct {
	UpdatedIDs  []string             `json:"updatedIds"`
	FailedItems []BatchDeleteFailure `json:"failedItems"`
}
