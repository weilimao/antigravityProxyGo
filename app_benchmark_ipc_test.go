package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"antigravity-proxy/internal/benchmark"
	"antigravity-proxy/internal/db"
	"antigravity-proxy/internal/settings"
)

func TestApp_HandleBenchmarkIPC_SaveProbesOnlyAddedModels(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "app_bench_ipc_test.db")
	if err := db.InitDB(dbPath); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() {
		db.CloseDB()
	})

	settingsMgr := settings.NewManager()
	settingsMgr.Init(tmpDir)
	if err := settingsMgr.SetBenchmarkConfig(settings.BenchmarkConfig{
		Enabled:         true,
		Models:          []string{"old-1", "old-2"},
		IntervalMinutes: 10,
		Prompt:          "Hi",
		TimeoutMs:       30000,
	}); err != nil {
		t.Fatalf("seed SetBenchmarkConfig failed: %v", err)
	}

	_ = db.UpsertBenchmarkResult(&db.BenchmarkResult{
		Model:      "old-1",
		TTFTMs:     111,
		TotalMs:    222,
		Status:     "ok",
		StatusCode: 200,
		TestedAt:   "2026-12-25T09:00:00Z",
	})
	_ = db.UpsertBenchmarkResult(&db.BenchmarkResult{
		Model:      "old-2",
		TTFTMs:     333,
		TotalMs:    444,
		Status:     "error",
		StatusCode: 504,
		Error:      "HTTP 504: timeout",
		TestedAt:   "2026-12-25T09:00:00Z",
	})

	var mu sync.Mutex
	probedModels := make([]string, 0)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		probedModels = append(probedModels, body.Model)
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	})

	sched := benchmark.NewScheduler(settingsMgr, handler, nil, nil)
	sched.Start()
	t.Cleanup(sched.Stop)
	// 初始化已有周期时刻，验证后续新增保存不会清零它
	sched.TouchLastRunIfZero()
	initialLastRun := sched.LastRun()

	app := &App{
		settingsMgr:        settingsMgr,
		benchmarkScheduler: sched,
	}

	// 1. 新增 new-1 并保存
	rawResp, handled, err := app.handleBenchmarkIPC("benchmark:save", []interface{}{
		map[string]interface{}{
			"enabled":         true,
			"models":          []string{"old-1", "old-2", "new-1"},
			"intervalMinutes": 10,
			"prompt":          "Hi",
			"timeoutMs":       30000,
		},
	})
	if err != nil || !handled {
		t.Fatalf("benchmark:save failed: handled=%v err=%v", handled, err)
	}

	var resp struct {
		Success       bool                 `json:"success"`
		AddedModels   []string             `json:"addedModels"`
		PendingModels []string             `json:"pendingModels"`
		Results       []db.BenchmarkResult `json:"results"`
		LastRun       string               `json:"lastRun"`
		Running       bool                 `json:"running"`
	}
	if err := json.Unmarshal([]byte(rawResp), &resp); err != nil {
		t.Fatalf("unmarshal benchmark:save resp failed: %v", err)
	}
	if !resp.Success {
		t.Fatalf("expected success=true")
	}
	if !reflect.DeepEqual(resp.AddedModels, []string{"new-1"}) {
		t.Fatalf("expected addedModels=[new-1], got %v", resp.AddedModels)
	}
	if resp.Running {
		t.Fatalf("expected global running=false during incremental save")
	}
	if resp.LastRun != initialLastRun.Format(time.RFC3339) {
		t.Fatalf("expected lastRun preserved (%s), got %s", initialLastRun.Format(time.RFC3339), resp.LastRun)
	}

	// 等待 new-1 完成落库
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(sched.PendingModels()) == 0 {
			rows, _ := db.ListBenchmarkResults()
			if len(rows) == 3 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}

	mu.Lock()
	gotProbed := append([]string(nil), probedModels...)
	mu.Unlock()
	if !reflect.DeepEqual(gotProbed, []string{"new-1"}) {
		t.Fatalf("expected ONLY new-1 to be probed on save, got %v", gotProbed)
	}

	rows, _ := db.ListBenchmarkResults()
	byModel := make(map[string]db.BenchmarkResult, len(rows))
	for _, r := range rows {
		byModel[r.Model] = r
	}
	if byModel["old-1"].TTFTMs != 111 || byModel["old-2"].StatusCode != 504 {
		t.Fatalf("existing model results should remain untouched, got %+v", byModel)
	}
	if byModel["new-1"].Status != "ok" || byModel["new-1"].StatusCode != 200 {
		t.Fatalf("expected new-1 probed ok/200, got %+v", byModel["new-1"])
	}

	// 2. 删除 old-2 且不新增模型 -> 不发起任何探测并裁剪 old-2
	rawResp2, handled2, err2 := app.handleBenchmarkIPC("benchmark:save", []interface{}{
		map[string]interface{}{
			"enabled":         true,
			"models":          []string{"old-1", "new-1"},
			"intervalMinutes": 15,
			"prompt":          "Hi",
			"timeoutMs":       60000,
		},
	})
	if err2 != nil || !handled2 {
		t.Fatalf("second benchmark:save failed: handled=%v err=%v", handled2, err2)
	}
	var resp2 struct {
		Success     bool                 `json:"success"`
		AddedModels []string             `json:"addedModels"`
		Results     []db.BenchmarkResult `json:"results"`
	}
	_ = json.Unmarshal([]byte(rawResp2), &resp2)
	if !resp2.Success || len(resp2.AddedModels) != 0 {
		t.Fatalf("expected success=true and empty addedModels, got %+v", resp2)
	}
	if len(resp2.Results) != 2 {
		t.Fatalf("expected 2 results after pruning old-2, got %+v", resp2.Results)
	}

	time.Sleep(80 * time.Millisecond)
	mu.Lock()
	gotProbedAfter := append([]string(nil), probedModels...)
	mu.Unlock()
	if !reflect.DeepEqual(gotProbedAfter, []string{"new-1"}) {
		t.Fatalf("expected no additional probes when no models added, got %v", gotProbedAfter)
	}
}
