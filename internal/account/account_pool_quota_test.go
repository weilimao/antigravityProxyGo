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
	t.Cleanup(func() { time.Sleep(150 * time.Millisecond) })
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

	// ClearAccountCooldown 应清理 c1 快照（含窗口级快照）
	mgr.ClearAccountCooldown("c1")
	mgr.RLock()
	_, c1Exists := mgr.categoryQuotas["c1"]
	_, c1WinExists := mgr.categoryWindowQuotas["c1"]
	_, c2Exists := mgr.categoryQuotas["c2"]
	_, c2WinExists := mgr.categoryWindowQuotas["c2"]
	mgr.RUnlock()
	if c1Exists || c1WinExists {
		t.Fatalf("expected c1 categoryQuotas & categoryWindowQuotas cleared on ClearAccountCooldown")
	}
	if !c2Exists || !c2WinExists {
		t.Fatalf("expected c2 categoryQuotas & categoryWindowQuotas retained")
	}

	// RemoveAccount 应清理 c2 快照（含窗口级快照）
	mgr.RemoveAccount("c2")
	mgr.RLock()
	_, c2After := mgr.categoryQuotas["c2"]
	_, c2WinAfter := mgr.categoryWindowQuotas["c2"]
	mgr.RUnlock()
	if c2After || c2WinAfter {
		t.Fatalf("expected c2 categoryQuotas & categoryWindowQuotas cleared on RemoveAccount")
	}
}

func TestPoolQuotaState_InferQuotaWindow(t *testing.T) {
	cases := []struct {
		name   string
		labels []string
		want   string
	}{
		{name: "weekly remaining", labels: []string{"Weekly Limit Remaining"}, want: QuotaWindowWeekly},
		{name: "weekly quota summary", labels: []string{"Gemini Weekly Quota"}, want: QuotaWindowWeekly},
		{name: "7d bounded", labels: []string{"gemini_7d_limit"}, want: QuotaWindowWeekly},
		{name: "five hour remaining", labels: []string{"Five Hour Limit Remaining"}, want: QuotaWindowFiveHour},
		{name: "five hour short", labels: []string{"5-Hour Quota"}, want: QuotaWindowFiveHour},
		{name: "5h limit", labels: []string{"5h limit"}, want: QuotaWindowFiveHour},
		{name: "5h bounded underscore", labels: []string{"claude_5h"}, want: QuotaWindowFiveHour},
		{name: "daily unknown", labels: []string{"Daily"}, want: QuotaWindowAll},
		{name: "no false positive m5h2", labels: []string{"model-m5h2"}, want: QuotaWindowAll},
		{name: "no false positive m7d1", labels: []string{"model-m7d1"}, want: QuotaWindowAll},
	}
	for _, tc := range cases {
		if got := InferQuotaWindow(tc.labels...); got != tc.want {
			t.Fatalf("%s: InferQuotaWindow(%v) = %q, want %q", tc.name, tc.labels, got, tc.want)
		}
	}
}

func TestPoolQuotaState_WindowIsolationAndResetTime(t *testing.T) {
	mgr := NewManager()
	mgr.Init(t.TempDir())
	t.Cleanup(func() { time.Sleep(150 * time.Millisecond) })
	mgr.SetActiveChannel("antigravity")
	mgr.SetPoolMode(true)

	now := time.Now().UTC()
	gemWeeklyReset := now.Add(6 * time.Minute).Format(time.RFC3339)
	gem5hReset := now.Add(2*time.Hour + 13*time.Minute).Format(time.RFC3339)
	claudeWeeklyReset := now.Add(93 * time.Hour).Format(time.RFC3339)
	claude5hReset := now.Add(4*time.Hour + 20*time.Minute).Format(time.RFC3339)
	secondGemWeeklyReset := now.Add(2 * time.Minute).Format(time.RFC3339)
	pastReset := now.Add(-10 * time.Minute).Format(time.RFC3339)

	mgr.AddAccount(&Account{ID: "solo", Email: "solo@gmail.com", Provider: "antigravity", AccessToken: "ya29.solo", Enabled: true})
	mgr.UpdateAccountCooldownFromQuota("solo", []QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.5481, RemainPercent: 55, ResetTime: gemWeeklyReset},
		{Group: "Gemini Models", ModelID: "Five Hour Limit Remaining", RemainingFraction: 0.2726, RemainPercent: 27, ResetTime: gem5hReset},
		{Group: "Claude and GPT models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.50, RemainPercent: 50, ResetTime: claudeWeeklyReset},
		{Group: "Claude and GPT models", ModelID: "Five Hour Limit Remaining", RemainingFraction: 1.0, RemainPercent: 100, ResetTime: claude5hReset},
	})

	// 1. 族级 GetPoolQuotaState 保持原有最小值语义（供 fetchAvailableModels 门控使用）
	if st := mgr.GetPoolQuotaState("antigravity", "gemini-3.5-flash"); !st.HasHealthy || math.Abs(st.RemainingFraction-0.2726) > 1e-6 || st.ResetTime != "" {
		t.Fatalf("expected family gemini min=0.2726 without resetTime, got %+v", st)
	}
	if st := mgr.GetPoolQuotaState("antigravity", "claude-opus-4-5"); !st.HasHealthy || math.Abs(st.RemainingFraction-0.50) > 1e-6 {
		t.Fatalf("expected family claude min=0.50, got %+v", st)
	}

	// 2. 单启用账号窗口级独立比例与精确 resetTime
	gw := mgr.GetPoolQuotaWindowState("antigravity", "gemini-3.5-flash", QuotaWindowWeekly)
	g5 := mgr.GetPoolQuotaWindowState("antigravity", "gemini-3.5-flash", QuotaWindowFiveHour)
	cw := mgr.GetPoolQuotaWindowState("antigravity", "claude-opus-4-5", QuotaWindowWeekly)
	c5 := mgr.GetPoolQuotaWindowState("antigravity", "claude-opus-4-5", QuotaWindowFiveHour)

	if !gw.HasHealthy || math.Abs(gw.RemainingFraction-0.5481) > 1e-6 || gw.ResetTime != gemWeeklyReset {
		t.Fatalf("unexpected gemini weekly state: %+v", gw)
	}
	if !g5.HasHealthy || math.Abs(g5.RemainingFraction-0.2726) > 1e-6 || g5.ResetTime != gem5hReset {
		t.Fatalf("unexpected gemini 5h state: %+v", g5)
	}
	if !cw.HasHealthy || math.Abs(cw.RemainingFraction-0.50) > 1e-6 || cw.ResetTime != claudeWeeklyReset {
		t.Fatalf("unexpected claude weekly state: %+v", cw)
	}
	if !c5.HasHealthy || math.Abs(c5.RemainingFraction-1.0) > 1e-6 || c5.ResetTime != claude5hReset {
		t.Fatalf("unexpected claude 5h state: %+v", c5)
	}

	// 3. 未知窗口回退至族级最小聚合
	if fallback := mgr.GetPoolQuotaWindowState("antigravity", "gemini-3.5-flash", QuotaWindowAll); math.Abs(fallback.RemainingFraction-0.2726) > 1e-6 {
		t.Fatalf("expected QuotaWindowAll fallback to 0.2726, got %+v", fallback)
	}

	// 4. 多启用账号按窗口求平均与最早未来 resetTime 选取（忽略过期 resetTime）
	mgr.AddAccount(&Account{ID: "peer", Email: "peer@gmail.com", Provider: "antigravity", AccessToken: "ya29.peer", Enabled: true})
	mgr.UpdateAccountCooldownFromQuota("peer", []QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.30, RemainPercent: 30, ResetTime: secondGemWeeklyReset},
		{Group: "Gemini Models", ModelID: "Five Hour Limit Remaining", RemainingFraction: 0.40, RemainPercent: 40, ResetTime: pastReset},
	})
	gwMulti := mgr.GetPoolQuotaWindowState("antigravity", "gemini-3.5-flash", QuotaWindowWeekly)
	g5Multi := mgr.GetPoolQuotaWindowState("antigravity", "gemini-3.5-flash", QuotaWindowFiveHour)
	if !gwMulti.HasHealthy || math.Abs(gwMulti.RemainingFraction-0.42405) > 1e-6 || gwMulti.ResetTime != secondGemWeeklyReset {
		t.Fatalf("unexpected multi gemini weekly state: %+v (want frac=0.42405 reset=%s)", gwMulti, secondGemWeeklyReset)
	}
	if !g5Multi.HasHealthy || math.Abs(g5Multi.RemainingFraction-0.3363) > 1e-6 || g5Multi.ResetTime != gem5hReset {
		t.Fatalf("unexpected multi gemini 5h state: %+v (want frac=0.3363 reset=%s)", g5Multi, gem5hReset)
	}

	// 4b. 三启用账号余量之和远超 1.0 时，窗口查询仍返回真实平均值（而非钳位 1.0）
	mgrAvg := NewManager()
	mgrAvg.Init(t.TempDir())
	mgrAvg.SetActiveChannel("antigravity")
	mgrAvg.SetPoolMode(true)
	t1 := now.Add(119 * time.Hour).Format(time.RFC3339)
	t2 := now.Add(98 * time.Hour).Format(time.RFC3339)
	t3 := now.Add(118 * time.Hour).Format(time.RFC3339)
	mgrAvg.AddAccount(&Account{ID: "u1", Email: "u1@gmail.com", Provider: "antigravity", AccessToken: "ya29.u1", Enabled: true})
	mgrAvg.AddAccount(&Account{ID: "u2", Email: "u2@gmail.com", Provider: "antigravity", AccessToken: "ya29.u2", Enabled: true})
	mgrAvg.AddAccount(&Account{ID: "u3", Email: "u3@gmail.com", Provider: "antigravity", AccessToken: "ya29.u3", Enabled: true})
	mgrAvg.UpdateAccountCooldownFromQuota("u1", []QuotaBucket{{Group: "Gemini Models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.8341, RemainPercent: 83, ResetTime: t1}})
	mgrAvg.UpdateAccountCooldownFromQuota("u2", []QuotaBucket{{Group: "Gemini Models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.9050, RemainPercent: 91, ResetTime: t2}})
	mgrAvg.UpdateAccountCooldownFromQuota("u3", []QuotaBucket{{Group: "Gemini Models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.9216, RemainPercent: 92, ResetTime: t3}})
	gwAvg := mgrAvg.GetPoolQuotaWindowState("antigravity", "gemini-3.5-flash", QuotaWindowWeekly)
	if !gwAvg.HasHealthy || math.Abs(gwAvg.RemainingFraction-0.8869) > 1e-6 || gwAvg.ResetTime != t2 {
		t.Fatalf("unexpected 3-account avg gemini weekly state: %+v (want frac=0.8869 reset=%s)", gwAvg, t2)
	}

	// 5. 运行时长冷却必须压制陈旧窗口快照（不虚报可用也不透出 DisplayFraction），同时保留真实窗口 resetTime
	mgr.RemoveAccount("peer")
	mgr.SetAccountCooldown("solo", now.Add(15*time.Minute).UnixNano()/1e6, "claude-opus-4-5")
	cwCool := mgr.GetPoolQuotaWindowState("antigravity", "claude-opus-4-5", QuotaWindowWeekly)
	c5Cool := mgr.GetPoolQuotaWindowState("antigravity", "claude-opus-4-5", QuotaWindowFiveHour)
	if cwCool.HasHealthy || !cwCool.LongTermExhausted || cwCool.RemainingFraction != 0 || cwCool.HasDisplayFraction || cwCool.ResetTime != claudeWeeklyReset {
		t.Fatalf("expected long cooldown claude weekly exhausted without displayFraction, got %+v", cwCool)
	}
	if c5Cool.HasHealthy || !c5Cool.LongTermExhausted || c5Cool.RemainingFraction != 0 || c5Cool.HasDisplayFraction || c5Cool.ResetTime != claude5hReset {
		t.Fatalf("expected long cooldown claude 5h exhausted without displayFraction, got %+v", c5Cool)
	}

	// 5b. 三启用账号均因 Weekly=0% 冷却且各自 5h=100% 时（且 SupportedModels 仅含 5.5 新版模型、不含 claude-opus-4-5），
	// 按家族查询 Weekly 保持 0%，5h 透出 DisplayFraction=1.0 且不误标 HasHealthy
	mgrWin := NewManager()
	mgrWin.Init(t.TempDir())
	mgrWin.SetActiveChannel("antigravity")
	mgrWin.SetPoolMode(true)
	cwResetLate := now.Add(76 * time.Hour).Format(time.RFC3339)
	cwResetEarly := now.Add(49 * time.Hour).Format(time.RFC3339)
	newModels := []string{"claude-opus-5-5-high", "claude-sonnet-5-5-high", "gemini-4-neon-high"}
	hasArgonFalse := false
	mgrWin.AddAccount(&Account{ID: "c1", Email: "c1@gmail.com", Provider: "antigravity", AccessToken: "ya29.c1", Enabled: true, SupportedModels: newModels, HasArgonBucket: &hasArgonFalse})
	mgrWin.AddAccount(&Account{ID: "c2", Email: "c2@gmail.com", Provider: "antigravity", AccessToken: "ya29.c2", Enabled: true, SupportedModels: newModels, HasArgonBucket: &hasArgonFalse})
	mgrWin.AddAccount(&Account{ID: "c3", Email: "c3@gmail.com", Provider: "antigravity", AccessToken: "ya29.c3", Enabled: true, SupportedModels: newModels, HasArgonBucket: &hasArgonFalse})
	mgrWin.UpdateAccountCooldownFromQuota("c1", []QuotaBucket{
		{Group: "Claude and GPT models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: cwResetLate},
		{Group: "Claude and GPT models", ModelID: "Five Hour Limit Remaining", RemainingFraction: 1.0, RemainPercent: 100},
	})
	mgrWin.UpdateAccountCooldownFromQuota("c2", []QuotaBucket{
		{Group: "Claude and GPT models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: cwResetEarly},
		{Group: "Claude and GPT models", ModelID: "Five Hour Limit Remaining", RemainingFraction: 1.0, RemainPercent: 100},
	})
	mgrWin.UpdateAccountCooldownFromQuota("c3", []QuotaBucket{
		{Group: "Claude and GPT models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: cwResetLate},
		{Group: "Claude and GPT models", ModelID: "Five Hour Limit Remaining", RemainingFraction: 1.0, RemainPercent: 100},
	})
	cwZero := mgrWin.GetPoolQuotaWindowStateByCategory("antigravity", "claude", QuotaWindowWeekly)
	c5Display := mgrWin.GetPoolQuotaWindowStateByCategory("antigravity", "claude", QuotaWindowFiveHour)
	cFam := mgrWin.GetPoolQuotaState("antigravity", "claude-opus-5-5-high")
	argonExcluded := mgrWin.GetPoolQuotaStateByCategory("antigravity", "argon")
	if cwZero.HasHealthy || !cwZero.LongTermExhausted || cwZero.RemainingFraction != 0 || cwZero.HasDisplayFraction || cwZero.ResetTime != cwResetEarly {
		t.Fatalf("unexpected weekly exhausted claude state: %+v (want reset=%s)", cwZero, cwResetEarly)
	}
	if c5Display.HasHealthy || !c5Display.LongTermExhausted || c5Display.RemainingFraction != 0 || !c5Display.HasDisplayFraction || math.Abs(c5Display.DisplayFraction-1.0) > 1e-6 {
		t.Fatalf("expected 5h displayFraction=1.0 with LongTermExhausted=true, got %+v", c5Display)
	}
	if cFam.HasHealthy || !cFam.LongTermExhausted || cFam.RemainingFraction != 0 {
		t.Fatalf("expected family gate kept exhausted, got %+v", cFam)
	}
	if argonExcluded.HasHealthy || !argonExcluded.LongTermExhausted {
		t.Fatalf("expected argon category to exclude HasArgonBucket=false accounts, got %+v", argonExcluded)
	}

	// 6. 账号仅存在族级快照而无窗口快照时，窗口查询回退至族级比例
	mgr.AddAccount(&Account{ID: "legacy", Email: "legacy@gmail.com", Provider: "antigravity", AccessToken: "ya29.legacy", Enabled: true})
	mgr.UpdateAccountCooldownFromQuota("legacy", []QuotaBucket{
		{Group: "Gemini 4 Argon", ModelID: "Custom Limit", RemainingFraction: 0.35, RemainPercent: 35},
	})
	argonFallback := mgr.GetPoolQuotaWindowState("antigravity", "gemini-4-argon-medium", QuotaWindowWeekly)
	if !argonFallback.HasHealthy || math.Abs(argonFallback.RemainingFraction-0.35) > 1e-6 {
		t.Fatalf("expected window lookup without window snapshot to fall back to family 0.35, got %+v", argonFallback)
	}
}
