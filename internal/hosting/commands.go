package hosting

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"antigravity-proxy/internal/db"
)

const (
	// SlashCommandTypeSystem Antigravity 系统内置斜杠指令。
	SlashCommandTypeSystem = "SLASH_COMMAND_TYPE_SYSTEM"
	// SlashCommandTypeSkill Antigravity 技能（内置 / 用户自定义 / 插件自定义）。
	SlashCommandTypeSkill = "SLASH_COMMAND_TYPE_SKILL"
	// SlashCommandTypeWorkflow 工作流类斜杠指令。
	SlashCommandTypeWorkflow = "SLASH_COMMAND_TYPE_WORKFLOW"

	// SlashCommandCategory* 供前端分组与筛选的归一化分类标识。
	SlashCommandCategorySystem   = "system"
	SlashCommandCategoryWorkflow = "workflow"
	SlashCommandCategoryUser     = "user"
	SlashCommandCategoryPlugin   = "plugin"
	SlashCommandCategoryBuiltin  = "builtin"
	SlashCommandCategoryOther    = "other"
)

var systemCommandOrder = map[string]int{
	"goal":     0,
	"plan":     1,
	"boost":    2,
	"teamwork": 3,
	"grill-me": 4,
	"learn":    5,
	"browser":  6,
	"schedule": 7,
	"compact":  8,
}

type rawSlashCommandItem struct {
	Info        SlashCommandInfo `json:"info"`
	Title       string           `json:"title"`
	Description string           `json:"description"`
}

func fallbackGoalInfo() SlashCommandInfo {
	return SlashCommandInfo{
		Name:            "goal",
		ModelFacingText: fallbackGoalInstruction,
		Type:            SlashCommandTypeSystem,
		Icon:            "timer",
	}
}

func fallbackGoalEntry() SlashCommandEntry {
	return SlashCommandEntry{
		Key:         "system:goal",
		Name:        "goal",
		Title:       "goal",
		Description: "Run until the specified goal is completely finished.",
		Category:    SlashCommandCategorySystem,
		Type:        SlashCommandTypeSystem,
		Icon:        "timer",
		HasText:     true,
		IsFallback:  true,
	}
}

// IsGoalSystemCommand 判断引用是否指向系统原生 /goal 指令。
func IsGoalSystemCommand(ref SlashCommandRef) bool {
	name := strings.TrimSpace(strings.TrimPrefix(ref.Name, "/"))
	if !strings.EqualFold(name, "goal") {
		return false
	}
	if strings.TrimSpace(ref.PluginName) != "" {
		return false
	}
	t := strings.TrimSpace(ref.Type)
	return t == "" || t == SlashCommandTypeSystem
}

// SlashCommandRefFromTask 将持久化的指令字段与旧 enableGoal 开关解析为统一指令引用。
// 规则：slashCommand 非空优先；为空时 enableGoal=true 兼容映射为系统 /goal，enableGoal=false 表示普通对话模式。
func SlashCommandRefFromTask(slashCmd, slashCmdType, slashCmdPlugin string, enableGoal bool) SlashCommandRef {
	name := strings.TrimSpace(strings.TrimPrefix(slashCmd, "/"))
	if name != "" {
		return SlashCommandRef{
			Name:       name,
			Type:       strings.TrimSpace(slashCmdType),
			PluginName: strings.TrimSpace(slashCmdPlugin),
		}
	}
	if enableGoal {
		return SlashCommandRef{
			Name: "goal",
			Type: SlashCommandTypeSystem,
		}
	}
	return SlashCommandRef{}
}

// HasGoalSystemCommand 判断指令列表中是否包含系统原生 /goal 指令。
func HasGoalSystemCommand(refs []SlashCommandRef) bool {
	for _, ref := range refs {
		if IsGoalSystemCommand(ref) {
			return true
		}
	}
	return false
}

func slashCommandRefIdentity(ref SlashCommandRef) string {
	if IsGoalSystemCommand(ref) {
		return "system:goal"
	}
	return strings.ToLower(strings.TrimSpace(ref.Name)) + "\x00" + strings.ToLower(strings.TrimSpace(ref.PluginName))
}

// NormalizeSlashCommandRefs 清洗并按选择顺序去重斜杠指令引用列表。
func NormalizeSlashCommandRefs(refs []SlashCommandRef) []SlashCommandRef {
	out := make([]SlashCommandRef, 0, len(refs))
	seen := make(map[string]struct{}, len(refs))
	for _, raw := range refs {
		name := strings.TrimSpace(strings.TrimPrefix(raw.Name, "/"))
		if name == "" {
			continue
		}
		ref := SlashCommandRef{
			Name:       name,
			Type:       strings.TrimSpace(raw.Type),
			PluginName: strings.TrimSpace(raw.PluginName),
		}
		if IsGoalSystemCommand(ref) {
			ref = SlashCommandRef{
				Name: "goal",
				Type: SlashCommandTypeSystem,
			}
		}
		id := slashCommandRefIdentity(ref)
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, ref)
	}
	return out
}

// SlashCommandRefsFromTask 将持久化多指令列表及旧字段解析为归一化有序指令引用列表。
// 当 slashCmds 非 nil（含显式空数组 []）时以多指令列表为准；为 nil 时回退至旧单指令三列与 enableGoal。
func SlashCommandRefsFromTask(slashCmds []db.HostingSlashCommand, slashCmd, slashCmdType, slashCmdPlugin string, enableGoal bool) []SlashCommandRef {
	if slashCmds != nil {
		refs := make([]SlashCommandRef, 0, len(slashCmds))
		for _, c := range slashCmds {
			refs = append(refs, SlashCommandRef{
				Name:       c.Name,
				Type:       c.Type,
				PluginName: c.PluginName,
			})
		}
		return NormalizeSlashCommandRefs(refs)
	}
	single := SlashCommandRefFromTask(slashCmd, slashCmdType, slashCmdPlugin, enableGoal)
	if single.Name == "" {
		return []SlashCommandRef{}
	}
	return NormalizeSlashCommandRefs([]SlashCommandRef{single})
}

// NormalizeSlashCommandListFields 归一化保存时的多指令列表，同时镜像首项至旧三列并同步派生 enableGoal。
func NormalizeSlashCommandListFields(refs []SlashCommandRef) (dbRefs []db.HostingSlashCommand, firstCmd, firstType, firstPlugin string, hasGoal bool) {
	normalized := NormalizeSlashCommandRefs(refs)
	dbRefs = make([]db.HostingSlashCommand, 0, len(normalized))
	for _, r := range normalized {
		dbRefs = append(dbRefs, db.HostingSlashCommand{
			Name:       r.Name,
			Type:       r.Type,
			PluginName: r.PluginName,
		})
	}
	if len(normalized) == 0 {
		return dbRefs, "", "", "", false
	}
	first := normalized[0]
	return dbRefs, first.Name, first.Type, first.PluginName, HasGoalSystemCommand(normalized)
}

// FormatSlashCommandSummary 生成供调度日志使用的简洁指令模式摘要。
func FormatSlashCommandSummary(refs []SlashCommandRef) string {
	normalized := NormalizeSlashCommandRefs(refs)
	if len(normalized) == 0 {
		return "普通模式"
	}
	if len(normalized) == 1 {
		ref := normalized[0]
		if IsGoalSystemCommand(ref) {
			return "/goal 托管模式"
		}
		if ref.PluginName != "" {
			return fmt.Sprintf("/%s 指令模式 (%s)", ref.Name, ref.PluginName)
		}
		return fmt.Sprintf("/%s 指令模式", ref.Name)
	}
	parts := make([]string, 0, len(normalized))
	for _, ref := range normalized {
		if ref.PluginName != "" {
			parts = append(parts, fmt.Sprintf("/%s(%s)", ref.Name, ref.PluginName))
		} else {
			parts = append(parts, "/"+ref.Name)
		}
	}
	return strings.Join(parts, " + ") + " 组合指令模式"
}

// NormalizeSlashCommandFields 归一化保存时的指令三列并同步派生 enableGoal，保证存量数据读写零歧义。
func NormalizeSlashCommandFields(slashCmd, slashCmdType, slashCmdPlugin string, enableGoal bool) (cmd, cmdType, cmdPlugin string, outEnableGoal bool) {
	ref := SlashCommandRefFromTask(slashCmd, slashCmdType, slashCmdPlugin, enableGoal)
	if ref.Name == "" {
		return "", "", "", false
	}
	if IsGoalSystemCommand(ref) {
		return "goal", SlashCommandTypeSystem, "", true
	}
	return ref.Name, ref.Type, ref.PluginName, false
}

func classifySlashCommand(info SlashCommandInfo) (category, pluginName, pluginLabel string) {
	switch strings.TrimSpace(info.Type) {
	case SlashCommandTypeSystem:
		return SlashCommandCategorySystem, "", ""
	case SlashCommandTypeWorkflow:
		return SlashCommandCategoryWorkflow, "", ""
	}

	if info.Plugin != nil && strings.TrimSpace(info.Plugin.Name) != "" {
		pName := strings.TrimSpace(info.Plugin.Name)
		pLabel := strings.TrimSpace(info.Plugin.DisplayName)
		if pLabel == "" {
			pLabel = pName
		}
		return SlashCommandCategoryPlugin, pName, pLabel
	}

	normPath := strings.ToLower(strings.ReplaceAll(info.DefinitionPath, "\\", "/"))
	if strings.Contains(normPath, "/.agents/") {
		return SlashCommandCategoryUser, "", ""
	}
	if strings.Contains(normPath, "/builtin/") {
		return SlashCommandCategoryBuiltin, "", ""
	}
	return SlashCommandCategoryOther, "", ""
}

func buildSlashCommandKey(info SlashCommandInfo, category, pluginName string) string {
	name := strings.TrimSpace(info.Name)
	if category == SlashCommandCategoryPlugin && pluginName != "" {
		return fmt.Sprintf("plugin:%s:%s", pluginName, name)
	}
	return fmt.Sprintf("%s:%s", category, name)
}

func categoryRank(cat string) int {
	switch cat {
	case SlashCommandCategorySystem:
		return 0
	case SlashCommandCategoryWorkflow:
		return 1
	case SlashCommandCategoryUser:
		return 2
	case SlashCommandCategoryPlugin:
		return 3
	case SlashCommandCategoryBuiltin:
		return 4
	default:
		return 5
	}
}

func sortSlashCommandEntries(entries []SlashCommandEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		ra, rb := categoryRank(a.Category), categoryRank(b.Category)
		if ra != rb {
			return ra < rb
		}
		if a.Category == SlashCommandCategorySystem {
			oa, oka := systemCommandOrder[strings.ToLower(a.Name)]
			ob, okb := systemCommandOrder[strings.ToLower(b.Name)]
			if oka && okb && oa != ob {
				return oa < ob
			}
			if oka != okb {
				return oka
			}
		}
		if a.Category == SlashCommandCategoryPlugin {
			la := strings.ToLower(a.PluginLabel)
			lb := strings.ToLower(b.PluginLabel)
			if la != lb {
				return la < lb
			}
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
}

func (c *HubClient) resolveModelForSlashQuery(ctx context.Context, inst *HubInstance, modelID string) string {
	resolved := strings.TrimSpace(modelID)
	if resolved != "" {
		return resolved
	}
	if defaultID, _, err := c.fetchUserStatusModels(ctx, inst); err == nil && strings.TrimSpace(defaultID) != "" {
		return strings.TrimSpace(defaultID)
	}
	return defaultGoalModelID
}

func (c *HubClient) fetchSlashCommands(ctx context.Context, inst *HubInstance, workspaceURI, modelID string) ([]rawSlashCommandItem, error) {
	wsURIs := []string{}
	if trimmed := strings.TrimSpace(workspaceURI); trimmed != "" {
		canonicalURI, _ := NormalizeWorkspaceURIAndPath(trimmed)
		if canonicalURI == "" {
			canonicalURI = trimmed
		}
		wsURIs = []string{ToAntigravityEncodedURI(canonicalURI)}
	}

	resolvedModel := c.resolveModelForSlashQuery(ctx, inst, modelID)
	reqBody := map[string]any{
		"metadata":      map[string]any{"ideName": "antigravity"},
		"workspaceUris": wsURIs,
		"cascadeConfig": map[string]any{
			"plannerConfig": map[string]any{
				"requestedModel": buildModelOrAlias(resolvedModel),
			},
		},
	}

	var resp struct {
		Commands []rawSlashCommandItem `json:"commands"`
	}
	if err := c.doRPC(ctx, inst, "GetSlashCommands", reqBody, &resp); err != nil {
		return nil, err
	}
	return resp.Commands, nil
}

// ListSlashCommands 查询 Antigravity 客户端全部可用斜杠指令（系统/工作流/自定义技能/插件指令/内置技能）。
// Hub 离线或 RPC 失败时返回 Online=false 与内置 /goal 兜底条目，确保离线状态界面仍可配置。
func (c *HubClient) ListSlashCommands(ctx context.Context, workspaceURI, modelID string) SlashCommandCatalog {
	fetchedAt := time.Now().Format(time.RFC3339)
	inst, err := c.DiscoverHub(ctx)
	if err != nil {
		return SlashCommandCatalog{
			Online:       false,
			Error:        err.Error(),
			WorkspaceURI: strings.TrimSpace(workspaceURI),
			Commands:     []SlashCommandEntry{fallbackGoalEntry()},
			FetchedAt:    fetchedAt,
		}
	}

	rawItems, err := c.fetchSlashCommands(ctx, inst, workspaceURI, modelID)
	if err != nil {
		return SlashCommandCatalog{
			Online:       false,
			Error:        err.Error(),
			WorkspaceURI: strings.TrimSpace(workspaceURI),
			Commands:     []SlashCommandEntry{fallbackGoalEntry()},
			FetchedAt:    fetchedAt,
		}
	}

	entries := make([]SlashCommandEntry, 0, len(rawItems))
	seenKeys := make(map[string]int, len(rawItems))
	for _, raw := range rawItems {
		name := strings.TrimSpace(raw.Info.Name)
		if name == "" {
			continue
		}
		cat, pluginName, pluginLabel := classifySlashCommand(raw.Info)
		key := buildSlashCommandKey(raw.Info, cat, pluginName)
		seenKeys[key]++
		if seenKeys[key] > 1 {
			key = fmt.Sprintf("%s#%d", key, seenKeys[key])
		}
		entries = append(entries, SlashCommandEntry{
			Key:            key,
			Name:           name,
			DisplayName:    strings.TrimSpace(raw.Info.DisplayName),
			Title:          strings.TrimSpace(raw.Title),
			Description:    strings.TrimSpace(raw.Description),
			Category:       cat,
			Type:           strings.TrimSpace(raw.Info.Type),
			Icon:           strings.TrimSpace(raw.Info.Icon),
			PluginName:     pluginName,
			PluginLabel:    pluginLabel,
			DefinitionPath: strings.TrimSpace(raw.Info.DefinitionPath),
			HasText:        strings.TrimSpace(raw.Info.ModelFacingText) != "",
		})
	}

	sortSlashCommandEntries(entries)
	return SlashCommandCatalog{
		Online:       true,
		WorkspaceURI: strings.TrimSpace(workspaceURI),
		Commands:     entries,
		FetchedAt:    fetchedAt,
	}
}

func matchSlashCommand(items []rawSlashCommandItem, target SlashCommandRef) (SlashCommandInfo, bool) {
	wantName := strings.TrimSpace(strings.TrimPrefix(target.Name, "/"))
	if wantName == "" {
		return SlashCommandInfo{}, false
	}
	wantType := strings.TrimSpace(target.Type)
	wantPlugin := strings.TrimSpace(target.PluginName)

	itemPlugin := func(it rawSlashCommandItem) string {
		if it.Info.Plugin == nil {
			return ""
		}
		return strings.TrimSpace(it.Info.Plugin.Name)
	}

	// 1. 精确匹配 (name, type, plugin)
	if wantType != "" && wantPlugin != "" {
		for _, it := range items {
			if it.Info.Name == wantName && it.Info.Type == wantType && itemPlugin(it) == wantPlugin {
				return it.Info, true
			}
		}
	}
	// 2. 匹配 (name, plugin)
	if wantPlugin != "" {
		for _, it := range items {
			if it.Info.Name == wantName && itemPlugin(it) == wantPlugin {
				return it.Info, true
			}
		}
	}
	// 3. 匹配 (name, type)（未指定 plugin 时优先非插件同名项，其次任意匹配）
	if wantType != "" {
		var fallback *SlashCommandInfo
		for i := range items {
			it := items[i]
			if it.Info.Name == wantName && it.Info.Type == wantType {
				if itemPlugin(it) == "" {
					return it.Info, true
				}
				if fallback == nil {
					copied := it.Info
					fallback = &copied
				}
			}
		}
		if fallback != nil {
			return *fallback, true
		}
	}
	// 4. 仅按 name 兜底（仅当无 plugin 约束或存在唯一同名项时）
	var matches []SlashCommandInfo
	for _, it := range items {
		if it.Info.Name == wantName {
			matches = append(matches, it.Info)
		}
	}
	if len(matches) == 1 {
		return matches[0], true
	}
	if wantPlugin == "" {
		for _, m := range matches {
			if m.Plugin == nil || strings.TrimSpace(m.Plugin.Name) == "" {
				return m, true
			}
		}
	}
	return SlashCommandInfo{}, false
}

// ResolveSlashCommand 从本地 Hub 实时解析指定斜杠指令的完整定义。
// 系统 /goal 指令在 RPC 不可达或缺失时回退内置标准定义；其他指令缺失时显式返回错误避免静默吞没。
func (c *HubClient) ResolveSlashCommand(ctx context.Context, inst *HubInstance, workspaceURI, modelID string, target SlashCommandRef) (SlashCommandInfo, error) {
	if strings.TrimSpace(strings.TrimPrefix(target.Name, "/")) == "" {
		return SlashCommandInfo{}, nil
	}
	infos, err := c.ResolveSlashCommands(ctx, inst, workspaceURI, modelID, []SlashCommandRef{target})
	if err != nil {
		return SlashCommandInfo{}, err
	}
	if len(infos) == 0 {
		return SlashCommandInfo{}, nil
	}
	return infos[0], nil
}

// ResolveSlashCommands 仅发起一次 GetSlashCommands RPC，按输入顺序批量解析多个斜杠指令定义。
// 若所有目标均为系统 /goal 且 RPC 不可达，则回退内置 /goal 定义；任一非 /goal 指令失败或缺失时返回显式错误。
func (c *HubClient) ResolveSlashCommands(ctx context.Context, inst *HubInstance, workspaceURI, modelID string, targets []SlashCommandRef) ([]SlashCommandInfo, error) {
	normalized := NormalizeSlashCommandRefs(targets)
	if len(normalized) == 0 {
		return nil, nil
	}

	items, err := c.fetchSlashCommands(ctx, inst, workspaceURI, modelID)
	if err != nil {
		if len(normalized) == 1 && IsGoalSystemCommand(normalized[0]) {
			return []SlashCommandInfo{fallbackGoalInfo()}, nil
		}
		var names []string
		for _, ref := range normalized {
			if !IsGoalSystemCommand(ref) {
				names = append(names, "/"+ref.Name)
			}
		}
		if len(names) == 0 {
			return []SlashCommandInfo{fallbackGoalInfo()}, nil
		}
		return nil, fmt.Errorf("获取 Antigravity 指令 %s 失败: %w", strings.Join(names, ", "), err)
	}

	resolved := make([]SlashCommandInfo, 0, len(normalized))
	for _, ref := range normalized {
		if info, ok := matchSlashCommand(items, ref); ok {
			resolved = append(resolved, info)
			continue
		}
		if IsGoalSystemCommand(ref) {
			resolved = append(resolved, fallbackGoalInfo())
			continue
		}
		if ref.PluginName != "" {
			return nil, fmt.Errorf("未在 Antigravity 中找到插件 [%s] 的指令 /%s（请确认插件仍已启用）", ref.PluginName, ref.Name)
		}
		return nil, fmt.Errorf("未在 Antigravity 中找到指令 /%s（请确认该指令或技能仍可用）", ref.Name)
	}
	return resolved, nil
}
