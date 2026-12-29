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
	Label                string `json:"label"`
	ModelID              string `json:"modelId"`
	Alias                string `json:"alias,omitempty"`
	ModelKey             string `json:"modelKey,omitempty"`
	TagTitle             string `json:"tagTitle,omitempty"`
	TagDescription       string `json:"tagDescription,omitempty"`
	ThinkingLevel        int    `json:"thinkingLevel,omitempty"`
	IsOrchestratorPreset bool   `json:"isOrchestratorPreset,omitempty"`
}

// ModelVariant 表示某个模型族下的单个思考深度变体。
type ModelVariant struct {
	ModelID             string `json:"modelId"`
	Alias               string `json:"alias,omitempty"`
	ModelKey            string `json:"modelKey,omitempty"`
	Label               string `json:"label"`
	ThinkingSuffix      string `json:"thinkingSuffix"`
	ThinkingDisplayName string `json:"thinkingDisplayName"`
	ThinkingLevel       int    `json:"thinkingLevel,omitempty"`
	TagTitle            string `json:"tagTitle,omitempty"`
	TagDescription      string `json:"tagDescription,omitempty"`
}

// ModelGroup 表示按模型族聚合后的模型选项及可选思考深度列表。
type ModelGroup struct {
	GroupKey         string         `json:"groupKey"`
	DisplayName      string         `json:"displayName"`
	TagTitle         string         `json:"tagTitle,omitempty"`
	TagDescription   string         `json:"tagDescription,omitempty"`
	DefaultVariantID string         `json:"defaultVariantId,omitempty"`
	Variants         []ModelVariant `json:"variants"`
}

// OrchestratorCatalog 描述 Orchestrator 模式的预设枚举、动态执行器及可组合规划器模型族。
type OrchestratorCatalog struct {
	ExecutorModelID       string        `json:"executorModelId,omitempty"`
	ExecutorLabel         string        `json:"executorLabel,omitempty"`
	Presets               []ModelOption `json:"presets"`
	Planners              []ModelGroup  `json:"planners"`
	DefaultPlannerModelID string        `json:"defaultPlannerModelId,omitempty"`
	Source                string        `json:"source"`
}

// ModelCatalog 描述从 Antigravity Hub 聚合得到的完整模型目录（同时保留扁平列表兼容旧调用方）。
type ModelCatalog struct {
	DefaultModelID string              `json:"defaultModelId,omitempty"`
	Models         []ModelOption       `json:"models"`
	Groups         []ModelGroup        `json:"groups"`
	Ungrouped      []ModelOption       `json:"ungrouped"`
	Orchestrator   OrchestratorCatalog `json:"orchestrator"`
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

// SlashCommandPlugin 描述斜杠指令所属的插件元信息。
type SlashCommandPlugin struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName,omitempty"`
	Logo        string `json:"logo,omitempty"`
}

// SlashCommandInfo 对应 .exa.codeium_common_pb.SlashCommandInfo。
type SlashCommandInfo struct {
	Name            string              `json:"name"`
	ModelFacingText string              `json:"modelFacingText,omitempty"`
	Type            string              `json:"type"`
	Icon            string              `json:"icon,omitempty"`
	DefinitionPath  string              `json:"definitionPath,omitempty"`
	DisplayName     string              `json:"displayName,omitempty"`
	Logo            string              `json:"logo,omitempty"`
	Plugin          *SlashCommandPlugin `json:"plugin,omitempty"`
}

// SlashCommandRef 表示任务持久化或派发时引用的单个斜杠指令标识。
type SlashCommandRef struct {
	Name       string `json:"name"`
	Type       string `json:"type,omitempty"`
	PluginName string `json:"pluginName,omitempty"`
}

// SlashCommandEntry 表示返回给前端下拉列表展示的轻量斜杠指令条目（省略大体积 modelFacingText）。
type SlashCommandEntry struct {
	Key            string `json:"key"`
	Name           string `json:"name"`
	DisplayName    string `json:"displayName,omitempty"`
	Title          string `json:"title,omitempty"`
	Description    string `json:"description,omitempty"`
	Category       string `json:"category"` // "system" | "workflow" | "user" | "plugin" | "builtin" | "other"
	Type           string `json:"type"`
	Icon           string `json:"icon,omitempty"`
	PluginName     string `json:"pluginName,omitempty"`
	PluginLabel    string `json:"pluginLabel,omitempty"`
	DefinitionPath string `json:"definitionPath,omitempty"`
	HasText        bool   `json:"hasText"`
	IsFallback     bool   `json:"isFallback,omitempty"`
}

// SlashCommandCatalog 描述从 Antigravity Hub 实时聚合的斜杠指令目录。
type SlashCommandCatalog struct {
	Online       bool                `json:"online"`
	Error        string              `json:"error,omitempty"`
	WorkspaceURI string              `json:"workspaceUri,omitempty"`
	Commands     []SlashCommandEntry `json:"commands"`
	FetchedAt    string              `json:"fetchedAt"`
}
