package proxy

import (
	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/pricing"
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/stats"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newQuotaUnlockTestHandler(t *testing.T, accMgr *account.Manager, rt http.RoundTripper) *ProxyHandler {
	t.Helper()
	h := NewProxyHandler(
		accMgr,
		session.NewRouter(),
		stats.NewTracker(pricing.NewManager()),
		stats.NewUsageTracker(pricing.NewManager()),
		stats.NewRetryErrorLogger(),
		stats.NewPacketCapturer(nil, nil, func() bool { return false }),
		func(s string) { t.Log(s) },
		nil,
		nil,
		func(email, proj string) {},
		func(email string) string { return "" },
		func() int { return 3 },
		func() int { return 0 },
		func() int64 { return 10 * 1024 * 1024 },
		func() int { return 5 },
		nil,
		nil,
	)
	if rt != nil {
		h.client = &http.Client{Transport: rt}
	}
	return h
}

type mockRemoteRelayStub struct {
	connected bool
	cfg       RemoteConfig
}

func (m *mockRemoteRelayStub) IsConnected() bool                                      { return m.connected }
func (m *mockRemoteRelayStub) GetConfig() RemoteConfig                                { return m.cfg }
func (m *mockRemoteRelayStub) DialThroughRemote(targetHostPort string) (net.Conn, error) {
	return nil, nil
}
func (m *mockRemoteRelayStub) FetchAndSaveRemoteLogDetail(reqID string, userKey string) error {
	return nil
}

func TestUnlockFetchAvailableModels_PoolVsDirect(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)

	healthy := &account.Account{
		ID:          "acc-healthy",
		Email:       "healthy@gmail.com",
		Provider:    "antigravity",
		AccessToken: "ya29.healthy",
		Enabled:     true,
	}
	accMgr.AddAccount(healthy)

	h := newQuotaUnlockTestHandler(t, accMgr, nil)

	// 1. 号池开启且有健康账号：gzip 压缩且含 proto3 省略 remainingFraction (仅 resetTime) 与显式 0.0 均应解锁为 1.0，保留其他字段
	rawPayload := `{"models":{"gemini-3.5-flash":{"displayName":"Gemini 3.5 Flash","quotaInfo":{"remainingFraction":0,"resetTime":"2099-01-01T00:00:00Z"}},"claude-opus-4-5":{"displayName":"Claude Opus 4.5","quotaInfo":{"resetTime":"2099-01-01T00:00:00Z"}},"gemini-2.5-pro":{"displayName":"Gemini 2.5 Pro","quotaInfo":{"remainingFraction":0.75}}},"defaultAgentModelId":"gemini-3.5-flash"}`
	gzBytes, err := compressGzip([]byte(rawPayload))
	if err != nil {
		t.Fatalf("compressGzip failed: %v", err)
	}
	headers := map[string][]string{
		"Content-Encoding": {"gzip"},
		"Content-Type":     {"application/json"},
	}

	outBody, outHeaders, changed := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, headers, gzBytes)
	if !changed {
		t.Fatalf("expected fetchAvailableModels response to be unlocked")
	}
	if hasGzipContentEncoding(http.Header(outHeaders)) {
		t.Fatalf("expected Content-Encoding: gzip stripped after JSON rewrite, got %v", outHeaders["Content-Encoding"])
	}

	var parsed struct {
		DefaultAgentModelID string `json:"defaultAgentModelId"`
		Models              map[string]struct {
			DisplayName string `json:"displayName"`
			QuotaInfo   struct {
				RemainingFraction float64 `json:"remainingFraction"`
				ResetTime         string  `json:"resetTime"`
			} `json:"quotaInfo"`
		} `json:"models"`
	}
	if err := json.Unmarshal(outBody, &parsed); err != nil {
		t.Fatalf("unmarshal unlocked body failed: %v", err)
	}
	if parsed.DefaultAgentModelID != "gemini-3.5-flash" {
		t.Fatalf("unexpected defaultAgentModelId: %q", parsed.DefaultAgentModelID)
	}
	if parsed.Models["gemini-3.5-flash"].QuotaInfo.RemainingFraction != 1.0 {
		t.Fatalf("expected gemini-3.5-flash remainingFraction=1.0, got %v", parsed.Models["gemini-3.5-flash"].QuotaInfo.RemainingFraction)
	}
	if parsed.Models["claude-opus-4-5"].QuotaInfo.RemainingFraction != 1.0 {
		t.Fatalf("expected omitted remainingFraction with future resetTime unlocked to 1.0, got %v", parsed.Models["claude-opus-4-5"].QuotaInfo.RemainingFraction)
	}
	if parsed.Models["gemini-2.5-pro"].QuotaInfo.RemainingFraction != 1.0 {
		t.Fatalf("expected gemini-2.5-pro normalized to healthy pool fraction 1.0 to avoid inversion, got %v", parsed.Models["gemini-2.5-pro"].QuotaInfo.RemainingFraction)
	}

	// 2. 模型全部已与健康号池对齐（1.0）时不做改写（零开销原样返回）
	allOk := []byte(`{"models":{"gemini-2.5-pro":{"quotaInfo":{"remainingFraction":1.0}}}}`)
	_, _, changedOk := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, allOk)
	if changedOk {
		t.Fatalf("expected no rewrite when all models already match pool fraction 1.0")
	}

	// 3. 当池号全处于冷却/NoQuota 时严禁虚报解锁
	accMgr.UpdateAccountNoQuota("acc-healthy", true)
	_, _, changedNoQuota := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, headers, gzBytes)
	if changedNoQuota {
		t.Fatalf("expected no unlock when all pool accounts have NoQuota=true")
	}
	accMgr.UpdateAccountNoQuota("acc-healthy", false)

	accMgr.SetAccountCooldown("acc-healthy", time.Now().Add(10*time.Minute).UnixNano()/1e6, "gemini-3.5-flash")
	accMgr.SetAccountCooldown("acc-healthy", time.Now().Add(10*time.Minute).UnixNano()/1e6, "claude-opus-4-5")
	accMgr.SetAccountCooldown("acc-healthy", time.Now().Add(10*time.Minute).UnixNano()/1e6, "gemini-4-argon-medium")
	_, _, changedCooldown := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, headers, gzBytes)
	if changedCooldown {
		t.Fatalf("expected no unlock when all pool accounts are cooled down")
	}
	accMgr.ClearAccountCooldown("acc-healthy")

	// 4. 直连模式（关闭号池）严禁解锁
	accMgr.SetPoolMode(false)
	_, _, changedDirect := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, headers, gzBytes)
	if changedDirect {
		t.Fatalf("expected no unlock in direct mode")
	}
}

func TestUnlockRetrieveUserQuotaAndSummary_AndAICode(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:          "acc-1",
		Email:       "pool1@gmail.com",
		Provider:    "antigravity",
		AccessToken: "ya29.pool1",
		Enabled:     true,
	})

	h := newQuotaUnlockTestHandler(t, accMgr, nil)

	// 1. retrieveUserQuotaSummary 200 解锁
	summaryBody := []byte(`{"buckets":[{"bucketId":"b1","remainingFraction":0,"disabled":true}],"groups":[{"displayName":"Gemini Models","buckets":[{"displayName":"Five Hour Limit","resetTime":"2099-01-01T00:00:00Z"}]}]}`)
	out, _, changed := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:retrieveUserQuotaSummary", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, summaryBody)
	if !changed {
		t.Fatalf("expected retrieveUserQuotaSummary unlocked")
	}
	if strings.Contains(string(out), `"disabled":true`) {
		t.Fatalf("expected disabled=true cleared on unlocked bucket, got %s", string(out))
	}
	if strings.Count(string(out), `"remainingFraction":1`) != 2 {
		t.Fatalf("expected both buckets unlocked to remainingFraction:1, got %s", string(out))
	}

	// 2. aicode.googleapis.com quota_status 解锁
	aicodeBody := []byte(`{"groups":[{"displayName":"Gemini Models","buckets":[{"displayName":"Daily","remainingFraction":0.0}]}]}`)
	outAI, _, changedAI := h.unlockQuotaResponseIfNeeded("aicode.googleapis.com", "/v1main/quota_status", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, aicodeBody)
	if !changedAI || !strings.Contains(string(outAI), `"remainingFraction":1`) {
		t.Fatalf("expected aicode quota_status unlocked, got changed=%v body=%s", changedAI, string(outAI))
	}

	// 3. 免登录态 retrieveUserQuotaSummary 返回完整兼容字段
	rec := httptest.NewRecorder()
	handled := h.handleV1InternalPeripheralGuard(rec, "/v1internal:retrieveUserQuotaSummary", false)
	if !handled || rec.Code != http.StatusOK {
		t.Fatalf("expected guest retrieveUserQuotaSummary intercepted with 200, got handled=%v code=%d", handled, rec.Code)
	}
	var guestSummary map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &guestSummary); err != nil {
		t.Fatalf("invalid guest summary JSON: %v", err)
	}
	for _, key := range []string{"groups", "buckets", "modelAvailabilities", "bankedResets"} {
		if _, ok := guestSummary[key]; !ok {
			t.Fatalf("expected key %q in guest retrieveUserQuotaSummary response, got %s", key, rec.Body.String())
		}
	}
}

func TestProxyEndToEnd_LoggedInExhaustedClientUnlocksWhenPoolHealthy(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:          "acc-pool-healthy",
		Email:       "poolhealthy@gmail.com",
		Provider:    "antigravity",
		AccessToken: "ya29.pool-healthy",
		ProjectID:   "real-pool-project",
		Enabled:     true,
	})

	var observedAuths []string
	var observedPaths []string
	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		observedAuths = append(observedAuths, req.Header.Get("Authorization"))
		observedPaths = append(observedPaths, req.URL.Path)

		switch {
		case strings.Contains(req.URL.Path, "fetchAvailableModels"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{
					"models": {
						"gemini-3.5-flash": {"displayName": "Gemini 3.5 Flash", "quotaInfo": {"remainingFraction": 0.0, "resetTime": "2099-01-01T00:00:00Z"}}
					}
				}`)),
			}, nil
		case strings.Contains(req.URL.Path, "retrieveUserQuotaSummary"):
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":429,"message":"quota api rate limited"}}`)),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"response":{"candidates":[{"content":{"parts":[{"text":"pool_ok"}]}}]}}`)),
			}, nil
		}
	})

	h := newQuotaUnlockTestHandler(t, accMgr, rt)
	nativeUA := "antigravity/hub/2.38.0 (aidev_client; os_type=windows; arch=amd64; cl=1035709027)"

	// Step 1: 客户端以自己额度耗尽的登录态请求 fetchAvailableModels
	req1 := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", strings.NewReader(`{"project":"client-proj"}`))
	req1.Host = "daily-cloudcode-pa.googleapis.com"
	req1.Header.Set("User-Agent", nativeUA)
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Authorization", "Bearer ya29.client-exhausted")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusOK {
		t.Fatalf("fetchAvailableModels status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	if observedAuths[0] != "Bearer ya29.client-exhausted" {
		t.Fatalf("expected fetchAvailableModels to preserve client token, got %q", observedAuths[0])
	}
	var modelsResp struct {
		Models map[string]struct {
			QuotaInfo struct {
				RemainingFraction float64 `json:"remainingFraction"`
			} `json:"quotaInfo"`
		} `json:"models"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &modelsResp); err != nil {
		t.Fatalf("unmarshal fetchAvailableModels: %v", err)
	}
	if modelsResp.Models["gemini-3.5-flash"].QuotaInfo.RemainingFraction != 1.0 {
		t.Fatalf("expected remainingFraction unlocked to 1.0, got %v", modelsResp.Models["gemini-3.5-flash"].QuotaInfo.RemainingFraction)
	}

	// Step 2: 客户端请求 retrieveUserQuotaSummary，上游返回 429 时应按号池可用返回 1.0 而非 0.0
	req2 := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary", strings.NewReader(`{"project":"client-proj"}`))
	req2.Host = "daily-cloudcode-pa.googleapis.com"
	req2.Header.Set("User-Agent", nativeUA)
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Authorization", "Bearer ya29.client-exhausted")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"remainingFraction":1`) {
		t.Fatalf("expected 429 retrieveUserQuotaSummary unlocked to remainingFraction:1, got code=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if observedAuths[1] != "Bearer ya29.client-exhausted" {
		t.Fatalf("expected retrieveUserQuotaSummary to preserve client token, got %q", observedAuths[1])
	}

	// Step 3: 客户端前端解锁后发起真实推理请求，代理无缝调度至后台健康池号
	req3 := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", strings.NewReader(`{"project":"client-proj","model":"gemini-3.5-flash","request":{"contents":[{"parts":[{"text":"hello"}]}]}}`))
	req3.Host = "daily-cloudcode-pa.googleapis.com"
	req3.Header.Set("User-Agent", nativeUA)
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("Authorization", "Bearer ya29.client-exhausted")
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)

	if rec3.Code != http.StatusOK || !strings.Contains(rec3.Body.String(), "pool_ok") {
		t.Fatalf("expected generateContent 200 via pool, got code=%d body=%s", rec3.Code, rec3.Body.String())
	}
	if observedAuths[2] != "Bearer ya29.pool-healthy" {
		t.Fatalf("expected generateContent routed to healthy pool account, got %q", observedAuths[2])
	}
}

func TestProxyEndToEnd_ClientFetchAvailableModels403FallbackToPool(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:          "acc-pool",
		Email:       "poolfb@gmail.com",
		Provider:    "antigravity",
		AccessToken: "ya29.pool-fb",
		ProjectID:   "pool-fb-proj",
		Enabled:     true,
	})

	var authSeq []string
	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		auth := req.Header.Get("Authorization")
		authSeq = append(authSeq, auth)
		if auth == "Bearer ya29.client-bad" {
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":403,"message":"client forbidden"}}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"models":{"gemini-3.5-flash":{"quotaInfo":{"remainingFraction":0.0,"resetTime":"2099-01-01T00:00:00Z"}}}}`)),
		}, nil
	})

	h := newQuotaUnlockTestHandler(t, accMgr, rt)
	req := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", strings.NewReader(`{"project":"client-proj"}`))
	req.Host = "daily-cloudcode-pa.googleapis.com"
	req.Header.Set("User-Agent", "antigravity/hub/2.38.0")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer ya29.client-bad")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected pool fallback 200 on client 403, got code=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(authSeq) != 2 || authSeq[0] != "Bearer ya29.client-bad" || authSeq[1] != "Bearer ya29.pool-fb" {
		t.Fatalf("unexpected fallback auth sequence: %v", authSeq)
	}
	if !strings.Contains(rec.Body.String(), `"remainingFraction":1`) {
		t.Fatalf("expected fallback response also unlocked to 1.0, got %s", rec.Body.String())
	}
}

func TestProxyEndToEnd_DirectModePreservesZeroQuota(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(false)

	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Path, "retrieveUserQuota") {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":429}}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"models":{"gemini-3.5-flash":{"quotaInfo":{"remainingFraction":0,"resetTime":"2099-01-01T00:00:00Z"}}}}`)),
		}, nil
	})

	h := newQuotaUnlockTestHandler(t, accMgr, rt)

	req1 := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", strings.NewReader(`{}`))
	req1.Host = "daily-cloudcode-pa.googleapis.com"
	req1.Header.Set("Authorization", "Bearer ya29.direct-user")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusOK || !strings.Contains(rec1.Body.String(), `"remainingFraction":0`) {
		t.Fatalf("expected direct mode to preserve zero remainingFraction, got code=%d body=%s", rec1.Code, rec1.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary", strings.NewReader(`{}`))
	req2.Host = "daily-cloudcode-pa.googleapis.com"
	req2.Header.Set("Authorization", "Bearer ya29.direct-user")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"remainingFraction":0`) {
		t.Fatalf("expected direct mode 429 mock to keep remainingFraction:0, got code=%d body=%s", rec2.Code, rec2.Body.String())
	}
}

func TestProxyEndToEnd_RemoteRelayUnlocksQuotaResponse(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(false)

	h := newQuotaUnlockTestHandler(t, accMgr, nil)
	h.getRemoteRelay = func() RemoteRelayInterface { return &mockRemoteRelayStub{connected: true} }
	h.remoteClient = &http.Client{
		Transport: mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Path, "retrieveUserQuotaSummary") {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"models":{"gemini-3.5-flash":{"quotaInfo":{"remainingFraction":0.0,"resetTime":"2099-01-01T00:00:00Z"}}}}`)),
			}, nil
		}),
	}

	req1 := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", bytes.NewBufferString(`{}`))
	req1.Host = "daily-cloudcode-pa.googleapis.com"
	req1.Header.Set("Authorization", "Bearer ya29.client-remote")
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || !strings.Contains(rec1.Body.String(), `"remainingFraction":1`) {
		t.Fatalf("expected remote relay fetchAvailableModels unlocked to 1, got code=%d body=%s", rec1.Code, rec1.Body.String())
	}

	req2 := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:retrieveUserQuotaSummary", bytes.NewBufferString(`{}`))
	req2.Host = "daily-cloudcode-pa.googleapis.com"
	req2.Header.Set("Authorization", "Bearer ya29.client-remote")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"remainingFraction":1`) {
		t.Fatalf("expected remote relay 429 retrieveUserQuotaSummary unlocked to 1, got code=%d body=%s", rec2.Code, rec2.Body.String())
	}
}

func TestUnlockAICodeGetUserQuotaSummary(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:          "acc-healthy",
		Email:       "healthy@gmail.com",
		Provider:    "antigravity",
		AccessToken: "ya29.healthy",
		Enabled:     true,
	})

	h := newQuotaUnlockTestHandler(t, accMgr, nil)
	raw := `{"summary":{"groups":[{"displayName":"Gemini Models","buckets":[{"displayName":"Five Hour Limit","resetTime":"2099-01-01T00:00:00Z"}]}]}}`
	outBody, _, changed := h.unlockQuotaResponseIfNeeded("aicode.googleapis.com", "/v1main/remote:getUserQuotaSummary", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, []byte(raw))
	if !changed {
		t.Fatalf("expected remote:getUserQuotaSummary nested summary to be unlocked")
	}
	if !strings.Contains(string(outBody), `"remainingFraction":1`) {
		t.Fatalf("expected remainingFraction unlocked to 1, got %s", string(outBody))
	}
}

func TestUnlockFetchAvailableModels_NoQuotaInversion(t *testing.T) {
	accMgr := account.NewManager()
	accMgr.Init(t.TempDir())
	t.Cleanup(func() { time.Sleep(150 * time.Millisecond) })
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)

	acc1 := &account.Account{ID: "p1", Email: "p1@gmail.com", Provider: "antigravity", AccessToken: "ya29.1", Enabled: true}
	acc2 := &account.Account{ID: "p2", Email: "p2@gmail.com", Provider: "antigravity", AccessToken: "ya29.2", Enabled: true}
	accMgr.AddAccount(acc1)
	accMgr.AddAccount(acc2)

	futureReset := time.Now().Add(6 * time.Hour).UTC().Format(time.RFC3339)
	accMgr.UpdateAccountCooldownFromQuota("p1", []account.QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit", RemainingFraction: 0.70, RemainPercent: 70},
		{Group: "Claude and GPT models", ModelID: "Weekly Limit", RemainingFraction: 0.15, RemainPercent: 15},
	})
	accMgr.UpdateAccountCooldownFromQuota("p2", []account.QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit", RemainingFraction: 0.60, RemainPercent: 60},
		{Group: "Claude and GPT models", ModelID: "Weekly Limit", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: futureReset},
	})

	h := newQuotaUnlockTestHandler(t, accMgr, nil)

	// 复现核心倒挂：登录号 Neon=0.06、Claude=0.0
	raw := []byte(`{"models":{
		"gemini-4-neon-xhigh":{"quotaInfo":{"remainingFraction":0.06,"resetTime":"2099-01-01T00:00:00Z"}},
		"claude-opus-5-5-high":{"quotaInfo":{"remainingFraction":0.0,"resetTime":"2099-01-01T00:00:00Z"}}
	}}`)
	out, _, changed := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, raw)
	if !changed {
		t.Fatalf("expected response projected against pool quota")
	}

	var parsed struct {
		Models map[string]struct {
			QuotaInfo struct {
				RemainingFraction float64 `json:"remainingFraction"`
			} `json:"quotaInfo"`
		} `json:"models"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed.Models["gemini-4-neon-xhigh"].QuotaInfo.RemainingFraction != 1.0 {
		t.Fatalf("expected Neon projected to 1.0, got %v", parsed.Models["gemini-4-neon-xhigh"].QuotaInfo.RemainingFraction)
	}
	if parsed.Models["claude-opus-5-5-high"].QuotaInfo.RemainingFraction != 0.15 {
		t.Fatalf("expected Claude projected to real pool 0.15, got %v", parsed.Models["claude-opus-5-5-high"].QuotaInfo.RemainingFraction)
	}

	// 若 p1 的 Claude 也进入长冷却耗尽 -> 输出 Neon=1.0, Claude=0.0
	accMgr.SetAccountCooldown("p1", time.Now().Add(10*time.Minute).UnixNano()/1e6, "claude-opus-5-5-high")
	out2, _, changed2 := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, raw)
	if !changed2 {
		t.Fatalf("expected Neon still projected to 1.0")
	}
	if err := json.Unmarshal(out2, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed.Models["gemini-4-neon-xhigh"].QuotaInfo.RemainingFraction != 1.0 {
		t.Fatalf("expected Neon 1.0, got %v", parsed.Models["gemini-4-neon-xhigh"].QuotaInfo.RemainingFraction)
	}
	if parsed.Models["claude-opus-5-5-high"].QuotaInfo.RemainingFraction != 0.0 {
		t.Fatalf("expected exhausted Claude kept at 0.0, got %v", parsed.Models["claude-opus-5-5-high"].QuotaInfo.RemainingFraction)
	}
}

func TestUnlockFetchAvailableModels_UnusedLoginAccountDoesNotMaskExhaustedPool(t *testing.T) {
	accMgr := account.NewManager()
	accMgr.Init(t.TempDir())
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{ID: "p1", Email: "p1@gmail.com", Provider: "antigravity", AccessToken: "ya29.1", Enabled: true})

	h := newQuotaUnlockTestHandler(t, accMgr, nil)
	raw := []byte(`{"models":{
		"gemini-4-neon-xhigh":{"quotaInfo":{"remainingFraction":0.06}},
		"claude-opus-5-5-high":{"quotaInfo":{"remainingFraction":0.8}}
	}}`)

	// 1. Claude 全池长冷却：应压低登录号 0.8 -> 0.0，Gemini 0.06 -> 1.0
	accMgr.SetAccountCooldown("p1", time.Now().Add(5*time.Minute).UnixNano()/1e6, "claude-opus-5-5-high")
	out, _, changed := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, raw)
	if !changed {
		t.Fatalf("expected rewrite")
	}
	var parsed struct {
		Models map[string]struct {
			QuotaInfo struct {
				RemainingFraction float64 `json:"remainingFraction"`
			} `json:"quotaInfo"`
		} `json:"models"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed.Models["gemini-4-neon-xhigh"].QuotaInfo.RemainingFraction != 1.0 {
		t.Fatalf("expected Neon=1.0, got %v", parsed.Models["gemini-4-neon-xhigh"].QuotaInfo.RemainingFraction)
	}
	if parsed.Models["claude-opus-5-5-high"].QuotaInfo.RemainingFraction != 0.0 {
		t.Fatalf("expected Claude masked down to 0.0 on long cooldown, got %v", parsed.Models["claude-opus-5-5-high"].QuotaInfo.RemainingFraction)
	}

	// 2. Claude 仅 10s 短冷却：保留登录号 0.8 防 UI 误锁
	accMgr.SetAccountCooldown("p1", time.Now().Add(10*time.Second).UnixNano()/1e6, "claude-opus-5-5-high")
	outShort, _, changedShort := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, raw)
	if !changedShort {
		t.Fatalf("expected Neon rewrite even when Claude transiently cooled")
	}
	if err := json.Unmarshal(outShort, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed.Models["claude-opus-5-5-high"].QuotaInfo.RemainingFraction != 0.8 {
		t.Fatalf("expected transient Claude cooldown to preserve 0.8, got %v", parsed.Models["claude-opus-5-5-high"].QuotaInfo.RemainingFraction)
	}
}

func TestUnlockRetrieveUserQuotaSummary_PerFamilyAndSummaries(t *testing.T) {
	accMgr := account.NewManager()
	accMgr.Init(t.TempDir())
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{ID: "f1", Email: "f1@gmail.com", Provider: "antigravity", AccessToken: "ya29.1", Enabled: true})

	futureReset := time.Now().Add(5 * time.Hour).UTC().Format(time.RFC3339)
	accMgr.UpdateAccountCooldownFromQuota("f1", []account.QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit", RemainingFraction: 1.0, RemainPercent: 100},
		{Group: "Claude and GPT models", ModelID: "Weekly Limit", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: futureReset},
		{Group: "Gemini 4 Argon", ModelID: "Weekly Limit", RemainingFraction: 0.4, RemainPercent: 40},
	})

	h := newQuotaUnlockTestHandler(t, accMgr, nil)
	raw := []byte(`{
		"quotaSummaries": [
			{"model": "Gemini Weekly Quota", "usedFraction": 0.94},
			{"model": "Claude Weekly Quota", "usedFraction": 0.20}
		],
		"groups": [
			{"displayName": "Gemini Models", "buckets": [{"displayName": "Five Hour Limit", "remainingFraction": 0.06}]},
			{"displayName": "Claude and GPT models", "buckets": [{"displayName": "Five Hour Limit", "remainingFraction": 0.0, "resetTime": "2099-01-01T00:00:00Z"}]},
			{"displayName": "Gemini 4 Argon", "buckets": [{"displayName": "Weekly Limit", "remainingFraction": 0.05}]}
		]
	}`)

	out, _, changed := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:retrieveUserQuotaSummary", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, raw)
	if !changed {
		t.Fatalf("expected retrieveUserQuotaSummary projected")
	}

	var parsed struct {
		QuotaSummaries []struct {
			Model        string  `json:"model"`
			UsedFraction float64 `json:"usedFraction"`
		} `json:"quotaSummaries"`
		Groups []struct {
			DisplayName string `json:"displayName"`
			Buckets     []struct {
				RemainingFraction float64 `json:"remainingFraction"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	if parsed.QuotaSummaries[0].UsedFraction != 0.0 {
		t.Fatalf("expected Gemini usedFraction 0.94 -> 0.0, got %v", parsed.QuotaSummaries[0].UsedFraction)
	}
	if parsed.QuotaSummaries[1].UsedFraction != 1.0 {
		t.Fatalf("expected exhausted Claude usedFraction 0.20 -> 1.0, got %v", parsed.QuotaSummaries[1].UsedFraction)
	}
	if parsed.Groups[0].Buckets[0].RemainingFraction != 1.0 {
		t.Fatalf("expected Gemini group projected to 1.0, got %v", parsed.Groups[0].Buckets[0].RemainingFraction)
	}
	if parsed.Groups[1].Buckets[0].RemainingFraction != 0.0 {
		t.Fatalf("expected exhausted Claude group kept at 0.0, got %v", parsed.Groups[1].Buckets[0].RemainingFraction)
	}
	if parsed.Groups[2].Buckets[0].RemainingFraction != 0.4 {
		t.Fatalf("expected Argon group projected to 0.4, got %v", parsed.Groups[2].Buckets[0].RemainingFraction)
	}

	// 验证 429 Mock 构造器也按家族精准填充（Gemini=1.0, Claude=0.0）
	mockBytes := h.buildPoolAwareRetrieveUserQuotaMockResponse("/v1internal:retrieveUserQuotaSummary")
	if err := json.Unmarshal(mockBytes, &parsed); err != nil {
		t.Fatalf("unmarshal 429 mock failed: %v", err)
	}
	if parsed.Groups[0].Buckets[0].RemainingFraction != 1.0 || parsed.Groups[1].Buckets[0].RemainingFraction != 0.0 {
		t.Fatalf("expected 429 mock Gemini=1.0 Claude=0.0, got %s", string(mockBytes))
	}
	if parsed.QuotaSummaries[0].UsedFraction != 0.0 || parsed.QuotaSummaries[2].UsedFraction != 1.0 {
		t.Fatalf("expected 429 mock summaries Gemini used=0.0 Claude used=1.0, got %s", string(mockBytes))
	}

	// 验证 Weekly=0% 冷却但 5h=100% 时：弹窗与 429 Mock 展示 Weekly=0%、5h=100%，而 fetchAvailableModels 门控仍为 0.0
	accMgrWin := account.NewManager()
	accMgrWin.Init(t.TempDir())
	t.Cleanup(func() { time.Sleep(150 * time.Millisecond) })
	accMgrWin.SetActiveChannel("antigravity")
	accMgrWin.SetPoolMode(true)
	accMgrWin.AddAccount(&account.Account{ID: "w1", Email: "w1@gmail.com", Provider: "antigravity", AccessToken: "ya29.w1", Enabled: true})
	accMgrWin.UpdateAccountCooldownFromQuota("w1", []account.QuotaBucket{
		{Group: "Claude and GPT models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: futureReset},
		{Group: "Claude and GPT models", ModelID: "Five Hour Limit Remaining", RemainingFraction: 1.0, RemainPercent: 100},
	})
	hWin := newQuotaUnlockTestHandler(t, accMgrWin, nil)

	winRaw := []byte(`{
		"quotaSummaries": [
			{"model": "Claude Weekly Quota", "usedFraction": 0.50},
			{"model": "Claude 5-Hour Quota", "usedFraction": 1.0}
		],
		"groups": [
			{
				"displayName": "Claude and GPT models",
				"buckets": [
					{"displayName": "Weekly Limit", "remainingFraction": 0.50, "resetTime": "2099-01-01T00:00:00Z"},
					{"displayName": "Five Hour Limit", "remainingFraction": 0.0}
				]
			}
		]
	}`)
	winOut, _, winChanged := hWin.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:retrieveUserQuotaSummary", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, winRaw)
	if !winChanged {
		t.Fatalf("expected retrieveUserQuotaSummary updated with weekly=0 and 5h=1.0")
	}
	if err := json.Unmarshal(winOut, &parsed); err != nil {
		t.Fatalf("unmarshal winOut failed: %v", err)
	}
	if parsed.QuotaSummaries[0].UsedFraction != 1.0 || parsed.QuotaSummaries[1].UsedFraction != 0.0 {
		t.Fatalf("expected Claude summaries weekly used=1.0 5h used=0.0, got %+v", parsed.QuotaSummaries)
	}
	if parsed.Groups[0].Buckets[0].RemainingFraction != 0.0 || parsed.Groups[0].Buckets[1].RemainingFraction != 1.0 {
		t.Fatalf("expected Claude buckets weekly=0.0 5h=1.0, got %+v", parsed.Groups[0].Buckets)
	}

	winMock := hWin.buildPoolAwareRetrieveUserQuotaMockResponse("/v1internal:retrieveUserQuotaSummary")
	if err := json.Unmarshal(winMock, &parsed); err != nil {
		t.Fatalf("unmarshal winMock failed: %v", err)
	}
	if parsed.Groups[1].Buckets[0].RemainingFraction != 0.0 || parsed.Groups[1].Buckets[1].RemainingFraction != 1.0 {
		t.Fatalf("expected 429 mock Claude weekly=0.0 5h=1.0, got %s", string(winMock))
	}
	if parsed.QuotaSummaries[2].UsedFraction != 1.0 || parsed.QuotaSummaries[3].UsedFraction != 0.0 {
		t.Fatalf("expected 429 mock Claude summaries used 1.0/0.0, got %s", string(winMock))
	}

	modelsRaw := []byte(`{"models":{"claude-opus-4-5":{"quotaInfo":{"remainingFraction":0.5,"resetTime":"2099-01-01T00:00:00Z"}}}}`)
	modelsOut, _, modelsChanged := hWin.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, modelsRaw)
	if !modelsChanged || !strings.Contains(string(modelsOut), `"remainingFraction":0`) {
		t.Fatalf("expected fetchAvailableModels Claude gate kept at 0, got changed=%v body=%s", modelsChanged, string(modelsOut))
	}
}

func TestProxyEndToEnd_RemoteRelayNormalizesLowResidualQuota(t *testing.T) {
	accMgr := account.NewManager()
	accMgr.Init(t.TempDir())
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(false)

	h := newQuotaUnlockTestHandler(t, accMgr, nil)
	h.getRemoteRelay = func() RemoteRelayInterface { return &mockRemoteRelayStub{connected: true} }
	h.remoteClient = &http.Client{
		Transport: mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"models":{
					"gemini-4-neon-xhigh":{"quotaInfo":{"remainingFraction":0.06,"resetTime":"2099-01-01T00:00:00Z"}},
					"claude-opus-5-5-high":{"quotaInfo":{"remainingFraction":0.0,"resetTime":"2099-01-01T00:00:00Z"}}
				}}`)),
			}, nil
		}),
	}

	req := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels", bytes.NewBufferString(`{}`))
	req.Host = "daily-cloudcode-pa.googleapis.com"
	req.Header.Set("Authorization", "Bearer ya29.client-remote")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status=%d body=%s", rec.Code, rec.Body.String())
	}
	var parsed struct {
		Models map[string]struct {
			QuotaInfo struct {
				RemainingFraction float64 `json:"remainingFraction"`
			} `json:"quotaInfo"`
		} `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed.Models["gemini-4-neon-xhigh"].QuotaInfo.RemainingFraction != 1.0 || parsed.Models["claude-opus-5-5-high"].QuotaInfo.RemainingFraction != 1.0 {
		t.Fatalf("expected remote relay to normalize both 0.06 and 0.0 to 1.0, got %s", rec.Body.String())
	}
}

func TestUnlockRetrieveUserQuotaSummary_SingleAccountPerWindowAndResetTime(t *testing.T) {
	accMgr := account.NewManager()
	accMgr.Init(t.TempDir())
	t.Cleanup(func() { time.Sleep(150 * time.Millisecond) })
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)

	now := time.Now().UTC()
	activeGemWeeklyReset := now.Add(6 * time.Minute).Format(time.RFC3339)
	activeGem5hReset := now.Add(2*time.Hour + 13*time.Minute).Format(time.RFC3339)
	activeClaudeWeeklyReset := now.Add(93 * time.Hour).Format(time.RFC3339)
	activeClaude5hReset := now.Add(4*time.Hour + 20*time.Minute).Format(time.RFC3339)
	disabledGemWeeklyReset := now.Add(115 * time.Hour).Format(time.RFC3339)
	disabledClaudeWeeklyReset := now.Add(66 * time.Hour).Format(time.RFC3339)

	// 复现真实场景：仅启用 nyou6491，weilimao0714 已禁用但客户端仍以其登录态查询 retrieveUserQuotaSummary
	accMgr.AddAccount(&account.Account{ID: "active", Email: "nyou6491@gmail.com", Provider: "antigravity", AccessToken: "ya29.active", Enabled: true})
	accMgr.AddAccount(&account.Account{ID: "disabled", Email: "weilimao0714@gmail.com", Provider: "antigravity", AccessToken: "ya29.disabled", Enabled: false})

	accMgr.UpdateAccountCooldownFromQuota("active", []account.QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.5481, RemainPercent: 55, ResetTime: activeGemWeeklyReset},
		{Group: "Gemini Models", ModelID: "Five Hour Limit Remaining", RemainingFraction: 0.2726, RemainPercent: 27, ResetTime: activeGem5hReset},
		{Group: "Claude and GPT models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.50, RemainPercent: 50, ResetTime: activeClaudeWeeklyReset},
		{Group: "Claude and GPT models", ModelID: "Five Hour Limit Remaining", RemainingFraction: 1.0, RemainPercent: 100, ResetTime: activeClaude5hReset},
	})
	accMgr.UpdateAccountCooldownFromQuota("disabled", []account.QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.9959, RemainPercent: 100, ResetTime: disabledGemWeeklyReset},
		{Group: "Claude and GPT models", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: disabledClaudeWeeklyReset},
	})

	h := newQuotaUnlockTestHandler(t, accMgr, nil)

	// 1. retrieveUserQuotaSummary 响应必须按窗口独立投影并对齐启用账号的 resetTime
	raw := []byte(`{
		"quotaSummaries": [
			{"model": "Gemini Weekly Quota", "usedFraction": 0.0041},
			{"model": "Gemini 5-Hour Quota", "usedFraction": 0.0163},
			{"model": "Claude Weekly Quota", "usedFraction": 1.0, "resetTime": "` + disabledClaudeWeeklyReset + `"},
			{"model": "Claude 5-Hour Quota", "usedFraction": 0.0}
		],
		"groups": [
			{
				"displayName": "Gemini Models",
				"buckets": [
					{"displayName": "Weekly Limit", "remainingFraction": 0.9959, "resetTime": "` + disabledGemWeeklyReset + `"},
					{"displayName": "Five Hour Limit", "remainingFraction": 0.9837}
				]
			},
			{
				"displayName": "Claude and GPT models",
				"buckets": [
					{"displayName": "Weekly Limit", "remainingFraction": 0.0, "resetTime": "` + disabledClaudeWeeklyReset + `"},
					{"displayName": "Five Hour Limit", "remainingFraction": 1.0}
				]
			}
		]
	}`)

	out, _, changed := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:retrieveUserQuotaSummary", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, raw)
	if !changed {
		t.Fatalf("expected retrieveUserQuotaSummary rewritten for single active account")
	}

	var parsed struct {
		QuotaSummaries []struct {
			Model        string  `json:"model"`
			UsedFraction float64 `json:"usedFraction"`
			ResetTime    string  `json:"resetTime"`
		} `json:"quotaSummaries"`
		Groups []struct {
			DisplayName string `json:"displayName"`
			Buckets     []struct {
				DisplayName       string  `json:"displayName"`
				RemainingFraction float64 `json:"remainingFraction"`
				ResetTime         string  `json:"resetTime"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}

	if parsed.Groups[0].Buckets[0].RemainingFraction != 0.5481 || parsed.Groups[0].Buckets[0].ResetTime != activeGemWeeklyReset {
		t.Fatalf("unexpected Gemini Weekly bucket: %+v", parsed.Groups[0].Buckets[0])
	}
	if parsed.Groups[0].Buckets[1].RemainingFraction != 0.2726 || parsed.Groups[0].Buckets[1].ResetTime != activeGem5hReset {
		t.Fatalf("unexpected Gemini 5h bucket: %+v", parsed.Groups[0].Buckets[1])
	}
	if parsed.Groups[1].Buckets[0].RemainingFraction != 0.50 || parsed.Groups[1].Buckets[0].ResetTime != activeClaudeWeeklyReset {
		t.Fatalf("unexpected Claude Weekly bucket: %+v", parsed.Groups[1].Buckets[0])
	}
	if parsed.Groups[1].Buckets[1].RemainingFraction != 1.0 || parsed.Groups[1].Buckets[1].ResetTime != activeClaude5hReset {
		t.Fatalf("unexpected Claude 5h bucket: %+v", parsed.Groups[1].Buckets[1])
	}

	if parsed.QuotaSummaries[0].UsedFraction != 0.4519 || parsed.QuotaSummaries[0].ResetTime != "" {
		t.Fatalf("unexpected Gemini Weekly summary: %+v", parsed.QuotaSummaries[0])
	}
	if parsed.QuotaSummaries[1].UsedFraction != 0.7274 {
		t.Fatalf("unexpected Gemini 5h summary: %+v", parsed.QuotaSummaries[1])
	}
	if parsed.QuotaSummaries[2].UsedFraction != 0.50 || parsed.QuotaSummaries[2].ResetTime != activeClaudeWeeklyReset {
		t.Fatalf("unexpected Claude Weekly summary: %+v", parsed.QuotaSummaries[2])
	}
	if parsed.QuotaSummaries[3].UsedFraction != 0.0 {
		t.Fatalf("unexpected Claude 5h summary: %+v", parsed.QuotaSummaries[3])
	}

	// 2. fetchAvailableModels 门控仍按族级最小值投影（Gemini=0.2726, Claude=0.50）
	modelsRaw := []byte(`{"models":{
		"gemini-3.5-flash":{"quotaInfo":{"remainingFraction":0.99,"resetTime":"` + disabledGemWeeklyReset + `"}},
		"claude-opus-4-5":{"quotaInfo":{"remainingFraction":0.0,"resetTime":"` + disabledClaudeWeeklyReset + `"}}
	}}`)
	modelsOut, _, modelsChanged := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, modelsRaw)
	if !modelsChanged {
		t.Fatalf("expected fetchAvailableModels rewritten")
	}
	var modelsParsed struct {
		Models map[string]struct {
			QuotaInfo struct {
				RemainingFraction float64 `json:"remainingFraction"`
			} `json:"quotaInfo"`
		} `json:"models"`
	}
	if err := json.Unmarshal(modelsOut, &modelsParsed); err != nil {
		t.Fatalf("unmarshal models failed: %v", err)
	}
	if modelsParsed.Models["gemini-3.5-flash"].QuotaInfo.RemainingFraction != 0.2726 {
		t.Fatalf("expected fetchAvailableModels gemini family min 0.2726, got %v", modelsParsed.Models["gemini-3.5-flash"].QuotaInfo.RemainingFraction)
	}
	if modelsParsed.Models["claude-opus-4-5"].QuotaInfo.RemainingFraction != 0.50 {
		t.Fatalf("expected fetchAvailableModels claude family min 0.50, got %v", modelsParsed.Models["claude-opus-4-5"].QuotaInfo.RemainingFraction)
	}
}

func TestUnlockRetrieveUserQuotaSummary_MultiAccountPerWindowAndMock(t *testing.T) {
	accMgr := account.NewManager()
	accMgr.Init(t.TempDir())
	t.Cleanup(func() { time.Sleep(150 * time.Millisecond) })
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)

	now := time.Now().UTC()
	r1w := now.Add(20 * time.Hour).Format(time.RFC3339)
	r2w := now.Add(5 * time.Hour).Format(time.RFC3339)
	r15h := now.Add(3 * time.Hour).Format(time.RFC3339)
	r25h := now.Add(1 * time.Hour).Format(time.RFC3339)
	rClaudeW := now.Add(48 * time.Hour).Format(time.RFC3339)
	rClaude5h := now.Add(4 * time.Hour).Format(time.RFC3339)

	accMgr.AddAccount(&account.Account{ID: "m1", Email: "m1@gmail.com", Provider: "antigravity", AccessToken: "ya29.m1", Enabled: true})
	accMgr.AddAccount(&account.Account{ID: "m2", Email: "m2@gmail.com", Provider: "antigravity", AccessToken: "ya29.m2", Enabled: true})
	accMgr.UpdateAccountCooldownFromQuota("m1", []account.QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit", RemainingFraction: 0.40, RemainPercent: 40, ResetTime: r1w},
		{Group: "Gemini Models", ModelID: "Five Hour Limit", RemainingFraction: 0.25, RemainPercent: 25, ResetTime: r15h},
		{Group: "Claude and GPT models", ModelID: "Weekly Limit", RemainingFraction: 0.30, RemainPercent: 30, ResetTime: rClaudeW},
		{Group: "Claude and GPT models", ModelID: "Five Hour Limit", RemainingFraction: 0.80, RemainPercent: 80, ResetTime: rClaude5h},
	})
	accMgr.UpdateAccountCooldownFromQuota("m2", []account.QuotaBucket{
		{Group: "Gemini Models", ModelID: "Weekly Limit", RemainingFraction: 0.35, RemainPercent: 35, ResetTime: r2w},
		{Group: "Gemini Models", ModelID: "Five Hour Limit", RemainingFraction: 0.15, RemainPercent: 15, ResetTime: r25h},
		{Group: "Claude and GPT models", ModelID: "Weekly Limit", RemainingFraction: 0.20, RemainPercent: 20, ResetTime: r1w},
		{Group: "Claude and GPT models", ModelID: "Five Hour Limit", RemainingFraction: 0.50, RemainPercent: 50, ResetTime: r15h},
	})

	h := newQuotaUnlockTestHandler(t, accMgr, nil)

	// 1. 429 Mock 按窗口平均值独立填充并附带最早未来 resetTime
	mockBytes := h.buildPoolAwareRetrieveUserQuotaMockResponse("/v1internal:retrieveUserQuotaSummary")
	var parsed struct {
		QuotaSummaries []struct {
			Model        string  `json:"model"`
			UsedFraction float64 `json:"usedFraction"`
		} `json:"quotaSummaries"`
		Groups []struct {
			DisplayName string `json:"displayName"`
			Buckets     []struct {
				DisplayName       string  `json:"displayName"`
				RemainingFraction float64 `json:"remainingFraction"`
				ResetTime         string  `json:"resetTime"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(mockBytes, &parsed); err != nil {
		t.Fatalf("unmarshal 429 mock failed: %v", err)
	}

	if parsed.Groups[0].Buckets[0].RemainingFraction != 0.375 || parsed.Groups[0].Buckets[0].ResetTime != r2w {
		t.Fatalf("unexpected mock Gemini Weekly: %+v", parsed.Groups[0].Buckets[0])
	}
	if parsed.Groups[0].Buckets[1].RemainingFraction != 0.20 || parsed.Groups[0].Buckets[1].ResetTime != r25h {
		t.Fatalf("unexpected mock Gemini 5h: %+v", parsed.Groups[0].Buckets[1])
	}
	if parsed.Groups[1].Buckets[0].RemainingFraction != 0.25 || parsed.Groups[1].Buckets[0].ResetTime != r1w {
		t.Fatalf("unexpected mock Claude Weekly: %+v", parsed.Groups[1].Buckets[0])
	}
	if parsed.Groups[1].Buckets[1].RemainingFraction != 0.65 || parsed.Groups[1].Buckets[1].ResetTime != r15h {
		t.Fatalf("unexpected mock Claude 5h: %+v", parsed.Groups[1].Buckets[1])
	}
	if parsed.QuotaSummaries[0].UsedFraction != 0.625 || parsed.QuotaSummaries[1].UsedFraction != 0.80 || parsed.QuotaSummaries[2].UsedFraction != 0.75 || parsed.QuotaSummaries[3].UsedFraction != 0.35 {
		t.Fatalf("unexpected mock quotaSummaries: %+v", parsed.QuotaSummaries)
	}

	// 2. 200 OK retrieveUserQuotaSummary 也按窗口平均值改写并对齐最早未来 resetTime（即使上游为 1.0）
	summaryRaw := []byte(`{"groups":[{"displayName":"Gemini Models","buckets":[{"displayName":"Weekly Limit","remainingFraction":1.0,"resetTime":"` + r1w + `"},{"displayName":"Five Hour Limit","remainingFraction":1.0}]}]}`)
	summaryOut, _, summaryChanged := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:retrieveUserQuotaSummary", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, summaryRaw)
	if !summaryChanged {
		t.Fatalf("expected 200 OK retrieveUserQuotaSummary rewritten to pool average")
	}
	var summaryParsed struct {
		Groups []struct {
			Buckets []struct {
				RemainingFraction float64 `json:"remainingFraction"`
				ResetTime         string  `json:"resetTime"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(summaryOut, &summaryParsed); err != nil {
		t.Fatalf("unmarshal summaryOut failed: %v", err)
	}
	if summaryParsed.Groups[0].Buckets[0].RemainingFraction != 0.375 || summaryParsed.Groups[0].Buckets[0].ResetTime != r2w {
		t.Fatalf("unexpected rewritten Gemini Weekly: %+v", summaryParsed.Groups[0].Buckets[0])
	}
	if summaryParsed.Groups[0].Buckets[1].RemainingFraction != 0.20 || summaryParsed.Groups[0].Buckets[1].ResetTime != r25h {
		t.Fatalf("unexpected rewritten Gemini 5h: %+v", summaryParsed.Groups[0].Buckets[1])
	}

	// 3. 未知窗口 (Daily) 回退至族级最小聚合求和 (m1: 0.25 + m2: 0.15 = 0.40)
	dailyRaw := []byte(`{"groups":[{"displayName":"Gemini Models","buckets":[{"displayName":"Daily","remainingFraction":0.05}]}]}`)
	dailyOut, _, dailyChanged := h.unlockQuotaResponseIfNeeded("aicode.googleapis.com", "/v1main/quota_status", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, dailyRaw)
	if !dailyChanged || !strings.Contains(string(dailyOut), `"remainingFraction":0.4`) {
		t.Fatalf("expected unknown Daily window fallback to family sum 0.4, got changed=%v body=%s", dailyChanged, string(dailyOut))
	}

	// 4. 真实线上回归：3 启用号 SupportedModels 仅含 claude-opus-5-5-*（不含 claude-opus-4-5），
	// 且 Weekly=0% 冷却、5h=100%（带 disabled:true）时，200 OK retrieveUserQuotaSummary 绝不能将 3p-5h 改写为 0，
	// 429 Mock 仍返回 Claude 5h=1.0 / Weekly=0.0，fetchAvailableModels 单模型门控仍压低为 0.0。
	realMgr := account.NewManager()
	realMgr.Init(t.TempDir())
	t.Cleanup(func() { time.Sleep(150 * time.Millisecond) })
	realMgr.SetActiveChannel("antigravity")
	realMgr.SetPoolMode(true)
	newModels := []string{"claude-opus-5-5-high", "claude-sonnet-5-5-high", "gemini-4-neon-high"}
	cwEarly := now.Add(49 * time.Hour).Format(time.RFC3339)
	cwLate := now.Add(76 * time.Hour).Format(time.RFC3339)
	realMgr.AddAccount(&account.Account{ID: "r1", Email: "r1@gmail.com", Provider: "antigravity", AccessToken: "ya29.r1", Enabled: true, SupportedModels: newModels})
	realMgr.AddAccount(&account.Account{ID: "r2", Email: "r2@gmail.com", Provider: "antigravity", AccessToken: "ya29.r2", Enabled: true, SupportedModels: newModels})
	realMgr.AddAccount(&account.Account{ID: "r3", Email: "r3@gmail.com", Provider: "antigravity", AccessToken: "ya29.r3", Enabled: true, SupportedModels: newModels})
	realMgr.UpdateAccountCooldownFromQuota("r1", []account.QuotaBucket{
		{Group: "Gemini Models", BucketID: "gemini-weekly", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.8341, RemainPercent: 83, ResetTime: cwLate},
		{Group: "Gemini Models", BucketID: "gemini-5h", ModelID: "Five Hour Limit Remaining", RemainingFraction: 1.0, RemainPercent: 100, ResetTime: r15h},
		{Group: "Claude and GPT models", BucketID: "3p-weekly", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: cwLate},
		{Group: "Claude and GPT models", BucketID: "3p-5h", ModelID: "Five Hour Limit Remaining", RemainingFraction: 1.0, RemainPercent: 100},
	})
	realMgr.UpdateAccountCooldownFromQuota("r2", []account.QuotaBucket{
		{Group: "Gemini Models", BucketID: "gemini-weekly", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.9050, RemainPercent: 91, ResetTime: cwEarly},
		{Group: "Gemini Models", BucketID: "gemini-5h", ModelID: "Five Hour Limit Remaining", RemainingFraction: 1.0, RemainPercent: 100, ResetTime: r25h},
		{Group: "Claude and GPT models", BucketID: "3p-weekly", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: cwEarly},
		{Group: "Claude and GPT models", BucketID: "3p-5h", ModelID: "Five Hour Limit Remaining", RemainingFraction: 1.0, RemainPercent: 100},
	})
	realMgr.UpdateAccountCooldownFromQuota("r3", []account.QuotaBucket{
		{Group: "Gemini Models", BucketID: "gemini-weekly", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.9116, RemainPercent: 91, ResetTime: cwLate},
		{Group: "Gemini Models", BucketID: "gemini-5h", ModelID: "Five Hour Limit Remaining", RemainingFraction: 0.98, RemainPercent: 98, ResetTime: r15h},
		{Group: "Claude and GPT models", BucketID: "3p-weekly", ModelID: "Weekly Limit Remaining", RemainingFraction: 0.0, RemainPercent: 0, ResetTime: cwLate},
		{Group: "Claude and GPT models", BucketID: "3p-5h", ModelID: "Five Hour Limit Remaining", RemainingFraction: 1.0, RemainPercent: 100},
	})
	realHandler := newQuotaUnlockTestHandler(t, realMgr, nil)
	realRaw := []byte(`{"groups":[{"displayName":"Gemini Models","buckets":[{"bucketId":"gemini-weekly","displayName":"Weekly Limit Remaining","remainingFraction":0.905,"resetTime":"` + cwEarly + `"},{"bucketId":"gemini-5h","displayName":"Five Hour Limit Remaining","remainingFraction":1.0,"resetTime":"` + r15h + `"}]},{"displayName":"Claude and GPT models","buckets":[{"bucketId":"3p-weekly","displayName":"Weekly Limit Remaining","remainingFraction":0,"resetTime":"` + cwEarly + `"},{"bucketId":"3p-5h","displayName":"Five Hour Limit Remaining","disabled":true,"remainingFraction":1}]}]}`)
	realOut, _, realChanged := realHandler.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:retrieveUserQuotaSummary", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, realRaw)
	if !realChanged {
		t.Fatalf("expected real summary response rewritten for gemini averages while keeping 3p-5h=1")
	}
	var realParsed struct {
		Groups []struct {
			DisplayName string `json:"displayName"`
			Buckets     []struct {
				BucketID          string  `json:"bucketId"`
				RemainingFraction float64 `json:"remainingFraction"`
				Disabled          bool    `json:"disabled"`
				ResetTime         string  `json:"resetTime"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(realOut, &realParsed); err != nil {
		t.Fatalf("unmarshal realOut failed: %v", err)
	}
	claudeBuckets := realParsed.Groups[1].Buckets
	if claudeBuckets[0].RemainingFraction != 0 || claudeBuckets[0].ResetTime != cwEarly {
		t.Fatalf("unexpected 3p-weekly bucket: %+v", claudeBuckets[0])
	}
	if claudeBuckets[1].RemainingFraction != 1 || !claudeBuckets[1].Disabled {
		t.Fatalf("expected 3p-5h kept remainingFraction=1 with disabled=true, got %+v", claudeBuckets[1])
	}
	realMock := realHandler.buildPoolAwareRetrieveUserQuotaMockResponse("/v1internal:retrieveUserQuotaSummary")
	if err := json.Unmarshal(realMock, &parsed); err != nil {
		t.Fatalf("unmarshal realMock failed: %v", err)
	}
	if parsed.Groups[1].Buckets[0].RemainingFraction != 0 || parsed.Groups[1].Buckets[0].ResetTime != cwEarly || parsed.Groups[1].Buckets[1].RemainingFraction != 1 {
		t.Fatalf("unexpected realMock Claude buckets: %+v", parsed.Groups[1].Buckets)
	}
	modelsRaw := []byte(`{"models":{"claude-opus-5-5-high":{"quotaInfo":{"remainingFraction":0.8,"resetTime":"` + cwEarly + `"}}}}`)
	modelsOut, _, modelsChanged := realHandler.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, modelsRaw)
	if !modelsChanged || !strings.Contains(string(modelsOut), `"remainingFraction":0`) {
		t.Fatalf("expected fetchAvailableModels gate to clamp claude-opus-5-5-high to 0, got changed=%v body=%s", modelsChanged, string(modelsOut))
	}
}
