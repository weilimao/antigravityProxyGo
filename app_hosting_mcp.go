package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"antigravity-proxy/internal/db"
	"antigravity-proxy/internal/hosting"
	"antigravity-proxy/internal/hostingmcp"
	"antigravity-proxy/internal/settings"
)

const antigravityMCPServerKey = "antigravity-hosting"

// appHostingServiceAdapter 将 App 运行时能力注入 hostingmcp，实现包级解耦。
type appHostingServiceAdapter struct {
	app *App
}

func (s *appHostingServiceAdapter) ListWorkspaces(ctx context.Context) ([]hosting.WorkspaceProject, error) {
	if s.app.hostingClient == nil {
		s.app.hostingClient = hosting.NewHubClient()
	}
	return s.app.hostingClient.ListWorkspaces(ctx)
}

func (s *appHostingServiceAdapter) ListModels(ctx context.Context) ([]hosting.ModelOption, error) {
	if s.app.hostingClient == nil {
		s.app.hostingClient = hosting.NewHubClient()
	}
	return s.app.hostingClient.ListModels(ctx)
}

func (s *appHostingServiceAdapter) ListTasks() ([]db.HostingTask, error) {
	return db.ListHostingTasks()
}

func (s *appHostingServiceAdapter) GetTask(id int64) (*db.HostingTask, error) {
	return db.GetHostingTask(id)
}

func (s *appHostingServiceAdapter) SaveTask(task *db.HostingTask) error {
	return db.SaveHostingTask(task)
}

func (s *appHostingServiceAdapter) ListLogs(limit, offset int) ([]db.HostingRunLog, int, error) {
	return db.ListHostingRunLogs(limit, offset)
}

func (s *appHostingServiceAdapter) TestPreScript(ctx context.Context, script string, input hosting.PreScriptContext) hosting.PreScriptResult {
	if s.app.hostingScheduler != nil {
		return s.app.hostingScheduler.TestPreScript(ctx, script, input)
	}
	return hosting.NewGojaPreScriptRunner(nil, 15*time.Second).Run(ctx, script, input)
}

func (s *appHostingServiceAdapter) RunTaskNow(id int64) error {
	if s.app.hostingScheduler == nil {
		return fmt.Errorf("悠闲托管调度器未启动")
	}
	return s.app.hostingScheduler.RunTaskNow(id)
}

func (s *appHostingServiceAdapter) ToggleTask(id int64, enabled bool) error {
	var nextPtr *time.Time
	if enabled {
		if t, err := db.GetHostingTask(id); err == nil && t != nil {
			nextRun := hosting.ComputeNextRunTime(t.ScheduleType, t.IntervalSeconds, t.DailyTime, time.Now())
			nextPtr = &nextRun
		}
	}
	return db.ToggleHostingTask(id, enabled, nextPtr)
}

func (s *appHostingServiceAdapter) NotifyUpdated() {
	s.app.emitEvent("hosting:updated", map[string]any{
		"ts": time.Now().UnixMilli(),
	})
}

func (s *appHostingServiceAdapter) Logf(format string, args ...any) {
	s.app.AddLog(fmt.Sprintf(format, args...))
}

func (a *App) startOrReloadHostingMCP() {
	if a.settingsMgr == nil {
		return
	}
	cfg := a.settingsMgr.GetHostingMCPConfig()

	a.hostingMCPMu.Lock()
	defer a.hostingMCPMu.Unlock()

	if a.hostingMCP != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
		_ = a.hostingMCP.Stop(stopCtx)
		cancel()
		a.hostingMCP = nil
	}

	if !cfg.Enabled {
		a.AddLog("🤖 [Hosting MCP] 服务已停用")
		return
	}

	srv := hostingmcp.NewServer(&appHostingServiceAdapter{app: a}, cfg.Port, appVersion)
	a.hostingMCP = srv
	if err := srv.Start(); err != nil {
		a.AddLog(fmt.Sprintf("⚠️ [Hosting MCP] 启动失败: %v", err))
		return
	}
	st := srv.Status()
	a.AddLog(fmt.Sprintf("🤖 [Hosting MCP] AI 接入服务已就绪: %s (SSE: %s)", st.MCPURL, st.SSEURL))
}

func (a *App) stopHostingMCP() {
	a.hostingMCPMu.Lock()
	srv := a.hostingMCP
	a.hostingMCP = nil
	a.hostingMCPMu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
		defer cancel()
		_ = srv.Stop(ctx)
	}
}

func (a *App) getHostingMCPStatus() map[string]any {
	cfg := settings.HostingMCPConfig{
		Enabled: true,
		Port:    settings.DefaultHostingMCPPort,
	}
	if a.settingsMgr != nil {
		cfg = a.settingsMgr.GetHostingMCPConfig()
	}

	a.hostingMCPMu.Lock()
	srv := a.hostingMCP
	a.hostingMCPMu.Unlock()

	var st hostingmcp.ServerStatus
	if srv != nil {
		st = srv.Status()
	} else {
		base := fmt.Sprintf("http://127.0.0.1:%d", cfg.Port)
		st = hostingmcp.ServerStatus{
			Running: false,
			Port:    cfg.Port,
			BaseURL: base,
			MCPURL:  base + "/mcp",
			SSEURL:  base + "/sse",
		}
	}

	exePath, _ := os.Executable()
	agPaths := antigravityMCPConfigPaths()
	agPath := ""
	if len(agPaths) > 0 {
		agPath = agPaths[0]
	}
	agInstalled := checkAntigravityMCPInstalled(agPath, st.MCPURL)

	return map[string]any{
		"enabled":                cfg.Enabled,
		"port":                   cfg.Port,
		"status":                 st,
		"exePath":                exePath,
		"antigravityConfigPath":  agPath,
		"antigravityConfigPaths": agPaths,
		"antigravityInstalled":   agInstalled,
	}
}

func (a *App) handleHostingMCPIPC(channel string, args []interface{}) (string, bool, error) {
	marshal := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			return `{"success":false,"error":"JSON serialization error"}`
		}
		return string(b)
	}

	switch channel {
	case "hosting:mcp:get-status":
		return marshal(map[string]any{
			"success": true,
			"mcp":     a.getHostingMCPStatus(),
		}), true, nil

	case "hosting:mcp:save-config":
		var payload struct {
			Enabled bool `json:"enabled"`
			Port    int  `json:"port"`
		}
		if len(args) > 0 {
			b, _ := json.Marshal(args[0])
			_ = json.Unmarshal(b, &payload)
		}
		if a.settingsMgr == nil {
			return marshal(map[string]any{"success": false, "error": "settings manager not initialized"}), true, nil
		}
		if err := a.settingsMgr.SetHostingMCPConfig(settings.HostingMCPConfig{
			Enabled: payload.Enabled,
			Port:    payload.Port,
		}); err != nil {
			return marshal(map[string]any{"success": false, "error": err.Error()}), true, nil
		}
		a.startOrReloadHostingMCP()
		return marshal(map[string]any{
			"success": true,
			"mcp":     a.getHostingMCPStatus(),
		}), true, nil

	case "hosting:mcp:install-antigravity":
		st := a.getHostingMCPStatus()
		srvStatus, _ := st["status"].(hostingmcp.ServerStatus)
		agPaths := antigravityMCPConfigPaths()
		writtenPaths, err := upsertAllAntigravityMCPConfigs(agPaths, srvStatus.MCPURL)
		if err != nil {
			return marshal(map[string]any{"success": false, "error": err.Error()}), true, nil
		}
		a.AddLog(fmt.Sprintf("🤖 [Hosting MCP] 已将 %s 写入 Antigravity MCP 配置 (%s)", antigravityMCPServerKey, strings.Join(writtenPaths, ", ")))
		return marshal(map[string]any{
			"success":      true,
			"writtenPaths": writtenPaths,
			"mcp":          a.getHostingMCPStatus(),
		}), true, nil

	case "hosting:mcp:remove-antigravity":
		agPaths := antigravityMCPRemovePaths()
		if err := removeAllAntigravityMCPConfigs(agPaths); err != nil {
			return marshal(map[string]any{"success": false, "error": err.Error()}), true, nil
		}
		a.AddLog(fmt.Sprintf("🤖 [Hosting MCP] 已从 Antigravity MCP 配置移除 %s", antigravityMCPServerKey))
		return marshal(map[string]any{
			"success": true,
			"mcp":     a.getHostingMCPStatus(),
		}), true, nil
	}

	return "", false, nil
}

func antigravityMCPConfigPath() string {
	paths := antigravityMCPConfigPaths()
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}

func antigravityMCPConfigPaths() []string {
	homeDir, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(homeDir) == "" {
		return nil
	}
	return antigravityMCPConfigPathsForHome(homeDir)
}

func antigravityMCPConfigPathsForHome(homeDir string) []string {
	homeDir = strings.TrimSpace(homeDir)
	if homeDir == "" {
		return nil
	}
	primary := filepath.Join(homeDir, ".gemini", "config", "mcp_config.json")
	legacy := filepath.Join(homeDir, ".gemini", "antigravity", "mcp_config.json")

	paths := []string{primary}
	if _, err := os.Stat(legacy); err == nil {
		paths = append(paths, legacy)
	} else if info, dirErr := os.Stat(filepath.Dir(legacy)); dirErr == nil && info.IsDir() {
		paths = append(paths, legacy)
	}
	return paths
}

func antigravityMCPRemovePaths() []string {
	homeDir, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(homeDir) == "" {
		return nil
	}
	return []string{
		filepath.Join(homeDir, ".gemini", "config", "mcp_config.json"),
		filepath.Join(homeDir, ".gemini", "antigravity", "mcp_config.json"),
	}
}

func upsertAllAntigravityMCPConfigs(paths []string, mcpURL string) ([]string, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("无法定位用户目录中的 Antigravity mcp_config.json")
	}
	written := make([]string, 0, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if err := upsertAntigravityMCPConfig(p, mcpURL); err != nil {
			return written, err
		}
		written = append(written, p)
	}
	if len(written) == 0 {
		return nil, fmt.Errorf("无法定位用户目录中的 Antigravity mcp_config.json")
	}
	return written, nil
}

func removeAllAntigravityMCPConfigs(paths []string) error {
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		if err := removeAntigravityMCPConfig(p); err != nil {
			return err
		}
	}
	return nil
}

func checkAntigravityMCPInstalled(cfgPath, expectedURL string) bool {
	if cfgPath == "" {
		return false
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return false
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return false
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		return false
	}
	entry, ok := servers[antigravityMCPServerKey].(map[string]any)
	if !ok {
		return false
	}
	urlVal, _ := entry["serverUrl"].(string)
	if urlVal == "" {
		urlVal, _ = entry["url"].(string)
	}
	return strings.TrimSpace(urlVal) == strings.TrimSpace(expectedURL)
}

func upsertAntigravityMCPConfig(cfgPath, mcpURL string) error {
	if strings.TrimSpace(cfgPath) == "" {
		return fmt.Errorf("无法定位用户目录中的 Antigravity mcp_config.json")
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0755); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}

	root := make(map[string]any)
	if orig, err := os.ReadFile(cfgPath); err == nil {
		if len(orig) >= 3 && orig[0] == 0xEF && orig[1] == 0xBB && orig[2] == 0xBF {
			orig = orig[3:]
		}
		if len(strings.TrimSpace(string(orig))) > 0 {
			if uErr := json.Unmarshal(orig, &root); uErr != nil {
				return fmt.Errorf("解析现有 mcp_config.json 失败: %w", uErr)
			}
			_ = os.WriteFile(cfgPath+".bak", orig, 0644)
		}
	}

	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = make(map[string]any)
	}
	servers[antigravityMCPServerKey] = map[string]any{
		"serverUrl": mcpURL,
	}
	root["mcpServers"] = servers

	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(cfgPath, out, 0644)
}

func removeAntigravityMCPConfig(cfgPath string) error {
	if strings.TrimSpace(cfgPath) == "" {
		return nil
	}
	orig, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(orig) >= 3 && orig[0] == 0xEF && orig[1] == 0xBB && orig[2] == 0xBF {
		orig = orig[3:]
	}
	var root map[string]any
	if err := json.Unmarshal(orig, &root); err != nil {
		return fmt.Errorf("解析现有 mcp_config.json 失败: %w", err)
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		return nil
	}
	if _, exists := servers[antigravityMCPServerKey]; !exists {
		return nil
	}
	_ = os.WriteFile(cfgPath+".bak", orig, 0644)
	delete(servers, antigravityMCPServerKey)
	root["mcpServers"] = servers
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(cfgPath, out, 0644)
}
