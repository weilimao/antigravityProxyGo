package hosting

import "strings"

// hubProcessInfo 描述单个本机运行中进程的可执行文件名与其父进程可执行文件名。
type hubProcessInfo struct {
	ExeName       string
	ParentExeName string
}

type hubProcessTier int

const (
	// hubTierDesktopLS 桌面端主 Antigravity language_server（最高优先级）。
	hubTierDesktopLS hubProcessTier = 0
	// hubTierIDEHub Antigravity IDE 拉起的 agy --hub 或 IDE 子进程（桌面端未启动时降级使用）。
	hubTierIDEHub hubProcessTier = 1
	// hubTierUnknown 进程快照不可用、PID 已退出或无法识别可执行文件名。
	hubTierUnknown hubProcessTier = 2
)

type hubProcessSnapshotFunc func() map[int]hubProcessInfo

// classifyHubProcess 根据进程及其父进程可执行文件名判定 Hub 实例优先级层级。
func classifyHubProcess(info hubProcessInfo, ok bool) hubProcessTier {
	if !ok {
		return hubTierUnknown
	}
	exe := strings.ToLower(strings.TrimSpace(info.ExeName))
	parent := strings.ToLower(strings.TrimSpace(info.ParentExeName))

	if strings.Contains(parent, "antigravity ide") {
		return hubTierIDEHub
	}
	if exe == "agy" || exe == "agy.exe" || strings.HasPrefix(exe, "agy-") {
		return hubTierIDEHub
	}
	if strings.HasPrefix(exe, "language_server") {
		return hubTierDesktopLS
	}
	return hubTierUnknown
}

func (c *HubClient) snapshotProcesses() map[int]hubProcessInfo {
	if c.lookupProcesses != nil {
		return c.lookupProcesses()
	}
	return snapshotHubProcesses()
}
