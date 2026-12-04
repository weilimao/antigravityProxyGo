package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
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

type capturedSwitchRequest struct {
	Token         string
	Model         string
	ContentsCount int
	RawBody       []byte
	IsSummaryCall bool
}

func newSwitchCompactHarness(t *testing.T, rt http.RoundTripper, maxRetries int) (*ProxyHandler, *account.Manager, *settings.Manager, *session.ActivityTracker) {
	t.Helper()
	tempDir := t.TempDir()

	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:          "acc-1",
		Email:       "acc1@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.test-token-1",
		ProjectID:   "proj-real-1",
		Enabled:     true,
	})
	accMgr.AddAccount(&account.Account{
		ID:          "acc-2",
		Email:       "acc2@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.test-token-2",
		ProjectID:   "proj-real-2",
		Enabled:     true,
	})

	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)
	_ = cfgMgr.SetRetryEnabled(true)

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)

	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)

	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)

	h := NewProxyHandler(
		accMgr,
		sessionRouter,
		stats.NewTracker(pricingMgr),
		stats.NewUsageTracker(pricingMgr),
		stats.NewRetryErrorLogger(),
		stats.NewPacketCapturer(nil, nil, func() bool { return false }),
		func(s string) { t.Log(s) },
		nil,
		nil,
		func(string, string) {},
		func(string) string { return "" },
		func() int { return maxRetries },
		func() int { return 0 },
		func() int64 { return 10 * 1024 * 1024 },
		func() int { return 10 },
		nil,
		nil,
	)
	h.SettingsMgr = cfgMgr
	h.SetActivityTracker(activityTracker)
	h.client = &http.Client{Transport: rt}
	return h, accMgr, cfgMgr, activityTracker
}

func parseCapturedSwitchRequest(req *http.Request) capturedSwitchRequest {
	b, _ := io.ReadAll(req.Body)
	var parsed struct {
		Model   string `json:"model"`
		Request struct {
			Contents []json.RawMessage `json:"contents"`
		} `json:"request"`
	}
	_ = json.Unmarshal(b, &parsed)
	isSummary := strings.Contains(string(b), "Write a continuation summary that will allow you")
	return capturedSwitchRequest{
		Token:         req.Header.Get("Authorization"),
		Model:         parsed.Model,
		ContentsCount: len(parsed.Request.Contents),
		RawBody:       b,
		IsSummaryCall: isSummary,
	}
}

func buildSwitchHTTPRequest(body []byte) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:2345"
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "antigravity/ide/2.38.0 (aidev_client; os_type=windows; arch=amd64)")
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestAccountSwitchCompact_InRequest429Switch(t *testing.T) {
	tests := []struct {
		name               string
		minContextTokens   int
		expectSummaryCalls int
	}{
		{
			name:               "达标时429切号后自动压缩再发新号",
			minContextTokens:   1500,
			expectSummaryCalls: 1,
		},
		{
			name:               "未达阈值时429切号不触发压缩",
			minContextTokens:   500000,
			expectSummaryCalls: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var calls []capturedSwitchRequest
			rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				capReq := parseCapturedSwitchRequest(req)
				mu.Lock()
				calls = append(calls, capReq)
				mu.Unlock()

				if capReq.IsSummaryCall {
					respBody := `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"1. **Task Overview**\nSummary after 429 switch."}]}}],"usageMetadata":{"promptTokenCount":500,"candidatesTokenCount":30}}}` + "\n\n"
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(respBody)),
					}, nil
				}

				if capReq.Token == "Bearer ya29.test-token-1" {
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":429,"message":"You have exhausted your capacity on this model. Your quota will reset after 1h."}}`)),
					}, nil
				}

				respBody := `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"continued on acc-2"}]}}],"usageMetadata":{"promptTokenCount":800,"candidatesTokenCount":12}}}` + "\n\n"
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(respBody)),
				}, nil
			})

			h, accMgr, cfgMgr, tracker := newSwitchCompactHarness(t, rt, 3)
			now := time.Date(2026, 12, 4, 17, 10, 0, 0, time.UTC)
			tracker.SetNowFunc(func() time.Time { return now })
			h.ensureIdleCompactor().SetNowFunc(func() time.Time { return now })

			_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
				Enabled:           true,
				IdleThresholdSecs: 900,
				MinContextTokens:  tc.minContextTokens,
				SummaryModel:      "gemini-3.5-flash-lite",
				KeepRecentTurns:   2,
			})

			rawBody := buildTestConversationBody(6, strings.Repeat("context payload ", 120), false)
			envIn, _ := parseContentsEnvelope(rawBody)
			sessKey := "acc:" + h.sessionRouter.ExtractSessionKey(buildSwitchHTTPRequest(rawBody), rawBody)

			// 预置绑定到 acc-1 且刚活跃过（距离上次仅 30 秒 < 900 秒闲置阈值）
			acc1 := accMgr.GetAccountByID("acc-1")
			assigned := h.sessionRouter.GetOrAssignAccount(sessKey, []*account.Account{acc1}, nil)
			if assigned == nil || assigned.ID != "acc-1" {
				t.Fatalf("expected initial binding to acc-1, got %v", assigned)
			}
			tracker.Record(sessKey, 4000, "gemini-3-pro")
			now = now.Add(30 * time.Second)

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, buildSwitchHTTPRequest(rawBody))
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 after 429 account switch, got %d body=%s", rec.Code, rec.Body.String())
			}

			mu.Lock()
			defer mu.Unlock()
			var summaryCount int
			var acc2MainReq *capturedSwitchRequest
			for i := range calls {
				if calls[i].IsSummaryCall {
					summaryCount++
					if calls[i].Token != "Bearer ya29.test-token-2" {
						t.Fatalf("expected summary request on switched acc-2, got token %s", calls[i].Token)
					}
					if calls[i].Model != "gemini-3.5-flash-lite" {
						t.Fatalf("expected summary model gemini-3.5-flash-lite, got %s", calls[i].Model)
					}
				} else if calls[i].Token == "Bearer ya29.test-token-2" {
					acc2MainReq = &calls[i]
				}
			}
			if summaryCount != tc.expectSummaryCalls {
				t.Fatalf("expected %d summary calls, got %d", tc.expectSummaryCalls, summaryCount)
			}
			if acc2MainReq == nil {
				t.Fatalf("expected main request forwarded to acc-2")
			}
			if tc.expectSummaryCalls > 0 {
				if acc2MainReq.ContentsCount >= len(envIn.contents) {
					t.Fatalf("expected compressed contents count < %d on acc-2, got %d", len(envIn.contents), acc2MainReq.ContentsCount)
				}
				if !strings.Contains(string(acc2MainReq.RawBody), "<CONTEXT_SUMMARY>") {
					t.Fatalf("expected <CONTEXT_SUMMARY> injected into acc-2 payload")
				}
			} else if acc2MainReq.ContentsCount != len(envIn.contents) {
				t.Fatalf("expected uncompressed contents count %d on acc-2, got %d", len(envIn.contents), acc2MainReq.ContentsCount)
			}
		})
	}
}

func TestAccountSwitchCompact_CrossRequestCooldownSwitch(t *testing.T) {
	var mu sync.Mutex
	var calls []capturedSwitchRequest
	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		capReq := parseCapturedSwitchRequest(req)
		mu.Lock()
		calls = append(calls, capReq)
		mu.Unlock()

		if capReq.IsSummaryCall {
			respBody := `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"1. **Task Overview**\nSummary after cooldown switch."}]}}],"usageMetadata":{"promptTokenCount":400,"candidatesTokenCount":25}}}` + "\n\n"
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(respBody)),
			}, nil
		}
		respBody := `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok from acc-2"}]}}],"usageMetadata":{"promptTokenCount":750,"candidatesTokenCount":10}}}` + "\n\n"
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(respBody)),
		}, nil
	})

	h, accMgr, cfgMgr, tracker := newSwitchCompactHarness(t, rt, 3)
	now := time.Date(2026, 12, 4, 17, 12, 0, 0, time.UTC)
	tracker.SetNowFunc(func() time.Time { return now })
	h.ensureIdleCompactor().SetNowFunc(func() time.Time { return now })

	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 900,
		MinContextTokens:  1500,
		SummaryModel:      "gemini-3.5-flash-lite",
		KeepRecentTurns:   2,
	})

	rawBody := buildTestConversationBody(6, strings.Repeat("cross request switch ", 120), false)
	envIn, _ := parseContentsEnvelope(rawBody)
	sessKey := "acc:" + h.sessionRouter.ExtractSessionKey(buildSwitchHTTPRequest(rawBody), rawBody)

	// 会话原本绑定 acc-1，且仍处于 30 分钟绑定有效期内（HasBinding==true）与 900s 活跃期内，
	// 但 acc-1 因配额耗尽被冷却，本轮请求切号分配到 acc-2 后应立即判定阈值并压缩。
	acc1 := accMgr.GetAccountByID("acc-1")
	_ = h.sessionRouter.GetOrAssignAccount(sessKey, []*account.Account{acc1}, nil)
	tracker.Record(sessKey, 4500, "gemini-3-pro")
	accMgr.SetAccountCooldown("acc-1", time.Now().UnixNano()/1e6+5*60*1000, "gemini-3-pro")
	now = now.Add(150 * time.Second)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, buildSwitchHTTPRequest(rawBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	mu.Lock()
	if len(calls) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 upstream calls (1 summary + 1 main on acc-2), got %d", len(calls))
	}
	call0, call1 := calls[0], calls[1]
	mu.Unlock()
	if !call0.IsSummaryCall || call0.Token != "Bearer ya29.test-token-2" {
		t.Fatalf("expected first upstream call to be summary on acc-2, got summary=%v token=%s", call0.IsSummaryCall, call0.Token)
	}
	if call1.IsSummaryCall || call1.Token != "Bearer ya29.test-token-2" {
		t.Fatalf("expected second upstream call to be main on acc-2, got summary=%v token=%s", call1.IsSummaryCall, call1.Token)
	}
	if call1.ContentsCount >= len(envIn.contents) {
		t.Fatalf("expected compressed contents < %d, got %d", len(envIn.contents), call1.ContentsCount)
	}

	// 验证下一轮继续使用 acc-2 时能命中新锚点直接复用，不再重复触发摘要
	extraModel, _ := json.Marshal(map[string]interface{}{"role": "model", "parts": []map[string]string{{"text": "step done"}}})
	extraUser, _ := json.Marshal(map[string]interface{}{"role": "user", "parts": []map[string]string{{"text": "next step"}}})
	nextBody, _ := envIn.marshalWithContents(append(envIn.contents, extraModel, extraUser))
	now = now.Add(10 * time.Second)

	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, buildSwitchHTTPRequest(nextBody))
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 on reuse turn, got %d", rec2.Code)
	}
	mu.Lock()
	totalCalls := len(calls)
	var call2 capturedSwitchRequest
	if totalCalls >= 3 {
		call2 = calls[2]
	}
	mu.Unlock()
	if totalCalls != 3 {
		t.Fatalf("expected 3 total calls (reuse without re-summarizing), got %d", totalCalls)
	}
	if call2.ContentsCount != call1.ContentsCount+2 {
		t.Fatalf("expected anchor reuse count %d+2=%d, got %d", call1.ContentsCount, call1.ContentsCount+2, call2.ContentsCount)
	}
}

func TestAccountSwitchCompact_AnchorReusedInServeHTTPStillRecompactsIfAboveThreshold(t *testing.T) {
	var mu sync.Mutex
	var summaryCount int
	var lastMainReq capturedSwitchRequest
	rt := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		capReq := parseCapturedSwitchRequest(req)
		mu.Lock()
		defer mu.Unlock()
		if capReq.IsSummaryCall {
			summaryCount++
			respBody := fmt.Sprintf(`data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"1. **Task Overview**\nSummary #%d"}]}}],"usageMetadata":{"promptTokenCount":300,"candidatesTokenCount":20}}}`+"\n\n", summaryCount)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(respBody)),
			}, nil
		}
		lastMainReq = capReq
		respBody := `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":500,"candidatesTokenCount":10}}}` + "\n\n"
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(respBody)),
		}, nil
	})

	h, accMgr, cfgMgr, tracker := newSwitchCompactHarness(t, rt, 3)
	now := time.Date(2026, 12, 4, 17, 20, 0, 0, time.UTC)
	tracker.SetNowFunc(func() time.Time { return now })
	h.ensureIdleCompactor().SetNowFunc(func() time.Time { return now })

	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 900,
		MinContextTokens:  1200,
		SummaryModel:      "gemini-3.5-flash-lite",
		KeepRecentTurns:   2,
	})

	// 第 1 轮（闲置触发）：在 acc-1 上先建立一次锚点
	body1 := buildTestConversationBody(6, strings.Repeat("round1 ", 100), false)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, buildSwitchHTTPRequest(body1))
	if rec1.Code != http.StatusOK || summaryCount != 1 {
		t.Fatalf("expected initial idle compaction (code=%d summaryCount=%d)", rec1.Code, summaryCount)
	}

	// 追加新对话轮次，使即便复用旧锚点后的有效长度也重新超过 MinContextTokens(1200)，
	// 且距离上次活跃仅 20 秒（< 900 秒），此时切号到 acc-2 应能触发二次重压缩而非停留在旧锚点。
	env1, _ := parseContentsEnvelope(body1)
	var extra []json.RawMessage
	for i := 0; i < 4; i++ {
		u, _ := json.Marshal(map[string]interface{}{"role": "user", "parts": []map[string]string{{"text": fmt.Sprintf("Extra turn %d: %s", i, strings.Repeat("growth ", 120))}}})
		m, _ := json.Marshal(map[string]interface{}{"role": "model", "parts": []map[string]string{{"text": fmt.Sprintf("Extra reply %d: %s", i, strings.Repeat("answer ", 120))}}})
		extra = append(extra, u, m)
	}
	body2, _ := env1.marshalWithContents(append(env1.contents, extra...))

	accMgr.SetAccountCooldown("acc-1", time.Now().UnixNano()/1e6+5*60*1000, "gemini-3-pro")
	now = now.Add(20 * time.Second)

	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, buildSwitchHTTPRequest(body2))
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 on recompact switch, got %d", rec2.Code)
	}
	if summaryCount != 2 {
		t.Fatalf("expected re-compaction summaryCount=2 after switching to acc-2, got %d", summaryCount)
	}
	if lastMainReq.Token != "Bearer ya29.test-token-2" || !strings.Contains(string(lastMainReq.RawBody), "Summary #2") {
		t.Fatalf("expected acc-2 to receive Summary #2, got token=%s", lastMainReq.Token)
	}
}
