package quota

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
)

func TestQuotaAntigravity_LoadCacheSkipsDuplicateLoadCodeAssist(t *testing.T) {
	var loadHits atomic.Int32
	var summaryHits atomic.Int32

	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			loadHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"cloudaicompanionProject": "proj-acc-cached",
				"paidTier": map[string]interface{}{
					"id":   "g1-pro-tier",
					"name": "Google One AI Pro",
				},
			})
		case "/v1internal:retrieveUserQuotaSummary":
			summaryHits.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"groups": []map[string]interface{}{
					{
						"displayName": "Gemini Models",
						"buckets": []map[string]interface{}{
							{
								"bucketId":          "gemini-weekly",
								"displayName":       "Weekly Limit Remaining",
								"remainingFraction": 0.9,
								"resetTime":         "2026-11-25T00:00:00Z",
							},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockUpstream.Close)

	const accID = "test-quota-cache-acc"
	t.Cleanup(func() {
		netutil.CloseAccountTransport(accID)
	})

	q := NewQuotaService()
	q.Init(t.TempDir())
	q.upstreamBaseOverride = mockUpstream.URL

	acc := &account.Account{
		ID:          accID,
		Email:       "cached@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.valid",
	}

	// 第 1 次刷新：尚未缓存，应走 loadCodeAssist + retrieveUserQuotaSummary
	res1, err := q.FetchQuota(acc, nil, nil)
	if err != nil {
		t.Fatalf("first FetchQuota failed: %v", err)
	}
	if res1.Tier != "Pro" || len(res1.Buckets) != 1 || res1.Buckets[0].RemainPercent != 90 {
		t.Fatalf("unexpected first quota result: %+v", res1)
	}
	if loadHits.Load() != 1 || summaryHits.Load() != 1 {
		t.Fatalf("expected (load=1, summary=1), got (%d, %d)", loadHits.Load(), summaryHits.Load())
	}

	// 模拟 AccountManager 回写 Tier（真实业务会在第一次 FetchQuota 后更新 acc.Tier）
	acc.Tier = res1.Tier

	// 第 2 次刷新：TTL 有效期内应跳过多余 loadCodeAssist，仅请求 retrieveUserQuotaSummary
	res2, err := q.FetchQuota(acc, nil, nil)
	if err != nil {
		t.Fatalf("second FetchQuota failed: %v", err)
	}
	if res2.Tier != "Pro" || len(res2.Buckets) != 1 {
		t.Fatalf("unexpected second quota result: %+v", res2)
	}
	if loadHits.Load() != 1 || summaryHits.Load() != 2 {
		t.Fatalf("expected cached loadCodeAssist skip (load=1, summary=2), got (%d, %d)", loadHits.Load(), summaryHits.Load())
	}
}

func TestQuotaAntigravity_LoadCacheInvalidatesOnSummaryError(t *testing.T) {
	var loadHits atomic.Int32
	var summaryHits atomic.Int32

	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			hit := loadHits.Add(1)
			// 模拟 token 在第 2 次刷新周期时同样已过期，触发 loadCodeAssist 401 -> refreshFn 重试
			if hit >= 2 && r.Header.Get("Authorization") != "Bearer ya29.fresh-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"error": map[string]interface{}{
						"code":    401,
						"status":  "UNAUTHENTICATED",
						"message": "token expired",
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"cloudaicompanionProject": "proj-refreshed",
				"paidTier": map[string]interface{}{
					"id":   "g1-ultra-tier",
					"name": "Ultra",
				},
			})
		case "/v1internal:retrieveUserQuotaSummary":
			hit := summaryHits.Add(1)
			// 第 2 次命中缓存且仍带旧 token/project 时模拟 401/失效报错，触发缓存失效重走 loadCodeAssist+refresh
			if hit == 2 && r.Header.Get("Authorization") != "Bearer ya29.fresh-token" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"error": map[string]interface{}{
						"code":    401,
						"status":  "UNAUTHENTICATED",
						"message": "token expired",
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"groups": []map[string]interface{}{
					{
						"displayName": "Gemini Models",
						"buckets": []map[string]interface{}{
							{
								"bucketId":          "gemini-weekly",
								"displayName":       "Weekly Limit Remaining",
								"remainingFraction": 1.0,
							},
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockUpstream.Close)

	const accID = "test-quota-invalidate-acc"
	t.Cleanup(func() {
		netutil.CloseAccountTransport(accID)
	})

	q := NewQuotaService()
	q.Init(t.TempDir())
	q.upstreamBaseOverride = mockUpstream.URL

	acc := &account.Account{
		ID:           accID,
		Email:        "invalidate@example.com",
		Provider:     "antigravity",
		AccessToken:  "ya29.initial",
		RefreshToken: "1//rt",
	}

	res1, err := q.FetchQuota(acc, nil, nil)
	if err != nil {
		t.Fatalf("first FetchQuota failed: %v", err)
	}
	acc.Tier = res1.Tier

	var refreshed atomic.Int32
	refreshFn := func(a *account.Account) (string, error) {
		refreshed.Add(1)
		return "ya29.fresh-token", nil
	}

	// 第 2 次走缓存先直打 retrieveUserQuotaSummary -> 返回 401 -> 自动失效缓存 -> 重走 loadCodeAssist(含 401 刷新) -> 重试 summary 成功
	res2, err := q.FetchQuota(acc, refreshFn, func(id, tok string) {
		acc.AccessToken = tok
	})
	if err != nil {
		t.Fatalf("second FetchQuota self-heal failed: %v", err)
	}
	if res2.Tier != "Ultra" || len(res2.Buckets) != 1 || res2.Buckets[0].RemainPercent != 100 {
		t.Fatalf("unexpected healed quota result: %+v", res2)
	}
	if refreshed.Load() != 1 || loadHits.Load() != 3 {
		// loadHits: 1(首次) + 1(失效后用旧token失败) + 1(refreshCallback换新token重试) = 3
		t.Fatalf("expected refreshed=1 loadHits=3, got refreshed=%d loadHits=%d", refreshed.Load(), loadHits.Load())
	}
}
