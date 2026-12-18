package hosting

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	_ "github.com/glebarez/go-sqlite"
)

func TestHubClient_DiscoverAndDispatchGoal(t *testing.T) {
	var startPayload map[string]any
	var sendPayload map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Codeium-Csrf-Token") != "test-csrf-token" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{"homeDirPath":"C:/test"}`))
		case lsServicePrefix + "GetUserStatus":
			_, _ = w.Write([]byte(`{
				"userStatus":{
					"email":"tester@example.com",
					"cascadeModelConfigData":{
						"clientModelConfigs":[
							{"label":"Gemini 4 Neon (High)","modelOrAlias":{"model":"MODEL_PLACEHOLDER_M532"}}
						]
					}
				}
			}`))
		case lsServicePrefix + "GetAllCascadeTrajectories":
			_, _ = w.Write([]byte(`{"trajectorySummaries":{}}`))
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{
				"commands":[
					{
						"info":{
							"name":"goal",
							"modelFacingText":"GOAL_SYSTEM_TEXT",
							"type":"SLASH_COMMAND_TYPE_SYSTEM",
							"icon":"timer"
						},
						"title":"goal"
					}
				]
			}`))
		case lsServicePrefix + "StartCascade":
			_ = json.NewDecoder(r.Body).Decode(&startPayload)
			_, _ = w.Write([]byte(`{"cascadeId":"cascade-new-001"}`))
		case lsServicePrefix + "SendUserCascadeMessage":
			_ = json.NewDecoder(r.Body).Decode(&sendPayload)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	daemonDir := t.TempDir()
	// 写入一个无效旧 hub 与一个有效主 hub
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_11111.json"), []byte(`{"pid":11111,"httpPort":11111,"csrfToken":"dead"}`), 0644)
	hubJSON := fmt.Sprintf(`{"pid":999,"httpPort":%d,"lsVersion":"2.41.3","csrfToken":"test-csrf-token"}`, port)
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_valid.json"), []byte(hubJSON), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	ctx := context.Background()

	status := client.GetHubStatus(ctx)
	if !status.Online || status.Port != port || status.UserEmail != "tester@example.com" {
		t.Fatalf("unexpected HubStatus: %+v", status)
	}

	models, err := client.ListModels(ctx)
	if err != nil || len(models) != 1 || models[0].ModelID != "MODEL_PLACEHOLDER_M532" {
		t.Fatalf("unexpected ListModels: %+v, err=%v", models, err)
	}

	wsURI := "file:///e:/GPT/my-proj"
	cascadeID, err := client.DispatchGoalTask(ctx, wsURI, "Fix all bugs", "", true)
	if err != nil || cascadeID != "cascade-new-001" {
		t.Fatalf("DispatchGoalTask failed: id=%s err=%v", cascadeID, err)
	}

	// 验证 StartCascade 绑定了正确的工作区与默认模型（requestedModel 必须为 Model 枚举字符串而非对象）
	wantURI := ToAntigravityEncodedURI(wsURI)
	wsList, _ := startPayload["workspaceUris"].([]any)
	if len(wsList) != 1 || wsList[0] != wantURI {
		t.Fatalf("unexpected workspaceUris in StartCascade: want %s, got %+v", wantURI, startPayload)
	}
	if _, hasMeta := startPayload["metadata"]; hasMeta {
		t.Fatalf("StartCascadeRequest must not include unknown metadata field: %+v", startPayload)
	}
	reqModelStr, ok := startPayload["requestedModel"].(string)
	if !ok || reqModelStr != "MODEL_PLACEHOLDER_M532" {
		t.Fatalf("expected StartCascade requestedModel to be enum string MODEL_PLACEHOLDER_M532, got %T (%+v)", startPayload["requestedModel"], startPayload["requestedModel"])
	}

	// 验证 SendUserCascadeMessage 注入了 /goal SlashCommandScopeItem 与 ModelOrAlias
	cascadeCfg, _ := sendPayload["cascadeConfig"].(map[string]any)
	plannerCfg, _ := cascadeCfg["plannerConfig"].(map[string]any)
	sendModel, _ := plannerCfg["requestedModel"].(map[string]any)
	if sendModel["model"] != "MODEL_PLACEHOLDER_M532" {
		t.Fatalf("expected SendUserCascadeMessage requestedModel.model=MODEL_PLACEHOLDER_M532, got %+v", plannerCfg["requestedModel"])
	}
	items, _ := sendPayload["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 items (slashCommand + prompt text), got %d", len(items))
	}
	firstItem := items[0].(map[string]any)
	sc := firstItem["item"].(map[string]any)["slashCommand"].(map[string]any)["info"].(map[string]any)
	if sc["name"] != "goal" || sc["type"] != "SLASH_COMMAND_TYPE_SYSTEM" || sc["modelFacingText"] != "GOAL_SYSTEM_TEXT" {
		t.Fatalf("unexpected slashCommand payload: %+v", sc)
	}
	secondItem := items[1].(map[string]any)
	if !strings.Contains(secondItem["text"].(string), "Fix all bugs") {
		t.Fatalf("expected prompt text in second item, got %+v", secondItem)
	}
}

func TestHubClient_ListWorkspaces(t *testing.T) {
	storageDir := t.TempDir()
	projOpen := t.TempDir()
	projRecent := t.TempDir()

	openURI, _ := NormalizeWorkspaceURIAndPath(projOpen)
	recentURI, _ := NormalizeWorkspaceURIAndPath(projRecent)

	storageJSON := fmt.Sprintf(`{"windowsState":{"lastActiveWindow":{"folder":%q},"openedWindows":[{"folder":%q}]}}`, openURI, openURI)
	if err := os.WriteFile(filepath.Join(storageDir, "storage.json"), []byte(storageJSON), 0644); err != nil {
		t.Fatalf("write storage.json failed: %v", err)
	}

	// 构造临时 state.vscdb
	dbPath := filepath.Join(storageDir, "state.vscdb")
	conn, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open temp state.vscdb failed: %v", err)
	}
	_, _ = conn.Exec(`CREATE TABLE ItemTable (key TEXT PRIMARY KEY, value TEXT)`)
	recentVal := fmt.Sprintf(`{"entries":[{"folderUri":%q},{"folderUri":"file:///non/existent/path/xyz"}]}`, recentURI)
	_, _ = conn.Exec(`INSERT INTO ItemTable (key, value) VALUES ('history.recentlyOpenedPathsList', ?)`, recentVal)
	_ = conn.Close()

	client := NewHubClientWithDirs(t.TempDir(), storageDir, nil)
	list, err := client.ListWorkspaces(context.Background())
	if err != nil {
		t.Fatalf("ListWorkspaces failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 existing workspaces (skipping non-existent), got %d: %+v", len(list), list)
	}
	if !list[0].IsOpen || normalizeKey(list[0].Path) != normalizeKey(projOpen) {
		t.Fatalf("expected open workspace first, got %+v", list[0])
	}
	if runtime.GOOS == "windows" && !strings.HasPrefix(list[0].URI, "file:///") {
		t.Fatalf("expected canonical file:/// URI, got %s", list[0].URI)
	}
}

func TestHubClient_ModelAliasAndDefault(t *testing.T) {
	var startPayloads []map[string]any
	var sendPayloads []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Codeium-Csrf-Token") != "alias-token" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{"homeDirPath":"C:/test"}`))
		case lsServicePrefix + "GetUserStatus":
			_, _ = w.Write([]byte(`{
				"userStatus":{
					"email":"alias@example.com",
					"cascadeModelConfigData":{
						"defaultOverrideModelConfig":{"modelOrAlias":{"model":"MODEL_DEFAULT_999"}},
						"clientModelConfigs":[
							{"label":"First Model","modelOrAlias":{"model":"MODEL_FIRST_001"}},
							{"label":"Pro Alias","modelOrAlias":{"alias":"MODEL_ALIAS_PRO"}}
						]
					}
				}
			}`))
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{"commands":[]}`))
		case lsServicePrefix + "StartCascade":
			var p map[string]any
			_ = json.NewDecoder(r.Body).Decode(&p)
			startPayloads = append(startPayloads, p)
			_, _ = w.Write([]byte(`{"cascadeId":"cascade-alias-001"}`))
		case lsServicePrefix + "SendUserCascadeMessage":
			var p map[string]any
			_ = json.NewDecoder(r.Body).Decode(&p)
			sendPayloads = append(sendPayloads, p)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	daemonDir := t.TempDir()
	hubJSON := fmt.Sprintf(`{"pid":888,"httpPort":%d,"lsVersion":"2.42.0","csrfToken":"alias-token"}`, port)
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_alias.json"), []byte(hubJSON), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	ctx := context.Background()

	// 1. modelID 为空时优先使用 defaultOverrideModelConfig
	if _, err := client.DispatchGoalTask(ctx, "file:///e:/GPT/demo", "Check", "", false); err != nil {
		t.Fatalf("DispatchGoalTask default failed: %v", err)
	}
	if got, _ := startPayloads[0]["requestedModel"].(string); got != "MODEL_DEFAULT_999" {
		t.Fatalf("expected defaultOverrideModelConfig MODEL_DEFAULT_999, got %+v", startPayloads[0]["requestedModel"])
	}

	// 2. 传入 MODEL_ALIAS_ 时 StartCascade 省略枚举 requestedModel，SendUserCascadeMessage 使用 {"alias": ...}
	if _, err := client.DispatchGoalTask(ctx, "file:///e:/GPT/demo", "Check alias", "MODEL_ALIAS_PRO", false); err != nil {
		t.Fatalf("DispatchGoalTask alias failed: %v", err)
	}
	if _, hasReqModel := startPayloads[1]["requestedModel"]; hasReqModel {
		t.Fatalf("expected StartCascade to omit requestedModel for alias, got %+v", startPayloads[1]["requestedModel"])
	}
	plannerCfg := sendPayloads[1]["cascadeConfig"].(map[string]any)["plannerConfig"].(map[string]any)
	reqModelObj := plannerCfg["requestedModel"].(map[string]any)
	if reqModelObj["alias"] != "MODEL_ALIAS_PRO" {
		t.Fatalf("expected plannerConfig.requestedModel.alias=MODEL_ALIAS_PRO, got %+v", reqModelObj)
	}
}

func TestHubClient_ProjectBindingAndEncodedURI(t *testing.T) {
	projDir := t.TempDir()
	encodedProjURI := ToAntigravityEncodedURI(projDir)
	upperInputPath := strings.ToUpper(projDir)

	gitDir := t.TempDir()
	encodedGitURI := ToAntigravityEncodedURI(gitDir)

	var startPayloads []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Codeium-Csrf-Token") != "proj-token" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{"homeDirPath":"C:/test"}`))
		case lsServicePrefix + "GetUserStatus":
			_, _ = w.Write([]byte(`{
				"userStatus":{
					"email":"proj@example.com",
					"cascadeModelConfigData":{
						"clientModelConfigs":[
							{"label":"Gemini 4","modelOrAlias":{"model":"MODEL_PLACEHOLDER_M532"}}
						]
					}
				}
			}`))
		case lsServicePrefix + "GetAllCascadeTrajectories":
			_, _ = w.Write([]byte(`{"trajectorySummaries":{}}`))
		case lsServicePrefix + "ListProjects":
			_, _ = w.Write([]byte(`{"projectIds":["proj-folder-1","proj-git-2"]}`))
		case lsServicePrefix + "ReadProjects":
			var req struct {
				IDs []string `json:"ids"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if len(req.IDs) != 2 {
				http.Error(w, "unexpected ids", http.StatusBadRequest)
				return
			}
			resp := map[string]any{
				"projects": []map[string]any{
					{
						"id":   "proj-folder-1",
						"name": "folder-proj",
						"projectResources": map[string]any{
							"resources": []map[string]any{
								{"folderUri": encodedProjURI},
							},
						},
					},
					{
						"id":   "proj-git-2",
						"name": "git-proj",
						"projectResources": map[string]any{
							"resources": []map[string]any{
								{
									"gitFolder": map[string]any{
										"folderUri": encodedGitURI,
									},
								},
							},
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{"commands":[]}`))
		case lsServicePrefix + "StartCascade":
			var p map[string]any
			_ = json.NewDecoder(r.Body).Decode(&p)
			startPayloads = append(startPayloads, p)
			_, _ = w.Write([]byte(fmt.Sprintf(`{"cascadeId":"cascade-proj-%d"}`, len(startPayloads))))
		case lsServicePrefix + "SendUserCascadeMessage":
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	daemonDir := t.TempDir()
	hubJSON := fmt.Sprintf(`{"pid":777,"httpPort":%d,"lsVersion":"2.42.0","csrfToken":"proj-token"}`, port)
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_proj.json"), []byte(hubJSON), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	ctx := context.Background()

	// 1. 验证 ListWorkspaces 能从 ListProjects/ReadProjects 聚合工程并填充 ProjectID
	workspaces, err := client.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces failed: %v", err)
	}
	if len(workspaces) != 2 {
		t.Fatalf("expected 2 workspaces from ListProjects, got %d: %+v", len(workspaces), workspaces)
	}
	projIDMap := make(map[string]string)
	for _, ws := range workspaces {
		projIDMap[normalizeKey(ws.Path)] = ws.ProjectID
	}
	if projIDMap[normalizeKey(projDir)] != "proj-folder-1" || projIDMap[normalizeKey(gitDir)] != "proj-git-2" {
		t.Fatalf("unexpected projectId mapping from ListWorkspaces: %+v", projIDMap)
	}

	// 2. 验证通过普通 folderUri（大小写不敏感匹配）派发时使用 projectEnvConfig 绑定项目并省略冲突的 workspaceUris
	id1, err := client.DispatchGoalTask(ctx, upperInputPath, "Check proj 1", "", true)
	if err != nil || id1 != "cascade-proj-1" {
		t.Fatalf("DispatchGoalTask 1 failed: id=%s err=%v", id1, err)
	}
	pe1, _ := startPayloads[0]["projectEnvConfig"].(map[string]any)
	if pe1["projectId"] != "proj-folder-1" {
		t.Fatalf("expected projectEnvConfig.projectId=proj-folder-1, got %+v", startPayloads[0])
	}
	if _, hasDefaultEnv := pe1["defaultProjectEnvironment"].(map[string]any); !hasDefaultEnv {
		t.Fatalf("expected defaultProjectEnvironment object in projectEnvConfig, got %+v", pe1)
	}
	if _, hasWS := startPayloads[0]["workspaceUris"]; hasWS {
		t.Fatalf("expected StartCascade to omit workspaceUris when projectEnvConfig is set, got %+v", startPayloads[0])
	}

	// 3. 验证通过 gitFolder.folderUri 匹配时同样注入 projectEnvConfig
	id2, err := client.DispatchGoalTask(ctx, gitDir, "Check proj 2", "", false)
	if err != nil || id2 != "cascade-proj-2" {
		t.Fatalf("DispatchGoalTask 2 failed: id=%s err=%v", id2, err)
	}
	pe2, _ := startPayloads[1]["projectEnvConfig"].(map[string]any)
	if pe2["projectId"] != "proj-git-2" {
		t.Fatalf("expected projectEnvConfig.projectId=proj-git-2, got %+v", startPayloads[1])
	}
	if _, hasWS := startPayloads[1]["workspaceUris"]; hasWS {
		t.Fatalf("expected StartCascade to omit workspaceUris when projectEnvConfig is set, got %+v", startPayloads[1])
	}
}
