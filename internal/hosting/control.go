package hosting

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

var openWorkspaceWindowFn = defaultOpenAntigravityWorkspace

func defaultOpenAntigravityWorkspace(workspacePath string) bool {
	target := strings.TrimSpace(workspacePath)
	if target == "" {
		return false
	}
	var exePath string
	if runtime.GOOS == "windows" {
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			candidate := filepath.Join(localAppData, "Programs", "antigravity", "Antigravity.exe")
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				exePath = candidate
			}
		}
	}
	if exePath == "" {
		if found, err := exec.LookPath("antigravity"); err == nil {
			exePath = found
		}
	}
	if exePath == "" {
		return false
	}
	cmd := exec.Command(exePath, target)
	return cmd.Start() == nil
}

type rawTrajectoryWaitingStep struct {
	Step struct {
		Type                 string `json:"type"`
		Status               string `json:"status"`
		RequestedInteraction struct {
			AskQuestion *struct {
				Questions []struct {
					Question string `json:"question"`
				} `json:"questions"`
			} `json:"askQuestion"`
			RunCommand *struct {
				CommandLine string `json:"commandLine"`
			} `json:"runCommand"`
		} `json:"requestedInteraction"`
	} `json:"step"`
}

func extractWaitingSummary(steps []rawTrajectoryWaitingStep) string {
	for _, ws := range steps {
		if ws.Step.RequestedInteraction.AskQuestion != nil && len(ws.Step.RequestedInteraction.AskQuestion.Questions) > 0 {
			q := strings.TrimSpace(ws.Step.RequestedInteraction.AskQuestion.Questions[0].Question)
			if q != "" {
				return q
			}
		}
		if ws.Step.RequestedInteraction.RunCommand != nil {
			cmd := strings.TrimSpace(ws.Step.RequestedInteraction.RunCommand.CommandLine)
			if cmd != "" {
				return "等待授权执行命令: " + cmd
			}
		}
	}
	return "等待客户端确认或人工输入"
}

// GetAllCascadeTrajectories 获取 Antigravity 当前所有会话摘要、等待状态与运行状态。
func (c *HubClient) GetAllCascadeTrajectories(ctx context.Context) (map[string]CascadeSummary, error) {
	inst, err := c.DiscoverHub(ctx)
	if err != nil {
		return nil, err
	}
	return c.getAllTrajectoriesWithInst(ctx, inst)
}

func (c *HubClient) getAllTrajectoriesWithInst(ctx context.Context, inst *HubInstance) (map[string]CascadeSummary, error) {
	var resp struct {
		TrajectorySummaries map[string]struct {
			Summary          string `json:"summary"`
			Status           string `json:"status"`
			LastModifiedTime string `json:"lastModifiedTime"`
			Workspaces       []struct {
				WorkspaceFolderAbsoluteURI string `json:"workspaceFolderAbsoluteUri"`
			} `json:"workspaces"`
			WaitingSteps []rawTrajectoryWaitingStep `json:"waitingSteps"`
		} `json:"trajectorySummaries"`
	}
	if err := c.doRPC(ctx, inst, "GetAllCascadeTrajectories", map[string]any{}, &resp); err != nil {
		return nil, err
	}

	out := make(map[string]CascadeSummary, len(resp.TrajectorySummaries))
	for id, raw := range resp.TrajectorySummaries {
		ws := make([]string, 0, len(raw.Workspaces))
		for _, w := range raw.Workspaces {
			if w.WorkspaceFolderAbsoluteURI != "" {
				ws = append(ws, w.WorkspaceFolderAbsoluteURI)
			}
		}
		isWaiting := len(raw.WaitingSteps) > 0 && !isCascadeTerminalErrorOrCancel(raw.Status)
		waitingSummary := ""
		if isWaiting {
			waitingSummary = extractWaitingSummary(raw.WaitingSteps)
		}
		out[id] = CascadeSummary{
			CascadeID:        id,
			Summary:          raw.Summary,
			Status:           raw.Status,
			WorkspaceURIs:    ws,
			LastModifiedTime: raw.LastModifiedTime,
			IsWaitingUser:    isWaiting,
			WaitingSummary:   waitingSummary,
		}
	}
	return out, nil
}

func isCascadeActiveStatus(status string) bool {
	return status == "CASCADE_RUN_STATUS_RUNNING" ||
		status == "CASCADE_RUN_STATUS_BUSY" ||
		status == "CASCADE_RUN_STATUS_CANCELING"
}

func isCascadeTerminalErrorOrCancel(status string) bool {
	return status == "CASCADE_RUN_STATUS_CANCELED" ||
		status == "CASCADE_RUN_STATUS_CANCELLED" ||
		status == "CASCADE_RUN_STATUS_ERROR" ||
		status == "CASCADE_RUN_STATUS_FAILED"
}

func isCascadeSummaryActive(s CascadeSummary) bool {
	return isCascadeActiveStatus(s.Status) || s.IsWaitingUser
}

func findActiveCascadesFromSummaries(summaries map[string]CascadeSummary, workspaceURI string) []CascadeSummary {
	_, targetPath := NormalizeWorkspaceURIAndPath(workspaceURI)
	targetKey := normalizeKey(targetPath)
	if targetKey == "" {
		return nil
	}

	var active []CascadeSummary
	for _, s := range summaries {
		if !isCascadeSummaryActive(s) {
			continue
		}
		for _, ws := range s.WorkspaceURIs {
			_, p := NormalizeWorkspaceURIAndPath(ws)
			if normalizeKey(p) == targetKey {
				active = append(active, s)
				break
			}
		}
	}
	if len(active) > 1 {
		sort.Slice(active, func(i, j int) bool {
			if active[i].LastModifiedTime != active[j].LastModifiedTime {
				return active[i].LastModifiedTime > active[j].LastModifiedTime
			}
			return active[i].CascadeID < active[j].CascadeID
		})
	}
	return active
}

// FindActiveCascadesInWorkspace 找出指定工作区下所有仍在运行或等待交互的 Cascade 会话。
func (c *HubClient) FindActiveCascadesInWorkspace(ctx context.Context, workspaceURI string) ([]CascadeSummary, error) {
	inst, err := c.DiscoverHub(ctx)
	if err != nil {
		return nil, err
	}
	summaries, err := c.getAllTrajectoriesWithInst(ctx, inst)
	if err != nil {
		return nil, err
	}
	return findActiveCascadesFromSummaries(summaries, workspaceURI), nil
}

// FindActiveCascadeDetailInWorkspace 返回指定工作区下最近一个活跃或等待确认的会话摘要。
func (c *HubClient) FindActiveCascadeDetailInWorkspace(ctx context.Context, workspaceURI string) (*CascadeSummary, error) {
	active, err := c.FindActiveCascadesInWorkspace(ctx, workspaceURI)
	if err != nil {
		return nil, err
	}
	if len(active) > 0 {
		item := active[0]
		return &item, nil
	}
	return nil, nil
}

// HasRunningTaskInWorkspace 检查指定工作区是否已有运行中的任务，避免定时轮询重复并发撞车。
func (c *HubClient) HasRunningTaskInWorkspace(ctx context.Context, workspaceURI string) (bool, string, error) {
	detail, err := c.FindActiveCascadeDetailInWorkspace(ctx, workspaceURI)
	if err != nil {
		return false, "", err
	}
	if detail != nil {
		return true, detail.CascadeID, nil
	}
	return false, "", nil
}

// CancelCascade 向 Antigravity LanguageServer 请求中止/暂停正在运行或等待交互的会话。
func (c *HubClient) CancelCascade(ctx context.Context, cascadeID string) error {
	id := strings.TrimSpace(cascadeID)
	if id == "" {
		return fmt.Errorf("cascadeId 不能为空")
	}
	inst, err := c.DiscoverHub(ctx)
	if err != nil {
		return err
	}
	reqBody := map[string]any{
		"cascadeId":           id,
		"killBackgroundTasks": true,
	}
	if err := c.doRPC(ctx, inst, "CancelCascadeInvocation", reqBody, nil); err != nil {
		return fmt.Errorf("CancelCascadeInvocation 失败 (cascadeId=%s): %w", id, err)
	}
	return nil
}

// InspectAndFocusWorkspace 查询当前工作区关联会话详情，并尝试拉起前置对应的 Antigravity 工作区窗口。
func (c *HubClient) InspectAndFocusWorkspace(ctx context.Context, workspaceURI, workspacePath, fallbackCascadeID string) (*FocusResult, error) {
	result := &FocusResult{
		CascadeID:     strings.TrimSpace(fallbackCascadeID),
		WorkspacePath: strings.TrimSpace(workspacePath),
	}

	if result.WorkspacePath == "" && workspaceURI != "" {
		_, localPath := NormalizeWorkspaceURIAndPath(workspaceURI)
		result.WorkspacePath = localPath
	}

	if summaries, err := c.GetAllCascadeTrajectories(ctx); err == nil {
		var chosen *CascadeSummary
		if active := findActiveCascadesFromSummaries(summaries, workspaceURI); len(active) > 0 {
			copyItem := active[0]
			chosen = &copyItem
		} else if result.CascadeID != "" {
			if s, ok := summaries[result.CascadeID]; ok {
				chosen = &s
			}
		}
		if chosen != nil {
			result.CascadeID = chosen.CascadeID
			result.Summary = chosen.Summary
			result.Status = chosen.Status
			result.IsWaitingUser = chosen.IsWaitingUser
			result.WaitingSummary = chosen.WaitingSummary
		}
	}

	if result.CascadeID == "" && result.WorkspacePath == "" {
		return nil, fmt.Errorf("该任务暂无可定位的会话或工作区记录")
	}

	if result.WorkspacePath != "" && openWorkspaceWindowFn != nil {
		result.WindowFocused = openWorkspaceWindowFn(result.WorkspacePath)
	}
	return result, nil
}
