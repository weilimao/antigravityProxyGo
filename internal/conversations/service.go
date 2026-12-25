package conversations

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"antigravity-proxy/internal/hosting"
	"golang.org/x/sync/singleflight"
)

// Option 用于通过构造函数依赖注入配置 Service。
type Option func(*Service)

func WithHTTPClient(client *http.Client) Option {
	return func(s *Service) {
		if client != nil {
			s.httpClient = client
		}
	}
}

func WithConversationsDir(dir string) Option {
	return func(s *Service) {
		s.conversationsDir = dir
	}
}

func WithClientDirs(dirs ClientDirs) Option {
	return func(s *Service) {
		if dirs.AppDir != "" {
			s.clientDirs.AppDir = dirs.AppDir
		}
		if dirs.IDEDir != "" {
			s.clientDirs.IDEDir = dirs.IDEDir
		}
		if dirs.CLIDir != "" {
			s.clientDirs.CLIDir = dirs.CLIDir
		}
		if dirs.IDEGlobalStorageDir != "" {
			s.clientDirs.IDEGlobalStorageDir = dirs.IDEGlobalStorageDir
		}
	}
}

func WithLocalCleaner(cleaner LocalConversationCleaner) Option {
	return func(s *Service) {
		s.localCleaner = cleaner
	}
}

func WithTaskRefProvider(fn HostingTaskRefProvider) Option {
	return func(s *Service) {
		s.taskRefProvider = fn
	}
}

func WithNowFunc(fn func() time.Time) Option {
	return func(s *Service) {
		if fn != nil {
			s.nowFn = fn
		}
	}
}

func WithStatFunc(fn func(string) (os.FileInfo, error)) Option {
	return func(s *Service) {
		if fn != nil {
			s.statFn = fn
		}
	}
}

func WithSnapshotTTL(ttl time.Duration) Option {
	return func(s *Service) {
		if ttl > 0 {
			s.snapshotTTL = ttl
		}
	}
}

func WithCancelWaitDuration(d time.Duration) Option {
	return func(s *Service) {
		if d >= 0 {
			s.cancelWaitDur = d
		}
	}
}

func WithMaxDeleteWorkers(n int) Option {
	return func(s *Service) {
		if n > 0 {
			s.maxDeleteWorkers = n
		}
	}
}

type conversationSnapshot struct {
	source       ClientSource
	hubPort      int
	hubToken     string
	hubStatus    hosting.HubStatus
	baseProjects []ProjectGroup
	projects     []ProjectGroup
	items        []ConversationItem
	cachedAt     time.Time
}

// Service 编排 Antigravity App / IDE / CLI 三端本地工作区项目聚合、会话列表缓存筛选、归档与安全批量删除。
type Service struct {
	hub              HubBridge
	httpClient       *http.Client
	conversationsDir string
	clientDirs       ClientDirs
	localCleaner     LocalConversationCleaner
	taskRefProvider  HostingTaskRefProvider
	nowFn            func() time.Time
	statFn           func(string) (os.FileInfo, error)
	snapshotTTL      time.Duration
	cancelWaitDur    time.Duration
	maxDeleteWorkers int

	cacheMu      sync.RWMutex
	cachedSnaps  map[ClientSource]*conversationSnapshot
	refreshGroup singleflight.Group

	ideMetaMu    sync.RWMutex
	ideMetaCache map[string]ideDBFileMeta
}

// NewService 创建会话管理领域服务，必须注入 HubBridge 实现。
func NewService(hub HubBridge, opts ...Option) *Service {
	defaultDirs := DefaultClientDirs()
	s := &Service{
		hub: hub,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				Proxy: nil, // 直连本机 127.0.0.1，严禁经过系统或 MITM 代理
			},
		},
		conversationsDir: filepath.Join(defaultDirs.AppDir, "conversations"),
		clientDirs:       defaultDirs,
		localCleaner:     NewAgyBinaryCleaner(),
		nowFn:            time.Now,
		statFn:           os.Stat,
		snapshotTTL:      defaultSnapshotTTL,
		cancelWaitDur:    defaultCancelWaitDur,
		maxDeleteWorkers: defaultDeleteConcurrency,
		cachedSnaps:      make(map[ClientSource]*conversationSnapshot),
		ideMetaCache:     make(map[string]ideDBFileMeta),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// GetStatus 返回本地 Antigravity 客户端在线状态。
func (s *Service) GetStatus(ctx context.Context) hosting.HubStatus {
	if s.hub == nil {
		return hosting.HubStatus{Online: false, Error: "Hub 客户端未初始化"}
	}
	return s.hub.GetHubStatus(ctx)
}

// GetSourceSummaries 快速返回 App / IDE / CLI 三端会话数量与磁盘体积概览，用于顶部 Tab 徽章展示。
func (s *Service) GetSourceSummaries(_ context.Context) []SourceSummary {
	summaries := make([]SourceSummary, 0, len(AllClientSources))
	for _, src := range AllClientSources {
		s.cacheMu.RLock()
		snap := s.cachedSnaps[src]
		s.cacheMu.RUnlock()

		if snap != nil {
			var totalBytes int64
			for _, it := range snap.items {
				totalBytes += it.SizeBytes
			}
			summaries = append(summaries, SourceSummary{
				Source:         src,
				Count:          len(snap.items),
				TotalSizeBytes: totalBytes,
				Exists:         snap.hubStatus.Online || len(snap.items) > 0,
				Online:         snap.hubStatus.Online,
				Exact:          true,
				StorageDir:     s.dirForSource(src),
			})
			continue
		}

		switch src {
		case SourceCLI:
			cnt, bytesSum, exists := s.countCLIRootQuick()
			summaries = append(summaries, SourceSummary{
				Source:         SourceCLI,
				Count:          cnt,
				TotalSizeBytes: bytesSum,
				Exists:         exists,
				Online:         exists,
				Exact:          true,
				StorageDir:     s.dirForSource(SourceCLI),
			})
		case SourceIDE:
			entries, bytesSum, exists := scanConversationsDisk(s.conversationsDirForSource(SourceIDE), false)
			summaries = append(summaries, SourceSummary{
				Source:         SourceIDE,
				Count:          len(entries),
				TotalSizeBytes: bytesSum,
				Exists:         exists,
				Online:         exists,
				Exact:          true,
				StorageDir:     s.dirForSource(SourceIDE),
			})
		default:
			entries, bytesSum, exists := scanConversationsDisk(s.conversationsDirForSource(SourceApp), false)
			summaries = append(summaries, SourceSummary{
				Source:         SourceApp,
				Count:          len(entries),
				TotalSizeBytes: bytesSum,
				Exists:         exists,
				Online:         false,
				Exact:          false,
				StorageDir:     s.dirForSource(SourceApp),
			})
		}
	}
	return summaries
}

func (s *Service) getSnapshot(ctx context.Context, source ClientSource, forceRefresh bool) (*conversationSnapshot, bool, error) {
	source = NormalizeClientSource(string(source))
	if source != SourceApp {
		return s.getLocalSnapshot(ctx, source, forceRefresh)
	}
	return s.getAppSnapshot(ctx, forceRefresh)
}

func (s *Service) getLocalSnapshot(ctx context.Context, source ClientSource, forceRefresh bool) (*conversationSnapshot, bool, error) {
	if !forceRefresh {
		s.cacheMu.RLock()
		snap := s.cachedSnaps[source]
		s.cacheMu.RUnlock()
		if snap != nil && s.nowFn().Sub(snap.cachedAt) < s.snapshotTTL {
			return snap, true, nil
		}
	}

	sfKey := "refresh:" + string(source)
	ch := s.refreshGroup.DoChan(sfKey, func() (any, error) {
		refreshCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		var (
			snap *conversationSnapshot
			err  error
		)
		switch source {
		case SourceCLI:
			snap, err = s.loadCLISnapshot(refreshCtx)
		case SourceIDE:
			snap, err = s.loadIDESnapshot(refreshCtx)
		default:
			return nil, fmt.Errorf("未知本地会话源: %s", source)
		}
		if err != nil {
			return nil, err
		}
		s.cacheMu.Lock()
		if s.cachedSnaps == nil {
			s.cachedSnaps = make(map[ClientSource]*conversationSnapshot)
		}
		s.cachedSnaps[source] = snap
		s.cacheMu.Unlock()
		return snap, nil
	})

	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, false, res.Err
		}
		return res.Val.(*conversationSnapshot), false, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}

func (s *Service) getAppSnapshot(ctx context.Context, forceRefresh bool) (*conversationSnapshot, bool, error) {
	if s.hub == nil {
		return nil, false, fmt.Errorf("Hub 客户端未初始化")
	}

	inst, err := s.hub.DiscoverHub(ctx)
	if err != nil {
		return nil, false, err
	}

	if !forceRefresh {
		s.cacheMu.RLock()
		snap := s.cachedSnaps[SourceApp]
		s.cacheMu.RUnlock()
		if snap != nil &&
			snap.hubPort == inst.HTTPPort &&
			snap.hubToken == inst.CSRFToken &&
			s.nowFn().Sub(snap.cachedAt) < s.snapshotTTL {
			return snap, true, nil
		}
	}

	ch := s.refreshGroup.DoChan("refresh:app", func() (any, error) {
		refreshCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		var (
			wg          sync.WaitGroup
			rawProjects []hosting.RegisteredProject
			workspaces  []hosting.WorkspaceProject
			rawConvs    []rawConversation
			convsErr    error
			status      hosting.HubStatus
		)

		wg.Add(4)
		go func() {
			defer wg.Done()
			status = s.hub.GetHubStatus(refreshCtx)
		}()
		go func() {
			defer wg.Done()
			// 项目清单拉取失败时不阻断会话列表展示，会话将退化为孤儿 projectId 分组
			if projs, pErr := s.hub.ListRegisteredProjects(refreshCtx); pErr == nil {
				rawProjects = projs
			}
		}()
		go func() {
			defer wg.Done()
			// 工作区打开状态拉取失败时静默降级，不阻断主列表
			if wsList, wErr := s.hub.ListWorkspaces(refreshCtx); wErr == nil {
				workspaces = wsList
			}
		}()
		go func() {
			defer wg.Done()
			rawConvs, convsErr = s.listAllRawConversations(refreshCtx, inst)
		}()
		wg.Wait()

		if convsErr != nil {
			return nil, convsErr
		}
		if !status.Online {
			status = hosting.HubStatus{
				Online:  true,
				Port:    inst.HTTPPort,
				PID:     inst.PID,
				Version: inst.LSVersion,
			}
		}

		var taskRefs map[string]string
		if s.taskRefProvider != nil {
			if refs, rErr := s.taskRefProvider(); rErr == nil {
				taskRefs = refs
			}
		}

		snap := s.buildSnapshot(inst, status, rawProjects, workspaces, rawConvs, taskRefs)
		s.cacheMu.Lock()
		if s.cachedSnaps == nil {
			s.cachedSnaps = make(map[ClientSource]*conversationSnapshot)
		}
		s.cachedSnaps[SourceApp] = snap
		s.cacheMu.Unlock()
		return snap, nil
	})

	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, false, res.Err
		}
		return res.Val.(*conversationSnapshot), false, nil
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
}

// List 查询指定终端的工作区项目汇总与按条件筛选/排序/分页后的会话列表。
func (s *Service) List(ctx context.Context, filter ListFilter) (*ListResult, error) {
	source := NormalizeClientSource(string(filter.Source))
	snap, fromCache, err := s.getSnapshot(ctx, source, filter.ForceRefresh)
	if err != nil {
		return nil, err
	}

	matched, filteredBytes, err := FilterAndSort(snap.items, filter)
	if err != nil {
		return nil, err
	}
	pageItems, page, pageSize := Paginate(matched, filter.Page, filter.PageSize)

	var (
		totalBytes  int64
		runningAll  int
		archivedAll int
	)
	for _, it := range snap.items {
		totalBytes += it.SizeBytes
		if it.IsRunning {
			runningAll++
		}
		if it.Archived {
			archivedAll++
		}
	}

	projectsCopy := make([]ProjectGroup, len(snap.projects))
	copy(projectsCopy, snap.projects)

	return &ListResult{
		Source:            source,
		Capabilities:      s.capabilitiesForSource(source),
		HubStatus:         snap.hubStatus,
		Projects:          projectsCopy,
		Items:             pageItems,
		Page:              page,
		PageSize:          pageSize,
		TotalAll:          len(snap.items),
		TotalFiltered:     len(matched),
		RunningAll:        runningAll,
		ArchivedAll:       archivedAll,
		TotalSizeBytes:    totalBytes,
		FilteredSizeBytes: filteredBytes,
		CachedAt:          snap.cachedAt.Format(time.RFC3339),
		FromCache:         fromCache,
	}, nil
}

// SelectFiltered 根据筛选条件跨页收集待删候选会话 ID 与分布摘要（默认排除运行中与置顶会话）。
func (s *Service) SelectFiltered(ctx context.Context, req SelectFilteredRequest) (*SelectFilteredResult, error) {
	source := NormalizeClientSource(string(req.Filter.Source))
	snap, _, err := s.getSnapshot(ctx, source, false)
	if err != nil {
		return nil, err
	}
	matched, _, err := FilterAndSort(snap.items, req.Filter)
	if err != nil {
		return nil, err
	}

	res := &SelectFilteredResult{
		IDs:          make([]string, 0, len(matched)),
		Items:        make([]SelectionItemMeta, 0, len(matched)),
		TotalMatched: len(matched),
	}
	breakdownMap := make(map[string]*ProjectBreakdownItem)
	breakdownOrder := make([]string, 0)

	for _, item := range matched {
		if item.IsRunning {
			res.SkippedRunningCount++
			continue
		}
		if req.SkipPinned && item.Pinned {
			res.SkippedPinnedCount++
			continue
		}
		res.IDs = append(res.IDs, item.ID)
		res.Items = append(res.Items, SelectionItemMeta{
			ID:          item.ID,
			ProjectKey:  item.ProjectKey,
			ProjectName: item.ProjectName,
			SizeBytes:   item.SizeBytes,
			IsRunning:   item.IsRunning,
			Pinned:      item.Pinned,
		})
		res.TotalSizeBytes += item.SizeBytes

		b, ok := breakdownMap[item.ProjectKey]
		if !ok {
			b = &ProjectBreakdownItem{
				ProjectKey:  item.ProjectKey,
				ProjectName: item.ProjectName,
			}
			breakdownMap[item.ProjectKey] = b
			breakdownOrder = append(breakdownOrder, item.ProjectKey)
		}
		b.Count++
		b.SizeBytes += item.SizeBytes
	}

	res.ProjectBreakdown = make([]ProjectBreakdownItem, 0, len(breakdownOrder))
	for _, k := range breakdownOrder {
		res.ProjectBreakdown = append(res.ProjectBreakdown, *breakdownMap[k])
	}
	sort.SliceStable(res.ProjectBreakdown, func(i, j int) bool {
		if res.ProjectBreakdown[i].Count != res.ProjectBreakdown[j].Count {
			return res.ProjectBreakdown[i].Count > res.ProjectBreakdown[j].Count
		}
		return res.ProjectBreakdown[i].SizeBytes > res.ProjectBreakdown[j].SizeBytes
	})
	return res, nil
}
