package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/pricing"
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/settings"
	"antigravity-proxy/internal/stats"
)

func buildLabeledConversationBody(rootCascadeID, parentCascadeID, cascadeID string, turns int, textPadding string) []byte {
	contents := make([]map[string]interface{}, 0, turns*2)
	for i := 0; i < turns; i++ {
		contents = append(contents, map[string]interface{}{
			"role":  "user",
			"parts": []map[string]interface{}{{"text": fmt.Sprintf("[%s] Turn %d user: %s", cascadeID[:8], i+1, textPadding)}},
		})
		contents = append(contents, map[string]interface{}{
			"role":  "model",
			"parts": []map[string]interface{}{{"text": fmt.Sprintf("[%s] Turn %d model: %s", cascadeID[:8], i+1, textPadding)}},
		})
	}

	labels := map[string]string{
		"cascade_id":      cascadeID,
		"root_cascade_id": rootCascadeID,
	}
	if parentCascadeID != "" {
		labels["parent_cascade_id"] = parentCascadeID
	}

	payload := map[string]interface{}{
		"project":     "aicode-consumers",
		"requestId":   fmt.Sprintf("agent/%s/1700000000000/%s/%d", cascadeID, cascadeID, turns*2),
		"model":       "gemini-4-neon-xhigh",
		"requestType": "agent",
		"request": map[string]interface{}{
			"labels":    labels,
			"sessionId": "-3750763034362895579",
			"contents":  contents,
		},
	}
	b, _ := json.Marshal(payload)
	return b
}

func appendTurnToLabeledBody(body []byte, userText, modelText string) []byte {
	var payload map[string]interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return body
	}
	reqObj := payload["request"].(map[string]interface{})
	contents := reqObj["contents"].([]interface{})
	if modelText != "" {
		contents = append(contents, map[string]interface{}{
			"role":  "model",
			"parts": []map[string]interface{}{{"text": modelText}},
		})
	}
	contents = append(contents, map[string]interface{}{
		"role":  "user",
		"parts": []map[string]interface{}{{"text": userText}},
	})
	reqObj["contents"] = contents
	out, _ := json.Marshal(payload)
	return out
}

func sendMockAntigravityReq(t *testing.T, h *ProxyHandler, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Authorization", "Bearer ya29.test-oauth-token")
	req.Header.Set("User-Agent", "antigravity/hub/2.43.1 (aidev_client; os_type=windows; arch=amd64)")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d: %s", rec.Code, rec.Body.String())
	}
	return rec
}

func TestIdleCompact_SubagentDoesNotEvictMainAnchorOrPolluteActivity(t *testing.T) {
	tempDir := t.TempDir()

	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:          "acc-1",
		Email:       "acc1@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.acc-1",
		ProjectID:   "proj-1",
		Enabled:     true,
	})
	accMgr.AddAccount(&account.Account{
		ID:          "acc-2",
		Email:       "acc2@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.acc-2",
		ProjectID:   "proj-2",
		Enabled:     true,
	})

	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)
	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 360,
		MinContextTokens:  1000,
		SummaryModel:      "gemini-3.5-flash-lite",
		KeepRecentTurns:   1,
	})

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)
	defer sessionRouter.StopGC()

	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)

	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)

	nowTime := time.Date(2026, 12, 27, 22, 24, 0, 0, time.UTC)
	var timeMu sync.Mutex
	nowFn := func() time.Time {
		timeMu.Lock()
		defer timeMu.Unlock()
		return nowTime
	}
	advanceTime := func(d time.Duration) {
		timeMu.Lock()
		nowTime = nowTime.Add(d)
		timeMu.Unlock()
	}
	activityTracker.SetNowFunc(nowFn)

	type capturedCall struct {
		authHeader   string
		cascadeID    string
		contentCount int
	}
	var capMu sync.Mutex
	var captured []capturedCall

	mockTransport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var env struct {
			Request struct {
				Labels struct {
					CascadeID string `json:"cascade_id"`
				} `json:"labels"`
				Contents []json.RawMessage `json:"contents"`
			} `json:"request"`
		}
		_ = json.Unmarshal(b, &env)
		capMu.Lock()
		captured = append(captured, capturedCall{
			authHeader:   req.Header.Get("Authorization"),
			cascadeID:    env.Request.Labels.CascadeID,
			contentCount: len(env.Request.Contents),
		})
		capMu.Unlock()

		promptTokens := 1000
		if strings.HasPrefix(env.Request.Labels.CascadeID, "ee2e7e7d") || strings.HasPrefix(env.Request.Labels.CascadeID, "4e5a2788") {
			promptTokens = 366844
		}
		respBody := fmt.Sprintf(`data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":%d,"candidatesTokenCount":10}}}`+"\n\n", promptTokens)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(respBody)),
		}, nil
	})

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
		func() int { return 0 },
		func() int { return 1 },
		func() int64 { return 10 * 1024 * 1024 },
		func() int { return 10 },
		nil,
		nil,
	)
	h.SettingsMgr = cfgMgr
	h.SetActivityTracker(activityTracker)
	h.client = &http.Client{Transport: mockTransport}

	var summaryCalls int32
	var summaryRoutingKeys []string
	var sumMu sync.Mutex
	ic := h.ensureIdleCompactor()
	ic.SetNowFunc(nowFn)
	ic.SetSummaryCaller(func(ctx context.Context, routingKey, summaryModel string, summaryContents []json.RawMessage) (string, error) {
		atomic.AddInt32(&summaryCalls, 1)
		sumMu.Lock()
		summaryRoutingKeys = append(summaryRoutingKeys, routingKey)
		sumMu.Unlock()
		return "1. **Task Overview**\nMain task resumed.\n2. **Progress**\nDone.", nil
	})

	rootID := "cac795c6-b272-4b22-afce-c115ba7a19b4"
	sub1ID := "ee2e7e7d-02a5-4c0e-a120-d65d531b04a1"
	sub2ID := "4e5a2788-5197-48c8-81ec-086890725cc5"
	mainRoutingKey := "acc:ag:cac795c6"
	sub1ContextKey := "acc:ag:cac795c6:sub:ee2e7e7d"
	sub2ContextKey := "acc:ag:cac795c6:sub:4e5a2788"

	// 1. 预置主对话已达阈值且闲置 > 360s，触发首次压缩并建立锚点
	activityTracker.Record(mainRoutingKey, 200000, "gemini-4-neon-xhigh")
	mainInitialActive := nowFn().UnixNano() / int64(time.Millisecond)
	advanceTime(400 * time.Second)

	mainBody := buildLabeledConversationBody(rootID, "", rootID, 6, strings.Repeat("main context padding ", 40))
	sendMockAntigravityReq(t, h, mainBody)

	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected 1 summary call for main conversation, got %d", summaryCalls)
	}
	sumMu.Lock()
	if len(summaryRoutingKeys) != 1 || summaryRoutingKeys[0] != mainRoutingKey {
		t.Fatalf("expected summary routingKey %q, got %v", mainRoutingKey, summaryRoutingKeys)
	}
	sumMu.Unlock()

	capMu.Lock()
	mainCall1 := captured[0]
	capMu.Unlock()
	if mainCall1.contentCount >= 12 {
		t.Fatalf("expected main conversation compacted (<12 contents), got %d", mainCall1.contentCount)
	}

	mainActAfterCompact, ok := activityTracker.Get(mainRoutingKey)
	if !ok {
		t.Fatalf("expected main activity recorded under %q", mainRoutingKey)
	}
	if mainActAfterCompact.LastActiveMS <= mainInitialActive {
		t.Fatalf("expected main activity timestamp updated after compact response")
	}
	expectedMainActiveMS := mainActAfterCompact.LastActiveMS
	expectedMainInTokens := mainActAfterCompact.LastInTokens

	// 2. 两个子代理并发增长至 >= 4 条消息并完成响应
	advanceTime(30 * time.Second)
	sub1Body := buildLabeledConversationBody(rootID, rootID, sub1ID, 4, "sub1 short")
	sub2Body := buildLabeledConversationBody(rootID, rootID, sub2ID, 5, "sub2 short")
	sendMockAntigravityReq(t, h, sub1Body)
	sendMockAntigravityReq(t, h, sub2Body)

	// 校验主子代理仍共享同一账号（routingKey 未变）
	capMu.Lock()
	sub1Call := captured[1]
	sub2Call := captured[2]
	capMu.Unlock()
	if sub1Call.authHeader != mainCall1.authHeader || sub2Call.authHeader != mainCall1.authHeader {
		t.Fatalf("expected main and subagents on same account, got main=%s sub1=%s sub2=%s",
			mainCall1.authHeader, sub1Call.authHeader, sub2Call.authHeader)
	}

	// 校验主对话的活跃时间与输入 Token 未被子代理污染覆盖
	mainActAfterSubs, ok := activityTracker.Get(mainRoutingKey)
	if !ok {
		t.Fatalf("expected main activity retained")
	}
	if mainActAfterSubs.LastActiveMS != expectedMainActiveMS || mainActAfterSubs.LastInTokens != expectedMainInTokens {
		t.Fatalf("main activity polluted by subagents: got (ms=%d, in=%d), want (ms=%d, in=%d)",
			mainActAfterSubs.LastActiveMS, mainActAfterSubs.LastInTokens, expectedMainActiveMS, expectedMainInTokens)
	}

	// 校验子代理拥有各自独立的活跃记录
	sub1Act, ok1 := activityTracker.Get(sub1ContextKey)
	sub2Act, ok2 := activityTracker.Get(sub2ContextKey)
	if !ok1 || sub1Act.LastInTokens != 366844 {
		t.Fatalf("expected isolated sub1 activity (366844), got ok=%v act=%+v", ok1, sub1Act)
	}
	if !ok2 || sub2Act.LastInTokens != 366844 {
		t.Fatalf("expected isolated sub2 activity (366844), got ok=%v act=%+v", ok2, sub2Act)
	}

	// 3. 主对话继续推进下一轮：必须仍命中原压缩锚点，不能退回未压缩 14 条原始消息，也不能重复摘要
	advanceTime(10 * time.Second)
	mainBodyNext := appendTurnToLabeledBody(mainBody, "continue main task", "previous main reply")
	sendMockAntigravityReq(t, h, mainBodyNext)

	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected main anchor reused without extra summary, got %d summary calls", summaryCalls)
	}
	capMu.Lock()
	mainCallNext := captured[3]
	capMu.Unlock()
	if mainCallNext.contentCount >= 14 {
		t.Fatalf("main anchor was evicted by subagents! expected compacted contents (<14), got raw %d", mainCallNext.contentCount)
	}
}

func TestIdleCompact_DirectCallSubagentIsolation(t *testing.T) {
	tempDir := t.TempDir()
	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)
	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 360,
		MinContextTokens:  1000,
		SummaryModel:      "gemini-3.5-flash-lite",
		KeepRecentTurns:   1,
	})

	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)
	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)
	defer sessionRouter.StopGC()

	ic := NewIdleCompactor(cfgMgr, activityTracker, nil, sessionRouter, nil, nil, nil)
	nowTime := time.Date(2026, 12, 27, 22, 24, 0, 0, time.UTC)
	ic.SetNowFunc(func() time.Time { return nowTime })
	activityTracker.SetNowFunc(func() time.Time { return nowTime })

	var summaryCalls int32
	ic.SetSummaryCaller(func(ctx context.Context, routingKey, summaryModel string, summaryContents []json.RawMessage) (string, error) {
		atomic.AddInt32(&summaryCalls, 1)
		return "Summary text", nil
	})

	rootID := "cac795c6-b272-4b22-afce-c115ba7a19b4"
	subID := "ee2e7e7d-02a5-4c0e-a120-d65d531b04a1"
	routingKey := "acc:ag:cac795c6"

	// 直接调用 ProcessRequest（不传 meta.ContextKey），验证兜底推导同样隔离锚点
	mainBody := buildLabeledConversationBody(rootID, "", rootID, 6, strings.Repeat("padding ", 50))
	if _, compacted := ic.ProcessRequest(context.Background(), routingKey, "gemini-4-neon-xhigh", mainBody, "/v1internal:streamGenerateContent"); !compacted {
		t.Fatalf("expected main body compacted on initial direct call")
	}

	// 子代理 >= 4 条消息进入，不能删除主对话锚点
	subBody := buildLabeledConversationBody(rootID, rootID, subID, 4, "subagent")
	if _, compacted := ic.ProcessRequest(context.Background(), routingKey, "gemini-4-neon-xhigh", subBody, "/v1internal:streamGenerateContent"); compacted {
		t.Fatalf("expected short subagent body untouched")
	}

	// 主对话继续请求仍命中原锚点（summaryCalls 仍为 1）
	mainBodyNext := appendTurnToLabeledBody(mainBody, "next user", "next model")
	out, compacted := ic.ProcessRequest(context.Background(), routingKey, "gemini-4-neon-xhigh", mainBodyNext, "/v1internal:streamGenerateContent")
	if !compacted {
		t.Fatalf("expected main body to still hit anchor after subagent direct call")
	}
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected anchor reused (1 summary call), got %d", summaryCalls)
	}
	env, ok := parseContentsEnvelope(out)
	if !ok || len(env.contents) >= 14 {
		t.Fatalf("expected compacted main contents (<14), got ok=%v len=%d", ok, len(env.contents))
	}
}
