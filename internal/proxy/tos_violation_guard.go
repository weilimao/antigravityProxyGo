package proxy

import (
	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/quota"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// tos_violation_guard.go: HTTP 403 账号级风控错误分类（TOS_VIOLATION / VALIDATION_REQUIRED /
// ACCOUNT_FORBIDDEN）、隔离处置以及响应 Trailer 统一写回助手。
// 目的：避免号池账号返回 403 TOS_VIOLATION 时直接透传回 Antigravity v2.38.0 客户端
// 触发 observeTosViolationBody / SetOnTosViolation 本地封控锁死，而是无感切换可用账号重试。

const (
	errTosViolationSentinel       = "TOS_VIOLATION"
	errValidationRequiredSentinel = "VALIDATION_REQUIRED"
	errAccountForbiddenSentinel   = "ACCOUNT_FORBIDDEN"
)

// classifyAccountForbidden403 在已排除积分/配额/速率限制的前提下，对上游 403 响应体进行精准归类：
//  1. 命中 TOS 违规标识（TOS_VIOLATION / TOS_VIOLATION_CONTACT_SUPPORT 等）-> TOS_VIOLATION；
//  2. 命中人机验证标识（VALIDATION_REQUIRED / Verify your account / validation_url）-> VALIDATION_REQUIRED + 提取出的验证 URL；
//  3. 其余非配额类 403（PERMISSION_DENIED 等）-> ACCOUNT_FORBIDDEN。
func classifyAccountForbidden403(rawBody []byte) (string, string) {
	bodyStr := string(rawBody)
	upper := strings.ToUpper(bodyStr)
	lower := strings.ToLower(bodyStr)

	if strings.Contains(upper, "TOS_VIOLATION") ||
		strings.Contains(lower, "tos_violation") ||
		strings.Contains(lower, "terms_of_service") ||
		strings.Contains(lower, "violated our terms") ||
		strings.Contains(lower, "violation of google") {
		return errTosViolationSentinel, ""
	}

	valURL := quota.ExtractValidationURL(rawBody)
	if valURL != "" ||
		strings.Contains(upper, "VALIDATION_REQUIRED") ||
		strings.Contains(lower, "verify your account") {
		return errValidationRequiredSentinel, valURL
	}

	return errAccountForbiddenSentinel, ""
}

// isAccount403IsolationSentinel 判断错误哨兵是否属于需要账号级隔离切号的 403 错误。
func isAccount403IsolationSentinel(errStr string) bool {
	return errStr == errTosViolationSentinel ||
		errStr == errValidationRequiredSentinel ||
		errStr == errAccountForbiddenSentinel
}

// handleAccount403Isolation 对触发 403 账号级风控的池内账号实施对应级别隔离，并从当前会话排除以触发切号重试。
func (sc *serveContext) handleAccount403Isolation(acc *account.Account, errStr string) bool {
	if acc == nil {
		return false
	}
	accID := acc.ID
	email := acc.Email

	switch errStr {
	case errTosViolationSentinel:
		sc.h.logFn(fmt.Sprintf("🚫 [TOS 风控隔离] 账号 %s 返回 403 TOS_VIOLATION，已自动停用该账号并解绑会话，切换其他可用账号重试（阻止向客户端透传）...", email))
		sc.h.accountMgr.UpdateAccountEnabled(accID, false)
	case errValidationRequiredSentinel:
		if sc.lastValidationURL != "" {
			sc.h.accountMgr.UpdateAccountValidationURL(accID, sc.lastValidationURL)
			sc.h.logFn(fmt.Sprintf("🛡️ [人机验证隔离] 账号 %s 返回 403 VALIDATION_REQUIRED，已保存验证链接并挂起 30 分钟冷静期，切换其他可用账号重试...", email))
		} else {
			sc.h.logFn(fmt.Sprintf("🛡️ [人机验证隔离] 账号 %s 返回 403 VALIDATION_REQUIRED，已挂起 30 分钟冷静期，切换其他可用账号重试...", email))
		}
		sc.h.accountMgr.SetAccountCooldown(accID, time.Now().UnixNano()/1e6+30*60*1000, sc.currentModel)
	case errAccountForbiddenSentinel:
		sc.h.logFn(fmt.Sprintf("⚠️ [权限隔离] 账号 %s 返回 403 拒绝访问，已标记 5 分钟冷静期并切换其他可用账号重试...", email))
		sc.h.accountMgr.SetAccountCooldown(accID, time.Now().UnixNano()/1e6+5*60*1000, sc.currentModel)
	default:
		return false
	}

	if sc.h.sessionRouter != nil {
		sc.h.sessionRouter.UnbindSession(sc.sessionKey)
	}
	sc.markAccountExcluded(accID)
	return true
}

// writeBufferedResponseWithTrailers 统一回写非流式上游响应头、状态码、主体及 HTTP/2 Trailer（如 gRPC Grpc-Status）。
func writeBufferedResponseWithTrailers(w http.ResponseWriter, status int, headers, trailers http.Header, body []byte) {
	for k, values := range headers {
		for _, v := range values {
			w.Header().Add(k, v)
		}
	}
	for k := range trailers {
		w.Header().Add("Trailer", k)
	}
	if status <= 0 {
		status = http.StatusBadGateway
	}
	w.WriteHeader(status)
	if len(body) > 0 {
		_, _ = w.Write(body)
	}
	for k, values := range trailers {
		w.Header()[http.CanonicalHeaderKey(k)] = append([]string(nil), values...)
	}
}
