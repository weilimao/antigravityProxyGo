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
	"testing"
)

func assertPlanExecuteAgentSpec(t *testing.T, payload map[string]any, label string) {
	t.Helper()
	spec, ok := payload["customAgentSpec"].(map[string]any)
	if !ok {
		t.Fatalf("%s missing customAgentSpec: %+v", label, payload)
	}
	builtin, ok := spec["builtinAgent"].(map[string]any)
	if !ok {
		t.Fatalf("%s missing builtinAgent: %+v", label, spec)
	}
	def, ok := builtin["defaultAgent"].(map[string]any)
	if !ok {
		t.Fatalf("%s missing defaultAgent: %+v", label, builtin)
	}
	if def["planExecute"] != true || def["isInteractive"] != true || def["isGoogle"] != false || def["surface"] != agentSurfaceHub {
		t.Fatalf("%s unexpected defaultAgent spec: %+v", label, def)
	}
}

func TestBuildDispatchConfig_CustomOrchestrator(t *testing.T) {
	plan := dispatchPlan{planExecute: true, executionModel: "MODEL_PLACEHOLDER_M669"}
	items := []map[string]any{{"text": "hi"}}

	startReq := buildStartCascadeRequest("proj-1", "", "MODEL_PLACEHOLDER_M535", plan)
	assertPlanExecuteAgentSpec(t, startReq, "StartCascade")
	if startReq["requestedModel"] != "MODEL_PLACEHOLDER_M535" {
		t.Fatalf("expected requestedModel=M535, got %+v", startReq["requestedModel"])
	}

	sendReq := buildSendCascadeMessageRequest("cid-1", items, "MODEL_PLACEHOLDER_M535", plan)
	assertPlanExecuteAgentSpec(t, sendReq, "SendUserCascadeMessage")
	cfg := sendReq["cascadeConfig"].(map[string]any)
	planner := cfg["plannerConfig"].(map[string]any)
	if planner["planModel"] != "MODEL_PLACEHOLDER_M535" {
		t.Fatalf("expected plannerConfig.planModel=M535, got %+v", planner)
	}
	if _, hasConv := planner["conversational"]; hasConv {
		t.Fatalf("orchestrator mode must not emit legacy conversational config: %+v", planner)
	}
	if _, hasReqModel := planner["requestedModel"]; hasReqModel {
		t.Fatalf("non-alias orchestrator mode should use planModel instead of requestedModel: %+v", planner)
	}
	planExec := planner["planExecuteConfig"].(map[string]any)
	if planExec["executionModel"] != "MODEL_PLACEHOLDER_M669" {
		t.Fatalf("expected executionModel=M669, got %+v", planExec)
	}
	execCfg := cfg["executorConfig"].(map[string]any)
	if execCfg["useCoreDirect"] != true || execCfg["enableTasks"] != true {
		t.Fatalf("expected useCoreDirect=true and enableTasks=true, got %+v", execCfg)
	}

	// MODEL_ALIAS_ 边界：StartCascade 省略 requestedModel，SendUserCascadeMessage 保留 {"alias": ...}。
	aliasStart := buildStartCascadeRequest("", "file:///e:/demo", "MODEL_ALIAS_PRO", plan)
	assertPlanExecuteAgentSpec(t, aliasStart, "StartCascade(alias)")
	if _, exists := aliasStart["requestedModel"]; exists {
		t.Fatalf("alias must omit StartCascade.requestedModel, got %+v", aliasStart)
	}
	aliasSend := buildSendCascadeMessageRequest("cid-alias", items, "MODEL_ALIAS_PRO", plan)
	aliasPlanner := aliasSend["cascadeConfig"].(map[string]any)["plannerConfig"].(map[string]any)
	if _, exists := aliasPlanner["planModel"]; exists {
		t.Fatalf("alias must omit planModel, got %+v", aliasPlanner)
	}
	aliasObj := aliasPlanner["requestedModel"].(map[string]any)
	if aliasObj["alias"] != "MODEL_ALIAS_PRO" {
		t.Fatalf("expected requestedModel.alias=MODEL_ALIAS_PRO, got %+v", aliasObj)
	}
}

func TestBuildDispatchConfig_StandardModeUnchanged(t *testing.T) {
	plan := dispatchPlan{}
	items := []map[string]any{{"text": "hello"}}

	startReq := buildStartCascadeRequest("", "file:///e:/demo", "MODEL_PLACEHOLDER_M559", plan)
	if _, hasSpec := startReq["customAgentSpec"]; hasSpec {
		t.Fatalf("standard mode must omit customAgentSpec in StartCascade: %+v", startReq)
	}

	sendReq := buildSendCascadeMessageRequest("cid-std", items, "MODEL_PLACEHOLDER_M559", plan)
	if _, hasSpec := sendReq["customAgentSpec"]; hasSpec {
		t.Fatalf("standard mode must omit customAgentSpec in SendUserCascadeMessage: %+v", sendReq)
	}
	cfg := sendReq["cascadeConfig"].(map[string]any)
	planner := cfg["plannerConfig"].(map[string]any)
	if _, hasPlanExec := planner["planExecuteConfig"]; hasPlanExec {
		t.Fatalf("standard mode must omit planExecuteConfig: %+v", planner)
	}
	if _, hasPlanModel := planner["planModel"]; hasPlanModel {
		t.Fatalf("standard mode must keep requestedModel instead of planModel: %+v", planner)
	}
	conv := planner["conversational"].(map[string]any)
	if conv["agenticMode"] != true || conv["plannerMode"] != "CONVERSATIONAL_PLANNER_MODE_DEFAULT" {
		t.Fatalf("standard mode conversational mismatch: %+v", conv)
	}
	execCfg := cfg["executorConfig"].(map[string]any)
	if _, hasCoreDirect := execCfg["useCoreDirect"]; hasCoreDirect {
		t.Fatalf("standard mode must omit useCoreDirect: %+v", execCfg)
	}
	if execCfg["enableTasks"] != true {
		t.Fatalf("standard mode must keep enableTasks=true: %+v", execCfg)
	}
}

func TestHubClient_DispatchOrchestratorPresetDynamic(t *testing.T) {
	failAvail := false
	var startPayloads []map[string]any
	var sendPayloads []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{"homeDirPath":"C:/test"}`))
		case lsServicePrefix + "GetAvailableModels":
			if failAvail {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{
				"response":{
					"models":{
						"gemini-pro-orchestrator-neon":{
							"displayName":"Orchestrator (Neon)",
							"model":"MODEL_PLACEHOLDER_M537",
							"modelExperiments":{
								"experiments":{
									"plan-execute-config":{
										"stringValue":"{\"executionModel\": \"MODEL_PLACEHOLDER_M669\"}"
									}
								}
							}
						}
					}
				}
			}`))
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{"commands":[]}`))
		case lsServicePrefix + "StartCascade":
			var p map[string]any
			_ = json.NewDecoder(r.Body).Decode(&p)
			startPayloads = append(startPayloads, p)
			_, _ = w.Write([]byte(fmt.Sprintf(`{"cascadeId":"cid-dyn-%d"}`, len(startPayloads))))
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
	hubJSON := fmt.Sprintf(`{"pid":610,"httpPort":%d,"lsVersion":"2.43.1","csrfToken":"dyn-tok"}`, port)
	if err := os.WriteFile(filepath.Join(daemonDir, "hub_dyn.json"), []byte(hubJSON), 0644); err != nil {
		t.Fatalf("write hub file: %v", err)
	}
	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	ctx := context.Background()

	// 1. 官方预设且 executionModelID 为空时，动态从 plan-execute-config 提取 M669 并激活 planExecute。
	if _, err := client.DispatchGoalTaskWithExecutor(ctx, "file:///e:/GPT/demo", "Check", "MODEL_PLACEHOLDER_M537", "", false); err != nil {
		t.Fatalf("preset dispatch failed: %v", err)
	}
	assertPlanExecuteAgentSpec(t, startPayloads[0], "StartCascade(preset)")
	assertPlanExecuteAgentSpec(t, sendPayloads[0], "SendUserCascadeMessage(preset)")
	planner0 := sendPayloads[0]["cascadeConfig"].(map[string]any)["plannerConfig"].(map[string]any)
	planExec0 := planner0["planExecuteConfig"].(map[string]any)
	if planExec0["executionModel"] != "MODEL_PLACEHOLDER_M669" {
		t.Fatalf("expected dynamically resolved executionModel=M669, got %+v", planExec0)
	}

	// 2. GetAvailableModels 返回 503 时安全降级，不阻断派发。
	failAvail = true
	if _, err := client.DispatchGoalTaskWithExecutor(ctx, "file:///e:/GPT/demo", "Fallback", "MODEL_PLACEHOLDER_M537", "", false); err != nil {
		t.Fatalf("expected graceful fallback when GetAvailableModels returns 503, got %v", err)
	}
	if _, hasSpec := startPayloads[1]["customAgentSpec"]; hasSpec {
		t.Fatalf("expected fallback dispatch without customAgentSpec, got %+v", startPayloads[1])
	}
	planner1 := sendPayloads[1]["cascadeConfig"].(map[string]any)["plannerConfig"].(map[string]any)
	if _, hasPlanExec := planner1["planExecuteConfig"]; hasPlanExec {
		t.Fatalf("expected fallback dispatch without planExecuteConfig, got %+v", planner1)
	}
}

func TestHubClient_DispatchOrchestratorWithCommands(t *testing.T) {
	var startPayload map[string]any
	var sendPayload map[string]any
	var annotPayload map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{"homeDirPath":"C:/test"}`))
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{
				"commands":[
					{"info":{"name":"goal","type":"SLASH_COMMAND_TYPE_SYSTEM","modelFacingText":"GOAL_TXT"}},
					{"info":{"name":"swarm","type":"SLASH_COMMAND_TYPE_SKILL","modelFacingText":"SWARM_TXT"}}
				]
			}`))
		case lsServicePrefix + "StartCascade":
			_ = json.NewDecoder(r.Body).Decode(&startPayload)
			_, _ = w.Write([]byte(`{"cascadeId":"cid-orch-cmd"}`))
		case lsServicePrefix + "UpdateConversationAnnotations":
			_ = json.NewDecoder(r.Body).Decode(&annotPayload)
			_, _ = w.Write([]byte(`{}`))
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
	hubJSON := fmt.Sprintf(`{"pid":611,"httpPort":%d,"lsVersion":"2.43.1","csrfToken":"cmd-tok"}`, port)
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_cmd.json"), []byte(hubJSON), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	refs := []SlashCommandRef{
		{Name: "goal", Type: SlashCommandTypeSystem},
		{Name: "swarm", Type: SlashCommandTypeSkill},
	}
	if _, err := client.DispatchTaskWithCommands(context.Background(), "file:///e:/GPT/demo", "Run all", "MODEL_PLACEHOLDER_M535", "MODEL_PLACEHOLDER_M669", refs); err != nil {
		t.Fatalf("DispatchTaskWithCommands orchestrator failed: %v", err)
	}

	assertPlanExecuteAgentSpec(t, startPayload, "StartCascade(cmd)")
	assertPlanExecuteAgentSpec(t, sendPayload, "SendUserCascadeMessage(cmd)")
	items := sendPayload["items"].([]any)
	if len(items) != 4 {
		t.Fatalf("expected 4 items (/goal, space, /swarm, prompt), got %d: %+v", len(items), items)
	}
	first := items[0].(map[string]any)["item"].(map[string]any)["slashCommand"].(map[string]any)["info"].(map[string]any)
	third := items[2].(map[string]any)["item"].(map[string]any)["slashCommand"].(map[string]any)["info"].(map[string]any)
	if first["name"] != "goal" || third["name"] != "swarm" {
		t.Fatalf("unexpected command order: first=%+v third=%+v", first, third)
	}
	cfg := sendPayload["cascadeConfig"].(map[string]any)
	if cfg["executorConfig"].(map[string]any)["useCoreDirect"] != true {
		t.Fatalf("expected useCoreDirect=true, got %+v", cfg["executorConfig"])
	}
	if annotPayload == nil || annotPayload["cascadeId"] != "cid-orch-cmd" || annotPayload["mergeAnnotations"] != true {
		t.Fatalf("expected UpdateConversationAnnotations merge call for cid-orch-cmd, got %+v", annotPayload)
	}
	annots, _ := annotPayload["annotations"].(map[string]any)
	if annots["planExecute"] != true {
		t.Fatalf("expected annotations.planExecute=true, got %+v", annotPayload)
	}
}
