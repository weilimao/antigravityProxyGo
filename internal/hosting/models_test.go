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

func newMockModelCatalogServer(t *testing.T, userStatusJSON string, availableModelsJSON string, failAvailable bool) (*httptest.Server, *HubClient) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Codeium-Csrf-Token") != "catalog-token" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{"homeDirPath":"C:/test"}`))
		case lsServicePrefix + "GetUserStatus":
			_, _ = w.Write([]byte(userStatusJSON))
		case lsServicePrefix + "GetAvailableModels":
			if failAvailable {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(availableModelsJSON))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())

	daemonDir := t.TempDir()
	hubJSON := fmt.Sprintf(`{"pid":500,"httpPort":%d,"lsVersion":"2.43.1","csrfToken":"catalog-token"}`, port)
	if err := os.WriteFile(filepath.Join(daemonDir, "hub_catalog.json"), []byte(hubJSON), 0644); err != nil {
		t.Fatalf("write hub file: %v", err)
	}
	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	return srv, client
}

func TestHubClient_ModelCatalogGroupingAndDynamicExecutor(t *testing.T) {
	userStatusJSON := `{
		"userStatus": {
			"cascadeModelConfigData": {
				"defaultOverrideModelConfig": {"modelOrAlias": {"model": "MODEL_PLACEHOLDER_M532"}},
				"clientModelSorts": [{
					"name": "Recommended",
					"groups": [{
						"modelLabels": [
							"Gemini Neon (High)",
							"Gemini Neon (Medium)",
							"Gemini Neon (Low)",
							"Gemini Neon (XHigh)",
							"Orchestrator (Neon)",
							"Claude Opus 5.5 (Low)",
							"Claude Opus 5.5 (Medium)",
							"Claude Opus 5.5 (High)",
							"Legacy Solo"
						]
					}]
				}],
				"clientModelConfigs": [
					{"label": "Claude Opus 5.5 (High)", "modelId": "claude-opus-5-5-high", "modelOrAlias": {"model": "MODEL_PLACEHOLDER_M402"}},
					{"label": "Gemini Neon (Low)", "modelId": "gemini-4-neon-low", "modelOrAlias": {"model": "MODEL_PLACEHOLDER_M534"}, "tagTitle": "New"},
					{"label": "Gemini Neon (High)", "modelId": "gemini-4-neon-high", "modelOrAlias": {"model": "MODEL_PLACEHOLDER_M532"}, "tagTitle": "New"},
					{"label": "Gemini Neon (Medium)", "modelId": "gemini-4-neon-medium", "modelOrAlias": {"model": "MODEL_PLACEHOLDER_M533"}, "tagTitle": "New"},
					{"label": "Gemini Neon (XHigh)", "modelId": "gemini-4-neon-xhigh", "modelOrAlias": {"model": "MODEL_PLACEHOLDER_M535"}, "tagTitle": "New"},
					{"label": "Orchestrator (Neon)", "modelId": "gemini-pro-orchestrator-neon", "modelOrAlias": {"model": "MODEL_PLACEHOLDER_M537"}, "tagTitle": "New"},
					{"label": "Claude Opus 5.5 (Low)", "modelId": "claude-opus-5-5-low", "modelOrAlias": {"model": "MODEL_PLACEHOLDER_M400"}},
					{"label": "Claude Opus 5.5 (Medium)", "modelId": "claude-opus-5-5-medium", "modelOrAlias": {"model": "MODEL_PLACEHOLDER_M401"}},
					{"label": "Legacy Solo", "modelId": "legacy-solo", "modelOrAlias": {"model": "MODEL_LEGACY_1"}}
				],
				"groupedModels": {
					"claude-opus-5-5": {
						"displayName": "Claude Opus 5.5",
						"supportedThinkingLevels": [
							{"thinkingSuffix": "low", "thinkingDisplayName": "Low"},
							{"thinkingSuffix": "medium", "thinkingDisplayName": "Medium"},
							{"thinkingSuffix": "high", "thinkingDisplayName": "High"}
						]
					},
					"gemini-4-neon": {
						"displayName": "Gemini Neon",
						"supportedThinkingLevels": [
							{"thinkingSuffix": "low", "thinkingDisplayName": "Low"},
							{"thinkingSuffix": "medium", "thinkingDisplayName": "Medium"},
							{"thinkingSuffix": "high", "thinkingDisplayName": "High"},
							{"thinkingSuffix": "xhigh", "thinkingDisplayName": "Extra High"}
						]
					}
				}
			}
		}
	}`
	availJSON := `{
		"response": {
			"models": {
				"gemini-flash-worker-agy": {
					"displayName": "Gemini Helium (Orchestrator)",
					"model": "MODEL_PLACEHOLDER_M669",
					"thinkingLevel": 100
				},
				"gemini-pro-orchestrator-neon": {
					"displayName": "Orchestrator (Neon)",
					"model": "MODEL_PLACEHOLDER_M537",
					"thinkingLevel": 100,
					"modelExperiments": {
						"experiments": {
							"plan-execute-config": {
								"stringValue": "{\"executionModel\": \"MODEL_PLACEHOLDER_M669\"}"
							}
						}
					}
				},
				"gemini-4-neon-high": {
					"displayName": "Gemini Neon (High)",
					"model": "MODEL_PLACEHOLDER_M532",
					"thinkingLevel": 3
				}
			}
		}
	}`

	_, client := newMockModelCatalogServer(t, userStatusJSON, availJSON, false)
	catalog, err := client.GetModelCatalog(context.Background())
	if err != nil {
		t.Fatalf("GetModelCatalog failed: %v", err)
	}
	if catalog.DefaultModelID != "MODEL_PLACEHOLDER_M532" {
		t.Fatalf("unexpected defaultModelId: %s", catalog.DefaultModelID)
	}
	if len(catalog.Groups) != 2 || catalog.Groups[0].GroupKey != "gemini-4-neon" || catalog.Groups[1].GroupKey != "claude-opus-5-5" {
		t.Fatalf("expected groups ordered [gemini-4-neon, claude-opus-5-5], got %+v", catalog.Groups)
	}
	if catalog.Groups[0].DefaultVariantID != "MODEL_PLACEHOLDER_M533" {
		t.Fatalf("expected medium variant default M533, got %s", catalog.Groups[0].DefaultVariantID)
	}
	if len(catalog.Groups[0].Variants) != 4 || catalog.Groups[0].Variants[3].ThinkingDisplayName != "Extra High" {
		t.Fatalf("expected 4 variants ending with Extra High, got %+v", catalog.Groups[0].Variants)
	}
	if catalog.Groups[0].Variants[2].ThinkingLevel != 3 {
		t.Fatalf("expected neon-high thinkingLevel=3, got %d", catalog.Groups[0].Variants[2].ThinkingLevel)
	}
	if len(catalog.Ungrouped) != 1 || catalog.Ungrouped[0].ModelID != "MODEL_LEGACY_1" {
		t.Fatalf("expected Legacy Solo ungrouped, got %+v", catalog.Ungrouped)
	}
	if catalog.Orchestrator.ExecutorModelID != "MODEL_PLACEHOLDER_M669" || catalog.Orchestrator.ExecutorLabel != "Gemini Helium (Orchestrator)" {
		t.Fatalf("unexpected orchestrator executor: %+v", catalog.Orchestrator)
	}
	if catalog.Orchestrator.Source != "presets+groups" || len(catalog.Orchestrator.Presets) != 1 || len(catalog.Orchestrator.Planners) != 2 {
		t.Fatalf("unexpected orchestrator catalog: %+v", catalog.Orchestrator)
	}
	// ListModels keeps flat backward compatibility in recommended order
	flat, err := client.ListModels(context.Background())
	if err != nil || len(flat) != 9 || flat[0].ModelID != "MODEL_PLACEHOLDER_M532" {
		t.Fatalf("unexpected flat ListModels: len=%d err=%v first=%+v", len(flat), err, flat[0])
	}
}

func TestHubClient_ModelCatalogRolesAndFallback(t *testing.T) {
	userStatusWithRoles := `{
		"userStatus": {
			"cascadeModelConfigData": {
				"clientModelConfigs": [
					{"label": "Gemini Neon (Medium)", "modelId": "gemini-4-neon-medium", "modelOrAlias": {"model": "MODEL_M1"}},
					{"label": "Claude Opus 5.5 (High)", "modelId": "claude-opus-5-5-high", "modelOrAlias": {"model": "MODEL_M2"}},
					{"label": "Orchestrator (Neon)", "modelId": "gemini-pro-orchestrator-neon", "modelOrAlias": {"model": "MODEL_O1"}}
				],
				"groupedModels": {
					"gemini-4-neon": {"displayName": "Gemini Neon", "supportedThinkingLevels": [{"thinkingSuffix": "medium", "thinkingDisplayName": "Medium"}]},
					"claude-opus-5-5": {"displayName": "Claude Opus 5.5", "supportedThinkingLevels": [{"thinkingSuffix": "high", "thinkingDisplayName": "High"}]}
				},
				"orchestratorModelRoles": {
					"orchestrators": ["claude-opus-5-5"],
					"executors": ["gemini-4-neon-medium"]
				}
			}
		}
	}`
	_, clientRoles := newMockModelCatalogServer(t, userStatusWithRoles, `{}`, true)
	catRoles, err := clientRoles.GetModelCatalog(context.Background())
	if err != nil {
		t.Fatalf("GetModelCatalog with roles failed: %v", err)
	}
	if catRoles.Orchestrator.Source != "roles" || len(catRoles.Orchestrator.Planners) != 1 || catRoles.Orchestrator.Planners[0].GroupKey != "claude-opus-5-5" {
		t.Fatalf("expected roles-driven planners [claude-opus-5-5], got %+v", catRoles.Orchestrator)
	}
	if catRoles.Orchestrator.ExecutorModelID != "MODEL_M1" {
		t.Fatalf("expected executor resolved from roles MODEL_M1, got %q", catRoles.Orchestrator.ExecutorModelID)
	}

	// Without roles and GetAvailableModels down -> gracefully falls back to presets only
	userStatusNoRoles := `{
		"userStatus": {
			"cascadeModelConfigData": {
				"clientModelConfigs": [
					{"label": "Gemini Neon (Medium)", "modelId": "gemini-4-neon-medium", "modelOrAlias": {"model": "MODEL_M1"}},
					{"label": "Orchestrator (Neon)", "modelId": "gemini-pro-orchestrator-neon", "modelOrAlias": {"model": "MODEL_O1"}}
				],
				"groupedModels": {
					"gemini-4-neon": {"displayName": "Gemini Neon", "supportedThinkingLevels": [{"thinkingSuffix": "medium", "thinkingDisplayName": "Medium"}]}
				}
			}
		}
	}`
	_, clientFallback := newMockModelCatalogServer(t, userStatusNoRoles, `{}`, true)
	catFallback, err := clientFallback.GetModelCatalog(context.Background())
	if err != nil {
		t.Fatalf("GetModelCatalog fallback failed: %v", err)
	}
	if catFallback.Orchestrator.Source != "presets" || len(catFallback.Orchestrator.Planners) != 0 || len(catFallback.Orchestrator.Presets) != 1 {
		t.Fatalf("expected presets fallback when GetAvailableModels fails, got %+v", catFallback.Orchestrator)
	}
}

func TestHubClient_DispatchWithExecutor(t *testing.T) {
	var startPayloads []map[string]any
	var sendPayloads []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case lsServicePrefix + "GetWorkspaceInfos":
			_, _ = w.Write([]byte(`{"homeDirPath":"C:/test"}`))
		case lsServicePrefix + "GetSlashCommands":
			_, _ = w.Write([]byte(`{"commands":[]}`))
		case lsServicePrefix + "StartCascade":
			var p map[string]any
			_ = json.NewDecoder(r.Body).Decode(&p)
			startPayloads = append(startPayloads, p)
			_, _ = w.Write([]byte(fmt.Sprintf(`{"cascadeId":"cascade-exec-%d"}`, len(startPayloads))))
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
	hubJSON := fmt.Sprintf(`{"pid":601,"httpPort":%d,"lsVersion":"2.43.1","csrfToken":"exec-tok"}`, port)
	_ = os.WriteFile(filepath.Join(daemonDir, "hub_exec.json"), []byte(hubJSON), 0644)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())
	ctx := context.Background()

	// 1. Custom Orchestrator combo attaches plannerConfig.planExecuteConfig.executionModel
	if _, err := client.DispatchGoalTaskWithExecutor(ctx, "file:///e:/GPT/demo", "Refactor", "MODEL_PLACEHOLDER_M402", "MODEL_PLACEHOLDER_M669", false); err != nil {
		t.Fatalf("DispatchGoalTaskWithExecutor custom failed: %v", err)
	}
	if startPayloads[0]["requestedModel"] != "MODEL_PLACEHOLDER_M402" {
		t.Fatalf("expected StartCascade requestedModel=M402, got %+v", startPayloads[0])
	}
	planner0 := sendPayloads[0]["cascadeConfig"].(map[string]any)["plannerConfig"].(map[string]any)
	planExec0, ok := planner0["planExecuteConfig"].(map[string]any)
	if !ok || planExec0["executionModel"] != "MODEL_PLACEHOLDER_M669" {
		t.Fatalf("expected planExecuteConfig.executionModel=M669, got %+v", planner0["planExecuteConfig"])
	}

	// 2. Empty executor (preset or standard model) omits planExecuteConfig completely
	if _, err := client.DispatchGoalTaskWithExecutor(ctx, "file:///e:/GPT/demo", "Normal", "MODEL_PLACEHOLDER_M537", "", false); err != nil {
		t.Fatalf("DispatchGoalTaskWithExecutor preset failed: %v", err)
	}
	planner1 := sendPayloads[1]["cascadeConfig"].(map[string]any)["plannerConfig"].(map[string]any)
	if _, hasPlanExec := planner1["planExecuteConfig"]; hasPlanExec {
		t.Fatalf("expected planExecuteConfig omitted when executionModelID is empty, got %+v", planner1["planExecuteConfig"])
	}
}
