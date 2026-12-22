//go:build windows

package hosting

import (
	"os"
	"strings"
	"testing"
)

func TestSnapshotHubProcesses_FindsSelf(t *testing.T) {
	snap := snapshotHubProcesses()
	if len(snap) == 0 {
		t.Fatalf("expected non-empty Windows process snapshot")
	}
	self, ok := snap[os.Getpid()]
	if !ok {
		t.Fatalf("expected current test process PID %d in snapshot", os.Getpid())
	}
	if !strings.HasSuffix(strings.ToLower(self.ExeName), ".exe") {
		t.Fatalf("expected .exe suffix for test process name, got %q", self.ExeName)
	}
	if strings.TrimSpace(self.ParentExeName) == "" {
		t.Fatalf("expected non-empty parent exe name for PID %d", os.Getpid())
	}
}
