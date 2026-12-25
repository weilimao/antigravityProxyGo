package conversations

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const localCleanBatchChunkSize = 25

var safeConversationIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// LocalConversationCleaner 抽象 Antigravity 官方 CLI/IDE 本地会话安全删除执行器，便于依赖注入与测试隔离。
type LocalConversationCleaner interface {
	Available() bool
	BinaryPath() string
	Clean(ctx context.Context, appDataDir string, ids []string) error
}

// ValidateSafeConversationID 严格校验会话 ID，杜绝命令行标志注入（如 --older-than）或路径穿越（../）。
func ValidateSafeConversationID(id string) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return fmt.Errorf("会话 ID 不能为空")
	}
	if strings.Contains(trimmed, "..") || !safeConversationIDPattern.MatchString(trimmed) {
		return fmt.Errorf("非法的会话 ID 格式: %s", trimmed)
	}
	return nil
}

// ValidateLocalAppDataDir 仅允许针对 CLI/IDE 官方子目录执行 agy conversations clean，避免越界触碰其他目录。
func ValidateLocalAppDataDir(appDataDir string) error {
	switch strings.TrimSpace(appDataDir) {
	case "antigravity-cli", "antigravity-ide":
		return nil
	default:
		return fmt.Errorf("不支持的本地会话目录标识: %s", appDataDir)
	}
}

// agyBinaryCleaner 调用官方 agy(.exe) 的 `conversations clean --yes` 子命令执行安全删除。
type agyBinaryCleaner struct {
	overridePath string
}

// NewAgyBinaryCleaner 创建默认的官方 agy 清理执行器。
func NewAgyBinaryCleaner() LocalConversationCleaner {
	return &agyBinaryCleaner{}
}

func isUsableAgyBinary(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	// 排除 .bat/.cmd/.sh 等轻量代理包装脚本（真实 agy 二进制通常 > 1MB）
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".cmd") {
		return false
	}
	return info.Size() > 1024*1024
}

func resolveAgyBinaryPath(overridePath string) string {
	if overridePath != "" {
		if _, err := os.Stat(overridePath); err == nil {
			return overridePath
		}
		return ""
	}

	home, _ := os.UserHomeDir()
	var candidates []string
	if runtime.GOOS == "windows" {
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" && home != "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".gemini", "bin", "agy.exe"),
				filepath.Join(home, ".gemini", "antigravity-cli", "bin", "agy_real.exe"),
				filepath.Join(home, ".gemini", "antigravity-cli", "bin", "agy.exe"),
			)
		}
		if localAppData != "" {
			candidates = append(candidates,
				filepath.Join(localAppData, "agy", "bin", "agy_real.exe"),
				filepath.Join(localAppData, "agy", "bin", "agy.exe"),
			)
		}
	} else {
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".gemini", "bin", "agy"),
				filepath.Join(home, ".gemini", "antigravity-cli", "bin", "agy_real"),
				filepath.Join(home, ".gemini", "antigravity-cli", "bin", "agy"),
				filepath.Join(home, "Library", "Application Support", "agy", "bin", "agy_real"),
				filepath.Join(home, "Library", "Application Support", "agy", "bin", "agy"),
			)
		}
	}

	for _, c := range candidates {
		if isUsableAgyBinary(c) {
			return c
		}
	}

	if looked, err := exec.LookPath("agy"); err == nil {
		// 若 PATH 命中劫持包装脚本，优先同目录的 agy_real(.exe)
		dir := filepath.Dir(looked)
		realName := "agy_real"
		if runtime.GOOS == "windows" {
			realName = "agy_real.exe"
		}
		realPath := filepath.Join(dir, realName)
		if isUsableAgyBinary(realPath) {
			return realPath
		}
		if isUsableAgyBinary(looked) {
			return looked
		}
	}

	return ""
}

func (c *agyBinaryCleaner) BinaryPath() string {
	return resolveAgyBinaryPath(c.overridePath)
}

func (c *agyBinaryCleaner) Available() bool {
	return c.BinaryPath() != ""
}

func (c *agyBinaryCleaner) Clean(ctx context.Context, appDataDir string, ids []string) error {
	if err := ValidateLocalAppDataDir(appDataDir); err != nil {
		return err
	}
	if len(ids) == 0 {
		return fmt.Errorf("待删除会话 ID 列表不能为空")
	}
	cleanIDs := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if err := ValidateSafeConversationID(id); err != nil {
			return err
		}
		cleanIDs = append(cleanIDs, id)
	}

	bin := c.BinaryPath()
	if bin == "" {
		return fmt.Errorf("未检测到官方 agy 命令行工具，无法安全删除本地会话（请确认已安装 Antigravity CLI 或最新版 Antigravity IDE）")
	}

	args := make([]string, 0, len(cleanIDs)+4)
	args = append(args, "--app_data_dir="+appDataDir, "conversations", "clean", "--yes")
	args = append(args, cleanIDs...)

	cmd := exec.CommandContext(ctx, bin, args...)
	configureHiddenProcess(cmd)
	cmd.Env = append(os.Environ(), "NO_PROXY=localhost,127.0.0.1")

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errText := strings.TrimSpace(stderr.String())
		if errText == "" {
			errText = strings.TrimSpace(stdout.String())
		}
		if errText == "" {
			errText = err.Error()
		}
		return fmt.Errorf("调用 agy conversations clean 失败: %s", errText)
	}
	return nil
}
