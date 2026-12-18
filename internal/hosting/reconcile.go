package hosting

import (
	"context"
	"time"

	"antigravity-proxy/internal/db"
)

// SyncRunningTasksNow 立即同步当前所有运行中/等待中任务的远端会话状态。
func (s *Scheduler) SyncRunningTasksNow() {
	tasks, err := db.ListHostingTasks()
	if err != nil {
		return
	}
	s.reconcileRunningTasks(tasks)
}

func (s *Scheduler) reconcileRunningTasks(tasks []db.HostingTask) {
	if s.client == nil || len(tasks) == 0 {
		return
	}
	shouldCheck := false
	for _, t := range tasks {
		if t.LastStatus == "running" || t.LastStatus == "waiting" || t.LastStatus == "skipped" || (t.LastStatus == "success" && t.LastCascadeID != "") {
			shouldCheck = true
			break
		}
	}
	if !shouldCheck {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	summaries, err := s.client.GetAllCascadeTrajectories(ctx)
	if err != nil {
		return
	}

	updated := false
	finishedAt := time.Now().Format(time.RFC3339)
	for _, t := range tasks {
		if t.LastStatus == "running" || t.LastStatus == "waiting" {
			if t.LastCascadeID == "" {
				continue
			}
			summary, ok := summaries[t.LastCascadeID]
			if !ok || !isCascadeSummaryActive(summary) {
				_ = db.UpdateHostingTaskStatus(t.ID, "success")
				_ = db.UpdateHostingRunLogStatus(t.LastCascadeID, "completed", "Antigravity 会话已执行完成", finishedAt)
				s.logf("✅ [悠闲托管] 任务 [%s] 本轮执行已完成 (会话 %s)", t.Name, t.LastCascadeID)
				updated = true
				continue
			}

			if summary.IsWaitingUser {
				if t.LastStatus != "waiting" {
					waitMsg := "Antigravity 会话正在等待人工确认"
					if summary.WaitingSummary != "" {
						waitMsg += ": " + summary.WaitingSummary
					}
					_ = db.UpdateHostingTaskStatus(t.ID, "waiting")
					_ = db.UpdateHostingRunLogStatus(t.LastCascadeID, "waiting", waitMsg, "")
					s.logf("⏸️ [悠闲托管] 任务 [%s] %s (会话 %s)", t.Name, waitMsg, t.LastCascadeID)
					updated = true
				}
				continue
			}

			if t.LastStatus == "waiting" {
				_ = db.UpdateHostingTaskStatus(t.ID, "running")
				_ = db.UpdateHostingRunLogStatus(t.LastCascadeID, "dispatched", "Antigravity 会话已恢复执行", "")
				updated = true
			}
			continue
		}

		// 双向自愈：若之前误判为 success/skipped，但对应会话（或被阻塞的工作区）在 Antigravity 实际仍活跃/等待确认，则纠偏状态
		if t.LastStatus == "success" || t.LastStatus == "skipped" {
			var activeSummary *CascadeSummary
			if t.LastCascadeID != "" {
				if summary, ok := summaries[t.LastCascadeID]; ok && isCascadeSummaryActive(summary) && summary.Status != "CASCADE_RUN_STATUS_CANCELING" {
					copyItem := summary
					activeSummary = &copyItem
				}
			}
			if activeSummary == nil && t.LastStatus == "skipped" {
				if activeList := findActiveCascadesFromSummaries(summaries, t.WorkspaceURI); len(activeList) > 0 && activeList[0].Status != "CASCADE_RUN_STATUS_CANCELING" {
					copyItem := activeList[0]
					activeSummary = &copyItem
				}
			}
			if activeSummary == nil {
				continue
			}

			if activeSummary.IsWaitingUser {
				waitMsg := "Antigravity 会话仍在等待人工确认"
				if activeSummary.WaitingSummary != "" {
					waitMsg += ": " + activeSummary.WaitingSummary
				}
				_ = db.UpdateHostingTaskSchedule(t.ID, nil, nil, activeSummary.CascadeID, "waiting")
				_ = db.UpdateHostingRunLogStatus(activeSummary.CascadeID, "waiting", waitMsg, "")
				s.logf("⏸️ [悠闲托管] 任务 [%s] 检测到会话 %s 仍在等待确认，已自动同步状态", t.Name, activeSummary.CascadeID)
			} else {
				_ = db.UpdateHostingTaskSchedule(t.ID, nil, nil, activeSummary.CascadeID, "running")
				_ = db.UpdateHostingRunLogStatus(activeSummary.CascadeID, "dispatched", "Antigravity 会话仍在执行中", "")
				s.logf("🔄 [悠闲托管] 任务 [%s] 检测到会话 %s 仍在执行中，已自动同步状态", t.Name, activeSummary.CascadeID)
			}
			updated = true
		}
	}
	if updated {
		s.notifyUpdated()
	}
}
