package hosting

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

const availableModelsTimeout = 2 * time.Second

type rawClientModelConfig struct {
	Label          string           `json:"label"`
	ModelOrAlias   modelOrAliasJSON `json:"modelOrAlias"`
	ModelID        string           `json:"modelId"`
	TagTitle       string           `json:"tagTitle"`
	TagDescription string           `json:"tagDescription"`
}

type rawModelVariantList struct {
	DisplayName             string `json:"displayName"`
	SupportedThinkingLevels []struct {
		ThinkingSuffix      string `json:"thinkingSuffix"`
		ThinkingDisplayName string `json:"thinkingDisplayName"`
	} `json:"supportedThinkingLevels"`
}

type rawOrchestratorModelRoles struct {
	Orchestrators []string `json:"orchestrators"`
	Executors     []string `json:"executors"`
}

type rawClientModelSort struct {
	Name   string `json:"name"`
	Groups []struct {
		GroupName   string   `json:"groupName"`
		ModelLabels []string `json:"modelLabels"`
	} `json:"groups"`
}

type availableModelsMeta struct {
	executorModelID   string
	executorModelKey  string
	executorLabel     string
	thinkingByEnum    map[string]int
	thinkingByKey     map[string]int
	displayByEnum     map[string]string
	keyByEnum         map[string]string
	planExecuteByEnum map[string]string
}

func isOrchestratorPresetConfig(cfg rawClientModelConfig) bool {
	if strings.Contains(strings.ToLower(cfg.ModelID), "orchestrator") {
		return true
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(cfg.Label)), "orchestrator")
}

func buildLabelOrder(sorts []rawClientModelSort, configs []rawClientModelConfig) map[string]int {
	order := make(map[string]int, len(configs))
	idx := 0
	for _, s := range sorts {
		for _, g := range s.Groups {
			for _, label := range g.ModelLabels {
				if _, exists := order[label]; !exists {
					order[label] = idx
					idx++
				}
			}
		}
	}
	for _, cfg := range configs {
		if _, exists := order[cfg.Label]; !exists {
			order[cfg.Label] = idx
			idx++
		}
	}
	return order
}

func (c *HubClient) fetchAvailableModelsMeta(ctx context.Context, inst *HubInstance) availableModelsMeta {
	meta := availableModelsMeta{
		thinkingByEnum:    make(map[string]int),
		thinkingByKey:     make(map[string]int),
		displayByEnum:     make(map[string]string),
		keyByEnum:         make(map[string]string),
		planExecuteByEnum: make(map[string]string),
	}

	probeCtx, cancel := context.WithTimeout(ctx, availableModelsTimeout)
	defer cancel()

	var resp struct {
		Response struct {
			Models map[string]struct {
				DisplayName      string `json:"displayName"`
				Model            string `json:"model"`
				ThinkingLevel    int    `json:"thinkingLevel"`
				ModelExperiments struct {
					Experiments map[string]struct {
						StringValue string `json:"stringValue"`
					} `json:"experiments"`
				} `json:"modelExperiments"`
			} `json:"models"`
		} `json:"response"`
	}
	if err := c.doRPC(probeCtx, inst, "GetAvailableModels", map[string]any{}, &resp); err != nil {
		return meta
	}

	// 先建立模型枚举/键的思考档位与展示名索引。
	var workerEnum, workerKey, workerLabel string
	keys := make([]string, 0, len(resp.Response.Models))
	for k := range resp.Response.Models {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		m := resp.Response.Models[key]
		if m.ThinkingLevel > 0 {
			meta.thinkingByKey[key] = m.ThinkingLevel
			if m.Model != "" {
				meta.thinkingByEnum[m.Model] = m.ThinkingLevel
			}
		}
		if m.Model != "" {
			meta.keyByEnum[m.Model] = key
			if m.DisplayName != "" {
				meta.displayByEnum[m.Model] = m.DisplayName
			}
		}
		if key == "gemini-flash-worker-agy" && m.Model != "" {
			workerEnum = m.Model
			workerKey = key
			workerLabel = m.DisplayName
		}
	}

	// 从各模型的 plan-execute-config 实验参数动态解析执行器模型枚举，建立按模型枚举索引并选定默认执行器。
	for _, key := range keys {
		m := resp.Response.Models[key]
		exp, ok := m.ModelExperiments.Experiments["plan-execute-config"]
		if !ok || strings.TrimSpace(exp.StringValue) == "" {
			continue
		}
		var cfg struct {
			ExecutionModel string `json:"executionModel"`
		}
		if err := json.Unmarshal([]byte(exp.StringValue), &cfg); err != nil {
			continue
		}
		execID := strings.TrimSpace(cfg.ExecutionModel)
		if execID == "" {
			continue
		}
		if m.Model != "" {
			meta.planExecuteByEnum[m.Model] = execID
		}
		if meta.executorModelID == "" && strings.Contains(strings.ToLower(key), "orchestrator") {
			meta.executorModelID = execID
			meta.executorModelKey = meta.keyByEnum[meta.executorModelID]
			meta.executorLabel = meta.displayByEnum[meta.executorModelID]
		}
	}

	if meta.executorModelID == "" && workerEnum != "" {
		meta.executorModelID = workerEnum
		meta.executorModelKey = workerKey
		meta.executorLabel = workerLabel
	}
	return meta
}

func resolveDefaultVariantID(variants []ModelVariant, defaultModelID string) string {
	for _, v := range variants {
		if strings.EqualFold(v.ThinkingSuffix, "medium") {
			return v.ModelID
		}
	}
	if defaultModelID != "" {
		for _, v := range variants {
			if v.ModelID == defaultModelID {
				return v.ModelID
			}
		}
	}
	if len(variants) > 0 {
		return variants[0].ModelID
	}
	return ""
}

func buildModelCatalog(
	defaultID string,
	configs []rawClientModelConfig,
	sorts []rawClientModelSort,
	grouped map[string]rawModelVariantList,
	roles *rawOrchestratorModelRoles,
	avail availableModelsMeta,
) ModelCatalog {
	labelOrder := buildLabelOrder(sorts, configs)

	byModelKey := make(map[string]rawClientModelConfig, len(configs))
	flatModels := make([]ModelOption, 0, len(configs))
	presets := make([]ModelOption, 0)
	usedKeys := make(map[string]bool)

	sortedConfigs := make([]rawClientModelConfig, len(configs))
	copy(sortedConfigs, configs)
	sort.SliceStable(sortedConfigs, func(i, j int) bool {
		return labelOrder[sortedConfigs[i].Label] < labelOrder[sortedConfigs[j].Label]
	})

	for _, cfg := range sortedConfigs {
		id := cfg.ModelOrAlias.firstID()
		if id == "" {
			continue
		}
		thinking := avail.thinkingByEnum[id]
		if thinking == 0 && cfg.ModelID != "" {
			thinking = avail.thinkingByKey[cfg.ModelID]
		}
		isPreset := isOrchestratorPresetConfig(cfg)
		opt := ModelOption{
			Label:                cfg.Label,
			ModelID:              id,
			Alias:                cfg.ModelOrAlias.Alias,
			ModelKey:             cfg.ModelID,
			TagTitle:             cfg.TagTitle,
			TagDescription:       cfg.TagDescription,
			ThinkingLevel:        thinking,
			IsOrchestratorPreset: isPreset,
		}
		flatModels = append(flatModels, opt)
		if cfg.ModelID != "" {
			byModelKey[cfg.ModelID] = cfg
		}
		if isPreset {
			presets = append(presets, opt)
		}
	}

	if defaultID == "" && len(flatModels) > 0 {
		defaultID = flatModels[0].ModelID
	}

	type scoredGroup struct {
		group ModelGroup
		order int
	}
	scored := make([]scoredGroup, 0, len(grouped))
	for groupKey, rawGrp := range grouped {
		variants := make([]ModelVariant, 0, len(rawGrp.SupportedThinkingLevels))
		minOrder := len(configs) + 1000
		tagTitle := ""
		tagDesc := ""

		for _, lvl := range rawGrp.SupportedThinkingLevels {
			variantKey := groupKey + "-" + lvl.ThinkingSuffix
			cfg, ok := byModelKey[variantKey]
			if !ok {
				continue
			}
			id := cfg.ModelOrAlias.firstID()
			if id == "" {
				continue
			}
			usedKeys[variantKey] = true
			if ord, exists := labelOrder[cfg.Label]; exists && ord < minOrder {
				minOrder = ord
			}
			if tagTitle == "" && cfg.TagTitle != "" {
				tagTitle = cfg.TagTitle
			}
			if tagDesc == "" && cfg.TagDescription != "" {
				tagDesc = cfg.TagDescription
			}
			thinking := avail.thinkingByEnum[id]
			if thinking == 0 {
				thinking = avail.thinkingByKey[cfg.ModelID]
			}
			variants = append(variants, ModelVariant{
				ModelID:             id,
				Alias:               cfg.ModelOrAlias.Alias,
				ModelKey:            cfg.ModelID,
				Label:               cfg.Label,
				ThinkingSuffix:      lvl.ThinkingSuffix,
				ThinkingDisplayName: lvl.ThinkingDisplayName,
				ThinkingLevel:       thinking,
				TagTitle:            cfg.TagTitle,
				TagDescription:      cfg.TagDescription,
			})
		}

		if len(variants) == 0 {
			continue
		}
		displayName := strings.TrimSpace(rawGrp.DisplayName)
		if displayName == "" {
			displayName = groupKey
		}
		scored = append(scored, scoredGroup{
			order: minOrder,
			group: ModelGroup{
				GroupKey:         groupKey,
				DisplayName:      displayName,
				TagTitle:         tagTitle,
				TagDescription:   tagDesc,
				DefaultVariantID: resolveDefaultVariantID(variants, defaultID),
				Variants:         variants,
			},
		})
	}

	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].order != scored[j].order {
			return scored[i].order < scored[j].order
		}
		return scored[i].group.GroupKey < scored[j].group.GroupKey
	})

	groups := make([]ModelGroup, 0, len(scored))
	groupsByKey := make(map[string]ModelGroup, len(scored))
	for _, s := range scored {
		groups = append(groups, s.group)
		groupsByKey[s.group.GroupKey] = s.group
	}

	ungrouped := make([]ModelOption, 0)
	for _, opt := range flatModels {
		if opt.IsOrchestratorPreset {
			continue
		}
		if opt.ModelKey != "" && usedKeys[opt.ModelKey] {
			continue
		}
		ungrouped = append(ungrouped, opt)
	}

	orch := buildOrchestratorCatalog(presets, groups, groupsByKey, flatModels, roles, avail)

	return ModelCatalog{
		DefaultModelID: defaultID,
		Models:         flatModels,
		Groups:         groups,
		Ungrouped:      ungrouped,
		Orchestrator:   orch,
	}
}

func resolveRoleModelID(token string, flatModels []ModelOption, avail availableModelsMeta) string {
	t := strings.TrimSpace(token)
	if t == "" {
		return ""
	}
	for _, m := range flatModels {
		if m.ModelID == t || m.ModelKey == t || m.Label == t {
			return m.ModelID
		}
	}
	for enumID, key := range avail.keyByEnum {
		if key == t {
			return enumID
		}
	}
	return t
}

func buildOrchestratorCatalog(
	presets []ModelOption,
	groups []ModelGroup,
	groupsByKey map[string]ModelGroup,
	flatModels []ModelOption,
	roles *rawOrchestratorModelRoles,
	avail availableModelsMeta,
) OrchestratorCatalog {
	execID := avail.executorModelID
	execLabel := avail.executorLabel
	if roles != nil && execID == "" && len(roles.Executors) > 0 {
		execID = resolveRoleModelID(roles.Executors[0], flatModels, avail)
		execLabel = avail.displayByEnum[execID]
	}

	planners := make([]ModelGroup, 0)
	source := "presets"

	if roles != nil && len(roles.Orchestrators) > 0 {
		seen := make(map[string]bool)
		for _, raw := range roles.Orchestrators {
			key := strings.TrimSpace(raw)
			if key == "" {
				continue
			}
			if g, ok := groupsByKey[key]; ok {
				if !seen[g.GroupKey] {
					seen[g.GroupKey] = true
					planners = append(planners, g)
				}
				continue
			}
			matched := false
			for _, g := range groups {
				if seen[g.GroupKey] {
					continue
				}
				if strings.EqualFold(g.DisplayName, key) {
					seen[g.GroupKey] = true
					planners = append(planners, g)
					matched = true
					break
				}
				for _, v := range g.Variants {
					if v.ModelID == key || v.ModelKey == key || v.Label == key {
						seen[g.GroupKey] = true
						planners = append(planners, g)
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
		}
		if len(planners) > 0 {
			source = "roles"
		}
	}

	if len(planners) == 0 && execID != "" && len(groups) > 0 {
		for _, g := range groups {
			if avail.executorModelKey != "" && g.GroupKey == avail.executorModelKey {
				continue
			}
			planners = append(planners, g)
		}
		source = "presets+groups"
	}

	defaultPlanner := ""
	if len(presets) > 0 {
		defaultPlanner = presets[0].ModelID
	} else if len(planners) > 0 {
		defaultPlanner = planners[0].DefaultVariantID
	}

	return OrchestratorCatalog{
		ExecutorModelID:       execID,
		ExecutorLabel:         execLabel,
		Presets:               presets,
		Planners:              planners,
		DefaultPlannerModelID: defaultPlanner,
		Source:                source,
	}
}

func (c *HubClient) fetchUserStatusCatalog(ctx context.Context, inst *HubInstance, includeAvailableMeta bool) (ModelCatalog, error) {
	var resp struct {
		UserStatus struct {
			CascadeModelConfigData struct {
				DefaultOverrideModelConfig struct {
					ModelOrAlias modelOrAliasJSON `json:"modelOrAlias"`
				} `json:"defaultOverrideModelConfig"`
				ClientModelConfigs     []rawClientModelConfig         `json:"clientModelConfigs"`
				ClientModelSorts       []rawClientModelSort           `json:"clientModelSorts"`
				GroupedModels          map[string]rawModelVariantList `json:"groupedModels"`
				OrchestratorModelRoles *rawOrchestratorModelRoles     `json:"orchestratorModelRoles"`
			} `json:"cascadeModelConfigData"`
		} `json:"userStatus"`
	}
	if err := c.doRPC(ctx, inst, "GetUserStatus", map[string]any{}, &resp); err != nil {
		return ModelCatalog{}, err
	}

	var avail availableModelsMeta
	if includeAvailableMeta {
		avail = c.fetchAvailableModelsMeta(ctx, inst)
	}

	data := resp.UserStatus.CascadeModelConfigData
	defaultID := data.DefaultOverrideModelConfig.ModelOrAlias.firstID()
	catalog := buildModelCatalog(
		defaultID,
		data.ClientModelConfigs,
		data.ClientModelSorts,
		data.GroupedModels,
		data.OrchestratorModelRoles,
		avail,
	)
	return catalog, nil
}

// GetModelCatalog 查询 Antigravity 桌面端完整模型目录（包含分组、排序与 Orchestrator 动态执行器元信息）。
func (c *HubClient) GetModelCatalog(ctx context.Context) (ModelCatalog, error) {
	inst, err := c.DiscoverHub(ctx)
	if err != nil {
		return ModelCatalog{}, err
	}
	return c.fetchUserStatusCatalog(ctx, inst, true)
}
