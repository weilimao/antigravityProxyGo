package account

import (
	"math"
	"strings"
	"time"
)

// transientCooldownThresholdMs 区分瞬态限流/容量抖动冷却（如 10s RATE_LIMITED、60s MODEL_CAPACITY_EXHAUSTED）
// 与长周期真实配额耗尽冷却（5 分钟 / 小时 / 周级 QUOTA_EXHAUSTED）。
const transientCooldownThresholdMs int64 = 60 * 1000

// PoolQuotaState 描述指定渠道与模型在当前号池下的聚合配额状态。
type PoolQuotaState struct {
	RemainingFraction float64 // 号池聚合剩余比例 [0.0, 1.0]
	HasHealthy        bool    // 是否存在健康可用账号（且聚合余量 > 0）
	LongTermExhausted bool    // 无健康账号且并非仅短时瞬态限流（冷却 > 60s / NoQuota / 全池不支持）
}

func clampQuotaFraction(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return math.Round(v*1e6) / 1e6
}

// recordCategoryQuotasLocked 记录单账号各模型家族最小剩余比例快照。
// 调用方须已持有 m.Lock()。
func (m *Manager) recordCategoryQuotasLocked(accountID string, quotas map[string]float64) {
	if m == nil || accountID == "" || len(quotas) == 0 {
		return
	}
	if m.categoryQuotas == nil {
		m.categoryQuotas = make(map[string]map[string]float64)
	}
	entry := m.categoryQuotas[accountID]
	if entry == nil {
		entry = make(map[string]float64, len(quotas))
		m.categoryQuotas[accountID] = entry
	}
	for cat, frac := range quotas {
		if cat == "" {
			continue
		}
		entry[cat] = clampQuotaFraction(frac)
	}
}

// clearAccountCategoryQuotasLocked 清除单账号的纯内存配额快照（解冻或删除账号时调用）。
// 调用方须已持有 m.Lock()。
func (m *Manager) clearAccountCategoryQuotasLocked(accountID string) {
	if m == nil || accountID == "" || m.categoryQuotas == nil {
		return
	}
	delete(m.categoryQuotas, accountID)
}

// GetPoolQuotaState 基于号池可用账号与纯内存分族配额快照计算指定渠道与模型的聚合配额状态。
// 注意：Manager.RWMutex 不可重入，必须在获取 m.RLock() 之前完成所有调用外部加锁方法的操作。
func (m *Manager) GetPoolQuotaState(channel, modelName string) PoolQuotaState {
	if m == nil {
		return PoolQuotaState{}
	}

	ch := strings.TrimSpace(channel)
	if ch == "" {
		ch = m.GetActiveChannel()
	}

	candidates := m.GetAvailableAccountsForChannel(ch, modelName)
	category := m.GetModelCategoryByProvider(ch, modelName)
	normModel := normalizeCapabilityModel(modelName)
	now := time.Now().UnixNano() / int64(time.Millisecond)

	m.RLock()
	defer m.RUnlock()

	healthyCount := 0
	sumFrac := 0.0
	for _, acc := range candidates {
		if acc == nil || acc.NoQuota {
			continue
		}
		healthyCount++
		if acc.EnableOverages && acc.Credits != nil && *acc.Credits > 0 {
			sumFrac += 1.0
			continue
		}
		if catMap := m.categoryQuotas[acc.ID]; catMap != nil {
			if frac, ok := catMap[category]; ok && frac > 0 {
				sumFrac += clampQuotaFraction(frac)
				continue
			}
		}
		// 尚未刷新配额的冷启动账号，或冷却已自然过期恢复后的陈旧 <=0 快照，按乐观可用 1.0 计入。
		sumFrac += 1.0
	}

	if healthyCount > 0 {
		if sumFrac > 1.0 {
			sumFrac = 1.0
		}
		return PoolQuotaState{
			RemainingFraction: math.Round(sumFrac*1e6) / 1e6,
			HasHealthy:        true,
			LongTermExhausted: false,
		}
	}

	// 无健康可用账号时，细分「仅短时瞬态限流（<=60s）」与「长周期真实耗尽/无额/全池不支持」。
	for _, acc := range m.accounts {
		if acc == nil || acc.Provider != ch || !acc.Enabled || acc.IsAuthExpired() || acc.NoQuota {
			continue
		}
		if acc.AccessToken == "" && acc.RefreshToken == "" {
			continue
		}
		if normModel != "" {
			if acc.IsModelMarkedUnsupported(normModel, now) {
				continue
			}
			if known, sup := acc.ExplicitlySupportsModel(normModel); known && !sup {
				continue
			}
		}

		cooldownUntil := int64(0)
		if acc.Cooldowns != nil {
			if v, ok := acc.Cooldowns[category]; ok {
				cooldownUntil = v
			} else if v, ok := acc.Cooldowns["opencode"]; ok && ch == "opencode" {
				cooldownUntil = v
			}
		} else {
			cooldownUntil = acc.CooldownUntil
		}

		if cooldownUntil > now && cooldownUntil-now <= transientCooldownThresholdMs {
			return PoolQuotaState{
				RemainingFraction: 0,
				HasHealthy:        false,
				LongTermExhausted: false,
			}
		}
	}

	return PoolQuotaState{
		RemainingFraction: 0,
		HasHealthy:        false,
		LongTermExhausted: true,
	}
}
