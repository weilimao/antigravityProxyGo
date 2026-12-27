package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/pricing"
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/settings"
	"antigravity-proxy/internal/stats"
)

func buildRoutingTestConversation(cascadeID, textPadding string) []byte {
	var contents []map[string]interface{}
	for i := 0; i < 6; i++ {
		contents = append(contents,
			map[string]interface{}{
				"role":  "user",
				"parts": []map[string]interface{}{{"text": "User turn: " + textPadding}},
			},
			map[string]interface{}{
				"role":  "model",
				"parts": []map[string]interface{}{{"text": "Model turn: " + textPadding}},
			},
		)
	}
	payload := map[string]interface{}{
		"project":     "favorable-synapse-ttvcb",
		"requestId":   "agent/" + cascadeID + "/1700000000000/traj-" + cascadeID + "/1",
		"model":       "gemini-4-neon-high",
		"requestType": "agent",
		"request": map[string]interface{}{
			"labels": map[string]string{
				"cascade_id": cascadeID,
			},
			"sessionId": "-3750763034362895579",
			"contents":  contents,
		},
	}
	b, _ := json.Marshal(payload)
	return b
}

func newCompactRoutingHarness(t *testing.T, rt http.RoundTripper) (*ProxyHandler, *account.Manager, *session.Router, *settings.Manager, *stats.Tracker) {
	t.Helper()
	tempDir := t.TempDir()

	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:          "acc-1",
		Email:       "acc1@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.token-1",
		ProjectID:   "proj-real-1",
		Enabled:     true,
	})
	accMgr.AddAccount(&account.Account{
		ID:          "acc-2",
		Email:       "acc2@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.token-2",
		ProjectID:   "proj-real-2",
		Enabled:     true,
	})

	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)
	_ = cfgMgr.SetRetryEnabled(true)
	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 60,
		MinContextTokens:  1000,
		SummaryModel:      "gemini-3.5-flash-lite",
		KeepRecentTurns:   2,
	})

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)

	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)

	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)
	statsTracker := stats.NewTracker(pricingMgr)

	h := NewProxyHandler(
		accMgr,
		sessionRouter,
		statsTracker,
		stats.NewUsageTracker(pricingMgr),
		stats.NewRetryErrorLogger(),
		stats.NewPacketCapturer(nil, nil, func() bool { return false }),
		func(s string) { t.Log(s) },
		nil,
		nil,
		func(string, string) {},
		func(string) string { return "" },
		func() int { return 0 },
		func() int { return 0 },
		func() int64 { return 10 * 1024 * 1024 },
		func() int { return 10 },
		nil,
		nil,
	)
	h.SettingsMgr = cfgMgr
	h.SetActivityTracker(activityTracker)
	h.client = &http.Client{Transport: rt}
	return h, accMgr, sessionRouter, cfgMgr, statsTracker
}

type blockingReadCloser struct {
	ctx context.Context
}

func (b *blockingReadCloser) Read(_ []byte) (int, error) {
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (b *blockingReadCloser) Close() error { return nil }

func TestIdleCompact_ResolveTimeoutAndStatusCode(t *testing.T) {
	if got := resolveSummaryTimeout(100000); got != 60*time.Second {
		t.Fatalf("expected 60s for 100k context, got %v", got)
	}
	if got := resolveSummaryTimeout(199999); got != 60*time.Second {
		t.Fatalf("expected 60s for 199999 context, got %v", got)
	}
	if got := resolveSummaryTimeout(200000); got != 90*time.Second {
		t.Fatalf("expected 90s for 200k context, got %v", got)
	}
	if got := resolveSummaryTimeout(506182); got != 90*time.Second {
		t.Fatalf("expected 90s for 506k context, got %v", got)
	}

	if got := resolveSummaryLogStatusCode(http.StatusOK, nil); got != http.StatusOK {
		t.Fatalf("expected 200 when err is nil, got %d", got)
	}
	if got := resolveSummaryLogStatusCode(http.StatusOK, context.DeadlineExceeded); got != http.StatusGatewayTimeout {
		t.Fatalf("expected 504 for DeadlineExceeded, got %d", got)
	}
	if got := resolveSummaryLogStatusCode(http.StatusOK, context.Canceled); got != 499 {
		t.Fatalf("expected 499 for Canceled, got %d", got)
	}
	if got := resolveSummaryLogStatusCode(http.StatusOK, io.ErrUnexpectedEOF); got != http.StatusBadGateway {
		t.Fatalf("expected 502 for stream unexpected EOF, got %d", got)
	}
	if got := resolveSummaryLogStatusCode(0, io.EOF); got != http.StatusBadGateway {
		t.Fatalf("expected 502 for status 0 EOF, got %d", got)
	}
}

func TestIdleCompact_TimeoutOrCancelLeavesNoGhostBinding(t *testing.T) {
	cases := []struct {
		name           string
		makeContext    func() (context.Context, context.CancelFunc)
		wantStatusCode int
	}{
		{
			name: "timeout",
			makeContext: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 60*time.Millisecond)
			},
			wantStatusCode: http.StatusGatewayTimeout,
		},
		{
			name: "cancel",
			makeContext: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				go func() {
					time.Sleep(40 * time.Millisecond)
					cancel()
				}()
				return ctx, cancel
			},
			wantStatusCode: 499,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				// 模拟上游已返回 HTTP 200 流头，但读流期间超时/客户端取消
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       &blockingReadCloser{ctx: req.Context()},
				}, nil
			})
			h, _, router, _, tracker := newCompactRoutingHarness(t, rt)

			cascadeID := "705ca363-2abb-4082-a75e-04cfc2aed03c"
			rawBody := buildRoutingTestConversation(cascadeID, strings.Repeat("context ", 120))
			ctx, cancel := tc.makeContext()
			defer cancel()

			req := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(rawBody)).WithContext(ctx)
			req.RemoteAddr = "127.0.0.1:1234"
			req.Header.Set("Authorization", "Bearer ya29.client-token")
			req.Header.Set("User-Agent", "antigravity/hub/2.43.1 (aidev_client; os_type=windows; arch=amd64; cl=1051944599)")
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			h.ServeHTTP(rec, req)

			sessKey := "acc:ag:705ca363"
			if router.HasBinding(sessKey) {
				t.Fatalf("expected no ghost session binding after summary %s, but bound to %q", tc.name, router.GetBoundAccountID(sessKey))
			}

			payloadData := tracker.GetPayload(nil)
			liteLogs, _ := payloadData["requests"].([]stats.RequestLogLite)
			var foundCompact *stats.RequestLogLite
			for i := range liteLogs {
				if liteLogs[i].IsCompact {
					foundCompact = &liteLogs[i]
					break
				}
			}
			if foundCompact == nil {
				t.Fatalf("expected compact request log recorded")
			}
			if foundCompact.StatusCode != tc.wantStatusCode {
				t.Fatalf("expected compact log status %d on %s, got %d", tc.wantStatusCode, tc.name, foundCompact.StatusCode)
			}
		})
	}
}

func TestIdleCompact_SuccessAlignsMainAccountAndDistributesNextSession(t *testing.T) {
	var mu sync.Mutex
	var summaryAuth, mainAuthA, mainAuthB string

	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var parsed struct {
			RequestType string `json:"requestType"`
			RequestID   string `json:"requestId"`
		}
		_ = json.Unmarshal(b, &parsed)
		auth := req.Header.Get("Authorization")
		mu.Lock()
		switch {
		case parsed.RequestType == "checkpoint":
			summaryAuth = auth
		case strings.Contains(parsed.RequestID, "aaaa1111"):
			mainAuthA = auth
		case strings.Contains(parsed.RequestID, "bbbb2222"):
			mainAuthB = auth
		}
		mu.Unlock()

		if parsed.RequestType == "checkpoint" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"parts":[{"text":"1. **Task Overview**\nsummary ok"}]}}]}}` + "\n\n")),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"main ok"}]}}]}}` + "\n\n")),
		}, nil
	})
	h, _, router, _, _ := newCompactRoutingHarness(t, rt)

	// 会话 A：空会话起手触发压缩成功，摘要与主请求必须严格同号并落绑定
	bodyA := buildRoutingTestConversation("aaaa1111-2222-3333-4444-555555555555", strings.Repeat("alpha ", 120))
	reqA := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(bodyA))
	reqA.RemoteAddr = "127.0.0.1:1234"
	reqA.Header.Set("Authorization", "Bearer ya29.client-token")
	reqA.Header.Set("User-Agent", "antigravity/hub/2.43.1 (aidev_client; os_type=windows; arch=amd64; cl=1051944599)")
	reqA.Header.Set("Content-Type", "application/json")
	recA := httptest.NewRecorder()
	h.ServeHTTP(recA, reqA)

	if recA.Code != http.StatusOK {
		t.Fatalf("expected session A 200, got %d", recA.Code)
	}
	if summaryAuth == "" || mainAuthA == "" || summaryAuth != mainAuthA {
		t.Fatalf("expected summary and main request aligned on same account, summary=%q main=%q", summaryAuth, mainAuthA)
	}
	if !router.HasBinding("acc:ag:aaaa1111") {
		t.Fatalf("expected session A bound after successful compact + main routing")
	}

	// 会话 B：短对话（不触发压缩），必须分配到另一个空闲账号
	shortPayload := map[string]interface{}{
		"project":     "favorable-synapse-ttvcb",
		"requestId":   "agent/bbbb2222-2222-3333-4444-555555555555/1700000000000/traj-bbbb2222/1",
		"model":       "gemini-4-neon-high",
		"requestType": "agent",
		"request": map[string]interface{}{
			"labels":   map[string]string{"cascade_id": "bbbb2222-2222-3333-4444-555555555555"},
			"contents": []map[string]interface{}{{"role": "user", "parts": []map[string]string{{"text": "hi"}}}},
		},
	}
	bodyB, _ := json.Marshal(shortPayload)
	reqB := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(bodyB))
	reqB.RemoteAddr = "127.0.0.1:1234"
	reqB.Header.Set("Authorization", "Bearer ya29.client-token")
	reqB.Header.Set("User-Agent", "antigravity/hub/2.43.1 (aidev_client; os_type=windows; arch=amd64; cl=1051944599)")
	reqB.Header.Set("Content-Type", "application/json")
	recB := httptest.NewRecorder()
	h.ServeHTTP(recB, reqB)

	if recB.Code != http.StatusOK {
		t.Fatalf("expected session B 200, got %d", recB.Code)
	}
	if mainAuthB == "" || mainAuthB == mainAuthA {
		t.Fatalf("expected session B distributed to idle account != %q, got %q", mainAuthA, mainAuthB)
	}
}

func TestIdleCompact_Summary429UnbindsStaleAccountAndSwitches(t *testing.T) {
	var mainAuth string
	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var parsed struct {
			RequestType string `json:"requestType"`
		}
		_ = json.Unmarshal(b, &parsed)
		auth := req.Header.Get("Authorization")
		if parsed.RequestType == "checkpoint" && auth == "Bearer ya29.token-1" {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"status":"RESOURCE_EXHAUSTED","message":"Rate limit exceeded"}}`)),
			}, nil
		}
		mainAuth = auth
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"switched ok"}]}}]}}` + "\n\n")),
		}, nil
	})
	h, accMgr, router, _, _ := newCompactRoutingHarness(t, rt)

	sessKey := "acc:ag:cccc3333"
	acc1 := accMgr.GetAccountByID("acc-1")
	_ = router.GetOrAssignAccount(sessKey, []*account.Account{acc1}, nil)
	if got := router.GetBoundAccountID(sessKey); got != "acc-1" {
		t.Fatalf("precondition failed: expected bound to acc-1, got %q", got)
	}

	rawBody := buildRoutingTestConversation("cccc3333-2222-3333-4444-555555555555", strings.Repeat("gamma ", 120))
	req := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(rawBody))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "antigravity/hub/2.43.1 (aidev_client; os_type=windows; arch=amd64; cl=1051944599)")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after switching to acc-2, got %d", rec.Code)
	}
	if mainAuth != "Bearer ya29.token-2" {
		t.Fatalf("expected main request switched to acc-2, got %q", mainAuth)
	}
	if got := router.GetBoundAccountID(sessKey); got != "acc-2" {
		t.Fatalf("expected stale acc-1 binding replaced by acc-2, got %q", got)
	}
}
