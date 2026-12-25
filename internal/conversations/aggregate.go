package conversations

import (
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"antigravity-proxy/internal/hosting"
)

func normalizePathKey(localPath string) string {
	clean := filepath.Clean(localPath)
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func looksLikeRawPath(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return true
	}
	return strings.Contains(trimmed, `\`) || strings.Contains(trimmed, "/") || (len(trimmed) >= 2 && trimmed[1] == ':')
}

func pickDisplayProjectName(currentName, candidateName, localPath string) string {
	cand := strings.TrimSpace(candidateName)
	curr := strings.TrimSpace(currentName)
	base := filepath.Base(localPath)
	if base == "" || base == "." || base == string(filepath.Separator) {
		base = localPath
	}
	if curr != "" && !looksLikeRawPath(curr) {
		return curr
	}
	if cand != "" && !looksLikeRawPath(cand) {
		return cand
	}
	return base
}

func (s *Service) conversationDiskBytesForSource(source ClientSource, id string) int64 {
	convDir := s.conversationsDirForSource(source)
	if convDir == "" || id == "" {
		return 0
	}
	// 防止非法路径字符逃逸目录
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return 0
	}
	suffixes := []string{".db", ".db-wal", ".db-shm"}
	if source == SourceCLI {
		suffixes = append(suffixes, ".pb")
	}
	var total int64
	for _, suffix := range suffixes {
		full := filepath.Join(convDir, id+suffix)
		if info, err := s.statFn(full); err == nil && !info.IsDir() {
			total += info.Size()
		}
	}
	return total
}

func (s *Service) conversationDiskBytes(id string) int64 {
	return s.conversationDiskBytesForSource(SourceApp, id)
}

func (s *Service) buildSnapshot(
	inst *hosting.HubInstance,
	status hosting.HubStatus,
	rawProjects []hosting.RegisteredProject,
	workspaces []hosting.WorkspaceProject,
	rawConvs []rawConversation,
	taskRefs map[string]string,
) *conversationSnapshot {
	groupByKey := make(map[string]*ProjectGroup)
	keyOrder := make([]string, 0, len(rawProjects)+len(workspaces)+2)
	projIDToKey := make(map[string]string, len(rawProjects))

	openPathKeys := make(map[string]bool, len(workspaces))
	for _, ws := range workspaces {
		if ws.Path != "" && ws.IsOpen {
			openPathKeys[normalizePathKey(ws.Path)] = true
		}
	}

	ensureGroup := func(key string, create func() *ProjectGroup) *ProjectGroup {
		if g, ok := groupByKey[key]; ok {
			return g
		}
		g := create()
		groupByKey[key] = g
		keyOrder = append(keyOrder, key)
		return g
	}

	appendUniqueID := func(slice []string, id string) []string {
		for _, existing := range slice {
			if existing == id {
				return slice
			}
		}
		return append(slice, id)
	}

	for _, proj := range rawProjects {
		if proj.ID == "" {
			continue
		}
		var primaryURI, primaryPath string
		for _, rawURI := range proj.FolderURIs {
			uri, localPath := hosting.NormalizeWorkspaceURIAndPath(rawURI)
			if uri != "" && localPath != "" {
				primaryURI = uri
				primaryPath = localPath
				break
			}
		}

		if primaryPath != "" {
			pathKey := normalizePathKey(primaryPath)
			normKey := "path:" + pathKey
			g := ensureGroup(normKey, func() *ProjectGroup {
				info, err := s.statFn(primaryPath)
				return &ProjectGroup{
					Key:        normKey,
					Name:       pickDisplayProjectName("", proj.Name, primaryPath),
					Path:       primaryPath,
					URI:        primaryURI,
					ProjectIDs: make([]string, 0, 1),
					PathExists: err == nil && info.IsDir(),
					IsOpen:     openPathKeys[pathKey],
				}
			})
			g.Name = pickDisplayProjectName(g.Name, proj.Name, primaryPath)
			g.ProjectIDs = appendUniqueID(g.ProjectIDs, proj.ID)
			projIDToKey[proj.ID] = normKey
		} else {
			vKey := "proj:" + proj.ID
			name := strings.TrimSpace(proj.Name)
			if name == "" {
				name = proj.ID
			}
			g := ensureGroup(vKey, func() *ProjectGroup {
				return &ProjectGroup{
					Key:        vKey,
					Name:       name,
					ProjectIDs: make([]string, 0, 1),
					IsVirtual:  true,
				}
			})
			g.ProjectIDs = appendUniqueID(g.ProjectIDs, proj.ID)
			projIDToKey[proj.ID] = vKey
		}
	}

	// 将 Antigravity 打开中/最近工作区并入项目分组，保证与「悠闲托管」工作区列表保持一致的打开状态与目录覆盖
	for _, ws := range workspaces {
		if ws.Path == "" {
			continue
		}
		pathKey := normalizePathKey(ws.Path)
		normKey := "path:" + pathKey
		g := ensureGroup(normKey, func() *ProjectGroup {
			return &ProjectGroup{
				Key:        normKey,
				Name:       pickDisplayProjectName("", ws.Name, ws.Path),
				Path:       ws.Path,
				URI:        ws.URI,
				ProjectIDs: []string{},
				PathExists: true,
				IsOpen:     ws.IsOpen,
			}
		})
		if ws.IsOpen {
			g.IsOpen = true
		}
		if ws.ProjectID != "" {
			g.ProjectIDs = appendUniqueID(g.ProjectIDs, ws.ProjectID)
			if _, exists := projIDToKey[ws.ProjectID]; !exists {
				projIDToKey[ws.ProjectID] = normKey
			}
		}
	}

	items := make([]ConversationItem, 0, len(rawConvs))
	for _, rc := range rawConvs {
		pid := strings.TrimSpace(rc.Metadata.ProjectID)
		var group *ProjectGroup
		if pid == "" {
			group = ensureGroup(UnassignedProjectKey, func() *ProjectGroup {
				return &ProjectGroup{
					Key:          UnassignedProjectKey,
					Name:         "未归属项目",
					ProjectIDs:   []string{},
					IsVirtual:    true,
					IsUnassigned: true,
				}
			})
		} else if key, ok := projIDToKey[pid]; ok {
			group = groupByKey[key]
		} else {
			orphanKey := "proj:" + pid
			group = ensureGroup(orphanKey, func() *ProjectGroup {
				return &ProjectGroup{
					Key:        orphanKey,
					Name:       pid,
					ProjectIDs: []string{pid},
					IsVirtual:  true,
				}
			})
			projIDToKey[pid] = orphanKey
		}

		title := strings.TrimSpace(rc.Annotations.Title)
		summary := strings.TrimSpace(rc.State.Summary)
		displayTitle := title
		if displayTitle == "" {
			displayTitle = summary
		}
		if displayTitle == "" {
			displayTitle = rc.ID
		}

		tags := rc.Annotations.Tags
		if len(tags) == 0 && len(rc.Metadata.Tags) > 0 {
			tags = rc.Metadata.Tags
		}

		effUpdate := EffectiveUpdateTime(rc.State.UpdateTime, rc.Metadata.CreateTime)
		sizeBytes := s.conversationDiskBytes(rc.ID)
		taskName := ""
		if taskRefs != nil {
			taskName = taskRefs[rc.ID]
		}

		items = append(items, ConversationItem{
			ID:                  rc.ID,
			Source:              SourceApp,
			Title:               title,
			Summary:             summary,
			DisplayTitle:        displayTitle,
			ProjectID:           pid,
			ProjectKey:          group.Key,
			ProjectName:         group.Name,
			ProjectPath:         group.Path,
			ProjectPathExists:   group.PathExists,
			ProjectIsVirtual:    group.IsVirtual,
			CreateTime:          strings.TrimSpace(rc.Metadata.CreateTime),
			UpdateTime:          strings.TrimSpace(rc.State.UpdateTime),
			EffectiveUpdateTime: effUpdate,
			RunState:            rc.State.RunState,
			IsRunning:           IsConversationRunning(rc.State.RunState),
			Archived:            rc.Annotations.Archived,
			Pinned:              rc.Annotations.Pinned,
			Starred:             rc.Annotations.Starred,
			Tags:                tags,
			SizeBytes:           sizeBytes,
			HostingTaskName:     taskName,
		})
	}

	baseProjects := make([]ProjectGroup, 0, len(keyOrder))
	for _, k := range keyOrder {
		baseProjects = append(baseProjects, *groupByKey[k])
	}

	projects := rebuildProjectSummaries(baseProjects, items)

	return &conversationSnapshot{
		source:       SourceApp,
		hubPort:      inst.HTTPPort,
		hubToken:     inst.CSRFToken,
		hubStatus:    status,
		baseProjects: baseProjects,
		projects:     projects,
		items:        items,
		cachedAt:     s.nowFn(),
	}
}

func rebuildProjectSummaries(baseProjects []ProjectGroup, items []ConversationItem) []ProjectGroup {
	byKey := make(map[string]*ProjectGroup, len(baseProjects))
	out := make([]ProjectGroup, 0, len(baseProjects))
	for _, bp := range baseProjects {
		cp := bp
		cp.ConversationCount = 0
		cp.RunningCount = 0
		cp.TotalSizeBytes = 0
		cp.LastActiveTime = ""
		cp.ProjectIDs = make([]string, len(bp.ProjectIDs))
		copy(cp.ProjectIDs, bp.ProjectIDs)
		out = append(out, cp)
		byKey[cp.Key] = &out[len(out)-1]
	}

	for _, item := range items {
		g, ok := byKey[item.ProjectKey]
		if !ok {
			continue
		}
		g.ConversationCount++
		if item.IsRunning {
			g.RunningCount++
		}
		g.TotalSizeBytes += item.SizeBytes
		if item.EffectiveUpdateTime != "" &&
			(g.LastActiveTime == "" || compareTimestampStr(item.EffectiveUpdateTime, g.LastActiveTime) > 0) {
			g.LastActiveTime = item.EffectiveUpdateTime
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		iHas := out[i].ConversationCount > 0
		jHas := out[j].ConversationCount > 0
		if iHas != jHas {
			return iHas
		}
		if out[i].IsUnassigned != out[j].IsUnassigned {
			return !out[i].IsUnassigned
		}
		if out[i].LastActiveTime != out[j].LastActiveTime {
			return compareTimestampStr(out[i].LastActiveTime, out[j].LastActiveTime) > 0
		}
		if out[i].ConversationCount != out[j].ConversationCount {
			return out[i].ConversationCount > out[j].ConversationCount
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}
