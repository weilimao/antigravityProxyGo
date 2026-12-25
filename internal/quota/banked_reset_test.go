package quota

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
)

func TestParseBankedResets_EnumAndSorting(t *testing.T) {
	raw := []byte(`{
		"groups": [
			{
				"displayName": "Gemini Models",
				"buckets": [
					{
						"bucketId": "gemini-weekly",
						"displayName": "Weekly Limit Remaining",
						"remainingFraction": 0.15,
						"resetTime": "2026-12-30T00:00:00Z"
					}
				]
			}
		],
		"bankedResets": [
			{
				"resetId": "reset-zero",
				"displayLabel": "Empty",
				"remainingCount": 0,
				"claimable": false
			},
			{
				"resetId": "reset-no-expiry",
				"displayLabel": "No Expiry",
				"remainingCount": "2",
				"claimable": false,
				"ineligibleReason": 2,
				"bucketIds": ["gemini-weekly"]
			},
			{
				"resetId": "reset-later",
				"displayLabel": "Later Gift",
				"expireTime": "2027-01-10T00:00:00Z",
				"remainingCount": 1,
				"claimable": false,
				"ineligibleReason": "QUOTA_SUMMARY_BANKED_RESET_INELIGIBLE_REASON_USAGE_BELOW_THRESHOLD",
				"bucketIds": ["gemini-weekly"]
			},
			{
				"resetId": "reset-sooner",
				"displayLabel": "Holiday Gift",
				"expireTime": "2026-12-27T00:00:00Z",
				"remainingCount": 1,
				"claimable": true,
				"ineligibleReason": "QUOTA_SUMMARY_BANKED_RESET_INELIGIBLE_REASON_UNSPECIFIED",
				"bucketIds": ["gemini-weekly", "gemini-5h"]
			}
		]
	}`)

	buckets := ParseUserQuotaSummary(raw)
	if len(buckets) != 1 || buckets[0].BucketID != "gemini-weekly" || buckets[0].ModelID != "Weekly Limit Remaining" {
		t.Fatalf("expected bucketId preserved, got: %+v", buckets)
	}

	resets := ParseBankedResets(raw)
	if len(resets) != 3 {
		t.Fatalf("expected 3 active banked resets (filtered count=0), got %d: %+v", len(resets), resets)
	}

	// 验证排序：最快过期优先，无过期时间置后
	if resets[0].ResetID != "reset-sooner" || !resets[0].Claimable || resets[0].IneligibleReason != "" || len(resets[0].BucketIDs) != 2 {
		t.Fatalf("unexpected resets[0]: %+v", resets[0])
	}
	if resets[1].ResetID != "reset-later" || resets[1].IneligibleReason != BankedResetIneligibleUsageBelowThreshold {
		t.Fatalf("unexpected resets[1]: %+v", resets[1])
	}
	if resets[2].ResetID != "reset-no-expiry" || resets[2].RemainingCount != 2 || resets[2].IneligibleReason != BankedResetIneligiblePlanManagerOnly {
		t.Fatalf("unexpected resets[2]: %+v", resets[2])
	}
}

func TestClaimBankedQuotaReset_SuccessAndIdempotentRetry(t *testing.T) {
	var claimHits atomic.Int32
	var mu sync.Mutex
	var capturedReqIDs []string
	var capturedProjects []string
	var capturedUAs []string

	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1internal:loadCodeAssist":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"cloudaicompanionProject": "proj-user-001",
				"paidTier": map[string]interface{}{
					"id":   "g1-pro-tier",
					"name": "Google One AI Pro",
				},
			})
		case "/v1internal:claimBankedQuotaReset":
			hit := claimHits.Add(1)
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			capturedReqIDs = append(capturedReqIDs, body["requestId"])
			capturedProjects = append(capturedProjects, body["project"])
			capturedUAs = append(capturedUAs, r.Header.Get("User-Agent"))
			mu.Unlock()

			if body["resetId"] != "holiday-2026" {
				t.Errorf("unexpected resetId %q", body["resetId"])
			}
			// 第一次模拟 401 Token 过期，强制验证刷新 Token 后携带完全相同的 requestId 幂等重试
			if hit == 1 && r.Header.Get("Authorization") != "Bearer ya29.fresh-token" {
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
				"quotaSummary": map[string]interface{}{
					"groups": []map[string]interface{}{
						{
							"displayName": "Gemini Models",
							"buckets": []map[string]interface{}{
								{
									"bucketId":          "gemini-weekly",
									"displayName":       "Weekly Limit Remaining",
									"remainingFraction": 1.0,
									"resetTime":         "2027-01-01T00:00:00Z",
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
									"resetTime":         "2026-12-28T00:00:00Z",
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

	const accID = "test-banked-reset-idempotent-acc"
	t.Cleanup(func() {
		netutil.CloseAccountTransport(accID)
	})

	q := NewQuotaService()
	q.Init(t.TempDir())
	q.upstreamBaseOverride = mockUpstream.URL
	q.SetAntigravityVersionProviders(
		func() string { return "antigravity/hub/2.43.1 (aidev_client; os_type=windows; arch=amd64)" },
		func() string { return "2.43.1" },
	)

	acc := &account.Account{
		ID:           accID,
		Email:        "reset-test@example.com",
		Provider:     "antigravity",
		AccessToken:  "ya29.stale-token",
		RefreshToken: "1//valid-refresh",
	}

	var refreshedToken string
	res, err := q.ClaimBankedQuotaReset(
		acc,
		"holiday-2026",
		"11111111-2222-4333-8444-555555555555",
		func(a *account.Account) (string, error) {
			return "ya29.fresh-token", nil
		},
		func(id, tok string) {
			refreshedToken = tok
			acc.SetAccessToken(tok)
		},
	)
	if err != nil {
		t.Fatalf("ClaimBankedQuotaReset failed: %v", err)
	}
	if claimHits.Load() != 2 {
		t.Fatalf("expected 2 claim attempts (401 + idempotent retry), got %d", claimHits.Load())
	}
	if refreshedToken != "ya29.fresh-token" {
		t.Fatalf("expected updateTokenCallback to receive refreshed token, got %q", refreshedToken)
	}
	if len(capturedReqIDs) != 2 || capturedReqIDs[0] != capturedReqIDs[1] || capturedReqIDs[0] != "11111111-2222-4333-8444-555555555555" {
		t.Fatalf("expected identical idempotent requestId across retry, got %v", capturedReqIDs)
	}
	if capturedProjects[0] != "proj-user-001" || capturedProjects[1] != "proj-user-001" {
		t.Fatalf("expected account-specific projectId, got %v", capturedProjects)
	}
	if !strings.Contains(capturedUAs[0], "antigravity/hub/2.43.1") {
		t.Fatalf("expected dynamic hub UA, got %q", capturedUAs[0])
	}
	if len(res.Buckets) != 2 || res.Buckets[0].RemainPercent != 100 || res.Buckets[0].BucketID != "gemini-weekly" {
		t.Fatalf("unexpected buckets after claim: %+v", res.Buckets)
	}
	if len(res.BankedResets) != 0 {
		t.Fatalf("expected empty remaining bankedResets, got %+v", res.BankedResets)
	}
}

func TestClaimBankedQuotaReset_ValidationRequiredAndFallback(t *testing.T) {
	t.Run("validation_required_error", func(t *testing.T) {
		mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1internal:loadCodeAssist":
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"cloudaicompanionProject": "proj-val-001",
					"paidTier":                map[string]interface{}{"id": "pro"},
				})
			case "/v1internal:claimBankedQuotaReset":
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"error": map[string]interface{}{
						"code":    403,
						"status":  "PERMISSION_DENIED",
						"message": "Verify your account to continue.",
						"details": []map[string]interface{}{
							{
								"metadata": map[string]string{
									"validation_url": "https://accounts.google.com/signin/continue?sarp=1&test=1",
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

		const accID = "test-banked-reset-validation-acc"
		t.Cleanup(func() { netutil.CloseAccountTransport(accID) })

		q := NewQuotaService()
		q.Init(t.TempDir())
		q.upstreamBaseOverride = mockUpstream.URL

		acc := &account.Account{
			ID:          accID,
			Email:       "verify@example.com",
			Provider:    "antigravity",
			AccessToken: "ya29.token",
		}
		_, err := q.ClaimBankedQuotaReset(acc, "holiday-2026", "", nil, nil)
		var vErr *account.AccountValidationError
		if !errors.As(err, &vErr) || vErr.ValidationURL != "https://accounts.google.com/signin/continue?sarp=1&test=1" {
			t.Fatalf("expected AccountValidationError with validation URL, got %v", err)
		}
	})

	t.Run("empty_summary_falls_back_to_fetch_quota", func(t *testing.T) {
		var summaryHits atomic.Int32
		mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1internal:loadCodeAssist":
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"cloudaicompanionProject": "proj-fb-001",
					"paidTier":                map[string]interface{}{"id": "pro"},
				})
			case "/v1internal:claimBankedQuotaReset":
				var body map[string]string
				_ = json.NewDecoder(r.Body).Decode(&body)
				// 未传 requestId 时应自动生成合法 UUIDv4
				if len(body["requestId"]) != 36 || strings.Count(body["requestId"], "-") != 4 {
					t.Errorf("expected auto-generated UUIDv4 requestId, got %q", body["requestId"])
				}
				_ = json.NewEncoder(w).Encode(map[string]interface{}{})
			case "/v1internal:retrieveUserQuotaSummary":
				summaryHits.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"groups": []map[string]interface{}{
						{
							"displayName": "Gemini Models",
							"buckets": []map[string]interface{}{
								{
									"bucketId":          "gemini-5h",
									"displayName":       "Five Hour Limit Remaining",
									"remainingFraction": 1.0,
								},
							},
						},
					},
					"bankedResets": []map[string]interface{}{
						{
							"resetId":        "next-voucher",
							"displayLabel":   "Second Gift",
							"remainingCount": 1,
							"claimable":      false,
							"ineligibleReason": "USAGE_BELOW_THRESHOLD",
						},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(mockUpstream.Close)

		const accID = "test-banked-reset-fallback-acc"
		t.Cleanup(func() { netutil.CloseAccountTransport(accID) })

		q := NewQuotaService()
		q.Init(t.TempDir())
		q.upstreamBaseOverride = mockUpstream.URL

		acc := &account.Account{
			ID:          accID,
			Email:       "fallback@example.com",
			Provider:    "antigravity",
			AccessToken: "ya29.token",
		}
		res, err := q.ClaimBankedQuotaReset(acc, "holiday-2026", "", nil, nil)
		if err != nil {
			t.Fatalf("ClaimBankedQuotaReset fallback failed: %v", err)
		}
		if summaryHits.Load() != 1 {
			t.Fatalf("expected FetchQuota fallback to hit retrieveUserQuotaSummary once, got %d", summaryHits.Load())
		}
		if len(res.Buckets) != 1 || res.Buckets[0].RemainPercent != 100 {
			t.Fatalf("unexpected fallback buckets: %+v", res.Buckets)
		}
		if len(res.BankedResets) != 1 || res.BankedResets[0].ResetID != "next-voucher" || res.BankedResets[0].IneligibleReason != BankedResetIneligibleUsageBelowThreshold {
			t.Fatalf("unexpected fallback bankedResets: %+v", res.BankedResets)
		}
	})
}
