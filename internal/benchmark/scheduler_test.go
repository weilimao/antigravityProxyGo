package benchmark

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"antigravity-proxy/internal/db"
	"antigravity-proxy/internal/settings"
)

func setupIsolatedBenchmarkEnv(t *testing.T) *settings.Manager {
	t.Helper()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "benchmark_test.db")
	if err := db.InitDB(dbPath); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() {
		db.CloseDB()
	})

	mgr := settings.NewManager()
	mgr.Init(tmpDir)
	return mgr
}

func writeSSEOk(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func parseModelFromReq(r *http.Request) string {
	var body struct {
		Model string `json:"model"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	return body.Model
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", desc)
}

func TestDiffAddedModels(t *testing.T) {
	cases := []struct {
		name string
		old  []string
		next []string
		want []string
	}{
		{
			name: "首次配置全部为新增",
			old:  nil,
			next: []string{"m1", "m2"},
			want: []string{"m1", "m2"},
		},
		{
			name: "保留旧模型并追加新模型",
			old:  []string{"m1", "m2", "m3", "m4"},
			next: []string{"m1", "m2", "m3", "m4", "m5"},
			want: []string{"m5"},
		},
		{
			name: "仅删除旧模型无新增",
			old:  []string{"m1", "m2"},
			next: []string{"m1"},
			want: []string{},
		},
		{
			name: "仅调整顺序无新增",
			old:  []string{"m1", "m2"},
			next: []string{"m2", "m1"},
			want: []string{},
		},
		{
			name: "删除与新增同时发生",
			old:  []string{"m1", "m2"},
			next: []string{"m1", "m3", "m4"},
			want: []string{"m3", "m4"},
		},
		{
			name: "裁剪空白与去重",
			old:  []string{" m1 "},
			next: []string{"m1", " m2 ", "m2", "", "  "},
			want: []string{"m2"},
		},
		{
			name: "清空全部模型",
			old:  []string{"m1"},
			next: []string{},
			want: []string{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DiffAddedModels(tc.old, tc.next)
			if got == nil {
				t.Fatalf("expected non-nil slice, got nil")
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("DiffAddedModels(%v, %v) = %v, want %v", tc.old, tc.next, got, tc.want)
			}
		})
	}
}

func TestScheduler_TouchLastRunIfZero(t *testing.T) {
	s := NewScheduler(nil, nil, nil, nil)
	if !s.LastRun().IsZero() {
		t.Fatalf("expected zero lastRun initially")
	}

	s.TouchLastRunIfZero()
	first := s.LastRun()
	if first.IsZero() {
		t.Fatalf("expected non-zero lastRun after TouchLastRunIfZero")
	}

	past := time.Now().Add(-3 * time.Minute).Truncate(time.Second)
	s.runningMu.Lock()
	s.lastRun = past
	s.runningMu.Unlock()

	s.TouchLastRunIfZero()
	if !s.LastRun().Equal(past) {
		t.Fatalf("TouchLastRunIfZero overwrote existing lastRun: got %v, want %v", s.LastRun(), past)
	}

	s.ResetLastRun()
	if !s.LastRun().IsZero() {
		t.Fatalf("expected zero lastRun after ResetLastRun")
	}
	s.TouchLastRunIfZero()
	if s.LastRun().IsZero() {
		t.Fatalf("expected non-zero lastRun after re-touching zero value")
	}
}

func TestScheduler_RunModelsNow_DoesNotBlockOnSlowFullRun(t *testing.T) {
	mgr := setupIsolatedBenchmarkEnv(t)
	oldModels := []string{"slow-1", "slow-2", "slow-3", "slow-4"}
	if err := mgr.SetBenchmarkConfig(settings.BenchmarkConfig{
		Enabled:         true,
		Models:          oldModels,
		IntervalMinutes: 10,
		Prompt:          "Hi",
		TimeoutMs:       30000,
	}); err != nil {
		t.Fatalf("SetBenchmarkConfig failed: %v", err)
	}

	slowStarted := make(chan string, 8)
	releaseSlow := make(chan struct{})
	var fastCount atomic.Int32
	var slowCount atomic.Int32

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		model := parseModelFromReq(r)
		if model == "fast-new" {
			fastCount.Add(1)
			writeSSEOk(w)
			return
		}
		slowCount.Add(1)
		slowStarted <- model
		select {
		case <-releaseSlow:
			writeSSEOk(w)
		case <-r.Context().Done():
			w.WriteHeader(http.StatusGatewayTimeout)
		}
	})

	sched := NewScheduler(mgr, handler, nil, nil)
	sched.Start()
	t.Cleanup(func() {
		select {
		case <-releaseSlow:
		default:
			close(releaseSlow)
		}
		sched.Stop()
	})

	// 1. 先触发全量测速，让 4 个旧慢模型占满 runOnce 的全部 4 个并发槽
	sched.RunNow()
	for i := 0; i < 4; i++ {
		select {
		case <-slowStarted:
		case <-time.After(3 * time.Second):
			t.Fatalf("expected 4 slow probes to start, only got %d", i)
		}
	}

	// 2. 在旧全量测速仍卡住时新增第 5 个模型并仅增量探测它
	newModels := append(append([]string{}, oldModels...), "fast-new")
	if err := mgr.SetBenchmarkConfig(settings.BenchmarkConfig{
		Enabled:         true,
		Models:          newModels,
		IntervalMinutes: 10,
		Prompt:          "Hi",
		TimeoutMs:       30000,
	}); err != nil {
		t.Fatalf("SetBenchmarkConfig with fast-new failed: %v", err)
	}

	start := time.Now()
	sched.RunModelsNow([]string{"fast-new"})

	// 3. 断言 fast-new 在旧 4 槽全满且未释放的情况下迅速出结果，不被队头阻塞
	waitUntil(t, 2*time.Second, func() bool {
		rows, err := db.ListBenchmarkResults()
		if err != nil {
			return false
		}
		for _, r := range rows {
			if r.Model == "fast-new" && r.Status == "ok" && r.StatusCode == 200 {
				return true
			}
		}
		return false
	}, "fast-new probe completion")

	elapsed := time.Since(start)
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("expected fast-new to complete quickly without blocking on slow models, took %v", elapsed)
	}

	// 4. fast-new 完成后，4 个旧慢模型仍应保持在测状态，互不误清
	if !sched.IsRunning() {
		t.Fatalf("expected full runOnce to still be running while slow models are blocked")
	}
	pending := sched.PendingModels()
	if !reflect.DeepEqual(pending, oldModels) {
		t.Fatalf("expected slow models to remain pending after fast-new finished, got %v", pending)
	}
	if fastCount.Load() != 1 {
		t.Fatalf("expected fast-new to be probed exactly once, got %d", fastCount.Load())
	}

	// 5. 放行旧慢模型，等待整轮完成并验证最终 5 条结果完整且 pending 清空
	close(releaseSlow)
	waitUntil(t, 3*time.Second, func() bool {
		return !sched.IsRunning() && len(sched.PendingModels()) == 0
	}, "slow probes completion")

	if slowCount.Load() != 4 {
		t.Fatalf("expected each slow model probed once, total=%d", slowCount.Load())
	}
	rows, err := db.ListBenchmarkResults()
	if err != nil {
		t.Fatalf("ListBenchmarkResults failed: %v", err)
	}
	if len(rows) != 5 {
		t.Fatalf("expected 5 persisted results, got %d", len(rows))
	}
}

func TestScheduler_RunModelsNow_SkipsDeletedModelUpsert(t *testing.T) {
	mgr := setupIsolatedBenchmarkEnv(t)
	if err := mgr.SetBenchmarkConfig(settings.BenchmarkConfig{
		Enabled:         false,
		Models:          []string{"kept-model", "ephemeral-model"},
		IntervalMinutes: 10,
		Prompt:          "Hi",
		TimeoutMs:       30000,
	}); err != nil {
		t.Fatalf("SetBenchmarkConfig failed: %v", err)
	}

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var closeOnce sync.Once
	closeRelease := func() { closeOnce.Do(func() { close(release) }) }

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		model := parseModelFromReq(r)
		if model == "ephemeral-model" {
			started <- struct{}{}
			select {
			case <-release:
				writeSSEOk(w)
			case <-r.Context().Done():
				w.WriteHeader(http.StatusGatewayTimeout)
			}
			return
		}
		writeSSEOk(w)
	})

	sched := NewScheduler(mgr, handler, nil, nil)
	sched.Start()
	t.Cleanup(func() {
		closeRelease()
		sched.Stop()
	})

	sched.RunModelsNow([]string{"ephemeral-model"})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatalf("ephemeral-model probe did not start")
	}

	// 探测途中用户移除 ephemeral-model
	if err := mgr.SetBenchmarkConfig(settings.BenchmarkConfig{
		Enabled:         false,
		Models:          []string{"kept-model"},
		IntervalMinutes: 10,
		Prompt:          "Hi",
		TimeoutMs:       30000,
	}); err != nil {
		t.Fatalf("SetBenchmarkConfig remove failed: %v", err)
	}
	_ = db.PruneBenchmarkResults([]string{"kept-model"})

	closeRelease()
	waitUntil(t, 2*time.Second, func() bool {
		return len(sched.PendingModels()) == 0
	}, "ephemeral-model release")

	rows, err := db.ListBenchmarkResults()
	if err != nil {
		t.Fatalf("ListBenchmarkResults failed: %v", err)
	}
	for _, r := range rows {
		if r.Model == "ephemeral-model" {
			t.Fatalf("deleted model should not write zombie row to benchmark_results")
		}
	}
}

func TestScheduler_SavePreventsImmediateFullRetrigger(t *testing.T) {
	mgr := setupIsolatedBenchmarkEnv(t)
	if err := mgr.SetBenchmarkConfig(settings.BenchmarkConfig{
		Enabled:         true,
		Models:          []string{"old-1", "old-2"},
		IntervalMinutes: 10,
		Prompt:          "Hi",
		TimeoutMs:       30000,
	}); err != nil {
		t.Fatalf("SetBenchmarkConfig failed: %v", err)
	}

	var hits atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		writeSSEOk(w)
	})

	sched := NewScheduler(mgr, handler, nil, nil)
	sched.Start()
	t.Cleanup(sched.Stop)

	// 模拟配置保存时仅初始化零值 lastRun（不再调用 ResetLastRun）
	sched.TouchLastRunIfZero()
	sched.maybeRun()

	time.Sleep(100 * time.Millisecond)
	if hits.Load() != 0 {
		t.Fatalf("maybeRun should not trigger full re-probe immediately after TouchLastRunIfZero, got %d hits", hits.Load())
	}
}
