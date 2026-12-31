package account

import (
	"math"
	"strings"
	"time"
)

// transientCooldownThresholdMs 区分瞬态限流/容量抖动冷却（如 10s RATE_LIMITED、60s MODEL_CAPACITY_EXHAUSTED）
// 与长周期真实配额耗尽冷却（5 分钟 / 小时 / 周级 QUOTA_EXHAUSTED）。
const transientCooldownThresholdMs int64 = 60 * 1000

const (
	// QuotaWindowAll 表示不区分时间窗口，使用族级最小聚合（fetchAvailableModels / 未知窗口兜底）。
	QuotaWindowAll = ""
	// QuotaWindowWeekly 表示周配额窗口。
	QuotaWindowWeekly = "weekly"
	// QuotaWindowFiveHour 表示 5 小时配额窗口。
	QuotaWindowFiveHour = "five_hour"
)

// quotaWindowSnapshot 记录单账号某模型家族在特定时间窗口下的剩余比例与重置时间。
type quotaWindowSnapshot struct {
	remainingFraction float64
	resetTime         string
}

// PoolQuotaState 描述指定渠道与模型在当前号池下的聚合配额状态。
type PoolQuotaState struct {
	RemainingFraction  float64 // 号池聚合剩余比例 [0.0, 1.0]（门控与健康口径）
	HasHealthy         bool    // 是否存在健康可用账号（且聚合余量 > 0）
	LongTermExhausted  bool    // 无健康账号且并非仅短时瞬态限流（冷却 > 60s / NoQuota / 全池不支持）
	ResetTime          string  // 可选：窗口级重置时间（仅 GetPoolQuotaWindowState 填充）
	DisplayFraction    float64 // 可选：整族因他窗归零冷却时，本窗口的展示用平均剩余比例
	HasDisplayFraction bool    // 为 true 时展示接口应优先使用 DisplayFraction（不影响门控语义）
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

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func hasBoundedQuotaToken(s, token string) bool {
	offset := 0
	for {
		idx := strings.Index(s[offset:], token)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(token)
		leftOK := start == 0 || !isASCIIAlphaNum(s[start-1])
		rightOK := end == len(s) || !isASCIIAlphaNum(s[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

// InferQuotaWindow 从配额桶显示名、bucketId 或摘要标签中识别时间窗口（weekly / five_hour）。
// 未识别（如 Daily 或无窗口标签）返回 QuotaWindowAll，由调用方回退至族级最小聚合。
func InferQuotaWindow(labels ...string) string {
	for _, raw := range labels {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		if strings.Contains(s, "weekly") ||
			strings.Contains(s, "week") ||
			strings.Contains(s, "7-day") ||
			strings.Contains(s, "7 day") ||
			hasBoundedQuotaToken(s, "7d") ||
			hasBoundedQuotaToken(s, "168h") {
			return QuotaWindowWeekly
		}
		if strings.Contains(s, "five hour") ||
			strings.Contains(s, "five-hour") ||
			strings.Contains(s, "five_hour") ||
			strings.Contains(s, "fivehour") ||
			strings.Contains(s, "5-hour") ||
			strings.Contains(s, "5 hour") ||
			strings.Contains(s, "5_hour") ||
			strings.Contains(s, "5hour") ||
			hasBoundedQuotaToken(s, "5h") {
			return QuotaWindowFiveHour
		}
	}
	return QuotaWindowAll
}

func parseQuotaResetTimeMs(timeStr string) (int64, bool) {
	trimmed := strings.TrimSpace(timeStr)
	if trimmed == "" {
		return 0, false
	}
	t, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		t, err = time.Parse("2006-01-02T15:04:05Z", trimmed)
		if err != nil {
			return 0, false
		}
	}
	return t.UnixNano() / int64(time.Millisecond), true
}

func selectPoolWindowResetTime(resetTimes []string, nowMs int64) string {
	if len(resetTimes) == 0 {
		return ""
	}
	if len(resetTimes) == 1 {
		return resetTimes[0]
	}

	bestFuture := ""
	var bestFutureMs int64
	bestAny := ""
	var bestAnyMs int64
	firstRaw := ""

	for _, raw := range resetTimes {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if firstRaw == "" {
			firstRaw = trimmed
		}
		ms, ok := parseQuotaResetTimeMs(trimmed)
		if !ok {
			continue
		}
		if ms > nowMs && (bestFuture == "" || ms < bestFutureMs) {
			bestFuture = trimmed
			bestFutureMs = ms
		}
		if bestAny == "" || ms < bestAnyMs {
			bestAny = trimmed
			bestAnyMs = ms
		}
	}

	if bestFuture != "" {
		return bestFuture
	}
	if bestAny != "" {
		return bestAny
	}
	return firstRaw
}

// collectCategoryWindowSnapshots 从配额桶提取各 (category, window) 的最小剩余比例与对应 resetTime。
func collectCategoryWindowSnapshots(buckets []QuotaBucket, classify func(QuotaBucket) string) map[string]map[string]quotaWindowSnapshot {
	if len(buckets) == 0 || classify == nil {
		return nil
	}
	var out map[string]map[string]quotaWindowSnapshot
	for _, b := range buckets {
		window := InferQuotaWindow(b.ModelID, b.BucketID)
		if window == QuotaWindowAll {
			continue
		}
		category := classify(b)
		if category == "" {
			continue
		}
		frac := clampQuotaFraction(b.RemainingFraction)
		if b.RemainingFraction == 0 || b.RemainPercent == 0 {
			frac = 0.0
		}
		snap := quotaWindowSnapshot{
			remainingFraction: frac,
			resetTime:         strings.TrimSpace(b.ResetTime),
		}
		if out == nil {
			out = make(map[string]map[string]quotaWindowSnapshot)
		}
		winMap := out[category]
		if winMap == nil {
			winMap = make(map[string]quotaWindowSnapshot)
			out[category] = winMap
		}
		if cur, exists := winMap[window]; !exists || snap.remainingFraction < cur.remainingFraction {
			winMap[window] = snap
		} else if snap.remainingFraction == cur.remainingFraction && cur.resetTime == "" && snap.resetTime != "" {
			winMap[window] = snap
		}
	}
	return out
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

// recordCategoryWindowQuotasLocked 记录单账号各模型家族按时间窗口拆分的剩余比例与 resetTime 快照。
// 调用方须已持有 m.Lock()。
func (m *Manager) recordCategoryWindowQuotasLocked(accountID string, snapshots map[string]map[string]quotaWindowSnapshot) {
	if m == nil || accountID == "" || len(snapshots) == 0 {
		return
	}
	if m.categoryWindowQuotas == nil {
		m.categoryWindowQuotas = make(map[string]map[string]map[string]quotaWindowSnapshot)
	}
	accEntry := m.categoryWindowQuotas[accountID]
	if accEntry == nil {
		accEntry = make(map[string]map[string]quotaWindowSnapshot, len(snapshots))
		m.categoryWindowQuotas[accountID] = accEntry
	}
	for cat, winMap := range snapshots {
		if cat == "" || len(winMap) == 0 {
			continue
		}
		targetWin := accEntry[cat]
		if targetWin == nil {
			targetWin = make(map[string]quotaWindowSnapshot, len(winMap))
			accEntry[cat] = targetWin
		}
		for win, snap := range winMap {
			if win == QuotaWindowAll {
				continue
			}
			targetWin[win] = quotaWindowSnapshot{
				remainingFraction: clampQuotaFraction(snap.remainingFraction),
				resetTime:         strings.TrimSpace(snap.resetTime),
			}
		}
	}
}

// clearAccountCategoryQuotasLocked 清除单账号的纯内存配额快照（解冻或删除账号时调用）。
// 调用方须已持有 m.Lock()。
func (m *Manager) clearAccountCategoryQuotasLocked(accountID string) {
	if m == nil || accountID == "" {
		return
	}
	if m.categoryQuotas != nil {
		delete(m.categoryQuotas, accountID)
	}
	if m.categoryWindowQuotas != nil {
		delete(m.categoryWindowQuotas, accountID)
	}
}

func (m *Manager) lookupAccountWindowSnapshotLocked(accountID, category, window string) (quotaWindowSnapshot, bool) {
	if m.categoryWindowQuotas == nil {
		return quotaWindowSnapshot{}, false
	}
	accMap := m.categoryWindowQuotas[accountID]
	if accMap == nil {
		return quotaWindowSnapshot{}, false
	}
	winMap := accMap[category]
	if winMap == nil {
		return quotaWindowSnapshot{}, false
	}
	snap, ok := winMap[window]
	return snap, ok
}

// lookupAccountWindowDisplayLocked 返回目标窗口快照，以及同族是否存在明确归零的其他窗口快照。
// 仅当冷却可由同族另一窗口归零解释时，展示接口才允许回显目标窗口未归零的真实余量。
func (m *Manager) lookupAccountWindowDisplayLocked(accountID, category, window string) (quotaWindowSnapshot, bool, bool) {
	if m.categoryWindowQuotas == nil {
		return quotaWindowSnapshot{}, false, false
	}
	accMap := m.categoryWindowQuotas[accountID]
	if accMap == nil {
		return quotaWindowSnapshot{}, false, false
	}
	winMap := accMap[category]
	if winMap == nil {
		return quotaWindowSnapshot{}, false, false
	}
	snap, hasSnap := winMap[window]
	hasExhaustedPeer := false
	for win, peer := range winMap {
		if win != window && peer.remainingFraction <= 0 {
			hasExhaustedPeer = true
			break
		}
	}
	return snap, hasSnap, hasExhaustedPeer
}

func accountCooldownForCategoryLocked(acc *Account, ch, category string) int64 {
	if acc.Cooldowns != nil {
		if v, ok := acc.Cooldowns[category]; ok {
			return v
		}
		if v, ok := acc.Cooldowns["opencode"]; ok && ch == "opencode" {
			return v
		}
		return 0
	}
	return acc.CooldownUntil
}

func (m *Manager) collectCategoryPoolAccountsLocked(ch, category string) (candidates []*Account, eligible []*Account) {
	now := time.Now().UnixNano() / int64(time.Millisecond)
	for _, acc := range m.accounts {
		if acc == nil || acc.Provider != ch || !acc.Enabled || acc.IsAuthExpired() || acc.NoQuota {
			continue
		}
		if acc.AccessToken == "" && acc.RefreshToken == "" {
			continue
		}
		if category == "argon" && acc.HasArgonBucket != nil && !*acc.HasArgonBucket {
			continue
		}
		eligible = append(eligible, acc)
		cooldownUntil := accountCooldownForCategoryLocked(acc, ch, category)
		hasOverages := acc.EnableOverages && acc.Credits != nil && *acc.Credits > 0
		if cooldownUntil == 0 || now >= cooldownUntil || hasOverages {
			candidates = append(candidates, acc)
		}
	}
	return candidates, eligible
}

func (m *Manager) aggregatePoolQuotaStateLocked(ch, category string, candidates []*Account, eligible []*Account, now int64) PoolQuotaState {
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
	for _, acc := range eligible {
		cooldownUntil := accountCooldownForCategoryLocked(acc, ch, category)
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

func (m *Manager) aggregatePoolQuotaWindowStateLocked(ch, category, win string, candidates []*Account, eligible []*Account, now int64) PoolQuotaState {
	healthyCount := 0
	sumFrac := 0.0
	var resetTimes []string
	for _, acc := range candidates {
		if acc == nil || acc.NoQuota {
			continue
		}
		healthyCount++
		snap, hasSnap := m.lookupAccountWindowSnapshotLocked(acc.ID, category, win)
		if hasSnap && snap.resetTime != "" {
			resetTimes = append(resetTimes, snap.resetTime)
		}
		if acc.EnableOverages && acc.Credits != nil && *acc.Credits > 0 {
			sumFrac += 1.0
			continue
		}
		if hasSnap && snap.remainingFraction > 0 {
			sumFrac += clampQuotaFraction(snap.remainingFraction)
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
		return PoolQuotaState{
			RemainingFraction: clampQuotaFraction(sumFrac / float64(healthyCount)),
			HasHealthy:        true,
			LongTermExhausted: false,
			ResetTime:         selectPoolWindowResetTime(resetTimes, now),
		}
	}

	// 无健康可用账号时，维持与 GetPoolQuotaState 一致的瞬态/长耗尽判定，并提取匹配账号的窗口 resetTime；
	// 若全部符合条件账号的冷却均可由同族另一窗口归零解释，则额外计算本窗口展示平均值（不改变门控字段）。
	displaySum := 0.0
	displayCount := 0
	hasUnexplainedCooldown := false
	for _, acc := range eligible {
		snap, hasSnap, hasExhaustedPeer := m.lookupAccountWindowDisplayLocked(acc.ID, category, win)
		if hasSnap && snap.resetTime != "" {
			resetTimes = append(resetTimes, snap.resetTime)
		}

		cooldownUntil := accountCooldownForCategoryLocked(acc, ch, category)
		if cooldownUntil > now && cooldownUntil-now <= transientCooldownThresholdMs {
			return PoolQuotaState{
				RemainingFraction: 0,
				HasHealthy:        false,
				LongTermExhausted: false,
			}
		}
		if !hasExhaustedPeer {
			hasUnexplainedCooldown = true
		} else if hasSnap {
			displaySum += clampQuotaFraction(snap.remainingFraction)
			displayCount++
		}
	}

	state := PoolQuotaState{
		RemainingFraction: 0,
		HasHealthy:        false,
		LongTermExhausted: true,
		ResetTime:         selectPoolWindowResetTime(resetTimes, now),
	}
	if !hasUnexplainedCooldown && displayCount > 0 {
		avg := clampQuotaFraction(displaySum / float64(displayCount))
		if avg > 0 {
			state.DisplayFraction = avg
			state.HasDisplayFraction = true
		}
	}
	return state
}

func (m *Manager) collectModelEligibleAccountsLocked(ch, normModel string, now int64) []*Account {
	var eligible []*Account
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
		eligible = append(eligible, acc)
	}
	return eligible
}

// GetPoolQuotaStateByCategory 按模型家族类别（gemini / claude / argon）聚合号池配额状态，
// 避免家族级配额桶与总结接口受硬编码旧模型版本号（如 claude-opus-4-5）的 SupportedModels 过滤影响。
func (m *Manager) GetPoolQuotaStateByCategory(channel, category string) PoolQuotaState {
	if m == nil {
		return PoolQuotaState{}
	}
	cat := strings.ToLower(strings.TrimSpace(category))
	if cat == "" {
		return PoolQuotaState{}
	}
	ch := strings.TrimSpace(channel)
	if ch == "" {
		ch = m.GetActiveChannel()
	}
	now := time.Now().UnixNano() / int64(time.Millisecond)

	m.RLock()
	defer m.RUnlock()
	candidates, eligible := m.collectCategoryPoolAccountsLocked(ch, cat)
	return m.aggregatePoolQuotaStateLocked(ch, cat, candidates, eligible, now)
}

// GetPoolQuotaWindowStateByCategory 按 (channel, category, window) 聚合号池对应时间窗口的平均剩余比例与重置时间。
// 用于 retrieveUserQuotaSummary / 429 Mock 等家族级配额展示场景，不依赖具体模型版本探针；
// window 为空时回退至 GetPoolQuotaStateByCategory。
func (m *Manager) GetPoolQuotaWindowStateByCategory(channel, category, window string) PoolQuotaState {
	if m == nil {
		return PoolQuotaState{}
	}
	cat := strings.ToLower(strings.TrimSpace(category))
	if cat == "" {
		return PoolQuotaState{}
	}
	win := strings.TrimSpace(window)
	if win == QuotaWindowAll {
		return m.GetPoolQuotaStateByCategory(channel, cat)
	}
	ch := strings.TrimSpace(channel)
	if ch == "" {
		ch = m.GetActiveChannel()
	}
	now := time.Now().UnixNano() / int64(time.Millisecond)

	m.RLock()
	defer m.RUnlock()
	candidates, eligible := m.collectCategoryPoolAccountsLocked(ch, cat)
	return m.aggregatePoolQuotaWindowStateLocked(ch, cat, win, candidates, eligible, now)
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
	eligible := m.collectModelEligibleAccountsLocked(ch, normModel, now)
	return m.aggregatePoolQuotaStateLocked(ch, category, candidates, eligible, now)
}

// GetPoolQuotaWindowState 按 (channel, modelName, window) 聚合号池对应时间窗口的剩余比例（健康可用账号平均值）与重置时间。
// 与桌面端汇总面板 aggregateQuotaUI.ts 平均值口径保持一致，避免多账号之和 >= 1.0 时客户端弹窗恒显 100%。
// window 为空或 modelName 为空时回退至族级 GetPoolQuotaState（求和钳位），保证未知窗口与 fetchAvailableModels 行为不变。
// 注意：Manager.RWMutex 不可重入，必须在获取 m.RLock() 之前完成所有调用外部加锁方法的操作。
func (m *Manager) GetPoolQuotaWindowState(channel, modelName, window string) PoolQuotaState {
	if m == nil {
		return PoolQuotaState{}
	}
	win := strings.TrimSpace(window)
	if win == QuotaWindowAll || strings.TrimSpace(modelName) == "" {
		return m.GetPoolQuotaState(channel, modelName)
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
	eligible := m.collectModelEligibleAccountsLocked(ch, normModel, now)
	return m.aggregatePoolQuotaWindowStateLocked(ch, category, win, candidates, eligible, now)
}
