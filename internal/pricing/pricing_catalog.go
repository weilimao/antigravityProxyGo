// Package pricing: pricing_catalog.go —— 权威公开模型价格目录查询与内存缓存。
//
// 用途:在调用 LLM 前,优先从权威公开模型价格目录(models.dev 与 OpenRouter 公开 API)
// 检索真实公开的 USD/每百万 Tokens 单价与来源 URL。
//
// 容错与性能:
//   - 默认走 netutil.NewClient(20s),复用软件自适应系统代理/SOCKS5/Clash 通道;
//   - 单飞刷新锁(fetchMu)防止并发调用重复下载 ~6.8MB 的 models.dev 全集;
//   - 内存 TTL 缓存(默认 30 分钟)与 1 分钟失败冷却,避免离线反复阻塞;
//   - 支持 Option 注入 httptest 客户端与 URL,保证单测完全离线可控。
package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"antigravity-proxy/internal/netutil"
)

const (
	defaultModelsDevURL   = "https://models.dev/api.json"
	defaultOpenRouterURL  = "https://openrouter.ai/api/v1/models"
	defaultCatalogTTL     = 30 * time.Minute
	defaultCatalogTimeout = 20 * time.Second
)

// CatalogPrice 表示公开价格目录中一条已核验的定价记录。
type CatalogPrice struct {
	Rate        ModelRate
	SourceURL   string
	SourceTitle string
	HasCached   bool
}

// PricingCatalog 维护带 TTL 内存缓存的公开模型价格索引。
type PricingCatalog struct {
	mu            sync.RWMutex
	fetchMu       sync.Mutex
	client        *http.Client
	modelsDevURL  string
	openRouterURL string
	ttl           time.Duration
	fetchedAt     time.Time
	lastAttemptAt time.Time
	entries       map[string]CatalogPrice
	canonicalIDs  []string
	logFn         func(string)
}

// CatalogOption 配置 PricingCatalog(供测试注入本地 httptest 服务或日志回调)。
type CatalogOption func(*PricingCatalog)

// WithCatalogClient 注入自定义 http.Client。
func WithCatalogClient(c *http.Client) CatalogOption {
	return func(p *PricingCatalog) {
		if c != nil {
			p.client = c
		}
	}
}

// WithCatalogURLs 覆盖 models.dev 与 OpenRouter 公开目录地址(空串表示跳过该源)。
func WithCatalogURLs(modelsDevURL, openRouterURL string) CatalogOption {
	return func(p *PricingCatalog) {
		p.modelsDevURL = strings.TrimSpace(modelsDevURL)
		p.openRouterURL = strings.TrimSpace(openRouterURL)
	}
}

// WithCatalogTTL 覆盖缓存有效期。
func WithCatalogTTL(ttl time.Duration) CatalogOption {
	return func(p *PricingCatalog) {
		if ttl > 0 {
			p.ttl = ttl
		}
	}
}

// WithCatalogLogger 注入日志回调。
func WithCatalogLogger(fn func(string)) CatalogOption {
	return func(p *PricingCatalog) {
		p.logFn = fn
	}
}

// SetLogFn 动态绑定/替换日志回调(供 app_lifecycle 在宿主就绪后注入)。
func (p *PricingCatalog) SetLogFn(fn func(string)) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.logFn = fn
	p.mu.Unlock()
}

func (p *PricingCatalog) logf(format string, args ...interface{}) {
	if p == nil {
		return
	}
	p.mu.RLock()
	fn := p.logFn
	p.mu.RUnlock()
	if fn != nil {
		fn(fmt.Sprintf("[AI-Price] "+format, args...))
	}
}

// NewPricingCatalog 构造公开价格目录实例。
func NewPricingCatalog(opts ...CatalogOption) *PricingCatalog {
	c := &PricingCatalog{
		client:        netutil.NewClient(defaultCatalogTimeout),
		modelsDevURL:  defaultModelsDevURL,
		openRouterURL: defaultOpenRouterURL,
		ttl:           defaultCatalogTTL,
		entries:       make(map[string]CatalogPrice),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// DefaultPricingCatalog 是生产路径共享的默认公开价格目录缓存实例。
var DefaultPricingCatalog = NewPricingCatalog()

// Lookup 按候选标识顺序(如原始全名 "z-ai/glm-5.2" 优先于基名 "glm-5.2")检索公开价格。
// 若本地缓存过期或为空,会先尝试刷新目录(超时/失败时平滑返回未命中)。
func (p *PricingCatalog) Lookup(ctx context.Context, candidates ...string) (CatalogPrice, bool) {
	if p == nil || len(candidates) == 0 {
		return CatalogPrice{}, false
	}
	p.ensureFresh(ctx)

	p.mu.RLock()
	defer p.mu.RUnlock()
	if len(p.entries) == 0 {
		return CatalogPrice{}, false
	}

	for _, raw := range candidates {
		keys := buildCatalogLookupKeys(raw)
		for _, k := range keys {
			if entry, ok := p.entries[k]; ok {
				return entry, true
			}
		}
	}
	return CatalogPrice{}, false
}

func (p *PricingCatalog) isFreshOrCooldown() bool {
	p.mu.RLock()
	fresh := len(p.entries) > 0 && time.Since(p.fetchedAt) < p.ttl
	recentFailure := len(p.entries) == 0 && !p.lastAttemptAt.IsZero() && time.Since(p.lastAttemptAt) < time.Minute
	p.mu.RUnlock()
	return fresh || recentFailure
}

func (p *PricingCatalog) ensureFresh(ctx context.Context) {
	if p.isFreshOrCooldown() {
		return
	}
	p.fetchMu.Lock()
	defer p.fetchMu.Unlock()
	if p.isFreshOrCooldown() {
		return
	}

	fetchCtx := ctx
	if fetchCtx == nil {
		fetchCtx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(fetchCtx, defaultCatalogTimeout)
	defer cancel()

	merged := make(map[string]CatalogPrice)
	var wg sync.WaitGroup
	var orMap, mdMap map[string]CatalogPrice

	if p.openRouterURL != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			orMap = p.fetchOpenRouter(reqCtx)
		}()
	}
	if p.modelsDevURL != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			mdMap = p.fetchModelsDev(reqCtx)
		}()
	}
	wg.Wait()

	// 先写入 OpenRouter,再用 models.dev 覆盖(models.dev 更贴近各厂官方原价);
	// 若 models.dev 缺少 cached 而 OpenRouter 有,保留 OpenRouter 的 cached。
	for k, v := range orMap {
		merged[k] = v
	}
	for k, v := range mdMap {
		if prev, ok := merged[k]; ok && !v.HasCached && prev.HasCached {
			v.Rate.Cached = prev.Rate.Cached
			v.HasCached = true
		}
		merged[k] = v
	}

	p.mu.Lock()
	p.lastAttemptAt = time.Now()
	if len(merged) > 0 {
		p.entries = merged
		p.canonicalIDs = collectCanonicalCatalogIDs(merged)
		p.fetchedAt = p.lastAttemptAt
	}
	p.mu.Unlock()

	if len(merged) > 0 {
		p.logf("公开价格目录已加载: OpenRouter %d 索引, models.dev %d 索引, 合并 %d 索引", len(orMap), len(mdMap), len(merged))
	} else {
		p.logf("公开价格目录暂不可用(OpenRouter/models.dev 均未拉取到有效条目),将直接由 AI 生成")
	}
}

func (p *PricingCatalog) fetchOpenRouter(ctx context.Context) map[string]CatalogPrice {
	body, err := p.doGet(ctx, p.openRouterURL)
	if err != nil {
		p.logf("拉取 OpenRouter 价格目录失败: %v", err)
		return nil
	}
	var payload struct {
		Data []struct {
			ID            string `json:"id"`
			CanonicalSlug string `json:"canonical_slug"`
			Pricing       struct {
				Prompt         string `json:"prompt"`
				Completion     string `json:"completion"`
				InputCacheRead string `json:"input_cache_read"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		p.logf("解析 OpenRouter 价格目录 JSON 失败: %v", err)
		return nil
	}

	out := make(map[string]CatalogPrice, len(payload.Data)*2)
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || isOpenRouterVariantModifier(id) {
			continue
		}
		inPerTok, okIn := parsePriceString(item.Pricing.Prompt)
		outPerTok, okOut := parsePriceString(item.Pricing.Completion)
		if !okIn || !okOut {
			continue
		}
		inPer1M := round6(inPerTok * 1_000_000)
		outPer1M := round6(outPerTok * 1_000_000)
		if inPer1M <= 0 && outPer1M <= 0 {
			continue
		}
		cachedPerTok, okCache := parsePriceString(item.Pricing.InputCacheRead)
		cachedPer1M := 0.0
		hasCached := okCache && cachedPerTok > 0
		if hasCached {
			cachedPer1M = round6(cachedPerTok * 1_000_000)
		}

		cp := CatalogPrice{
			Rate: ModelRate{
				Input:  inPer1M,
				Output: outPer1M,
				Cached: cachedPer1M,
			},
			SourceURL:   "https://openrouter.ai/models/" + id,
			SourceTitle: "OpenRouter Pricing",
			HasCached:   hasCached,
		}
		indexCatalogEntry(out, id, cp, false)
		if slug := strings.TrimSpace(item.CanonicalSlug); slug != "" && slug != id {
			indexCatalogEntry(out, slug, cp, false)
		}
	}
	return out
}

func (p *PricingCatalog) fetchModelsDev(ctx context.Context) map[string]CatalogPrice {
	body, err := p.doGet(ctx, p.modelsDevURL)
	if err != nil {
		p.logf("拉取 models.dev 价格目录失败: %v", err)
		return nil
	}
	var providers map[string]struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Models map[string]struct {
			ID   string `json:"id"`
			Cost *struct {
				Input     float64 `json:"input"`
				Output    float64 `json:"output"`
				CacheRead float64 `json:"cache_read"`
			} `json:"cost"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &providers); err != nil {
		p.logf("解析 models.dev 价格目录 JSON 失败: %v", err)
		return nil
	}

	out := make(map[string]CatalogPrice, 512)
	for provKey, prov := range providers {
		provID := strings.TrimSpace(prov.ID)
		if provID == "" {
			provID = strings.TrimSpace(provKey)
		}
		for modelKey, m := range prov.Models {
			if m.Cost == nil {
				continue
			}
			inPer1M := round6(m.Cost.Input)
			outPer1M := round6(m.Cost.Output)
			if inPer1M <= 0 && outPer1M <= 0 {
				continue
			}
			cachedPer1M := round6(m.Cost.CacheRead)
			hasCached := cachedPer1M > 0
			modelID := strings.TrimSpace(m.ID)
			if modelID == "" {
				modelID = strings.TrimSpace(modelKey)
			}
			if modelID == "" {
				continue
			}
			cp := CatalogPrice{
				Rate: ModelRate{
					Input:  inPer1M,
					Output: outPer1M,
					Cached: cachedPer1M,
				},
				SourceURL:   "https://models.dev/?search=" + modelID,
				SourceTitle: "models.dev Official Catalog",
				HasCached:   hasCached,
			}
			isCanonicalVendor := isCanonicalProviderID(provID)
			if provID != "" && !strings.Contains(modelID, "/") {
				indexCatalogEntry(out, provID+"/"+modelID, cp, isCanonicalVendor)
			}
			indexCatalogEntry(out, modelID, cp, isCanonicalVendor)
		}
	}
	return out
}

func (p *PricingCatalog) doGet(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "antigravity-proxy-pricing/1.0")
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}

// SuggestCatalogIDs 从已加载目录中按词元相似度召回最相近的官方标准模型 ID,
// 供 Stage 2「AI 型号归一化」作为参考候选,确保 AI 选出的型号能精确回查命中目录。
func (p *PricingCatalog) SuggestCatalogIDs(query string, limit int) []string {
	if p == nil || limit <= 0 {
		return nil
	}
	p.mu.RLock()
	ids := p.canonicalIDs
	p.mu.RUnlock()
	if len(ids) == 0 {
		return nil
	}

	qTokens := tokenizeModelName(query)
	if len(qTokens) == 0 {
		return nil
	}

	type scored struct {
		id    string
		score int
	}
	var hits []scored
	for _, id := range ids {
		s := scoreTokenOverlap(qTokens, id)
		if s > 0 {
			hits = append(hits, scored{id: id, score: s})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if len(hits[i].id) != len(hits[j].id) {
			return len(hits[i].id) < len(hits[j].id)
		}
		return hits[i].id < hits[j].id
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.id
	}
	return out
}

func isOpenRouterVariantModifier(id string) bool {
	lower := strings.ToLower(id)
	for _, mod := range []string{":free", ":batch", ":extended", ":nitro", ":floor", ":exacto"} {
		if strings.HasSuffix(lower, mod) {
			return true
		}
	}
	return false
}
