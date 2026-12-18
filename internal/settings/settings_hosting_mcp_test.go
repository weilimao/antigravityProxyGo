package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSettings_HostingMCP(t *testing.T) {
	tempDir := t.TempDir()

	// 1. 缺省配置（兼容旧版 config.json 无字段场景）应默认启用且端口为 18766
	legacyJSON := `{"dataDirectory":"","language":"zh"}`
	if err := os.WriteFile(filepath.Join(tempDir, "config.json"), []byte(legacyJSON), 0644); err != nil {
		t.Fatalf("write legacy config failed: %v", err)
	}
	mgr := NewManager()
	mgr.Init(tempDir)

	cfg := mgr.GetHostingMCPConfig()
	if !cfg.Enabled || cfg.Port != DefaultHostingMCPPort {
		t.Fatalf("expected default enabled=true port=%d, got %+v", DefaultHostingMCPPort, cfg)
	}

	// 2. 更新配置并重新加载校验持久化
	if err := mgr.SetHostingMCPConfig(HostingMCPConfig{Enabled: false, Port: 19888}); err != nil {
		t.Fatalf("SetHostingMCPConfig failed: %v", err)
	}
	reloaded := NewManager()
	reloaded.Init(tempDir)
	got := reloaded.GetHostingMCPConfig()
	if got.Enabled || got.Port != 19888 {
		t.Fatalf("expected reloaded enabled=false port=19888, got %+v", got)
	}

	// 3. 越界端口归一化防御
	if err := mgr.SetHostingMCPConfig(HostingMCPConfig{Enabled: true, Port: 80}); err != nil {
		t.Fatalf("SetHostingMCPConfig clamp failed: %v", err)
	}
	if clamped := mgr.GetHostingMCPConfig().Port; clamped != minHostingMCPPort {
		t.Fatalf("expected clamped port=%d, got %d", minHostingMCPPort, clamped)
	}
}
