package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"antigravity-proxy/internal/hosting"
	_ "github.com/glebarez/go-sqlite"
)

func openReadOnlySQLite(dbPath string) (*sql.DB, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.ToSlash(dbPath) + "?mode=ro&_pragma=busy_timeout(1500)"
	return sql.Open("sqlite", dsn)
}

func formatSQLiteTimeAny(val any) string {
	switch v := val.(type) {
	case time.Time:
		if v.IsZero() || v.Year() <= 1 {
			return ""
		}
		return v.UTC().Format(time.RFC3339Nano)
	case []byte:
		return normalizeSQLiteTimeString(string(v))
	case string:
		return normalizeSQLiteTimeString(v)
	default:
		return ""
	}
}

func normalizeSQLiteTimeString(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "0001-01-01") {
		return ""
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if ts, err := time.Parse(layout, s); err == nil {
			if ts.IsZero() || ts.Year() <= 1 {
				return ""
			}
			return ts.UTC().Format(time.RFC3339Nano)
		}
	}
	return ""
}

func extractFirstWorkspaceURI(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return ""
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []string
		if err := json.Unmarshal([]byte(trimmed), &list); err == nil {
			for _, u := range list {
				u = strings.TrimSpace(u)
				if u != "" {
					return u
				}
			}
		}
		return ""
	}
	return trimmed
}

func readAnnotationTitleFile(rootDir, id string) string {
	if rootDir == "" || id == "" || strings.ContainsAny(id, `/\`) {
		return ""
	}
	p := filepath.Join(rootDir, "annotations", id+".pbtxt")
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return parseAnnotationTitle(string(data))
}

type cliSummaryRow struct {
	id           string
	title        string
	preview      string
	lastModTime  string
	workspaceURI string
	projectID    string
	parentID     string
	nestingDepth int
	createTime   string
}

func loadCLISummaryRows(cliDir, appDir string) map[string]cliSummaryRow {
	candidates := make([]string, 0, 2)
	if cliDir != "" {
		candidates = append(candidates, filepath.Join(cliDir, "conversation_summaries.db"))
	}
	if appDir != "" {
		candidates = append(candidates, filepath.Join(appDir, "conversation_summaries.db"))
	}

	for _, dbPath := range candidates {
		conn, err := openReadOnlySQLite(dbPath)
		if err != nil {
			continue
		}
		rows, qErr := conn.Query(`
			SELECT conversation_id, title, preview, last_modified_time, workspace_uris,
			       project_id, parent_conversation_id, nesting_depth, raw_summary
			FROM conversation_summaries
			WHERE app_data_dir IN ('antigravity-cli', '')
		`)
		if qErr != nil {
			_ = conn.Close()
			continue
		}

		out := make(map[string]cliSummaryRow)
		for rows.Next() {
			var (
				cid, title, preview, wsRaw, pid, parentID string
				modRaw                                    any
				depth                                     int
				rawBlob                                   []byte
			)
			if err := rows.Scan(&cid, &title, &preview, &modRaw, &wsRaw, &pid, &parentID, &depth, &rawBlob); err != nil {
				continue
			}
			cid = strings.TrimSpace(cid)
			if cid == "" {
				continue
			}
			out[cid] = cliSummaryRow{
				id:           cid,
				title:        strings.TrimSpace(title),
				preview:      strings.TrimSpace(preview),
				lastModTime:  formatSQLiteTimeAny(modRaw),
				workspaceURI: extractFirstWorkspaceURI(wsRaw),
				projectID:    strings.TrimSpace(pid),
				parentID:     strings.TrimSpace(parentID),
				nestingDepth: depth,
				createTime:   extractRawSummaryCreateTime(rawBlob),
			}
		}
		_ = rows.Close()
		_ = conn.Close()
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// resolveCLIRootID 沿 parent_conversation_id 向上回溯至顶层主会话 ID，带防环保护。
func resolveCLIRootID(id string, rows map[string]cliSummaryRow) string {
	cur := id
	for step := 0; step < 16; step++ {
		r, ok := rows[cur]
		if !ok || r.parentID == "" || r.parentID == cur {
			return cur
		}
		cur = r.parentID
	}
	return cur
}

func (s *Service) countCLIRootQuick() (count int, totalBytes int64, exists bool) {
	convDir := s.conversationsDirForSource(SourceCLI)
	diskEntries, diskTotalBytes, ok := scanConversationsDisk(convDir, true)
	if !ok {
		return 0, 0, false
	}
	if len(diskEntries) == 0 {
		return 0, 0, true
	}

	// 快速查询 CLI summary DB 的子会话集合，确保 Tab 徽章初始数字即与实际主会话数一致
	cliDir := s.dirForSource(SourceCLI)
	dbPath := filepath.Join(cliDir, "conversation_summaries.db")
	childIDs := make(map[string]struct{})
	if conn, err := openReadOnlySQLite(dbPath); err == nil {
		if rows, qErr := conn.Query(`
			SELECT conversation_id FROM conversation_summaries
			WHERE app_data_dir IN ('antigravity-cli', '')
			  AND (parent_conversation_id != '' OR nesting_depth > 0)
		`); qErr == nil {
			for rows.Next() {
				var cid string
				if rows.Scan(&cid) == nil && cid != "" {
					childIDs[cid] = struct{}{}
				}
			}
			_ = rows.Close()
		}
		_ = conn.Close()
	}

	rootCount := 0
	for id := range diskEntries {
		if _, isChild := childIDs[id]; isChild {
			continue
		}
		rootCount++
	}
	return rootCount, diskTotalBytes, true
}

func (s *Service) buildLocalProjectGroupBuilder(openPathKeys map[string]bool) (
	resolveGroup func(rawWorkspaceURI string) *ProjectGroup,
	finalize func() []ProjectGroup,
) {
	groupByKey := make(map[string]*ProjectGroup)
	keyOrder := make([]string, 0, 16)

	ensureGroup := func(key string, create func() *ProjectGroup) *ProjectGroup {
		if g, ok := groupByKey[key]; ok {
			return g
		}
		g := create()
		groupByKey[key] = g
		keyOrder = append(keyOrder, key)
		return g
	}

	resolveGroup = func(rawWorkspaceURI string) *ProjectGroup {
		uri, localPath := hosting.NormalizeWorkspaceURIAndPath(rawWorkspaceURI)
		if localPath != "" {
			pathKey := normalizePathKey(localPath)
			normKey := "path:" + pathKey
			return ensureGroup(normKey, func() *ProjectGroup {
				info, err := s.statFn(localPath)
				return &ProjectGroup{
					Key:        normKey,
					Name:       pickDisplayProjectName("", "", localPath),
					Path:       localPath,
					URI:        uri,
					ProjectIDs: []string{},
					PathExists: err == nil && info.IsDir(),
					IsOpen:     openPathKeys != nil && openPathKeys[pathKey],
				}
			})
		}
		return ensureGroup(UnassignedProjectKey, func() *ProjectGroup {
			return &ProjectGroup{
				Key:          UnassignedProjectKey,
				Name:         "未归属项目",
				ProjectIDs:   []string{},
				IsVirtual:    true,
				IsUnassigned: true,
			}
		})
	}

	finalize = func() []ProjectGroup {
		out := make([]ProjectGroup, 0, len(keyOrder))
		for _, k := range keyOrder {
			out = append(out, *groupByKey[k])
		}
		return out
	}

	return resolveGroup, finalize
}

// loadCLISnapshot 只读加载 ~/.gemini/antigravity-cli 工程会话并按 workspace_uris 分组聚合。
func (s *Service) loadCLISnapshot(_ context.Context) (*conversationSnapshot, error) {
	cliDir := s.dirForSource(SourceCLI)
	convDir := s.conversationsDirForSource(SourceCLI)
	diskEntries, _, exists := scanConversationsDisk(convDir, true)

	status := hosting.HubStatus{
		Online: exists,
	}
	if !exists {
		status.Error = "未检测到 Antigravity CLI 会话目录 (" + convDir + ")"
		return &conversationSnapshot{
			source:       SourceCLI,
			hubStatus:    status,
			baseProjects: []ProjectGroup{},
			projects:     []ProjectGroup{},
			items:        []ConversationItem{},
			cachedAt:     s.nowFn(),
		}, nil
	}

	summaryRows := loadCLISummaryRows(cliDir, s.dirForSource(SourceApp))

	// 先识别子会话并将其磁盘占用累加至顶层主会话（与 agy conversations clean 级联删除口径一致）
	childIDs := make(map[string]struct{})
	childBytesByRoot := make(map[string]int64)
	for id, entry := range diskEntries {
		row, ok := summaryRows[id]
		if !ok {
			continue
		}
		if row.parentID != "" || row.nestingDepth > 0 {
			childIDs[id] = struct{}{}
			rootID := resolveCLIRootID(id, summaryRows)
			if rootID != "" && rootID != id {
				if _, rootExists := diskEntries[rootID]; rootExists {
					childBytesByRoot[rootID] += entry.sizeBytes
				}
			}
		}
	}

	resolveGroup, finalizeProjects := s.buildLocalProjectGroupBuilder(nil)
	items := make([]ConversationItem, 0, len(diskEntries)-len(childIDs))

	for id, entry := range diskEntries {
		if _, isChild := childIDs[id]; isChild {
			continue
		}

		row, hasRow := summaryRows[id]
		wsURI := row.workspaceURI
		title := row.title
		summary := row.preview
		createTime := row.createTime
		updateTime := row.lastModTime

		// 磁盘存在但 summary DB 缺失关键元数据时，回退只读单库提取（兼容尚未写入索引的新会话）
		if (!hasRow || (wsURI == "" && title == "" && summary == "")) && entry.hasDB {
			dbMeta := readSingleConvDBMeta(filepath.Join(convDir, id+".db"), title == "" && summary == "")
			if wsURI == "" && dbMeta.workspaceURI != "" {
				wsURI = dbMeta.workspaceURI
			}
			if createTime == "" && dbMeta.createTime != "" {
				createTime = dbMeta.createTime
			}
			if summary == "" && dbMeta.promptTitle != "" {
				summary = dbMeta.promptTitle
			}
		}

		if title == "" {
			if annTitle := readAnnotationTitleFile(cliDir, id); annTitle != "" {
				title = annTitle
			}
		}

		modRFC := ""
		if entry.modTime > 0 {
			modRFC = time.Unix(0, entry.modTime).UTC().Format(time.RFC3339Nano)
		}
		if updateTime == "" {
			updateTime = modRFC
		}
		if createTime == "" {
			createTime = updateTime
		}

		displayTitle := title
		if displayTitle == "" {
			displayTitle = summary
		}
		if displayTitle == "" {
			displayTitle = id
		}

		group := resolveGroup(wsURI)
		sizeBytes := entry.sizeBytes + childBytesByRoot[id]
		effUpdate := EffectiveUpdateTime(updateTime, createTime)

		items = append(items, ConversationItem{
			ID:                  id,
			Source:              SourceCLI,
			Title:               title,
			Summary:             summary,
			DisplayTitle:        displayTitle,
			ProjectID:           row.projectID,
			ProjectKey:          group.Key,
			ProjectName:         group.Name,
			ProjectPath:         group.Path,
			ProjectPathExists:   group.PathExists,
			ProjectIsVirtual:    group.IsVirtual,
			CreateTime:          createTime,
			UpdateTime:          updateTime,
			EffectiveUpdateTime: effUpdate,
			RunState:            RunStateIdle,
			IsRunning:           false,
			Archived:            false,
			Pinned:              false,
			Starred:             false,
			SizeBytes:           sizeBytes,
		})
	}

	baseProjects := finalizeProjects()
	projects := rebuildProjectSummaries(baseProjects, items)

	return &conversationSnapshot{
		source:       SourceCLI,
		hubStatus:    status,
		baseProjects: baseProjects,
		projects:     projects,
		items:        items,
		cachedAt:     s.nowFn(),
	}, nil
}
