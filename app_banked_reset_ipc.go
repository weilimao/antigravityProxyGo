package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"antigravity-proxy/internal/account"
)

// app_banked_reset_ipc.go 处理 Antigravity 账号「储备重置（Banked Resets）」主动兑换 IPC。
// 严格限定单账号手动触发，不提供批量自动触发接口，防止误消耗不可逆的储备重置次数。
func (a *App) handleBankedResetIPC(channel string, args []interface{}) (string, bool, error) {
	if channel != "quota:claim-banked-reset" {
		return "", false, nil
	}

	marshalResponse := func(val interface{}) (string, bool, error) {
		b, err := json.Marshal(val)
		if err != nil {
			return `{"success":false,"error":"JSON serialization error"}`, true, nil
		}
		return string(b), true, nil
	}

	var payload struct {
		AccountID string `json:"accountId"`
		ResetID   string `json:"resetId"`
		RequestID string `json:"requestId"`
	}
	if len(args) > 0 {
		if _, isStr := args[0].(string); isStr {
			payload.AccountID = args[0].(string)
			if len(args) > 1 {
				if s, ok := args[1].(string); ok {
					payload.ResetID = s
				}
			}
			if len(args) > 2 {
				if s, ok := args[2].(string); ok {
					payload.RequestID = s
				}
			}
		} else {
			raw, _ := json.Marshal(args[0])
			_ = json.Unmarshal(raw, &payload)
		}
	}

	accID := strings.TrimSpace(payload.AccountID)
	resetID := strings.TrimSpace(payload.ResetID)
	requestID := strings.TrimSpace(payload.RequestID)

	if accID == "" {
		return marshalResponse(map[string]interface{}{"success": false, "error": "缺少账号 ID"})
	}
	if resetID == "" {
		return marshalResponse(map[string]interface{}{"success": false, "error": "缺少 resetId 参数"})
	}
	if a.accountMgr == nil || a.quotaSvc == nil {
		return marshalResponse(map[string]interface{}{"success": false, "error": "账号或配额服务未初始化"})
	}

	acc := a.accountMgr.GetAccountByID(accID)
	if acc == nil {
		return marshalResponse(map[string]interface{}{"success": false, "error": "未找到对应的账号"})
	}
	if !strings.EqualFold(strings.TrimSpace(acc.Provider), "antigravity") {
		return marshalResponse(map[string]interface{}{"success": false, "error": "仅 Antigravity 官方账号支持储备重置"})
	}

	var refreshFn func(*account.Account) (string, error)
	if a.authMgr != nil {
		refreshFn = a.authMgr.RefreshToken
	} else if a.accountMgr.RefreshToken != nil {
		refreshFn = a.accountMgr.RefreshToken
	}

	a.AddLog(fmt.Sprintf("🎁 [储备重置] 正在为账号 %s 兑换储备重置 (resetId=%s)...", acc.Email, resetID))

	res, err := a.quotaSvc.ClaimBankedQuotaReset(
		acc,
		resetID,
		requestID,
		refreshFn,
		a.accountMgr.UpdateAccessToken,
	)
	if err != nil {
		a.AddLog(fmt.Sprintf("❌ [储备重置] 账号 %s 兑换失败: %v", acc.Email, err))
		resp := map[string]interface{}{
			"success": false,
			"error":   err.Error(),
		}
		var valErr *account.AccountValidationError
		if errors.As(err, &valErr) && valErr.ValidationURL != "" {
			resp["validationUrl"] = valErr.ValidationURL
			a.accountMgr.UpdateAccountValidationURL(accID, valErr.ValidationURL)
			a.AddLog(fmt.Sprintf("⚠️ [人机验证] 账号 %s 在兑换储备重置时触发安全验证，已提取验证链接", acc.Email))
		}
		return marshalResponse(resp)
	}

	a.accountMgr.UpdateAccountValidationURL(accID, "")
	// UpdateAccountQuota 会按最新 Buckets 逐族判定并精准解除已恢复模型族的冷却状态，
	// 不会误清未被本次重置覆盖且仍处于 0% 耗尽态的其它模型族冷却。
	a.accountMgr.UpdateAccountQuota(accID, res)
	a.emitAccountsRes()

	remainingTotal := countTotalBankedResets(res.BankedResets)
	a.AddLog(fmt.Sprintf("✅ [储备重置] 账号 %s 兑换成功！配额已同步更新，当前剩余储备重置次数: %d", acc.Email, remainingTotal))

	return marshalResponse(map[string]interface{}{
		"success":      true,
		"buckets":      res.Buckets,
		"bankedResets": res.BankedResets,
		"tier":         res.Tier,
		"credits":      res.Credits,
	})
}

// countTotalBankedResets 统计账号当前有效的储备重置总次数（忽略空 resetId 或 <=0 异常项）。
func countTotalBankedResets(resets []account.BankedQuotaReset) int {
	total := 0
	for _, r := range resets {
		if strings.TrimSpace(r.ResetID) == "" || r.RemainingCount <= 0 {
			continue
		}
		total += r.RemainingCount
	}
	return total
}
