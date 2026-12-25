package relay

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"antigravity-proxy/internal/db"
	"antigravity-proxy/internal/settings"
)

type mockBenchmarkScheduler struct {
	mu                     sync.Mutex
	runNowCalled           atomic.Int32
	runModelNowCalled      atomic.Int32
	runModelsNowCalled     atomic.Int32
	resetLastRunCalled     atomic.Int32
	touchLastRunZeroCalled atomic.Int32
	emitResultsCalled      atomic.Int32
	lastModelTested        string
	lastModelsBatch        []string
	pendingModels          []string
	lastRun                time.Time
	running                bool
}

func (m *mockBenchmarkScheduler) RunNow() {
	m.runNowCalled.Add(1)
}

func (m *mockBenchmarkScheduler) RunModelNow(model string) {
	m.runModelNowCalled.Add(1)
	m.mu.Lock()
	m.lastModelTested = model
	m.mu.Unlock()
}

func (m *mockBenchmarkScheduler) RunModelsNow(models []string) {
	m.runModelsNowCalled.Add(1)
	m.mu.Lock()
	m.lastModelsBatch = append([]string(nil), models...)
	m.pendingModels = append([]string(nil), models...)
	m.mu.Unlock()
}

func (m *mockBenchmarkScheduler) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

func (m *mockBenchmarkScheduler) LastRun() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastRun
}

func (m *mockBenchmarkScheduler) PendingModels() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.pendingModels...)
}

func (m *mockBenchmarkScheduler) ResetLastRun() {
	m.resetLastRunCalled.Add(1)
	m.mu.Lock()
	m.lastRun = time.Time{}
	m.mu.Unlock()
}

func (m *mockBenchmarkScheduler) TouchLastRunIfZero() {
	m.touchLastRunZeroCalled.Add(1)
	m.mu.Lock()
	if m.lastRun.IsZero() {
		m.lastRun = time.Now()
	}
	m.mu.Unlock()
}

func (m *mockBenchmarkScheduler) EmitResults() {
	m.emitResultsCalled.Add(1)
}

func TestAPIHandler_AdminBenchmarkRun(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "benchmark_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(tempDir)
	})

	userMgr := NewUserManager()
	userMgr.Init(tempDir)
	_, _ = userMgr.EnsureAdminUser("admin", "Admin@18444#2026", "超级管理员")
	authMgr := NewAuthManager(userMgr)
	adminSession, err := authMgr.Login("admin", "Admin@18444#2026")
	if err != nil {
		t.Fatalf("admin login failed: %v", err)
	}

	settingsMgr := settings.NewManager()
	settingsMgr.Init(tempDir)

	handler := NewAPIHandler(authMgr, nil, nil, func(string) {}, "", settingsMgr, nil)

	// Case 1: 未注入 benchmarkScheduler 时请求 /api/admin/benchmark/run -> 500
	req1 := httptest.NewRequest(http.MethodPost, "/api/admin/benchmark/run", nil)
	req1.Header.Set("Authorization", "Bearer "+adminSession.Token)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)

	if rec1.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 when scheduler is nil, got: %d", rec1.Code)
	}
	var errResp map[string]interface{}
	_ = json.Unmarshal(rec1.Body.Bytes(), &errResp)
	if errResp["error"] != "benchmark scheduler not running" {
		t.Fatalf("expected 'benchmark scheduler not running', got: %v", errResp["error"])
	}

	// Case 2: 注入 mock scheduler 后请求 /api/admin/benchmark/run -> 200 & success: true
	mockSched := &mockBenchmarkScheduler{}
	handler.SetBenchmarkScheduler(mockSched)

	req2 := httptest.NewRequest(http.MethodPost, "/api/admin/benchmark/run", nil)
	req2.Header.Set("Authorization", "Bearer "+adminSession.Token)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusOK {
		t.Fatalf("expected 200 after scheduler injected, got: %d", rec2.Code)
	}
	var okResp map[string]interface{}
	_ = json.Unmarshal(rec2.Body.Bytes(), &okResp)
	if okResp["success"] != true {
		t.Fatalf("expected success=true, got: %v", okResp)
	}

	// Case 3: 请求单个模型测速 /api/admin/benchmark/run-model
	reqBody, _ := json.Marshal(map[string]string{"model": "test/model-1"})
	req3 := httptest.NewRequest(http.MethodPost, "/api/admin/benchmark/run-model", bytes.NewReader(reqBody))
	req3.Header.Set("Authorization", "Bearer "+adminSession.Token)
	rec3 := httptest.NewRecorder()
	handler.ServeHTTP(rec3, req3)

	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 on run-model, got: %d", rec3.Code)
	}
}

func TestAPIHandler_AdminBenchmarkSetConfig_IncrementalOnly(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "relay_bench_test.db")
	if err := db.InitDB(dbPath); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() {
		db.CloseDB()
	})

	userMgr := NewUserManager()
	userMgr.Init(tempDir)
	_, _ = userMgr.EnsureAdminUser("admin", "Admin@18444#2026", "超级管理员")
	authMgr := NewAuthManager(userMgr)
	adminSession, err := authMgr.Login("admin", "Admin@18444#2026")
	if err != nil {
		t.Fatalf("admin login failed: %v", err)
	}

	settingsMgr := settings.NewManager()
	settingsMgr.Init(tempDir)

	handler := NewAPIHandler(authMgr, nil, nil, func(string) {}, "", settingsMgr, nil)
	mockSched := &mockBenchmarkScheduler{}
	handler.SetBenchmarkScheduler(mockSched)

	postConfig := func(cfg settings.BenchmarkConfig) map[string]interface{} {
		body, _ := json.Marshal(cfg)
		req := httptest.NewRequest(http.MethodPost, "/api/admin/benchmark/config", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+adminSession.Token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var out map[string]interface{}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal response failed: %v", err)
		}
		return out
	}

	// 1. 首次配置 2 个模型 -> 仅通过 RunModelsNow 探测 [m1, m2]，绝不调用全量 RunNow / ResetLastRun
	resp1 := postConfig(settings.BenchmarkConfig{
		Enabled:         true,
		Models:          []string{"m1", "m2"},
		IntervalMinutes: 10,
		Prompt:          "Hi",
		TimeoutMs:       30000,
	})
	if mockSched.runNowCalled.Load() != 0 {
		t.Fatalf("expected RunNow not called on save, got %d", mockSched.runNowCalled.Load())
	}
	if mockSched.resetLastRunCalled.Load() != 0 {
		t.Fatalf("expected ResetLastRun not called on non-empty save, got %d", mockSched.resetLastRunCalled.Load())
	}
	if mockSched.runModelsNowCalled.Load() != 1 || !reflect.DeepEqual(mockSched.lastModelsBatch, []string{"m1", "m2"}) {
		t.Fatalf("expected RunModelsNow([m1, m2]), called=%d batch=%v", mockSched.runModelsNowCalled.Load(), mockSched.lastModelsBatch)
	}
	if gotAdded, ok := resp1["addedModels"].([]interface{}); !ok || len(gotAdded) != 2 {
		t.Fatalf("expected 2 addedModels in response, got %v", resp1["addedModels"])
	}

	// 写入已有结果，验证后续保存时不被覆盖
	_ = db.UpsertBenchmarkResult(&db.BenchmarkResult{Model: "m1", TTFTMs: 120, TotalMs: 300, Status: "ok", StatusCode: 200})
	_ = db.UpsertBenchmarkResult(&db.BenchmarkResult{Model: "m2", TTFTMs: 250, TotalMs: 400, Status: "ok", StatusCode: 200})

	// 2. 追加第 3 个模型 m3 -> 仅探测 [m3]
	resp2 := postConfig(settings.BenchmarkConfig{
		Enabled:         true,
		Models:          []string{"m1", "m2", "m3"},
		IntervalMinutes: 10,
		Prompt:          "Hi",
		TimeoutMs:       30000,
	})
	if mockSched.runModelsNowCalled.Load() != 2 || !reflect.DeepEqual(mockSched.lastModelsBatch, []string{"m3"}) {
		t.Fatalf("expected incremental RunModelsNow([m3]), called=%d batch=%v", mockSched.runModelsNowCalled.Load(), mockSched.lastModelsBatch)
	}
	if gotAdded, ok := resp2["addedModels"].([]interface{}); !ok || len(gotAdded) != 1 || gotAdded[0] != "m3" {
		t.Fatalf("expected addedModels=[m3], got %v", resp2["addedModels"])
	}

	// 3. 仅删除 m2 并修改超时（无新增模型） -> 不触发任何探测，仅裁剪结果并 EmitResults
	emitBefore := mockSched.emitResultsCalled.Load()
	resp3 := postConfig(settings.BenchmarkConfig{
		Enabled:         true,
		Models:          []string{"m1", "m3"},
		IntervalMinutes: 15,
		Prompt:          "Hi",
		TimeoutMs:       60000,
	})
	if mockSched.runModelsNowCalled.Load() != 2 {
		t.Fatalf("expected no new probe when no models added, called=%d", mockSched.runModelsNowCalled.Load())
	}
	if mockSched.emitResultsCalled.Load() <= emitBefore {
		t.Fatalf("expected EmitResults called when config modified without added models")
	}
	if gotAdded, ok := resp3["addedModels"].([]interface{}); !ok || len(gotAdded) != 0 {
		t.Fatalf("expected empty addedModels, got %v", resp3["addedModels"])
	}
	rows, _ := db.ListBenchmarkResults()
	if len(rows) != 1 || rows[0].Model != "m1" {
		t.Fatalf("expected m2 pruned and m1 preserved, got %+v", rows)
	}

	// 4. 清空全部模型 -> 清空 DB 并 ResetLastRun
	_ = postConfig(settings.BenchmarkConfig{
		Enabled:         true,
		Models:          []string{},
		IntervalMinutes: 15,
		Prompt:          "Hi",
		TimeoutMs:       60000,
	})
	if mockSched.resetLastRunCalled.Load() != 1 {
		t.Fatalf("expected ResetLastRun called once on clear, got %d", mockSched.resetLastRunCalled.Load())
	}
	rows, _ = db.ListBenchmarkResults()
	if len(rows) != 0 {
		t.Fatalf("expected empty results after clearing all models, got %d", len(rows))
	}
}
