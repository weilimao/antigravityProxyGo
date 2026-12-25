package benchmark

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"antigravity-proxy/internal/db"
)

const (
	benchmarkMaxConcurrency = 4
	defaultProbePrompt      = "Hi"
	minProbeTimeout         = 5 * time.Second
	defaultProbeTimeout     = 30 * time.Second
)

// DiffAddedModels 计算保存配置后相对旧配置新增的模型清单（去空、去重、保序）。
// 返回值恒为非 nil 切片，便于直接用于 JSON 序列化。
func DiffAddedModels(oldModels, newModels []string) []string {
	oldSet := make(map[string]struct{}, len(oldModels))
	for _, m := range oldModels {
		m = strings.TrimSpace(m)
		if m != "" {
			oldSet[m] = struct{}{}
		}
	}

	seen := make(map[string]struct{}, len(newModels))
	added := make([]string, 0)
	for _, m := range newModels {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if _, existed := oldSet[m]; existed {
			continue
		}
		if _, dup := seen[m]; dup {
			continue
		}
		seen[m] = struct{}{}
		added = append(added, m)
	}
	return added
}

func normalizeProbePrompt(prompt string) string {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return defaultProbePrompt
	}
	return prompt
}

func normalizeProbeTimeout(timeoutMs int) time.Duration {
	timeout := time.Duration(timeoutMs) * time.Millisecond
	if timeout < minProbeTimeout {
		return defaultProbeTimeout
	}
	return timeout
}

// claimPending 原子性地去重并认领尚未处于探测中的模型集合。
// 返回本次实际认领成功的模型清单，调用方必须负责逐项调用 releasePending 归还。
func (s *Scheduler) claimPending(models []string) []string {
	s.testingMu.Lock()
	defer s.testingMu.Unlock()

	if s.pendingCounts == nil {
		s.pendingCounts = make(map[string]int, len(models))
	}

	seen := make(map[string]struct{}, len(models))
	claimed := make([]string, 0, len(models))
	for _, m := range models {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if _, dup := seen[m]; dup {
			continue
		}
		seen[m] = struct{}{}
		if s.pendingCounts[m] > 0 {
			continue
		}
		s.pendingCounts[m] = 1
		claimed = append(claimed, m)
	}
	return claimed
}

// releasePending 归还单个模型的在测标记，仅移除当前模型，绝不误清其他并发批次。
func (s *Scheduler) releasePending(model string) {
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	s.testingMu.Lock()
	defer s.testingMu.Unlock()

	if s.pendingCounts == nil {
		return
	}
	if cnt := s.pendingCounts[model]; cnt > 1 {
		s.pendingCounts[model] = cnt - 1
	} else {
		delete(s.pendingCounts, model)
	}
}

// PendingModels 返回当前正在等待或探测中的模型列表（按字典序稳定排序）。
func (s *Scheduler) PendingModels() []string {
	s.testingMu.Lock()
	defer s.testingMu.Unlock()

	out := make([]string, 0, len(s.pendingCounts))
	for m, cnt := range s.pendingCounts {
		if cnt > 0 {
			out = append(out, m)
		}
	}
	sort.Strings(out)
	return out
}

// TouchLastRunIfZero 仅在 lastRun 尚为零值时初始化为当前时刻。
// 用于配置保存但只跑增量测速时防止 15s 节拍 maybeRun 立即误触发全量重测，
// 同时完整保留既有的定时测速倒计时节奏。
func (s *Scheduler) TouchLastRunIfZero() {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	if s.lastRun.IsZero() {
		s.lastRun = time.Now()
	}
}

// isModelStillConfigured 校验模型在探测完成落库时是否仍属于当前配置，
// 防止用户在探测中途移除该模型后又被异步回写僵尸记录。
func (s *Scheduler) isModelStillConfigured(model string) bool {
	if s.settings == nil {
		return true
	}
	cfg := s.settings.GetBenchmarkConfig()
	for _, m := range cfg.Models {
		if m == model {
			return true
		}
	}
	return false
}

// RunModelsNow 针对指定模型子集立即发起独立并发探测（异步执行）。
// 设计要点:
//  1. 不受全局 s.running 守卫阻塞，且拥有独立并发槽，避免被后台全量轮询中的慢/超时旧模型队头阻塞；
//  2. 在返回前同步完成 claimPending 占位，使调用方紧接着读取 PendingModels() 无竞态；
//  3. 不覆盖已有的 s.lastRun，保持既有定时全量测速周期稳定。
func (s *Scheduler) RunModelsNow(models []string) {
	claimed := s.claimPending(models)
	if len(claimed) == 0 {
		return
	}
	go s.probeModelsBatch(claimed)
}

// probeModelsBatch 并发探测已认领的模型子集，单模型完成即落库并推送前端。
func (s *Scheduler) probeModelsBatch(models []string) {
	onces := make([]sync.Once, len(models))
	defer func() {
		for i, m := range models {
			onces[i].Do(func() { s.releasePending(m) })
		}
		if r := recover(); r != nil {
			if s.addLog != nil {
				s.addLog(fmt.Sprintf("⚠️ [测速] 增量模型测速异常: %v", r))
			}
			s.EmitResults()
		}
	}()

	// 立即广播最新待测名单，让新增模型卡片即时进入「测速中...」
	s.EmitResults()

	prompt := defaultProbePrompt
	timeout := defaultProbeTimeout
	if s.settings != nil {
		cfg := s.settings.GetBenchmarkConfig()
		prompt = normalizeProbePrompt(cfg.Prompt)
		timeout = normalizeProbeTimeout(cfg.TimeoutMs)
	}

	sem := make(chan struct{}, benchmarkMaxConcurrency)
	var wg sync.WaitGroup
	for i, model := range models {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, m string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				onces[idx].Do(func() { s.releasePending(m) })
				if r := recover(); r != nil && s.addLog != nil {
					s.addLog(fmt.Sprintf("⚠️ [测速] 增量探测模型异常 %s: %v", m, r))
				}
			}()

			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			res := s.probeModel(ctx, m, prompt)
			if res.TestedAt == "" {
				res.TestedAt = time.Now().Format(time.RFC3339)
			}
			if s.isModelStillConfigured(m) {
				_ = db.UpsertBenchmarkResult(&res)
			}
			onces[idx].Do(func() { s.releasePending(m) })
			s.EmitResults()
		}(i, model)
	}
	wg.Wait()
}
