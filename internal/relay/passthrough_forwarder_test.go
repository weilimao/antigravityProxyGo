package relay

import (
	"context"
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
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/settings"
)

// stubPassThroughSettings 给透传转发器 / 路由入口喂一个最小 settings.ManagerInterface 实现，
// 让 resolveRoutedTarget 取到测试自定义的规则表(而非默认 nvidia 兜底)。
type stubPassThroughSettings struct {
	settings.ManagerInterface
	routes []settings.ModelRouteRule
}

func (s *stubPassThroughSettings) GetRelayModelRoutes() []settings.ModelRouteRule {
	out := make([]settings.ModelRouteRule, len(s.routes))
	copy(out, s.routes)
	return out
}

func (s *stubPassThroughSettings) GetRelayModelMapping() []settings.ModelMappingEntry {
	return nil
}

func (s *stubPassThroughSettings) GetOcrModel() string {
	return ""
}

func (s *stubPassThroughSettings) GetOcrModels() []string {
	return []string{}
}

// stubPassThroughSettingsModelMapping 提供 RelayModelMapping(含 TargetProvider/TargetGroupID),
// 供需把入站 model 路由到 Other 号池某分组(如 other/aliyun/*)的测试使用。
type stubPassThroughSettingsModelMapping struct {
	settings.ManagerInterface
	mappings []settings.ModelMappingEntry
}

func (s *stubPassThroughSettingsModelMapping) GetRelayModelMapping() []settings.ModelMappingEntry {
	return s.mappings
}

func (s *stubPassThroughSettingsModelMapping) GetOcrModel() string {
	return ""
}

func (s *stubPassThroughSettingsModelMapping) GetOcrModels() []string {
	return []string{}
}

// newPassThroughHandler 构造一个装配了 accountMgr + 自定义 routes 的 handler,
// client 指向 ts(模拟上游),带 5s 超时以免测试卡死。
func newPassThroughHandler(t *testing.T, mgr *account.Manager, routes []settings.ModelRouteRule, ts *httptest.Server) *APICompatHandler {
	h := &APICompatHandler{
		accountMgr:  mgr,
		settingsMgr: &stubPassThroughSettings{routes: routes},
		logFn:       func(string) {},
		client: &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{ // 测试用默认 transport，避免依赖外网
				IdleConnTimeout: 30 * time.Second,
			},
		},
	}
	// streamClient 不设全局超时(模拟生产),但走同一 upstream ts。
	h.streamClient = &http.Client{Transport: h.client.Transport, Timeout: 0}
	_ = ts
	return h
}

func TestResolveRoutedTarget_CustomRules(t *testing.T) {
	h := &APICompatHandler{
		settingsMgr: &stubPassThroughSettings{
			routes: []settings.ModelRouteRule{
				{Pattern: "deepseek-*", TargetProvider: "deepseek", TargetModel: "", Priority: 100, Enabled: true},
				{Pattern: "deepseek-chat", TargetProvider: "deepseek-official", TargetModel: "deepseek-chat", Priority: 200, Enabled: true},
			},
		},
	}

	// 精确规则优先,带 TargetModel 改写。
	// resolveRoutedTarget 返回 4 值:(targetProvider, targetGroupID, targetModel, matched)。
	prov, _, tm, matched := h.resolveRoutedTarget("deepseek-chat")
	if !matched || prov != "deepseek-official" || tm != "deepseek-chat" {
		t.Errorf("exact rule mismatch: prov=%q tm=%q matched=%v", prov, tm, matched)
	}
	// 前缀规则命中,TargetModel 空则原样透传。
	prov, _, tm, matched = h.resolveRoutedTarget("deepseek-reasoner")
	if !matched || prov != "deepseek" || tm != "deepseek-reasoner" {
		t.Errorf("prefix rule mismatch: prov=%q tm=%q matched=%v", prov, tm, matched)
	}
	// 无规则命中 → matched=false。
	prov, _, tm, matched = h.resolveRoutedTarget("gpt-4o")
	if matched {
		t.Errorf("expected no match for gpt-4o, got prov=%q tm=%q", prov, tm)
	}
}

// TestPassthroughForward_HappyPath 端到端:上游 200 → 透传响应体原样回写。
func TestPassthroughForward_HappyPath(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 校验转发器改写了 model 与鉴权头。
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		// rule "deepseek-*" 的 TargetModel 为空 → 原样透传入站 model(deepseek-reasoner)。
		if string(body["model"]) != `"deepseek-reasoner"` {
			t.Errorf("upstream model mismatch: %s", body["model"])
		}
		if r.Header.Get("Authorization") != "Bearer test-key-1" {
			t.Errorf("upstream auth header mismatch: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","choices":[{"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()

	mgr := account.NewManager()
	// 不调 Init(避免落盘/定时器):纯内存账号,够单测用。
	addTest := func(a *account.Account) {
		// 复用 AddAccount 但它在 nil path 下 SaveAccounts 会无副作用跳过 / 定时器未启。
		mgr.AddAccount(a)
	}
	addTest(&account.Account{
		ID:          "ds-1",
		Email:       "ds-1@pool",
		Provider:    "deepseek",
		AccessToken: "test-key-1",
		BaseURL:     upstream.URL,
		Enabled:     true,
		Cooldowns:   map[string]int64{},
	})

	h := newPassThroughHandler(t, mgr, []settings.ModelRouteRule{
		{Pattern: "deepseek-*", TargetProvider: "deepseek", Priority: 100, Enabled: true},
	}, upstream)

	body := `{"model":"deepseek-reasoner","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/route/v1/chat/completions", strings.NewReader(body))
	w := httptest.NewRecorder()

	h.handleRoutedForward(w, req, &RelaySession{UserKey: "tester", UserID: "u1"})

	resp := w.Result()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", resp.StatusCode, mustRead(resp.Body))
	}
	if !strings.Contains(mustRead(strings.NewReader(w.Body.String())), "chat.completion") {
		// 上游原样透传应包含 chat.completion
	}
	if !strings.Contains(w.Body.String(), "chat.completion") {
		t.Errorf("upstream body not passed through: %s", w.Body.String())
	}
}

// TestPassthroughForward_RetryOn429ThenSucceed 429 退避 5 次后切号,第二号成功 → 透传。
// 这里用「首号一直 429、第二号 200」验证换号链路(单号 5 次原地退避会真实 sleep,故用最快失败:首号直接返回 401
// 以跳过 sleep 直接换号,聚焦换号逻辑而非退避时序)。
func TestPassthroughForward_FailoverOn401(t *testing.T) {
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		// 1-2 号凭证 key 分别为 bad / good;首号 bad 返回 401 → 冷冻换号;次号 good 返回 200。
		authz := r.Header.Get("Authorization")
		if strings.Contains(authz, "bad") {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid key"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"chat.completion","choices":[]}`))
	}))
	defer upstream.Close()

	mgr := account.NewManager()
	mgr.AddAccount(&account.Account{ID: "ds-bad", Email: "bad", Provider: "deepseek", AccessToken: "bad", BaseURL: upstream.URL, Enabled: true, Cooldowns: map[string]int64{}})
	mgr.AddAccount(&account.Account{ID: "ds-good", Email: "good", Provider: "deepseek", AccessToken: "good", BaseURL: upstream.URL, Enabled: true, Cooldowns: map[string]int64{}})

	h := newPassThroughHandler(t, mgr, []settings.ModelRouteRule{
		{Pattern: "deepseek-*", TargetProvider: "deepseek", Priority: 100, Enabled: true},
	}, upstream)

	body := `{"model":"deepseek-chat","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/route/v1/chat/completions", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.handleRoutedForward(w, req, &RelaySession{UserKey: "tester", UserID: "u1"})

	if w.Result().StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after failover, got %d: %s", w.Result().StatusCode, w.Body.String())
	}
	// bad 号被冷冻:cooldown 写入。
	bad := mgr.GetAccountByID("ds-bad")
	gotCategory := bad.Cooldowns["gemini"]
	if gotCategory <= 0 {
		t.Errorf("expected bad account cooldown set after 401, got %v", bad.Cooldowns)
	}
}

// TestPassthroughForward_StreamPassthrough 流式上游:SSE 原样透传。
func TestPassthroughForward_StreamPassthrough(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n"))
		if fl != nil {
			fl.Flush()
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		if fl != nil {
			fl.Flush()
		}
	}))
	defer upstream.Close()

	mgr := account.NewManager()
	mgr.AddAccount(&account.Account{ID: "ds-1", Email: "ds-1", Provider: "deepseek", AccessToken: "k", BaseURL: upstream.URL, Enabled: true, Cooldowns: map[string]int64{}})

	h := newPassThroughHandler(t, mgr, []settings.ModelRouteRule{
		{Pattern: "deepseek-*", TargetProvider: "deepseek", Priority: 100, Enabled: true},
	}, upstream)

	body := `{"model":"deepseek-chat","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/route/v1/chat/completions", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.handleRoutedForward(w, req, &RelaySession{UserKey: "tester", UserID: "u1"})

	if !strings.Contains(w.Body.String(), "[DONE]") {
		t.Errorf("expected SSE [DONE] passed through, got: %s", w.Body.String())
	}
}

// TestRouteEndpoints_UnmatchedModel 命中无规则 → 404。
func TestRouteEndpoints_UnmatchedModel(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = r.Body.Close() }))
	defer upstream.Close()

	mgr := account.NewManager()
	// 只有默认规则(nvidia 兜底),任何模型都会命中 nvidia —— 故想测 unmatched,需清空 routes。
	h := newPassThroughHandler(t, mgr, []settings.ModelRouteRule{}, upstream)
	// 空 routes → resolveRoutedTarget 走默认 nvidia 规则会兜底命中,故此处改用「乱填注入无规则」:
	// 用一个匹配不到 deepseek-chat 的 rule 表(只匹配 x-*)。
	h.settingsMgr = &stubPassThroughSettings{routes: []settings.ModelRouteRule{{Pattern: "x-*", TargetProvider: "x", Enabled: true}}}

	body := `{"model":"deepseek-chat","messages":[]}`
	req := httptest.NewRequest(http.MethodPost, "/route/v1/chat/completions", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.handleRoutedForward(w, req, &RelaySession{UserKey: "t", UserID: "u"})

	if w.Result().StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for unmatched model, got %d", w.Result().StatusCode)
	}
}

func mustRead(r io.Reader) string {
	b, _ := io.ReadAll(r)
	return string(b)
}

// TestPassthroughForward_ClientCancelNoCooldown 客户端主动取消请求(context.Canceled)
// 不应触发号池冷却:账号 cooldown 保持 0,而不是被 SetAccountCooldownForChannel 冻结 60s。
func TestPassthroughForward_ClientCancelNoCooldown(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done() // 客户端取消场景上游等待连接断开
	}))
	defer upstream.Close()

	mgr := account.NewManager()
	mgr.AddAccount(&account.Account{ID: "ali-1", Email: "ali@pool", Provider: "other", AccessToken: "k", BaseURL: upstream.URL, Enabled: true, GroupID: "aliyun", GroupName: "阿里云", Cooldowns: map[string]int64{}})

	// 用 RelayModelMapping 提供 TargetProvider=other + TargetGroupID=aliyun,
	// 使 resolveRoutedTarget 正确解析出 other 组的 groupId(仅靠 ModelRouteRule 无 TargetGroupID 字段)。
	h := &APICompatHandler{
		accountMgr: mgr,
		settingsMgr: &stubPassThroughSettingsModelMapping{mappings: []settings.ModelMappingEntry{{
			ClientModel:    "other/aliyun/deepseek-v4-flash-0731",
			TargetProvider: "other",
			TargetGroupID:  "aliyun",
			Expose:         true,
		}}},
		logFn:        func(string) {},
		client:       &http.Client{Timeout: 5 * time.Second},
		streamClient: &http.Client{Timeout: 0},
	}

	body := `{"model":"other/aliyun/deepseek-v4-flash-0731","messages":[{"role":"user","content":"hi"}]}`

	// 构造一个启动后即取消的请求上下文,模拟客户端在请求发出前/中主动断开。
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 立即取消 → httpClient.Do 返回 context.Canceled

	req := httptest.NewRequest(http.MethodPost, "/route/v1/chat/completions", strings.NewReader(body))
	req = req.WithContext(ctx)
	w := httptest.NewRecorder()
	h.handleRoutedForward(w, req, &RelaySession{UserKey: "t", UserID: "u"})

	// 关键断言:不管响应状态码如何,账号绝不能进冷却。
	acc := mgr.GetAccountByID("ali-1")
	if acc == nil {
		t.Fatal("account not found")
	}
	for cat, until := range acc.Cooldowns {
		if until > 0 {
			t.Errorf("client cancel should NOT trigger cooldown, but category %q cooldown=%d", cat, until)
		}
	}
	t.Logf("client-cancel path returned status %d, cooldowns=%v (expected all zero)", w.Result().StatusCode, acc.Cooldowns)
}

// TestPassthroughForward_ResponsesInboundRouting 入站 Responses API(/route/v1/responses, Codex)
// + 上游 OpenAI Chat SSE:响应必须回译为 Responses SSE(含 response.completed),
// 而非透传 OpenAI Chat SSE(choices+[DONE])——否则 Codex 报
// 「stream disconnected before completion: stream closed before response.completed」。
func TestPassthroughForward_ResponsesInboundRouting(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hello response\"}}]}\n\n"))
		if fl != nil {
			fl.Flush()
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		if fl != nil {
			fl.Flush()
		}
	}))
	defer upstream.Close()

	mgr := account.NewManager()
	mgr.AddAccount(&account.Account{ID: "ali-1", Email: "ali@pool", Provider: "other", AccessToken: "k", BaseURL: upstream.URL, Enabled: true, GroupID: "aliyun", GroupName: "阿里云", Cooldowns: map[string]int64{}})

	h := &APICompatHandler{
		accountMgr: mgr,
		settingsMgr: &stubPassThroughSettingsModelMapping{mappings: []settings.ModelMappingEntry{{
			ClientModel:    "other/aliyun/deepseek-v4-flash",
			TargetModel:    "deepseek-v4-flash",
			TargetProvider: "other",
			TargetGroupID:  "aliyun",
			Expose:         true,
		}}},
		logFn:        func(string) {},
		client:       &http.Client{Timeout: 5 * time.Second},
		streamClient: &http.Client{Timeout: 0},
	}

	// Codex Responses 请求体:input[] 而非 messages[]。
	body := `{"model":"other/aliyun/deepseek-v4-flash","stream":true,"input":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/route/v1/responses", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.handleRoutedForward(w, req, &RelaySession{UserKey: "t", UserID: "u"})

	out := w.Body.String()

	// 必须包含 Responses 协议的关键事件:response.created / response.completed。
	if !strings.Contains(out, "response.completed") {
		t.Errorf("responses inbound must emit response.completed, got: %s", out)
	}
	if !strings.Contains(out, "response.created") {
		t.Errorf("responses inbound must emit response.created, got: %s", out)
	}
	// 不应再透传 OpenAI Chat SSE 的 [DONE] 终止帧(那是 Chat 协议,Responses 客户端不认)。
	if strings.Contains(out, "[DONE]") {
		t.Errorf("responses inbound must NOT pass through OpenAI Chat [DONE], got: %s", out)
	}
	// 正文增量应出现在 output_text.delta 事件里。
	if !strings.Contains(out, "output_text.delta") {
		t.Errorf("content delta should be rewritten as output_text.delta, got: %s", out)
	}
}

// TestBuildPassthroughUpstreamReq_NormalizesDeveloperRole 验证透传上游请求体时,
// Codex 等新客户端带来的 "developer" 角色被归一化为 "system"。
// 这是 Other 号池(阿里云/商汤等 OpenAI 兼容端点)收到 400
// "developer is not one of ['system','assistant','user','tool','function']" 的根治点。
func TestBuildPassthroughUpstreamReq_NormalizesDeveloperRole(t *testing.T) {
	// OpenAI Chat 直解路径:首条 developer 必须折叠为 system。
	chatBody := `{"model":"deepseek-chat","messages":[{"role":"developer","content":"you are helpful"},{"role":"user","content":"hi"}]}`
	chatReq, err := buildPassthroughUpstreamReq([]byte(chatBody), "deepseek-chat", false)
	if err != nil {
		t.Fatalf("chat path err: %v", err)
	}
	if len(chatReq.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(chatReq.Messages))
	}
	if got := chatReq.Messages[0].Role; got != "system" {
		t.Errorf("chat path: first role = %q, want \"system\"", got)
	}
	if got := chatReq.Messages[1].Role; got != "user" {
		t.Errorf("chat path: second role = %q, want \"user\" (must be untouched)", got)
	}

	// Responses 路径(Codex /v1/responses):input[0] 为 developer 时同样折叠。
	respBody := `{"model":"gpt-5.4","input":[{"role":"developer","content":"you are helpful"},{"role":"user","content":[{"type":"input_text","text":"hi"}]}]}`
	respReq, err := buildPassthroughUpstreamReq([]byte(respBody), "deepseek-chat", false)
	if err != nil {
		t.Fatalf("responses path err: %v", err)
	}
	if len(respReq.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(respReq.Messages))
	}
	if got := respReq.Messages[0].Role; got != "system" {
		t.Errorf("responses path: first role = %q, want \"system\"", got)
	}
	if got := respReq.Messages[1].Role; got != "user" {
		t.Errorf("responses path: second role = %q, want \"user\" (must be untouched)", got)
	}

	// 已合规的 system 原样保留,不得被误改。
	okBody := `{"model":"deepseek-chat","messages":[{"role":"system","content":"s"},{"role":"tool","content":"t","tool_call_id":"x"}]}`
	okReq, err := buildPassthroughUpstreamReq([]byte(okBody), "deepseek-chat", false)
	if err != nil {
		t.Fatalf("ok path err: %v", err)
	}
	if got := okReq.Messages[0].Role; got != "system" {
		t.Errorf("ok path: role = %q, want \"system\" (untouched)", got)
	}
	if got := okReq.Messages[1].Role; got != "tool" {
		t.Errorf("ok path: role = %q, want \"tool\" (untouched)", got)
	}
}

// 保证 context 包被引用(转发器内部用 r.Context);若未来移除可删。
var _ = context.Background

// TestPassthroughForward_AnthropicUpstream_PatchesMissingInputTokens 锁定 Other 号池
// 「Anthropic 格式组 + 入站 Anthropic Messages + 上游 Anthropic 原生端点」纯透传分支:
// 上游 message_start.usage.input_tokens 缺失/为 0 时,relay 必须就地补齐为非零估值,
// 让 Claude Code spinner 流首即显示 ↑(否则只有 ↓ 无 ↑)。
//
// 这是 input_tokens 不显示的根治点:此前 proxyPassthroughOpenAI 走 OpenAI 形状 chunk.Usage.PromptTokens
// 解析 Anthropic SSE,恒读到 0,且原样转发上游空 message_start,导致 ↑ 永远为 0/不显示。
// 现 passthroughWriteSuccess 按 upstreamFormat 分发到 proxyPassthroughAnthropic:
// 流式经 PatchAnthropicMessageStart 就地补齐 message_start 帧,非流式经 patchAnthropicNonStreamInputTokens
// 补齐顶层 usage。
func TestPassthroughForward_AnthropicUpstream_PatchesMissingInputTokens(t *testing.T) {
	// 上游 Anthropic 镜像:message_start 的 usage.input_tokens 缺失(只有 output_tokens:1),
	// 末帧 message_delta.usage 给出累计真实 input=42,output=15。模拟第三方 Anthropic 网关
	// 「流首不给 input_tokens」的常见缺陷。
	upstreamSSE := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","content":[],"model":"claude","stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":0,"output_tokens":1}}}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":42,"output_tokens":15}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		_, _ = w.Write([]byte(upstreamSSE))
		if fl != nil {
			fl.Flush()
		}
	}))
	defer upstream.Close()

	mgr := account.NewManager()
	mgr.AddAccount(&account.Account{
		ID: "anth-1", Email: "anth@pool", Provider: "other", AccessToken: "k",
		BaseURL: upstream.URL, Enabled: true, GroupID: "anthpool", GroupName: "Anthropic 组",
		Formats:   []string{"anthropic"},
		Cooldowns: map[string]int64{},
	})

	h := &APICompatHandler{
		accountMgr: mgr,
		settingsMgr: &stubPassThroughSettingsModelMapping{mappings: []settings.ModelMappingEntry{{
			ClientModel:    "other/anthpool/claude",
			TargetModel:    "claude",
			TargetProvider: "other",
			TargetGroupID:  "anthpool",
			Expose:         true,
		}}},
		logFn:        func(string) {},
		client:       &http.Client{Timeout: 5 * time.Second},
		streamClient: &http.Client{Timeout: 0},
	}

	// 入站 Anthropic Messages 请求:body 含一条较长的 system + user,使本地估算必然 >1。
	body := `{"model":"other/anthpool/claude","stream":true,"max_tokens":256,"system":"You are a thorough helpful assistant with detailed instructions.","messages":[{"role":"user","content":"请用中文详细回答这个问题并给出完整推理过程"}]}`
	req := httptest.NewRequest(http.MethodPost, "/route/v1/messages", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.handleRoutedForward(w, req, &RelaySession{UserKey: "t", UserID: "u"})

	out := w.Body.String()

	// 1) 透传后的 message_start 帧必须含补齐后的非零 input_tokens(>1,因入站 body 较长)。
	// 这是 Claude Code 显示 ↑ 的唯一来源。
	startIdx := strings.Index(out, "message_start")
	if startIdx < 0 {
		t.Fatalf("expected message_start event in passthrough, got:\n%s", out)
	}
	// 取 message_start 那段的 data 行。
	dataIdx := strings.Index(out[startIdx:], `"usage":{"input_tokens":`)
	if dataIdx < 0 {
		t.Fatalf("message_start missing usage.input_tokens in passthrough, got:\n%s", out[startIdx:startIdx+400])
	}
	seg := out[startIdx+dataIdx : startIdx+dataIdx+60]
	var patchedInput int
	if n, _ := fmt.Sscanf(seg, `"usage":{"input_tokens":%d`, &patchedInput); n != 1 {
		t.Fatalf("could not parse patched input_tokens from %q", seg)
	}
	if patchedInput <= 1 {
		t.Errorf("message_start.input_tokens must be patched to a non-trivial estimate (>1), got %d (out=%s)", patchedInput, out[startIdx:startIdx+300])
	}

	// 2) message_delta.usage 的累计 output_tokens(15)必须原样透传(不被抹零),保证 ↓ 正常。
	if !strings.Contains(out, `"output_tokens":15`) {
		t.Errorf("message_delta.usage.output_tokens (15) must pass through intact, got:\n%s", out)
	}

	// 3) 事件序列完整:message_start / content_block_delta / message_delta / message_stop 全在。
	for _, ev := range []string{"message_start", "content_block_delta", "message_delta", "message_stop"} {
		if !strings.Contains(out, ev) {
			t.Errorf("expected event %q in passthrough, got:\n%s", ev, out)
		}
	}
}

// TestPassthroughForward_AnthropicUpstream_NonStreamPatchesInputTokens 锁定非流式分支:
// 上游非流式 Anthropic 响应顶层 usage.input_tokens 为 0 时,经 patchAnthropicNonStreamInputTokens
// 补齐为非零估值,客户端读到的顶层 usage.input_tokens 必须非零。
func TestPassthroughForward_AnthropicUpstream_NonStreamPatchesInputTokens(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// 上游非流式 usage.input_tokens 缺失/为 0(部分镜像的非流式 usage 缺字段)。
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"hello"}],"model":"claude","stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":0,"output_tokens":7}}`))
	}))
	defer upstream.Close()

	mgr := account.NewManager()
	mgr.AddAccount(&account.Account{
		ID: "anth-2", Email: "anth2@pool", Provider: "other", AccessToken: "k",
		BaseURL: upstream.URL, Enabled: true, GroupID: "anthpool", GroupName: "Anthropic 组",
		Formats:   []string{"anthropic"},
		Cooldowns: map[string]int64{},
	})

	h := &APICompatHandler{
		accountMgr: mgr,
		settingsMgr: &stubPassThroughSettingsModelMapping{mappings: []settings.ModelMappingEntry{{
			ClientModel:    "other/anthpool/claude",
			TargetModel:    "claude",
			TargetProvider: "other",
			TargetGroupID:  "anthpool",
			Expose:         true,
		}}},
		logFn:        func(string) {},
		client:       &http.Client{Timeout: 5 * time.Second},
		streamClient: &http.Client{Timeout: 0},
	}

	body := `{"model":"other/anthpool/claude","max_tokens":256,"system":"You are a thorough helpful assistant.","messages":[{"role":"user","content":"请用中文详细回答"}]}`
	req := httptest.NewRequest(http.MethodPost, "/route/v1/messages", strings.NewReader(body))
	w := httptest.NewRecorder()
	h.handleRoutedForward(w, req, &RelaySession{UserKey: "t", UserID: "u"})

	out := w.Body.String()
	// 顶层 usage.input_tokens 必须被补齐为非零。
	var resp struct {
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatalf("non-stream response not valid JSON: %v\n%s", err, out)
	}
	if resp.Usage.InputTokens <= 1 {
		t.Errorf("non-stream usage.input_tokens must be patched to >1, got %d (out=%s)", resp.Usage.InputTokens, out)
	}
	if resp.Usage.OutputTokens != 7 {
		t.Errorf("non-stream usage.output_tokens must pass through intact (7), got %d", resp.Usage.OutputTokens)
	}
}

// TestPassthroughForward_Other_CodexSessionHeader_Sticky 锁定 Other 号池组内 Codex `Session-Id` 头
// 进入 sticky 选号键(pickOtherAccount 用 "other:{groupID}:{stickyKey}",stickyKey 取 userSession.SessionKey
// 而非 UserID)。同一 Codex 会话多次请求锁定同一上游账号;开启新 `Session-Id` 后散到(可能)不同的号。
// 这是本次改造的核心目标在 Other 号池的落地:sticky 粒度由「按用户(UserID)」细化到「按 Codex 会话」,
// 同一 Codex 用户的不同会话不再全挤同一组内账号。
//
// 双号 Other 组(仅 ["openai"] 格式,入站 OpenAI Chat 直发):
//   - 4 次同 Codex Session-Id 请求 → 同一上游账号(key 前缀相同);
//   - 切第二个 Codex Session-Id → FNV 哈希到另一 index → 不同账号;
//   - 回到第一个 Codex Session-Id → 仍命中原绑定账号(sticky 绑定持久,走 sessionRouter 已存在绑定快路径)。
//
// 经 /route/v1/chat/completions 入站 → resolveRoutedTarget 命中 RelayModelMapping(provider=other, group=aliyun)
// → passthroughForward.run → pickOtherAccount(sticky 组) → 透传到 {BaseURL}/v1/chat/completions。
// 上游镜像捕获 r.Header.Get("Authorization") 做断言(Bearer test-key-1 / test-key-2 区分账号)。
func TestPassthroughForward_Other_CodexSessionHeader_Sticky(t *testing.T) {
	var requestedKeys []string
	var mu sync.Mutex

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Authorization")
		mu.Lock()
		requestedKeys = append(requestedKeys, key)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()

	mgr := account.NewManager()
	mgr.AddAccount(&account.Account{
		ID: "ali-c1", Email: "c1@aliyun", Provider: "other",
		AccessToken: "test-key-1", BaseURL: upstream.URL, Enabled: true,
		GroupID: "aliyun", GroupName: "阿里云", Formats: []string{"openai"},
		Cooldowns: map[string]int64{},
	})
	mgr.AddAccount(&account.Account{
		ID: "ali-c2", Email: "c2@aliyun", Provider: "other",
		AccessToken: "test-key-2", BaseURL: upstream.URL, Enabled: true,
		GroupID: "aliyun", GroupName: "阿里云", Formats: []string{"openai"},
		Cooldowns: map[string]int64{},
	})
	// 切到 sticky LB 模式(组级),并发上限放大避免过滤撼动已绑定账号。
	mgr.SetOtherLBMode("aliyun", "sticky")
	mgr.SetOtherMaxConcurrency("aliyun", 100)

	router := session.NewRouter()
	h := &APICompatHandler{
		accountMgr:  mgr,
		sessionRouter: router,
		settingsMgr: &stubPassThroughSettingsModelMapping{mappings: []settings.ModelMappingEntry{{
			ClientModel:    "other/aliyun/deepseek-v4-flash",
			TargetModel:    "deepseek-v4-flash",
			TargetProvider: "other",
			TargetGroupID:  "aliyun",
			Expose:         true,
		}}},
		logFn:        func(string) {},
		client:       &http.Client{Timeout: 5 * time.Second},
		streamClient: &http.Client{Timeout: 0},
	}

	const codexSession1 = "019fea2a-ebe0-7693-a323-14df0c53786c"
	const codexSession2 = "119fea2a-ebe0-7693-a323-14df0c53786c"

	makeReq := func(sessionID string) {
		body := `{"model":"other/aliyun/deepseek-v4-flash","messages":[{"role":"user","content":"hi"}]}`
		req := httptest.NewRequest(http.MethodPost, "/route/v1/chat/completions", strings.NewReader(body))
		// 模拟 Codex TUI:Session-Id 头(整段 UUID),用 Authorization: Bearer 鉴权。
		req.Header.Set("Authorization", "Bearer codex-bearer")
		req.Header.Set("Session-Id", sessionID)
		// 同一用户但两个不同 Codex 会话:验证 sticky 粒度细化到会话而非用户。
		sess := &RelaySession{UserID: "u-codex", UserKey: "kcodex"}
		rr := httptest.NewRecorder()
		h.handleRoutedForward(rr, req, sess)
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200 for codex session %s, got %d body=%s", sessionID, rr.Code, rr.Body.String())
		}
		// SessionKey 应被 ensureSessionKey 注入为 codex:<UUID>(识别 Session-Id 头)。
		if sess.SessionKey != "codex:"+sessionID {
			t.Fatalf("SessionKey should be codex:<UUID>, got %q (session %s)", sess.SessionKey, sessionID)
		}
	}

	// 同一 Codex 会话 4 次请求 → sticky 锁定同一上游账号(同一 Bearer key)。
	for i := 0; i < 4; i++ {
		makeReq(codexSession1)
	}
	mu.Lock()
	keysSess1 := append([]string(nil), requestedKeys...)
	requestedKeys = nil
	mu.Unlock()

	if len(keysSess1) != 4 {
		t.Fatalf("expected 4 requests for codex session 1, got %d", len(keysSess1))
	}
	for _, k := range keysSess1 {
		if k != keysSess1[0] {
			t.Fatalf("expected same upstream key across same codex session, got: %v", keysSess1)
		}
	}

	// 切到第二个 Codex 会话 → 哈希到另一 index → 不同账号(Other 组双号两不同会话键散到不同号)。
	makeReq(codexSession2)
	mu.Lock()
	keysSess2 := append([]string(nil), requestedKeys...)
	requestedKeys = nil
	mu.Unlock()

	if len(keysSess2) != 1 {
		t.Fatalf("expected 1 request for codex session 2, got %d", len(keysSess2))
	}
	if keysSess2[0] == keysSess1[0] {
		t.Fatalf("expected different codex session to bind different account, both got %s", keysSess1[0])
	}

	// 回到第一个 Codex 会话 → 仍命中原绑定账号(sticky 绑定持久)。
	makeReq(codexSession1)
	mu.Lock()
	last := requestedKeys[len(requestedKeys)-1]
	mu.Unlock()
	if last != keysSess1[0] {
		t.Fatalf("expected codex session 1 to rebind to original account %s, got %s", keysSess1[0], last)
	}
}

func TestIsPassthroughAccountUnavailable_EmptyAPIKey(t *testing.T) {
	otherNoKey := &account.Account{
		ID:          "myai-1",
		Provider:    "other",
		BaseURL:     "http://127.0.0.1:18080/v1",
		AccessToken: "",
		Enabled:     true,
	}
	if isPassthroughAccountUnavailable(otherNoKey) {
		t.Fatal("expected other account without API key to be available")
	}
	otherNoBaseURL := &account.Account{
		ID:          "myai-2",
		Provider:    "other",
		BaseURL:     "   ",
		AccessToken: "",
		Enabled:     true,
	}
	if !isPassthroughAccountUnavailable(otherNoBaseURL) {
		t.Fatal("expected other account without BaseURL to be unavailable")
	}
	nonOtherNoKey := &account.Account{
		ID:          "ds-1",
		Provider:    "deepseek",
		BaseURL:     "https://api.deepseek.com/v1",
		AccessToken: "",
		Enabled:     true,
	}
	if !isPassthroughAccountUnavailable(nonOtherNoKey) {
		t.Fatal("expected non-other account without API key to remain unavailable")
	}
}

func TestPassthroughForward_OtherEmptyAPIKey(t *testing.T) {
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"chatcmpl-local","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()

	mgr := account.NewManager()
	if _, err := mgr.AddOtherAccount(account.OtherAccountInput{
		GroupID:      "myai",
		GroupName:    "我的电脑",
		BaseURL:      upstream.URL + "/v1",
		APIKey:       "",
		DefaultModel: "qwen3.5-4b",
		Formats:      []string{"openai"},
	}); err != nil {
		t.Fatalf("AddOtherAccount empty key failed: %v", err)
	}

	h := &APICompatHandler{
		accountMgr: mgr,
		settingsMgr: &stubPassThroughSettingsModelMapping{mappings: []settings.ModelMappingEntry{{
			ClientModel:    "other/myai/qwen3.5-4b",
			TargetModel:    "qwen3.5-4b",
			TargetProvider: "other",
			TargetGroupID:  "myai",
			Expose:         true,
		}}},
		logFn:        func(string) {},
		client:       &http.Client{Timeout: 5 * time.Second},
		streamClient: &http.Client{Timeout: 0},
	}

	body := `{"model":"other/myai/qwen3.5-4b","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest(http.MethodPost, "/route/v1/chat/completions", strings.NewReader(body))
	rr := httptest.NewRecorder()
	h.handleRoutedForward(rr, req, &RelaySession{UserID: "u-local", UserKey: "klocal"})

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", rr.Code, rr.Body.String())
	}
	if gotAuth != "" {
		t.Fatalf("expected empty Authorization header for no-key local upstream, got %q", gotAuth)
	}
}
