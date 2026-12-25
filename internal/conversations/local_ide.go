package conversations

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"antigravity-proxy/internal/hosting"
)

const localIDEParseWorkers = 6

type ideDBFileMeta struct {
	modTimeNano  int64
	workspaceURI string
	createTime   string
	lastStepTime string
	promptTitle  string
	promptLoaded bool
}

// readSingleConvDBMeta 以只读主键索引方式极速提取单会话 .db 的工作区 URI、创建/最后更新时间及首条提问。
func readSingleConvDBMeta(dbPath string, needPrompt bool) ideDBFileMeta {
	var meta ideDBFileMeta
	conn, err := openReadOnlySQLite(dbPath)
	if err != nil {
		return meta
	}
	defer conn.Close()

	var blob []byte
	if err := conn.QueryRow(`SELECT data FROM trajectory_metadata_blob LIMIT 1`).Scan(&blob); err == nil && len(blob) > 0 {
		meta.workspaceURI, meta.createTime = extractIDEMetadataBlob(blob)
	}

	var lastStepMeta []byte
	if err := conn.QueryRow(`SELECT metadata FROM steps ORDER BY idx DESC LIMIT 1`).Scan(&lastStepMeta); err == nil && len(lastStepMeta) > 0 {
		meta.lastStepTime = extractStepMetadataTimestamp(lastStepMeta)
	}

	if needPrompt {
		meta.promptLoaded = true
		var payload []byte
		if err := conn.QueryRow(`SELECT step_payload FROM steps WHERE idx < 5 AND step_type = 14 ORDER BY idx ASC LIMIT 1`).Scan(&payload); err == nil && len(payload) > 0 {
			meta.promptTitle = extractUserPromptFromStepPayload(payload)
		}
	}

	return meta
}

func loadIDEStateVSCDBHints(globalStorageDir string) map[string]ideSummaryHint {
	if globalStorageDir == "" {
		return nil
	}
	dbPath := filepath.Join(globalStorageDir, "state.vscdb")
	conn, err := openReadOnlySQLite(dbPath)
	if err != nil {
		return nil
	}
	defer conn.Close()

	var rawVal string
	if err := conn.QueryRow(`SELECT value FROM ItemTable WHERE key = 'antigravityUnifiedStateSync.trajectorySummaries'`).Scan(&rawVal); err != nil {
		return nil
	}
	return parseIDETrajectorySummariesBlob(rawVal)
}

func loadIDEOpenWorkspacePaths(globalStorageDir string) map[string]bool {
	if globalStorageDir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(globalStorageDir, "storage.json"))
	if err != nil {
		return nil
	}
	var payload struct {
		WindowsState struct {
			LastActiveWindow struct {
				Folder string `json:"folder"`
			} `json:"lastActiveWindow"`
			OpenedWindows []struct {
				Folder string `json:"folder"`
			} `json:"openedWindows"`
		} `json:"windowsState"`
		BackupWorkspaces struct {
			Folders []struct {
				FolderURI string `json:"folderUri"`
			} `json:"folders"`
		} `json:"backupWorkspaces"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil
	}

	openKeys := make(map[string]bool)
	addURI := func(raw string) {
		_, localPath := hosting.NormalizeWorkspaceURIAndPath(raw)
		if localPath != "" {
			openKeys[normalizePathKey(localPath)] = true
		}
	}
	for _, w := range payload.WindowsState.OpenedWindows {
		addURI(w.Folder)
	}
	for _, f := range payload.BackupWorkspaces.Folders {
		addURI(f.FolderURI)
	}
	if len(openKeys) == 0 && payload.WindowsState.LastActiveWindow.Folder != "" {
		addURI(payload.WindowsState.LastActiveWindow.Folder)
	}
	return openKeys
}

func loadAppSummaryTitleHints(appDir string) map[string]ideSummaryHint {
	if appDir == "" {
		return nil
	}
	conn, err := openReadOnlySQLite(filepath.Join(appDir, "conversation_summaries.db"))
	if err != nil {
		return nil
	}
	defer conn.Close()

	rows, err := conn.Query(`SELECT conversation_id, title, preview, workspace_uris FROM conversation_summaries`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	out := make(map[string]ideSummaryHint)
	for rows.Next() {
		var cid, title, preview, wsRaw string
		if rows.Scan(&cid, &title, &preview, &wsRaw) != nil {
			continue
		}
		cid = strings.TrimSpace(cid)
		if cid == "" {
			continue
		}
		t := strings.TrimSpace(title)
		if t == "" {
			t = strings.TrimSpace(preview)
		}
		ws := extractFirstWorkspaceURI(wsRaw)
		if t != "" || ws != "" {
			out[cid] = ideSummaryHint{Title: t, WorkspaceURI: ws}
		}
	}
	return out
}

func (s *Service) evictIDEMetaCache(ids []string) {
	if len(ids) == 0 {
		return
	}
	s.ideMetaMu.Lock()
	for _, id := range ids {
		delete(s.ideMetaCache, id)
	}
	s.ideMetaMu.Unlock()
}

// loadIDESnapshot 并发只读聚合 ~/.gemini/antigravity-ide/conversations/*.db，内置按文件 (size, modTime) 增量缓存。
func (s *Service) loadIDESnapshot(ctx context.Context) (*conversationSnapshot, error) {
	ideDir := s.dirForSource(SourceIDE)
	convDir := s.conversationsDirForSource(SourceIDE)
	diskEntries, _, exists := scanConversationsDisk(convDir, false)

	status := hosting.HubStatus{
		Online: exists,
	}
	if !exists {
		status.Error = "未检测到 Antigravity IDE 会话目录 (" + convDir + ")"
		return &conversationSnapshot{
			source:       SourceIDE,
			hubStatus:    status,
			baseProjects: []ProjectGroup{},
			projects:     []ProjectGroup{},
			items:        []ConversationItem{},
			cachedAt:     s.nowFn(),
		}, nil
	}

	// 并行加载可选外部富化信息（state.vscdb 标题、storage.json 打开态、App summary 重叠标题）
	var (
		hintWG       sync.WaitGroup
		vscdbHints   map[string]ideSummaryHint
		appHints     map[string]ideSummaryHint
		openPathKeys map[string]bool
	)
	hintWG.Add(3)
	go func() {
		defer hintWG.Done()
		vscdbHints = loadIDEStateVSCDBHints(s.clientDirs.IDEGlobalStorageDir)
	}()
	go func() {
		defer hintWG.Done()
		openPathKeys = loadIDEOpenWorkspacePaths(s.clientDirs.IDEGlobalStorageDir)
	}()
	go func() {
		defer hintWG.Done()
		appHints = loadAppSummaryTitleHints(s.dirForSource(SourceApp))
	}()
	hintWG.Wait()

	// 校验每个磁盘文件是否命中 (size, modTime) 增量元数据缓存
	type parseJob struct {
		id         string
		entry      *convDiskEntry
		needPrompt bool
	}

	metaByID := make(map[string]ideDBFileMeta, len(diskEntries))
	jobs := make([]parseJob, 0)

	s.ideMetaMu.RLock()
	for id, entry := range diskEntries {
		hasExternalTitle := vscdbHints[id].Title != "" || appHints[id].Title != ""
		if cached, ok := s.ideMetaCache[id]; ok &&
			cached.modTimeNano == entry.modTime &&
			(hasExternalTitle || cached.promptLoaded) {
			metaByID[id] = cached
			continue
		}
		jobs = append(jobs, parseJob{
			id:         id,
			entry:      entry,
			needPrompt: !hasExternalTitle,
		})
	}
	s.ideMetaMu.RUnlock()

	if len(jobs) > 0 {
		workers := localIDEParseWorkers
		if workers > len(jobs) {
			workers = len(jobs)
		}
		jobCh := make(chan parseJob, len(jobs))
		for _, j := range jobs {
			jobCh <- j
		}
		close(jobCh)

		var (
			resMu sync.Mutex
			wg    sync.WaitGroup
		)
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			go func() {
				defer wg.Done()
				for job := range jobCh {
					if ctx.Err() != nil {
						return
					}
					parsed := readSingleConvDBMeta(filepath.Join(convDir, job.id+".db"), job.needPrompt)
					parsed.modTimeNano = job.entry.modTime

					resMu.Lock()
					metaByID[job.id] = parsed
					resMu.Unlock()
				}
			}()
		}
		wg.Wait()

		// 回写增量元数据缓存，并顺手清理磁盘已不存在的旧键
		s.ideMetaMu.Lock()
		if s.ideMetaCache == nil {
			s.ideMetaCache = make(map[string]ideDBFileMeta, len(diskEntries))
		}
		for id := range s.ideMetaCache {
			if _, alive := diskEntries[id]; !alive {
				delete(s.ideMetaCache, id)
			}
		}
		for id, m := range metaByID {
			s.ideMetaCache[id] = m
		}
		s.ideMetaMu.Unlock()
	}

	resolveGroup, finalizeProjects := s.buildLocalProjectGroupBuilder(openPathKeys)
	items := make([]ConversationItem, 0, len(diskEntries))

	for id, entry := range diskEntries {
		meta := metaByID[id]
		vHint := vscdbHints[id]
		aHint := appHints[id]

		wsURI := meta.workspaceURI
		if wsURI == "" {
			wsURI = vHint.WorkspaceURI
		}
		if wsURI == "" {
			wsURI = aHint.WorkspaceURI
		}

		annTitle := readAnnotationTitleFile(ideDir, id)
		title := annTitle
		if title == "" {
			title = vHint.Title
		}
		if title == "" {
			title = aHint.Title
		}
		summary := meta.promptTitle

		displayTitle := title
		if displayTitle == "" {
			displayTitle = summary
		}
		if displayTitle == "" {
			displayTitle = id
		}

		modRFC := ""
		if entry.modTime > 0 {
			modRFC = time.Unix(0, entry.modTime).UTC().Format(time.RFC3339Nano)
		}
		createTime := meta.createTime
		if createTime == "" {
			createTime = modRFC
		}
		updateTime := meta.lastStepTime
		if updateTime == "" {
			updateTime = modRFC
		}
		if updateTime == "" || (createTime != "" && compareTimestampStr(updateTime, createTime) < 0) {
			updateTime = createTime
		}

		group := resolveGroup(wsURI)
		effUpdate := EffectiveUpdateTime(updateTime, createTime)

		items = append(items, ConversationItem{
			ID:                  id,
			Source:              SourceIDE,
			Title:               title,
			Summary:             summary,
			DisplayTitle:        displayTitle,
			ProjectID:           "",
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
			SizeBytes:           entry.sizeBytes,
		})
	}

	baseProjects := finalizeProjects()
	projects := rebuildProjectSummaries(baseProjects, items)

	return &conversationSnapshot{
		source:       SourceIDE,
		hubStatus:    status,
		baseProjects: baseProjects,
		projects:     projects,
		items:        items,
		cachedAt:     s.nowFn(),
	}, nil
}
