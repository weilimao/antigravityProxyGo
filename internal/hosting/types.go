package hosting

// HubInstance 描述本地 Antigravity Daemon hub_*.json 中的单个实例。
type HubInstance struct {
	PID           int    `json:"pid"`
	HTTPSPort     int    `json:"httpsPort"`
	HTTPPort      int    `json:"httpPort"`
	LSVersion     string `json:"lsVersion"`
	CSRFToken     string `json:"csrfToken"`
	SubclientType string `json:"subclientType,omitempty"`
	FileName      string `json:"-"`
}

// HubStatus 对前端展示当前 Antigravity 桌面端连接状态。
type HubStatus struct {
	Online    bool   `json:"online"`
	Port      int    `json:"port"`
	PID       int    `json:"pid"`
	Version   string `json:"version"`
	UserEmail string `json:"userEmail"`
	Error     string `json:"error,omitempty"`
}

// WorkspaceProject 表示一个可托管的 Antigravity 桌面端工作区工程。
type WorkspaceProject struct {
	URI          string `json:"uri"`
	Path         string `json:"path"`
	Name         string `json:"name"`
	ProjectID    string `json:"projectId,omitempty"`
	Source       string `json:"source"` // "open", "trajectory", "project", "recent"
	IsOpen       bool   `json:"isOpen"`
	ActiveRuns   int    `json:"activeRuns"`
	LastModified string `json:"lastModified,omitempty"`
}

// RegisteredProject 表示 Antigravity LanguageServer 中登记的原生项目及其关联目录 URI。
type RegisteredProject struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	FolderURIs []string `json:"folderUris"`
}

// ModelOption 表示 Antigravity 桌面端当前可用模型选项。
type ModelOption struct {
	Label   string `json:"label"`
	ModelID string `json:"modelId"`
	Alias   string `json:"alias,omitempty"`
}

// CascadeSummary 表示从 GetAllCascadeTrajectories 解析出的会话摘要。
type CascadeSummary struct {
	CascadeID        string   `json:"cascadeId"`
	Summary          string   `json:"summary"`
	Status           string   `json:"status"`
	WorkspaceURIs    []string `json:"workspaceUris"`
	LastModifiedTime string   `json:"lastModifiedTime"`
	IsWaitingUser    bool     `json:"isWaitingUser"`
	WaitingSummary   string   `json:"waitingSummary,omitempty"`
}

// FocusResult 表示「定位查看会话」返回的工作区聚焦状态与会话详情。
type FocusResult struct {
	CascadeID      string `json:"cascadeId"`
	Summary        string `json:"summary"`
	Status         string `json:"status"`
	IsWaitingUser  bool   `json:"isWaitingUser"`
	WaitingSummary string `json:"waitingSummary,omitempty"`
	WorkspacePath  string `json:"workspacePath"`
	WindowFocused  bool   `json:"windowFocused"`
}

// SlashCommandInfo 对应 .exa.codeium_common_pb.SlashCommandInfo。
type SlashCommandInfo struct {
	Name            string `json:"name"`
	ModelFacingText string `json:"modelFacingText,omitempty"`
	Type            string `json:"type"`
	Icon            string `json:"icon,omitempty"`
	DefinitionPath  string `json:"definitionPath,omitempty"`
	DisplayName     string `json:"displayName,omitempty"`
}
