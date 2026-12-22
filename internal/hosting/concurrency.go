package hosting

import (
	"context"
	"fmt"
	"strings"
	"time"

	"antigravity-proxy/internal/db"
)

const (
	// ConcurrencyPolicySelf 仅防本任务自身派发会话重入（默认），工作区中的手动会话或其他任务不阻塞。
	ConcurrencyPolicySelf = "self"
	// ConcurrencyPolicyAllow 完全允许并发，跳过前序活跃会话拦截。
	ConcurrencyPolicyAllow = "allow"
	// ConcurrencyPolicyWorkspace 工作区级严格串行，只要目标工作区存在任意活跃会话即跳过。
	ConcurrencyPolicyWorkspace = "workspace"
)

// NormalizeConcurrencyPolicy 将并发策略归一化为受支持枚举值，空值或未知值回退为 self。
func NormalizeConcurrencyPolicy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ConcurrencyPolicyAllow:
		return ConcurrencyPolicyAllow
	case ConcurrencyPolicyWorkspace:
		return ConcurrencyPolicyWorkspace
	default:
		return ConcurrencyPolicySelf
	}
}

// IsValidConcurrencyPolicy 校验输入并发策略是否合法（允许空串代表使用默认 self）。
func IsValidConcurrencyPolicy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", ConcurrencyPolicySelf, ConcurrencyPolicyAllow, ConcurrencyPolicyWorkspace:
		return true
	default:
		return false
	}
}

type concurrencyBlock struct {
	active *CascadeSummary
	isSelf bool
}

// collectOwnCascadeIDs 汇总本任务名下关联的会话 ID（LastCascadeID 优先，其次为 dispatched/waiting 日志记录）。
func (s *Scheduler) collectOwnCascadeIDs(task db.HostingTask) []string {
	ids := make([]string, 0, 4)
	seen := make(map[string]bool)
	add := func(raw string) {
		cid := strings.TrimSpace(raw)
		if cid != "" && !seen[cid] {
			seen[cid] = true
			ids = append(ids, cid)
		}
	}

	add(task.LastCascadeID)
	if activeLogIDs, err := db.ListActiveHostingRunCascadeIDs(task.ID); err == nil {
		for _, cid := range activeLogIDs {
			add(cid)
		}
	}
	return ids
}

// findConcurrencyBlocker 按任务配置的并发策略检查是否存在阻塞本次派发的活跃会话。
func (s *Scheduler) findConcurrencyBlocker(ctx context.Context, task db.HostingTask) (*concurrencyBlock, error) {
	policy := NormalizeConcurrencyPolicy(task.ConcurrencyPolicy)
	if policy == ConcurrencyPolicyAllow {
		return nil, nil
	}

	summaries, err := s.client.GetAllCascadeTrajectories(ctx)
	if err != nil {
		return nil, err
	}

	ownIDs := s.collectOwnCascadeIDs(task)
	ownSet := make(map[string]bool, len(ownIDs))
	for _, cid := range ownIDs {
		ownSet[cid] = true
	}

	if policy == ConcurrencyPolicySelf {
		for _, cid := range ownIDs {
			summary, ok := summaries[cid]
			if ok && isCascadeSummaryActive(summary) {
				copyItem := summary
				return &concurrencyBlock{active: &copyItem, isSelf: true}, nil
			}
		}
		return nil, nil
	}

	// workspace 策略：只要目标工作区存在任意活跃会话即拦截；若其中包含本任务自身会话则优先归属为 self。
	activeList := findActiveCascadesFromSummaries(summaries, task.WorkspaceURI)
	if len(activeList) == 0 {
		return nil, nil
	}
	for i := range activeList {
		if ownSet[activeList[i].CascadeID] {
			copyItem := activeList[i]
			return &concurrencyBlock{active: &copyItem, isSelf: true}, nil
		}
	}
	copyItem := activeList[0]
	return &concurrencyBlock{active: &copyItem, isSelf: false}, nil
}

// handleConcurrencySkip 记录并发跳过日志并更新任务状态，严禁使用外部会话覆盖 task.LastCascadeID。
func (s *Scheduler) handleConcurrencySkip(
	task *db.HostingTask,
	triggerSource string,
	now, nextRun time.Time,
	blocker *concurrencyBlock,
) {
	activeDetail := blocker.active
	var syncedStatus string
	var msg string
	var nextCascadeID string

	if blocker.isSelf {
		syncedStatus = "running"
		nextCascadeID = activeDetail.CascadeID
		msg = fmt.Sprintf("本任务上一轮会话 (%s) 仍在运行中，本轮自动跳过以避免自身重入", activeDetail.CascadeID)
		if activeDetail.IsWaitingUser {
			syncedStatus = "waiting"
			if activeDetail.WaitingSummary != "" {
				msg = fmt.Sprintf("本任务当前会话 (%s) 正在等待人工确认 (%s)，已同步状态；请在 Antigravity 确认或点击任务右侧「暂停」后再重新派发", activeDetail.CascadeID, activeDetail.WaitingSummary)
			} else {
				msg = fmt.Sprintf("本任务当前会话 (%s) 正在等待人工确认，已同步状态；请在 Antigravity 确认或点击任务右侧「暂停」后再重新派发", activeDetail.CascadeID)
			}
		}
	} else {
		syncedStatus = "skipped"
		nextCascadeID = task.LastCascadeID
		msg = fmt.Sprintf("目标工作区已有其他运行中的会话 (%s)，因已启用工作区串行策略，本轮自动跳过", activeDetail.CascadeID)
		if activeDetail.IsWaitingUser {
			if activeDetail.WaitingSummary != "" {
				msg = fmt.Sprintf("目标工作区已有其他会话 (%s) 正在等待人工确认 (%s)，因已启用工作区串行策略，本轮自动跳过", activeDetail.CascadeID, activeDetail.WaitingSummary)
			} else {
				msg = fmt.Sprintf("目标工作区已有其他会话 (%s) 正在等待人工确认，因已启用工作区串行策略，本轮自动跳过", activeDetail.CascadeID)
			}
		}
	}

	s.logf("⏭️ [悠闲托管] 任务 [%s] %s", task.Name, msg)
	_, _ = db.SaveHostingRunLog(&db.HostingRunLog{
		TaskID:        task.ID,
		TaskName:      task.Name,
		WorkspacePath: task.WorkspacePath,
		CascadeID:     activeDetail.CascadeID,
		TriggerSource: triggerSource,
		Status:        "skipped",
		Message:       msg,
		StartedAt:     now.Format(time.RFC3339),
		FinishedAt:    now.Format(time.RFC3339),
	})

	if triggerSource == "timer" {
		_ = db.UpdateHostingTaskSchedule(task.ID, &nextRun, nil, nextCascadeID, syncedStatus)
		s.notifyUpdated()
		return
	}
	_ = db.UpdateHostingTaskSchedule(task.ID, nil, nil, nextCascadeID, syncedStatus)
	s.notifyUpdatedWith(map[string]any{
		"skipTaskId":  task.ID,
		"skipMessage": msg,
		"skipStatus":  syncedStatus,
		"skipKind":    "concurrency",
	})
}

// resolveStopTargetIDs 仅筛选属于本任务自身且远端仍处于活跃态的会话 ID，防止误中止工作区其他会话。
func (s *Scheduler) resolveStopTargetIDs(ctx context.Context, task *db.HostingTask) []string {
	ownIDs := s.collectOwnCascadeIDs(*task)
	if len(ownIDs) == 0 {
		return nil
	}

	summaries, sumErr := s.client.GetAllCascadeTrajectories(ctx)
	if sumErr != nil {
		if task.LastCascadeID != "" && (task.LastStatus == "running" || task.LastStatus == "waiting") {
			return []string{strings.TrimSpace(task.LastCascadeID)}
		}
		return nil
	}

	targets := make([]string, 0, len(ownIDs))
	for _, cid := range ownIDs {
		if summary, ok := summaries[cid]; ok && isCascadeSummaryActive(summary) {
			targets = append(targets, cid)
		}
	}
	return targets
}
