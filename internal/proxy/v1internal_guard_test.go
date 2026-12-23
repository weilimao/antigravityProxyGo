package proxy

import (
	"antigravity-proxy/internal/account"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestV1InternalGuard_BlocksNewTelemetryEndpoints(t *testing.T) {
	var upstreamHits int32
	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		atomic.AddInt32(&upstreamHits, 1)
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Body:       io.NopCloser(strings.NewReader("unexpected upstream telemetry hit")),
		}, nil
	})

	h, accMgr, _ := newTestProxyHandler(t, rt)
	accMgr.AddAccount(&account.Account{
		ID:          "pool-1",
		Email:       "pool1@gmail.com",
		Provider:    "antigravity",
		AccessToken: "ya29.pool-1",
		Enabled:     true,
	})

	telemetryPaths := []string{
		"/v1internal:recordClientEvent",
		"/v1internal:recordTrajectoryAnalytics",
		"/v1internal:recordSmartchoicesFeedback",
		"/v1internal:recordCodeAssistMetrics",
		"/v1internal:uploadPerformanceProfile",
		"/v1internal:reportEvent",
		"/v1internal:reportAgentSurfaceLatency",
		"/v1internal:reportCapsuleEvent",
		"/v1internal:reportCapsuleHeartbeat",
		"/v1internal:registerInteraction",
		"/v1internal:reportConversationFocus",
		"/v1internal:reportEnvironmentSidecars",
		"/v1internal:reportAgentRemoteSessionPresence",
	}

	for _, ep := range telemetryPaths {
		if !isV1InternalTelemetryEndpoint(ep) {
			t.Fatalf("expected isV1InternalTelemetryEndpoint(%q) = true", ep)
		}
		if !isIgnoredTelemetry(ep) {
			t.Fatalf("expected isIgnoredTelemetry(%q) = true", ep)
		}

		req := httptest.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com"+ep, bytes.NewBufferString(`{"event":{}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer ya29.client-logged-in")
		req.Header.Set("User-Agent", "antigravity/hub/2.42.0 (aidev_client; os_type=windows; arch=amd64; cl=1047352452)")
		rec := httptest.NewRecorder()

		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "{}" {
			t.Fatalf("%s: expected local silent 200 {}, got %d %q", ep, rec.Code, rec.Body.String())
		}
	}

	// 免登录占位态下 v1internal 用户设置写入及 BattleMode/Mesh/WebPush 外围触发应被本地静默拦截，防止占位 Token 泄漏
	for _, guestWritePath := range []string{
		"/v1internal:setUserAccountSettings",
		"/v1internal:setUserSettings",
		"/v1internal:updatePortableUserSettings",
		"/v1internal:battleModeAutoTrigger",
		"/v1internal:battleModeOverrides",
		"/v1internal:writeTrajectoryAcls",
		"/v1internal:registerWebPush",
		"/v1internal:initiateMeshSession",
		"/v1internal:connectInstanceV2",
		"/v1internal:updateInstance",
		"/v1internal:deleteInstance",
	} {
		reqGuest := httptest.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com"+guestWritePath, bytes.NewBufferString(`{}`))
		reqGuest.Header.Set("Content-Type", "application/json")
		reqGuest.Header.Set("Authorization", "Bearer mock-guest-token")
		recGuest := httptest.NewRecorder()
		h.ServeHTTP(recGuest, reqGuest)
		if recGuest.Code != http.StatusOK || strings.TrimSpace(recGuest.Body.String()) != "{}" {
			t.Fatalf("%s (guest): expected local silent 200 {}, got %d %q", guestWritePath, recGuest.Code, recGuest.Body.String())
		}
	}

	if hits := atomic.LoadInt32(&upstreamHits); hits != 0 {
		t.Fatalf("expected 0 upstream hits for blocked v1internal telemetry endpoints, got %d", hits)
	}

	for _, nonTelemetry := range []string{
		"/v1internal:streamGenerateContent",
		"/v1internal:generateText",
		"/v1internal:tabChat",
		"/v1internal:retrieveUserQuotaSummary",
		"/v1internal:fetchAvailableModels",
	} {
		if isV1InternalTelemetryEndpoint(nonTelemetry) {
			t.Fatalf("expected isV1InternalTelemetryEndpoint(%q) = false", nonTelemetry)
		}
		if isIgnoredTelemetry(nonTelemetry) && (strings.Contains(nonTelemetry, "generateText") || strings.Contains(nonTelemetry, "tabChat")) {
			t.Fatalf("expected isIgnoredTelemetry(%q) = false for model endpoint", nonTelemetry)
		}
	}

	for _, modelEp := range []string{
		"/v1internal:generateText",
		"/v1internal:tabChat",
		"/v1internal:predict",
	} {
		if !isRealModelRequest(modelEp) {
			t.Fatalf("expected isRealModelRequest(%q) = true", modelEp)
		}
		if !shouldRouteV1InternalThroughPool(modelEp, "daily-cloudcode-pa.googleapis.com", true) {
			t.Fatalf("expected shouldRouteV1InternalThroughPool(%q) = true", modelEp)
		}
	}

	// PredictionService gRPC 非模型查询路径不应被 isRealModelRequest 误判为推理请求
	for _, nonModelPredictSvc := range []string{
		"/google.internal.cloud.code.v1internal.PredictionService/RetrieveUserQuotaSummary",
		"/google.internal.cloud.code.v1internal.PredictionService/FetchAvailableModels",
	} {
		if isRealModelRequest(nonModelPredictSvc) {
			t.Fatalf("expected isRealModelRequest(%q) = false", nonModelPredictSvc)
		}
	}
}

func TestV1InternalGuard_RoutesGenerateTextAndTabChatThroughPool(t *testing.T) {
	var seenPaths []string
	var seenAuths []string
	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		seenPaths = append(seenPaths, req.URL.Path)
		seenAuths = append(seenAuths, req.Header.Get("Authorization"))
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"response":{"candidates":[]}}`)),
		}, nil
	})

	h, accMgr, _ := newTestProxyHandler(t, rt)
	accMgr.AddAccount(&account.Account{
		ID:          "pool-v241",
		Email:       "v241@gmail.com",
		Provider:    "antigravity",
		AccessToken: "ya29.pool-v241",
		Enabled:     true,
	})

	for _, ep := range []string{"/v1internal:generateText", "/v1internal:tabChat"} {
		req := httptest.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com"+ep, bytes.NewBufferString(`{"model":"gemini-3.5-flash","request":{"contents":[]}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer mock-guest-token")
		req.Header.Set("User-Agent", "antigravity/hub/2.42.0 (aidev_client; os_type=windows; arch=amd64; cl=1047352452)")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: expected 200 OK via pool, got %d: %s", ep, rec.Code, rec.Body.String())
		}
	}

	if len(seenPaths) != 2 {
		t.Fatalf("expected 2 upstream hits, got %d", len(seenPaths))
	}
	for i, auth := range seenAuths {
		if auth != "Bearer ya29.pool-v241" {
			t.Fatalf("attempt %d (%s): expected pool token Bearer ya29.pool-v241, got %q", i, seenPaths[i], auth)
		}
	}
}

func TestV1InternalGuard_DirectModePassThroughTelemetry(t *testing.T) {
	var upstreamHits int32
	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		atomic.AddInt32(&upstreamHits, 1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"recorded":true}`)),
		}, nil
	})

	// 无本地账号且无远程中继 -> 纯直连模式，遥测应原样透传
	h, _, _ := newTestProxyHandler(t, rt)
	req := httptest.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:recordClientEvent", bytes.NewBufferString(`{"event":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer ya29.direct-user")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"recorded":true}` {
		t.Fatalf("expected direct mode passthrough 200, got %d %q", rec.Code, rec.Body.String())
	}
	if hits := atomic.LoadInt32(&upstreamHits); hits != 1 {
		t.Fatalf("expected 1 upstream hit in direct mode, got %d", hits)
	}

	// 已登录直连态（无号池）对 v1internal 外围写入（如 updatePortableUserSettings）保持原样透传
	reqSettings := httptest.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:updatePortableUserSettings", bytes.NewBufferString(`{}`))
	reqSettings.Header.Set("Content-Type", "application/json")
	reqSettings.Header.Set("Authorization", "Bearer ya29.direct-user")
	recSettings := httptest.NewRecorder()
	h.ServeHTTP(recSettings, reqSettings)
	if recSettings.Code != http.StatusOK || strings.TrimSpace(recSettings.Body.String()) != `{"recorded":true}` {
		t.Fatalf("expected direct logged-in passthrough 200 for updatePortableUserSettings, got %d %q", recSettings.Code, recSettings.Body.String())
	}
	if hits := atomic.LoadInt32(&upstreamHits); hits != 2 {
		t.Fatalf("expected 2 upstream hits in direct mode, got %d", hits)
	}
}
