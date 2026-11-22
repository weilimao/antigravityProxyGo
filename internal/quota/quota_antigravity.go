package quota

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"antigravity-proxy/internal/account"
)

const defaultLoadCodeAssistCacheTTL = 30 * time.Minute

type cachedLoadCodeAssist struct {
	project   string
	tier      string
	credits   *float64
	expiresAt time.Time
}

func cloneFloat64Ptr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func isPlaceholderOrSharedProject(project string) bool {
	p := strings.ToLower(strings.TrimSpace(project))
	if p == "" || p == "favorable-synapse-ttvcb" || p == "expanded-palisade-stpfc" {
		return true
	}
	return strings.HasPrefix(p, "expanded-palisade-")
}

func loadCacheKey(acc *account.Account) string {
	if acc == nil {
		return ""
	}
	id := strings.TrimSpace(acc.ID)
	if id == "" {
		id = strings.TrimSpace(acc.Email)
	}
	if id == "" {
		return ""
	}
	prov := strings.ToLower(strings.TrimSpace(acc.Provider))
	if prov == "" {
		prov = "google"
	}
	return prov + ":" + id
}

func (q *QuotaService) upstreamBaseURL(host string) string {
	if q != nil {
		q.RLock()
		override := strings.TrimSpace(q.upstreamBaseOverride)
		q.RUnlock()
		if override != "" {
			return strings.TrimRight(override, "/")
		}
	}
	return "https://" + host
}

// InvalidateLoadCache 使指定账号的 loadCodeAssist 会话级缓存失效，下次配额刷新将重新拉取项目与等级信息。
func (q *QuotaService) InvalidateLoadCache(acc *account.Account) {
	if q == nil {
		return
	}
	key := loadCacheKey(acc)
	if key == "" {
		return
	}
	q.Lock()
	if q.loadCache != nil {
		delete(q.loadCache, key)
	}
	q.Unlock()
}

func (q *QuotaService) getCachedLoadInfo(acc *account.Account) (cachedLoadCodeAssist, bool) {
	if q == nil || acc == nil || strings.TrimSpace(acc.Tier) == "" {
		return cachedLoadCodeAssist{}, false
	}
	key := loadCacheKey(acc)
	if key == "" {
		return cachedLoadCodeAssist{}, false
	}

	q.RLock()
	entry, ok := q.loadCache[key]
	q.RUnlock()
	if !ok || time.Now().After(entry.expiresAt) || entry.project == "" || entry.tier == "" {
		return cachedLoadCodeAssist{}, false
	}

	// 若用户在界面手工指定了不同的非占位 ProjectID，则立即绕过旧缓存重新验证
	if accProj := strings.TrimSpace(acc.ProjectID); !isPlaceholderOrSharedProject(accProj) && !strings.EqualFold(accProj, entry.project) {
		return cachedLoadCodeAssist{}, false
	}

	return cachedLoadCodeAssist{
		project:   entry.project,
		tier:      entry.tier,
		credits:   cloneFloat64Ptr(entry.credits),
		expiresAt: entry.expiresAt,
	}, true
}

func (q *QuotaService) setCachedLoadInfo(acc *account.Account, project, tier string, credits *float64) {
	if q == nil || acc == nil || project == "" || tier == "" {
		return
	}
	key := loadCacheKey(acc)
	if key == "" {
		return
	}
	q.Lock()
	if q.loadCache == nil {
		q.loadCache = make(map[string]cachedLoadCodeAssist)
	}
	q.loadCache[key] = cachedLoadCodeAssist{
		project:   project,
		tier:      tier,
		credits:   cloneFloat64Ptr(credits),
		expiresAt: time.Now().Add(defaultLoadCodeAssistCacheTTL),
	}
	q.Unlock()
}

// resolveAntigravityLoadInfo 解析并缓存账号的 ProjectID / Tier / Credits。
// 命中有效会话缓存时直接跳过多余的 loadCodeAssist 上游请求，减少每次刷新配额必定成对触发的协议指纹；
// 若后续 retrieveUserQuotaSummary 返回授权或项目异常，调用方负责失效缓存并回落完整加载。
func (q *QuotaService) resolveAntigravityLoadInfo(
	acc *account.Account,
	token string,
	isAntigravity bool,
	refreshCallback func(*account.Account) (string, error),
	updateTokenCallback func(string, string),
) (project, tier string, credits *float64, activeToken string, fromCache bool, err error) {
	activeToken = token
	if isAntigravity {
		if cached, ok := q.getCachedLoadInfo(acc); ok {
			return cached.project, cached.tier, cached.credits, activeToken, true, nil
		}
	}

	project, tier, credits, err = q.loadCodeAssist(activeToken, acc.ID, isAntigravity)
	if err != nil && acc.RefreshToken != "" && refreshCallback != nil {
		var vErr *account.AccountValidationError
		if !errors.As(err, &vErr) {
			fmt.Printf("[QuotaService] loadCodeAssist failed for %s, trying token refresh...\n", acc.Email)
			newToken, refreshErr := refreshCallback(acc)
			if refreshErr == nil {
				activeToken = newToken
				if updateTokenCallback != nil {
					updateTokenCallback(acc.ID, newToken)
				}
				project, tier, credits, err = q.loadCodeAssist(activeToken, acc.ID, isAntigravity)
			} else {
				return "", "", nil, activeToken, false, fmt.Errorf("Token refresh failed: %v", refreshErr)
			}
		}
	}

	if err != nil {
		var vErr *account.AccountValidationError
		if errors.As(err, &vErr) {
			return "", "", nil, activeToken, false, &account.AccountValidationError{
				Message:       fmt.Sprintf("GCP loadCodeAssist failed: %v", vErr.Message),
				ValidationURL: vErr.ValidationURL,
			}
		}
		return "", "", nil, activeToken, false, fmt.Errorf("GCP loadCodeAssist failed: %v", err)
	}

	if project != "" && !isPlaceholderOrSharedProject(project) {
		q.SetCapturedProject(acc.Email, project)
	}
	if isPlaceholderOrSharedProject(project) {
		customProj := acc.ProjectID
		if customProj == "" {
			customProj = q.GetStoredProject(acc.Email)
		}
		if !isPlaceholderOrSharedProject(customProj) {
			project = customProj
		}
	}

	if isAntigravity && project != "" && tier != "" {
		q.setCachedLoadInfo(acc, project, tier, credits)
	}
	return project, tier, credits, activeToken, false, nil
}
