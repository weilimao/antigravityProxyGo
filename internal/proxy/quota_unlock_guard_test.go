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
	if parsed.Models["gemini-2.5-pro"].QuotaInfo.RemainingFraction != 0.75 {
		t.Fatalf("expected non-zero model quota 0.75 preserved, got %v", parsed.Models["gemini-2.5-pro"].QuotaInfo.RemainingFraction)
	}

	// 2. 模型全部仍有额度时不做改写（零开销原样返回）
	allOk := []byte(`{"models":{"gemini-2.5-pro":{"quotaInfo":{"remainingFraction":0.6}}}}`)
	_, _, changedOk := h.unlockQuotaResponseIfNeeded("daily-cloudcode-pa.googleapis.com", "/v1internal:fetchAvailableModels", http.StatusOK, map[string][]string{"Content-Type": {"application/json"}}, allOk)
	if changedOk {
		t.Fatalf("expected no rewrite when all models already have remainingFraction > 0")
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
