package proxy

import (
	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
	"antigravity-proxy/internal/pricing"
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/settings"
	"antigravity-proxy/internal/stats"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func gzipTestBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatalf("gzip write failed: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close failed: %v", err)
	}
	return buf.Bytes()
}

func newTestProxyHandler(t *testing.T, rt http.RoundTripper) (*ProxyHandler, *account.Manager, *session.Router) {
	t.Helper()
	tempDir := t.TempDir()

	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)

	settingsMgr := settings.NewManager()
	settingsMgr.Init(tempDir)

	pricingMgr := pricing.NewManager()
	statsTracker := stats.NewTracker(pricingMgr)
	usageTracker := stats.NewUsageTracker(pricingMgr)
	errLogger := stats.NewRetryErrorLogger()
	packetCap := stats.NewPacketCapturer(nil, nil, func() bool { return false })

	h := NewProxyHandler(
		accMgr,
		sessionRouter,
		statsTracker,
		usageTracker,
		errLogger,
		packetCap,
		func(s string) { t.Log(s) },
		nil,
		nil,
		nil,
		nil,
		func() int { return 3 },
		func() int { return 0 },
		func() int64 { return 10 * 1024 * 1024 },
		func() int { return 30 },
		nil,
		nil,
	)
	h.SettingsMgr = settingsMgr
	h.client.Transport = rt
	t.Cleanup(func() {
		netutil.ResetAllAccountTransports()
	})
	return h, accMgr, sessionRouter
}

func TestClassify403_TosViolationAndValidationRequired(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantSent string
		wantURL  string
	}{
		{
			name:     "TOS_VIOLATION_CONTACT_SUPPORT",
			body:     `{"error":{"code":403,"message":"Access denied","details":[{"reason":"TOS_VIOLATION_CONTACT_SUPPORT"}]}}`,
			wantSent: errTosViolationSentinel,
		},
		{
			name:     "WORKSPACE_TOS_VIOLATION_CONTACT_SUPPORT",
			body:     `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"WORKSPACE_TOS_VIOLATION_CONTACT_SUPPORT"}}`,
			wantSent: errTosViolationSentinel,
		},
		{
			name:     "VALIDATION_REQUIRED_WITH_URL",
			body:     `{"error":{"code":403,"message":"Verify your account to continue.","details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":"https://accounts.google.com/signin/continue?foo=1"}}]}}`,
			wantSent: errValidationRequiredSentinel,
			wantURL:  "https://accounts.google.com/signin/continue?foo=1",
		},
		{
			name:     "GENERIC_PERMISSION_DENIED",
			body:     `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Caller does not have permission"}}`,
			wantSent: errAccountForbiddenSentinel,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sent, url := classifyAccountForbidden403([]byte(tc.body))
			if sent != tc.wantSent || url != tc.wantURL {
				t.Fatalf("classifyAccountForbidden403() = (%q, %q), want (%q, %q)", sent, url, tc.wantSent, tc.wantURL)
			}
		})
	}
}

func TestClassify403_PreservesCreditAndRateLimitPriority(t *testing.T) {
	h, accMgr, _ := newTestProxyHandler(t, mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return nil, nil
	}))
	acc := &account.Account{ID: "acc-1", Email: "u1@gmail.com", Provider: "antigravity", Enabled: true}
	accMgr.AddAccount(acc)

	req := httptest.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", nil)
	sc := &serveContext{
		h:          h,
		r:          req,
		targetHost: "daily-cloudcode-pa.googleapis.com",
		targetPath: "/v1internal:generateContent",
	}
	ro := &routeOutcome{poolAccount: acc, targetHost: sc.targetHost, targetPath: sc.targetPath}

	// 1. Gzip 压缩的 403 TOS_VIOLATION 也必须能正确识别
	gzTos := gzipTestBytes(t, []byte(`{"error":{"code":403,"message":"TOS_VIOLATION_CONTACT_SUPPORT"}}`))
	_, _, _, _, errTos := sc.classifyResponse(0, ro, forwardOutcome{
		status:  403,
		headers: http.Header{"Content-Encoding": []string{"gzip"}},
		body:    gzTos,
	})
	if errTos == nil || errTos.Error() != errTosViolationSentinel {
		t.Fatalf("expected gzip 403 -> %s, got %v", errTosViolationSentinel, errTos)
	}

	// 2. 含 insufficient credits 关键字的 403 仍优先保留为 CREDITS_EXHAUSTED
	_, _, _, _, errCredits := sc.classifyResponse(0, ro, forwardOutcome{
		status:  403,
		headers: make(http.Header),
		body:    []byte(`{"error":{"code":403,"message":"insufficient credits"}}`),
	})
	if errCredits == nil || errCredits.Error() != "CREDITS_EXHAUSTED" {
		t.Fatalf("expected CREDITS_EXHAUSTED priority, got %v", errCredits)
	}
}

func TestRetryLoop_403TosViolationSwitchesAndDisablesAccount(t *testing.T) {
	var mu sync.Mutex
	var seenTokens []string

	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		tok := req.Header.Get("Authorization")
		mu.Lock()
		seenTokens = append(seenTokens, tok)
		mu.Unlock()

		if tok == "Bearer tok-bad" {
			return &http.Response{
				StatusCode: 403,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":403,"status":"PERMISSION_DENIED","message":"TOS_VIOLATION_CONTACT_SUPPORT"}}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"parts":[{"text":"ok from healthy account"}]}}]}`)),
		}, nil
	})

	h, accMgr, _ := newTestProxyHandler(t, rt)
	accMgr.AddAccount(&account.Account{ID: "acc-bad", Email: "bad@gmail.com", Provider: "antigravity", AccessToken: "tok-bad", Enabled: true})
	accMgr.AddAccount(&account.Account{ID: "acc-good", Email: "good@gmail.com", Provider: "antigravity", AccessToken: "tok-good", Enabled: true})

	// 连续跑两轮确保即使首发选到 bad 也能切号并永久禁用 bad，若首发直接选到 good 也再验证强制命中 bad 场景
	req := httptest.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", bytes.NewBufferString(`{"model":"gemini-3.5-flash","request":{"contents":[]}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(context.Background()))
	if rec.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 若首发正好选到 tok-good，给 acc-good 临时冷却确保强制打到 acc-bad 验证切号与禁用闭环
	mu.Lock()
	hitBad := false
	for _, tk := range seenTokens {
		if tk == "Bearer tok-bad" {
			hitBad = true
			break
		}
	}
	mu.Unlock()
	if !hitBad {
		// 仅保留 acc-bad 作为初始唯一可用号会进入 AllAccountsTosViolation；这里直接让 acc-good 失败一次不如对 acc-bad 单独测
		// 为稳定验证，将 acc-bad 单独置为当前唯一号测试兜底，并在双号下用 SetAccountCooldown 让 acc-good 恢复前走不到它？不，直接调 handleAccount403Isolation 前置测试双号确定性切号：
		// 让 mockRoundTripper 对第一个打进来的账号无论哪个都回 403 TOS_VIOLATION，第二个账号回 200！
		t.Log("initial picker hit good account first; verifying deterministic first-attempt TOS_VIOLATION failover")
		var firstTok string
		var fMu sync.Mutex
		rtDet := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			tk := req.Header.Get("Authorization")
			fMu.Lock()
			if firstTok == "" {
				firstTok = tk
			}
			isFirst := tk == firstTok
			fMu.Unlock()
			if isFirst {
				return &http.Response{
					StatusCode: 403,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":403,"message":"TOS_VIOLATION_CONTACT_SUPPORT"}}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"candidates":[]}`)),
			}, nil
		})
		h2, accMgr2, _ := newTestProxyHandler(t, rtDet)
		accMgr2.AddAccount(&account.Account{ID: "a1", Email: "a1@gmail.com", Provider: "antigravity", AccessToken: "t1", Enabled: true})
		accMgr2.AddAccount(&account.Account{ID: "a2", Email: "a2@gmail.com", Provider: "antigravity", AccessToken: "t2", Enabled: true})

		req2 := httptest.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", bytes.NewBufferString(`{"model":"gemini-3.5-flash","request":{"contents":[]}}`))
		req2.Header.Set("Content-Type", "application/json")
		rec2 := httptest.NewRecorder()
		h2.ServeHTTP(rec2, req2.WithContext(context.Background()))
		if rec2.Code != 200 {
			t.Fatalf("deterministic failover expected 200, got %d: %s", rec2.Code, rec2.Body.String())
		}
		fMu.Lock()
		failedTok := firstTok
		fMu.Unlock()
		disabledID := "a2"
		if failedTok == "Bearer t1" {
			disabledID = "a1"
		}
		accObj := accMgr2.GetAccountByID(disabledID)
		if accObj == nil || accObj.Enabled {
			t.Fatalf("expected TOS_VIOLATION account %s to be disabled (Enabled=false), got %+v", disabledID, accObj)
		}
	} else {
		badAcc := accMgr.GetAccountByID("acc-bad")
		if badAcc == nil || badAcc.Enabled {
			t.Fatalf("expected acc-bad to be disabled after 403 TOS_VIOLATION")
		}
	}
}

func TestRetryLoop_403ValidationRequiredRecordsURLAndSwitches(t *testing.T) {
	const wantValURL = "https://accounts.google.com/signin/continue?dsh=verify123"
	var firstTok string
	var mu sync.Mutex

	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		tk := req.Header.Get("Authorization")
		mu.Lock()
		if firstTok == "" {
			firstTok = tk
		}
		isFirst := tk == firstTok
		mu.Unlock()

		if isFirst {
			return &http.Response{
				StatusCode: 403,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":403,"message":"Verify your account","details":[{"reason":"VALIDATION_REQUIRED","metadata":{"validation_url":"` + wantValURL + `"}}]}}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[]}`)),
		}, nil
	})

	h, accMgr, _ := newTestProxyHandler(t, rt)
	accMgr.AddAccount(&account.Account{ID: "v1", Email: "v1@gmail.com", Provider: "antigravity", AccessToken: "tv1", Enabled: true})
	accMgr.AddAccount(&account.Account{ID: "v2", Email: "v2@gmail.com", Provider: "antigravity", AccessToken: "tv2", Enabled: true})

	req := httptest.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", bytes.NewBufferString(`{"model":"gemini-3.5-flash","request":{"contents":[]}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(context.Background()))
	if rec.Code != 200 {
		t.Fatalf("expected 200 after switching away from VALIDATION_REQUIRED, got %d: %s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	failedTok := firstTok
	mu.Unlock()
	valAccID := "v2"
	if failedTok == "Bearer tv1" {
		valAccID = "v1"
	}
	valAcc := accMgr.GetAccountByID(valAccID)
	if valAcc == nil || valAcc.ValidationURL != wantValURL {
		t.Fatalf("expected ValidationURL=%q on %s, got %+v", wantValURL, valAccID, valAcc)
	}
}

func TestRetryLoop_AllAccountsTosViolationFallsBackTo429(t *testing.T) {
	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 403,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":403,"message":"TOS_VIOLATION_CONTACT_SUPPORT"}}`)),
		}, nil
	})

	h, accMgr, _ := newTestProxyHandler(t, rt)
	accMgr.AddAccount(&account.Account{ID: "only-bad", Email: "only@gmail.com", Provider: "antigravity", AccessToken: "tok-only", Enabled: true})

	req := httptest.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", bytes.NewBufferString(`{"model":"gemini-3.5-flash","request":{"contents":[]}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(context.Background()))

	if rec.Code != 429 {
		t.Fatalf("expected fallback 429 to prevent desktop observeTosViolation lockout, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "TOS_VIOLATION") {
		t.Fatalf("response must not leak raw TOS_VIOLATION body to desktop client: %s", rec.Body.String())
	}
}

func TestRetryLoop_DirectMode403Passthrough(t *testing.T) {
	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 403,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":403,"message":"TOS_VIOLATION_CONTACT_SUPPORT"}}`)),
		}, nil
	})

	h, accMgr, _ := newTestProxyHandler(t, rt)
	accMgr.SetPoolMode(false) // 直连模式
	accMgr.AddAccount(&account.Account{ID: "direct-1", Email: "direct@gmail.com", Provider: "antigravity", AccessToken: "ya29.native-direct", Enabled: true})

	req := httptest.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", bytes.NewBufferString(`{"model":"gemini-3.5-flash","request":{"contents":[]}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer ya29.native-direct")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(context.Background()))

	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "TOS_VIOLATION") {
		t.Fatalf("direct mode should pass through native 403, got %d: %s", rec.Code, rec.Body.String())
	}
}
