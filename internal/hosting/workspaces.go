package hosting

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	_ "github.com/glebarez/go-sqlite"
)

// DefaultAntigravityStorageDir 返回 Antigravity 桌面端 globalStorage 目录路径。
func DefaultAntigravityStorageDir() string {
	if runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "Antigravity", "User", "globalStorage")
		}
		home, _ := os.UserHomeDir()
		return filepath.Join(home, "AppData", "Roaming", "Antigravity", "User", "globalStorage")
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "Antigravity", "User", "globalStorage")
	}
	return filepath.Join(home, ".config", "Antigravity", "User", "globalStorage")
}

// NormalizeWorkspaceURIAndPath 将任意 file:// URI 或本地目录路径规范化为统一的 file:/// URI 与本地 OS 路径。
func NormalizeWorkspaceURIAndPath(raw string) (canonicalURI string, localPath string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}

	if strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", ""
		}
		unescapedPath, err := url.PathUnescape(u.Path)
		if err != nil {
			unescapedPath = u.Path
		}
		if runtime.GOOS == "windows" && strings.HasPrefix(unescapedPath, "/") && len(unescapedPath) >= 3 && unescapedPath[2] == ':' {
			unescapedPath = unescapedPath[1:]
		}
		localPath = filepath.Clean(filepath.FromSlash(unescapedPath))
	} else {
		localPath = filepath.Clean(trimmed)
	}

	slashPath := filepath.ToSlash(localPath)
	if runtime.GOOS == "windows" && len(slashPath) >= 2 && slashPath[1] == ':' {
		// Windows 盘符统一小写并与 Antigravity LanguageServer 保持一致 (file:///e:/...)
		slashPath = strings.ToLower(slashPath[:1]) + slashPath[1:]
		canonicalURI = "file:///" + slashPath
	} else {
		if !strings.HasPrefix(slashPath, "/") {
			slashPath = "/" + slashPath
		}
		canonicalURI = "file://" + slashPath
	}
	return canonicalURI, localPath
}

// ToAntigravityEncodedURI 将工作区路径或 file:// URI 转换为 Antigravity/VS Code 标准盘符编码格式 (file:///e%3A/...)。
func ToAntigravityEncodedURI(raw string) string {
	canonicalURI, _ := NormalizeWorkspaceURIAndPath(raw)
	if canonicalURI == "" {
		return strings.TrimSpace(raw)
	}
	if runtime.GOOS == "windows" && strings.HasPrefix(canonicalURI, "file:///") && len(canonicalURI) >= 10 && canonicalURI[9] == ':' {
		return canonicalURI[:9] + "%3A" + canonicalURI[10:]
	}
	return canonicalURI
}

func normalizeKey(localPath string) string {
	clean := filepath.Clean(localPath)
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func isScratchPlayground(localPath string) bool {
	slashed := strings.ToLower(filepath.ToSlash(localPath))
	return strings.Contains(slashed, "/.gemini/antigravity/playground/")
}

// ListWorkspaces 聚合 Antigravity 桌面端当前打开窗口、最近打开工作区及活跃会话工程列表。
func (c *HubClient) ListWorkspaces(ctx context.Context) ([]WorkspaceProject, error) {
	byKey := make(map[string]*WorkspaceProject)
	order := make([]string, 0)

	upsert := func(rawURI, source string, isOpen bool, lastMod string, activeInc int) {
		uri, localPath := NormalizeWorkspaceURIAndPath(rawURI)
		if uri == "" || localPath == "" || isScratchPlayground(localPath) {
			return
		}
		info, err := os.Stat(localPath)
		if err != nil || !info.IsDir() {
			return
		}

		key := normalizeKey(localPath)
		existing, ok := byKey[key]
		if !ok {
			name := filepath.Base(localPath)
			if name == "" || name == "." || name == string(filepath.Separator) {
				name = localPath
			}
			existing = &WorkspaceProject{
				URI:   uri,
				Path:  localPath,
				Name:  name,
				Source: source,
			}
			byKey[key] = existing
			order = append(order, key)
		}
		if isOpen {
			existing.IsOpen = true
			existing.Source = "open"
		}
		existing.ActiveRuns += activeInc
		if lastMod != "" && lastMod > existing.LastModified {
			existing.LastModified = lastMod
		}
	}

	// 1. 从 storage.json 获取当前活跃/最近窗口工作区
	storageDir := c.storageDir
	if storageDir == "" {
		storageDir = DefaultAntigravityStorageDir()
	}
	c.readStorageJSONWorkspaces(filepath.Join(storageDir, "storage.json"), func(uri string, isOpen bool) {
		upsert(uri, "open", isOpen, "", 0)
	})

	// 2. 从实时运行中的 Antigravity Hub 获取会话轨迹关联的工作区及运行中状态
	if inst, err := c.DiscoverHub(ctx); err == nil {
		if summaries, err := c.getAllTrajectoriesWithInst(ctx, inst); err == nil {
			for _, s := range summaries {
				activeInc := 0
				if isCascadeSummaryActive(s) {
					activeInc = 1
				}
				for _, wsURI := range s.WorkspaceURIs {
					upsert(wsURI, "trajectory", false, s.LastModifiedTime, activeInc)
				}
			}
		}
		// 补充已注册的 Antigravity Project 及其 projectId，供桌面侧边栏准确归组
		if projects, err := c.listAntigravityProjects(ctx, inst); err == nil {
			for _, proj := range projects {
				for _, folderURI := range proj.FolderURIs {
					upsert(folderURI, "project", false, "", 0)
					_, localPath := NormalizeWorkspaceURIAndPath(folderURI)
					if localPath != "" {
						if existing, ok := byKey[normalizeKey(localPath)]; ok && existing.ProjectID == "" {
							existing.ProjectID = proj.ID
						}
					}
				}
			}
		}
	}

	// 3. 从 state.vscdb (history.recentlyOpenedPathsList) 读取最近打开工程列表
	c.readStateDBRecentWorkspaces(filepath.Join(storageDir, "state.vscdb"), func(uri string) {
		upsert(uri, "recent", false, "", 0)
	})

	result := make([]WorkspaceProject, 0, len(order))
	for _, k := range order {
		result = append(result, *byKey[k])
	}

	sort.SliceStable(result, func(i, j int) bool {
		if result[i].IsOpen != result[j].IsOpen {
			return result[i].IsOpen
		}
		if (result[i].ActiveRuns > 0) != (result[j].ActiveRuns > 0) {
			return result[i].ActiveRuns > 0
		}
		if result[i].LastModified != result[j].LastModified {
			return result[i].LastModified > result[j].LastModified
		}
		return false
	})

	return result, nil
}

func (c *HubClient) readStorageJSONWorkspaces(path string, emit func(uri string, isOpen bool)) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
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
		return
	}
	for _, w := range payload.WindowsState.OpenedWindows {
		if w.Folder != "" {
			emit(w.Folder, true)
		}
	}
	for _, f := range payload.BackupWorkspaces.Folders {
		if f.FolderURI != "" {
			emit(f.FolderURI, true)
		}
	}
	if payload.WindowsState.LastActiveWindow.Folder != "" {
		emit(payload.WindowsState.LastActiveWindow.Folder, len(payload.WindowsState.OpenedWindows) == 0 && len(payload.BackupWorkspaces.Folders) == 0)
	}
}

func (c *HubClient) readStateDBRecentWorkspaces(dbPath string, emit func(uri string)) {
	if _, err := os.Stat(dbPath); err != nil {
		return
	}
	dsn := "file:" + filepath.ToSlash(dbPath) + "?mode=ro&_pragma=busy_timeout(1500)"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return
	}
	defer conn.Close()

	var rawVal string
	if err := conn.QueryRow(`SELECT value FROM ItemTable WHERE key = 'history.recentlyOpenedPathsList'`).Scan(&rawVal); err != nil {
		return
	}
	var recent struct {
		Entries []struct {
			FolderURI string `json:"folderUri"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(rawVal), &recent); err != nil {
		return
	}
	for _, entry := range recent.Entries {
		if entry.FolderURI != "" {
			emit(entry.FolderURI)
		}
	}
}

type antigravityProject struct {
	ID         string
	Name       string
	FolderURIs []string
}

func (c *HubClient) listAntigravityProjects(ctx context.Context, inst *HubInstance) ([]antigravityProject, error) {
	var listResp struct {
		ProjectIDs []string `json:"projectIds"`
	}
	if err := c.doRPC(ctx, inst, "ListProjects", map[string]any{}, &listResp); err != nil {
		return nil, err
	}
	if len(listResp.ProjectIDs) == 0 {
		return nil, nil
	}

	var readResp struct {
		Projects []struct {
			ID               string `json:"id"`
			Name             string `json:"name"`
			ProjectResources struct {
				Resources []struct {
					FolderURI string `json:"folderUri"`
					GitFolder *struct {
						FolderURI string `json:"folderUri"`
					} `json:"gitFolder"`
				} `json:"resources"`
			} `json:"projectResources"`
		} `json:"projects"`
	}
	if err := c.doRPC(ctx, inst, "ReadProjects", map[string]any{"ids": listResp.ProjectIDs}, &readResp); err != nil {
		return nil, err
	}

	projects := make([]antigravityProject, 0, len(readResp.Projects))
	for _, p := range readResp.Projects {
		if p.ID == "" {
			continue
		}
		uris := make([]string, 0, len(p.ProjectResources.Resources))
		for _, res := range p.ProjectResources.Resources {
			if res.FolderURI != "" {
				uris = append(uris, res.FolderURI)
			}
			if res.GitFolder != nil && res.GitFolder.FolderURI != "" {
				uris = append(uris, res.GitFolder.FolderURI)
			}
		}
		projects = append(projects, antigravityProject{
			ID:         p.ID,
			Name:       p.Name,
			FolderURIs: uris,
		})
	}
	return projects, nil
}

// ListRegisteredProjects 查询 Antigravity LanguageServer 中已登记的全部原生项目清单（保留虚拟项目与目录已删除的历史项目）。
func (c *HubClient) ListRegisteredProjects(ctx context.Context) ([]RegisteredProject, error) {
	inst, err := c.DiscoverHub(ctx)
	if err != nil {
		return nil, err
	}
	rawProjects, err := c.listAntigravityProjects(ctx, inst)
	if err != nil {
		return nil, err
	}
	out := make([]RegisteredProject, 0, len(rawProjects))
	for _, p := range rawProjects {
		uris := make([]string, len(p.FolderURIs))
		copy(uris, p.FolderURIs)
		out = append(out, RegisteredProject{
			ID:         p.ID,
			Name:       p.Name,
			FolderURIs: uris,
		})
	}
	return out, nil
}

// resolveProjectForWorkspace 根据工作区路径匹配 Antigravity Project ID 与其登记的原生 folderUri。
func (c *HubClient) resolveProjectForWorkspace(ctx context.Context, inst *HubInstance, workspaceURI string) (projectID string, projectFolderURI string) {
	_, targetPath := NormalizeWorkspaceURIAndPath(workspaceURI)
	if targetPath == "" {
		return "", ""
	}
	targetKey := normalizeKey(targetPath)

	projects, err := c.listAntigravityProjects(ctx, inst)
	if err != nil {
		return "", ""
	}
	for _, proj := range projects {
		for _, folderURI := range proj.FolderURIs {
			_, resPath := NormalizeWorkspaceURIAndPath(folderURI)
			if resPath != "" && normalizeKey(resPath) == targetKey {
				return proj.ID, folderURI
			}
		}
	}
	return "", ""
}
