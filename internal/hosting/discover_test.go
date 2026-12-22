package hosting

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func serverPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server URL failed: %v", err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse server port failed: %v", err)
	}
	return port
}

func writeHubFile(t *testing.T, dir, fileName string, port int, pid int, version, token, subclient string, modTime time.Time) string {
	t.Helper()
	full := filepath.Join(dir, fileName)
	var content string
	if subclient != "" {
		content = fmt.Sprintf(`{"pid":%d,"httpPort":%d,"lsVersion":%q,"csrfToken":%q,"subclientType":%q}`, pid, port, version, token, subclient)
	} else {
		content = fmt.Sprintf(`{"pid":%d,"httpPort":%d,"lsVersion":%q,"csrfToken":%q}`, pid, port, version, token)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		t.Fatalf("write hub file %s failed: %v", fileName, err)
	}
	if err := os.Chtimes(full, modTime, modTime); err != nil {
		t.Fatalf("chtimes %s failed: %v", fileName, err)
	}
	return full
}

func newMockHubServer(t *testing.T, token string, onProbe func(r *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Codeium-Csrf-Token") != token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.URL.Path == lsServicePrefix+"GetWorkspaceInfos" {
			if onProbe != nil {
				onProbe(r)
			}
			_, _ = w.Write([]byte(`{"homeDirPath":"C:/test"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestDiscoverHub_PrefersNewestHubOverStaleEmptySubclient(t *testing.T) {
	var oldHits atomic.Int64
	var newHits atomic.Int64

	oldSrv := newMockHubServer(t, "old-tok", func(*http.Request) { oldHits.Add(1) })
	newSrv := newMockHubServer(t, "new-tok", func(*http.Request) { newHits.Add(1) })

	daemonDir := t.TempDir()
	base := time.Now().Add(-10 * time.Minute)
	// 旧版空 subclientType 存活实例 + 多个旧死端口
	writeHubFile(t, daemonDir, "hub_old_empty.json", serverPort(t, oldSrv), 101, "2.41.3", "old-tok", "", base)
	writeHubFile(t, daemonDir, "hub_dead_1.json", 1, 102, "2.40.0", "dead-1", "", base.Add(time.Minute))
	// 最新 v2.42.0 主进程带有 subclientType: "hub"
	newPort := serverPort(t, newSrv)
	writeHubFile(t, daemonDir, "hub_new_hub.json", newPort, 202, "2.42.0", "new-tok", "hub", base.Add(5*time.Minute))

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), newSrv.Client())
	inst, err := client.DiscoverHub(context.Background())
	if err != nil {
		t.Fatalf("DiscoverHub failed: %v", err)
	}
	if inst.HTTPPort != newPort || inst.SubclientType != "hub" {
		t.Fatalf("expected newest hub port %d (subclientType=hub), got %+v", newPort, inst)
	}
	if oldHits.Load() != 0 {
		t.Fatalf("expected older empty-subclient hub not to be probed, got %d hits", oldHits.Load())
	}
	if newHits.Load() != 1 {
		t.Fatalf("expected newest hub to be probed exactly once, got %d", newHits.Load())
	}
}

func TestDiscoverHub_UnknownSubclientDeprioritized(t *testing.T) {
	var mainHits atomic.Int64
	var workerHits atomic.Int64

	mainSrv := newMockHubServer(t, "main-tok", func(*http.Request) { mainHits.Add(1) })
	workerSrv := newMockHubServer(t, "worker-tok", func(*http.Request) { workerHits.Add(1) })

	daemonDir := t.TempDir()
	base := time.Now().Add(-5 * time.Minute)
	mainPort := serverPort(t, mainSrv)
	writeHubFile(t, daemonDir, "hub_main.json", mainPort, 10, "2.42.0", "main-tok", "hub", base)
	writeHubFile(t, daemonDir, "hub_worker.json", serverPort(t, workerSrv), 20, "2.42.0", "worker-tok", "worker", base.Add(2*time.Minute))

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), mainSrv.Client())
	inst, err := client.DiscoverHub(context.Background())
	if err != nil {
		t.Fatalf("DiscoverHub failed: %v", err)
	}
	if inst.HTTPPort != mainPort {
		t.Fatalf("expected desktop main hub port %d over worker subclient, got %+v", mainPort, inst)
	}
	if mainHits.Load() != 1 || workerHits.Load() != 0 {
		t.Fatalf("unexpected probe counts: main=%d worker=%d", mainHits.Load(), workerHits.Load())
	}
}

func TestDiscoverHub_CacheHitAndInvalidationOnRestart(t *testing.T) {
	var srv1Hits atomic.Int64
	var srv2Hits atomic.Int64

	srv1 := newMockHubServer(t, "tok-1", func(*http.Request) { srv1Hits.Add(1) })
	srv2 := newMockHubServer(t, "tok-2", func(*http.Request) { srv2Hits.Add(1) })

	daemonDir := t.TempDir()
	t1 := time.Now().Add(-2 * time.Minute)
	port1 := serverPort(t, srv1)
	port2 := serverPort(t, srv2)
	writeHubFile(t, daemonDir, "hub_1.json", port1, 1001, "2.42.0", "tok-1", "hub", t1)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv1.Client())
	ctx := context.Background()

	// 首次冷扫描
	inst, err := client.DiscoverHub(ctx)
	if err != nil || inst.HTTPPort != port1 {
		t.Fatalf("initial DiscoverHub failed: inst=%+v err=%v", inst, err)
	}
	if got := client.scanCount.Load(); got != 1 {
		t.Fatalf("expected scanCount=1 after first discovery, got %d", got)
	}

	// 连续调用应直接命中缓存，不重复扫盘
	for i := 0; i < 3; i++ {
		inst, err = client.DiscoverHub(ctx)
		if err != nil || inst.HTTPPort != port1 {
			t.Fatalf("cached DiscoverHub #%d failed: inst=%+v err=%v", i, inst, err)
		}
	}
	if got := client.scanCount.Load(); got != 1 {
		t.Fatalf("expected scanCount to stay 1 on cache hits, got %d", got)
	}
	if srv1Hits.Load() != 4 {
		t.Fatalf("expected 4 health probes on cached hub, got %d", srv1Hits.Load())
	}

	// 模拟客户端重启：旧端口关闭，写入新实例文件
	srv1.Close()
	writeHubFile(t, daemonDir, "hub_2.json", port2, 1002, "2.42.0", "tok-2", "hub", t1.Add(time.Minute))

	inst, err = client.DiscoverHub(ctx)
	if err != nil || inst.HTTPPort != port2 {
		t.Fatalf("expected automatic failover to port %d after restart, got inst=%+v err=%v", port2, inst, err)
	}
	if got := client.scanCount.Load(); got != 2 {
		t.Fatalf("expected scanCount=2 after cache invalidation, got %d", got)
	}
	if srv2Hits.Load() != 1 {
		t.Fatalf("expected srv2 to be probed once, got %d", srv2Hits.Load())
	}
}

func TestDiscoverHub_SingleflightDeduplication(t *testing.T) {
	var probeHits atomic.Int64
	srv := newMockHubServer(t, "sf-tok", func(*http.Request) {
		probeHits.Add(1)
		time.Sleep(150 * time.Millisecond)
	})

	daemonDir := t.TempDir()
	port := serverPort(t, srv)
	writeHubFile(t, daemonDir, "hub_sf.json", port, 3001, "2.42.0", "sf-tok", "hub", time.Now())

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), srv.Client())

	var wg sync.WaitGroup
	errs := make([]error, 4)
	ports := make([]int, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			timeout := 3 * time.Second
			if idx == 0 {
				// 第 0 路提前超时取消，验证不会误伤其余并发共享扫描
				timeout = 40 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			inst, err := client.DiscoverHub(ctx)
			errs[idx] = err
			if inst != nil {
				ports[idx] = inst.HTTPPort
			}
		}(i)
	}
	wg.Wait()

	if errs[0] == nil || !strings.Contains(errs[0].Error(), "超时") {
		t.Fatalf("expected canceled caller 0 to fail with timeout error, got %v", errs[0])
	}
	for i := 1; i < 4; i++ {
		if errs[i] != nil || ports[i] != port {
			t.Fatalf("expected caller %d to succeed with port %d, got port=%d err=%v", i, port, ports[i], errs[i])
		}
	}
	if got := client.scanCount.Load(); got != 1 {
		t.Fatalf("expected singleflight to coalesce 4 callers into 1 scan, got %d", got)
	}
	if got := probeHits.Load(); got != 1 {
		t.Fatalf("expected only 1 upstream probe during coalesced scan, got %d", got)
	}
}

func TestDiscoverHub_HangingLegacyPortDoesNotStarveHub(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	hangingHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})

	daemonDir := t.TempDir()
	base := time.Now()
	// 创建 4 个比真实 hub 更新的挂起端口（串行情况下 4*1.2s=4.8s 会超 4s）
	for i := 0; i < 4; i++ {
		hangSrv := httptest.NewServer(hangingHandler)
		t.Cleanup(hangSrv.Close)
		writeHubFile(t, daemonDir, fmt.Sprintf("hub_hang_%d.json", i), serverPort(t, hangSrv), 500+i, "2.41.3", "hang", "", base.Add(time.Duration(10-i)*time.Second))
	}

	validSrv := newMockHubServer(t, "ok-tok", nil)
	validPort := serverPort(t, validSrv)
	writeHubFile(t, daemonDir, "hub_valid.json", validPort, 600, "2.42.0", "ok-tok", "hub", base.Add(-10*time.Second))

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), validSrv.Client())
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	start := time.Now()
	inst, err := client.DiscoverHub(ctx)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("expected valid hub to be discovered despite hanging legacy ports, err=%v (elapsed=%v)", err, elapsed)
	}
	if inst.HTTPPort != validPort {
		t.Fatalf("expected port %d, got %+v", validPort, inst)
	}
	if elapsed >= 3500*time.Millisecond {
		t.Fatalf("expected bounded parallel fallback well under 4s, took %v", elapsed)
	}
}

func TestDiscoverHub_TimeoutReturnsExplicitError(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	hangSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(hangSrv.Close)

	daemonDir := t.TempDir()
	writeHubFile(t, daemonDir, "hub_hang.json", serverPort(t, hangSrv), 700, "2.42.0", "hang-tok", "hub", time.Now())

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), hangSrv.Client())
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	status := client.GetHubStatus(ctx)
	if status.Online {
		t.Fatalf("expected offline status on timeout, got %+v", status)
	}
	if !strings.Contains(status.Error, "超时") {
		t.Fatalf("expected explicit timeout message, got %q", status.Error)
	}
	if strings.Contains(status.Error, "请先打开 Antigravity 客户端") {
		t.Fatalf("timeout must not be disguised as client-not-started error, got %q", status.Error)
	}
}

func TestClassifyHubProcess(t *testing.T) {
	cases := []struct {
		name string
		info hubProcessInfo
		ok   bool
		want hubProcessTier
	}{
		{
			name: "desktop language_server under Antigravity.exe",
			info: hubProcessInfo{ExeName: "language_server.exe", ParentExeName: "Antigravity.exe"},
			ok:   true,
			want: hubTierDesktopLS,
		},
		{
			name: "desktop platform-suffixed language_server without parent",
			info: hubProcessInfo{ExeName: "language_server_windows_x64.exe", ParentExeName: ""},
			ok:   true,
			want: hubTierDesktopLS,
		},
		{
			name: "language_server spawned by Antigravity IDE",
			info: hubProcessInfo{ExeName: "language_server.exe", ParentExeName: "Antigravity IDE.exe"},
			ok:   true,
			want: hubTierIDEHub,
		},
		{
			name: "agy.exe spawned by Antigravity IDE",
			info: hubProcessInfo{ExeName: "agy.exe", ParentExeName: "Antigravity IDE.exe"},
			ok:   true,
			want: hubTierIDEHub,
		},
		{
			name: "standalone agy binary",
			info: hubProcessInfo{ExeName: "agy", ParentExeName: "bash"},
			ok:   true,
			want: hubTierIDEHub,
		},
		{
			name: "unrelated reused pid process",
			info: hubProcessInfo{ExeName: "chrome.exe", ParentExeName: "explorer.exe"},
			ok:   true,
			want: hubTierUnknown,
		},
		{
			name: "missing process info",
			info: hubProcessInfo{},
			ok:   false,
			want: hubTierUnknown,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyHubProcess(tc.info, tc.ok); got != tc.want {
				t.Fatalf("classifyHubProcess(%+v, %v) = %d, want %d", tc.info, tc.ok, got, tc.want)
			}
		})
	}
}

func TestDiscoverHub_PrefersDesktopLSOverNewerIDEHub(t *testing.T) {
	var desktopHits atomic.Int64
	var ideHits atomic.Int64

	desktopSrv := newMockHubServer(t, "desktop-tok", func(*http.Request) { desktopHits.Add(1) })
	ideSrv := newMockHubServer(t, "ide-tok", func(*http.Request) { ideHits.Add(1) })

	daemonDir := t.TempDir()
	base := time.Now().Add(-20 * time.Minute)
	desktopPort := serverPort(t, desktopSrv)
	idePort := serverPort(t, ideSrv)
	// 复现真实场景：桌面端 language_server.exe (10:12) 早于 IDE 拉起的 agy.exe (10:26)，且两者 subclientType 均为 "hub"
	writeHubFile(t, daemonDir, "hub_desktop.json", desktopPort, 12448, "2.42.0", "desktop-tok", "hub", base)
	writeHubFile(t, daemonDir, "hub_ide.json", idePort, 46788, "2.42.0", "ide-tok", "hub", base.Add(13*time.Minute))

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), desktopSrv.Client())
	client.lookupProcesses = func() map[int]hubProcessInfo {
		return map[int]hubProcessInfo{
			12448: {ExeName: "language_server.exe", ParentExeName: "Antigravity.exe"},
			46788: {ExeName: "agy.exe", ParentExeName: "Antigravity IDE.exe"},
		}
	}

	inst, err := client.DiscoverHub(context.Background())
	if err != nil {
		t.Fatalf("DiscoverHub failed: %v", err)
	}
	if inst.HTTPPort != desktopPort || inst.PID != 12448 {
		t.Fatalf("expected desktop language_server port %d (pid 12448), got %+v", desktopPort, inst)
	}
	if desktopHits.Load() != 1 || ideHits.Load() != 0 {
		t.Fatalf("expected only desktop LS probed, got desktop=%d ide=%d", desktopHits.Load(), ideHits.Load())
	}
}

func TestDiscoverHub_PrefersDesktopLSOverIDELanguageServer(t *testing.T) {
	var desktopHits atomic.Int64
	var ideHits atomic.Int64

	desktopSrv := newMockHubServer(t, "desktop-ls-tok", func(*http.Request) { desktopHits.Add(1) })
	ideSrv := newMockHubServer(t, "ide-ls-tok", func(*http.Request) { ideHits.Add(1) })

	daemonDir := t.TempDir()
	base := time.Now().Add(-10 * time.Minute)
	desktopPort := serverPort(t, desktopSrv)
	writeHubFile(t, daemonDir, "hub_desktop_ls.json", desktopPort, 100, "2.42.0", "desktop-ls-tok", "hub", base)
	writeHubFile(t, daemonDir, "hub_ide_ls.json", serverPort(t, ideSrv), 200, "2.42.0", "ide-ls-tok", "hub", base.Add(5*time.Minute))

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), desktopSrv.Client())
	client.lookupProcesses = func() map[int]hubProcessInfo {
		return map[int]hubProcessInfo{
			100: {ExeName: "language_server.exe", ParentExeName: "Antigravity.exe"},
			200: {ExeName: "language_server.exe", ParentExeName: "Antigravity IDE.exe"},
		}
	}

	inst, err := client.DiscoverHub(context.Background())
	if err != nil {
		t.Fatalf("DiscoverHub failed: %v", err)
	}
	if inst.HTTPPort != desktopPort {
		t.Fatalf("expected desktop Antigravity.exe child port %d, got %+v", desktopPort, inst)
	}
	if desktopHits.Load() != 1 || ideHits.Load() != 0 {
		t.Fatalf("unexpected probe counts: desktop=%d ide=%d", desktopHits.Load(), ideHits.Load())
	}
}

func TestDiscoverHub_FallsBackToIDEHubWhenDesktopLSOffline(t *testing.T) {
	var ideHits atomic.Int64
	ideSrv := newMockHubServer(t, "ide-only-tok", func(*http.Request) { ideHits.Add(1) })

	daemonDir := t.TempDir()
	base := time.Now().Add(-10 * time.Minute)
	idePort := serverPort(t, ideSrv)
	// 陈旧离线 PID（未在进程快照中）比在线 agy.exe 更新，验证活体 IDE hub 仍可第一时间被选中，不被死文件阻塞
	writeHubFile(t, daemonDir, "hub_stale_newer.json", 1, 99991, "2.42.0", "dead-tok", "hub", base.Add(8*time.Minute))
	writeHubFile(t, daemonDir, "hub_ide_live.json", idePort, 46788, "2.42.0", "ide-only-tok", "hub", base)

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), ideSrv.Client())
	client.lookupProcesses = func() map[int]hubProcessInfo {
		return map[int]hubProcessInfo{
			46788: {ExeName: "agy.exe", ParentExeName: "Antigravity IDE.exe"},
		}
	}

	inst, err := client.DiscoverHub(context.Background())
	if err != nil {
		t.Fatalf("DiscoverHub failed: %v", err)
	}
	if inst.HTTPPort != idePort || ideHits.Load() != 1 {
		t.Fatalf("expected live IDE hub fallback port %d probed once, got inst=%+v hits=%d", idePort, inst, ideHits.Load())
	}
}

func TestDiscoverHub_SnapshotUnavailableFallsBackToModTime(t *testing.T) {
	var olderHits atomic.Int64
	var newerHits atomic.Int64

	olderSrv := newMockHubServer(t, "older-tok", func(*http.Request) { olderHits.Add(1) })
	newerSrv := newMockHubServer(t, "newer-tok", func(*http.Request) { newerHits.Add(1) })

	daemonDir := t.TempDir()
	base := time.Now().Add(-10 * time.Minute)
	newerPort := serverPort(t, newerSrv)
	writeHubFile(t, daemonDir, "hub_older.json", serverPort(t, olderSrv), 11, "2.42.0", "older-tok", "hub", base)
	writeHubFile(t, daemonDir, "hub_newer.json", newerPort, 22, "2.42.0", "newer-tok", "hub", base.Add(5*time.Minute))

	client := NewHubClientWithDirs(daemonDir, t.TempDir(), newerSrv.Client())
	client.lookupProcesses = func() map[int]hubProcessInfo { return nil }

	inst, err := client.DiscoverHub(context.Background())
	if err != nil {
		t.Fatalf("DiscoverHub failed: %v", err)
	}
	if inst.HTTPPort != newerPort || newerHits.Load() != 1 || olderHits.Load() != 0 {
		t.Fatalf("expected modTime fallback to select newer port %d, got inst=%+v olderHits=%d newerHits=%d", newerPort, inst, olderHits.Load(), newerHits.Load())
	}
}
