package patch

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type mockDesktopController struct {
	asarPath     string
	detectErr    error
	running      bool
	killErr      error
	launchErr    error
	killCalls    int
	launchCalls  int
	launchedAsar string
	events       []string
	stopAfter    int // 模拟调用 IsAppRunning 多少次后进程退出
	checkCount   int
}

func (m *mockDesktopController) DetectAsarPath(customPath string) (string, error) {
	if m.detectErr != nil {
		return "", m.detectErr
	}
	return m.asarPath, nil
}

func (m *mockDesktopController) IsAppRunning() bool {
	m.checkCount++
	if m.stopAfter > 0 && m.killCalls > 0 && m.checkCount >= m.stopAfter {
		m.running = false
	}
	return m.running
}

func (m *mockDesktopController) KillApp() error {
	m.killCalls++
	m.events = append(m.events, "kill")
	if m.killErr != nil {
		return m.killErr
	}
	if m.stopAfter == 0 {
		m.running = false
	}
	return nil
}

func (m *mockDesktopController) LaunchApp(asarPath string) error {
	m.launchCalls++
	m.launchedAsar = asarPath
	m.events = append(m.events, "launch")
	return m.launchErr
}

// TestPatchAsar_IgnoresStaleBakAndSurgicallyRestores 验证即使磁盘存在旧版 app.asar.bak，
// PatchAsar 与 RestoreAsar 也不会用旧版 .bak 整包覆盖新版 app.asar，而是直接原地局部还原新版原文。
func TestPatchAsar_IgnoresStaleBakAndSurgicallyRestores(t *testing.T) {
	tmpDir := t.TempDir()
	asarPath := filepath.Join(tmpDir, "app.asar")
	bakPath := asarPath + ".bak"

	oldOriginalJs := "function start(env) {\n    (0, oldMod.setupNodeWrapper)(env);\n    return 'v1';\n}"
	staleBakBytes := buildMockAsar(t, oldOriginalJs)
	if err := os.WriteFile(bakPath, staleBakBytes, 0644); err != nil {
		t.Fatalf("failed to write stale bak: %v", err)
	}

	newOriginalJs := "function start(env) {\n    (0, newMod.setupNodeWrapper)(env);\n    return 'v2';\n}"
	newAsarBytes := buildMockAsar(t, newOriginalJs)
	if err := os.WriteFile(asarPath, newAsarBytes, 0644); err != nil {
		t.Fatalf("failed to write updated app.asar: %v", err)
	}

	var logs []string
	if err := PatchAsar(asarPath, "", func(msg string) { logs = append(logs, msg) }); err != nil {
		t.Fatalf("PatchAsar after update failed: %v", err)
	}

	patchedData, err := os.ReadFile(asarPath)
	if err != nil {
		t.Fatalf("failed to read patched app.asar: %v", err)
	}
	if !strings.Contains(string(patchedData), asarInjectedMarker) {
		t.Fatalf("expected patched app.asar to contain injected marker")
	}

	// 验证 PatchAsar 不触碰或覆写外部的 app.asar.bak
	currentBak, err := os.ReadFile(bakPath)
	if err != nil {
		t.Fatalf("failed to read bak: %v", err)
	}
	if string(currentBak) != string(staleBakBytes) {
		t.Fatalf("expected PatchAsar not to overwrite existing app.asar.bak")
	}

	// 验证退出局部还原后得到新版原文而非旧版 v1
	if err := RestoreAsar(asarPath); err != nil {
		t.Fatalf("RestoreAsar failed: %v", err)
	}
	restoredData, err := os.ReadFile(asarPath)
	if err != nil {
		t.Fatalf("failed to read restored app.asar: %v", err)
	}
	if !strings.Contains(string(restoredData), "return 'v2'") || strings.Contains(string(restoredData), "return 'v1'") || strings.Contains(string(restoredData), asarInjectedMarker) {
		t.Fatalf("expected restored app.asar to match clean v2, got: %s", string(restoredData))
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func buildMultiFileMockAsarWithIntegrity(t *testing.T, langServerJS, preloadJS, customCSS string) []byte {
	t.Helper()
	lsBytes := []byte(langServerJS)
	plBytes := []byte(preloadJS)
	cssBytes := []byte(customCSS)

	offLS := 0
	offPL := len(lsBytes)
	offCSS := offPL + len(plBytes)

	makeEntry := func(off int, data []byte) map[string]interface{} {
		h := sha256Hex(data)
		return map[string]interface{}{
			"offset": strconv.Itoa(off),
			"size":   len(data),
			"integrity": map[string]interface{}{
				"algorithm": "SHA256",
				"hash":      h,
				"blockSize": 4194304,
				"blocks":    []string{h},
			},
		}
	}

	root := map[string]interface{}{
		"files": map[string]interface{}{
			"dist": map[string]interface{}{
				"files": map[string]interface{}{
					"languageServer.js": makeEntry(offLS, lsBytes),
					"preload.js":        makeEntry(offPL, plBytes),
				},
			},
			"plugins": map[string]interface{}{
				"files": map[string]interface{}{
					"custom-theme.css": makeEntry(offCSS, cssBytes),
				},
			},
		},
	}
	jsonBytes, err := json.Marshal(root)
	if err != nil {
		t.Fatalf("marshal mock asar: %v", err)
	}
	jsonSize := uint32(len(jsonBytes))
	padding := uint32(0)
	if jsonSize%4 != 0 {
		padding = 4 - (jsonSize % 4)
	}
	headerSize := jsonSize + padding + 8
	buf := make([]byte, 0, 16+int(jsonSize+padding)+len(lsBytes)+len(plBytes)+len(cssBytes))
	hdr := make([]byte, 16)
	writeUint32(hdr, 0, 4)
	writeUint32(hdr, 4, headerSize)
	writeUint32(hdr, 8, headerSize-4)
	writeUint32(hdr, 12, jsonSize)
	buf = append(buf, hdr...)
	buf = append(buf, jsonBytes...)
	if padding > 0 {
		buf = append(buf, make([]byte, padding)...)
	}
	buf = append(buf, lsBytes...)
	buf = append(buf, plBytes...)
	buf = append(buf, cssBytes...)
	return buf
}

func readMockAsarEntries(t *testing.T, asarPath string) (map[string][]byte, map[string]map[string]interface{}) {
	t.Helper()
	data, err := os.ReadFile(asarPath)
	if err != nil {
		t.Fatalf("read asar failed: %v", err)
	}
	headerSize := readUint32(data, 4)
	jsonSize := readUint32(data, 12)
	var root map[string]interface{}
	if err := json.Unmarshal(data[16:16+jsonSize], &root); err != nil {
		t.Fatalf("unmarshal asar header: %v", err)
	}
	filesMap := root["files"].(map[string]interface{})
	var files []AsarFile
	walkAsarTree(filesMap, "", &files)
	payloadOffset := int64(8 + headerSize)

	contents := make(map[string][]byte, len(files))
	entries := make(map[string]map[string]interface{}, len(files))
	for _, f := range files {
		start := payloadOffset + f.Offset
		end := start + f.Size
		if end > int64(len(data)) {
			t.Fatalf("entry %s out of bounds (%d..%d > %d)", f.Path, start, end, len(data))
		}
		contents[f.Path] = data[start:end]
		entries[f.Path] = f.EntryMap
	}
	return contents, entries
}

// TestPatchAsar_PreservesUserCustomPluginsAndUpdatesIntegrity 验证：
// 1. PatchAsar 仅修改 dist/languageServer.js，完整保留用户注入在 app.asar 内的个性化插件/美化文件及代码；
// 2. PatchAsar 与 RestoreAsar 均正确重算受改文件的 SHA256 integrity；
// 3. 即使磁盘存在不含用户插件的旧 app.asar.bak，RestoreAsar 也不会整包覆盖丢失用户插件。
func TestPatchAsar_PreservesUserCustomPluginsAndUpdatesIntegrity(t *testing.T) {
	tmpDir := t.TempDir()
	asarPath := filepath.Join(tmpDir, "app.asar")
	bakPath := asarPath + ".bak"

	origLS := "/* USER_LS_CUSTOM_HOOK */\nfunction start(env) {\n    (0, a.setupNodeWrapper)(env);\n    return env;\n}\n"
	userPreload := "/* USER_CUSTOM_PRELOAD_PLUGIN */\nwindow.__MY_THEME__ = true;\n"
	userCSS := "/* USER_BEAUTIFY_CSS */\nbody { --custom-accent: #ff66aa; }\n"

	// 预先放置一份不含用户插件的旧版 app.asar.bak，模拟历史遗留备份或壁纸模块备份
	if err := os.WriteFile(bakPath, buildMockAsar(t, "function start(env){(0,a.setupNodeWrapper)(env);}"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(asarPath, buildMultiFileMockAsarWithIntegrity(t, origLS, userPreload, userCSS), 0644); err != nil {
		t.Fatal(err)
	}

	// 1. 注入代理补丁
	if err := PatchAsar(asarPath, "", nil); err != nil {
		t.Fatalf("PatchAsar failed: %v", err)
	}

	contents, entries := readMockAsarEntries(t, asarPath)
	patchedLS := string(contents["dist/languageServer.js"])
	if !strings.Contains(patchedLS, asarInjectedMarker) || !strings.Contains(patchedLS, "USER_LS_CUSTOM_HOOK") {
		t.Fatalf("dist/languageServer.js missing proxy patch or lost user hook: %s", patchedLS)
	}
	if string(contents["dist/preload.js"]) != userPreload {
		t.Fatalf("dist/preload.js user plugin modified: got %q", string(contents["dist/preload.js"]))
	}
	if string(contents["plugins/custom-theme.css"]) != userCSS {
		t.Fatalf("plugins/custom-theme.css user asset modified: got %q", string(contents["plugins/custom-theme.css"]))
	}

	lsIntegrity := entries["dist/languageServer.js"]["integrity"].(map[string]interface{})
	wantHash := sha256Hex(contents["dist/languageServer.js"])
	if lsIntegrity["hash"] != wantHash {
		t.Fatalf("expected updated integrity hash %s after patch, got %v", wantHash, lsIntegrity["hash"])
	}
	blocks := lsIntegrity["blocks"].([]interface{})
	if len(blocks) != 1 || blocks[0] != wantHash {
		t.Fatalf("expected updated integrity blocks [%s], got %v", wantHash, blocks)
	}

	// 2. 卸载代理补丁（局部剥离）
	if err := RestoreAsar(asarPath); err != nil {
		t.Fatalf("RestoreAsar failed: %v", err)
	}

	restoredContents, restoredEntries := readMockAsarEntries(t, asarPath)
	if string(restoredContents["dist/languageServer.js"]) != origLS {
		t.Fatalf("expected dist/languageServer.js cleanly restored to %q, got %q", origLS, string(restoredContents["dist/languageServer.js"]))
	}
	if string(restoredContents["dist/preload.js"]) != userPreload {
		t.Fatalf("expected dist/preload.js user plugin preserved after RestoreAsar, got %q", string(restoredContents["dist/preload.js"]))
	}
	if string(restoredContents["plugins/custom-theme.css"]) != userCSS {
		t.Fatalf("expected plugins/custom-theme.css user plugin preserved after RestoreAsar, got %q", string(restoredContents["plugins/custom-theme.css"]))
	}

	restoredIntegrity := restoredEntries["dist/languageServer.js"]["integrity"].(map[string]interface{})
	wantRestoredHash := sha256Hex([]byte(origLS))
	if restoredIntegrity["hash"] != wantRestoredHash {
		t.Fatalf("expected restored integrity hash %s, got %v", wantRestoredHash, restoredIntegrity["hash"])
	}

	// 验证外部 .bak 未被误删（由壁纸模块独立管理）
	if _, err := os.Stat(bakPath); err != nil {
		t.Fatalf("expected external app.asar.bak to remain untouched, got stat err: %v", err)
	}

	// 3. 再次调用 RestoreAsar 验证幂等性
	if err := RestoreAsar(asarPath); err != nil {
		t.Fatalf("second RestoreAsar failed: %v", err)
	}
}

// TestRepatchAndRestart_RunningAppLifecycle 验证「运行中 Antigravity 更新后重新打补丁并重启」全流程：
// 严格遵循 先 KillApp -> 等待退出 -> 执行 Patch -> 自动 LaunchApp 的时序。
func TestRepatchAndRestart_RunningAppLifecycle(t *testing.T) {
	tmpDir := t.TempDir()
	asarDir := filepath.Join(tmpDir, "resources")
	if err := os.MkdirAll(asarDir, 0755); err != nil {
		t.Fatal(err)
	}
	asarPath := filepath.Join(asarDir, "app.asar")
	newOriginalJs := "function start(env) {\n    (0, a.setupNodeWrapper)(env);\n    return env;\n}"
	if err := os.WriteFile(asarPath, buildMockAsar(t, newOriginalJs), 0644); err != nil {
		t.Fatal(err)
	}

	ctrl := &mockDesktopController{
		asarPath:  asarPath,
		running:   true,
		stopAfter: 2,
	}

	var patchCalls int
	svc := NewRepatchService(ctrl, func(enable bool, appData, homeDir, caPath string, logFn func(string)) error {
		patchCalls++
		ctrl.events = append(ctrl.events, "patch")
		if !enable {
			t.Fatalf("expected enable=true during repatch")
		}
		if ctrl.running {
			t.Fatalf("patch must not execute while Antigravity is still running")
		}
		return nil
	})

	var logs []string
	res := svc.RepatchAndRestart(RepatchOptions{
		DefaultUserData: filepath.Join(tmpDir, "AppData", "Roaming", "antigravity-proxy-desktop"),
		HomeDir:         tmpDir,
		CACertPath:      filepath.Join(tmpDir, "ca.pem"),
		PollInterval:    5 * time.Millisecond,
		MaxKillWait:     200 * time.Millisecond,
		PostExitDelay:   0,
	}, func(s string) { logs = append(logs, s) })

	if !res.Success || !res.Patched || !res.Restarted || !res.WasRunning {
		t.Fatalf("unexpected repatch result: %+v", res)
	}
	if patchCalls != 1 || ctrl.killCalls != 1 || ctrl.launchCalls != 1 {
		t.Fatalf("unexpected call counts: patch=%d kill=%d launch=%d", patchCalls, ctrl.killCalls, ctrl.launchCalls)
	}
	if strings.Join(ctrl.events, "->") != "kill->patch->launch" {
		t.Fatalf("expected sequence kill->patch->launch, got %v", ctrl.events)
	}
	if ctrl.launchedAsar != asarPath {
		t.Fatalf("expected LaunchApp(%q), got %q", asarPath, ctrl.launchedAsar)
	}

	// 验证目标 app.asar 已真实被补丁覆盖
	patchedBytes, err := os.ReadFile(asarPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(patchedBytes), asarInjectedMarker) {
		t.Fatalf("expected app.asar to be patched")
	}
}

// TestRepatchAndRestart_PatchErrorAbortsLaunch 验证当补丁注入失败时，绝不继续重启桌面端且真实向上报错。
func TestRepatchAndRestart_PatchErrorAbortsLaunch(t *testing.T) {
	tmpDir := t.TempDir()
	asarPath := filepath.Join(tmpDir, "app.asar")

	ctrl := &mockDesktopController{
		asarPath: asarPath,
		running:  false,
	}

	svc := NewRepatchService(ctrl, func(enable bool, appData, homeDir, caPath string, logFn func(string)) error {
		return errors.New("permission denied")
	})

	res := svc.RepatchAndRestart(RepatchOptions{
		DefaultUserData: tmpDir,
		HomeDir:         tmpDir,
		PollInterval:    5 * time.Millisecond,
		MaxKillWait:     50 * time.Millisecond,
	}, nil)

	if res.Success || res.Patched || res.Restarted {
		t.Fatalf("expected failure result when patch fails, got %+v", res)
	}
	if !strings.Contains(res.Error, "permission denied") {
		t.Fatalf("expected error to contain root cause, got %q", res.Error)
	}
	if ctrl.launchCalls != 0 {
		t.Fatalf("LaunchApp must not be called when patching fails, got %d", ctrl.launchCalls)
	}
}

// TestRepatchAndRestart_KillTimeoutAbortsPatch 验证无法退出进程超时时立即中止，避免强行覆写被占用文件。
func TestRepatchAndRestart_KillTimeoutAbortsPatch(t *testing.T) {
	tmpDir := t.TempDir()
	ctrl := &mockDesktopController{
		asarPath:  filepath.Join(tmpDir, "app.asar"),
		running:   true,
		stopAfter: 99999, // 永不退出
	}

	patchCalled := false
	svc := NewRepatchService(ctrl, func(enable bool, appData, homeDir, caPath string, logFn func(string)) error {
		patchCalled = true
		return nil
	})

	res := svc.RepatchAndRestart(RepatchOptions{
		DefaultUserData: tmpDir,
		HomeDir:         tmpDir,
		PollInterval:    5 * time.Millisecond,
		MaxKillWait:     20 * time.Millisecond,
	}, nil)

	if res.Success || res.Patched || res.Restarted || !res.WasRunning {
		t.Fatalf("expected timeout failure result, got %+v", res)
	}
	if patchCalled || ctrl.launchCalls != 0 {
		t.Fatalf("must not patch or launch after kill timeout (patchCalled=%v, launchCalls=%d)", patchCalled, ctrl.launchCalls)
	}
}
