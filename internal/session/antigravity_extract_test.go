package session

import (
	"net/http"
	"testing"
	"time"

	"antigravity-proxy/internal/account"
)

func TestAntigravity_OAuthTokenRefreshStability(t *testing.T) {
	tempDir := t.TempDir()
	r := NewRouter()
	r.Init(tempDir)
	defer r.StopGC()

	acc1 := &account.Account{ID: "acc-1", Email: "weilimao96@gmail.com"}
	acc2 := &account.Account{ID: "acc-2", Email: "weilimao666@gmail.com"}
	acc3 := &account.Account{ID: "acc-3", Email: "weilimao0714@gmail.com"}
	pool := []*account.Account{acc1, acc2, acc3}

	agentBody := []byte(`{
		"model": "gemini-4-hydrogen-high",
		"project": "aicode-consumers",
		"request": {
			"labels": {
				"cascade_id": "176976a4-8abf-4cad-88f1-aeafcc751166",
				"root_cascade_id": "176976a4-8abf-4cad-88f1-aeafcc751166",
				"trajectory_id": "1b48b2da-8bf4-41ca-873e-e219528793a8"
			},
			"sessionId": "-3750763034362895579"
		},
		"requestId": "agent/176976a4-8abf-4cad-88f1-aeafcc751166/1795355965976/1b48b2da-8bf4-41ca-873e-e219528793a8/346",
		"requestType": "agent",
		"userAgent": "antigravity"
	}`)

	// 1. 刷新前 ya29.OLD Token
	req1, _ := http.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", nil)
	req1.RemoteAddr = "127.0.0.1:51001"
	req1.Header.Set("Authorization", "Bearer ya29.a0ARrdaM-OLD-TOKEN-1111111111")
	req1.Header.Set("User-Agent", "antigravity/hub/2.34.0 (aidev_client; os_type=windows; arch=amd64; cl=1026637980)")

	key1 := r.ExtractSessionKey(req1, agentBody)
	if key1 != "ag:176976a4" {
		t.Fatalf("expected stable key 'ag:176976a4', got %q", key1)
	}
	assigned1 := r.GetOrAssignAccount("acc:"+key1, pool, nil)
	if assigned1 == nil {
		t.Fatalf("expected account assigned before token refresh")
	}

	// 2. 1 小时后客户端自动刷新为 ya29.NEW Token，必须生成完全相同的 sessionKey 且命中同一账号
	req2, _ := http.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", nil)
	req2.RemoteAddr = "127.0.0.1:51002"
	req2.Header.Set("Authorization", "Bearer ya29.a0ARrdaM-NEW-REFRESHED-2222222222")
	req2.Header.Set("User-Agent", "antigravity/hub/2.34.0 (aidev_client; os_type=windows; arch=amd64; cl=1026637980)")

	key2 := r.ExtractSessionKey(req2, agentBody)
	if key2 != key1 {
		t.Fatalf("token refresh caused session key drift: before=%q after=%q", key1, key2)
	}
	assigned2 := r.GetOrAssignAccount("acc:"+key2, pool, nil)
	if assigned2 == nil || assigned2.ID != assigned1.ID {
		t.Fatalf("token refresh caused account switch: before=%s after=%+v", assigned1.Email, assigned2)
	}

	// 3. 刷新后紧跟的伴生 agent_monitoring 请求也必须收敛到同一账号
	monBody := []byte(`{
		"model": "gemini-4-hydrogen-sonar",
		"project": "aicode-consumers",
		"request": {"sessionId": "-3750763034362895579"},
		"requestId": "agent_monitoring/8433cb84-08d0-4b06-83b1-0757dbf14c88",
		"requestType": "agent_monitoring"
	}`)
	monKey := r.ExtractSessionKey(req2, monBody)
	if monKey != "ag" {
		t.Fatalf("expected companion base key 'ag', got %q", monKey)
	}
	assignedMon := r.GetOrAssignAccount("acc:"+monKey, pool, nil)
	if assignedMon == nil || assignedMon.ID != assigned1.ID {
		t.Fatalf("companion after token refresh switched account: got %+v, want %s", assignedMon, assigned1.Email)
	}
}

func TestAntigravity_CompanionFirstDoesNotPolluteSessionMap(t *testing.T) {
	tempDir := t.TempDir()
	r := NewRouter()
	r.Init(tempDir)
	defer r.StopGC()

	acc1 := &account.Account{ID: "acc-1", Email: "acc1@gmail.com"}
	acc2 := &account.Account{ID: "acc-2", Email: "acc2@gmail.com"}
	pool := []*account.Account{acc1, acc2}

	// 尚无任何主对话时，伴生请求 acc:ag 率先到达：应返回可用账号，但绝不写入 sessionMap["acc:ag"]
	got := r.GetOrAssignAccount("acc:ag", pool, nil)
	if got == nil {
		t.Fatalf("expected fallback account for standalone companion request")
	}

	r.RLock()
	_, polluted := r.sessionMap["acc:ag"]
	mapSize := len(r.sessionMap)
	r.RUnlock()
	if polluted || mapSize != 0 {
		t.Fatalf("companion baseKey 'acc:ag' must NOT pollute sessionMap, got polluted=%v size=%d", polluted, mapSize)
	}

	// 随后主对话到达，可以自由绑定并在之后将伴生请求收敛至自己
	mainAcc := r.GetOrAssignAccount("acc:ag:176976a4", pool, nil)
	if mainAcc == nil {
		t.Fatalf("expected account for main conversation")
	}
	compAfter := r.GetOrAssignAccount("acc:ag", pool, nil)
	if compAfter == nil || compAfter.ID != mainAcc.ID {
		t.Fatalf("companion should converge to main account %s, got %+v", mainAcc.Email, compAfter)
	}
}

func TestAntigravity_ProtocolFieldsAndPromptImmunity(t *testing.T) {
	r := NewRouter()
	mkAGReq := func(remote string) *http.Request {
		req, _ := http.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", nil)
		req.RemoteAddr = remote
		req.Header.Set("Authorization", "Bearer ya29.test-oauth-token-12345")
		req.Header.Set("User-Agent", "antigravity/hub/2.34.0 (aidev_client; os_type=windows; arch=amd64; cl=1026637980)")
		return req
	}

	tests := []struct {
		name   string
		remote string
		body   string
		want   string
	}{
		{
			name:   "子Agent携带root_cascade_id与cascade_id: 优先归并至root_cascade_id",
			remote: "127.0.0.1:40001",
			body: `{
				"requestType": "agent",
				"requestId": "agent/child999-aaaa-bbbb-cccc-111111111111/1795355965976/traj1111-aaaa-bbbb-cccc-222222222222/1",
				"request": {
					"labels": {
						"root_cascade_id": "root1234-8abf-4cad-88f1-aeafcc751166",
						"cascade_id": "child999-aaaa-bbbb-cccc-111111111111",
						"trajectory_id": "traj1111-aaaa-bbbb-cccc-222222222222"
					},
					"sessionId": "-3750763034362895579"
				}
			}`,
			want: "ag:root1234",
		},
		{
			name:   "computeRequestID分支2(4段无cascade_id): 跳过纯数字时间戳提取trajectory_id",
			remote: "127.0.0.1:40001",
			body: `{
				"requestType": "agent",
				"requestId": "agent/1795355965976/1b48b2da-8bf4-41ca-873e-e219528793a8/12",
				"request": {"sessionId": "-3750763034362895579"}
			}`,
			want: "ag:1b48b2da",
		},
		{
			name:   "computeRequestID分支3(2段随机UUID): 即使未知requestType也不提取单次随机UUID",
			remote: "127.0.0.1:40001",
			body: `{
				"requestType": "future_bg_task",
				"requestId": "future_bg_task/a641433b-d35b-4441-a586-92b6bcbf455e",
				"request": {"sessionId": "-3750763034362895579"}
			}`,
			want: "ag",
		},
		{
			name:   "官方checkpoint标题生成请求: 识别为伴生请求返回baseKey",
			remote: "127.0.0.1:40001",
			body: `{
				"model": "gemini-3.5-flash-lite",
				"requestType": "checkpoint",
				"requestId": "checkpoint/927db284-c760-4ab4-a238-6060c2f97b8a",
				"request": {"sessionId": "-3750763034362895579"}
			}`,
			want: "ag",
		},
		{
			name:   "对话正文包含agent_monitoring与假cascade_id字面量: 免疫正文注入，准确提取顶层真实ID",
			remote: "127.0.0.1:40001",
			body: `{
				"model": "gemini-4-hydrogen-high",
				"requestType": "agent",
				"requestId": "agent/0da7bab7-c0ed-467c-bff2-704f2c8d3d99/1795355969897/7c37edfd-9bfb-4835-be6b-835b71209ebb/6",
				"request": {
					"labels": {
						"root_cascade_id": "0da7bab7-c0ed-467c-bff2-704f2c8d3d99",
						"cascade_id": "0da7bab7-c0ed-467c-bff2-704f2c8d3d99"
					},
					"contents": [{"parts": [{"text": "讨论 \"requestType\": \"agent_monitoring\" 和 \"cascade_id\": \"ffffffff-0000-0000-0000-000000000000\""}]}]
				}
			}`,
			want: "ag:0da7bab7",
		},
		{
			name:   "远端非环回客户端: 保留来源主机隔离 ag@<ip>:<uuid8>",
			remote: "192.168.1.88:55432",
			body: `{
				"requestType": "agent",
				"request": {"labels": {"root_cascade_id": "176976a4-8abf-4cad-88f1-aeafcc751166"}}
			}`,
			want: "ag@192.168.1.88:176976a4",
		},
		{
			name:   "远端IPv6客户端: 冒号转下划线避免破坏parseBaseSessionKey分段",
			remote: "[2001:db8::1]:55432",
			body: `{
				"requestType": "agent",
				"request": {"labels": {"root_cascade_id": "176976a4-8abf-4cad-88f1-aeafcc751166"}}
			}`,
			want: "ag@2001_db8__1:176976a4",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := r.ExtractSessionKey(mkAGReq(tt.remote), []byte(tt.body))
			if got != tt.want {
				t.Fatalf("ExtractSessionKey = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAntigravity_TouchSessionConvergesCompanionToJustFinishedConversation(t *testing.T) {
	tempDir := t.TempDir()
	r := NewRouter()
	r.Init(tempDir)
	defer r.StopGC()

	acc1 := &account.Account{ID: "acc-1", Email: "conv1@gmail.com"}
	acc2 := &account.Account{ID: "acc-2", Email: "conv2@gmail.com"}
	pool := []*account.Account{acc1, acc2}

	// 模拟真实并发时间线：
	// 1. conv1 (176976a4) 先发起 (t=0)
	a1 := r.GetOrAssignAccount("acc:ag:176976a4", pool, nil)
	time.Sleep(15 * time.Millisecond)
	// 2. conv2 (0da7bab7) 晚 15ms 发起，打散到另一账号
	a2 := r.GetOrAssignAccount("acc:ag:0da7bab7", pool, nil)
	if a1.ID == a2.ID {
		t.Fatalf("expected two concurrent conversations to use distinct accounts, both got %s", a1.Email)
	}
	// 3. conv1 是长耗时思考请求，晚于 conv2 完成 -> 完成态调用 TouchSession 刷新活跃时间
	time.Sleep(15 * time.Millisecond)
	r.TouchSession("acc:ag:176976a4")

	// 4. 紧随 conv1 完成触发的伴生审查请求 acc:ag 必须收敛至 conv1 的账号 a1（而非发起更晚的 conv2）
	gotComp := r.GetOrAssignAccount("acc:ag", pool, nil)
	if gotComp == nil || gotComp.ID != a1.ID {
		t.Fatalf("companion after conv1 completion expected %s, got %+v", a1.Email, gotComp)
	}

	// 5. FindStickyAccount 也必须返回相同的 a1
	sticky := r.FindStickyAccount("acc:ag", pool)
	if sticky == nil || sticky.ID != a1.ID {
		t.Fatalf("FindStickyAccount after TouchSession expected %s, got %+v", a1.Email, sticky)
	}
}

func TestAntigravity_NoLoginNativeClientUsesStableAgBaseKey(t *testing.T) {
	r := NewRouter()
	req, _ := http.NewRequest(http.MethodPost, "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", nil)
	req.RemoteAddr = "127.0.0.1:52000"
	req.Header.Set("User-Agent", "antigravity/hub/2.34.0 (aidev_client; os_type=windows; arch=amd64; cl=1026637980)")

	body := []byte(`{"requestType":"agent","request":{"labels":{"root_cascade_id":"aabbccdd-1111-2222-3333-444444444444"}}}`)
	got := r.ExtractSessionKey(req, body)
	if got != "ag:aabbccdd" {
		t.Fatalf("no-login native Antigravity expected 'ag:aabbccdd', got %q", got)
	}
}

func TestContextKeyForPayload_SubagentIsolation(t *testing.T) {
	routingKey := "acc:ag:cac795c6"

	tests := []struct {
		name       string
		routingKey string
		body       string
		want       string
	}{
		{
			name:       "main conversation keeps routing key",
			routingKey: routingKey,
			body:       `{"requestType":"agent","request":{"labels":{"root_cascade_id":"cac795c6-b272-4b22-afce-c115ba7a19b4","cascade_id":"cac795c6-b272-4b22-afce-c115ba7a19b4"}}}`,
			want:       "acc:ag:cac795c6",
		},
		{
			name:       "direct subagent gets isolated context key",
			routingKey: routingKey,
			body:       `{"requestType":"agent","request":{"labels":{"root_cascade_id":"cac795c6-b272-4b22-afce-c115ba7a19b4","parent_cascade_id":"cac795c6-b272-4b22-afce-c115ba7a19b4","cascade_id":"ee2e7e7d-02a5-4c0e-a120-d65d531b04a1"}}}`,
			want:       "acc:ag:cac795c6:sub:ee2e7e7d",
		},
		{
			name:       "nested grandchild subagent uses own cascade id",
			routingKey: routingKey,
			body:       `{"requestType":"agent","request":{"labels":{"root_cascade_id":"cac795c6-b272-4b22-afce-c115ba7a19b4","parent_cascade_id":"ee2e7e7d-02a5-4c0e-a120-d65d531b04a1","cascade_id":"9999aaaa-1111-2222-3333-444444444444"}}}`,
			want:       "acc:ag:cac795c6:sub:9999aaaa",
		},
		{
			name:       "subagent with only parent_cascade_id gets isolated",
			routingKey: routingKey,
			body:       `{"requestType":"agent","request":{"labels":{"parent_cascade_id":"cac795c6-b272-4b22-afce-c115ba7a19b4","cascade_id":"4e5a2788-5197-48c8-81ec-086890725cc5"}}}`,
			want:       "acc:ag:cac795c6:sub:4e5a2788",
		},
		{
			name:       "companion request keeps routing key",
			routingKey: routingKey,
			body:       `{"requestType":"agent_monitoring","request":{"labels":{"root_cascade_id":"cac795c6-b272-4b22-afce-c115ba7a19b4","cascade_id":"ee2e7e7d-02a5-4c0e-a120-d65d531b04a1"}}}`,
			want:       "acc:ag:cac795c6",
		},
		{
			name:       "bare companion base key stays unchanged",
			routingKey: "acc:ag",
			body:       `{"requestType":"agent","request":{"labels":{"root_cascade_id":"cac795c6-b272-4b22-afce-c115ba7a19b4","cascade_id":"ee2e7e7d-02a5-4c0e-a120-d65d531b04a1"}}}`,
			want:       "acc:ag",
		},
		{
			name:       "non-antigravity payload keeps routing key",
			routingKey: "acc:codex:session-123",
			body:       `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
			want:       "acc:codex:session-123",
		},
		{
			name:       "invalid json keeps routing key",
			routingKey: routingKey,
			body:       `{not-json`,
			want:       "acc:ag:cac795c6",
		},
		{
			name:       "empty body keeps routing key",
			routingKey: routingKey,
			body:       ``,
			want:       "acc:ag:cac795c6",
		},
		{
			name:       "numeric cascade id ignored",
			routingKey: routingKey,
			body:       `{"requestType":"agent","request":{"labels":{"root_cascade_id":"cac795c6-b272-4b22-afce-c115ba7a19b4","cascade_id":"-3750763034362895579"}}}`,
			want:       "acc:ag:cac795c6",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ContextKeyForPayload(tc.routingKey, []byte(tc.body))
			if got != tc.want {
				t.Fatalf("ContextKeyForPayload(%q) = %q, want %q", tc.routingKey, got, tc.want)
			}
			if tc.want != "acc:ag" && !HasSubSessionSuffix(got) {
				t.Fatalf("expected HasSubSessionSuffix(%q) == true", got)
			}
		})
	}
}
