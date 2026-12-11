package update

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testPlatformAssetName(base string) string {
	if runtime.GOOS == "darwin" {
		return base + ".dmg"
	}
	return base + "-setup.exe"
}

func TestUpdateDownloadAndCacheHit(t *testing.T) {
	tempDir := t.TempDir()
	payload := bytes.Repeat([]byte("antigravity-installer-chunk-"), 2048)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	mgr := NewManager("1.0.0", tempDir)
	assetName := testPlatformAssetName("antigravity-proxy-1.0.5")
	assets := []ReleaseAsset{
		{
			Name:               assetName,
			BrowserDownloadURL: srv.URL + "/" + assetName,
			Size:               int64(len(payload)),
		},
	}

	var percentages []int
	destPath, err := mgr.DownloadUpdateWithVersion("v1.0.5", assets, func(percent int, downloaded, total int64) {
		percentages = append(percentages, percent)
	})
	if err != nil {
		t.Fatalf("DownloadUpdateWithVersion failed: %v", err)
	}

	expectedPath := filepath.Join(tempDir, assetName)
	if destPath != expectedPath {
		t.Fatalf("expected destPath %s, got %s", expectedPath, destPath)
	}
	if len(percentages) == 0 || percentages[len(percentages)-1] != 100 {
		t.Fatalf("expected final progress 100, got %v", percentages)
	}
	if _, err := os.Stat(destPath + ".part"); !os.IsNotExist(err) {
		t.Fatalf("expected .part file to be cleaned up after rename")
	}

	// Simulate app restart with a fresh Manager instance pointing to the same tempDir
	mgrRestarted := NewManager("1.0.0", tempDir)
	release := &GitHubRelease{
		TagName: "v1.0.5",
		Assets:  assets,
	}
	cachedPath, ok := mgrRestarted.GetCachedInstaller(release)
	if !ok {
		t.Fatalf("expected GetCachedInstaller to hit across restart")
	}
	if cachedPath != expectedPath {
		t.Fatalf("expected cachedPath %s, got %s", expectedPath, cachedPath)
	}
}

func TestUpdateCacheValidationAndVersionChange(t *testing.T) {
	tempDir := t.TempDir()
	payload := []byte("valid-installer-binary-content-1234567890")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	mgr := NewManager("1.0.0", tempDir)
	assetName := testPlatformAssetName("antigravity-proxy-1.0.5")
	assets := []ReleaseAsset{
		{
			Name:               assetName,
			BrowserDownloadURL: srv.URL + "/" + assetName,
			Size:               int64(len(payload)),
		},
	}

	destPath, err := mgr.DownloadUpdateWithVersion("v1.0.5", assets, nil)
	if err != nil {
		t.Fatalf("DownloadUpdateWithVersion failed: %v", err)
	}

	// 1. Newer release available on GitHub -> cache must miss
	newerRelease := &GitHubRelease{
		TagName: "v1.0.6",
		Assets: []ReleaseAsset{
			{
				Name:               testPlatformAssetName("antigravity-proxy-1.0.6"),
				BrowserDownloadURL: srv.URL + "/newer",
				Size:               int64(len(payload)),
			},
		},
	}
	if _, ok := mgr.GetCachedInstaller(newerRelease); ok {
		t.Fatalf("expected cache miss when newer release tag v1.0.6 is checked")
	}

	// 2. Same tag, but file tampered with -> SHA256 mismatch must miss
	tampered := append([]byte(nil), payload...)
	tampered[0] ^= 0xff
	if err := os.WriteFile(destPath, tampered, 0755); err != nil {
		t.Fatalf("failed to tamper file: %v", err)
	}
	sameRelease := &GitHubRelease{
		TagName: "v1.0.5",
		Assets:  assets,
	}
	if _, ok := mgr.GetCachedInstaller(sameRelease); ok {
		t.Fatalf("expected cache miss when installer file bytes are tampered")
	}

	// 3. Missing file -> must miss
	_ = os.Remove(destPath)
	if _, ok := mgr.GetCachedInstaller(sameRelease); ok {
		t.Fatalf("expected cache miss when installer file is deleted")
	}
}

func TestUpdateDownloadPartialFailure(t *testing.T) {
	tempDir := t.TempDir()
	partialPayload := []byte("short-content")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(partialPayload)
	}))
	defer srv.Close()

	mgr := NewManager("1.0.0", tempDir)
	assetName := testPlatformAssetName("antigravity-proxy-1.0.5")
	assets := []ReleaseAsset{
		{
			Name:               assetName,
			BrowserDownloadURL: srv.URL + "/" + assetName,
			Size:               4096, // larger than actual server body
		},
	}

	_, err := mgr.DownloadUpdateWithVersion("v1.0.5", assets, nil)
	if err == nil || !strings.Contains(err.Error(), "大小校验失败") {
		t.Fatalf("expected size verification error, got: %v", err)
	}

	destPath := filepath.Join(tempDir, assetName)
	if _, statErr := os.Stat(destPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected no final installer file on failed download")
	}
	if _, statErr := os.Stat(destPath + ".part"); !os.IsNotExist(statErr) {
		t.Fatalf("expected .part file to be removed on failure")
	}
	if _, ok := mgr.GetCachedInstaller(&GitHubRelease{TagName: "v1.0.5", Assets: assets}); ok {
		t.Fatalf("expected GetCachedInstaller false after failed download")
	}
}

func TestUpdateCleanupStaleInstallers(t *testing.T) {
	tempDir := t.TempDir()
	payload := []byte("installer-binary")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	mgrOld := NewManager("1.0.0", tempDir)
	assetName := testPlatformAssetName("antigravity-proxy-1.0.5")
	assets := []ReleaseAsset{
		{
			Name:               assetName,
			BrowserDownloadURL: srv.URL + "/" + assetName,
			Size:               int64(len(payload)),
		},
	}

	destPath, err := mgrOld.DownloadUpdateWithVersion("v1.0.5", assets, nil)
	if err != nil {
		t.Fatalf("DownloadUpdateWithVersion failed: %v", err)
	}

	// Simulate running the upgraded version 1.0.5
	mgrUpgraded := NewManager("1.0.5", tempDir)
	mgrUpgraded.CleanupStaleInstallers()

	if _, err := os.Stat(destPath); !os.IsNotExist(err) {
		t.Fatalf("expected stale installer %s to be removed", destPath)
	}
	if _, err := os.Stat(mgrUpgraded.metadataPath()); !os.IsNotExist(err) {
		t.Fatalf("expected stale metadata file to be removed")
	}
}
