//go:build !windows

package hosting

// snapshotHubProcesses 非 Windows 平台暂不枚举进程快照，回退至 subclientType 与修改时间排序。
func snapshotHubProcesses() map[int]hubProcessInfo {
	return nil
}
