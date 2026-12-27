package proxy

import (
	"antigravity-proxy/internal/account"
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

// idle_compact_routing.go: 预压缩摘要请求的选号路由（只读预演、严禁提前写入 sessionMap）、
// 弹性超时计算以及流中失败真实状态码归类逻辑。

// resolveSummaryTimeout 根据上下文体量弹性计算摘要上游超时阈值，
// 避免 200k~500k tokens 大上下文在固定 35s 内被提前截断。
func resolveSummaryTimeout(contextTokens int) time.Duration {
	if contextTokens >= idleCompactLargeContextThreshold {
		return idleCompactLargeSummaryTimeout
	}
	return idleCompactSummaryTimeout
}

// resolveSummaryLogStatusCode 将摘要请求在读流或发送阶段遇到的错误映射为真实 HTTP 状态码，
// 防止读流超时/取消/中断被误记为 HTTP 200 且 ↑0 ↓0。
func resolveSummaryLogStatusCode(statusCode int, reqErr error) int {
	if reqErr == nil {
		return statusCode
	}
	if errors.Is(reqErr, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout
	}
	if errors.Is(reqErr, context.Canceled) {
		return 499
	}
	if statusCode == 0 || (statusCode >= 200 && statusCode < 300) {
		return http.StatusBadGateway
	}
	return statusCode
}

func poolAllProbedRejectModel(accounts []*account.Account, model string) bool {
	if len(accounts) == 0 {
		return false
	}
	anyKnown := false
	for _, acc := range accounts {
		if acc == nil {
			continue
		}
		known, supported := acc.ExplicitlySupportsModel(model)
		if known {
			anyKnown = true
			if supported {
				return false
			}
		}
	}
	return anyKnown
}

func filterIdleCompactExcluded(accounts []*account.Account, excluded map[string]bool) []*account.Account {
	if len(excluded) == 0 || len(accounts) == 0 {
		return accounts
	}
	out := make([]*account.Account, 0, len(accounts))
	for _, a := range accounts {
		if a != nil && !excluded[a.ID] {
			out = append(out, a)
		}
	}
	return out
}

func (ic *IdleCompactor) getFilteredAccountsForModel(channel, model string, excluded map[string]bool) []*account.Account {
	if ic.accountMgr == nil || strings.TrimSpace(model) == "" {
		return nil
	}
	avail := filterIdleCompactExcluded(ic.accountMgr.GetAvailableAccountsForChannel(channel, model), excluded)
	if !ic.isChannelPoolEnabled(channel) && len(avail) > 1 {
		avail = avail[:1]
	}
	if poolAllProbedRejectModel(avail, model) {
		return nil
	}
	return avail
}

func isValidSummaryFallbackModel(model string) bool {
	m := strings.TrimSpace(model)
	return m != "" && m != "unknown" && m != "antigravity-core"
}

// pickSummaryAccountAndModel 严格保持「摘要账号 == 后续主对话账号」同号一致：
//   - 若指定 PreferredAccountID（切号压缩）或存在粘性绑定，且该账号不支持摘要模型，则就地回退到主模型，
//     绝不跨借号池其他账号发起摘要；
//   - 冷启动未绑定时，优先挑选同时支持摘要模型与主模型的交集账号执行只读预演（PreviewAssignAccount），
//     绝不在摘要成功前提前写入 sessionMap 占号，由主请求真正进入路由时完成绑定。
func (ic *IdleCompactor) pickSummaryAccountAndModel(
	channel, sessionKey, currentModel, summaryModel string,
	meta IdleCompactRequestMeta,
) (*account.Account, string) {
	effective := strings.TrimSpace(summaryModel)
	mainModel := strings.TrimSpace(currentModel)
	hasMainFallback := isValidSummaryFallbackModel(mainModel) && !strings.EqualFold(mainModel, effective)

	summaryAvail := ic.getFilteredAccountsForModel(channel, effective, meta.ExcludedAccountIDs)
	var mainAvail []*account.Account
	if hasMainFallback {
		mainAvail = ic.getFilteredAccountsForModel(channel, mainModel, meta.ExcludedAccountIDs)
	} else {
		mainAvail = summaryAvail
	}

	// 1. 显式指定目标账号（如跨账号切换压缩）：仅围绕该账号匹配，必要时降级主模型
	if meta.PreferredAccountID != "" {
		for _, a := range summaryAvail {
			if a != nil && a.ID == meta.PreferredAccountID {
				return a, effective
			}
		}
		if hasMainFallback {
			for _, a := range mainAvail {
				if a != nil && a.ID == meta.PreferredAccountID {
					ic.logf("⚠️ [超时自动压缩] 切号目标账号 %s 不支持摘要模型 %s，已回退当前对话主模型 %s 保持同号",
						a.Email, effective, mainModel)
					return a, mainModel
				}
			}
		}
		return nil, effective
	}

	// 2. 已有粘性会话绑定：优先延续原会话账号，避免中途换号摘要
	if ic.sessionRouter != nil {
		if sticky := ic.sessionRouter.FindStickyAccount(sessionKey, summaryAvail); sticky != nil {
			return sticky, effective
		}
		if hasMainFallback {
			if sticky := ic.sessionRouter.FindStickyAccount(sessionKey, mainAvail); sticky != nil {
				ic.logf("⚠️ [超时自动压缩] 会话绑定账号 %s 不支持摘要模型 %s，已回退主模型 %s 保持同号一致",
					sticky.Email, effective, mainModel)
				return sticky, mainModel
			}
		}
	}

	// 3. 冷恢复 / 未绑定：严禁异号借用，优先交集只读预演，无交集时回退主模型
	limit := ic.accountMgr.GetAntigravityMaxConcurrency()
	if channel == "project" {
		limit = ic.accountMgr.GetProjectMaxConcurrency()
	}

	if hasMainFallback {
		mainSet := make(map[string]bool, len(mainAvail))
		for _, ma := range mainAvail {
			if ma != nil {
				mainSet[ma.ID] = true
			}
		}
		var common []*account.Account
		for _, sa := range summaryAvail {
			if sa != nil && mainSet[sa.ID] {
				common = append(common, sa)
			}
		}
		if len(common) > 0 {
			candidates := ic.accountMgr.FilterByConcurrency(common, limit)
			if len(candidates) == 0 {
				candidates = common
			}
			if ic.sessionRouter != nil {
				routable := ic.accountMgr.SelectPriorityTierAccounts(candidates, channel, mainModel)
				if assigned := ic.sessionRouter.PreviewAssignAccount(sessionKey, routable); assigned != nil {
					return assigned, effective
				}
			}
			return ic.accountMgr.LeastLoadedAccount(candidates), effective
		}
		if len(mainAvail) > 0 {
			ic.logf("⚠️ [超时自动压缩] 摘要模型 %s 与主模型 %s 无同号交集，已自动回退主模型以保证单号对齐", effective, mainModel)
			effective = mainModel
			summaryAvail = mainAvail
		}
	}

	if len(summaryAvail) == 0 {
		return nil, effective
	}
	candidates := ic.accountMgr.FilterByConcurrency(summaryAvail, limit)
	if len(candidates) == 0 {
		candidates = summaryAvail
	}
	if ic.sessionRouter != nil {
		tierModel := effective
		if isValidSummaryFallbackModel(mainModel) {
			tierModel = mainModel
		}
		routable := ic.accountMgr.SelectPriorityTierAccounts(candidates, channel, tierModel)
		if assigned := ic.sessionRouter.PreviewAssignAccount(sessionKey, routable); assigned != nil {
			return assigned, effective
		}
	}
	return ic.accountMgr.LeastLoadedAccount(candidates), effective
}

func (ic *IdleCompactor) isChannelPoolEnabled(channel string) bool {
	if ic.accountMgr == nil {
		return false
	}
	if channel == "project" {
		return ic.accountMgr.GetProjectPoolMode()
	}
	return ic.accountMgr.GetPoolMode()
}
