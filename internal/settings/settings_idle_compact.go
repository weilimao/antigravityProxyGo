package settings

import "strings"

const (
	// DefaultIdleCompactThresholdSecs 默认不活跃时间阈值（秒）：5 分钟。
	DefaultIdleCompactThresholdSecs = 300
	// MinIdleCompactThresholdSecs 最小不活跃时间阈值（秒）：30 秒，防止正常对话连续工具调用误触发。
	MinIdleCompactThresholdSecs = 30
	// MaxIdleCompactThresholdSecs 最大不活跃时间阈值（秒）：24 小时。
	MaxIdleCompactThresholdSecs = 86400

	// DefaultIdleCompactMinContextTokens 默认进入时间阈值判断的最小上下文 Token 门槛：40K。
	DefaultIdleCompactMinContextTokens = 40000
	// MinIdleCompactMinContextTokens 最小上下文 Token 门槛：1000。
	MinIdleCompactMinContextTokens = 1000
	// MaxIdleCompactMinContextTokens 最大上下文 Token 门槛：200 万。
	MaxIdleCompactMinContextTokens = 2000000

	// IdleCompactSummaryModelFollowMain 表示跟随当前对话主模型执行摘要压缩。
	IdleCompactSummaryModelFollowMain = "follow-main"
	// DefaultIdleCompactSummaryModel 默认摘要模型：跟随当前对话主模型，与官方默认策略一致并避免硬编码模型在号池不存在触发 404。
	DefaultIdleCompactSummaryModel = IdleCompactSummaryModelFollowMain

	// DefaultIdleCompactKeepRecentTurns 默认保留最近完整对话轮次数。
	DefaultIdleCompactKeepRecentTurns = 2
	// MinIdleCompactKeepRecentTurns 最少保留轮次。
	MinIdleCompactKeepRecentTurns = 1
	// MaxIdleCompactKeepRecentTurns 最多保留轮次。
	MaxIdleCompactKeepRecentTurns = 10
)

// IdleCompactConfig 定义代理侧「会话不活跃超时自动压缩」配置。
// 默认关闭（Enabled: false），用户可在号池工具栏中按需开启与调整阈值。
type IdleCompactConfig struct {
	Enabled           bool   `json:"enabled"`
	IdleThresholdSecs int    `json:"idleThresholdSecs"`
	MinContextTokens  int    `json:"minContextTokens"`
	SummaryModel      string `json:"summaryModel"`
	KeepRecentTurns   int    `json:"keepRecentTurns"`
}

// DefaultIdleCompactConfig 返回默认关闭且各阈值处于推荐值的配置。
func DefaultIdleCompactConfig() IdleCompactConfig {
	return IdleCompactConfig{
		Enabled:           false,
		IdleThresholdSecs: DefaultIdleCompactThresholdSecs,
		MinContextTokens:  DefaultIdleCompactMinContextTokens,
		SummaryModel:      DefaultIdleCompactSummaryModel,
		KeepRecentTurns:   DefaultIdleCompactKeepRecentTurns,
	}
}

// NormalizeIdleCompactConfig 对配置执行默认值兜底与越界钳位：
// - <=0 的数值字段回退默认值，保证旧配置零值平滑兼容；
// - 越界值钳位到安全区间；
// - SummaryModel 去空白后若为空则回退默认模型，保留 "follow-main" 特殊值。
func NormalizeIdleCompactConfig(cfg IdleCompactConfig) IdleCompactConfig {
	out := IdleCompactConfig{
		Enabled:           cfg.Enabled,
		IdleThresholdSecs: cfg.IdleThresholdSecs,
		MinContextTokens:  cfg.MinContextTokens,
		SummaryModel:      strings.TrimSpace(cfg.SummaryModel),
		KeepRecentTurns:   cfg.KeepRecentTurns,
	}

	if out.IdleThresholdSecs <= 0 {
		out.IdleThresholdSecs = DefaultIdleCompactThresholdSecs
	} else if out.IdleThresholdSecs < MinIdleCompactThresholdSecs {
		out.IdleThresholdSecs = MinIdleCompactThresholdSecs
	} else if out.IdleThresholdSecs > MaxIdleCompactThresholdSecs {
		out.IdleThresholdSecs = MaxIdleCompactThresholdSecs
	}

	if out.MinContextTokens <= 0 {
		out.MinContextTokens = DefaultIdleCompactMinContextTokens
	} else if out.MinContextTokens < MinIdleCompactMinContextTokens {
		out.MinContextTokens = MinIdleCompactMinContextTokens
	} else if out.MinContextTokens > MaxIdleCompactMinContextTokens {
		out.MinContextTokens = MaxIdleCompactMinContextTokens
	}

	if out.SummaryModel == "" {
		out.SummaryModel = DefaultIdleCompactSummaryModel
	}

	if out.KeepRecentTurns <= 0 {
		out.KeepRecentTurns = DefaultIdleCompactKeepRecentTurns
	} else if out.KeepRecentTurns < MinIdleCompactKeepRecentTurns {
		out.KeepRecentTurns = MinIdleCompactKeepRecentTurns
	} else if out.KeepRecentTurns > MaxIdleCompactKeepRecentTurns {
		out.KeepRecentTurns = MaxIdleCompactKeepRecentTurns
	}

	return out
}

// GetIdleCompactConfig 获取归一化后的超时会话自动压缩配置。
func (m *Manager) GetIdleCompactConfig() IdleCompactConfig {
	return getSetting(m, func(c *Config) IdleCompactConfig {
		return NormalizeIdleCompactConfig(c.IdleCompact)
	})
}

// SetIdleCompactConfig 归一化并持久化超时会话自动压缩配置。
func (m *Manager) SetIdleCompactConfig(cfg IdleCompactConfig) error {
	normalized := NormalizeIdleCompactConfig(cfg)
	return setSetting(m, func(c *Config, v IdleCompactConfig) {
		c.IdleCompact = v
	}, normalized)
}
