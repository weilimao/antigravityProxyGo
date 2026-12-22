//go:build windows

package hosting

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

type rawProcEntry struct {
	exeName   string
	parentPID int
}

// snapshotHubProcesses 通过 Win32 Toolhelp32Snapshot 一次性采集本机进程名与父进程映射（无子进程开销）。
func snapshotHubProcesses() map[int]hubProcessInfo {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil
	}

	raw := make(map[int]rawProcEntry, 128)
	for {
		pid := int(entry.ProcessID)
		raw[pid] = rawProcEntry{
			exeName:   windows.UTF16ToString(entry.ExeFile[:]),
			parentPID: int(entry.ParentProcessID),
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}

	out := make(map[int]hubProcessInfo, len(raw))
	for pid, item := range raw {
		parentExe := ""
		if p, ok := raw[item.parentPID]; ok {
			parentExe = p.exeName
		}
		out[pid] = hubProcessInfo{
			ExeName:       item.exeName,
			ParentExeName: parentExe,
		}
	}
	return out
}
