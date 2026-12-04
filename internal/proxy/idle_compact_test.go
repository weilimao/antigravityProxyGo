package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/pricing"
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/settings"
	"antigravity-proxy/internal/stats"
)

func buildTestConversationBody(turns int, textPadding string, withToolPairAtEnd bool) []byte {
	var contents []map[string]interface{}
	for i := 0; i < turns; i++ {
		contents = append(contents, map[string]interface{}{
			"role":  "user",
			"parts": []map[string]interface{}{{"text": fmt.Sprintf("Turn %d user request: %s", i+1, textPadding)}},
		})
		if withToolPairAtEnd && i == turns-1 {
			contents = append(contents, map[string]interface{}{
				"role": "model",
				"parts": []map[string]interface{}{
					{"thoughtSignature": "sig-keep-last-turn", "text": "calling tool"},
					{"functionCall": map[string]interface{}{"name": "read_file", "args": map[string]string{"path": "main.go"}}},
				},
			})
			contents = append(contents, map[string]interface{}{
				"role": "user",
				"parts": []map[string]interface{}{
					{"functionResponse": map[string]interface{}{"name": "read_file", "response": map[string]string{"content": "package main"}}},
				},
			})
			contents = append(contents, map[string]interface{}{
				"role":  "model",
				"parts": []map[string]interface{}{{"thoughtSignature": "sig-final-model", "text": "Done reading main.go"}},
			})
		} else {
			contents = append(contents, map[string]interface{}{
				"role":  "model",
				"parts": []map[string]interface{}{{"text": fmt.Sprintf("Turn %d model response: %s", i+1, textPadding)}},
			})
		}
	}

	payload := map[string]interface{}{
		"project":     "favorable-synapse-ttvcb",
		"requestId":   "agent/c1111111-2222-3333-4444-555555555555/1700000000000/t1111111-2222-3333-4444-555555555555/1",
		"model":       "gemini-3-pro",
		"requestType": "agent",
		"request": map[string]interface{}{
			"labels": map[string]string{
				"cascade_id": "c1111111-2222-3333-4444-555555555555",
			},
			"sessionId": "-3750763034362895579",
			"contents":  contents,
			"tools":     []map[string]interface{}{{"functionDeclarations": []string{"read_file"}}},
		},
	}
	b, _ := json.Marshal(payload)
	return b
}

func newIdleCompactTestHarness(t *testing.T) (*ProxyHandler, *settings.Manager, *session.ActivityTracker, *[]string, *[]byte) {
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

	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)

	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)

	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)

	var upstreamBodies [][]byte
	var upstreamModels []string
	var lastUpstreamBody []byte

	mockTransport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		upstreamBodies = append(upstreamBodies, b)
		lastUpstreamBody = b
		var parsed struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(b, &parsed)
		upstreamModels = append(upstreamModels, parsed.Model)

		promptTokens := 200
		if env, ok := parseContentsEnvelope(b); ok {
			if est := estimateContentsTokens(env.contents); est > 2000 {
				promptTokens = 45000
			} else {
				promptTokens = est
			}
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

	return h, cfgMgr, activityTracker, &upstreamModels, &lastUpstreamBody
}

func TestIdleAutoCompact_DisabledZeroTouch(t *testing.T) {
	h, cfgMgr, _, _, lastUpstreamBody := newIdleCompactTestHarness(t)

	// 默认关闭
	if cfgMgr.GetIdleCompactConfig().Enabled {
		t.Fatalf("expected IdleCompactConfig disabled by default")
	}

	rawBody := buildTestConversationBody(6, strings.Repeat("hello world ", 200), true)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(rawBody))
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "antigravity/hub/2.34.0 (aidev_client; os_type=windows; arch=amd64)")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	// 关闭开关时，contents 不应被修改
	envBefore, _ := parseContentsEnvelope(rawBody)
	envAfter, _ := parseContentsEnvelope(*lastUpstreamBody)
	if len(envBefore.contents) != len(envAfter.contents) {
		t.Fatalf("expected unchanged contents count %d, got %d", len(envBefore.contents), len(envAfter.contents))
	}
}

func TestIdleAutoCompact_GateOrderAndAnchorReuse(t *testing.T) {
	h, cfgMgr, tracker, _, lastUpstreamBody := newIdleCompactTestHarness(t)

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	tracker.SetNowFunc(func() time.Time { return now })
	h.ensureIdleCompactor().SetNowFunc(func() time.Time { return now })

	var summaryCalls int32
	var capturedSummaryModel string
	var capturedPromptText string
	h.ensureIdleCompactor().SetSummaryCaller(func(ctx context.Context, sessionKey, summaryModel string, summaryContents []json.RawMessage) (string, error) {
		atomic.AddInt32(&summaryCalls, 1)
		capturedSummaryModel = summaryModel
		if len(summaryContents) > 0 {
			var lastMsg struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			}
			if json.Unmarshal(summaryContents[len(summaryContents)-1], &lastMsg) == nil && len(lastMsg.Parts) > 0 {
				capturedPromptText = lastMsg.Parts[0].Text
			}
		}
		return "1. **Task Overview**\nRefactor proxy.", nil
	})

	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 300,
		MinContextTokens:  40000,
		SummaryModel:      "gemini-2.5-flash",
		KeepRecentTurns:   2,
	})

	sendTurn := func(body []byte) {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer ya29.client-token")
		req.Header.Set("User-Agent", "antigravity/hub/2.34.0 (aidev_client; os_type=windows; arch=amd64)")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	}

	// 1. 短上下文即使很久没聊也不进入超时压缩
	shortBody := buildTestConversationBody(3, "short message", false)
	sendTurn(shortBody)
	if atomic.LoadInt32(&summaryCalls) != 0 {
		t.Fatalf("expected 0 summary calls for short context, got %d", summaryCalls)
	}

	// 推进 2 小时后再次发短消息，仍因低于 MinContextTokens 不压缩
	now = now.Add(2 * time.Hour)
	sendTurn(shortBody)
	if atomic.LoadInt32(&summaryCalls) != 0 {
		t.Fatalf("expected 0 summary calls when context < MinContextTokens even after 2h idle")
	}

	// 2. 长上下文但未超过不活跃阈值（只隔 1 分钟）不触发压缩
	now = now.Add(1 * time.Minute)
	longBody := buildTestConversationBody(6, strings.Repeat("token ", 300), true)
	sendTurn(longBody)
	if atomic.LoadInt32(&summaryCalls) != 0 {
		t.Fatalf("expected 0 summary calls before idle threshold exceeded")
	}

	// 3. 超过不活跃阈值（6 分钟 >= 300s）且上下文达标 -> 触发压缩！
	now = now.Add(6 * time.Minute)
	sendTurn(longBody)
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected 1 summary call after idle threshold exceeded, got %d", summaryCalls)
	}
	if capturedSummaryModel != "gemini-2.5-flash" {
		t.Fatalf("expected summary model gemini-2.5-flash, got %q", capturedSummaryModel)
	}
	if !strings.Contains(capturedPromptText, "Task Overview") || !strings.Contains(capturedPromptText, "Errors & Fixes") {
		t.Fatalf("expected official 7-section compaction prompt")
	}

	envAfterCompact, ok := parseContentsEnvelope(*lastUpstreamBody)
	if !ok {
		t.Fatalf("failed to parse compacted upstream body")
	}
	// 原始 6 轮 (含末尾 tool pair 共 14 条) 压缩后将摘要合入保留首轮 recent[0].parts，
	// 总消息数为 recent 6 条（零多余假 model 消息），且第 0 条 role=user、第 1 条 role=model。
	if len(envAfterCompact.contents) != 6 {
		t.Fatalf("expected 6 compacted contents (summary merged into recent[0]), got %d", len(envAfterCompact.contents))
	}
	// 验证尾部 thoughtSignature 与 functionCall/functionResponse 配对完整保留，且 tools 未丢失
	upstreamStr := string(*lastUpstreamBody)
	if strings.Contains(upstreamStr, "Understood. I have absorbed") {
		t.Fatalf("expected no synthetic model acknowledgement message in compacted contents")
	}
	if !strings.Contains(upstreamStr, "<CONTEXT_SUMMARY>") || strings.Contains(upstreamStr, `\u003cCONTEXT_SUMMARY\u003e`) {
		t.Fatalf("expected raw unescaped <CONTEXT_SUMMARY> in compacted body")
	}
	if !strings.Contains(upstreamStr, "sig-keep-last-turn") || !strings.Contains(upstreamStr, "sig-final-model") {
		t.Fatalf("expected tail thoughtSignatures to be preserved")
	}
	if !strings.Contains(upstreamStr, "functionDeclarations") {
		t.Fatalf("expected request.tools to be preserved untouched")
	}

	// 4. 伴生请求（agent_monitoring / checkpoint）绝不触发压缩也不污染活跃度
	companionBody := []byte(`{"model":"gemini-3.5-flash-lite","requestType":"agent_monitoring","requestId":"agent_monitoring/uuid-1","request":{"contents":[{"role":"user","parts":[{"text":"check"}]},{"role":"model","parts":[{"text":"ok"}]},{"role":"user","parts":[{"text":"check2"}]},{"role":"model","parts":[{"text":"ok2"}]}]}}`)
	now = now.Add(10 * time.Second)
	sendTurn(companionBody)
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected companion request not to trigger compaction")
	}

	// 5. 同一会话继续追加新一轮对话（10 秒后）：命中锚点 O(1) 复用，summaryCalls 仍为 1！
	envOrig, _ := parseContentsEnvelope(longBody)
	extraUser, _ := json.Marshal(map[string]interface{}{"role": "user", "parts": []map[string]string{{"text": "Next follow up question"}}})
	extendedContents := append(envOrig.contents, extraUser)
	extendedBody, _ := envOrig.marshalWithContents(extendedContents)

	now = now.Add(10 * time.Second)
	sendTurn(extendedBody)
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected anchor reuse without calling summary model again, got %d calls", summaryCalls)
	}
	envAfterExtend, _ := parseContentsEnvelope(*lastUpstreamBody)
	if len(envAfterExtend.contents) != 7 {
		t.Fatalf("expected 7 contents (6 + 1 follow up), got %d", len(envAfterExtend.contents))
	}

	// 6. 客户端自行执行了原生 /compact（内容出现 # Resuming from a compaction）：自动清掉旧锚点
	nativeCompactedBody := []byte(`{"project":"favorable-synapse-ttvcb","requestId":"agent/c1111111-2222-3333-4444-555555555555/1700000000000/t1111111-2222-3333-4444-555555555555/99","model":"gemini-3-pro","request":{"labels":{"cascade_id":"c1111111-2222-3333-4444-555555555555"},"contents":[{"role":"user","parts":[{"text":"# Resuming from a compaction\nNative summary"}]},{"role":"model","parts":[{"text":"ok"}]},{"role":"user","parts":[{"text":"hi"}]},{"role":"model","parts":[{"text":"hello"}]}]}}`)
	sendTurn(nativeCompactedBody)
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected native compacted payload to skip proxy compaction")
	}
	if h.ensureIdleCompactor().getValidAnchor("acc:ag:c1111111", now.UnixNano()/1e6) != nil {
		t.Fatalf("expected proxy anchor to be cleared after native compaction")
	}
}

func TestIdleAutoCompact_FallbackOnSummaryErrorAndFollowMain(t *testing.T) {
	h, cfgMgr, tracker, _, lastUpstreamBody := newIdleCompactTestHarness(t)

	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	tracker.SetNowFunc(func() time.Time { return now })
	h.ensureIdleCompactor().SetNowFunc(func() time.Time { return now })

	var seenSummaryModel string
	h.ensureIdleCompactor().SetSummaryCaller(func(ctx context.Context, sessionKey, summaryModel string, summaryContents []json.RawMessage) (string, error) {
		seenSummaryModel = summaryModel
		return "", errors.New("upstream 503 unavailable")
	})

	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 60,
		MinContextTokens:  1000,
		SummaryModel:      settings.IdleCompactSummaryModelFollowMain,
		KeepRecentTurns:   2,
	})

	rawBody := buildTestConversationBody(5, strings.Repeat("hello ", 120), false)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(rawBody))
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "antigravity/hub/2.34.0 (aidev_client; os_type=windows; arch=amd64)")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 even on summary failure, got %d", rec.Code)
	}
	if seenSummaryModel != "gemini-3-pro" {
		t.Fatalf("expected follow-main summary model to resolve to gemini-3-pro, got %q", seenSummaryModel)
	}
	// 失败必须 100% 降级回传原始消息数
	envBefore, _ := parseContentsEnvelope(rawBody)
	envAfter, _ := parseContentsEnvelope(*lastUpstreamBody)
	if len(envBefore.contents) != len(envAfter.contents) {
		t.Fatalf("expected fallback to original contents count %d, got %d", len(envBefore.contents), len(envAfter.contents))
	}
}

func TestIdleAutoCompact_DefaultHTTPUpstreamE2E(t *testing.T) {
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
	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)
	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 60,
		MinContextTokens:  1000,
		SummaryModel:      "gemini-2.5-flash",
		KeepRecentTurns:   2,
	})

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)
	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)
	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)

	var seenSummaryReq, seenMainReq bool
	var summaryReqType, summaryModel, summaryURL, summaryUA, summaryStainless, summarySecCh string
	var summaryPayload map[string]interface{}
	var mainContentsCount int
	nativeUA := "antigravity/ide/2.34.0 (aidev_client; os_type=windows; arch=amd64)"

	transport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var parsed map[string]interface{}
		_ = json.Unmarshal(b, &parsed)

		if rt, _ := parsed["requestType"].(string); rt == "checkpoint" {
			seenSummaryReq = true
			summaryReqType = rt
			summaryModel, _ = parsed["model"].(string)
			summaryURL = req.URL.String()
			summaryUA = req.Header.Get("User-Agent")
			summaryStainless = req.Header.Get("X-Stainless-OS")
			summarySecCh = req.Header.Get("Sec-Ch-Ua")
			summaryPayload = parsed

			sseResp := strings.Join([]string{
				`data: {"response":{"candidates":[{"content":{"parts":[{"thought":true,"text":"internal scratchpad"}]}}]}}`,
				`data: {"response":{"candidates":[{"content":{"parts":[{"text":"1. **Task Overview**\n"}]}}]}}`,
				`data: {"response":{"candidates":[{"content":{"parts":[{"text":"Summary text"}]}}]}}`,
				`data: [DONE]`,
				"",
			}, "\n\n")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseResp)),
			}, nil
		}

		seenMainReq = true
		if env, ok := parseContentsEnvelope(b); ok {
			mainContentsCount = len(env.contents)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"main reply"}]}}],"usageMetadata":{"promptTokenCount":500,"candidatesTokenCount":5}}}` + "\n\n")),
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
		nil, nil, func(string, string) {}, func(string) string { return "" },
		func() int { return 0 }, func() int { return 1 },
		func() int64 { return 10 * 1024 * 1024 }, func() int { return 10 },
		nil, nil,
	)
	h.SettingsMgr = cfgMgr
	h.SetActivityTracker(activityTracker)
	h.client = &http.Client{Transport: transport}

	rawBody := buildTestConversationBody(6, strings.Repeat("hello ", 150), false)
	// 注入 systemInstruction 与 userAgent/enabledCreditTypes 验证完整保真透传
	var bodyMap map[string]interface{}
	_ = json.Unmarshal(rawBody, &bodyMap)
	bodyMap["userAgent"] = "antigravity"
	bodyMap["enabledCreditTypes"] = []string{"GOOGLE_ONE_AI"}
	if innerReq, ok := bodyMap["request"].(map[string]interface{}); ok {
		innerReq["systemInstruction"] = map[string]interface{}{
			"parts": []map[string]string{{"text": "System prompt"}},
		}
	}
	rawBody, _ = json.Marshal(bodyMap)

	req := httptest.NewRequest(http.MethodPost, "https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(rawBody))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", nativeUA)
	req.Header.Set("X-Stainless-OS", "Windows")
	req.Header.Set("Sec-Ch-Ua", `"Chromium"`)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if !seenSummaryReq || !seenMainReq {
		t.Fatalf("expected both summary (%v) and main (%v) requests", seenSummaryReq, seenMainReq)
	}
	wantURL := "https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse"
	if summaryURL != wantURL {
		t.Fatalf("expected official SSE URL %q, got %q", wantURL, summaryURL)
	}
	if summaryUA != nativeUA {
		t.Fatalf("expected native User-Agent %q inherited by checkpoint, got %q", nativeUA, summaryUA)
	}
	if summaryStainless != "" || summarySecCh != "" {
		t.Fatalf("expected conflicting headers stripped, got X-Stainless-OS=%q Sec-Ch-Ua=%q", summaryStainless, summarySecCh)
	}
	if summaryReqType != "checkpoint" || summaryModel != "gemini-2.5-flash" {
		t.Fatalf("unexpected summary requestType=%q model=%q", summaryReqType, summaryModel)
	}
	if reqID, _ := summaryPayload["requestId"].(string); !strings.HasPrefix(reqID, "checkpoint/") {
		t.Fatalf("expected checkpoint/<uuidv4> requestId, got %q", reqID)
	}
	if proj, _ := summaryPayload["project"].(string); proj != "proj-real-1" {
		t.Fatalf("expected account own project proj-real-1, got %q", proj)
	}
	inner, _ := summaryPayload["request"].(map[string]interface{})
	if inner == nil {
		t.Fatalf("missing inner request map in summary payload")
	}
	if _, hasTools := inner["tools"]; hasTools {
		t.Fatalf("expected no tools in checkpoint request")
	}
	if _, hasSys := inner["systemInstruction"]; !hasSys {
		t.Fatalf("expected systemInstruction preserved in checkpoint request")
	}
	wantSessionID := account.AccountSessionID("acc-1", "acc:ag:c1111111")
	if gotSID, _ := inner["sessionId"].(string); gotSID != wantSessionID {
		t.Fatalf("expected sessionId %q, got %q", wantSessionID, gotSID)
	}
	genCfg, _ := inner["generationConfig"].(map[string]interface{})
	if _, hasTemp := genCfg["temperature"]; hasTemp {
		t.Fatalf("expected no non-standard temperature in checkpoint generationConfig")
	}
	if mainContentsCount != 4 {
		t.Fatalf("expected compacted main contents count=4 (summary merged into recent[0], no fake model ack), got %d", mainContentsCount)
	}
}

func TestIdleAutoCompact_NoSharedProjectFallbackAndNonNativeUA(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)
	accMgr.SetAntigravityCliVersion("2.35.0")
	accMgr.AddAccount(&account.Account{
		ID:          "acc-no-proj",
		Email:       "noproj@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.test-no-proj",
		ProjectID:   "",
		Enabled:     true,
	})
	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)
	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 60,
		MinContextTokens:  1000,
		SummaryModel:      settings.IdleCompactSummaryModelFollowMain,
		KeepRecentTurns:   2,
	})

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)
	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)
	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)

	var seenSummaryUA string
	var summaryRawPayload []byte

	transport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var parsed map[string]interface{}
		_ = json.Unmarshal(b, &parsed)
		if rt, _ := parsed["requestType"].(string); rt == "checkpoint" {
			seenSummaryUA = req.Header.Get("User-Agent")
			summaryRawPayload = b
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"1. **Task Overview**\\nok\"}]}}]}}\n\n")),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"done\"}]}}]}}\n\n")),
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
		nil, nil, func(string, string) {},
		func(key string) string {
			if key == "default" {
				return "shared-default-project-leak"
			}
			return ""
		},
		func() int { return 0 }, func() int { return 1 },
		func() int64 { return 10 * 1024 * 1024 }, func() int { return 10 },
		nil, nil,
	)
	h.SettingsMgr = cfgMgr
	h.SetActivityTracker(activityTracker)
	h.client = &http.Client{Transport: transport}

	rawBody := buildTestConversationBody(6, strings.Repeat("hello ", 150), false)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(rawBody))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) Code/1.95.0")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	wantUA := accMgr.GetAntigravityUserAgent()
	if seenSummaryUA != wantUA {
		t.Fatalf("expected non-native client checkpoint UA %q, got %q", wantUA, seenSummaryUA)
	}
	var payloadMap map[string]interface{}
	if err := json.Unmarshal(summaryRawPayload, &payloadMap); err != nil {
		t.Fatalf("unmarshal summary payload failed: %v", err)
	}
	if _, hasProj := payloadMap["project"]; hasProj {
		t.Fatalf("expected project field omitted when account has no own project, got %v", payloadMap["project"])
	}
	if strings.Contains(string(summaryRawPayload), "favorable-synapse-ttvcb") || strings.Contains(string(summaryRawPayload), "shared-default-project-leak") {
		t.Fatalf("unexpected shared/default project leaked into checkpoint payload: %s", string(summaryRawPayload))
	}
}

func TestIdleAutoCompact_TokenRefreshOn401AndModelFallback(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:              "acc-1",
		Email:           "acc1@example.com",
		Provider:        "antigravity",
		AccessToken:     "ya29.expired-token",
		RefreshToken:    "refresh-tok-1",
		ProjectID:       "proj-own-1",
		SupportedModels: []string{"gemini-3-pro"},
		Enabled:         true,
	})
	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)
	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 60,
		MinContextTokens:  1000,
		SummaryModel:      "gemini-2.5-flash",
		KeepRecentTurns:   2,
	})

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)
	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)
	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)

	var refreshCalls int32
	var summaryAttempts int32
	var summaryAuths []string
	var summaryModels []string
	var mainAuth string

	transport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var parsed map[string]interface{}
		_ = json.Unmarshal(b, &parsed)
		if rt, _ := parsed["requestType"].(string); rt == "checkpoint" {
			n := atomic.AddInt32(&summaryAttempts, 1)
			summaryAuths = append(summaryAuths, req.Header.Get("Authorization"))
			m, _ := parsed["model"].(string)
			summaryModels = append(summaryModels, m)
			if n == 1 {
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":401,"message":"token expired"}}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"1. **Task Overview**\\nRefreshed summary\"}]}}]}}\n\n")),
			}, nil
		}
		mainAuth = req.Header.Get("Authorization")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"main ok\"}]}}]}}\n\n")),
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
		func(acc *account.Account) (string, error) {
			atomic.AddInt32(&refreshCalls, 1)
			return "ya29.refreshed-token", nil
		},
		func(string, string) {}, func(string) string { return "" },
		func() int { return 0 }, func() int { return 1 },
		func() int64 { return 10 * 1024 * 1024 }, func() int { return 10 },
		nil, nil,
	)
	h.SettingsMgr = cfgMgr
	h.SetActivityTracker(activityTracker)
	h.client = &http.Client{Transport: transport}

	rawBody := buildTestConversationBody(6, strings.Repeat("hello ", 150), false)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(rawBody))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "antigravity/ide/2.34.0 (aidev_client; os_type=windows; arch=amd64)")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if atomic.LoadInt32(&refreshCalls) != 1 {
		t.Fatalf("expected 1 token refresh on 401, got %d", refreshCalls)
	}
	if atomic.LoadInt32(&summaryAttempts) != 2 {
		t.Fatalf("expected 2 summary attempts (401 + retry 200), got %d", summaryAttempts)
	}
	if len(summaryModels) < 2 || summaryModels[0] != "gemini-3-pro" || summaryModels[1] != "gemini-3-pro" {
		t.Fatalf("expected unsupported summary model to fall back to main model gemini-3-pro, got %v", summaryModels)
	}
	if summaryAuths[0] != "Bearer ya29.expired-token" || summaryAuths[1] != "Bearer ya29.refreshed-token" {
		t.Fatalf("unexpected summary auth sequence: %v", summaryAuths)
	}
	if mainAuth != "Bearer ya29.refreshed-token" {
		t.Fatalf("expected main request to reuse refreshed token on aligned account, got %q", mainAuth)
	}
}

func TestIdleAutoCompact_InPlaceJSONOrderNoHTMLEscapeAndRecompact(t *testing.T) {
	h, cfgMgr, tracker, _, lastUpstreamBody := newIdleCompactTestHarness(t)

	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	tracker.SetNowFunc(func() time.Time { return now })
	h.ensureIdleCompactor().SetNowFunc(func() time.Time { return now })

	var summaryCalls int32
	h.ensureIdleCompactor().SetSummaryCaller(func(ctx context.Context, sessionKey, summaryModel string, summaryContents []json.RawMessage) (string, error) {
		n := atomic.AddInt32(&summaryCalls, 1)
		return fmt.Sprintf("1. **Task Overview**\nRound %d with <xmlTag> & symbol", n), nil
	})

	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 60,
		MinContextTokens:  1000,
		SummaryModel:      settings.IdleCompactSummaryModelFollowMain,
		KeepRecentTurns:   2,
	})

	makeHandOrderedPayload := func(turns int) []byte {
		pad := strings.Repeat("token ", 160)
		var items []string
		for i := 0; i < turns; i++ {
			uText := fmt.Sprintf("User turn %d check <tag> && %s", i+1, pad)
			mText := fmt.Sprintf("Model turn %d ok %s", i+1, pad)
			items = append(items, fmt.Sprintf(`{"role":"user","parts":[{"text":%q}]}`, uText))
			items = append(items, fmt.Sprintf(`{"role":"model","parts":[{"text":%q}]}`, mText))
		}
		// 刻意构造非字母序的官方典型字段顺序:
		// 顶层: project -> requestId -> request -> model -> userAgent -> requestType -> enabledCreditTypes
		// 内层: systemInstruction -> contents -> tools -> labels -> sessionId
		raw := fmt.Sprintf(
			`{"project":"proj-real-1","requestId":"agent/d1111111-2222-3333-4444-555555555555/1700000000000/t2222222-2222-3333-4444-555555555555/1","request":{"systemInstruction":{"parts":[{"text":"sys <rule> && 1"}]},"contents":[%s],"tools":[{"functionDeclarations":["read_file"]}],"labels":{"cascade_id":"d1111111-2222-3333-4444-555555555555","last_step_index":"12"},"sessionId":"-3750763034362895579"},"model":"gemini-3-pro","userAgent":"antigravity","requestType":"agent","enabledCreditTypes":["GOOGLE_ONE_AI"]}`,
			strings.Join(items, ","),
		)
		return []byte(raw)
	}

	send := func(body []byte) {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer ya29.client-token")
		req.Header.Set("User-Agent", "antigravity/ide/2.37.0 (aidev_client; os_type=windows; arch=amd64)")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	}

	// 1. 首轮冷恢复触发第 1 次压缩 (6 轮 12 条 -> 保留最近 2 轮 4 条，摘要合入第 1 条 recent[0])
	body1 := makeHandOrderedPayload(6)
	send(body1)
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected 1st compaction, got %d", summaryCalls)
	}

	out1 := string(*lastUpstreamBody)
	// 验证顶层键序未被 Go json.Marshal 字母序重排: project -> requestId -> request -> model -> userAgent -> requestType -> enabledCreditTypes
	idxProj := strings.Index(out1, `"project":`)
	idxReqID := strings.Index(out1, `"requestId":`)
	idxReq := strings.Index(out1, `"request":`)
	idxModel := strings.Index(out1, `"model":`)
	idxUA := strings.Index(out1, `"userAgent":`)
	idxRT := strings.Index(out1, `"requestType":`)
	idxCred := strings.Index(out1, `"enabledCreditTypes":`)
	if !(0 <= idxProj && idxProj < idxReqID && idxReqID < idxReq && idxReq < idxModel && idxModel < idxUA && idxUA < idxRT && idxRT < idxCred) {
		t.Fatalf("top-level JSON key order was altered: proj=%d reqId=%d req=%d model=%d ua=%d rt=%d cred=%d", idxProj, idxReqID, idxReq, idxModel, idxUA, idxRT, idxCred)
	}
	// 验证 request 内层键序未被重排: systemInstruction -> contents -> tools -> labels -> sessionId
	idxSys := strings.Index(out1, `"systemInstruction":`)
	idxContents := strings.Index(out1, `"contents":`)
	idxTools := strings.Index(out1, `"tools":`)
	idxLabels := strings.Index(out1, `"labels":`)
	idxSID := strings.Index(out1, `"sessionId":`)
	if !(idxReq < idxSys && idxSys < idxContents && idxContents < idxTools && idxTools < idxLabels && idxLabels < idxSID) {
		t.Fatalf("inner request JSON key order was altered: sys=%d contents=%d tools=%d labels=%d sid=%d", idxSys, idxContents, idxTools, idxLabels, idxSID)
	}
	// 验证无 HTML 转义，且无伪造 model 确认文案
	for _, forbidden := range []string{`\u003c`, `\u003e`, `\u0026`, `Understood. I have absorbed`} {
		if strings.Contains(out1, forbidden) {
			t.Fatalf("found forbidden escaped/synthetic token %q in compacted payload", forbidden)
		}
	}
	for _, required := range []string{`<CONTEXT_SUMMARY>`, `</CONTEXT_SUMMARY>`, `<xmlTag> & symbol`, `<tag> &&`, `<rule> && 1`} {
		if !strings.Contains(out1, required) {
			t.Fatalf("expected raw unescaped substring %q in compacted payload", required)
		}
	}
	envOut1, ok := parseContentsEnvelope(*lastUpstreamBody)
	if !ok || len(envOut1.contents) != 4 {
		t.Fatalf("expected 4 contents after 1st compaction, got %d", len(envOut1.contents))
	}

	// 2. 紧接着继续对话追加 3 轮（未超时）：命中锚点复用，summaryCalls 仍为 1
	now = now.Add(15 * time.Second)
	body2 := makeHandOrderedPayload(9)
	send(body2)
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected anchor reuse without extra summary call, got %d", summaryCalls)
	}
	envOut2, _ := parseContentsEnvelope(*lastUpstreamBody)
	// 第 1 次锚点替换前 5 条为 1 条，追加 3 轮(6 条) => 总 4 + 6 = 10 条
	if len(envOut2.contents) != 10 {
		t.Fatalf("expected 10 contents on anchor reuse (4 + 6), got %d", len(envOut2.contents))
	}

	// 3. 再次闲置超时（> 60s）且上下文仍超门槛：触发二次重压缩！
	now = now.Add(2 * time.Minute)
	send(body2)
	if atomic.LoadInt32(&summaryCalls) != 2 {
		t.Fatalf("expected 2nd re-compaction after idle timeout, got %d", summaryCalls)
	}
	out3 := string(*lastUpstreamBody)
	if !strings.Contains(out3, "Round 2 with <xmlTag> & symbol") {
		t.Fatalf("expected Round 2 summary in re-compacted body")
	}
	envOut3, _ := parseContentsEnvelope(*lastUpstreamBody)
	if len(envOut3.contents) != 4 {
		t.Fatalf("expected 4 contents after 2nd compaction, got %d", len(envOut3.contents))
	}

	// 4. 二次重压缩后继续追加 1 轮未超时：命中更新后的新锚点复用（无重复 recent[0]）
	now = now.Add(10 * time.Second)
	body3 := makeHandOrderedPayload(10)
	send(body3)
	if atomic.LoadInt32(&summaryCalls) != 2 {
		t.Fatalf("expected 2nd anchor reuse without 3rd summary call, got %d", summaryCalls)
	}
	envOut4, _ := parseContentsEnvelope(*lastUpstreamBody)
	if len(envOut4.contents) != 6 {
		t.Fatalf("expected 6 contents after 2nd anchor reuse (4 + 2), got %d", len(envOut4.contents))
	}
}

func TestIdleAutoCompact_MissingBindingBypassesIdleThreshold(t *testing.T) {
	h, cfgMgr, tracker, _, _ := newIdleCompactTestHarness(t)

	now := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	tracker.SetNowFunc(func() time.Time { return now })
	h.ensureIdleCompactor().SetNowFunc(func() time.Time { return now })

	var summaryCalls int32
	h.ensureIdleCompactor().SetSummaryCaller(func(ctx context.Context, sessionKey, summaryModel string, summaryContents []json.RawMessage) (string, error) {
		n := atomic.AddInt32(&summaryCalls, 1)
		return fmt.Sprintf("1. **Task Overview**\nBypass idle round %d", n), nil
	})

	// 配置较长的时间阈值 (3600s = 1h)，上下文门槛 2500 tokens
	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 3600,
		MinContextTokens:  2500,
		SummaryModel:      settings.IdleCompactSummaryModelFollowMain,
		KeepRecentTurns:   2,
	})

	sendTurn := func(body []byte) {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer ya29.client-token")
		req.Header.Set("User-Agent", "antigravity/ide/2.37.0 (aidev_client; os_type=windows; arch=amd64)")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	}

	// 1. 首轮短对话建立活跃绑定（< MinContextTokens，不压缩）
	shortBody := buildTestConversationBody(2, "short warmup", false)
	sendTurn(shortBody)
	sessionKey := "acc:ag:c1111111"
	if !h.sessionRouter.HasBinding(sessionKey) {
		t.Fatalf("expected active binding created after 1st turn")
	}
	if atomic.LoadInt32(&summaryCalls) != 0 {
		t.Fatalf("expected 0 summary calls on short turn")
	}

	// 2. 活跃绑定存在且只隔 2 分钟（< 3600s），即使长上下文仍严格受时间阈值保护，不触发压缩
	now = now.Add(2 * time.Minute)
	longBody := buildTestConversationBody(6, strings.Repeat("token ", 180), false)
	sendTurn(longBody)
	if atomic.LoadInt32(&summaryCalls) != 0 {
		t.Fatalf("expected 0 summary calls while active binding exists and idle < threshold, got %d", summaryCalls)
	}

	// 3. 模拟该会话已不在「会话绑定关系」中显示（如超时 GC 淘汰、重启未载入或手动清空/解绑），
	// 虽然 ActivityTracker 记录仍在且时间仅隔 2 分钟（< 3600s），但因无有效绑定应直接跳过时间阈值按上下文压缩！
	h.sessionRouter.UnbindSession(sessionKey)
	if h.sessionRouter.HasBinding(sessionKey) {
		t.Fatalf("expected binding removed after UnbindSession")
	}
	now = now.Add(2 * time.Minute)
	sendTurn(longBody)
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected compaction triggered immediately when session binding missing, got %d", summaryCalls)
	}

	// 4. 锚点已建立后：若有效上下文低于 MinContextTokens，即使解绑也直接复用锚点不重复调用摘要；
	// 当追加多轮对话使有效上下文 >= MinContextTokens 且无绑定时，跳过时间阈值触发二次重压缩。
	envLong, _ := parseContentsEnvelope(longBody)
	extraMsg1, _ := json.Marshal(map[string]interface{}{"role": "user", "parts": []map[string]string{{"text": strings.Repeat("extra context ", 250)}}})
	extraAck1, _ := json.Marshal(map[string]interface{}{"role": "model", "parts": []map[string]string{{"text": "ok 1"}}})
	extraMsg2, _ := json.Marshal(map[string]interface{}{"role": "user", "parts": []map[string]string{{"text": strings.Repeat("more context ", 250)}}})
	extraAck2, _ := json.Marshal(map[string]interface{}{"role": "model", "parts": []map[string]string{{"text": "ok 2"}}})
	biggerBody, _ := envLong.marshalWithContents(append(envLong.contents, extraMsg1, extraAck1, extraMsg2, extraAck2))

	// 先保留绑定快速追问：命中锚点复用（未超时间阈值不重压）
	now = now.Add(10 * time.Second)
	sendTurn(biggerBody)
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected anchor reuse while active binding exists and idle < threshold, got %d", summaryCalls)
	}

	// 再解绑会话（模拟绑定表已淘汰），未超时间阈值但有效上下文 >= MinContextTokens -> 触发二次重压缩
	h.sessionRouter.UnbindSession(sessionKey)
	now = now.Add(10 * time.Second)
	sendTurn(biggerBody)
	if atomic.LoadInt32(&summaryCalls) != 2 {
		t.Fatalf("expected re-compaction when anchor effective context >= threshold and binding missing, got %d", summaryCalls)
	}
}

func TestIdleAutoCompact_NativeCompactedSessionRegrows(t *testing.T) {
	h, cfgMgr, tracker, _, lastUpstreamBody := newIdleCompactTestHarness(t)

	now := time.Date(2026, 12, 2, 15, 15, 0, 0, time.UTC)
	tracker.SetNowFunc(func() time.Time { return now })
	h.ensureIdleCompactor().SetNowFunc(func() time.Time { return now })

	var summaryCalls int32
	h.ensureIdleCompactor().SetSummaryCaller(func(ctx context.Context, sessionKey, summaryModel string, summaryContents []json.RawMessage) (string, error) {
		atomic.AddInt32(&summaryCalls, 1)
		return "1. **Task Overview**\nContinued after native compact and grew past 120k.", nil
	})

	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 600,
		MinContextTokens:  3000,
		SummaryModel:      settings.IdleCompactSummaryModelFollowMain,
		KeepRecentTurns:   2,
	})

	sendTurn := func(body []byte) {
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer ya29.client-token")
		req.Header.Set("User-Agent", "antigravity/ide/2.37.0 (aidev_client; os_type=windows; arch=amd64)")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	}

	sessionKey := "acc:ag:c1111111"
	// 1. 客户端在上一轮达到 180k 后刚执行完原生 /compact（Tracker 仍残留高额 LastInTokens，但当前包体已收缩成 <CONTEXT_SUMMARY> 短上下文）
	tracker.Record(sessionKey, 180000, "gemini-4-hydrogen-high")
	freshNativeCompactBody := []byte(`{"project":"favorable-synapse-ttvcb","requestId":"agent/c1111111-2222-3333-4444-555555555555/1700000000000/t1111111-2222-3333-4444-555555555555/10","model":"gemini-4-hydrogen-high","request":{"labels":{"cascade_id":"c1111111-2222-3333-4444-555555555555"},"contents":[{"role":"user","parts":[{"text":"<CONTEXT_SUMMARY>\nThe following is a summary of the conversation history...\n\nThis summary was generated at 2026-12-02T15:15:39+08:00"}]},{"role":"model","parts":[{"text":"Ready to continue."}]},{"role":"user","parts":[{"text":"Continue fixing"}]},{"role":"model","parts":[{"text":"Working on it."}]}]}}`)
	now = now.Add(15 * time.Minute)
	sendTurn(freshNativeCompactBody)
	if atomic.LoadInt32(&summaryCalls) != 0 {
		t.Fatalf("expected freshly native-compacted short payload NOT to trigger proxy re-compaction despite stale LastInTokens, got %d", summaryCalls)
	}

	// 2. 同一会话继续对话，contents[0] 仍保留历史 <CONTEXT_SUMMARY>，但后续多轮累加已再次突破阈值；
	// 闲置 12 分钟且绑定关系失效后，必须能够正常触发代理超时压缩（绝不可被 <CONTEXT_SUMMARY> 永久拦截）
	var grownContents []map[string]interface{}
	grownContents = append(grownContents,
		map[string]interface{}{"role": "user", "parts": []map[string]string{{"text": "<CONTEXT_SUMMARY>\nThis summary was generated at 2026-12-02T15:15:39+08:00\nEarlier work"}}},
		map[string]interface{}{"role": "model", "parts": []map[string]string{{"text": "Understood, continuing."}}},
	)
	for i := 0; i < 6; i++ {
		grownContents = append(grownContents,
			map[string]interface{}{"role": "user", "parts": []map[string]string{{"text": fmt.Sprintf("Follow-up step %d %s", i+1, strings.Repeat("context ", 260))}}},
			map[string]interface{}{"role": "model", "parts": []map[string]string{{"text": fmt.Sprintf("Result step %d %s", i+1, strings.Repeat("analysis ", 260))}}},
		)
	}
	grownPayload := map[string]interface{}{
		"project":     "favorable-synapse-ttvcb",
		"requestId":   "agent/c1111111-2222-3333-4444-555555555555/1700000000000/t1111111-2222-3333-4444-555555555555/45",
		"model":       "gemini-4-hydrogen-high",
		"requestType": "agent",
		"request": map[string]interface{}{
			"labels":   map[string]string{"cascade_id": "c1111111-2222-3333-4444-555555555555"},
			"contents": grownContents,
		},
	}
	grownBytes, _ := json.Marshal(grownPayload)

	h.sessionRouter.UnbindSession(sessionKey)
	now = now.Add(12 * time.Minute)
	sendTurn(grownBytes)
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected re-grown session starting with <CONTEXT_SUMMARY> to trigger proxy compaction, got %d calls", summaryCalls)
	}
	if !strings.Contains(string(*lastUpstreamBody), "Continued after native compact") {
		t.Fatalf("expected upstream payload to carry newly generated summary")
	}
}

func TestIdleAutoCompact_ToolChainSinglePureUserTurnFallback(t *testing.T) {
	h, cfgMgr, tracker, _, lastUpstreamBody := newIdleCompactTestHarness(t)

	now := time.Date(2026, 12, 2, 15, 30, 0, 0, time.UTC)
	tracker.SetNowFunc(func() time.Time { return now })
	h.ensureIdleCompactor().SetNowFunc(func() time.Time { return now })

	var summaryCalls int32
	h.ensureIdleCompactor().SetSummaryCaller(func(ctx context.Context, sessionKey, summaryModel string, summaryContents []json.RawMessage) (string, error) {
		atomic.AddInt32(&summaryCalls, 1)
		return "1. **Task Overview**\nTool chain compacted safely.", nil
	})

	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 600,
		MinContextTokens:  2000,
		SummaryModel:      settings.IdleCompactSummaryModelFollowMain,
		KeepRecentTurns:   2,
	})

	// 构造仅有 1 个纯 user 起点 + 连续 6 组 model(functionCall) / user(functionResponse) 的 Agent 工具调用长会话
	var contents []map[string]interface{}
	contents = append(contents, map[string]interface{}{
		"role":  "user",
		"parts": []map[string]string{{"text": "<CONTEXT_SUMMARY>\nPrior context\n\n" + strings.Repeat("task ", 200)}},
	})
	for i := 0; i < 6; i++ {
		contents = append(contents,
			map[string]interface{}{
				"role": "model",
				"parts": []map[string]interface{}{
					{"thoughtSignature": fmt.Sprintf("sig-%d", i), "functionCall": map[string]interface{}{"name": "read_file", "args": map[string]string{"path": fmt.Sprintf("f%d.go", i)}}},
				},
			},
			map[string]interface{}{
				"role": "user",
				"parts": []map[string]interface{}{
					{"functionResponse": map[string]interface{}{"name": "read_file", "response": map[string]string{"content": strings.Repeat("code ", 300)}}},
				},
			},
		)
	}
	payload := map[string]interface{}{
		"project":     "favorable-synapse-ttvcb",
		"requestId":   "agent/d2222222-2222-3333-4444-555555555555/1700000000000/t2222222-2222-3333-4444-555555555555/1",
		"model":       "gemini-4-hydrogen-high",
		"requestType": "agent",
		"request": map[string]interface{}{
			"labels":   map[string]string{"cascade_id": "d2222222-2222-3333-4444-555555555555"},
			"contents": contents,
		},
	}
	bodyBytes, _ := json.Marshal(payload)

	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(bodyBytes))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "antigravity/ide/2.37.0 (aidev_client; os_type=windows; arch=amd64)")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected tool-chain fallback split to compact, got %d summary calls", summaryCalls)
	}

	envOut, ok := parseContentsEnvelope(*lastUpstreamBody)
	if !ok || len(envOut.contents) < 3 {
		t.Fatalf("expected compacted envelope with >=3 messages, got %d", len(envOut.contents))
	}
	// 验证首条为独立 user 摘要、次条为成对保留的 model(functionCall)，角色交替严格合法
	var m0, m1 compactRawContent
	_ = json.Unmarshal(envOut.contents[0], &m0)
	_ = json.Unmarshal(envOut.contents[1], &m1)
	if m0.Role != "user" || !strings.Contains(string(envOut.contents[0]), "<CONTEXT_SUMMARY>") {
		t.Fatalf("expected standalone user summary at contents[0], got role=%s", m0.Role)
	}
	if m1.Role != "model" {
		t.Fatalf("expected model(functionCall) preserved at contents[1], got role=%s", m1.Role)
	}

	// 验证下一轮追加后能严格按 Anchor PrefixCount 复用，且不会发生偏移错位
	extraModel, _ := json.Marshal(map[string]interface{}{"role": "model", "parts": []map[string]string{{"text": "All checked."}}})
	extraUser, _ := json.Marshal(map[string]interface{}{"role": "user", "parts": []map[string]string{{"text": "Thanks!"}}})
	envIn, _ := parseContentsEnvelope(bodyBytes)
	nextBody, _ := envIn.marshalWithContents(append(envIn.contents, extraModel, extraUser))
	now = now.Add(10 * time.Second)
	req2 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18443/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(nextBody))
	req2.RemoteAddr = "127.0.0.1:1234"
	req2.Header.Set("Authorization", "Bearer ya29.client-token")
	req2.Header.Set("User-Agent", "antigravity/ide/2.37.0 (aidev_client; os_type=windows; arch=amd64)")
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 on reuse turn, got %d", rec2.Code)
	}
	if atomic.LoadInt32(&summaryCalls) != 1 {
		t.Fatalf("expected anchor reuse without re-compacting, got %d calls", summaryCalls)
	}
	envOut2, _ := parseContentsEnvelope(*lastUpstreamBody)
	if len(envOut2.contents) != len(envOut.contents)+2 {
		t.Fatalf("expected anchor reuse length %d+2=%d, got %d", len(envOut.contents), len(envOut.contents)+2, len(envOut2.contents))
	}
}

func TestIdleAutoCompact_HeaderInheritanceJSONOrderAndPromptRole(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:              "acc-1",
		Email:           "acc1@example.com",
		Provider:        "antigravity",
		AccessToken:     "ya29.secret-pool-token",
		ProjectID:       "proj-real-1",
		SupportedModels: []string{"gemini-3-pro", "gemini-2.5-flash"},
		Enabled:         true,
	})
	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)
	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 60,
		MinContextTokens:  1000,
		SummaryModel:      "gemini-2.5-flash",
		KeepRecentTurns:   2,
	})

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)
	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)
	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)
	statsTracker := stats.NewTracker(pricingMgr)

	var summaryHeader http.Header
	var summaryRawJSON string

	transport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		if strings.Contains(string(b), `"requestType":"checkpoint"`) {
			summaryHeader = req.Header.Clone()
			summaryRawJSON = string(b)
			sseResp := `data: {"response":{"candidates":[{"content":{"parts":[{"text":"1. **Task Overview**\nSummary text"}]}}],"usageMetadata":{"promptTokenCount":1200,"candidatesTokenCount":45,"cachedContentTokenCount":300},"modelVersion":"gemini-2.5-flash-preview"}}` + "\n\ndata: [DONE]\n\n"
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseResp)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"main ok"}]}}],"usageMetadata":{"promptTokenCount":400,"candidatesTokenCount":12}}}` + "\n\n")),
		}, nil
	})

	h := NewProxyHandler(
		accMgr, sessionRouter, statsTracker, stats.NewUsageTracker(pricingMgr),
		stats.NewRetryErrorLogger(), stats.NewPacketCapturer(nil, nil, func() bool { return false }),
		func(s string) { t.Log(s) }, nil, nil, func(string, string) {}, func(string) string { return "" },
		func() int { return 0 }, func() int { return 1 },
		func() int64 { return 10 * 1024 * 1024 }, func() int { return 10 }, nil, nil,
	)
	h.SettingsMgr = cfgMgr
	h.SetActivityTracker(activityTracker)
	h.client = &http.Client{Transport: transport}

	// 构造旧切片结尾刚好为 user 角色（奇数条 older），验证不再伪造 model:"Understood." 消息
	var contents []map[string]interface{}
	for i := 0; i < 3; i++ {
		contents = append(contents,
			map[string]interface{}{"role": "user", "parts": []map[string]string{{"text": fmt.Sprintf("U%d %s", i, strings.Repeat("ctx ", 350))}}},
			map[string]interface{}{"role": "model", "parts": []map[string]string{{"text": fmt.Sprintf("M%d ok", i)}}},
		)
	}
	// 加一个单独的 user，使 older 结尾角色为 user（recent 保留后 2 轮 = 4 条，前面剩 3 条: U0, M0, U1）
	contents = append(contents,
		map[string]interface{}{"role": "user", "parts": []map[string]string{{"text": "U3 final question"}}},
		map[string]interface{}{"role": "model", "parts": []map[string]string{{"text": "M3 answer"}}},
	)
	payload := map[string]interface{}{
		"project":     "favorable-synapse-ttvcb",
		"requestId":   "agent/f1111111-2222-3333-4444-555555555555/1700000000000/tf111111-2222-3333-4444-555555555555/1",
		"model":       "gemini-3-pro",
		"requestType": "agent",
		"request": map[string]interface{}{
			"labels":   map[string]string{"cascade_id": "f1111111-2222-3333-4444-555555555555"},
			"contents": contents,
		},
	}
	rawBody, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(rawBody))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "antigravity/ide/2.38.0 (aidev_client; os_type=windows; arch=amd64)")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("X-Client-Device-Id", "dev-12345")
	req.Header.Set("X-Antigravity-Req-ID", "leak-should-strip")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if summaryHeader == nil {
		t.Fatalf("expected summary request header captured")
	}
	if got := summaryHeader.Get("X-Client-Device-Id"); got != "dev-12345" {
		t.Fatalf("expected client feature header X-Client-Device-Id inherited, got %q", got)
	}
	if got := summaryHeader.Get("Accept"); got != "text/event-stream" {
		t.Fatalf("expected Accept header inherited, got %q", got)
	}
	if got := summaryHeader.Get("X-Antigravity-Req-ID"); got != "" {
		t.Fatalf("expected internal header X-Antigravity-Req-ID stripped, got %q", got)
	}
	// 验证固定结构化 JSON 键序（project 在 requestId 之前，requestId 在 model 之前，request 在最后）
	idxProj := strings.Index(summaryRawJSON, `"project":`)
	idxReqID := strings.Index(summaryRawJSON, `"requestId":`)
	idxModel := strings.Index(summaryRawJSON, `"model":`)
	idxReq := strings.Index(summaryRawJSON, `"request":`)
	if !(idxProj >= 0 && idxProj < idxReqID && idxReqID < idxModel && idxModel < idxReq) {
		t.Fatalf("unexpected JSON key ordering in summary payload: proj=%d reqId=%d model=%d req=%d", idxProj, idxReqID, idxModel, idxReq)
	}
	// 验证无伪造 Understood 回复
	if strings.Contains(summaryRawJSON, `"Understood."`) {
		t.Fatalf("expected no synthetic Understood model message when older ends with user role")
	}

	// 验证请求日志已记录本条上下文压缩请求，且标记 IsCompact=true 且脱敏 Authorization
	payloadData := statsTracker.GetPayload(nil)
	liteLogs, _ := payloadData["requests"].([]stats.RequestLogLite)
	var foundCompact *stats.RequestLogLite
	for i := range liteLogs {
		if liteLogs[i].IsCompact {
			foundCompact = &liteLogs[i]
			break
		}
	}
	if foundCompact == nil {
		t.Fatalf("expected a compact RequestLogLite entry with IsCompact=true in statsTracker, got %d logs", len(liteLogs))
	}
	if foundCompact.Model != "gemini-2.5-flash" || foundCompact.HitModel != "gemini-2.5-flash-preview" {
		t.Fatalf("unexpected compact log models: model=%q hitModel=%q", foundCompact.Model, foundCompact.HitModel)
	}
	if foundCompact.InTokens != 1200 || foundCompact.OutTokens != 45 || foundCompact.CachedTokens != 300 {
		t.Fatalf("unexpected compact log token usage: %+v", *foundCompact)
	}
	if foundCompact.Account != "acc1@example.com" || foundCompact.CacheStatus != "HIT" {
		t.Fatalf("unexpected compact log account/cacheStatus: account=%q cache=%q", foundCompact.Account, foundCompact.CacheStatus)
	}
	reqBodyDetails, reqHeadersDetails := statsTracker.GetRequestDetails(foundCompact.ID)
	if reqBodyDetails == nil || reqHeadersDetails == nil {
		t.Fatalf("expected RequestLog details found by id %q", foundCompact.ID)
	}
	hdrMap, _ := reqHeadersDetails.(map[string]interface{})
	if authVal, _ := hdrMap["Authorization"].(string); authVal != "Bearer ***" {
		t.Fatalf("expected Authorization header masked in RequestLog, got %q", authVal)
	}
}

func TestIdleAutoCompact_SameAccountAlignmentNoSplitBorrow(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)
	// A 号支持主模型但不支持摘要模型；B 号支持摘要模型但不支持主模型 -> 不得借用 B 号摘要，应同号 A 回退主模型
	accMgr.AddAccount(&account.Account{
		ID:              "acc-a",
		Email:           "a@example.com",
		Provider:        "antigravity",
		AccessToken:     "ya29.token-a",
		ProjectID:       "proj-a",
		SupportedModels: []string{"gemini-4-hydrogen-high"},
		Enabled:         true,
	})
	accMgr.AddAccount(&account.Account{
		ID:              "acc-b",
		Email:           "b@example.com",
		Provider:        "antigravity",
		AccessToken:     "ya29.token-b",
		ProjectID:       "proj-b",
		SupportedModels: []string{"gemini-3.5-flash-lite"},
		Enabled:         true,
	})
	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)
	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 60,
		MinContextTokens:  1000,
		SummaryModel:      "gemini-3.5-flash-lite",
		KeepRecentTurns:   2,
	})

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)
	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)
	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)

	var summaryAuth, summaryModel, mainAuth string
	transport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var parsed map[string]interface{}
		_ = json.Unmarshal(b, &parsed)
		if rt, _ := parsed["requestType"].(string); rt == "checkpoint" {
			summaryAuth = req.Header.Get("Authorization")
			summaryModel, _ = parsed["model"].(string)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"parts":[{"text":"1. **Task Overview**\nAligned"}]}}]}}` + "\n\n")),
			}, nil
		}
		mainAuth = req.Header.Get("Authorization")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}]}}` + "\n\n")),
		}, nil
	})

	h := NewProxyHandler(
		accMgr, sessionRouter, stats.NewTracker(pricingMgr), stats.NewUsageTracker(pricingMgr),
		stats.NewRetryErrorLogger(), stats.NewPacketCapturer(nil, nil, func() bool { return false }),
		func(s string) { t.Log(s) }, nil, nil, func(string, string) {}, func(string) string { return "" },
		func() int { return 0 }, func() int { return 1 },
		func() int64 { return 10 * 1024 * 1024 }, func() int { return 10 }, nil, nil,
	)
	h.SettingsMgr = cfgMgr
	h.SetActivityTracker(activityTracker)
	h.client = &http.Client{Transport: transport}

	rawBody := buildTestConversationBody(6, strings.Repeat("hello ", 150), false)
	// 将主模型改为 gemini-4-hydrogen-high
	rawBody = bytes.ReplaceAll(rawBody, []byte(`"gemini-3-pro"`), []byte(`"gemini-4-hydrogen-high"`))
	req := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(rawBody))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "antigravity/ide/2.38.0 (aidev_client; os_type=windows; arch=amd64)")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if summaryAuth != "Bearer ya29.token-a" || mainAuth != "Bearer ya29.token-a" {
		t.Fatalf("expected same-account alignment on acc-a, got summaryAuth=%q mainAuth=%q", summaryAuth, mainAuth)
	}
	if summaryModel != "gemini-4-hydrogen-high" {
		t.Fatalf("expected summary model fallback to main model gemini-4-hydrogen-high, got %q", summaryModel)
	}
}

func TestIdleAutoCompact_Summary403TosIsolationAndExclude(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:          "acc-tos",
		Email:       "tos@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.token-tos",
		ProjectID:   "proj-tos",
		Enabled:     true,
	})
	accMgr.AddAccount(&account.Account{
		ID:          "acc-healthy",
		Email:       "healthy@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.token-healthy",
		ProjectID:   "proj-healthy",
		Enabled:     true,
	})
	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)
	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 60,
		MinContextTokens:  1000,
		SummaryModel:      "gemini-3.5-flash-lite",
		KeepRecentTurns:   2,
	})

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)
	// 先把会话绑定到 acc-tos
	sessionRouter.GetOrAssignAccount("acc:ag:c1111111", []*account.Account{accMgr.GetAccountByID("acc-tos")}, nil)

	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)
	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)
	statsTracker := stats.NewTracker(pricingMgr)

	var mainAuth string
	transport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var parsed map[string]interface{}
		_ = json.Unmarshal(b, &parsed)
		if rt, _ := parsed["requestType"].(string); rt == "checkpoint" {
			if req.Header.Get("Authorization") == "Bearer ya29.token-tos" {
				return &http.Response{
					StatusCode: http.StatusForbidden,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":403,"message":"TOS_VIOLATION: account suspended"}}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"parts":[{"text":"1. **Task Overview**\nHealthy failover summary"}]}}]}}` + "\n\n")),
			}, nil
		}
		mainAuth = req.Header.Get("Authorization")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"main healthy"}]}}]}}` + "\n\n")),
		}, nil
	})

	h := NewProxyHandler(
		accMgr, sessionRouter, statsTracker, stats.NewUsageTracker(pricingMgr),
		stats.NewRetryErrorLogger(), stats.NewPacketCapturer(nil, nil, func() bool { return false }),
		func(s string) { t.Log(s) }, nil, nil, func(string, string) {}, func(string) string { return "" },
		func() int { return 0 }, func() int { return 1 },
		func() int64 { return 10 * 1024 * 1024 }, func() int { return 10 }, nil, nil,
	)
	h.SettingsMgr = cfgMgr
	h.SetActivityTracker(activityTracker)
	h.client = &http.Client{Transport: transport}

	rawBody := buildTestConversationBody(6, strings.Repeat("hello ", 150), false)
	req := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(rawBody))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "antigravity/ide/2.38.0 (aidev_client; os_type=windows; arch=amd64)")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after failing over from TOS account, got %d", rec.Code)
	}
	if accTos := accMgr.GetAccountByID("acc-tos"); accTos == nil || accTos.Enabled {
		t.Fatalf("expected acc-tos disabled after 403 TOS_VIOLATION during summary")
	}
	if mainAuth != "Bearer ya29.token-healthy" {
		t.Fatalf("expected main request excluded acc-tos and switched to acc-healthy, got %q", mainAuth)
	}
	// 验证失败的 403 摘要请求也被记入请求日志并带 IsCompact=true
	payloadData := statsTracker.GetPayload(nil)
	liteLogs, _ := payloadData["requests"].([]stats.RequestLogLite)
	var foundErrCompact bool
	for _, l := range liteLogs {
		if l.IsCompact && l.StatusCode == http.StatusForbidden && l.Account == "tos@example.com" {
			foundErrCompact = true
			break
		}
	}
	if !foundErrCompact {
		t.Fatalf("expected failed 403 compact request recorded in statsTracker with IsCompact=true")
	}
}

func TestIdleAutoCompact_Summary429CooldownAndSwitch(t *testing.T) {
	tempDir := t.TempDir()
	accMgr := account.NewManager()
	accMgr.Init(tempDir)
	accMgr.SetPoolMode(true)
	accMgr.AddAccount(&account.Account{
		ID:          "acc-429",
		Email:       "429@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.token-429",
		ProjectID:   "proj-429",
		Enabled:     true,
	})
	accMgr.AddAccount(&account.Account{
		ID:          "acc-ok",
		Email:       "ok@example.com",
		Provider:    "antigravity",
		AccessToken: "ya29.token-ok",
		ProjectID:   "proj-ok",
		Enabled:     true,
	})
	cfgMgr := settings.NewManager()
	cfgMgr.Init(tempDir)
	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 60,
		MinContextTokens:  1000,
		SummaryModel:      "gemini-3.5-flash-lite",
		KeepRecentTurns:   2,
	})

	sessionRouter := session.NewRouter()
	sessionRouter.Init(tempDir)
	sessionRouter.GetOrAssignAccount("acc:ag:c1111111", []*account.Account{accMgr.GetAccountByID("acc-429")}, nil)

	activityTracker := session.NewActivityTracker()
	activityTracker.Init(tempDir)
	pricingMgr := pricing.NewManager()
	pricingMgr.Init(tempDir)

	var mainAuth string
	transport := mockRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		var parsed map[string]interface{}
		_ = json.Unmarshal(b, &parsed)
		if rt, _ := parsed["requestType"].(string); rt == "checkpoint" {
			if req.Header.Get("Authorization") == "Bearer ya29.token-429" {
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":429,"message":"RESOURCE_EXHAUSTED"}}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"parts":[{"text":"1. **Task Overview**\nRecovered summary"}]}}]}}` + "\n\n")),
			}, nil
		}
		mainAuth = req.Header.Get("Authorization")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(`data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"main ok"}]}}]}}` + "\n\n")),
		}, nil
	})

	h := NewProxyHandler(
		accMgr, sessionRouter, stats.NewTracker(pricingMgr), stats.NewUsageTracker(pricingMgr),
		stats.NewRetryErrorLogger(), stats.NewPacketCapturer(nil, nil, func() bool { return false }),
		func(s string) { t.Log(s) }, nil, nil, func(string, string) {}, func(string) string { return "" },
		func() int { return 0 }, func() int { return 1 },
		func() int64 { return 10 * 1024 * 1024 }, func() int { return 10 }, nil, nil,
	)
	h.SettingsMgr = cfgMgr
	h.SetActivityTracker(activityTracker)
	h.client = &http.Client{Transport: transport}

	rawBody := buildTestConversationBody(6, strings.Repeat("hello ", 150), false)
	req := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(rawBody))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "antigravity/ide/2.38.0 (aidev_client; os_type=windows; arch=amd64)")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if acc429 := accMgr.GetAccountByID("acc-429"); acc429 == nil || acc429.CooldownUntil <= time.Now().UnixNano()/1e6 {
		t.Fatalf("expected acc-429 put into cooldown after 429 during summary")
	}
	if mainAuth != "Bearer ya29.token-ok" {
		t.Fatalf("expected main request excluded acc-429 and routed to acc-ok, got %q", mainAuth)
	}
}

func TestIdleAutoCompact_LowGainSkipDebounce(t *testing.T) {
	h, cfgMgr, tracker, _, lastUpstreamBody := newIdleCompactTestHarness(t)

	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	tracker.SetNowFunc(func() time.Time { return now })
	h.ensureIdleCompactor().SetNowFunc(func() time.Time { return now })

	var summaryCalls int32
	h.ensureIdleCompactor().SetSummaryCaller(func(ctx context.Context, sessionKey, summaryModel string, summaryContents []json.RawMessage) (string, error) {
		atomic.AddInt32(&summaryCalls, 1)
		return "1. **Task Overview**\nShould not run", nil
	})

	_ = cfgMgr.SetIdleCompactConfig(settings.IdleCompactConfig{
		Enabled:           true,
		IdleThresholdSecs: 60,
		MinContextTokens:  1000,
		SummaryModel:      settings.IdleCompactSummaryModelFollowMain,
		KeepRecentTurns:   2,
	})

	// 1. 前部仅一条既有 <CONTEXT_SUMMARY> + 1 条 model 回复，后部保留轮次已经占绝大多数 token
	payload := map[string]interface{}{
		"project":     "favorable-synapse-ttvcb",
		"requestId":   "agent/e1111111-2222-3333-4444-555555555555/1700000000000/te111111-2222-3333-4444-555555555555/1",
		"model":       "gemini-3-pro",
		"requestType": "agent",
		"request": map[string]interface{}{
			"labels": map[string]string{"cascade_id": "e1111111-2222-3333-4444-555555555555"},
			"contents": []map[string]interface{}{
				{"role": "user", "parts": []map[string]string{{"text": "<CONTEXT_SUMMARY>\nCompact prior summary"}}},
				{"role": "model", "parts": []map[string]string{{"text": "Acknowledged."}}},
				{"role": "user", "parts": []map[string]string{{"text": "Recent 1 " + strings.Repeat("work ", 300)}}},
				{"role": "model", "parts": []map[string]string{{"text": "Recent 1 reply"}}},
				{"role": "user", "parts": []map[string]string{{"text": "Recent 2 " + strings.Repeat("task ", 300)}}},
				{"role": "model", "parts": []map[string]string{{"text": "Recent 2 reply"}}},
			},
		},
	}
	bodyBytes, _ := json.Marshal(payload)

	req := httptest.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", bytes.NewReader(bodyBytes))
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("Authorization", "Bearer ya29.client-token")
	req.Header.Set("User-Agent", "antigravity/ide/2.38.0 (aidev_client; os_type=windows; arch=amd64)")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if atomic.LoadInt32(&summaryCalls) != 0 {
		t.Fatalf("expected low-gain existing summary prefix skipped without calling summary model, got %d", summaryCalls)
	}
	envAfter, _ := parseContentsEnvelope(*lastUpstreamBody)
	if len(envAfter.contents) != 6 {
		t.Fatalf("expected original 6 contents passed through unchanged, got %d", len(envAfter.contents))
	}
}
