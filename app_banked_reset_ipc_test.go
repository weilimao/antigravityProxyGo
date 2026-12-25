package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
	"antigravity-proxy/internal/quota"
)

func TestClaimBankedQuotaResetIPC_ValidationAndSelectiveCooldownClear(t *testing.T) {
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"cloudaicompanionProject": "proj-ipc-001",
				"paidTier":                map[string]interface{}{"id": "g1-pro-tier", "name": "Pro"},
			})
		case "/v1internal:claimBankedQuotaReset":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"quotaSummary": map[string]interface{}{
					"groups": []map[string]interface{}{
						{
							"displayName": "Gemini Models",
							"buckets": []map[string]interface{}{
								{
									"bucketId":          "gemini-weekly",
									"displayName":       "Weekly Limit Remaining",
									"remainingFraction": 1.0,
									"resetTime":         time.Now().Add(7 * 24 * time.Hour).Format(time.RFC3339),
								},
								{
									"bucketId":          "gemini-5h",
									"displayName":       "Five Hour Limit Remaining",
									"remainingFraction": 1.0,
									"resetTime":         time.Now().Add(5 * time.Hour).Format(time.RFC3339),
								},
							},
						},
						{
							"displayName": "Claude and GPT models",
							"buckets": []map[string]interface{}{
								{
									"bucketId":          "claude-weekly",
									"displayName":       "Weekly Limit Remaining",
									"remainingFraction": 0.0,
									"resetTime":         time.Now().Add(24 * time.Hour).Format(time.RFC3339),
								},
							},
						},
					},
					"bankedResets": []map[string]interface{}{},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockUpstream.Close)

	tmpDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tmpDir)
	quotaSvc := quota.NewQuotaService()
	quotaSvc.Init(tmpDir)
	quotaSvc.SetUpstreamBaseOverrideForTest(mockUpstream.URL)

	futureMs := time.Now().Add(2 * time.Hour).UnixMilli()
	agAcc := &account.Account{
		ID:          "acc-ag-ipc-01",
		Email:       "ag-user@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.ipc-token",
		Enabled:     true,
		Cooldowns: map[string]int64{
			"gemini": futureMs,
			"claude": futureMs,
		},
		CooldownUntil: futureMs,
	}
	nvAcc := &account.Account{
		ID:          "acc-nv-ipc-01",
		Email:       "nv-user@example.com",
		Provider:    "nvidia",
		AccessToken: "nvapi-test",
		Enabled:     true,
	}
	t.Cleanup(func() {
		netutil.CloseAccountTransport(agAcc.ID)
	})

	if added := accMgr.ImportAccountsList([]*account.Account{agAcc, nvAcc}); added != 2 {
		t.Fatalf("expected 2 accounts imported, got %d", added)
	}
	// 显式写入双族冷却态，验证后续仅清除被重置恢复的 gemini 族，保留 claude 族冷却
	accMgr.SetAccountCooldown(agAcc.ID, futureMs, "gemini-3-pro")
	accMgr.SetAccountCooldown(agAcc.ID, futureMs, "claude-sonnet-4-6")

	app := NewApp()
	app.accountMgr = accMgr
	app.quotaSvc = quotaSvc

	// 1. 缺参校验
	rawMissing, handled, err := app.handleBankedResetIPC("quota:claim-banked-reset", []interface{}{map[string]interface{}{"accountId": agAcc.ID}})
	if err != nil || !handled {
		t.Fatalf("expected handled response, got handled=%v err=%v", handled, err)
	}
	var missingResp map[string]interface{}
	_ = json.Unmarshal([]byte(rawMissing), &missingResp)
	if missingResp["success"] != false {
		t.Fatalf("expected failure when resetId missing, got %+v", missingResp)
	}

	// 2. 非 Antigravity 账号被严格拒绝
	rawWrongProv, handled, err := app.handleBankedResetIPC("quota:claim-banked-reset", []interface{}{map[string]interface{}{
		"accountId": nvAcc.ID,
		"resetId":   "holiday-2026",
	}})
	if err != nil || !handled {
		t.Fatalf("expected handled response, got handled=%v err=%v", handled, err)
	}
	var wrongProvResp map[string]interface{}
	_ = json.Unmarshal([]byte(rawWrongProv), &wrongProvResp)
	if wrongProvResp["success"] != false {
		t.Fatalf("expected non-antigravity account rejected, got %+v", wrongProvResp)
	}

	// 3. 合法 Antigravity 账号经 IPCInvoke 路由成功兑换，并精准仅解除 gemini 冷却、保留 claude 冷却
	argsBytes, _ := json.Marshal([]interface{}{map[string]interface{}{
		"accountId": agAcc.ID,
		"resetId":   "holiday-2026",
		"requestId": "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee",
	}})
	rawOK, err := app.IPCInvoke("quota:claim-banked-reset", string(argsBytes))
	if err != nil {
		t.Fatalf("IPCInvoke failed: %v", err)
	}
	var okResp struct {
		Success      bool                       `json:"success"`
		Buckets      []account.QuotaBucket      `json:"buckets"`
		BankedResets []account.BankedQuotaReset `json:"bankedResets"`
		Tier         string                     `json:"tier"`
	}
	if err := json.Unmarshal([]byte(rawOK), &okResp); err != nil {
		t.Fatalf("unmarshal response failed: %v", err)
	}
	if !okResp.Success || okResp.Tier != "Pro" || len(okResp.Buckets) != 3 {
		t.Fatalf("unexpected success payload: %+v", okResp)
	}

	updatedAcc := accMgr.GetAccountByID(agAcc.ID)
	if updatedAcc == nil {
		t.Fatalf("updated account missing")
	}
	if _, stillGeminiCooling := updatedAcc.Cooldowns["gemini"]; stillGeminiCooling {
		t.Fatalf("expected gemini cooldown cleared after reset, still present: %+v", updatedAcc.Cooldowns)
	}
	if claudeUntil, stillClaudeCooling := updatedAcc.Cooldowns["claude"]; !stillClaudeCooling || claudeUntil <= 0 {
		t.Fatalf("expected claude cooldown preserved when claude bucket remains 0%%, got: %+v", updatedAcc.Cooldowns)
	}
}

func TestCountTotalBankedResets(t *testing.T) {
	if got := countTotalBankedResets(nil); got != 0 {
		t.Fatalf("expected 0 for nil slice, got %d", got)
	}
	if got := countTotalBankedResets([]account.BankedQuotaReset{}); got != 0 {
		t.Fatalf("expected 0 for empty slice, got %d", got)
	}
	got := countTotalBankedResets([]account.BankedQuotaReset{
		{ResetID: "valid-1", RemainingCount: 2},
		{ResetID: "", RemainingCount: 5},
		{ResetID: "zero-item", RemainingCount: 0},
		{ResetID: "neg-item", RemainingCount: -3},
		{ResetID: "valid-2", RemainingCount: 1},
	})
	if got != 3 {
		t.Fatalf("expected total 3, got %d", got)
	}
}

func TestQuotaFetchLogIncludesBankedResets(t *testing.T) {
	var callCount int32
	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"cloudaicompanionProject": "proj-fetch-log-001",
				"paidTier":                map[string]interface{}{"id": "g1-pro-tier", "name": "Pro"},
			})
		case "/v1internal:retrieveUserQuotaSummary":
			n := atomic.AddInt32(&callCount, 1)
			resp := map[string]interface{}{
				"groups": []map[string]interface{}{
					{
						"displayName": "Gemini Models",
						"buckets": []map[string]interface{}{
							{
								"bucketId":          "gemini-weekly",
								"displayName":       "Weekly Limit Remaining",
								"remainingFraction": 0.85,
								"resetTime":         time.Now().Add(48 * time.Hour).Format(time.RFC3339),
							},
						},
					},
				},
			}
			if n >= 2 {
				resp["bankedResets"] = []map[string]interface{}{
					{
						"resetId":        "holiday-2026",
						"displayLabel":   "Holiday Reset",
						"claimable":      true,
						"remainingCount": 2,
						"bucketIds":      []string{"gemini-weekly"},
					},
				}
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockUpstream.Close)

	tmpDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tmpDir)
	quotaSvc := quota.NewQuotaService()
	quotaSvc.Init(tmpDir)
	quotaSvc.SetUpstreamBaseOverrideForTest(mockUpstream.URL)
	accMgr.FetchQuota = func(acc *account.Account) (*account.QuotaResult, error) {
		return quotaSvc.FetchQuota(acc, nil, accMgr.UpdateAccessToken)
	}

	agAcc := &account.Account{
		ID:          "acc-ag-log-01",
		Email:       "ag-log@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.fetch-log-token",
		Enabled:     true,
	}
	t.Cleanup(func() {
		netutil.CloseAccountTransport(agAcc.ID)
	})
	if added := accMgr.ImportAccountsList([]*account.Account{agAcc}); added != 1 {
		t.Fatalf("expected 1 account imported, got %d", added)
	}

	app := NewApp()
	app.accountMgr = accMgr
	app.quotaSvc = quotaSvc

	// 1. 首次刷新：官方未下发 bankedResets -> 日志应含「储备重置: 0 次」
	raw1, handled, err := app.handleAccountsInvokeIPC("quota:fetch", []interface{}{agAcc.ID})
	if err != nil || !handled {
		t.Fatalf("first quota:fetch failed: handled=%v err=%v", handled, err)
	}
	var res1 account.QuotaResult
	if err := json.Unmarshal([]byte(raw1), &res1); err != nil {
		t.Fatalf("unmarshal first quota:fetch failed: %v", err)
	}
	if len(res1.Buckets) != 1 || len(res1.BankedResets) != 0 {
		t.Fatalf("unexpected first quota:fetch payload: buckets=%d banked=%d", len(res1.Buckets), len(res1.BankedResets))
	}

	// 2. 第二次刷新：官方下发 2 次储备重置 -> 日志应含「储备重置: 2 次」
	raw2, handled, err := app.handleAccountsInvokeIPC("quota:fetch", []interface{}{agAcc.ID})
	if err != nil || !handled {
		t.Fatalf("second quota:fetch failed: handled=%v err=%v", handled, err)
	}
	var res2 account.QuotaResult
	if err := json.Unmarshal([]byte(raw2), &res2); err != nil {
		t.Fatalf("unmarshal second quota:fetch failed: %v", err)
	}
	if countTotalBankedResets(res2.BankedResets) != 2 {
		t.Fatalf("expected 2 banked resets in second response, got %+v", res2.BankedResets)
	}

	app.logBufferMu.Lock()
	logsJoined := strings.Join(app.logBuffer, "\n")
	app.logBufferMu.Unlock()

	if !strings.Contains(logsJoined, "储备重置: 0 次") {
		t.Fatalf("expected log to contain '储备重置: 0 次', logs:\n%s", logsJoined)
	}
	if !strings.Contains(logsJoined, "储备重置: 2 次") {
		t.Fatalf("expected log to contain '储备重置: 2 次', logs:\n%s", logsJoined)
	}
}
