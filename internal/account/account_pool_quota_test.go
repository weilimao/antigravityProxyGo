package account

import (
	"math"
	"testing"
	"time"
)

func TestPoolQuotaState_AggregationAndClamping(t *testing.T) {
	mgr := NewManager()
	mgr.Init(t.TempDir())
	mgr.SetActiveChannel("antigravity")
	mgr.SetPoolMode(true)

	// 1. 两个账号各自刷出 0.40 Gemini -> 聚合 0.80；再加第 3 个 0.40 -> 钳位 1.0。
	// 同时仅 1 个账号拥有 0.15 Claude，另两号 Claude 耗尽 -> Claude 聚合应精准为 0.15。
	acc1 := &Account{ID: "a1", Email: "a1@gmail.com", Provider: "antigravity", AccessToken: "ya29.1", Enabled: true}
	acc2 := &Account{ID: "a2", Email: "a2@gmail.com", Provider: "antigravity", AccessToken: "ya29.2", Enabled: true}
	acc3 := &Account{ID: "a3", Email: "a3@gmail.com", Provider: "antigravity", AccessToken: "ya29.3", Enabled: true}
	mgr.AddAccount(acc1)
	mgr.AddAccount(acc2)
	mgr.AddAccount(acc3)

	futureReset := time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)

	mgr.UpdateAccountCooldownFromQuota("a1", []QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit", RemainingFraction: 0.60, RemainPercent: 60},
		{Group: "Gemini Models", ModelID: "Five Hour Limit", RemainingFraction: 0.40, RemainPercent: 40},
		{Group: "Claude and GPT models", ModelID: "Weekly Limit", RemainingFraction: 0.15, RemainPercent: 15},
	})
	mgr.UpdateAccountCooldownFromQuota("a2", []QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit", RemainingFraction: 0.40, RemainPercent: 40},
		{Group: "Claude and GPT models", ModelID: "Weekly Limit", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: futureReset},
	})
	// a3 保持冷启动未刷新前，按乐观可用 1.0 计入；先给 a3 也刷新后再测冷启动号
	mgr.UpdateAccountCooldownFromQuota("a3", []QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit", RemainingFraction: 0.40, RemainPercent: 40},
		{Group: "Claude and GPT models", ModelID: "Weekly Limit", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: futureReset},
	})

	gemState := mgr.GetPoolQuotaState("antigravity", "gemini-3.5-flash")
	if !gemState.HasHealthy || gemState.LongTermExhausted || gemState.RemainingFraction != 1.0 {
		t.Fatalf("expected gemini clamped to 1.0 healthy, got %+v", gemState)
	}

	claudeState := mgr.GetPoolQuotaState("antigravity", "claude-opus-4-5")
	if !claudeState.HasHealthy || claudeState.LongTermExhausted || math.Abs(claudeState.RemainingFraction-0.15) > 1e-6 {
		t.Fatalf("expected claude aggregated to 0.15 healthy, got %+v", claudeState)
	}

	// 2. a1 若启用超额积分且有余额，即使快照为 0.15 也应计为 1.0
	credits := 50.0
	mgr.UpdateAccountCredits("a1", credits)
	mgr.UpdateAccountOverages("a1", true)
	claudeOver := mgr.GetPoolQuotaState("antigravity", "claude-opus-4-5")
	if !claudeOver.HasHealthy || claudeOver.RemainingFraction != 1.0 {
		t.Fatalf("expected overage account counted as 1.0, got %+v", claudeOver)
	}
	mgr.UpdateAccountOverages("a1", false)

	// 3. 新增冷启动未刷新账号 a4 -> 乐观计 1.0
	acc4 := &Account{ID: "a4", Email: "a4@gmail.com", Provider: "antigravity", AccessToken: "ya29.4", Enabled: true}
	mgr.AddAccount(acc4)
	claudeWithCold := mgr.GetPoolQuotaState("antigravity", "claude-opus-4-5")
	if !claudeWithCold.HasHealthy || claudeWithCold.RemainingFraction != 1.0 {
		t.Fatalf("expected cold unprobed account to contribute 1.0, got %+v", claudeWithCold)
	}
	mgr.RemoveAccount("a4")

	// 4. 冷却已自然过期的陈旧 0 快照不应卡死，应按乐观可用 1.0 计入
	mgr.SetAccountCooldown("a2", time.Now().Add(-5*time.Second).UnixNano()/1e6, "claude-opus-4-5")
	claudeExpired := mgr.GetPoolQuotaState("antigravity", "claude-opus-4-5")
	if !claudeExpired.HasHealthy || claudeExpired.RemainingFraction != 1.0 {
		t.Fatalf("expected expired cooldown with stale 0 snapshot to recover to 1.0, got %+v", claudeExpired)
	}
}

func TestPoolQuotaState_TransientVsLongTermExhausted(t *testing.T) {
	mgr := NewManager()
	mgr.Init(t.TempDir())
	mgr.SetActiveChannel("antigravity")
	mgr.SetPoolMode(true)

	acc := &Account{ID: "t1", Email: "t1@gmail.com", Provider: "antigravity", AccessToken: "ya29.t1", Enabled: true}
	mgr.AddAccount(acc)

	// 1. 短时 10s RATE_LIMITED -> HasHealthy=false, LongTermExhausted=false
	mgr.SetAccountCooldown("t1", time.Now().Add(10*time.Second).UnixNano()/1e6, "claude-opus-5-5-high")
	stShort := mgr.GetPoolQuotaState("antigravity", "claude-opus-5-5-high")
	if stShort.HasHealthy || stShort.LongTermExhausted {
		t.Fatalf("expected transient cooldown to yield HasHealthy=false & LongTermExhausted=false, got %+v", stShort)
	}

	// 同账号 gemini 与 argon 不受 claude 冷却影响（分族隔离）
	stGem := mgr.GetPoolQuotaState("antigravity", "gemini-4-neon-xhigh")
	if !stGem.HasHealthy || stGem.RemainingFraction != 1.0 {
		t.Fatalf("expected gemini unaffected by claude cooldown, got %+v", stGem)
	}
	stArgon := mgr.GetPoolQuotaState("antigravity", "gemini-4-argon-medium")
	if !stArgon.HasHealthy || stArgon.RemainingFraction != 1.0 {
		t.Fatalf("expected argon unaffected by claude cooldown, got %+v", stArgon)
	}

	// 2. 长周期冷却（5 分钟）-> HasHealthy=false, LongTermExhausted=true
	mgr.SetAccountCooldown("t1", time.Now().Add(5*time.Minute).UnixNano()/1e6, "claude-opus-5-5-high")
	stLong := mgr.GetPoolQuotaState("antigravity", "claude-opus-5-5-high")
	if stLong.HasHealthy || !stLong.LongTermExhausted {
		t.Fatalf("expected long cooldown to yield LongTermExhausted=true, got %+v", stLong)
	}

	// 3. NoQuota -> HasHealthy=false, LongTermExhausted=true
	mgr.ClearAccountCooldown("t1")
	mgr.UpdateAccountNoQuota("t1", true)
	stNoQ := mgr.GetPoolQuotaState("antigravity", "gemini-4-neon-xhigh")
	if stNoQ.HasHealthy || !stNoQ.LongTermExhausted {
		t.Fatalf("expected NoQuota to yield LongTermExhausted=true, got %+v", stNoQ)
	}
}

func TestPoolQuotaState_ClearAndRemoveCleanup(t *testing.T) {
	mgr := NewManager()
	mgr.Init(t.TempDir())
	mgr.SetActiveChannel("antigravity")
	mgr.SetPoolMode(true)

	mgr.AddAccount(&Account{ID: "c1", Email: "c1@gmail.com", Provider: "antigravity", AccessToken: "ya29.c1", Enabled: true})
	mgr.AddAccount(&Account{ID: "c2", Email: "c2@gmail.com", Provider: "antigravity", AccessToken: "ya29.c2", Enabled: true})

	mgr.UpdateAccountCooldownFromQuota("c1", []QuotaBucket{
		{Group: "Gemini Models", ModelID: "Five Hour Limit", RemainingFraction: 0.25, RemainPercent: 25},
	})
	mgr.UpdateAccountCooldownFromQuota("c2", []QuotaBucket{
		{Group: "Gemini Models", ModelID: "Five Hour Limit", RemainingFraction: 0.30, RemainPercent: 30},
	})

	// ClearAccountCooldown 应清理 c1 快照
	mgr.ClearAccountCooldown("c1")
	mgr.RLock()
	_, c1Exists := mgr.categoryQuotas["c1"]
	_, c2Exists := mgr.categoryQuotas["c2"]
	mgr.RUnlock()
	if c1Exists {
		t.Fatalf("expected c1 categoryQuotas cleared on ClearAccountCooldown")
	}
	if !c2Exists {
		t.Fatalf("expected c2 categoryQuotas retained")
	}

	// RemoveAccount 应清理 c2 快照
	mgr.RemoveAccount("c2")
	mgr.RLock()
	_, c2After := mgr.categoryQuotas["c2"]
	mgr.RUnlock()
	if c2After {
		t.Fatalf("expected c2 categoryQuotas cleared on RemoveAccount")
	}
}
