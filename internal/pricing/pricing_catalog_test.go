package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPricingCatalog_LookupAndCache(t *testing.T) {
	var mdHits, orHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/modelsdev":
			atomic.AddInt32(&mdHits, 1)
			_, _ = w.Write([]byte(`{
				"anthropic": {
					"id": "anthropic",
					"models": {
						"claude-opus-4-6": {
							"id": "claude-opus-4-6",
							"cost": {"input": 5.0, "output": 25.0, "cache_read": 0.5}
						}
					}
				},
				"zhipuai": {
					"id": "zhipuai",
					"models": {
						"glm-5.2": {
							"id": "glm-5.2",
							"cost": {"input": 0.8, "output": 2.4}
						}
					}
				}
			}`))
		case "/openrouter":
			atomic.AddInt32(&orHits, 1)
			_, _ = w.Write([]byte(`{
				"data": [
					{
						"id": "openai/gpt-5:free",
						"pricing": {"prompt": "0", "completion": "0"}
					},
					{
						"id": "openai/gpt-5",
						"pricing": {"prompt": "0.00000125", "completion": "0.00001", "input_cache_read": "0.000000125"}
					},
					{
						"id": "z-ai/glm-5.2",
						"pricing": {"prompt": "0.0000008", "completion": "0.0000024", "input_cache_read": "0.0000002"}
					}
				]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cat := NewPricingCatalog(
		WithCatalogClient(srv.Client()),
		WithCatalogURLs(srv.URL+"/modelsdev", srv.URL+"/openrouter"),
		WithCatalogTTL(time.Minute),
	)

	ctx := context.Background()

	// 1. models.dev 官方价 + 思考后缀/分隔符归一化
	cp1, ok := cat.Lookup(ctx, "claude-opus-4-6-thinking")
	if !ok {
		t.Fatal("expected claude-opus-4-6-thinking to match models.dev claude-opus-4-6")
	}
	if cp1.Rate.Input != 5.0 || cp1.Rate.Output != 25.0 || cp1.Rate.Cached != 0.5 || !cp1.HasCached {
		t.Fatalf("unexpected rate for claude-opus-4-6: %+v", cp1)
	}

	// 2. OpenRouter per-token 换算 per-1M + 跳过 :free 免费占位项
	cp2, ok := cat.Lookup(ctx, "gpt-5")
	if !ok {
		t.Fatal("expected gpt-5 to match openrouter paid entry")
	}
	if cp2.Rate.Input != 1.25 || cp2.Rate.Output != 10.0 || cp2.Rate.Cached != 0.125 {
		t.Fatalf("unexpected converted rate for gpt-5: %+v", cp2.Rate)
	}

	// 3. 多段前缀剥离(nvidia/z-ai/glm-5.2 -> z-ai/glm-5.2)并融合 OpenRouter cached
	cp3, ok := cat.Lookup(ctx, "nvidia/z-ai/glm-5.2", "glm-5.2")
	if !ok {
		t.Fatal("expected nvidia/z-ai/glm-5.2 to match")
	}
	if cp3.Rate.Input != 0.8 || cp3.Rate.Output != 2.4 {
		t.Fatalf("unexpected rate for glm-5.2: %+v", cp3.Rate)
	}

	// 4. 验证命中 TTL 缓存,两次额外 Lookup 不应再发 HTTP 请求
	if atomic.LoadInt32(&mdHits) != 1 || atomic.LoadInt32(&orHits) != 1 {
		t.Fatalf("expected 1 fetch per source, got md=%d or=%d", mdHits, orHits)
	}
}

func TestGenerateByModelWithOptions_CatalogAndBatchingAndBrackets(t *testing.T) {
	catSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"anthropic": {
				"id": "anthropic",
				"models": {
					"claude-sonnet-4-6": {
						"id": "claude-sonnet-4-6",
						"cost": {"input": 3.0, "output": 15.0, "cache_read": 0.3}
					}
				}
			}
		}`))
	}))
	defer catSrv.Close()

	cat := NewPricingCatalog(
		WithCatalogClient(catSrv.Client()),
		WithCatalogURLs(catSrv.URL, ""),
	)

	var llmCalls, stage3Calls int32
	var seenRawPrompt bool
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&llmCalls, 1)
		var req modelChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Temperature == nil || *req.Temperature > 0.2 {
			t.Errorf("expected low temperature for factual pricing, got %v", req.Temperature)
		}
		prompt := req.Messages[0].Content
		if strings.Contains(prompt, "google_search") {
			t.Errorf("chat mode without search tool must not instruct google_search")
		}
		if strings.Contains(prompt, "z-ai/glm-5.2") {
			seenRawPrompt = true
		}

		var reply string
		if strings.Contains(prompt, `"canonical"`) {
			// Stage 2 别名识别: 未对应到目录中既有模型,交由 Stage 3 估算验证分批与括号容错
			reply = `[{"name":"glm-5.2","canonical":""},{"name":"custom-alpha","canonical":""}]`
		} else {
			atomic.AddInt32(&stage3Calls, 1)
			// 故意在前导文字夹带 [1] 与 [说明],验证 extractPricingJSON 不会被干扰
			if strings.Contains(prompt, "glm-5.2") {
				reply = "参考说明[1]如下：\n```json\n" +
					`[{"name":"z-ai/glm-5.2","input":0.8,"output":2.4,"cached":0.2,"estimated":false}]` +
					"\n```\n以上[来源]。"
			} else {
				reply = `数据来源[2]: [{"name":"custom-alpha","input":1.2,"output":4.8,"cached":0.3,"estimated":true}]`
			}
		}
		resp := modelChatResponse{
			Choices: []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			}{
				{
					Message: struct {
						Content string `json:"content"`
					}{Content: reply},
				},
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer llmSrv.Close()

	models := []string{"claude-sonnet-4-6", "glm-5.2", "custom-alpha"}
	rawNames := map[string]string{
		"glm-5.2": "z-ai/glm-5.2",
	}

	res, err := GenerateByModelWithOptions(
		context.Background(),
		llmSrv.Client(),
		llmSrv.URL,
		"deepseek-chat",
		models,
		GenerateByModelOptions{
			Catalog:    cat,
			RawNameMap: rawNames,
			BatchSize:  1,
		},
		nil,
	)
	if err != nil {
		t.Fatalf("GenerateByModelWithOptions err: %v", err)
	}

	// claude-sonnet-4-6 走目录直接命中(Grounded=true), 仅剩余 2 个模型经过 1 次 Stage 2 别名识别 + 2 次 Stage 3 分批调用
	if atomic.LoadInt32(&stage3Calls) != 2 || atomic.LoadInt32(&llmCalls) != 3 {
		t.Fatalf("expected 1 Stage2 + 2 Stage3 calls, got total=%d stage3=%d", llmCalls, stage3Calls)
	}
	if !seenRawPrompt {
		t.Error("expected raw vendor-prefixed name z-ai/glm-5.2 in prompt")
	}

	c1 := res["claude-sonnet-4-6"]
	if !c1.Grounded || c1.Estimated || c1.Rate.Input != 3.0 || c1.Rate.Cached != 0.3 {
		t.Errorf("unexpected catalog result: %+v", c1)
	}
	c2 := res["glm-5.2"]
	if c2.Rate.Input != 0.8 || c2.Rate.Output != 2.4 {
		t.Errorf("expected raw-name echoed entry to match glm-5.2, got %+v", c2)
	}
	c3 := res["custom-alpha"]
	if c3.Rate.Input != 1.2 || !c3.Estimated {
		t.Errorf("unexpected custom-alpha result: %+v", c3)
	}
}

func TestExtractPricingJSON_ProseBracketsAndThoughtsSkipped(t *testing.T) {
	// SSE 带 thought part 与正文 [1] 干扰括号
	rawSSE := fmt.Sprintf(
		"data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"thought\":true,\"text\":\"思考中的草稿[not-json]\"},{\"text\":%q}]}}]}}\n\n",
		"根据公开价格[1]整理如下：\n[{\"name\":\"gemini-2.5-pro\",\"input\":1.25,\"output\":10,\"cached\":0.3125,\"estimated\":false}]\n注[2]仅供参考。",
	)
	ex, err := extractSSETextWithMeta([]byte(rawSSE))
	if err != nil {
		t.Fatalf("extractSSETextWithMeta err: %v", err)
	}
	if strings.Contains(ex.Text, "思考中的草稿") {
		t.Errorf("thought part should be skipped, got %q", ex.Text)
	}
	parsed := extractPricingJSON(ex.Text)
	r, ok := parsed["gemini-2.5-pro"]
	if !ok || r.Rate.Input != 1.25 || r.Rate.Output != 10 {
		t.Fatalf("expected valid extraction despite [1]/[2] brackets, got %+v", parsed)
	}
}

func TestPricingCatalog_SingleFlightAndLoggerAndPromptNoZero(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		time.Sleep(30 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"openai/gpt-5","pricing":{"prompt":"0.00000125","completion":"0.00001"}}]}`))
	}))
	defer srv.Close()

	var logs []string
	var logMu sync.Mutex
	cat := NewPricingCatalog(
		WithCatalogClient(srv.Client()),
		WithCatalogURLs("", srv.URL),
		WithCatalogLogger(func(s string) {
			logMu.Lock()
			logs = append(logs, s)
			logMu.Unlock()
		}),
	)

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, ok := cat.Lookup(context.Background(), "gpt-5"); !ok {
				t.Errorf("concurrent lookup expected hit")
			}
		}()
	}
	wg.Wait()

	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("expected single-flight fetch to hit upstream once, got %d", hits)
	}
	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	if !strings.Contains(joined, "公开价格目录已加载") {
		t.Errorf("expected catalog load log, got %q", joined)
	}

	p := BuildPricingPromptForChat([]string{"gemini-4-hydrogen-low"}, nil)
	if !strings.Contains(p, "禁止把 input/output 写成 0") {
		t.Errorf("prompt should forbid returning 0 for internal/derivative codenames")
	}
}

func TestPricingCatalog_VariantSuffixStrippingAndBatchSkip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": [
				{"id":"google/gemini-4-hydrogen","pricing":{"prompt":"0.0000015","completion":"0.0000075","input_cache_read":"0.000000075"}},
				{"id":"google/gemini-4-hydrogen:batch","pricing":{"prompt":"0.00000075","completion":"0.00000375"}},
				{"id":"google/gemini-4-neon","pricing":{"prompt":"0.000003","completion":"0.000015","input_cache_read":"0.00000015"}},
				{"id":"google/gemini-4-argon","pricing":{"prompt":"0.000002","completion":"0.00001","input_cache_read":"0.0000001"}},
				{"id":"openai/o3-mini-high","pricing":{"prompt":"0.0000011","completion":"0.0000044"}}
			]
		}`))
	}))
	defer srv.Close()

	cat := NewPricingCatalog(WithCatalogClient(srv.Client()), WithCatalogURLs("", srv.URL))

	cases := []struct {
		model     string
		wantInput float64
		wantOut   float64
	}{
		{"gemini-4-hydrogen-tiered-high", 1.5, 7.5},
		{"gemini-4-hydrogen-sonar", 1.5, 7.5},
		{"gemini-4-hydrogen-xhigh", 1.5, 7.5},
		{"gemini-4-hydrogen-low", 1.5, 7.5},
		{"gemini-4-neon-medium", 3.0, 15.0},
		{"gemini-4-argon-medium", 2.0, 10.0},
		{"o3-mini-high", 1.1, 4.4}, // 精确优先,不被剥离
	}
	for _, tc := range cases {
		cp, ok := cat.Lookup(context.Background(), tc.model)
		if !ok {
			t.Fatalf("expected %q to match catalog", tc.model)
		}
		if cp.Rate.Input != tc.wantInput || cp.Rate.Output != tc.wantOut {
			t.Errorf("%q got (%v, %v), want (%v, %v)", tc.model, cp.Rate.Input, cp.Rate.Output, tc.wantInput, tc.wantOut)
		}
	}
}

func TestThreeStagePipeline_AliasResolutionHitsCatalog(t *testing.T) {
	catSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": [
				{"id":"google/gemini-4-hydrogen","pricing":{"prompt":"0.0000015","completion":"0.0000075","input_cache_read":"0.000000075"}},
				{"id":"google/gemini-2.5-flash","pricing":{"prompt":"0.0000003","completion":"0.0000025","input_cache_read":"0.000000075"}}
			]
		}`))
	}))
	defer catSrv.Close()
	cat := NewPricingCatalog(WithCatalogClient(catSrv.Client()), WithCatalogURLs("", catSrv.URL))

	var stage2Called, stage3Called bool
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req modelChatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		prompt := req.Messages[0].Content
		var reply string
		if strings.Contains(prompt, `"canonical"`) {
			stage2Called = true
			if !strings.Contains(prompt, "google/gemini-2.5-flash") {
				t.Errorf("expected SuggestCatalogIDs to provide google/gemini-2.5-flash candidate in prompt")
			}
			reply = `[{"name":"gemini-flash-worker-agy","canonical":"google/gemini-2.5-flash"},{"name":"my-private-model","canonical":""}]`
		} else {
			stage3Called = true
			if strings.Contains(prompt, "gemini-flash-worker-agy") || strings.Contains(prompt, "gemini-4-hydrogen-high") {
				t.Errorf("models resolved in Stage 1/2 must NOT be sent to Stage 3 pricing guess: %s", prompt)
			}
			reply = `[{"name":"my-private-model","input":0.5,"output":1.5,"cached":0.125,"estimated":true}]`
		}
		resp := modelChatResponse{
			Choices: []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			}{{Message: struct {
				Content string `json:"content"`
			}{Content: reply}}},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer llmSrv.Close()

	res, err := GenerateByModelWithOptions(
		context.Background(),
		llmSrv.Client(),
		llmSrv.URL,
		"deepseek-chat",
		[]string{"gemini-4-hydrogen-high", "gemini-flash-worker-agy", "my-private-model"},
		GenerateByModelOptions{Catalog: cat},
		nil,
	)
	if err != nil {
		t.Fatalf("GenerateByModelWithOptions err: %v", err)
	}
	if !stage2Called || !stage3Called {
		t.Fatalf("expected both Stage 2 and Stage 3 to execute, got stage2=%v stage3=%v", stage2Called, stage3Called)
	}

	// Stage 1 命中
	if !res["gemini-4-hydrogen-high"].Grounded || res["gemini-4-hydrogen-high"].Rate.Input != 1.5 {
		t.Errorf("unexpected Stage 1 result: %+v", res["gemini-4-hydrogen-high"])
	}
	// Stage 2 经 AI 归一化后二次命中目录
	wRes := res["gemini-flash-worker-agy"]
	if !wRes.Grounded || wRes.Rate.Input != 0.3 || wRes.Rate.Output != 2.5 || wRes.CanonicalModel != "google/gemini-2.5-flash" {
		t.Errorf("unexpected Stage 2 alias-resolved result: %+v", wRes)
	}
	// Stage 3 私有模型兜底
	pRes := res["my-private-model"]
	if pRes.Grounded || !pRes.Estimated || pRes.Rate.Input != 0.5 {
		t.Errorf("unexpected Stage 3 fallback result: %+v", pRes)
	}
}
