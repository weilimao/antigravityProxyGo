package hosting

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"antigravity-proxy/internal/db"
)

// Scheduler 负责「悠闲托管」定时任务的周期调度、工作区并发防重、前置脚本门禁、派发与完成状态跟踪。
type Scheduler struct {
	client          *HubClient
	preScriptRunner PreScriptRunner
	addLog          func(string)
	emitEvent       func(string, any)

	ticker      *time.Ticker
	quit        chan struct{}
	stopOnce    sync.Once
	wg          sync.WaitGroup
	runningMu   sync.Mutex
	runningJobs map[int64]bool
}

// NewScheduler 创建悠闲托管调度器。
func NewScheduler(client *HubClient, addLog func(string), emitEvent func(string, any)) *Scheduler {
	return &Scheduler{
		client:          client,
		preScriptRunner: NewGojaPreScriptRunner(nil, defaultPreScriptTimeout),
		addLog:          addLog,
		emitEvent:       emitEvent,
		quit:            make(chan struct{}),
		runningJobs:     make(map[int64]bool),
	}
}

// SetPreScriptRunner 注入自定义前置脚本执行器（用于测试替身或定制策略）。
func (s *Scheduler) SetPreScriptRunner(runner PreScriptRunner) {
	if runner != nil {
		s.preScriptRunner = runner
	}
}

// TestPreScript 供界面编辑弹窗试运行前置 JS 脚本，不影响正式调度状态与数据库。
func (s *Scheduler) TestPreScript(ctx context.Context, script string, input PreScriptContext) PreScriptResult {
	if s.preScriptRunner == nil {
		s.preScriptRunner = NewGojaPreScriptRunner(nil, defaultPreScriptTimeout)
	}
	return s.preScriptRunner.Run(ctx, script, input)
}

func (s *Scheduler) logf(format string, args ...any) {
	if s.addLog != nil {
		s.addLog(fmt.Sprintf(format, args...))
	}
}

func (s *Scheduler) notifyUpdated() {
	s.notifyUpdatedWith(nil)
}

func (s *Scheduler) notifyUpdatedWith(extra map[string]any) {
	if s.emitEvent != nil {
		payload := map[string]any{"ts": time.Now().UnixMilli()}
		for k, v := range extra {
			payload[k] = v
		}
		s.emitEvent("hosting:updated", payload)
	}
}

// ComputeNextRunTime 根据调度模式计算下一次触发时刻。
func ComputeNextRunTime(scheduleType string, intervalSeconds int, dailyTime string, from time.Time) time.Time {
	if scheduleType == "daily" {
		hour, minute := 2, 0
		parts := strings.Split(strings.TrimSpace(dailyTime), ":")
		if len(parts) == 2 {
			if h, err := strconv.Atoi(parts[0]); err == nil && h >= 0 && h <= 23 {
				hour = h
			}
			if m, err := strconv.Atoi(parts[1]); err == nil && m >= 0 && m <= 59 {
				minute = m
			}
		}
		loc := from.Location()
		candidate := time.Date(from.Year(), from.Month(), from.Day(), hour, minute, 0, 0, loc)
		if !candidate.After(from) {
			candidate = candidate.AddDate(0, 0, 1)
		}
		return candidate
	}

	if intervalSeconds < 60 {
		intervalSeconds = 60
	}
	return from.Add(time.Duration(intervalSeconds) * time.Second)
}

// Start 启动后台定时巡检协程（每 15 秒扫描到期任务及跟踪运行中会话状态）。
func (s *Scheduler) Start() {
	s.ticker = time.NewTicker(15 * time.Second)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.logf("☕ [悠闲托管] 定时托管调度器已启动")
		for {
			select {
			case <-s.ticker.C:
				s.tick()
			case <-s.quit:
				return
			}
		}
	}()
}

// Stop 安全停止调度器并等待在途派发协程退出。
func (s *Scheduler) Stop() {
	s.stopOnce.Do(func() {
		if s.ticker != nil {
			s.ticker.Stop()
		}
		close(s.quit)
	})
	s.wg.Wait()
	s.logf("☕ [悠闲托管] 定时托管调度器已安全停止")
}

// RunTaskNow 手动立即触发一次指定任务派发。
func (s *Scheduler) RunTaskNow(taskID int64) error {
	task, err := db.GetHostingTask(taskID)
	if err != nil {
		return err
	}
	if task == nil {
		return fmt.Errorf("托管任务不存在 (ID=%d)", taskID)
	}

	s.runningMu.Lock()
	if s.runningJobs[task.ID] {
		s.runningMu.Unlock()
		return fmt.Errorf("任务 [%s] 正在派发中，请勿重复触发", task.Name)
	}
	s.runningJobs[task.ID] = true
	s.runningMu.Unlock()

	s.wg.Add(1)
	go func(t db.HostingTask) {
		defer s.wg.Done()
		defer func() {
			s.runningMu.Lock()
			delete(s.runningJobs, t.ID)
			s.runningMu.Unlock()
		}()
		s.executeTask(t, "manual")
	}(*task)

	return nil
}

func (s *Scheduler) tick() {
	tasks, err := db.ListHostingTasks()
	if err != nil {
		return
	}

	s.reconcileRunningTasks(tasks)

	now := time.Now()
	for _, task := range tasks {
		if !task.Enabled {
			continue
		}
		if task.NextRunTime == nil {
			next := ComputeNextRunTime(task.ScheduleType, task.IntervalSeconds, task.DailyTime, now)
			_ = db.UpdateHostingTaskSchedule(task.ID, &next, nil, task.LastCascadeID, task.LastStatus)
			continue
		}
		if now.Before(*task.NextRunTime) {
			continue
		}

		s.runningMu.Lock()
		if s.runningJobs[task.ID] {
			s.runningMu.Unlock()
			continue
		}
		s.runningJobs[task.ID] = true
		s.runningMu.Unlock()

		s.wg.Add(1)
		go func(t db.HostingTask) {
			defer s.wg.Done()
			defer func() {
				s.runningMu.Lock()
				delete(s.runningJobs, t.ID)
				s.runningMu.Unlock()
			}()
			s.executeTask(t, "timer")
		}(task)
	}
}

// StopTaskRun 暂停/中止任务当前正在运行或等待交互的会话（保留定时调度规则本身）。
func (s *Scheduler) StopTaskRun(taskID int64) (int, error) {
	task, err := db.GetHostingTask(taskID)
	if err != nil {
		return 0, err
	}
	if task == nil {
		return 0, fmt.Errorf("托管任务不存在 (ID=%d)", taskID)
	}
	if s.client == nil {
		return 0, fmt.Errorf("Hub 客户端未初始化")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	targetIDs := make([]string, 0, 2)
	seen := make(map[string]bool)
	addTarget := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			targetIDs = append(targetIDs, id)
		}
	}

	if activeList, listErr := s.client.FindActiveCascadesInWorkspace(ctx, task.WorkspaceURI); listErr == nil {
		for _, item := range activeList {
			addTarget(item.CascadeID)
		}
	}
	// 若 LastCascadeID 处于活跃态但未在工作区列表中命中，仍尝试精准取消
	if task.LastCascadeID != "" && (task.LastStatus == "running" || task.LastStatus == "waiting") {
		if summaries, sumErr := s.client.GetAllCascadeTrajectories(ctx); sumErr == nil {
			if summary, ok := summaries[task.LastCascadeID]; ok && isCascadeActiveStatus(summary.Status) {
				addTarget(task.LastCascadeID)
			}
		} else {
			addTarget(task.LastCascadeID)
		}
	}

	stoppedCount := 0
	var lastCancelErr error
	nowStr := time.Now().Format(time.RFC3339)
	for _, cid := range targetIDs {
		if err := s.client.CancelCascade(ctx, cid); err != nil {
			lastCancelErr = err
			continue
		}
		stoppedCount++
		_ = db.UpdateHostingRunLogStatus(cid, "paused", "已手动暂停本次任务执行", nowStr)
	}

	if stoppedCount == 0 && len(targetIDs) > 0 && lastCancelErr != nil {
		return 0, lastCancelErr
	}

	if task.LastStatus == "running" || task.LastStatus == "waiting" || task.LastStatus == "skipped" || stoppedCount > 0 {
		_ = db.UpdateHostingTaskStatus(task.ID, "paused")
		if task.LastCascadeID != "" {
			_ = db.UpdateHostingRunLogStatus(task.LastCascadeID, "paused", "已手动暂停本次任务执行", nowStr)
		}
	}

	if stoppedCount > 0 {
		s.logf("⏸️ [悠闲托管] 任务 [%s] 已暂停本次执行 (已中止 %d 个活跃会话)", task.Name, stoppedCount)
	} else {
		s.logf("⏸️ [悠闲托管] 任务 [%s] 已将本次状态重置为已暂停（未发现仍在运行中的远端会话）", task.Name)
	}
	s.notifyUpdated()
	return stoppedCount, nil
}

// FocusTaskCascade 获取任务关联会话详情并尝试前置打开对应的 Antigravity 工作区窗口。
func (s *Scheduler) FocusTaskCascade(taskID int64) (*FocusResult, error) {
	task, err := db.GetHostingTask(taskID)
	if err != nil {
		return nil, err
	}
	if task == nil {
		return nil, fmt.Errorf("托管任务不存在 (ID=%d)", taskID)
	}
	if s.client == nil {
		return nil, fmt.Errorf("Hub 客户端未初始化")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	return s.client.InspectAndFocusWorkspace(ctx, task.WorkspaceURI, task.WorkspacePath, task.LastCascadeID)
}

func (s *Scheduler) executeTask(task db.HostingTask, triggerSource string) {
	now := time.Now()
	nextRun := ComputeNextRunTime(task.ScheduleType, task.IntervalSeconds, task.DailyTime, now)

	if s.client == nil {
		errMsg := "Hub 客户端未初始化"
		s.recordFailure(&task, nextRun, now, triggerSource, "", errMsg)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 防并发碰撞：若目标工作区已有正在执行的 Cascade 会话，自动跳过本轮定时器派发（手动触发同步真实状态并提示原因）
	activeDetail, busyErr := s.client.FindActiveCascadeDetailInWorkspace(ctx, task.WorkspaceURI)
	if busyErr == nil && activeDetail != nil {
		syncedStatus := "running"
		msg := fmt.Sprintf("目标工作区已有运行中的会话 (%s)，本轮自动跳过以避免并发冲突", activeDetail.CascadeID)
		if activeDetail.IsWaitingUser {
			syncedStatus = "waiting"
			if activeDetail.WaitingSummary != "" {
				msg = fmt.Sprintf("目标工作区当前会话 (%s) 正在等待人工确认 (%s)，已同步状态；请在 Antigravity 确认或点击任务右侧「暂停」后再重新派发", activeDetail.CascadeID, activeDetail.WaitingSummary)
			} else {
				msg = fmt.Sprintf("目标工作区当前会话 (%s) 正在等待人工确认，已同步状态；请在 Antigravity 确认或点击任务右侧「暂停」后再重新派发", activeDetail.CascadeID)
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
			if activeDetail.CascadeID != "" && activeDetail.CascadeID != task.LastCascadeID {
				_ = db.UpdateHostingTaskSchedule(task.ID, nil, nil, activeDetail.CascadeID, syncedStatus)
			}
			_ = db.UpdateHostingTaskSchedule(task.ID, &nextRun, nil, activeDetail.CascadeID, syncedStatus)
			s.notifyUpdated()
		} else {
			_ = db.UpdateHostingTaskSchedule(task.ID, nil, nil, activeDetail.CascadeID, syncedStatus)
			s.notifyUpdatedWith(map[string]any{
				"skipTaskId":  task.ID,
				"skipMessage": msg,
				"skipStatus":  syncedStatus,
			})
		}
		return
	}

	effectivePrompt := task.Prompt
	injectedLen := 0
	if task.PreScriptEnabled {
		ok, scriptRes := s.evaluatePreScriptGate(ctx, &task, triggerSource, now, nextRun)
		if !ok {
			return
		}
		if task.PreScriptInjectResult {
			effectivePrompt = BuildPromptWithPreScriptResult(task.Prompt, scriptRes)
			injectedLen = len([]rune(strings.TrimSpace(scriptRes.OutputText)))
		}
	}

	cascadeID, err := s.client.DispatchGoalTask(ctx, task.WorkspaceURI, effectivePrompt, task.ModelID, task.EnableGoal)
	if err != nil {
		s.recordFailure(&task, nextRun, now, triggerSource, cascadeID, err.Error())
		return
	}

	goalTag := "普通模式"
	if task.EnableGoal {
		goalTag = "/goal 托管模式"
	}
	msg := fmt.Sprintf("已成功向工作区 [%s] 派发 %s 任务 (会话 %s)", task.WorkspacePath, goalTag, cascadeID)
	if injectedLen > 0 {
		msg += fmt.Sprintf("（已附带前置脚本返回结果 %d 字符）", injectedLen)
	}
	s.logf("☕ [悠闲托管] 任务 [%s] %s", task.Name, msg)

	_, _ = db.SaveHostingRunLog(&db.HostingRunLog{
		TaskID:        task.ID,
		TaskName:      task.Name,
		WorkspacePath: task.WorkspacePath,
		CascadeID:     cascadeID,
		TriggerSource: triggerSource,
		Status:        "dispatched",
		Message:       msg,
		StartedAt:     now.Format(time.RFC3339),
	})

	if triggerSource == "timer" {
		_ = db.UpdateHostingTaskSchedule(task.ID, &nextRun, &now, cascadeID, "running")
	} else {
		_ = db.UpdateHostingTaskSchedule(task.ID, nil, &now, cascadeID, "running")
	}
	s.notifyUpdated()
}

func (s *Scheduler) recordFailure(task *db.HostingTask, nextRun, now time.Time, triggerSource, cascadeID, errMsg string) {
	s.logf("❌ [悠闲托管] 任务 [%s] 派发失败: %s", task.Name, errMsg)
	_, _ = db.SaveHostingRunLog(&db.HostingRunLog{
		TaskID:        task.ID,
		TaskName:      task.Name,
		WorkspacePath: task.WorkspacePath,
		CascadeID:     cascadeID,
		TriggerSource: triggerSource,
		Status:        "failed",
		Message:       errMsg,
		StartedAt:     now.Format(time.RFC3339),
		FinishedAt:    now.Format(time.RFC3339),
	})
	if triggerSource == "timer" {
		_ = db.UpdateHostingTaskSchedule(task.ID, &nextRun, &now, cascadeID, "failed")
	} else {
		_ = db.UpdateHostingTaskSchedule(task.ID, nil, &now, cascadeID, "failed")
	}
	s.notifyUpdated()
}

func (s *Scheduler) evaluatePreScriptGate(
	ctx context.Context,
	task *db.HostingTask,
	triggerSource string,
	now, nextRun time.Time,
) (bool, PreScriptResult) {
	if s.preScriptRunner == nil {
		s.preScriptRunner = NewGojaPreScriptRunner(nil, defaultPreScriptTimeout)
	}
	lastRunStr := ""
	if task.LastRunTime != nil {
		lastRunStr = task.LastRunTime.Format(time.RFC3339)
	}
	res := s.preScriptRunner.Run(ctx, task.PreScript, PreScriptContext{
		TaskID:        task.ID,
		TaskName:      task.Name,
		WorkspaceURI:  task.WorkspaceURI,
		WorkspacePath: task.WorkspacePath,
		TriggerSource: triggerSource,
		Prompt:        task.Prompt,
		LastStatus:    task.LastStatus,
		LastCascadeID: task.LastCascadeID,
		LastRunTime:   lastRunStr,
	})

	if res.Error != "" {
		errMsg := fmt.Sprintf("前置脚本执行失败: %s", res.Error)
		if len(res.Logs) > 0 {
			errMsg += fmt.Sprintf(" (日志: %s)", strings.Join(res.Logs, " | "))
		}
		s.recordFailure(task, nextRun, now, triggerSource, task.LastCascadeID, errMsg)
		return false, res
	}

	if !res.Proceed {
		msg := "前置脚本校验未放行，跳过本轮派发"
		if res.Reason != "" {
			msg = fmt.Sprintf("前置脚本跳过本轮派发: %s", res.Reason)
		}
		if len(res.Logs) > 0 {
			msg += fmt.Sprintf(" | 日志: %s", strings.Join(res.Logs, " ; "))
		}
		s.logf("⏭️ [悠闲托管] 任务 [%s] %s", task.Name, msg)
		_, _ = db.SaveHostingRunLog(&db.HostingRunLog{
			TaskID:        task.ID,
			TaskName:      task.Name,
			WorkspacePath: task.WorkspacePath,
			TriggerSource: triggerSource,
			Status:        "skipped",
			Message:       msg,
			StartedAt:     now.Format(time.RFC3339),
			FinishedAt:    time.Now().Format(time.RFC3339),
		})
		if triggerSource == "timer" {
			_ = db.UpdateHostingTaskSchedule(task.ID, &nextRun, nil, task.LastCascadeID, "skipped")
			s.notifyUpdated()
		} else {
			_ = db.UpdateHostingTaskSchedule(task.ID, nil, nil, task.LastCascadeID, "skipped")
			s.notifyUpdatedWith(map[string]any{
				"skipTaskId":  task.ID,
				"skipMessage": msg,
				"skipStatus":  "skipped",
				"skipKind":    "prescript",
			})
		}
		return false, res
	}

	if len(res.Logs) > 0 || res.Reason != "" {
		extra := res.Reason
		if len(res.Logs) > 0 {
			if extra != "" {
				extra += " | "
			}
			extra += strings.Join(res.Logs, " ; ")
		}
		s.logf("🧪 [悠闲托管] 任务 [%s] 前置脚本返回 true 放行 (%dms): %s", task.Name, res.DurationMs, extra)
	}
	return true, res
}
