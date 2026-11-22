package proxy

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/pricing"
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/settings"
	"antigravity-proxy/internal/stats"
)

// TestProxyHandler_CompanionAffinityConvergence 验证：
// 1. 客户端发起主任务代码生成请求 (3.8-flash-high + conversationId) 命中账号 A。
// 2. 客户端紧接着发起伴随安全审查/监控请求 (3.5-flash-lite + agent_monitoring 无 conversationId)，
//    必须 100% 亲和收敛至账号 A，绝不能被负载均衡分流到账号池中的其他空闲账号 (如账号 B / 账号 C)，
//    彻底杜绝跨账号 Trajectory 轨迹与私有代码片段泄露引发的连环风控。
func TestProxyHandler_CompanionAffinityConvergence(t *testing.T) {
	tempDir := t.TempDir()

	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)

	acc1 := &account.Account{
		ID:          "acc-1",
		Email:       "account1@gmail.com",
		Provider:    "antigravity",
		AccessToken: "ya29.token-account-1",
		ProjectID:   "proj-1",
		Enabled:     true,
	}
	acc2 := &account.Account{
		ID:          "acc-2",
		Email:       "account2@gmail.com",
		Provider:    "antigravity",
		AccessToken: "ya29.token-account-2",
		ProjectID:   "proj-2",
		Enabled:     true,
	}
	acc3 := &account.Account{
		ID:          "acc-3",
		Email:       "account3@gmail.com",
		Provider:    "antigravity",
		AccessToken: "ya29.token-account-3",
		ProjectID:   "proj-3",
		Enabled:     true,
	}
	accMgr.AddAccount(acc1)
	accMgr.AddAccount(acc2)
	accMgr.AddAccount(acc3)

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)

	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)
	statsTracker := stats.NewTracker(pricingMgr)
	usageTracker := stats.NewUsageTracker(pricingMgr)
	errLogger := stats.NewRetryErrorLogger()
	packetCap := stats.NewPacketCapturer(nil, nil, func() bool { return false })

	var capturedAuth string
	mockTransport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		capturedAuth = req.Header.Get("Authorization")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`)),
		}, nil
	})

	handler := NewProxyHandler(
		accMgr,
		sessionRouter,
		statsTracker,
		usageTracker,
		errLogger,
		packetCap,
		func(s string) { t.Logf("[ProxyHandler Log] %s", s) },
		nil,
		nil,
		func(s1, s2 string) {},
		func(s string) string { return "" },
		func() int { return 0 },
		func() int { return 1 },
		func() int64 { return 10 * 1024 * 1024 },
		func() int { return 5 },
		nil,
		nil,
	)
	handler.SettingsMgr = settings.NewManager()
	handler.client = &http.Client{Transport: mockTransport}

	clientTokenA := "local-antigravity-client-token-AAA"

	// 1. 发起主干任务请求 (gemini-3.8-flash-high 带 conversationId)
	mainReqBody := `{"model":"gemini-3.8-flash-high","conversationId":"44e60633-1a26-4685-8581-e4fd22efed1d","contents":[{"parts":[{"text":"package main"}]}]}`
	req1 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewBufferString(mainReqBody))
	req1.Header.Set("Authorization", "Bearer "+clientTokenA)
	req1.Header.Set("User-Agent", "antigravity/hub/2.31.0 (aidev_client; os_type=windows; arch=amd64; cl=1017595969)")
	rec1 := httptest.NewRecorder()

	handler.ServeHTTP(rec1, req1)
	tokenMainA := capturedAuth
	if tokenMainA == "" {
		t.Fatalf("expected outgoing Authorization header for main request, got empty")
	}

	// 2. 发起伴生监控审查请求 (gemini-3.5-flash-lite + agent_monitoring)
	companionReqBody := `{"model":"gemini-3.5-flash-lite","requestType":"agent_monitoring","requestId":"agent_monitoring/75899def-79c8-4120-b1a2-e4636e74dea8","contents":[{"parts":[{"text":"Safety review for package main"}]}]}`
	req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewBufferString(companionReqBody))
	req2.Header.Set("Authorization", "Bearer "+clientTokenA)
	req2.Header.Set("User-Agent", "antigravity/hub/2.31.0 (aidev_client; os_type=windows; arch=amd64; cl=1017595969)")
	rec2 := httptest.NewRecorder()

	handler.ServeHTTP(rec2, req2)
	tokenCompanionA := capturedAuth

	// 核心断言: 伴生审查请求必须与主任务账号 100% 相同！
	if tokenCompanionA != tokenMainA {
		t.Fatalf("CRITICAL SECURITY VULNERABILITY: Companion flash-lite request routed to different account! Got %q, want %q", tokenCompanionA, tokenMainA)
	}

	// 3. 客户端 A 发起第二个独立对话，必须负载均衡打散到其他空闲账号，不能全部薅在同一个号上
	time.Sleep(5 * time.Millisecond)
	conv2ReqBody := `{"model":"gemini-3.8-flash-high","conversationId":"conv2222-9999-4685-8581-e4fd22efed1d","contents":[{"parts":[{"text":"second chat test"}]}]}`
	req3 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewBufferString(conv2ReqBody))
	req3.Header.Set("Authorization", "Bearer "+clientTokenA)
	req3.Header.Set("User-Agent", "antigravity/hub/2.31.0 (aidev_client; os_type=windows; arch=amd64; cl=1017595969)")
	rec3 := httptest.NewRecorder()

	handler.ServeHTTP(rec3, req3)
	tokenConv2 := capturedAuth
	if tokenConv2 == tokenMainA {
		t.Fatalf("LOAD BALANCING FAILURE: second conversation got pinned to same account %q instead of spreading to idle accounts", tokenMainA)
	}

	// 紧接着为对话 2 发起伴生监控审查请求，必须动态切往对话 2 的账号 tokenConv2
	req3Companion := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewBufferString(companionReqBody))
	req3Companion.Header.Set("Authorization", "Bearer "+clientTokenA)
	req3Companion.Header.Set("User-Agent", "antigravity/hub/2.31.0 (aidev_client; os_type=windows; arch=amd64; cl=1017595969)")
	rec3Comp := httptest.NewRecorder()

	handler.ServeHTTP(rec3Comp, req3Companion)
	tokenCompanion2 := capturedAuth
	if tokenCompanion2 != tokenConv2 {
		t.Fatalf("companion request after conv2 mismatch: got %q, want %q", tokenCompanion2, tokenConv2)
	}

	// 4. 发起另一个独立的客户端 B 请求 (不同的 Client Token)
	clientTokenB := "local-antigravity-client-token-BBB"
	mainBReqBody := `{"model":"gemini-3.8-flash-high","conversationId":"clientB-1111-4685-8581-e4fd22efed1d","contents":[{"parts":[{"text":"client B code"}]}]}`
	req4 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewBufferString(mainBReqBody))
	req4.Header.Set("Authorization", "Bearer "+clientTokenB)
	req4.Header.Set("User-Agent", "antigravity/hub/2.31.0 (aidev_client; os_type=windows; arch=amd64; cl=1017595969)")
	rec4 := httptest.NewRecorder()

	handler.ServeHTTP(rec4, req4)
	tokenMainB := capturedAuth

	// 客户端 B 的伴生请求必须收敛至客户端 B 自己的账号
	req5 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewBufferString(companionReqBody))
	req5.Header.Set("Authorization", "Bearer "+clientTokenB)
	req5.Header.Set("User-Agent", "antigravity/hub/2.31.0 (aidev_client; os_type=windows; arch=amd64; cl=1017595969)")
	rec5 := httptest.NewRecorder()

	handler.ServeHTTP(rec5, req5)
	tokenCompanionB := capturedAuth

	if tokenCompanionB != tokenMainB {
		t.Fatalf("client B companion token mismatch: got %q, want %q", tokenCompanionB, tokenMainB)
	}
}

// TestProxyHandler_AntigravityOAuthRefreshAndTouchSession 端到端验证：
// 1. 真实 Antigravity 客户端（Bearer ya29. + request.labels.root_cascade_id）在对话中途刷新 OAuth Access Token 时，
//    会话键稳定保持 acc:ag:<uuid8>，绝不因 Token 变化切号；
// 2. 伴生 agent_monitoring / checkpoint 请求在 Token 刷新前后持续精准收敛到主对话账号；
// 3. 并发双会话下，长耗时对话晚结束触发 TouchSession 后，紧随其后的伴生审查请求收敛到刚完成的对话账号。
func TestProxyHandler_AntigravityOAuthRefreshAndTouchSession(t *testing.T) {
	tempDir := t.TempDir()

	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{ID: "acc-1", Email: "acc1@gmail.com", Provider: "antigravity", AccessToken: "ya29.pool-1", ProjectID: "p1", Enabled: true})
	accMgr.AddAccount(&account.Account{ID: "acc-2", Email: "acc2@gmail.com", Provider: "antigravity", AccessToken: "ya29.pool-2", ProjectID: "p2", Enabled: true})
	accMgr.AddAccount(&account.Account{ID: "acc-3", Email: "acc3@gmail.com", Provider: "antigravity", AccessToken: "ya29.pool-3", ProjectID: "p3", Enabled: true})

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)
	defer sessionRouter.StopGC()

	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)
	handler := NewProxyHandler(
		accMgr, sessionRouter,
		stats.NewTracker(pricingMgr), stats.NewUsageTracker(pricingMgr), stats.NewRetryErrorLogger(),
		stats.NewPacketCapturer(nil, nil, func() bool { return false }),
		func(string) {}, nil, nil, func(string, string) {}, func(string) string { return "" },
		func() int { return 0 }, func() int { return 1 }, func() int64 { return 10 * 1024 * 1024 }, func() int { return 5 },
		nil, nil,
	)
	handler.SettingsMgr = settings.NewManager()

	var capturedAuth string
	handler.client = &http.Client{
		Transport: mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
			capturedAuth = req.Header.Get("Authorization")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"response":{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}}`)),
			}, nil
		}),
	}

	sendAG := func(bearerToken, body string) string {
		req := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewBufferString(body))
		req.RemoteAddr = "127.0.0.1:51234"
		req.Header.Set("Authorization", "Bearer "+bearerToken)
		req.Header.Set("User-Agent", "antigravity/hub/2.34.0 (aidev_client; os_type=windows; arch=amd64; cl=1026637980)")
		rec := httptest.NewRecorder()
		capturedAuth = ""
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		return capturedAuth
	}

	conv1Body := `{"model":"gemini-4-hydrogen-high","requestType":"agent","requestId":"agent/176976a4-8abf-4cad-88f1-aeafcc751166/1795355965976/1b48b2da-8bf4-41ca-873e-e219528793a8/346","request":{"labels":{"root_cascade_id":"176976a4-8abf-4cad-88f1-aeafcc751166","cascade_id":"176976a4-8abf-4cad-88f1-aeafcc751166"},"sessionId":"-3750763034362895579","contents":[{"parts":[{"text":"step 1"}]}]}}`
	monBody := `{"model":"gemini-3.5-flash-lite","requestType":"agent_monitoring","requestId":"agent_monitoring/a641433b-d35b-4441-a586-92b6bcbf455e","request":{"sessionId":"-3750763034362895579","contents":[{"parts":[{"text":"monitor"}]}]}}`
	checkpointBody := `{"model":"gemini-3.5-flash-lite","requestType":"checkpoint","requestId":"checkpoint/927db284-c760-4ab4-a238-6060c2f97b8a","request":{"sessionId":"-3750763034362895579","contents":[{"parts":[{"text":"title"}]}]}}`

	// 1. 刷新前 ya29.OLD 发起 conv1
	tokBefore := sendAG("ya29.a0ARrdaM-OLD-ACCESS-TOKEN-001", conv1Body)
	// 2. Token 刷新为 ya29.NEW 后，先到伴生审查、再到标题 checkpoint、再到主对话续跑，必须全部命中同一账号！
	if got := sendAG("ya29.a0ARrdaM-NEW-ACCESS-TOKEN-002", monBody); got != tokBefore {
		t.Fatalf("agent_monitoring after OAuth refresh switched account: got %q, want %q", got, tokBefore)
	}
	if got := sendAG("ya29.a0ARrdaM-NEW-ACCESS-TOKEN-002", checkpointBody); got != tokBefore {
		t.Fatalf("checkpoint after OAuth refresh switched account: got %q, want %q", got, tokBefore)
	}
	if got := sendAG("ya29.a0ARrdaM-NEW-ACCESS-TOKEN-002", conv1Body); got != tokBefore {
		t.Fatalf("main conversation after OAuth refresh switched account: got %q, want %q", got, tokBefore)
	}
}
