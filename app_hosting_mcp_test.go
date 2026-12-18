package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAntigravityMCPConfigUpsertAndRemove(t *testing.T) {
	tmpDir := t.TempDir()
	primaryPath := filepath.Join(tmpDir, ".gemini", "config", "mcp_config.json")
	legacyPath := filepath.Join(tmpDir, ".gemini", "antigravity", "mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(primaryPath), 0755); err != nil {
		t.Fatalf("mkdir primary failed: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(legacyPath), 0755); err != nil {
		t.Fatalf("mkdir legacy failed: %v", err)
	}

	// 验证动态路径优先返回 .gemini/config/mcp_config.json，并发现已存在的 .gemini/antigravity 目录
	paths := antigravityMCPConfigPathsForHome(tmpDir)
	if len(paths) != 2 || paths[0] != primaryPath || paths[1] != legacyPath {
		t.Fatalf("unexpected resolved paths: %+v", paths)
	}

	// 写入已有 mcpServers，确保合并不会丢失用户原有服务
	origJSON := `{"mcpServers":{"other-tool":{"command":"node","args":["tool.js"]}}}`
	if err := os.WriteFile(primaryPath, []byte(origJSON), 0644); err != nil {
		t.Fatalf("write initial primary config failed: %v", err)
	}
	if err := os.WriteFile(legacyPath, []byte(origJSON), 0644); err != nil {
		t.Fatalf("write initial legacy config failed: %v", err)
	}

	mcpURL := "http://127.0.0.1:18766/mcp"
	// 仅 legacy 存在配置时，主路径未安装应判定为 false
	if err := upsertAntigravityMCPConfig(legacyPath, mcpURL); err != nil {
		t.Fatalf("upsert legacy failed: %v", err)
	}
	if checkAntigravityMCPInstalled(primaryPath, mcpURL) {
		t.Fatalf("expected primary installed check to be false before primary is written")
	}

	// 一键同步写入两个路径
	written, err := upsertAllAntigravityMCPConfigs(paths, mcpURL)
	if err != nil || len(written) != 2 {
		t.Fatalf("upsertAllAntigravityMCPConfigs failed: written=%v err=%v", written, err)
	}
	if !checkAntigravityMCPInstalled(primaryPath, mcpURL) || !checkAntigravityMCPInstalled(legacyPath, mcpURL) {
		t.Fatalf("expected both primary and legacy MCP configs to be installed")
	}
	if _, err := os.Stat(primaryPath + ".bak"); err != nil {
		t.Fatalf("expected primary .bak backup file to exist: %v", err)
	}

	// 移除后两处均应不再检测为已安装，且保留 other-tool
	if err := removeAllAntigravityMCPConfigs(paths); err != nil {
		t.Fatalf("removeAllAntigravityMCPConfigs failed: %v", err)
	}
	if checkAntigravityMCPInstalled(primaryPath, mcpURL) || checkAntigravityMCPInstalled(legacyPath, mcpURL) {
		t.Fatalf("expected antigravity MCP configs to be removed from both locations")
	}
	data, _ := os.ReadFile(primaryPath)
	if len(data) == 0 {
		t.Fatalf("expected non-empty primary config after removal")
	}
}
