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
		req.Header.Set("User-Agent", "antigravity/hub/2.39.0 (aidev_client; os_type=windows; arch=amd64; cl=1038497264)")
		rec := httptest.NewRecorder()

		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "{}" {
			t.Fatalf("%s: expected local silent 200 {}, got %d %q", ep, rec.Code, rec.Body.String())
		}
	}

	if hits := atomic.LoadInt32(&upstreamHits); hits != 0 {
		t.Fatalf("expected 0 upstream hits for blocked v1internal telemetry endpoints, got %d", hits)
	}

	for _, nonTelemetry := range []string{
		"/v1internal:streamGenerateContent",
		"/v1internal:retrieveUserQuotaSummary",
		"/v1internal:fetchAvailableModels",
	} {
		if isV1InternalTelemetryEndpoint(nonTelemetry) {
			t.Fatalf("expected isV1InternalTelemetryEndpoint(%q) = false", nonTelemetry)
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
}
