package quota

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"antigravity-proxy/internal/account"
)

const (
	// BankedResetIneligibleUsageBelowThreshold 对应官方枚举 QUOTA_SUMMARY_BANKED_RESET_INELIGIBLE_REASON_USAGE_BELOW_THRESHOLD (1)
	BankedResetIneligibleUsageBelowThreshold = "USAGE_BELOW_THRESHOLD"
	// BankedResetIneligiblePlanManagerOnly 对应官方枚举 QUOTA_SUMMARY_BANKED_RESET_INELIGIBLE_REASON_PLAN_MANAGER_ONLY (2)
	BankedResetIneligiblePlanManagerOnly = "PLAN_MANAGER_ONLY"
)

// QuotaBankedResetRaw 代表 retrieveUserQuotaSummary / claimBankedQuotaReset 返回的单条储备重置原始 JSON。
// IneligibleReason 与 RemainingCount 使用 json.RawMessage 兼容 protojson 字符串与整型双格式。
type QuotaBankedResetRaw struct {
	ResetID          string          `json:"resetId"`
	DisplayLabel     string          `json:"displayLabel"`
	ExpireTime       string          `json:"expireTime"`
	Claimable        bool            `json:"claimable"`
	IneligibleReason json.RawMessage `json:"ineligibleReason"`
	RemainingCount   json.RawMessage `json:"remainingCount"`
	BucketIDs        []string        `json:"bucketIds"`
}

// normalizeBankedResetIneligibleReason 将上游返回的枚举字符串或整数规整为统一常量，
// 兼容 v1internal (QUOTA_SUMMARY_BANKED_RESET_INELIGIBLE_REASON_*)、v1main 短名及 proto3 整数值。
func normalizeBankedResetIneligibleReason(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var num int
	if err := json.Unmarshal(raw, &num); err == nil {
		switch num {
		case 1:
			return BankedResetIneligibleUsageBelowThreshold
		case 2:
			return BankedResetIneligiblePlanManagerOnly
		default:
			return ""
		}
	}
	var str string
	if err := json.Unmarshal(raw, &str); err != nil {
		return ""
	}
	upper := strings.ToUpper(strings.TrimSpace(str))
	switch {
	case upper == "",
		upper == "0",
		strings.HasSuffix(upper, "_UNSPECIFIED"),
		upper == "UNSPECIFIED":
		return ""
	case upper == "1",
		upper == BankedResetIneligibleUsageBelowThreshold,
		strings.HasSuffix(upper, "_"+BankedResetIneligibleUsageBelowThreshold):
		return BankedResetIneligibleUsageBelowThreshold
	case upper == "2",
		upper == BankedResetIneligiblePlanManagerOnly,
		strings.HasSuffix(upper, "_"+BankedResetIneligiblePlanManagerOnly):
		return BankedResetIneligiblePlanManagerOnly
	default:
		return upper
	}
}

func parseFlexibleInt(raw json.RawMessage) int {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		return n
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if parsed, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			return parsed
		}
	}
	return 0
}

func parseBankedResetExpireUnix(expireTime string) (int64, bool) {
	s := strings.TrimSpace(expireTime)
	if s == "" {
		return 0, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.Parse(time.RFC3339, s)
		if err != nil {
			return 0, false
		}
	}
	return t.UnixNano(), true
}

// ParseBankedResets 从 retrieveUserQuotaSummary 响应体中提取有效的储备重置列表：
// 过滤 remainingCount <= 0 或 resetId 为空的条目，并按 expireTime 升序（无过期时间置后）、resetId 升序排列，
// 与官方客户端 $Sc 选择「最快过期重置券」的排序口径完全一致。
func ParseBankedResets(resBytes []byte) []account.BankedQuotaReset {
	if len(resBytes) == 0 {
		return nil
	}
	var summaryResp RetrieveUserQuotaSummaryResponse
	if err := json.Unmarshal(resBytes, &summaryResp); err != nil || len(summaryResp.BankedResets) == 0 {
		return nil
	}
	return convertAndSortBankedResets(summaryResp.BankedResets)
}

func convertAndSortBankedResets(raws []QuotaBankedResetRaw) []account.BankedQuotaReset {
	out := make([]account.BankedQuotaReset, 0, len(raws))
	for _, r := range raws {
		resetID := strings.TrimSpace(r.ResetID)
		count := parseFlexibleInt(r.RemainingCount)
		if resetID == "" || count <= 0 {
			continue
		}
		var bucketIDs []string
		for _, bid := range r.BucketIDs {
			trimmed := strings.TrimSpace(bid)
			if trimmed != "" {
				bucketIDs = append(bucketIDs, trimmed)
			}
		}
		out = append(out, account.BankedQuotaReset{
			ResetID:          resetID,
			DisplayLabel:     strings.TrimSpace(r.DisplayLabel),
			ExpireTime:       strings.TrimSpace(r.ExpireTime),
			Claimable:        r.Claimable,
			IneligibleReason: normalizeBankedResetIneligibleReason(r.IneligibleReason),
			RemainingCount:   count,
			BucketIDs:        bucketIDs,
		})
	}
	if len(out) == 0 {
		return nil
	}
	sort.SliceStable(out, func(i, j int) bool {
		ti, oki := parseBankedResetExpireUnix(out[i].ExpireTime)
		tj, okj := parseBankedResetExpireUnix(out[j].ExpireTime)
		if oki != okj {
			return oki
		}
		if oki && ti != tj {
			return ti < tj
		}
		return out[i].ResetID < out[j].ResetID
	})
	return out
}

type claimBankedQuotaResetResponse struct {
	QuotaSummary json.RawMessage `json:"quotaSummary"`
	Error        *struct {
		Code    int    `json:"code"`
		Status  string `json:"status"`
		Message string `json:"message"`
	} `json:"error"`
}

func isClaimAuthOrCacheError(status int, rpcErrStatus, rpcErrMsg string) bool {
	if status == 401 || status == 403 {
		return true
	}
	upperStatus := strings.ToUpper(strings.TrimSpace(rpcErrStatus))
	if upperStatus == "UNAUTHENTICATED" {
		return true
	}
	lowerMsg := strings.ToLower(rpcErrMsg)
	return strings.Contains(lowerMsg, "invalid credentials") ||
		strings.Contains(lowerMsg, "unauthenticated") ||
		strings.Contains(lowerMsg, "token expired")
}

// ClaimBankedQuotaReset 调用官方 /v1internal:claimBankedQuotaReset 主动兑换指定 Antigravity 账号的一张储备重置券。
//
// 安全与协议对齐：
//  1. 严格校验 provider == "antigravity" 且 resetID 非空；
//  2. 复用 resolveAntigravityLoadInfo 获取账号专属 ProjectID 与会话缓存，绝不跨号共用共享项目；
//  3. 复用单账号独立连接池 (X-Internal-Account-Key) 与动态 Hub User-Agent；
//  4. 携带标准 UUIDv4 requestId 作为幂等键；若遇 401 Token 过期，刷新 Token 后使用完全相同的 requestId 重放一次；
//  5. 兑换成功后优先解析响应内附带的 quotaSummary（含最新 Buckets 与 BankedResets），若上游未内嵌摘要则回退调用 FetchQuota。
func (q *QuotaService) ClaimBankedQuotaReset(
	acc *account.Account,
	resetID string,
	requestID string,
	refreshCallback func(*account.Account) (string, error),
	updateTokenCallback func(string, string),
) (*account.QuotaResult, error) {
	if q == nil {
		return nil, errors.New("quota service unavailable")
	}
	if acc == nil {
		return nil, errors.New("账号不存在")
	}
	if !strings.EqualFold(strings.TrimSpace(acc.Provider), "antigravity") {
		return nil, errors.New("仅 Antigravity 官方账号支持储备重置")
	}
	resetID = strings.TrimSpace(resetID)
	if resetID == "" {
		return nil, errors.New("缺少 resetId 参数")
	}
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		requestID = account.NewAntigravityUUIDv4()
	}

	token := acc.GetAccessToken()
	project, tier, credits, activeToken, fromCache, err := q.resolveAntigravityLoadInfo(
		acc,
		token,
		true,
		refreshCallback,
		updateTokenCallback,
	)
	if err != nil {
		return nil, err
	}

	baseURL := q.upstreamBaseURL("daily-cloudcode-pa.googleapis.com")
	endpointURL := baseURL + "/v1internal:claimBankedQuotaReset"

	doClaim := func(curToken, curProject string) (int, []byte, map[string]string, error) {
		headers := q.antigravityUpstreamHeaders("claimBankedQuotaReset", curToken)
		if acc.ID != "" {
			headers["X-Internal-Account-Key"] = acc.ID
		}
		reqBody := map[string]interface{}{
			"resetId":   resetID,
			"requestId": requestID,
		}
		if curProject != "" {
			reqBody["project"] = curProject
		}
		status, resBytes, reqErr := postJson(endpointURL, reqBody, headers)
		return status, resBytes, headers, reqErr
	}

	status, resBytes, headers, err := doClaim(activeToken, project)
	if err != nil {
		return nil, fmt.Errorf("claimBankedQuotaReset request failed: %w", err)
	}

	var parsed claimBankedQuotaResetResponse
	_ = json.Unmarshal(resBytes, &parsed)

	validationURL := ExtractValidationURL(resBytes)
	if validationURL != "" {
		msg := fmt.Sprintf("claimBankedQuotaReset HTTP %d: Verify your account to continue.", status)
		if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
			msg = parsed.Error.Message
		}
		return nil, &account.AccountValidationError{
			Message:       msg,
			ValidationURL: validationURL,
		}
	}

	rpcErrStatus := ""
	rpcErrMsg := ""
	if parsed.Error != nil {
		rpcErrStatus = parsed.Error.Status
		rpcErrMsg = parsed.Error.Message
	}

	// 遇到 401/未授权（或命中陈旧缓存项目导致报错）时：失效缓存、按需刷新 Token，并用完全相同的 requestId 幂等重试一次。
	if (status != 200 || parsed.Error != nil) && (isClaimAuthOrCacheError(status, rpcErrStatus, rpcErrMsg) || fromCache) {
		needRetry := false
		if fromCache {
			q.InvalidateLoadCache(acc)
			newProj, newTier, newCredits, newTok, _, loadErr := q.resolveAntigravityLoadInfo(
				acc,
				activeToken,
				true,
				refreshCallback,
				updateTokenCallback,
			)
			if loadErr == nil {
				project, tier, credits, activeToken = newProj, newTier, newCredits, newTok
				needRetry = true
			}
		} else if isClaimAuthOrCacheError(status, rpcErrStatus, rpcErrMsg) && acc.GetRefreshToken() != "" && refreshCallback != nil {
			newTok, refErr := refreshCallback(acc)
			if refErr == nil && strings.TrimSpace(newTok) != "" {
				activeToken = newTok
				if updateTokenCallback != nil {
					updateTokenCallback(acc.ID, newTok)
				}
				needRetry = true
			}
		}
		if needRetry {
			status, resBytes, headers, err = doClaim(activeToken, project)
			if err != nil {
				return nil, fmt.Errorf("claimBankedQuotaReset retry failed: %w", err)
			}
			parsed = claimBankedQuotaResetResponse{}
			_ = json.Unmarshal(resBytes, &parsed)
			if valURL := ExtractValidationURL(resBytes); valURL != "" {
				msg := fmt.Sprintf("claimBankedQuotaReset HTTP %d: Verify your account to continue.", status)
				if parsed.Error != nil && strings.TrimSpace(parsed.Error.Message) != "" {
					msg = parsed.Error.Message
				}
				return nil, &account.AccountValidationError{
					Message:       msg,
					ValidationURL: valURL,
				}
			}
		}
	}

	if parsed.Error != nil {
		if strings.Contains(parsed.Error.Message, "Verify your account") {
			return nil, &account.AccountValidationError{
				Message:       parsed.Error.Message,
				ValidationURL: ExtractValidationURL(resBytes),
			}
		}
		if strings.TrimSpace(parsed.Error.Message) != "" {
			return nil, fmt.Errorf("claimBankedQuotaReset failed: %s", parsed.Error.Message)
		}
		return nil, fmt.Errorf("claimBankedQuotaReset RPC error %d (%s)", parsed.Error.Code, parsed.Error.Status)
	}

	if status != 200 {
		return nil, fmt.Errorf("claimBankedQuotaReset HTTP %d", status)
	}

	// 解析响应内嵌的 quotaSummary（与官方客户端 Znb 逻辑一致：若缺失则自动回退 FetchQuota 刷新最新状态）
	summaryBytes := bytesTrimSpace(parsed.QuotaSummary)
	if len(summaryBytes) > 0 && string(summaryBytes) != "null" {
		summaryBuckets := ParseUserQuotaSummary(summaryBytes)
		bankedResets := ParseBankedResets(summaryBytes)
		if len(summaryBuckets) > 0 {
			buckets := summaryBuckets
			if !HasGeminiGroup(summaryBuckets) {
				detailEndpoint := baseURL + "/v1internal:retrieveUserQuota"
				detailBody := q.retrieveQuotaBody(project)
				statusDetail, detailBytes, errDetail := postJson(detailEndpoint, detailBody, headers)
				if errDetail == nil && statusDetail == 200 {
					if merged := MergeQuotaBuckets(summaryBuckets, detailBytes); len(merged) > 0 {
						buckets = merged
					}
				}
			}
			return &account.QuotaResult{
				Buckets:      buckets,
				BankedResets: bankedResets,
				Tier:         tier,
				Credits:      credits,
			}, nil
		}
	}

	// 上游未在响应中内嵌 quotaSummary 时，直接回退 FetchQuota 拉取最新配额与剩余储备重置次数
	return q.FetchQuota(acc, refreshCallback, updateTokenCallback)
}

func bytesTrimSpace(raw []byte) []byte {
	return []byte(strings.TrimSpace(string(raw)))
}

// SetUpstreamBaseOverrideForTest 仅用于跨包单元测试注入本地 httptest 服务地址，严禁用于生产路径。
func (q *QuotaService) SetUpstreamBaseOverrideForTest(baseURL string) {
	if q == nil {
		return
	}
	q.Lock()
	q.upstreamBaseOverride = strings.TrimSpace(baseURL)
	q.Unlock()
}
