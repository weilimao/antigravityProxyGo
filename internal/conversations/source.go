package conversations

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ClientSource 标识会话所属的 Antigravity 客户端数据来源。
type ClientSource string

const (
	SourceApp ClientSource = "app"
	SourceIDE ClientSource = "ide"
	SourceCLI ClientSource = "cli"
)

// AllClientSources 定义三端 Tab 展示顺序。
var AllClientSources = []ClientSource{SourceApp, SourceIDE, SourceCLI}

// NormalizeClientSource 将前端透传的 source 归一化为合法枚举，空值或未知值默认回落 SourceApp 以保证向前兼容。
func NormalizeClientSource(raw string) ClientSource {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(SourceIDE):
		return SourceIDE
	case string(SourceCLI):
		return SourceCLI
	default:
		return SourceApp
	}
}

// AppDataDirName 返回对应终端在 ~/.gemini/ 下的标准数据目录名（同时作为 agy --app_data_dir 参数）。
func AppDataDirName(source ClientSource) string {
	switch source {
	case SourceIDE:
		return "antigravity-ide"
	case SourceCLI:
		return "antigravity-cli"
	default:
		return "antigravity"
	}
}

// SourceDisplayLabel 返回用于日志与提示的终端显示名。
func SourceDisplayLabel(source ClientSource) string {
	switch source {
	case SourceIDE:
		return "Antigravity IDE"
	case SourceCLI:
		return "Antigravity CLI"
	default:
		return "Antigravity App"
	}
}

// SourceCapabilities 声明某个终端源支持的操作能力，供前端按能力渲染控件。
type SourceCapabilities struct {
	CanArchive       bool   `json:"canArchive"`
	CanDelete        bool   `json:"canDelete"`
	HasLiveStatus    bool   `json:"hasLiveStatus"`
	HasPinned        bool   `json:"hasPinned"`
	CleanerAvailable bool   `json:"cleanerAvailable"`
	StoragePath      string `json:"storagePath"`
}

// SourceSummary 承载三端 Tab 徽章的会话数、磁盘占用与可用状态摘要。
type SourceSummary struct {
	Source         ClientSource `json:"source"`
	Count          int          `json:"count"`
	TotalSizeBytes int64        `json:"totalSizeBytes"`
	Exists         bool         `json:"exists"`
	Online         bool         `json:"online"`
	Exact          bool         `json:"exact"`
	StorageDir     string       `json:"storageDir"`
}

// ClientDirs 封装三端本地数据根目录及 IDE globalStorage 目录，便于测试沙箱注入。
type ClientDirs struct {
	AppDir              string
	IDEDir              string
	CLIDir              string
	IDEGlobalStorageDir string
}

// DefaultClientDirs 返回当前操作系统下三端默认数据目录。
func DefaultClientDirs() ClientDirs {
	home, _ := os.UserHomeDir()
	return ClientDirs{
		AppDir:              filepath.Join(home, ".gemini", "antigravity"),
		IDEDir:              filepath.Join(home, ".gemini", "antigravity-ide"),
		CLIDir:              filepath.Join(home, ".gemini", "antigravity-cli"),
		IDEGlobalStorageDir: defaultIDEGlobalStorageDir(home),
	}
}

func defaultIDEGlobalStorageDir(home string) string {
	if runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "Antigravity IDE", "User", "globalStorage")
		}
		return filepath.Join(home, "AppData", "Roaming", "Antigravity IDE", "User", "globalStorage")
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "Antigravity IDE", "User", "globalStorage")
	}
	return filepath.Join(home, ".config", "Antigravity IDE", "User", "globalStorage")
}

func (s *Service) dirForSource(source ClientSource) string {
	switch source {
	case SourceIDE:
		return s.clientDirs.IDEDir
	case SourceCLI:
		return s.clientDirs.CLIDir
	default:
		return s.clientDirs.AppDir
	}
}

func (s *Service) conversationsDirForSource(source ClientSource) string {
	if source == SourceApp && s.conversationsDir != "" {
		return s.conversationsDir
	}
	root := s.dirForSource(source)
	if root == "" {
		return ""
	}
	return filepath.Join(root, "conversations")
}

func (s *Service) capabilitiesForSource(source ClientSource) SourceCapabilities {
	root := s.dirForSource(source)
	if source == SourceApp {
		return SourceCapabilities{
			CanArchive:       true,
			CanDelete:        true,
			HasLiveStatus:    true,
			HasPinned:        true,
			CleanerAvailable: true,
			StoragePath:      root,
		}
	}
	cleanerReady := s.localCleaner != nil && s.localCleaner.Available()
	return SourceCapabilities{
		CanArchive:       false,
		CanDelete:        cleanerReady,
		HasLiveStatus:    false,
		HasPinned:        false,
		CleanerAvailable: cleanerReady,
		StoragePath:      root,
	}
}

type convDiskEntry struct {
	id        string
	sizeBytes int64
	modTime   int64 // UnixNano
	hasDB     bool
	hasPB     bool
}

// scanConversationsDisk 一次 ReadDir 扫描 conversations/ 目录，统计每个会话 ID 的总字节数及最新修改时间。
func scanConversationsDisk(convDir string, includePB bool) (map[string]*convDiskEntry, int64, bool) {
	if convDir == "" {
		return nil, 0, false
	}
	entries, err := os.ReadDir(convDir)
	if err != nil {
		return nil, 0, false
	}

	byID := make(map[string]*convDiskEntry, len(entries)/2+1)
	var totalBytes int64

	ensure := func(id string) *convDiskEntry {
		e, ok := byID[id]
		if !ok {
			e = &convDiskEntry{id: id}
			byID[id] = e
		}
		return e
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		var (
			id       string
			isMainDB bool
			isMainPB bool
			isWAL    bool
			isSHM    bool
		)
		switch {
		case strings.HasSuffix(name, ".db"):
			id = strings.TrimSuffix(name, ".db")
			isMainDB = true
		case strings.HasSuffix(name, ".db-wal"):
			id = strings.TrimSuffix(name, ".db-wal")
			isWAL = true
		case strings.HasSuffix(name, ".db-shm"):
			id = strings.TrimSuffix(name, ".db-shm")
			isSHM = true
		case includePB && strings.HasSuffix(name, ".pb"):
			id = strings.TrimSuffix(name, ".pb")
			isMainPB = true
		default:
			continue
		}
		if id == "" || strings.ContainsAny(id, `/\`) {
			continue
		}

		info, err := entry.Info()
		if err != nil || info.IsDir() {
			continue
		}
		sz := info.Size()
		e := ensure(id)
		e.sizeBytes += sz
		if isMainDB {
			e.hasDB = true
			if mt := info.ModTime().UnixNano(); mt > e.modTime {
				e.modTime = mt
			}
		} else if isMainPB {
			e.hasPB = true
			if mt := info.ModTime().UnixNano(); mt > e.modTime {
				e.modTime = mt
			}
		} else if isWAL {
			// 仅非空 WAL 写入代表真实内容更新；绝不使用 .db-shm 的 mtime（SQLite 只读打开 WAL 库也会更新 .db-shm）
			if sz > 0 {
				if mt := info.ModTime().UnixNano(); mt > e.modTime {
					e.modTime = mt
				}
			}
		} else if isSHM {
			// .db-shm 仅计入磁盘占用，不更新内容修改时间
		}
	}

	// 剔除仅有孤立 .db-wal/.db-shm 而无主 .db/.pb 文件的残余条目
	for id, e := range byID {
		if !e.hasDB && !e.hasPB {
			delete(byID, id)
			continue
		}
		totalBytes += e.sizeBytes
	}

	return byID, totalBytes, true
}
