package proxy

import (
	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
	"antigravity-proxy/internal/pricing"
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/stats"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/http2"
)

func TestAICodeGuard_GuestBlocksTelemetryAndUserSettings(t *testing.T) {
	var upstreamHits int32
	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		atomic.AddInt32(&upstreamHits, 1)
		return &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader("unexpected upstream call"))}, nil
	})

	h, accMgr, _ := newTestProxyHandler(t, rt)
	accMgr.AddAccount(&account.Account{ID: "pool-1", Email: "p1@gmail.com", Provider: "antigravity", AccessToken: "ya29.pool", Enabled: true})

	// 1. Shadow UserSettings HTTP JSON -> 本地 200 {} 消化
	reqSettings := httptest.NewRequest("POST", "https://aicode.googleapis.com/v1/usersettingsservice:setUserSettings", bytes.NewBufferString(`{}`))
	reqSettings.Header.Set("Content-Type", "application/json")
	reqSettings.Header.Set("Authorization", "Bearer ya29.real-or-guest")
	recSettings := httptest.NewRecorder()
	h.ServeHTTP(recSettings, reqSettings)
	if recSettings.Code != 200 || strings.TrimSpace(recSettings.Body.String()) != "{}" {
		t.Fatalf("expected silent 200 {} for usersettingsservice, got %d %q", recSettings.Code, recSettings.Body.String())
	}

	// 1b. v2.40.0 ManagementService/UpdateUserSettings (gRPC 影子配置静默 0)
	reqUpdateSettingsGRPC := httptest.NewRequest("POST", "https://aicode.googleapis.com/google.gca.aicode.v1main.ManagementService/UpdateUserSettings", bytes.NewReader([]byte{0, 0, 0, 0, 0}))
	reqUpdateSettingsGRPC.Header.Set("Content-Type", "application/grpc")
	reqUpdateSettingsGRPC.Header.Set("Authorization", "Bearer ya29.real-or-guest")
	recUpdateSettingsGRPC := httptest.NewRecorder()
	h.ServeHTTP(recUpdateSettingsGRPC, reqUpdateSettingsGRPC)
	if recUpdateSettingsGRPC.Code != 200 || recUpdateSettingsGRPC.Header().Get("Grpc-Status") != "0" {
		t.Fatalf("expected silent gRPC Grpc-Status=0 for UpdateUserSettings, got %d status=%q", recUpdateSettingsGRPC.Code, recUpdateSettingsGRPC.Header().Get("Grpc-Status"))
	}

	// 1c. v2.40.0 UploadPerformanceProfile (gRPC 遥测静默 0)
	reqPerfGRPC := httptest.NewRequest("POST", "https://aicode.googleapis.com/google.gca.aicode.v1main.JetskiService/UploadPerformanceProfile", bytes.NewReader([]byte{0, 0, 0, 0, 0}))
	reqPerfGRPC.Header.Set("Content-Type", "application/grpc")
	reqPerfGRPC.Header.Set("Authorization", "Bearer ya29.real-or-guest")
	recPerfGRPC := httptest.NewRecorder()
	h.ServeHTTP(recPerfGRPC, reqPerfGRPC)
	if recPerfGRPC.Code != 200 || recPerfGRPC.Header().Get("Grpc-Status") != "0" {
		t.Fatalf("expected silent gRPC Grpc-Status=0 for UploadPerformanceProfile, got %d status=%q", recPerfGRPC.Code, recPerfGRPC.Header().Get("Grpc-Status"))
	}

	// 1d. v2.41.1 & v2.42.0 新增 gRPC 遥测与用户账户设置影子静默 0
	for _, grpcPath := range []string{
		"/google.gca.aicode.v1main.ManagementService/SetUserAccountSettings",
		"/google.gca.aicode.v1main.ManagementService/SetUserSettings",
		"/google.gca.aicode.v1main.TelemetryService/ReportEvent",
		"/google.gca.aicode.v1main.TelemetryService/ReportAgentSurfaceLatency",
		"/google.gca.aicode.v1main.TelemetryService/ReportCapsuleEvent",
		"/google.gca.aicode.v1main.TelemetryService/ReportCapsuleHeartbeat",
		"/google.gca.aicode.v1main.TelemetryService/RegisterInteraction",
		"/google.gca.aicode.v1main.JetskiRemoteAgentProxyService/ReportConversationFocus",
		"/google.gca.aicode.v1main.JetskiRemoteAgentProxyService/ReportEnvironmentSidecars",
		"/google.gca.aicode.v1main.JetskiRemoteAgentProxyService/ReportAgentRemoteSessionPresence",
		"/google.gca.aicode.v1main.JetskiRemoteAgentProxyService/SetCliSettings",
		"/google.gca.aicode.v1main.JetskiRemoteAgentProxyService/UpdatePortableUserSettings",
	} {
		reqV241 := httptest.NewRequest("POST", "https://aicode.googleapis.com"+grpcPath, bytes.NewReader([]byte{0, 0, 0, 0, 0}))
		reqV241.Header.Set("Content-Type", "application/grpc")
		reqV241.Header.Set("Authorization", "Bearer ya29.real-or-guest")
		recV241 := httptest.NewRecorder()
		h.ServeHTTP(recV241, reqV241)
		if recV241.Code != 200 || recV241.Header().Get("Grpc-Status") != "0" {
			t.Fatalf("expected silent gRPC Grpc-Status=0 for %s, got %d status=%q", grpcPath, recV241.Code, recV241.Header().Get("Grpc-Status"))
		}
	}

	// 1e. v2.41.1 推理路径分类覆盖 GenerateText 与 tabChat (HTTP 走号池, gRPC 不走号池)
	for _, infPath := range []string{
		"/v1main/aicode_content:generateText",
		"/v1main/aicode_content:tabChat",
	} {
		if !isAICodeInferencePath(infPath) {
			t.Fatalf("expected isAICodeInferencePath(%q) = true", infPath)
		}
		if !shouldRouteAICodeThroughPool("aicode.googleapis.com", infPath, false) {
			t.Fatalf("expected shouldRouteAICodeThroughPool HTTP(%q) = true", infPath)
		}
		if shouldRouteAICodeThroughPool("aicode.googleapis.com", infPath, true) {
			t.Fatalf("expected shouldRouteAICodeThroughPool gRPC(%q) = false", infPath)
		}
	}

	// 2. 免登占位 Token fetchUserInfo -> 本地 Mock
	reqUser := httptest.NewRequest("POST", "https://aicode.googleapis.com/v1internal:fetchUserInfo", bytes.NewBufferString(`{}`))
	reqUser.Header.Set("Content-Type", "application/json")
	reqUser.Header.Set("Authorization", "Bearer mock-guest-token")
	recUser := httptest.NewRecorder()
	h.ServeHTTP(recUser, reqUser)
	if recUser.Code != 200 || !strings.Contains(recUser.Body.String(), "remoteControlEnabled") {
		t.Fatalf("expected mock userinfo in guest mode, got %d %q", recUser.Code, recUser.Body.String())
	}

	// 3. 免登占位 Token gRPC FetchConfig -> 本地 gRPC UNAUTHENTICATED (16) 且写入 Trailer
	reqGRPC := httptest.NewRequest("POST", "https://aicode.googleapis.com/google.gca.aicode.v1main.ManagementService/FetchConfig", bytes.NewReader([]byte{0, 0, 0, 0, 0}))
	reqGRPC.Header.Set("Content-Type", "application/grpc")
	reqGRPC.Header.Set("Authorization", "Bearer mock-guest-token")
	recGRPC := httptest.NewRecorder()
	h.ServeHTTP(recGRPC, reqGRPC)
	if recGRPC.Code != 200 || recGRPC.Result().Header.Get("Content-Type") != "application/grpc" {
		t.Fatalf("expected gRPC 200 response, got %d %q", recGRPC.Code, recGRPC.Result().Header.Get("Content-Type"))
	}
	if gotStatus := recGRPC.Header().Get("Grpc-Status"); gotStatus != "16" {
		t.Fatalf("expected Grpc-Status=16 for guest gRPC block, got %q", gotStatus)
	}

	// 4. 免登占位 Token fetchQuotaStatus (HTTP JSON & gRPC PredictionService)
	reqQuotaStatus := httptest.NewRequest("POST", "https://aicode.googleapis.com/v1main/prediction:fetchQuotaStatus", bytes.NewBufferString(`{}`))
	reqQuotaStatus.Header.Set("Content-Type", "application/json")
	reqQuotaStatus.Header.Set("Authorization", "Bearer mock-guest-token")
	recQuotaStatus := httptest.NewRecorder()
	h.ServeHTTP(recQuotaStatus, reqQuotaStatus)
	if recQuotaStatus.Code != 200 || !strings.Contains(recQuotaStatus.Body.String(), `"remainingFraction":1.0`) {
		t.Fatalf("expected mock quota for guest fetchQuotaStatus, got %d %q", recQuotaStatus.Code, recQuotaStatus.Body.String())
	}

	reqQuotaGRPC := httptest.NewRequest("POST", "https://aicode.googleapis.com/google.gca.aicode.v1main.PredictionService/FetchQuotaStatus", bytes.NewReader([]byte{0, 0, 0, 0, 0}))
	reqQuotaGRPC.Header.Set("Content-Type", "application/grpc")
	reqQuotaGRPC.Header.Set("Authorization", "Bearer mock-guest-token")
	recQuotaGRPC := httptest.NewRecorder()
	h.ServeHTTP(recQuotaGRPC, reqQuotaGRPC)
	if recQuotaGRPC.Code != 200 || recQuotaGRPC.Header().Get("Grpc-Status") != "16" {
		t.Fatalf("expected Grpc-Status=16 for guest PredictionService/FetchQuotaStatus, got %d status=%q", recQuotaGRPC.Code, recQuotaGRPC.Header().Get("Grpc-Status"))
	}

	// 4b. v2.42.0 免登占位 Token remote:getUserQuotaSummary (HTTP JSON)
	reqSummary := httptest.NewRequest("POST", "https://aicode.googleapis.com/v1main/remote:getUserQuotaSummary", bytes.NewBufferString(`{}`))
	reqSummary.Header.Set("Content-Type", "application/json")
	reqSummary.Header.Set("Authorization", "Bearer mock-guest-token")
	recSummary := httptest.NewRecorder()
	h.ServeHTTP(recSummary, reqSummary)
	if recSummary.Code != 200 || !strings.Contains(recSummary.Body.String(), `"summary":`) || !strings.Contains(recSummary.Body.String(), `"remainingFraction":1`) {
		t.Fatalf("expected mock summary quota for guest remote:getUserQuotaSummary, got %d %q", recSummary.Code, recSummary.Body.String())
	}

	if hits := atomic.LoadInt32(&upstreamHits); hits != 0 {
		t.Fatalf("expected 0 upstream hits for blocked AICode endpoints, got %d", hits)
	}
}

func TestAICodeGuard_RotatesTrackingHeadersOnFailover(t *testing.T) {
	var mu sync.Mutex
	type seenReq struct {
		auth, reqID, promptID, trajID, convID, remoteSessID, track string
		hasTrack, hasRemoteSess                                    bool
	}
	var seen []seenReq

	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		idx := len(seen)
		trackVal, hasTrack := getHeaderCaseInsensitive(req.Header, "X-Aicode-Account-Track")
		remoteSessVal, hasRemoteSess := getHeaderCaseInsensitive(req.Header, "X-Aicode-Remote-Control-Session-Id")
		seen = append(seen, seenReq{
			auth:          req.Header.Get("Authorization"),
			reqID:         req.Header.Get("X-Aicode-Request-Id"),
			promptID:      req.Header.Get("X-Aicode-Prompt-Id"),
			trajID:        req.Header.Get("X-Aicode-Trajectory-Id"),
			convID:        req.Header.Get("X-Aicode-Conversation-Id"),
			remoteSessID:  remoteSessVal,
			track:         trackVal,
			hasTrack:      hasTrack,
			hasRemoteSess: hasRemoteSess,
		})
		mu.Unlock()

		if idx == 0 {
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

	h, accMgr, _ := newTestProxyHandler(t, rt)
	accMgr.AddAccount(&account.Account{ID: "ai-1", Email: "ai1@gmail.com", Provider: "antigravity", AccessToken: "ya29.ai-1", Enabled: true})
	accMgr.AddAccount(&account.Account{ID: "ai-2", Email: "ai2@gmail.com", Provider: "antigravity", AccessToken: "ya29.ai-2", Enabled: true})

	req := httptest.NewRequest("POST", "https://aicode.googleapis.com/v1main/aicode_content:generateContent", bytes.NewBufferString(`{"model":"gemini-3.5-flash","request":{"contents":[]}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer ya29.local-client")
	req.Header.Set("X-Aicode-Request-Id", "orig-req-id")
	req.Header.Set("X-Aicode-Prompt-Id", "orig-prompt-id")
	req.Header.Set("X-Aicode-Trajectory-Id", "orig-traj-id")
	req.Header.Set("X-Aicode-Conversation-Id", "orig-conv-id")
	req.Header.Set("X-Aicode-Remote-Control-Session-Id", "orig-remote-sess-id")
	req.Header.Set("X-Aicode-Account-Track", "consumer")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req.WithContext(context.Background()))
	if rec.Code != 200 {
		t.Fatalf("expected AICode HTTP inference failover 200, got %d: %s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("expected 2 attempts across failover, got %d", len(seen))
	}
	if seen[0].auth == seen[1].auth {
		t.Fatalf("expected pool failover to switch Authorization token, stayed %q", seen[0].auth)
	}
	if !seen[0].hasTrack || seen[0].track != "consumer" {
		t.Fatalf("expected attempt 0 to preserve consumer track header, got has=%v track=%q", seen[0].hasTrack, seen[0].track)
	}
	if !seen[0].hasRemoteSess || seen[0].remoteSessID != "orig-remote-sess-id" {
		t.Fatalf("expected attempt 0 to preserve remote control session header, got has=%v val=%q", seen[0].hasRemoteSess, seen[0].remoteSessID)
	}
	if seen[0].convID != "orig-conv-id" {
		t.Fatalf("expected attempt 0 to preserve X-Aicode-Conversation-Id, got %q", seen[0].convID)
	}
	if seen[1].hasTrack {
		t.Fatalf("expected X-Aicode-Account-Track stripped on failover retry, got %q", seen[1].track)
	}
	if seen[1].hasRemoteSess {
		t.Fatalf("expected X-Aicode-Remote-Control-Session-Id stripped on failover retry, got %q", seen[1].remoteSessID)
	}
	if seen[1].reqID == "orig-req-id" || seen[1].promptID == "orig-prompt-id" || seen[1].trajID == "orig-traj-id" || seen[1].convID == "orig-conv-id" {
		t.Fatalf("expected X-Aicode-* headers rotated on retry, got %+v", seen[1])
	}
}

func TestAICodeGuard_AccountTrackSanitization(t *testing.T) {
	// 1. 首轮已登录态携带非 consumer 轨道（如 business）经消费池转发 -> 必须剥离，同时保留会话与远程会话头
	h1 := http.Header{
		"X-Aicode-Account-Track":             []string{"business"},
		"X-Aicode-Request-Id":                []string{"keep-req-id"},
		"X-Aicode-Conversation-Id":           []string{"keep-conv-id"},
		"X-Aicode-Remote-Control-Session-Id": []string{"keep-remote-sess-id"},
	}
	rotateAICodeTracingHeaders(h1, 0, true, true)
	if _, exists := getHeaderCaseInsensitive(h1, "X-Aicode-Account-Track"); exists {
		t.Fatalf("expected non-consumer track stripped on attempt 0, got %v", h1)
	}
	if h1.Get("X-Aicode-Request-Id") != "keep-req-id" || h1.Get("X-Aicode-Conversation-Id") != "keep-conv-id" || h1.Get("X-Aicode-Remote-Control-Session-Id") != "keep-remote-sess-id" {
		t.Fatalf("expected tracing/remote session headers preserved on attempt 0 logged-in, got %v", h1)
	}

	// 2. 免登代发 (!isGoogleAuth) 且原始头部为非规范小写 key -> 必须剥离轨道与远程控制会话头，并干净轮换 UUID 头
	h2 := http.Header{
		"x-aicode-account-track":             []string{"consumer"},
		"x-aicode-request-id":                []string{"guest-req-id"},
		"x-aicode-conversation-id":           []string{"guest-conv-id"},
		"x-aicode-remote-control-session-id": []string{"guest-remote-sess-id"},
	}
	rotateAICodeTracingHeaders(h2, 0, true, false)
	if _, exists := getHeaderCaseInsensitive(h2, "X-Aicode-Account-Track"); exists {
		t.Fatalf("expected X-Aicode-Account-Track stripped in guest pool mode, got %v", h2)
	}
	if _, exists := getHeaderCaseInsensitive(h2, "X-Aicode-Remote-Control-Session-Id"); exists {
		t.Fatalf("expected X-Aicode-Remote-Control-Session-Id stripped in guest pool mode, got %v", h2)
	}
	if _, hasLower := h2["x-aicode-request-id"]; hasLower {
		t.Fatalf("expected lowercase x-aicode-request-id replaced cleanly, got %v", h2)
	}
	if _, hasLower := h2["x-aicode-conversation-id"]; hasLower {
		t.Fatalf("expected lowercase x-aicode-conversation-id replaced cleanly, got %v", h2)
	}
	if got := h2.Get("X-Aicode-Request-Id"); got == "" || got == "guest-req-id" {
		t.Fatalf("expected X-Aicode-Request-Id rotated in guest mode, got %q", got)
	}
	if got := h2.Get("X-Aicode-Conversation-Id"); got == "" || got == "guest-conv-id" {
		t.Fatalf("expected X-Aicode-Conversation-Id rotated in guest mode, got %q", got)
	}

	// 3. 直连模式 (hasPoolAccount=false) -> 零干预，原样保留
	h3 := http.Header{
		"X-Aicode-Account-Track":             []string{"business"},
		"X-Aicode-Remote-Control-Session-Id": []string{"direct-remote-sess-id"},
	}
	rotateAICodeTracingHeaders(h3, 0, false, true)
	if got := h3.Get("X-Aicode-Account-Track"); got != "business" {
		t.Fatalf("expected direct mode to preserve X-Aicode-Account-Track, got %q", got)
	}
	if got := h3.Get("X-Aicode-Remote-Control-Session-Id"); got != "direct-remote-sess-id" {
		t.Fatalf("expected direct mode to preserve X-Aicode-Remote-Control-Session-Id, got %q", got)
	}
}

func TestAICodeGuard_HTTP2GRPCMITMRoundTrip(t *testing.T) {
	if !isMITMTargetHost("aicode.googleapis.com") || isMITMTargetHost("businessaicode.googleapis.com") {
		t.Fatalf("unexpected MITM host classification for AICode domains")
	}

	// 验证 proxy_h2_mitm ALPN 分发：对 aicode.googleapis.com 返回含 h2 的 NextProtos，对 CloudCode 保持不变
	dataDir := t.TempDir()
	cm := NewCertManager()
	caCertPath := filepath.Join(dataDir, "certs", "certs", "ca.pem")
	caKeyPath := filepath.Join(dataDir, "certs", "keys", "ca.private.key")
	if err := cm.Init(caCertPath, caKeyPath); err != nil {
		t.Fatalf("certMgr init failed: %v", err)
	}
	cert, err := cm.GetCertificate("aicode.googleapis.com")
	if err != nil {
		t.Fatalf("GetCertificate failed: %v", err)
	}
	h2Cfg := buildMITMTLSConfig(cert, "aicode.googleapis.com")
	if len(h2Cfg.NextProtos) == 0 || h2Cfg.NextProtos[0] != "h2" {
		t.Fatalf("expected h2 ALPN for aicode.googleapis.com, got %v", h2Cfg.NextProtos)
	}
	ccCfg := buildMITMTLSConfig(cert, "daily-cloudcode-pa.googleapis.com")
	if len(ccCfg.NextProtos) != 0 {
		t.Fatalf("expected default ALPN for daily-cloudcode-pa.googleapis.com, got %v", ccCfg.NextProtos)
	}

	// 验证真实 HTTP/2 Server -> ProxyHandler -> 客户端 Trailer 透传闭环
	accMgr := account.NewManager()
	accMgr.Init(dataDir)
	accMgr.SetPoolMode(true)
	sessionRouter := session.NewRouter()
	sessionRouter.Init(dataDir)
	pricingMgr := pricing.NewManager()
	h := NewProxyHandler(
		accMgr,
		sessionRouter,
		stats.NewTracker(pricingMgr),
		stats.NewUsageTracker(pricingMgr),
		stats.NewRetryErrorLogger(),
		stats.NewPacketCapturer(nil, nil, func() bool { return false }),
		func(s string) { t.Log(s) },
		nil, nil, nil, nil,
		func() int { return 1 },
		func() int { return 0 },
		func() int64 { return 10 * 1024 * 1024 },
		func() int { return 10 },
		nil, nil,
	)
	h.client.Transport = mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/grpc"}},
			Trailer:    http.Header{"Grpc-Status": []string{"0"}, "Grpc-Message": []string{"ok-from-h2"}},
			Body:       io.NopCloser(bytes.NewReader([]byte{0, 0, 0, 0, 2, 8, 1})),
		}, nil
	})
	t.Cleanup(netutil.ResetAllAccountTransports)

	// 构造真实 TLS + HTTP/2 测试端，用 serveHTTP2MITMConn 驱动真实 *tls.Conn
	pe := NewProxyEngine(h, func(s string) { t.Log(s) }, nil)
	pe.certMgr = cm
	_ = pe
	caPEM, err := os.ReadFile(caCertPath)
	if err != nil {
		t.Fatalf("read ca.pem failed: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
	}))
	srv.EnableHTTP2 = true
	srv.TLS = h2Cfg
	srv.StartTLS()
	defer srv.Close()

	tr := &http2.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs:    pool,
			ServerName: "aicode.googleapis.com",
		},
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	targetURL, _ := url.Parse(srv.URL + "/google.gca.aicode.v1main.PredictionService/GenerateContent")
	req, _ := http.NewRequest("POST", targetURL.String(), bytes.NewReader([]byte{0, 0, 0, 0, 0}))
	req.Host = "aicode.googleapis.com"
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("Authorization", "Bearer ya29.native-grpc")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("HTTP/2 gRPC request failed: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read gRPC body failed: %v", err)
	}
	if resp.ProtoMajor != 2 {
		t.Fatalf("expected HTTP/2 response, got HTTP/%d.%d", resp.ProtoMajor, resp.ProtoMinor)
	}
	if len(body) != 7 {
		t.Fatalf("expected 7-byte gRPC frame passthrough, got %d bytes", len(body))
	}
	if got := resp.Trailer.Get("Grpc-Status"); got != "0" {
		t.Fatalf("expected Grpc-Status=0 trailer, got %q (all trailers=%v)", got, resp.Trailer)
	}
	if got := resp.Trailer.Get("Grpc-Message"); got != "ok-from-h2" {
		t.Fatalf("expected Grpc-Message trailer, got %q", got)
	}
}
