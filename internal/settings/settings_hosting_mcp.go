package settings

// HostingMCPConfig 描述「悠闲托管 AI MCP 服务」的聚合配置。
type HostingMCPConfig struct {
	Enabled bool `json:"enabled"`
	Port    int  `json:"port"`
}

const (
	// DefaultHostingMCPPort 是悠闲托管本地 MCP HTTP/SSE 服务的默认回环端口。
	DefaultHostingMCPPort = 18766
	minHostingMCPPort     = 1024
	maxHostingMCPPort     = 65535
)

func normalizeHostingMCPPort(port int) int {
	if port <= 0 {
		return DefaultHostingMCPPort
	}
	if port < minHostingMCPPort {
		return minHostingMCPPort
	}
	if port > maxHostingMCPPort {
		return maxHostingMCPPort
	}
	return port
}

// GetHostingMCPConfig 读取悠闲托管 MCP 配置（缺省自动回落为开启 + 18766）。
func (m *Manager) GetHostingMCPConfig() HostingMCPConfig {
	return getSetting(m, func(c *Config) HostingMCPConfig {
		enabled := true
		if c.HostingMCPEnabled != nil {
			enabled = *c.HostingMCPEnabled
		}
		return HostingMCPConfig{
			Enabled: enabled,
			Port:    normalizeHostingMCPPort(c.HostingMCPPort),
		}
	})
}

// SetHostingMCPConfig 保存悠闲托管 MCP 配置并持久化到 config.json。
func (m *Manager) SetHostingMCPConfig(cfg HostingMCPConfig) error {
	return setSetting(m, func(c *Config, v HostingMCPConfig) {
		enabled := v.Enabled
		c.HostingMCPEnabled = &enabled
		c.HostingMCPPort = normalizeHostingMCPPort(v.Port)
	}, cfg)
}
