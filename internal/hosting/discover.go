package hosting

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	discoverProbeTimeout   = 1200 * time.Millisecond
	discoverScanTimeout    = 5 * time.Second
	discoverMaxConcurrency = 6
)

type hubFileCandidate struct {
	inst     HubInstance
	modTime  time.Time
	procTier hubProcessTier
}

// isDesktopMainHub 判断实例是否属于桌面端主 language_server。
// Antigravity v2.28~v2.41 为空字符串 ""，v2.41.1+/v2.42.0 为 "hub"，二者同属桌面主进程。
func isDesktopMainHub(subclientType string) bool {
	s := strings.TrimSpace(strings.ToLower(subclientType))
	return s == "" || s == "hub"
}

// sortHubCandidates 按“主进程类型优先 → 桌面端 language_server 优先于 IDE agy --hub → 修改时间降序 → 文件名降序”稳定排序候选实例。
func sortHubCandidates(candidates []hubFileCandidate) {
	sort.Slice(candidates, func(i, j int) bool {
		iMain := isDesktopMainHub(candidates[i].inst.SubclientType)
		jMain := isDesktopMainHub(candidates[j].inst.SubclientType)
		if iMain != jMain {
			return iMain
		}
		if candidates[i].procTier != candidates[j].procTier {
			return candidates[i].procTier < candidates[j].procTier
		}
		if !candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].modTime.After(candidates[j].modTime)
		}
		return candidates[i].inst.FileName > candidates[j].inst.FileName
	})
}

func (c *HubClient) getCachedHub() *HubInstance {
	c.hubMu.RLock()
	defer c.hubMu.RUnlock()
	if c.cachedHub == nil {
		return nil
	}
	copyInst := *c.cachedHub
	return &copyInst
}

func (c *HubClient) setCachedHub(inst *HubInstance) {
	if inst == nil {
		return
	}
	copyInst := *inst
	c.hubMu.Lock()
	c.cachedHub = &copyInst
	c.hubMu.Unlock()
}

func (c *HubClient) clearCachedHubIfMatch(target *HubInstance) {
	if target == nil {
		return
	}
	c.hubMu.Lock()
	if c.cachedHub != nil &&
		c.cachedHub.HTTPPort == target.HTTPPort &&
		c.cachedHub.CSRFToken == target.CSRFToken {
		c.cachedHub = nil
	}
	c.hubMu.Unlock()
}

func (c *HubClient) probeHub(ctx context.Context, inst *HubInstance) error {
	probeCtx, cancel := context.WithTimeout(ctx, discoverProbeTimeout)
	defer cancel()
	return c.doRPC(probeCtx, inst, "GetWorkspaceInfos", map[string]any{}, nil)
}

func (c *HubClient) loadHubCandidates() ([]hubFileCandidate, error) {
	entries, err := os.ReadDir(c.daemonDir)
	if err != nil {
		return nil, fmt.Errorf("未找到 Antigravity daemon 目录 (%s): %w", c.daemonDir, err)
	}

	procSnapshot := c.snapshotProcesses()
	candidates := make([]hubFileCandidate, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "hub_") || !strings.HasSuffix(name, ".json") {
			continue
		}
		fullPath := filepath.Join(c.daemonDir, name)
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		var inst HubInstance
		if err := json.Unmarshal(data, &inst); err != nil {
			continue
		}
		if inst.HTTPPort <= 0 || inst.CSRFToken == "" {
			continue
		}
		inst.FileName = name
		var modTime time.Time
		if info, err := entry.Info(); err == nil {
			modTime = info.ModTime()
		}
		var procInfo hubProcessInfo
		var procOK bool
		if inst.PID > 0 && procSnapshot != nil {
			procInfo, procOK = procSnapshot[inst.PID]
		}
		candidates = append(candidates, hubFileCandidate{
			inst:     inst,
			modTime:  modTime,
			procTier: classifyHubProcess(procInfo, procOK),
		})
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("未发现可用的 Antigravity hub 配置，请确认已启动 Antigravity 客户端")
	}

	sortHubCandidates(candidates)
	return candidates, nil
}

func (c *HubClient) probeCandidateTier(ctx context.Context, tier []hubFileCandidate, probed *atomic.Int64) (*HubInstance, error) {
	if len(tier) == 0 {
		return nil, nil
	}

	// 优先同步直探最新候选（index 0），健康态下零额外探测，不触碰历史陈旧或冲突端口
	probed.Add(1)
	if err := c.probeHub(ctx, &tier[0].inst); err == nil {
		instCopy := tier[0].inst
		return &instCopy, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	rest := tier[1:]
	if len(rest) == 0 {
		return nil, nil
	}

	workers := discoverMaxConcurrency
	if workers > len(rest) {
		workers = len(rest)
	}

	tierCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan hubFileCandidate, len(rest))
	for _, cand := range rest {
		jobs <- cand
	}
	close(jobs)

	var foundOnce sync.Once
	var found *HubInstance
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for cand := range jobs {
				if tierCtx.Err() != nil {
					return
				}
				probed.Add(1)
				if err := c.probeHub(tierCtx, &cand.inst); err == nil {
					candCopy := cand.inst
					foundOnce.Do(func() {
						found = &candCopy
						cancel()
					})
					return
				}
			}
		}()
	}
	wg.Wait()

	if found != nil {
		return found, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, nil
}

func (c *HubClient) scanAndProbeHubs(ctx context.Context) (*HubInstance, error) {
	candidates, err := c.loadHubCandidates()
	if err != nil {
		return nil, err
	}

	var mainTier []hubFileCandidate
	var otherTier []hubFileCandidate
	for _, cand := range candidates {
		if isDesktopMainHub(cand.inst.SubclientType) {
			mainTier = append(mainTier, cand)
		} else {
			otherTier = append(otherTier, cand)
		}
	}

	total := len(candidates)
	var probed atomic.Int64

	for _, tier := range [][]hubFileCandidate{mainTier, otherTier} {
		inst, err := c.probeCandidateTier(ctx, tier, &probed)
		if inst != nil {
			return inst, nil
		}
		if err != nil {
			return nil, fmt.Errorf("探测 Antigravity 桌面端服务超时 (%v)，已探测 %d/%d 个候选配置", err, probed.Load(), total)
		}
	}

	if ctx.Err() != nil {
		return nil, fmt.Errorf("探测 Antigravity 桌面端服务超时 (%v)，已探测 %d/%d 个候选配置", ctx.Err(), probed.Load(), total)
	}
	return nil, fmt.Errorf("未检测到在线的 Antigravity 桌面端服务，请先打开 Antigravity 客户端")
}

// DiscoverHub 扫描 ~/.gemini/antigravity/daemon/hub_*.json，优先复用缓存并通过探活校验；
// 缓存未命中时通过 singleflight 合并并发扫描，按桌面主进程优先及修改时间降序探测。
func (c *HubClient) DiscoverHub(ctx context.Context) (*HubInstance, error) {
	if ctx.Err() != nil {
		return nil, fmt.Errorf("探测 Antigravity 桌面端服务超时 (%v)", ctx.Err())
	}

	if cached := c.getCachedHub(); cached != nil {
		if err := c.probeHub(ctx, cached); err == nil {
			return cached, nil
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("探测 Antigravity 桌面端服务超时 (%v)", ctx.Err())
		}
		c.clearCachedHubIfMatch(cached)
	}

	ch := c.discoverGroup.DoChan("discover", func() (any, error) {
		scanCtx, scanCancel := context.WithTimeout(context.Background(), discoverScanTimeout)
		defer scanCancel()

		if cached := c.getCachedHub(); cached != nil {
			if err := c.probeHub(scanCtx, cached); err == nil {
				return cached, nil
			}
			if scanCtx.Err() == nil {
				c.clearCachedHubIfMatch(cached)
			}
		}

		c.scanCount.Add(1)
		inst, err := c.scanAndProbeHubs(scanCtx)
		if err != nil {
			return nil, err
		}
		c.setCachedHub(inst)
		return inst, nil
	})

	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		inst, ok := res.Val.(*HubInstance)
		if !ok || inst == nil {
			return nil, fmt.Errorf("未检测到在线的 Antigravity 桌面端服务，请先打开 Antigravity 客户端")
		}
		copyInst := *inst
		return &copyInst, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("探测 Antigravity 桌面端服务超时 (%v)", ctx.Err())
	}
}
