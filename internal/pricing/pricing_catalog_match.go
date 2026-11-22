// Package pricing: pricing_catalog_match.go —— 公开价格目录键归一化与候选批量匹配。
package pricing

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
)

func isCanonicalProviderID(provID string) bool {
	switch strings.ToLower(strings.TrimSpace(provID)) {
	case "anthropic", "openai", "google", "deepseek", "xai", "zhipuai", "zai", "moonshotai", "alibaba", "qwen", "minimax", "mistral":
		return true
	default:
		return false
	}
}

func indexCatalogEntry(dst map[string]CatalogPrice, rawKey string, cp CatalogPrice, overwrite bool) {
	for _, k := range buildCatalogIndexKeys(rawKey) {
		if !overwrite {
			if _, exists := dst[k]; exists {
				continue
			}
		}
		dst[k] = cp
	}
}

func buildCatalogIndexKeys(raw string) []string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return nil
	}
	seen := make(map[string]struct{}, 6)
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	add(norm)
	add(normalizeModelSeparator(norm))
	if idx := strings.LastIndex(norm, "/"); idx >= 0 && idx+1 < len(norm) {
		base := norm[idx+1:]
		add(base)
		add(normalizeModelSeparator(base))
	}
	return out
}

var variantEffortSuffixes = []string{
	"-tiered-xhigh", "-tiered-high", "-tiered-medium", "-tiered-low", "-tiered",
	" (thinking)", " (xhigh)", " (high)", " (medium)", " (low)", " (max)", " (minimal)",
	"-thinking", "-xhigh", "-high", "-medium", "-low", "-minimal", "-max", "-none", "-sonar",
}

func buildCatalogLookupKeys(raw string) []string {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return nil
	}
	seen := make(map[string]struct{}, 16)
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	addWithNorm := func(s string) {
		add(s)
		add(normalizeModelSeparator(s))
	}

	// 1. 精确全名 / 命名空间剥离 / 基名优先匹配(绝不先于精确匹配剥离后缀)
	addWithNorm(norm)
	if idx := strings.Index(norm, "/"); idx >= 0 && idx+1 < len(norm) {
		addWithNorm(norm[idx+1:])
	}
	base := norm
	if idx := strings.LastIndex(norm, "/"); idx >= 0 && idx+1 < len(norm) {
		base = norm[idx+1:]
		addWithNorm(base)
	}

	// 2. 迭代剥离思考/档位/路由后缀(如 -tiered-high -> -tiered -> base),不剥离 flash/pro/mini/lite 等计费层级词
	cur := base
	for pass := 0; pass < 3; pass++ {
		stripped := false
		for _, suffix := range variantEffortSuffixes {
			if strings.HasSuffix(cur, suffix) {
				next := strings.TrimSpace(strings.TrimSuffix(cur, suffix))
				if next != "" && next != cur {
					cur = next
					addWithNorm(cur)
					stripped = true
					break
				}
			}
		}
		if !stripped {
			break
		}
	}
	return out
}

// normalizeModelSeparator 把空格、下划线与版本点号统一映射为连字符形式,
// 如 "claude opus 4.6" / "claude-opus-4.6" -> "claude-opus-4-6",便于跨目录对齐。
func normalizeModelSeparator(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	replacer := strings.NewReplacer(" ", "-", "_", "-", ".", "-")
	out := replacer.Replace(s)
	for strings.Contains(out, "--") {
		out = strings.ReplaceAll(out, "--", "-")
	}
	return strings.Trim(out, "-")
}

func parsePriceString(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0, false
	}
	return v, true
}

func round6(v float64) float64 {
	return math.Round(v*1_000_000) / 1_000_000
}

// resolveCandidatesFromCatalog 先从公开价格目录解析已知模型的真实单价,
// 返回 (已命中结果 map, 未命中需交由 AI 处理的模型列表)。
func resolveCandidatesFromCatalog(
	ctx context.Context,
	catalog *PricingCatalog,
	models []string,
	rawNameMap map[string]string,
) (map[string]AIPriceResult, []string) {
	resolved := make(map[string]AIPriceResult)
	if catalog == nil || len(models) == 0 {
		return resolved, models
	}

	remaining := make([]string, 0, len(models))
	for _, name := range models {
		var lookupKeys []string
		if rawNameMap != nil {
			if raw := strings.TrimSpace(rawNameMap[name]); raw != "" && !strings.EqualFold(raw, name) {
				lookupKeys = append(lookupKeys, raw)
			}
		}
		lookupKeys = append(lookupKeys, name)

		cp, ok := catalog.Lookup(ctx, lookupKeys...)
		if !ok {
			remaining = append(remaining, name)
			continue
		}

		resolved[name] = catalogHitToAIResult(name, cp, "")
	}
	catalog.logf("公开价格目录直查完成: 命中 %d/%d 个模型 (剩余 %d 个交由 AI 处理)", len(resolved), len(models), len(remaining))
	return resolved, remaining
}

// catalogHitToAIResult 统一把目录命中条目转化为 AIPriceResult,供 Stage 1 直查与 Stage 2 AI 归一化二次查表共用。
func catalogHitToAIResult(name string, cp CatalogPrice, canonicalModel string) AIPriceResult {
	rate := cp.Rate
	estimated := false
	if !cp.HasCached && rate.Cached <= 0 && rate.Input > 0 {
		rate.Cached = round6(rate.Input * 0.25)
		estimated = true
	}
	var sources []WebRef
	if cp.SourceURL != "" {
		sources = []WebRef{{URI: cp.SourceURL, Title: cp.SourceTitle}}
	}
	key := strings.ToLower(strings.TrimSpace(name))
	canon := strings.TrimSpace(canonicalModel)
	if strings.EqualFold(canon, name) {
		canon = ""
	}
	return AIPriceResult{
		Rate:           rate,
		Grounded:       true,
		Estimated:      estimated,
		AnchorConflict: anchorConflictForModel(key, rate),
		Sources:        sources,
		CanonicalModel: canon,
	}
}

func collectCanonicalCatalogIDs(entries map[string]CatalogPrice) []string {
	seen := make(map[string]struct{}, len(entries))
	for k := range entries {
		if strings.Contains(k, "/") {
			seen[k] = struct{}{}
		}
	}
	// 若目录中没有带 "/" 的键(如部分测试构造裸名目录),回退收录全部去重键。
	if len(seen) == 0 {
		for k := range entries {
			seen[k] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func tokenizeModelName(s string) []string {
	parts := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(s)), func(r rune) bool {
		return r == '/' || r == '-' || r == '_' || r == '.' || r == ' ' || r == '(' || r == ')' || r == ':'
	})
	ignore := map[string]bool{
		"low": true, "medium": true, "high": true, "xhigh": true,
		"tiered": true, "thinking": true, "worker": true, "agy": true,
		"sonar": true, "max": true, "minimal": true, "none": true,
	}
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || ignore[p] || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func scoreTokenOverlap(qTokens []string, candidateID string) int {
	cLower := strings.ToLower(candidateID)
	cTokens := tokenizeModelName(cLower)
	if len(cTokens) == 0 {
		return 0
	}
	cSet := make(map[string]bool, len(cTokens))
	for _, t := range cTokens {
		cSet[t] = true
	}
	hits := 0
	for _, qt := range qTokens {
		if cSet[qt] {
			hits++
		}
	}
	if hits == 0 {
		return 0
	}
	return hits*10 - len(cTokens)
}
