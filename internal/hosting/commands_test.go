package hosting

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"antigravity-proxy/internal/db"
)

func newMockSlashHub(t *testing.T, handler http.HandlerFunc) (*HubClient, func()) {
	t.Helper()
	srv := httptest.NewServer(handler)
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	daemonDir := t.TempDir()
	hubJSON := fmt.Sprintf(`{"pid":901,"httpPort":%d,"lsVersion":"2.43.0","csrfToken":"slash-tok"}`, port)
	if err := os.WriteFile(filepath.Join(daemonDir, "hub_slash.json"), []byte(hubJSON), 0644); err != nil {
		srv.Close()
		t.Fatalf("write hub_slash.json failed: %v", err)
	}
	return NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client()), srv.Close
}

func TestSlashCommands_NormalizeAndLegacyCompatibility(t *testing.T) {
	// 1. 旧任务 enableGoal=true, slashCommand="" -> /goal
	ref1 := SlashCommandRefFromTask("", "", "", true)
	if !IsGoalSystemCommand(ref1) || ref1.Name != "goal" || ref1.Type != SlashCommandTypeSystem {
		t.Fatalf("expected legacy enableGoal=true to map to system /goal, got %+v", ref1)
	}

	// 2. 旧任务 enableGoal=false, slashCommand="" -> 普通模式
	ref2 := SlashCommandRefFromTask("", "", "", false)
	if ref2.Name != "" {
		t.Fatalf("expected legacy enableGoal=false to map to empty, got %+v", ref2)
	}

	// 3. 保存非 /goal 插件指令 -> enableGoal 归一化为 false
	cmd, typ, plugin, eg := NormalizeSlashCommandFields("/agents-sdk", SlashCommandTypeSkill, "cloudflare", true)
	if cmd != "agents-sdk" || typ != SlashCommandTypeSkill || plugin != "cloudflare" || eg {
		t.Fatalf("unexpected normalized plugin command: cmd=%q type=%q plugin=%q eg=%v", cmd, typ, plugin, eg)
	}

	// 4. 插件内即使有同名 goal，也不得误判为系统 /goal
	cmd2, _, plugin2, eg2 := NormalizeSlashCommandFields("goal", SlashCommandTypeSkill, "custom-plugin", true)
	if cmd2 != "goal" || plugin2 != "custom-plugin" || eg2 {
		t.Fatalf("plugin goal must not be treated as system /goal: cmd=%q plugin=%q eg=%v", cmd2, plugin2, eg2)
	}

	// 5. 系统 /goal 归一化保留 enableGoal=true
	cmd3, typ3, plugin3, eg3 := NormalizeSlashCommandFields("goal", "", "", false)
	if cmd3 != "goal" || typ3 != SlashCommandTypeSystem || plugin3 != "" || !eg3 {
		t.Fatalf("system goal normalization mismatch: cmd=%q type=%q plugin=%q eg=%v", cmd3, typ3, plugin3, eg3)
	}
}

func TestSlashCommands_ListClassifySortAndOfflineFallback(t *testing.T) {
	var gotWSURIs []string
	var gotModel map[string]any

	client, cleanup := newMockSlashHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{"homeDirPath":"C:/test"}`))
		case lsServicePrefix + "GetUserStatus":
			_, _ = w.Write([]byte(`{
				"userStatus":{
					"cascadeModelConfigData":{
						"defaultOverrideModelConfig":{"modelOrAlias":{"model":"MODEL_DEFAULT_X"}}
					}
				}
			}`))
		case lsServicePrefix + "GetSlashCommands":
			var req struct {
				WorkspaceURIs []string `json:"workspaceUris"`
				CascadeConfig struct {
					PlannerConfig struct {
						RequestedModel map[string]any `json:"requestedModel"`
					} `json:"plannerConfig"`
				} `json:"cascadeConfig"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotWSURIs = req.WorkspaceURIs
			gotModel = req.CascadeConfig.PlannerConfig.RequestedModel
			_, _ = w.Write([]byte(`{
				"commands":[
					{"info":{"name":"compact","type":"SLASH_COMMAND_TYPE_SYSTEM","icon":"collapse_all"},"title":"compact","description":"Compact history"},
					{"info":{"name":"goal","type":"SLASH_COMMAND_TYPE_SYSTEM","icon":"timer","modelFacingText":"HUGE_GOAL_TEXT"},"title":"goal","description":"Run goal"},
					{"info":{"name":"plan","type":"SLASH_COMMAND_TYPE_SYSTEM","icon":"ballot","modelFacingText":"HUGE_PLAN_TEXT"},"title":"plan","description":"Plan first"},
					{"info":{"name":"deploy","type":"SLASH_COMMAND_TYPE_WORKFLOW","definitionPath":"e:/proj/.agent/workflows/deploy.md","modelFacingText":"WF"},"title":"deploy","description":"Deploy workflow"},
					{"info":{"name":"kdocs","type":"SLASH_COMMAND_TYPE_SKILL","definitionPath":"C:\\Users\\u\\.agents\\skills\\kdocs\\SKILL.md","modelFacingText":"KDOCS"},"title":"kdocs","description":"WPS docs"},
					{"info":{"name":"swarm","type":"SLASH_COMMAND_TYPE_SKILL","icon":"hub","definitionPath":"C:\\Users\\u\\.gemini\\antigravity\\builtin\\skills\\native_swarm\\SKILL.md","modelFacingText":"SWARM"},"title":"swarm","description":"Swarm"},
					{"info":{"name":"agents-sdk","type":"SLASH_COMMAND_TYPE_SKILL","definitionPath":"C:\\Users\\u\\.gemini\\config\\plugins\\cloudflare\\skills\\agents-sdk\\SKILL.md","logo":"file:///C:/icon.png","modelFacingText":"CF_TEXT","plugin":{"name":"cloudflare","displayName":"Cloudflare","logo":"file:///C:/icon.png"}},"title":"agents-sdk","description":"CF Agents SDK"},
					{"info":{"name":"check","type":"SLASH_COMMAND_TYPE_SKILL","definitionPath":"C:\\Users\\u\\.gemini\\config\\plugins\\plug-a\\skills\\check\\SKILL.md","modelFacingText":"PA","plugin":{"name":"plug-a","displayName":"Plugin A"}},"title":"check","description":"Check A"},
					{"info":{"name":"check","type":"SLASH_COMMAND_TYPE_SKILL","definitionPath":"C:\\Users\\u\\.gemini\\config\\plugins\\plug-b\\skills\\check\\SKILL.md","modelFacingText":"PB","plugin":{"name":"plug-b","displayName":"Plugin B"}},"title":"check","description":"Check B"}
				]
			}`))
		default:
			http.NotFound(w, r)
		}
	})
	defer cleanup()

	catalog := client.ListSlashCommands(context.Background(), "file:///e:/GPT/demo", "")
	if !catalog.Online || len(catalog.Commands) != 9 {
		t.Fatalf("expected online catalog with 9 commands, got %+v", catalog)
	}
	if len(gotWSURIs) != 1 || !strings.Contains(strings.ToLower(gotWSURIs[0]), "demo") {
		t.Fatalf("expected encoded workspaceUri passed to GetSlashCommands, got %+v", gotWSURIs)
	}
	if gotModel["model"] != "MODEL_DEFAULT_X" {
		t.Fatalf("expected defaultOverrideModelConfig MODEL_DEFAULT_X, got %+v", gotModel)
	}

	// 验证排序顺序：system(goal, plan, compact) -> workflow -> user -> plugin(sorted, unique keys) -> builtin
	wantKeys := []string{
		"system:goal",
		"system:plan",
		"system:compact",
		"workflow:deploy",
		"user:kdocs",
		"plugin:cloudflare:agents-sdk",
		"plugin:plug-a:check",
		"plugin:plug-b:check",
		"builtin:swarm",
	}
	for i, wantKey := range wantKeys {
		if catalog.Commands[i].Key != wantKey {
			t.Fatalf("index %d: want key %q, got %q (all=%+v)", i, wantKey, catalog.Commands[i].Key, catalog.Commands)
		}
	}
	if catalog.Commands[0].HasText != true || catalog.Commands[2].HasText != false {
		t.Fatalf("unexpected hasText flags: goal=%v compact=%v", catalog.Commands[0].HasText, catalog.Commands[2].HasText)
	}
	if catalog.Commands[5].PluginLabel != "Cloudflare" {
		t.Fatalf("expected PluginLabel Cloudflare, got %+v", catalog.Commands[5])
	}

	// 验证离线兜底返回 /goal
	offlineClient := NewHubClientWithDirs(t.TempDir(), t.TempDir(), nil)
	offCat := offlineClient.ListSlashCommands(context.Background(), "", "")
	if offCat.Online || len(offCat.Commands) != 1 || offCat.Commands[0].Name != "goal" || !offCat.Commands[0].IsFallback {
		t.Fatalf("expected offline fallback with /goal, got %+v", offCat)
	}
}

func TestSlashCommands_DispatchPluginDisambiguationAndMissingError(t *testing.T) {
	var startCount int
	var sendPayload map[string]any

	client, cleanup := newMockSlashHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{"homeDirPath":"C:/test"}`))
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{
				"commands":[
					{"info":{"name":"check","type":"SLASH_COMMAND_TYPE_SKILL","modelFacingText":"TEXT_A","plugin":{"name":"plug-a","displayName":"Plugin A"}}},
					{"info":{"name":"check","type":"SLASH_COMMAND_TYPE_SKILL","modelFacingText":"TEXT_B","logo":"file:///b.png","plugin":{"name":"plug-b","displayName":"Plugin B"}}}
				]
			}`))
		case lsServicePrefix + "StartCascade":
			startCount++
			_, _ = w.Write([]byte(`{"cascadeId":"cascade-plug-1"}`))
		case lsServicePrefix + "SendUserCascadeMessage":
			_ = json.NewDecoder(r.Body).Decode(&sendPayload)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	})
	defer cleanup()

	ctx := context.Background()

	// 1. 精确命中 plug-b 的同名指令，且完整透传 plugin 与 logo
	cid, err := client.DispatchTaskWithCommand(ctx, "file:///e:/GPT/demo", "Run check", "MODEL_M1", "", SlashCommandRef{
		Name:       "check",
		Type:       SlashCommandTypeSkill,
		PluginName: "plug-b",
	})
	if err != nil || cid != "cascade-plug-1" {
		t.Fatalf("expected plug-b dispatch ok, got cid=%s err=%v", cid, err)
	}
	items := sendPayload["items"].([]any)
	info := items[0].(map[string]any)["item"].(map[string]any)["slashCommand"].(map[string]any)["info"].(map[string]any)
	if info["modelFacingText"] != "TEXT_B" || info["logo"] != "file:///b.png" {
		t.Fatalf("expected full plug-b info, got %+v", info)
	}
	pluginObj := info["plugin"].(map[string]any)
	if pluginObj["name"] != "plug-b" || pluginObj["displayName"] != "Plugin B" {
		t.Fatalf("expected plugin metadata preserved, got %+v", pluginObj)
	}

	// 2. 不存在的插件指令应在 StartCascade 前报错，不产生空白会话
	_, err = client.DispatchTaskWithCommand(ctx, "file:///e:/GPT/demo", "Run missing", "MODEL_M1", "", SlashCommandRef{
		Name:       "removed-cmd",
		Type:       SlashCommandTypeSkill,
		PluginName: "old-plugin",
	})
	if err == nil || !strings.Contains(err.Error(), "old-plugin") {
		t.Fatalf("expected explicit error for missing plugin command, got %v", err)
	}
	if startCount != 1 {
		t.Fatalf("expected StartCascade NOT called when command missing, got startCount=%d", startCount)
	}
}

func TestSlashCommands_MultiSelectResolveAndDispatch(t *testing.T) {
	// 1. 归一化、去重、保序与旧字段镜像
	dbRefs, firstCmd, firstType, firstPlugin, hasGoal := NormalizeSlashCommandListFields([]SlashCommandRef{
		{Name: "/plan", Type: SlashCommandTypeSystem},
		{Name: "agents-sdk", Type: SlashCommandTypeSkill, PluginName: "cloudflare"},
		{Name: "goal", Type: ""},
		{Name: "PLAN", Type: SlashCommandTypeSystem}, // 重复应被忽略
		{Name: "goal", Type: SlashCommandTypeSkill, PluginName: "plug-a"},
		{Name: "   "},
	})
	if len(dbRefs) != 4 || firstCmd != "plan" || firstType != SlashCommandTypeSystem || firstPlugin != "" || !hasGoal {
		t.Fatalf("unexpected normalized multi refs: refs=%+v first=(%q,%q,%q) hasGoal=%v", dbRefs, firstCmd, firstType, firstPlugin, hasGoal)
	}
	if dbRefs[2].Name != "goal" || dbRefs[2].Type != SlashCommandTypeSystem || dbRefs[2].PluginName != "" {
		t.Fatalf("expected normalized system /goal at index 2, got %+v", dbRefs[2])
	}
	if dbRefs[3].PluginName != "plug-a" {
		t.Fatalf("plugin goal must remain distinct from system /goal, got %+v", dbRefs[3])
	}

	// 2. 显式空切片 [] 不得回退旧 enableGoal=true
	emptyRefs := SlashCommandRefsFromTask([]db.HostingSlashCommand{}, "", "", "", true)
	if len(emptyRefs) != 0 {
		t.Fatalf("expected explicit empty slice to stay empty, got %+v", emptyRefs)
	}
	legacyRefs := SlashCommandRefsFromTask(nil, "", "", "", true)
	if len(legacyRefs) != 1 || !IsGoalSystemCommand(legacyRefs[0]) {
		t.Fatalf("expected nil slice to fall back to legacy enableGoal=true, got %+v", legacyRefs)
	}
	if got := FormatSlashCommandSummary(emptyRefs); got != "普通模式" {
		t.Fatalf("unexpected empty summary: %q", got)
	}
	if got := FormatSlashCommandSummary([]SlashCommandRef{
		{Name: "goal", Type: SlashCommandTypeSystem},
		{Name: "agents-sdk", Type: SlashCommandTypeSkill, PluginName: "cloudflare"},
	}); !strings.Contains(got, "/goal + /agents-sdk(cloudflare)") {
		t.Fatalf("unexpected multi summary: %q", got)
	}

	// 3. 批量解析仅调用 1 次 GetSlashCommands，items 按顺序插入空格分隔，缺失指令在 StartCascade 前报错
	var slashCalls int
	var startCount int
	var lastSendItems []any
	client, cleanup := newMockSlashHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{"homeDirPath":"C:/test"}`))
		case lsServicePrefix + "GetSlashCommands":
			slashCalls++
			_, _ = w.Write([]byte(`{
				"commands":[
					{"info":{"name":"goal","type":"SLASH_COMMAND_TYPE_SYSTEM","modelFacingText":"GOAL_T"}},
					{"info":{"name":"plan","type":"SLASH_COMMAND_TYPE_SYSTEM","modelFacingText":"PLAN_T"}},
					{"info":{"name":"check","type":"SLASH_COMMAND_TYPE_SKILL","modelFacingText":"CHECK_B","plugin":{"name":"plug-b","displayName":"Plugin B"}}}
				]
			}`))
		case lsServicePrefix + "StartCascade":
			startCount++
			_, _ = w.Write([]byte(`{"cascadeId":"cas-multi-1"}`))
		case lsServicePrefix + "SendUserCascadeMessage":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			lastSendItems = req["items"].([]any)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	})
	defer cleanup()

	ctx := context.Background()
	cid, err := client.DispatchTaskWithCommands(ctx, "file:///e:/GPT/demo", "Do multi", "MODEL_M1", "", []SlashCommandRef{
		{Name: "goal", Type: SlashCommandTypeSystem},
		{Name: "plan", Type: SlashCommandTypeSystem},
		{Name: "check", Type: SlashCommandTypeSkill, PluginName: "plug-b"},
	})
	if err != nil || cid != "cas-multi-1" {
		t.Fatalf("multi dispatch failed: cid=%s err=%v", cid, err)
	}
	if slashCalls != 1 {
		t.Fatalf("expected single GetSlashCommands RPC for batch resolve, got %d", slashCalls)
	}
	// [goal, " ", plan, " ", check, " Do multi"] -> 6 items
	if len(lastSendItems) != 6 {
		t.Fatalf("expected 6 items for 3 commands + prompt, got %d (%+v)", len(lastSendItems), lastSendItems)
	}
	nameAt := func(i int) string {
		return lastSendItems[i].(map[string]any)["item"].(map[string]any)["slashCommand"].(map[string]any)["info"].(map[string]any)["name"].(string)
	}
	if nameAt(0) != "goal" || nameAt(2) != "plan" || nameAt(4) != "check" {
		t.Fatalf("unexpected command order in items: %+v", lastSendItems)
	}
	if lastSendItems[1].(map[string]any)["text"] != " " || lastSendItems[3].(map[string]any)["text"] != " " || lastSendItems[5].(map[string]any)["text"] != " Do multi" {
		t.Fatalf("unexpected separator/prompt text items: %+v", lastSendItems)
	}

	// 单指令派发仍保持 2 items（向后一致）
	if _, err := client.DispatchTaskWithCommands(ctx, "file:///e:/GPT/demo", "Solo", "MODEL_M1", "", []SlashCommandRef{
		{Name: "plan", Type: SlashCommandTypeSystem},
	}); err != nil {
		t.Fatalf("solo dispatch failed: %v", err)
	}
	if len(lastSendItems) != 2 {
		t.Fatalf("expected 2 items for single command, got %d", len(lastSendItems))
	}

	// 多指令中任一非 /goal 指令缺失时必须在 StartCascade 前拦截
	_, err = client.DispatchTaskWithCommands(ctx, "file:///e:/GPT/demo", "Broken", "MODEL_M1", "", []SlashCommandRef{
		{Name: "goal", Type: SlashCommandTypeSystem},
		{Name: "missing-skill", Type: SlashCommandTypeSkill, PluginName: "gone-plug"},
	})
	if err == nil || !strings.Contains(err.Error(), "gone-plug") {
		t.Fatalf("expected missing plugin error before StartCascade, got %v", err)
	}
	if startCount != 2 {
		t.Fatalf("expected StartCascade not called on missing multi command, got startCount=%d", startCount)
	}
}
