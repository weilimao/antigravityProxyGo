package conversations

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

func (s *Service) lookupCachedItems(source ClientSource, ids []string) map[string]ConversationItem {
	s.cacheMu.RLock()
	snap := s.cachedSnaps[source]
	s.cacheMu.RUnlock()

	found := make(map[string]ConversationItem, len(ids))
	if snap == nil {
		return found
	}
	want := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		want[id] = struct{}{}
	}
	for _, item := range snap.items {
		if _, ok := want[item.ID]; ok {
			found[item.ID] = item
		}
	}
	return found
}

func (s *Service) evictFromCache(source ClientSource, deletedIDs []string) {
	if len(deletedIDs) == 0 {
		return
	}
	removed := make(map[string]struct{}, len(deletedIDs))
	for _, id := range deletedIDs {
		removed[id] = struct{}{}
	}

	s.cacheMu.Lock()
	snap := s.cachedSnaps[source]
	if snap != nil {
		remaining := make([]ConversationItem, 0, len(snap.items))
		for _, item := range snap.items {
			if _, drop := removed[item.ID]; !drop {
				remaining = append(remaining, item)
			}
		}
		updated := *snap
		updated.items = remaining
		updated.projects = rebuildProjectSummaries(updated.baseProjects, remaining)
		s.cachedSnaps[source] = &updated
	}
	s.cacheMu.Unlock()

	if source == SourceIDE {
		s.evictIDEMetaCache(deletedIDs)
	}
}

func (s *Service) updateArchivedInCache(source ClientSource, updatedIDs []string, archived bool) {
	if len(updatedIDs) == 0 {
		return
	}
	target := make(map[string]struct{}, len(updatedIDs))
	for _, id := range updatedIDs {
		target[id] = struct{}{}
	}

	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	snap := s.cachedSnaps[source]
	if snap == nil {
		return
	}
	nextItems := make([]ConversationItem, len(snap.items))
	copy(nextItems, snap.items)
	for i := range nextItems {
		if _, ok := target[nextItems[i].ID]; ok {
			nextItems[i].Archived = archived
		}
	}
	updated := *snap
	updated.items = nextItems
	s.cachedSnaps[source] = &updated
}

func waitWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Delete 执行单条永久删除：App 端走官方 RPC（带运行态保护），IDE/CLI 端走官方 agy conversations clean。
func (s *Service) Delete(ctx context.Context, req DeleteRequest) (*DeleteResult, error) {
	id := strings.TrimSpace(req.ConversationID)
	if id == "" {
		return nil, fmt.Errorf("会话 ID 不能为空")
	}
	source := NormalizeClientSource(string(req.Source))
	if source != SourceApp {
		return s.deleteLocalSingle(ctx, source, id)
	}
	if s.hub == nil {
		return nil, fmt.Errorf("Hub 客户端未初始化")
	}
	inst, err := s.hub.DiscoverHub(ctx)
	if err != nil {
		return nil, err
	}

	cached := s.lookupCachedItems(SourceApp, []string{id})
	item, hasCached := cached[id]
	if hasCached && item.IsRunning {
		if !req.CancelRunning {
			return nil, fmt.Errorf("该会话正在运行中，请先中止会话或勾选「先中止再删除」")
		}
		if err := s.hub.CancelCascade(ctx, id); err != nil {
			return nil, fmt.Errorf("中止运行中会话失败: %w", err)
		}
		if err := waitWithContext(ctx, s.cancelWaitDur); err != nil {
			return nil, err
		}
	}

	freed := item.SizeBytes
	if !hasCached {
		freed = s.conversationDiskBytes(id)
	}

	if err := s.deleteConversationRPC(ctx, inst, id); err != nil {
		return nil, err
	}
	s.evictFromCache(SourceApp, []string{id})

	return &DeleteResult{
		ConversationID: id,
		FreedBytes:     freed,
	}, nil
}

func (s *Service) deleteLocalSingle(ctx context.Context, source ClientSource, id string) (*DeleteResult, error) {
	if err := ValidateSafeConversationID(id); err != nil {
		return nil, err
	}
	if s.localCleaner == nil || !s.localCleaner.Available() {
		return nil, fmt.Errorf("未检测到官方 agy 命令行工具，无法安全删除 %s 本地会话", SourceDisplayLabel(source))
	}

	cached := s.lookupCachedItems(source, []string{id})
	item, hasCached := cached[id]
	freed := item.SizeBytes
	if !hasCached {
		freed = s.conversationDiskBytesForSource(source, id)
	}

	if err := s.localCleaner.Clean(ctx, AppDataDirName(source), []string{id}); err != nil {
		return nil, err
	}
	s.evictFromCache(source, []string{id})

	return &DeleteResult{
		ConversationID: id,
		FreedBytes:     freed,
	}, nil
}

// BatchDelete 执行批量永久删除：App 端 4 并发调用官方 RPC，IDE/CLI 端分批调用官方 agy clean 并在部分失败时逐条精确归因。
func (s *Service) BatchDelete(ctx context.Context, req BatchDeleteRequest) (*BatchDeleteResult, error) {
	source := NormalizeClientSource(string(req.Source))
	uniqueIDs := make([]string, 0, len(req.ConversationIDs))
	seen := make(map[string]struct{}, len(req.ConversationIDs))
	for _, raw := range req.ConversationIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return nil, fmt.Errorf("请至少选择一条待删除会话")
	}

	if source != SourceApp {
		return s.batchDeleteLocal(ctx, source, uniqueIDs)
	}
	if s.hub == nil {
		return nil, fmt.Errorf("Hub 客户端未初始化")
	}

	inst, err := s.hub.DiscoverHub(ctx)
	if err != nil {
		return nil, err
	}

	cachedMap := s.lookupCachedItems(SourceApp, uniqueIDs)
	res := &BatchDeleteResult{
		DeletedIDs:   make([]string, 0, len(uniqueIDs)),
		SkippedItems: make([]BatchDeleteSkipped, 0),
		FailedItems:  make([]BatchDeleteFailure, 0),
	}

	type deleteJob struct {
		id        string
		title     string
		isRunning bool
		sizeBytes int64
	}
	jobs := make([]deleteJob, 0, len(uniqueIDs))
	for _, id := range uniqueIDs {
		item, ok := cachedMap[id]
		if ok && item.IsRunning && !req.CancelRunning {
			res.SkippedItems = append(res.SkippedItems, BatchDeleteSkipped{
				ID:     id,
				Title:  item.DisplayTitle,
				Reason: "会话正在运行中，已自动跳过",
			})
			continue
		}
		if ok && item.Pinned && req.SkipPinned {
			res.SkippedItems = append(res.SkippedItems, BatchDeleteSkipped{
				ID:     id,
				Title:  item.DisplayTitle,
				Reason: "置顶会话，已按防护策略跳过",
			})
			continue
		}
		sizeBytes := item.SizeBytes
		if !ok {
			sizeBytes = s.conversationDiskBytes(id)
		}
		jobs = append(jobs, deleteJob{
			id:        id,
			title:     item.DisplayTitle,
			isRunning: ok && item.IsRunning,
			sizeBytes: sizeBytes,
		})
	}

	if len(jobs) == 0 {
		return res, nil
	}

	workers := s.maxDeleteWorkers
	if workers <= 0 {
		workers = defaultDeleteConcurrency
	}
	if workers > len(jobs) {
		workers = len(jobs)
	}

	jobCh := make(chan deleteJob, len(jobs))
	for _, j := range jobs {
		jobCh <- j
	}
	close(jobCh)

	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for job := range jobCh {
				if job.isRunning && req.CancelRunning {
					if err := s.hub.CancelCascade(ctx, job.id); err != nil {
						mu.Lock()
						res.FailedItems = append(res.FailedItems, BatchDeleteFailure{
							ID:    job.id,
							Title: job.title,
							Error: fmt.Sprintf("中止运行中会话失败: %v", err),
						})
						mu.Unlock()
						continue
					}
					if err := waitWithContext(ctx, s.cancelWaitDur); err != nil {
						mu.Lock()
						res.FailedItems = append(res.FailedItems, BatchDeleteFailure{
							ID:    job.id,
							Title: job.title,
							Error: err.Error(),
						})
						mu.Unlock()
						continue
					}
				}

				if err := s.deleteConversationRPC(ctx, inst, job.id); err != nil {
					mu.Lock()
					res.FailedItems = append(res.FailedItems, BatchDeleteFailure{
						ID:    job.id,
						Title: job.title,
						Error: err.Error(),
					})
					mu.Unlock()
					continue
				}

				mu.Lock()
				res.DeletedIDs = append(res.DeletedIDs, job.id)
				res.FreedBytes += job.sizeBytes
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	s.evictFromCache(SourceApp, res.DeletedIDs)
	return res, nil
}

func (s *Service) batchDeleteLocal(ctx context.Context, source ClientSource, uniqueIDs []string) (*BatchDeleteResult, error) {
	if s.localCleaner == nil || !s.localCleaner.Available() {
		return nil, fmt.Errorf("未检测到官方 agy 命令行工具，无法安全删除 %s 本地会话", SourceDisplayLabel(source))
	}

	cachedMap := s.lookupCachedItems(source, uniqueIDs)
	res := &BatchDeleteResult{
		DeletedIDs:   make([]string, 0, len(uniqueIDs)),
		SkippedItems: make([]BatchDeleteSkipped, 0),
		FailedItems:  make([]BatchDeleteFailure, 0),
	}

	type localJob struct {
		id        string
		title     string
		sizeBytes int64
	}
	validJobs := make([]localJob, 0, len(uniqueIDs))
	for _, id := range uniqueIDs {
		item, ok := cachedMap[id]
		if err := ValidateSafeConversationID(id); err != nil {
			res.FailedItems = append(res.FailedItems, BatchDeleteFailure{
				ID:    id,
				Title: item.DisplayTitle,
				Error: err.Error(),
			})
			continue
		}
		sz := item.SizeBytes
		if !ok {
			sz = s.conversationDiskBytesForSource(source, id)
		}
		validJobs = append(validJobs, localJob{
			id:        id,
			title:     item.DisplayTitle,
			sizeBytes: sz,
		})
	}

	appDataDir := AppDataDirName(source)
	for start := 0; start < len(validJobs); start += localCleanBatchChunkSize {
		end := start + localCleanBatchChunkSize
		if end > len(validJobs) {
			end = len(validJobs)
		}
		chunk := validJobs[start:end]
		chunkIDs := make([]string, len(chunk))
		for i, j := range chunk {
			chunkIDs[i] = j.id
		}

		if err := s.localCleaner.Clean(ctx, appDataDir, chunkIDs); err == nil {
			for _, j := range chunk {
				res.DeletedIDs = append(res.DeletedIDs, j.id)
				res.FreedBytes += j.sizeBytes
			}
			continue
		} else if len(chunk) == 1 {
			res.FailedItems = append(res.FailedItems, BatchDeleteFailure{
				ID:    chunk[0].id,
				Title: chunk[0].title,
				Error: err.Error(),
			})
			continue
		}

		// 多条批删除失败时自动降级逐条执行，精准区分成功与失败项
		for _, j := range chunk {
			if ctx.Err() != nil {
				res.FailedItems = append(res.FailedItems, BatchDeleteFailure{
					ID:    j.id,
					Title: j.title,
					Error: ctx.Err().Error(),
				})
				continue
			}
			if err := s.localCleaner.Clean(ctx, appDataDir, []string{j.id}); err != nil {
				res.FailedItems = append(res.FailedItems, BatchDeleteFailure{
					ID:    j.id,
					Title: j.title,
					Error: err.Error(),
				})
				continue
			}
			res.DeletedIDs = append(res.DeletedIDs, j.id)
			res.FreedBytes += j.sizeBytes
		}
	}

	s.evictFromCache(source, res.DeletedIDs)
	return res, nil
}

// SetArchived 对单条或批量会话执行归档/取消归档（仅 Antigravity App 支持），并原地同步内存快照。
func (s *Service) SetArchived(ctx context.Context, req ArchiveRequest) (*ArchiveResult, error) {
	source := NormalizeClientSource(string(req.Source))
	if source != SourceApp {
		return nil, fmt.Errorf("%s 本地会话库不支持归档操作，仅 Antigravity App 支持归档", SourceDisplayLabel(source))
	}
	if s.hub == nil {
		return nil, fmt.Errorf("Hub 客户端未初始化")
	}

	rawIDs := make([]string, 0, len(req.ConversationIDs)+1)
	if strings.TrimSpace(req.ConversationID) != "" {
		rawIDs = append(rawIDs, req.ConversationID)
	}
	rawIDs = append(rawIDs, req.ConversationIDs...)

	uniqueIDs := make([]string, 0, len(rawIDs))
	seen := make(map[string]struct{}, len(rawIDs))
	for _, raw := range rawIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return nil, fmt.Errorf("请至少选择一条目标会话")
	}

	inst, err := s.hub.DiscoverHub(ctx)
	if err != nil {
		return nil, err
	}

	cachedMap := s.lookupCachedItems(SourceApp, uniqueIDs)
	res := &ArchiveResult{
		UpdatedIDs:  make([]string, 0, len(uniqueIDs)),
		FailedItems: make([]BatchDeleteFailure, 0),
	}

	workers := s.maxDeleteWorkers
	if workers <= 0 {
		workers = defaultDeleteConcurrency
	}
	if workers > len(uniqueIDs) {
		workers = len(uniqueIDs)
	}

	idCh := make(chan string, len(uniqueIDs))
	for _, id := range uniqueIDs {
		idCh <- id
	}
	close(idCh)

	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for id := range idCh {
				if err := s.updateConversationArchivedRPC(ctx, inst, id, req.Archived); err != nil {
					mu.Lock()
					res.FailedItems = append(res.FailedItems, BatchDeleteFailure{
						ID:    id,
						Title: cachedMap[id].DisplayTitle,
						Error: err.Error(),
					})
					mu.Unlock()
					continue
				}
				mu.Lock()
				res.UpdatedIDs = append(res.UpdatedIDs, id)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	s.updateArchivedInCache(SourceApp, res.UpdatedIDs, req.Archived)
	return res, nil
}
