package proxy

import (
	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
	"antigravity-proxy/internal/pricing"
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/stats"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGzipRequestHelpers_RoundTripAndLimit(t *testing.T) {
	plain := []byte(`{"project":"orig-proj","request":{"sessionId":-3750763034362895579,"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`)
	gz, err := compressGzip(plain)
	if err != nil {
		t.Fatalf("compressGzip failed: %v", err)
	}

	got, err := decompressGzipLimited(gz, 1024*1024)
	if err != nil {
		t.Fatalf("decompressGzipLimited failed: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("roundtrip mismatch: got %q, want %q", string(got), string(plain))
	}

	if _, err := decompressGzipLimited(gz, int64(len(plain)-1)); !errors.Is(err, errDecompressedBodyTooLarge) {
		t.Fatalf("expected errDecompressedBodyTooLarge, got %v", err)
	}

	h := http.Header{"content-encoding": []string{"gzip"}}
	if !hasGzipContentEncoding(h) {
		t.Fatalf("expected case-insensitive Content-Encoding gzip detection to succeed")
	}

	// 未发生任何改写时直接透传 rawBodyBytes
	unchanged := encodeOutboundRequestBody(gz, plain, bytes.Clone(plain), true, h.Clone())
	if !bytes.Equal(unchanged, gz) {
		t.Fatalf("expected byte-identical rawBodyBytes passthrough when payload is unchanged")
	}

	// 发生改写时重压缩，保持 Content-Encoding: gzip 与新压缩体一致
	modifiedPlain := []byte(`{"project":"pool-proj","request":{"sessionId":"-123"}}`)
	hdr := h.Clone()
	recompressed := encodeOutboundRequestBody(gz, modifiedPlain, bytes.Clone(plain), true, hdr)
	if bytes.Equal(recompressed, modifiedPlain) {
		t.Fatalf("expected modified payload to be re-compressed")
	}
	decompressed, err := decompressGzipLimited(recompressed, 1024*1024)
	if err != nil || !bytes.Equal(decompressed, modifiedPlain) {
		t.Fatalf("expected valid re-compressed payload %q, got err=%v body=%q", string(modifiedPlain), err, string(decompressed))
	}
}

func TestGzipRequestNativePassthrough_RewriteAndRetry(t *testing.T) {
	tempDir := t.TempDir()
	t.Cleanup(func() {
		netutil.ResetAllAccountTransports()
	})

	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:          "acc-gz-1",
		Email:       "gz1@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.gz-token-1",
		ProjectID:   "pool-gz-proj-1",
		Enabled:     true,
	})
	accMgr.AddAccount(&account.Account{
		ID:          "acc-gz-2",
		Email:       "gz2@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.gz-token-2",
		ProjectID:   "pool-gz-proj-2",
		Enabled:     true,
	})

	type wireCapture struct {
		encoding   string
		auth       string
		contentLen int64
		project    string
		requestID  string
		sessionID  string
	}
	var captures []wireCapture

	mockTransport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		rawWire, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read upstream req body: %v", err)
		}
		plainWire, err := decompressGzipLimited(rawWire, 10*1024*1024)
		if err != nil {
			t.Fatalf("expected upstream request body to be valid gzip (encoding=%q): %v", req.Header.Get("Content-Encoding"), err)
		}
		var parsed struct {
			Project   string `json:"project"`
			RequestID string `json:"requestId"`
			Request   struct {
				SessionID string `json:"sessionId"`
			} `json:"request"`
		}
		if err := json.Unmarshal(plainWire, &parsed); err != nil {
			t.Fatalf("unmarshal gunzipped upstream json: %v", err)
		}
		captures = append(captures, wireCapture{
			encoding:   req.Header.Get("Content-Encoding"),
			auth:       req.Header.Get("Authorization"),
			contentLen: req.ContentLength,
			project:    parsed.Project,
			requestID:  parsed.RequestID,
			sessionID:  parsed.Request.SessionID,
		})
		if len(captures) == 1 {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":429,"message":"RESOURCE_EXHAUSTED"}}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}],\"usageMetadata\":{\"promptTokenCount\":5,\"candidatesTokenCount\":1}}}\n\n")),
		}, nil
	})

	storedProjects := map[string]string{
		"gz1@example.com": "pool-gz-proj-1",
		"gz2@example.com": "pool-gz-proj-2",
	}
	h := NewProxyHandler(
		accMgr,
		session.NewRouter(),
		stats.NewTracker(pricing.NewManager()),
		stats.NewUsageTracker(pricing.NewManager()),
		stats.NewRetryErrorLogger(),
		stats.NewPacketCapturer(nil, nil, func() bool { return false }),
		func(string) {},
		nil, nil,
		func(string, string) {},
		func(email string) string { return storedProjects[email] },
		func() int { return 2 },
		func() int { return 0 },
		func() int64 { return 10 * 1024 * 1024 },
		func() int { return 5 },
		nil, nil,
	)
	h.getRetryEnabled = func() bool { return true }
	h.client = &http.Client{Transport: mockTransport}

	origReqID := "agent/11111111-2222-4333-8444-555555555555"
	rawJSON := []byte(`{"project":"ide-local-proj","requestId":"` + origReqID + `","request":{"sessionId":-3750763034362895579,"contents":[{"role":"user","parts":[{"text":"hello gzip"}]}]}}`)
	gzBody, err := compressGzip(rawJSON)
	if err != nil {
		t.Fatalf("compress request payload failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(gzBody))
	req.Host = "daily-cloudcode-pa.googleapis.com"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Authorization", "Bearer ya29.ide-local-user")
	req.Header.Set("User-Agent", "antigravity/hub/2.37.0 (aidev_client; os_type=windows; arch=amd64; cl=1033035865)")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK after retry, got %d body=%s", rec.Code, rec.Body.String())
	}
	if len(captures) != 2 {
		t.Fatalf("expected 2 upstream attempts (429 -> retry), got %d", len(captures))
	}
	if captures[0].encoding != "gzip" || captures[1].encoding != "gzip" {
		t.Fatalf("expected Content-Encoding: gzip preserved on both attempts, got %q and %q", captures[0].encoding, captures[1].encoding)
	}
	if captures[0].auth == captures[1].auth || captures[0].project == captures[1].project {
		t.Fatalf("expected retry to switch account and project, got attempt0=%+v attempt1=%+v", captures[0], captures[1])
	}
	if captures[0].project != "pool-gz-proj-1" && captures[0].project != "pool-gz-proj-2" {
		t.Fatalf("expected rewritten project ID on attempt 0, got %q", captures[0].project)
	}
	if captures[0].sessionID == captures[1].sessionID {
		t.Fatalf("expected distinct derived sessionId per pool account, got %q", captures[0].sessionID)
	}
	if captures[1].requestID == origReqID || !strings.HasPrefix(captures[1].requestID, "agent/") {
		t.Fatalf("expected retry attempt 1 to regenerate fresh UUIDv4 requestId, got %q", captures[1].requestID)
	}
}

func TestClaimBankedQuotaResetGuard(t *testing.T) {
	tempDir := t.TempDir()
	t.Cleanup(func() {
		netutil.ResetAllAccountTransports()
	})

	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetActiveChannel("antigravity")
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:          "acc-banked-1",
		Email:       "banked1@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.pool-banked-token",
		ProjectID:   "banked-proj-1",
		Enabled:     true,
	})

	upstreamHits := 0
	var lastAuth string
	mockTransport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		upstreamHits++
		lastAuth = req.Header.Get("Authorization")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"quotaSummary":{}}`)),
		}, nil
	})

	h := NewProxyHandler(
		accMgr,
		session.NewRouter(),
		stats.NewTracker(pricing.NewManager()),
		stats.NewUsageTracker(pricing.NewManager()),
		stats.NewRetryErrorLogger(),
		stats.NewPacketCapturer(nil, nil, func() bool { return false }),
		func(string) {},
		nil, nil,
		func(string, string) {},
		func(string) string { return "banked-proj-1" },
		func() int { return 0 },
		func() int { return 0 },
		func() int64 { return 10 * 1024 * 1024 },
		func() int { return 5 },
		nil, nil,
	)
	h.client = &http.Client{Transport: mockTransport}

	// 1. 免登录态拦截 claimBankedQuotaReset，不触发上游
	unauthReq := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:claimBankedQuotaReset", strings.NewReader(`{"resetId":"r1"}`))
	unauthReq.Host = "daily-cloudcode-pa.googleapis.com"
	unauthReq.Header.Set("Authorization", "Bearer mock-token")
	unauthRec := httptest.NewRecorder()
	h.ServeHTTP(unauthRec, unauthReq)

	if unauthRec.Code != http.StatusOK || strings.TrimSpace(unauthRec.Body.String()) != "{}" {
		t.Fatalf("expected local {} 200 OK for unauth claimBankedQuotaReset, got code=%d body=%q", unauthRec.Code, unauthRec.Body.String())
	}
	if upstreamHits != 0 {
		t.Fatalf("expected 0 upstream hits for unauth claimBankedQuotaReset, got %d", upstreamHits)
	}

	// 2. 已登录真实 Google Token 直连透传自身凭证，不被号池切号抢领
	authReq := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:claimBankedQuotaReset", strings.NewReader(`{"resetId":"r1"}`))
	authReq.Host = "daily-cloudcode-pa.googleapis.com"
	authReq.Header.Set("Authorization", "Bearer ya29.ide-real-user-token")
	authRec := httptest.NewRecorder()
	h.ServeHTTP(authRec, authReq)

	if authRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for authed claimBankedQuotaReset, got %d", authRec.Code)
	}
	if upstreamHits != 1 || lastAuth != "Bearer ya29.ide-real-user-token" {
		t.Fatalf("expected direct passthrough of user token, got hits=%d auth=%q", upstreamHits, lastAuth)
	}
}
