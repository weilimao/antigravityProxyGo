package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"antigravity-proxy/internal/netutil"
)

type ReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type GitHubRelease struct {
	TagName string         `json:"tag_name"`
	Body    string         `json:"body"`
	HTMLURL string         `json:"html_url"`
	Assets  []ReleaseAsset `json:"assets"`
}

type ProgressCallback func(percent int, downloaded, total int64)

type DownloadedMetadata struct {
	Version   string `json:"version"`
	TagName   string `json:"tag_name"`
	AssetName string `json:"asset_name"`
	FilePath  string `json:"file_path"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
}

const downloadedMetadataFile = "latest_update.meta.json"

type Manager struct {
	sync.Mutex
	currentVersion string
	tempDir        string
	owner          string
	repo           string
	isDownloading  bool
	lastPercent    int
	lastDownloaded int64
	lastTotal      int64
	downloadingTag string
}

func NewManager(version, tempDir string) *Manager {
	return &Manager{
		currentVersion: strings.TrimPrefix(version, "v"),
		tempDir:        tempDir,
		owner:          "weilimao",
		repo:           "antigravityProxyGo",
	}
}

func cleanVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

func isNewerVersion(current, latest string) bool {
	cParts := strings.Split(cleanVersion(current), ".")
	lParts := strings.Split(cleanVersion(latest), ".")

	parse := func(parts []string) []int {
		res := make([]int, 3)
		for i := 0; i < len(parts) && i < 3; i++ {
			val, _ := strconv.Atoi(parts[i])
			res[i] = val
		}
		return res
	}

	c := parse(cParts)
	l := parse(lParts)

	if l[0] > c[0] {
		return true
	}
	if l[0] < c[0] {
		return false
	}
	if l[1] > c[1] {
		return true
	}
	if l[1] < c[1] {
		return false
	}
	return l[2] > c[2]
}

func (m *Manager) CheckForUpdates() (bool, *GitHubRelease, error) {
	req, err := http.NewRequest("GET", fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest", m.owner, m.repo), nil)
	if err != nil {
		return false, nil, err
	}
	req.Header.Set("User-Agent", "AntigravityProxy-Updater")

	client := netutil.NewClient(8 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return false, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return false, nil, fmt.Errorf("GitHub API returned status code %d", resp.StatusCode)
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, nil, err
	}

	var release GitHubRelease
	if err := json.Unmarshal(bodyBytes, &release); err != nil {
		return false, nil, err
	}

	hasUpdate := isNewerVersion(m.currentVersion, release.TagName)
	return hasUpdate, &release, nil
}

func (m *Manager) findPlatformAsset(assets []ReleaseAsset) *ReleaseAsset {
	if len(assets) == 0 {
		return nil
	}

	if runtime.GOOS == "windows" {
		for _, asset := range assets {
			nameLower := strings.ToLower(asset.Name)
			isInstaller := strings.Contains(nameLower, "installer") ||
				strings.Contains(nameLower, "setup") ||
				(strings.Contains(nameLower, "windows") && (strings.Contains(nameLower, "amd64") || strings.Contains(nameLower, "arm64")))
			if strings.HasSuffix(nameLower, ".exe") && isInstaller {
				return &asset
			}
		}
		for _, asset := range assets {
			nameLower := strings.ToLower(asset.Name)
			if strings.HasSuffix(nameLower, ".exe") && !strings.HasSuffix(nameLower, ".blockmap") {
				return &asset
			}
		}
	} else if runtime.GOOS == "darwin" {
		// macOS: match arch, fallback to general .dmg, then .zip
		arch := runtime.GOARCH
		var dmg, fallbackDmg, zip, fallbackZip *ReleaseAsset

		for _, asset := range assets {
			nameLower := strings.ToLower(asset.Name)
			if strings.HasSuffix(nameLower, ".dmg") {
				if strings.Contains(nameLower, arch) {
					dmg = &asset
				} else {
					fallbackDmg = &asset
				}
			} else if strings.HasSuffix(nameLower, ".zip") {
				if strings.Contains(nameLower, arch) {
					zip = &asset
				} else {
					fallbackZip = &asset
				}
			}
		}

		if dmg != nil {
			return dmg
		}
		if fallbackDmg != nil {
			return fallbackDmg
		}
		if zip != nil {
			return zip
		}
		if fallbackZip != nil {
			return fallbackZip
		}
	}
	return nil
}

func (m *Manager) DownloadUpdate(assets []ReleaseAsset, progress ProgressCallback) (string, error) {
	return m.DownloadUpdateWithVersion("", assets, progress)
}

func (m *Manager) IsDownloading() (bool, int, int64, int64) {
	m.Lock()
	defer m.Unlock()
	return m.isDownloading, m.lastPercent, m.lastDownloaded, m.lastTotal
}

func (m *Manager) metadataPath() string {
	return filepath.Join(m.tempDir, downloadedMetadataFile)
}

func (m *Manager) readMetadata() (*DownloadedMetadata, error) {
	data, err := os.ReadFile(m.metadataPath())
	if err != nil {
		return nil, err
	}
	var meta DownloadedMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func (m *Manager) writeMetadata(meta DownloadedMetadata) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	metaPath := m.metadataPath()
	tmpPath := metaPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return err
	}
	_ = os.Remove(metaPath)
	if err := os.Rename(tmpPath, metaPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func computeFileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func (m *Manager) GetCachedInstaller(release *GitHubRelease) (string, bool) {
	if release == nil {
		return "", false
	}
	targetVersion := cleanVersion(release.TagName)
	if targetVersion == "" {
		return "", false
	}
	asset := m.findPlatformAsset(release.Assets)
	if asset == nil {
		return "", false
	}
	meta, err := m.readMetadata()
	if err != nil {
		return "", false
	}
	if cleanVersion(meta.TagName) != targetVersion && cleanVersion(meta.Version) != targetVersion {
		return "", false
	}
	if meta.AssetName != asset.Name {
		return "", false
	}
	destPath := filepath.Join(m.tempDir, asset.Name)
	stat, err := os.Stat(destPath)
	if err != nil || stat.IsDir() || stat.Size() <= 0 {
		return "", false
	}
	if asset.Size > 0 && stat.Size() != asset.Size {
		return "", false
	}
	if meta.Size > 0 && stat.Size() != meta.Size {
		return "", false
	}
	if meta.SHA256 != "" {
		actualHash, err := computeFileSHA256(destPath)
		if err != nil || actualHash != meta.SHA256 {
			return "", false
		}
	}
	return destPath, true
}

func (m *Manager) CleanupStaleInstallers() {
	m.Lock()
	downloading := m.isDownloading
	m.Unlock()
	if downloading {
		return
	}

	meta, err := m.readMetadata()
	if err != nil {
		return
	}
	if meta.Version == "" || !isNewerVersion(m.currentVersion, meta.Version) {
		if meta.AssetName != "" {
			_ = os.Remove(filepath.Join(m.tempDir, meta.AssetName))
		}
		_ = os.Remove(m.metadataPath())
	}
}

func (m *Manager) DownloadUpdateWithVersion(tagName string, assets []ReleaseAsset, progress ProgressCallback) (string, error) {
	m.Lock()
	if m.isDownloading {
		m.Unlock()
		return "", errors.New("下载已经在进行中")
	}
	m.isDownloading = true
	m.lastPercent = 0
	m.lastDownloaded = 0
	m.lastTotal = 0
	m.downloadingTag = tagName
	m.Unlock()

	defer func() {
		m.Lock()
		m.isDownloading = false
		m.downloadingTag = ""
		m.Unlock()
	}()

	asset := m.findPlatformAsset(assets)
	if asset == nil {
		return "", errors.New("未找到适用于当前系统平台的安装包资源")
	}

	destPath := filepath.Join(m.tempDir, asset.Name)
	partPath := destPath + ".part"
	_ = os.MkdirAll(m.tempDir, 0755)
	_ = os.Remove(partPath)

	// Download file
	req, err := http.NewRequest("GET", asset.BrowserDownloadURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "AntigravityProxy-Updater-Downloader")

	client := netutil.NewClient(30 * time.Minute)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return "", fmt.Errorf("下载失败，HTTP 状态码: %d", resp.StatusCode)
	}

	totalBytes := resp.ContentLength
	if totalBytes <= 0 {
		totalBytes = asset.Size
	}

	out, err := os.OpenFile(partPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0755)
	if err != nil {
		return "", err
	}
	cleanupPart := func() {
		_ = out.Close()
		_ = os.Remove(partPath)
	}

	hasher := sha256.New()
	buffer := make([]byte, 32*1024)
	var downloaded int64 = 0

	for {
		nr, er := resp.Body.Read(buffer)
		if nr > 0 {
			nw, ew := out.Write(buffer[0:nr])
			if nw > 0 {
				downloaded += int64(nw)
				_, _ = hasher.Write(buffer[0:nw])
			}
			if ew != nil {
				cleanupPart()
				return "", ew
			}
			if nr != nw {
				cleanupPart()
				return "", io.ErrShortWrite
			}

			percent := 0
			if totalBytes > 0 {
				percent = int(math.Round(float64(downloaded) / float64(totalBytes) * 100.0))
				if percent > 100 {
					percent = 100
				}
			}
			m.Lock()
			m.lastPercent = percent
			m.lastDownloaded = downloaded
			m.lastTotal = totalBytes
			m.Unlock()

			if totalBytes > 0 && progress != nil {
				progress(percent, downloaded, totalBytes)
			}
		}
		if er != nil {
			if er == io.EOF {
				break
			}
			cleanupPart()
			return "", er
		}
	}

	if downloaded <= 0 {
		cleanupPart()
		return "", errors.New("下载内容为空")
	}
	if resp.ContentLength > 0 && downloaded != resp.ContentLength {
		cleanupPart()
		return "", fmt.Errorf("下载文件不完整: 预期 %d 字节，实际 %d 字节", resp.ContentLength, downloaded)
	}
	if asset.Size > 0 && downloaded != asset.Size {
		cleanupPart()
		return "", fmt.Errorf("下载文件大小校验失败: 预期 %d 字节，实际 %d 字节", asset.Size, downloaded)
	}

	if err := out.Close(); err != nil {
		_ = os.Remove(partPath)
		return "", err
	}
	_ = os.Remove(destPath)
	if err := os.Rename(partPath, destPath); err != nil {
		_ = os.Remove(partPath)
		return "", err
	}

	meta := DownloadedMetadata{
		Version:   cleanVersion(tagName),
		TagName:   strings.TrimSpace(tagName),
		AssetName: asset.Name,
		FilePath:  destPath,
		Size:      downloaded,
		SHA256:    hex.EncodeToString(hasher.Sum(nil)),
	}
	if err := m.writeMetadata(meta); err != nil {
		_ = os.Remove(destPath)
		return "", fmt.Errorf("保存更新元数据失败: %w", err)
	}

	return destPath, nil
}

func (m *Manager) InstallUpdate(filePath string) error {
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		return fmt.Errorf("未找到安装包文件: %s", filePath)
	}

	err := installUpdateOS(filePath)
	if err != nil {
		return err
	}

	// We do NOT exit the host application here. 
	// Instead, we let the installer kill the process (taskkill) when the user approves UAC and installation starts.
	return nil
}
