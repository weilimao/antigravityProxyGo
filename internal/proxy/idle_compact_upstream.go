package proxy

import (
	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
	"antigravity-proxy/internal/quota"
	"antigravity-proxy/internal/stats"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// IdleCompactRequestMeta 携带入站主请求协议上下文，用于使代理触发的摘要压缩请求
// 在目标 Host、User-Agent、请求头、Project 隔离与上下文信封字段上与官方原生压缩严格对齐。
type IdleCompactRequestMeta struct {
	TargetHost            string
	InboundUserAgent      string
	InboundHeaders        http.Header
	RawBodyProject        string
	RawTopUserAgent       string
	RawEnabledCreditTypes []string
	RawSystemInstruction  json.RawMessage
	AccountSwitching      bool
	Channel               string
	PreferredAccountID    string
	ExcludedAccountIDs    map[string]bool
	OnAccountRejected     func(accountID string)
}

func enrichIdleCompactRequestMeta(meta IdleCompactRequestMeta, env *contentsEnvelope) IdleCompactRequestMeta {
	if env == nil {
		return meta
	}
	if meta.RawBodyProject == "" {
		if rawProj, ok := env.topMap["project"]; ok {
			var proj string
			if json.Unmarshal(rawProj, &proj) == nil {
				meta.RawBodyProject = strings.TrimSpace(proj)
			}
		}
	}
	if meta.RawTopUserAgent == "" {
		if rawUA, ok := env.topMap["userAgent"]; ok {
			var ua string
			if json.Unmarshal(rawUA, &ua) == nil {
				meta.RawTopUserAgent = strings.TrimSpace(ua)
			}
		}
	}
	if len(meta.RawEnabledCreditTypes) == 0 {
		if rawCredits, ok := env.topMap["enabledCreditTypes"]; ok {
			var credits []string
			if json.Unmarshal(rawCredits, &credits) == nil && len(credits) > 0 {
				meta.RawEnabledCreditTypes = credits
			}
		}
	}
	if len(meta.RawSystemInstruction) == 0 {
		var rawSys json.RawMessage
		var ok bool
		if env.isWrapped && env.innerMap != nil {
			rawSys, ok = env.innerMap["systemInstruction"]
		} else {
			rawSys, ok = env.topMap["systemInstruction"]
		}
		if ok && len(bytes.TrimSpace(rawSys)) > 0 && string(bytes.TrimSpace(rawSys)) != "null" {
			meta.RawSystemInstruction = rawSys
		}
	}
	return meta
}

func (ic *IdleCompactor) defaultSummaryCallerWithMeta(
	ctx context.Context,
	sessionKey string,
	currentModel string,
	summaryModel string,
	summaryContents []json.RawMessage,
	meta IdleCompactRequestMeta,
) (string, string, error) {
	if ic.accountMgr == nil {
		return "", "", errors.New("account manager is nil")
	}

	channel := strings.TrimSpace(meta.Channel)
	if channel != "project" && channel != "antigravity" {
		channel = ic.accountMgr.GetActiveChannel()
	}
	if channel != "project" && channel != "antigravity" {
		channel = "antigravity"
	}

	effectiveModel := strings.TrimSpace(summaryModel)
	acc, effectiveModel := ic.pickSummaryAccountAndModel(channel, sessionKey, currentModel, effectiveModel, meta)
	if acc == nil {
		return "", effectiveModel, fmt.Errorf("no available aligned account for summary model %s", effectiveModel)
	}

	ic.accountMgr.AcquireAccount(acc.ID)
	defer ic.accountMgr.ReleaseAccount(acc.ID)

	ic.mu.Lock()
	refreshFn := ic.tokenRefresh
	ic.mu.Unlock()

	token := strings.TrimSpace(acc.GetAccessToken())
	refreshedOnce := false
	if token == "" && refreshFn != nil {
		if newTok, rErr := refreshFn(acc); rErr == nil && strings.TrimSpace(newTok) != "" {
			token = strings.TrimSpace(newTok)
			acc.SetAccessToken(token)
			ic.accountMgr.UpdateAccessToken(acc.ID, token)
			refreshedOnce = true
		}
	}
	if token == "" {
		return "", effectiveModel, fmt.Errorf("account %s has empty access token", acc.Email)
	}

	accKey := resolveSummaryAccountKey(acc)
	reqID := account.NewAntigravityRequestID("checkpoint")
	targetURL, payloadBytes, err := ic.buildSummaryUpstreamRequest(acc, sessionKey, effectiveModel, reqID, summaryContents, meta)
	if err != nil {
		return "", effectiveModel, err
	}

	outboundUA := ic.resolveSummaryOutboundUA(meta.InboundUserAgent)
	httpClient := ic.resolveHTTPClient(accKey)

	outboundHeaders, statusCode, respBody, firstByteMs, durationMs, err := ic.executeSummaryHTTP(ctx, httpClient, acc, accKey, targetURL, token, outboundUA, meta.InboundHeaders, payloadBytes)
	if statusCode == http.StatusUnauthorized && !refreshedOnce && refreshFn != nil {
		if newTok, rErr := refreshFn(acc); rErr == nil && strings.TrimSpace(newTok) != "" {
			token = strings.TrimSpace(newTok)
			acc.SetAccessToken(token)
			ic.accountMgr.UpdateAccessToken(acc.ID, token)
			outboundHeaders, statusCode, respBody, firstByteMs, durationMs, err = ic.executeSummaryHTTP(ctx, httpClient, acc, accKey, targetURL, token, outboundUA, meta.InboundHeaders, payloadBytes)
		}
	}

	// 将本次摘要请求记入请求日志并打标 IsCompact=true（成功与失败均落库可见）
	ic.recordSummaryRequestLog(targetURL, sessionKey, effectiveModel, reqID, acc, outboundHeaders, payloadBytes, statusCode, respBody, firstByteMs, durationMs, err)

	if err != nil {
		return "", effectiveModel, err
	}
	if statusCode != http.StatusOK {
		ic.handleSummaryUpstreamError(sessionKey, currentModel, effectiveModel, acc, statusCode, respBody, meta.OnAccountRejected)
		snippet := string(respBody)
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		return "", effectiveModel, fmt.Errorf("HTTP %d: %s", statusCode, snippet)
	}

	text, err := extractSummaryTextFromResponse(respBody)
	return text, effectiveModel, err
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
//   - 冷启动未绑定时，优先挑选同时支持摘要模型与主模型的交集账号并绑定；若交集为空则回退主模型单池选号绑定。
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

	// 3. 冷恢复 / 未绑定：严禁异号借用，优先交集绑定，无交集时回退主模型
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
				if assigned := ic.sessionRouter.GetOrAssignAccount(sessionKey, routable, nil); assigned != nil {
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
		if assigned := ic.sessionRouter.GetOrAssignAccount(sessionKey, routable, nil); assigned != nil {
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

func resolveSummaryAccountKey(acc *account.Account) string {
	if acc == nil {
		return ""
	}
	if id := strings.TrimSpace(acc.ID); id != "" {
		return id
	}
	return strings.TrimSpace(acc.Email)
}

func resolveSummaryAntigravityHost(targetHost string) string {
	h := strings.ToLower(strings.TrimSpace(targetHost))
	if h == "cloudcode-pa.googleapis.com" || h == "daily-cloudcode-pa.googleapis.com" {
		return h
	}
	return "daily-cloudcode-pa.googleapis.com"
}

func (ic *IdleCompactor) resolveOwnSummaryAccountProject(acc *account.Account, rawBodyProject string) string {
	if acc != nil {
		if p := strings.TrimSpace(acc.ProjectID); !isMockOrSharedDefaultProject(p) {
			return p
		}
		email := strings.TrimSpace(acc.Email)
		if ic.getStoredProject != nil && email != "" && !strings.EqualFold(email, "default") {
			if stored := strings.TrimSpace(ic.getStoredProject(email)); !isMockOrSharedDefaultProject(stored) {
				return stored
			}
		}
	}

	poolEnabled := ic.accountMgr != nil && (ic.accountMgr.GetPoolMode() || ic.accountMgr.GetProjectPoolMode())
	if !poolEnabled {
		if cp := strings.TrimSpace(rawBodyProject); !isMockOrSharedDefaultProject(cp) {
			return cp
		}
	}
	return ""
}

func (ic *IdleCompactor) resolveSummaryOutboundUA(inboundUA string) string {
	cleanInbound := strings.TrimSpace(inboundUA)
	if isNativeOfficialAntigravityClient(cleanInbound) {
		return cleanInbound
	}
	if ic.accountMgr != nil {
		if ua := strings.TrimSpace(ic.accountMgr.GetAntigravityUserAgent()); ua != "" {
			return ua
		}
	}
	return account.FormatAntigravityUserAgent(account.DefaultAntigravityCliVersion)
}

func supportsDisableThinkingForSummary(model string) bool {
	m := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(model), "models/"))
	if m == "" {
		return false
	}
	if strings.Contains(m, "claude") || strings.Contains(m, "argon") || strings.Contains(m, "hydrogen") ||
		strings.Contains(m, "thinking") || strings.Contains(m, "pro") {
		return false
	}
	return strings.Contains(m, "gemini-2.5-flash") ||
		strings.Contains(m, "gemini-3-flash") ||
		strings.Contains(m, "gemini-3.1-flash") ||
		strings.Contains(m, "gemini-3.5-flash")
}

type summaryThinkingConfig struct {
	IncludeThoughts bool `json:"includeThoughts"`
}

type summaryGenerationConfig struct {
	MaxOutputTokens int                    `json:"maxOutputTokens"`
	ThinkingConfig  *summaryThinkingConfig `json:"thinkingConfig,omitempty"`
}

type summaryInnerRequest struct {
	Contents          []json.RawMessage        `json:"contents"`
	SystemInstruction json.RawMessage          `json:"systemInstruction,omitempty"`
	GenerationConfig  *summaryGenerationConfig `json:"generationConfig,omitempty"`
	SessionID         string                   `json:"sessionId,omitempty"`
}

type summaryEnvelope struct {
	Project            string               `json:"project,omitempty"`
	RequestID          string               `json:"requestId"`
	Model              string               `json:"model"`
	UserAgent          string               `json:"userAgent"`
	RequestType        string               `json:"requestType"`
	EnabledCreditTypes []string             `json:"enabledCreditTypes,omitempty"`
	Request            *summaryInnerRequest `json:"request"`
}

type projectSummaryRequest struct {
	Contents          []json.RawMessage        `json:"contents"`
	SystemInstruction json.RawMessage          `json:"systemInstruction,omitempty"`
	GenerationConfig  *summaryGenerationConfig `json:"generationConfig,omitempty"`
}

func buildSummaryGenerationConfig(model string) *summaryGenerationConfig {
	cfg := &summaryGenerationConfig{
		MaxOutputTokens: 8192,
	}
	if supportsDisableThinkingForSummary(model) {
		cfg.ThinkingConfig = &summaryThinkingConfig{
			IncludeThoughts: false,
		}
	}
	return cfg
}

func (ic *IdleCompactor) buildSummaryUpstreamRequest(
	acc *account.Account,
	sessionKey string,
	effectiveModel string,
	reqID string,
	summaryContents []json.RawMessage,
	meta IdleCompactRequestMeta,
) (string, []byte, error) {
	genConfig := buildSummaryGenerationConfig(effectiveModel)

	if acc.Provider == "project" {
		proj := strings.TrimSpace(acc.ProjectID)
		if proj == "" {
			return "", nil, fmt.Errorf("project account %s missing projectId", acc.Email)
		}
		mappedModel := mapModelForProject(effectiveModel)
		targetURL := fmt.Sprintf("https://aiplatform.googleapis.com/v1/projects/%s/locations/global/publishers/google/models/%s:streamGenerateContent?alt=sse", proj, mappedModel)
		reqBody := &projectSummaryRequest{
			Contents:         summaryContents,
			GenerationConfig: genConfig,
		}
		if len(meta.RawSystemInstruction) > 0 {
			reqBody.SystemInstruction = meta.RawSystemInstruction
		}
		payloadBytes, err := marshalJSONNoEscapeHTML(reqBody)
		return targetURL, payloadBytes, err
	}

	host := resolveSummaryAntigravityHost(meta.TargetHost)
	targetURL := "https://" + host + "/v1internal:streamGenerateContent?alt=sse"
	accKey := resolveSummaryAccountKey(acc)

	innerReq := &summaryInnerRequest{
		Contents:         summaryContents,
		GenerationConfig: genConfig,
		SessionID:        account.AccountSessionID(accKey, sessionKey),
	}
	if len(meta.RawSystemInstruction) > 0 {
		innerReq.SystemInstruction = meta.RawSystemInstruction
	}

	topUA := meta.RawTopUserAgent
	if topUA == "" {
		topUA = "antigravity"
	}
	creditTypes := meta.RawEnabledCreditTypes
	if len(creditTypes) == 0 {
		creditTypes = []string{"GOOGLE_ONE_AI"}
	}
	if strings.TrimSpace(reqID) == "" {
		reqID = account.NewAntigravityRequestID("checkpoint")
	}

	envelope := &summaryEnvelope{
		Project:            ic.resolveOwnSummaryAccountProject(acc, meta.RawBodyProject),
		RequestID:          reqID,
		Model:              effectiveModel,
		UserAgent:          topUA,
		RequestType:        "checkpoint",
		EnabledCreditTypes: creditTypes,
		Request:            innerReq,
	}

	payloadBytes, err := marshalJSONNoEscapeHTML(envelope)
	return targetURL, payloadBytes, err
}

func cloneAndSanitizeSummaryInboundHeaders(inbound http.Header, acc *account.Account, token, outboundUA string) http.Header {
	headers := make(http.Header)
	for k, vals := range inbound {
		if len(vals) == 0 {
			continue
		}
		// 剥离逐跳、认证、长度、编码及代理内部追踪头，其余客户端真实特征头（如 X-Stainless-*、Sec-Ch-Ua-*、Accept 等）完整继承
		if strings.EqualFold(k, "Host") ||
			strings.EqualFold(k, "Content-Length") ||
			strings.EqualFold(k, "Content-Encoding") ||
			strings.EqualFold(k, "Accept-Encoding") ||
			strings.EqualFold(k, "Transfer-Encoding") ||
			strings.EqualFold(k, "Connection") ||
			strings.EqualFold(k, "Keep-Alive") ||
			strings.EqualFold(k, "Authorization") ||
			strings.EqualFold(k, "x-goog-api-key") ||
			strings.EqualFold(k, "x-goog-user-project") ||
			strings.EqualFold(k, "X-Relay-User-Id") ||
			strings.EqualFold(k, "X-Relay-Api-Key-Id") ||
			strings.EqualFold(k, "X-Antigravity-Original-Path") ||
			strings.EqualFold(k, "X-Antigravity-Original-Method") ||
			strings.EqualFold(k, "X-Antigravity-Req-ID") ||
			strings.EqualFold(k, "X-Antigravity-Client-Session") {
			continue
		}
		headers[http.CanonicalHeaderKey(k)] = append([]string(nil), vals...)
	}
	headers.Set("Content-Type", "application/json")
	headers.Set("Authorization", "Bearer "+token)
	if acc != nil && acc.Provider == "project" {
		headers.Set("x-goog-user-project", acc.ProjectID)
	} else {
		headers.Set("User-Agent", outboundUA)
	}
	sanitizeConflictingClientHeaders(headers)
	return headers
}

func (ic *IdleCompactor) executeSummaryHTTP(
	ctx context.Context,
	httpClient *http.Client,
	acc *account.Account,
	accKey string,
	targetURL string,
	token string,
	outboundUA string,
	inboundHeaders http.Header,
	payloadBytes []byte,
) (http.Header, int, []byte, int64, int64, error) {
	outboundHeaders := cloneAndSanitizeSummaryInboundHeaders(inboundHeaders, acc, token, outboundUA)

	doOnce := func() (*http.Response, time.Time, error) {
		reqStart := time.Now()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payloadBytes))
		if err != nil {
			return nil, reqStart, err
		}
		req.Header = outboundHeaders.Clone()
		resp, doErr := httpClient.Do(req)
		return resp, reqStart, doErr
	}

	resp, reqStart, err := doOnce()
	if err != nil && ctx.Err() == nil && isTransientNetworkErr(err) {
		netutil.CloseAccountIdleConnections(accKey)
		resp, reqStart, err = doOnce()
		if err != nil && isTransientNetworkErr(err) {
			netutil.CloseAccountIdleConnections(accKey)
		}
	}
	if err != nil {
		dur := time.Since(reqStart).Milliseconds()
		if dur <= 0 {
			dur = 1
		}
		return outboundHeaders, 0, nil, dur, dur, err
	}
	defer resp.Body.Close()

	var buf bytes.Buffer
	tmp := make([]byte, 4096)
	var firstByteAt time.Time
	var readErr error
	const maxSummaryRespBytes = 4 * 1024 * 1024
	for buf.Len() < maxSummaryRespBytes {
		n, rErr := resp.Body.Read(tmp)
		if n > 0 {
			if firstByteAt.IsZero() {
				firstByteAt = time.Now()
			}
			remain := maxSummaryRespBytes - buf.Len()
			if n > remain {
				n = remain
			}
			buf.Write(tmp[:n])
		}
		if rErr != nil {
			if rErr != io.EOF {
				readErr = rErr
			}
			break
		}
	}

	firstByteMs := time.Since(reqStart).Milliseconds()
	durationMs := firstByteMs
	if !firstByteAt.IsZero() {
		firstByteMs = firstByteAt.Sub(reqStart).Milliseconds()
		durationMs = time.Since(firstByteAt).Milliseconds()
	}
	if firstByteMs <= 0 {
		firstByteMs = 1
	}
	if durationMs <= 0 {
		durationMs = 1
	}
	if readErr != nil {
		return outboundHeaders, resp.StatusCode, nil, firstByteMs, durationMs, readErr
	}
	respBody := decompressIfNeeded(buf.Bytes(), resp.Header)
	return outboundHeaders, resp.StatusCode, respBody, firstByteMs, durationMs, nil
}

func extractSummaryUsageAndModel(respBody []byte) (inTokens, outTokens, cachedTokens int, hitModel string) {
	if len(respBody) == 0 {
		return 0, 0, 0, ""
	}
	bodyStr := string(respBody)
	if pm := rePromptTokens.FindAllStringSubmatch(bodyStr, -1); len(pm) > 0 && len(pm[len(pm)-1]) > 1 {
		inTokens, _ = strconv.Atoi(pm[len(pm)-1][1])
	}
	if cm := reCandidateTokens.FindAllStringSubmatch(bodyStr, -1); len(cm) > 0 && len(cm[len(cm)-1]) > 1 {
		outTokens, _ = strconv.Atoi(cm[len(cm)-1][1])
	}
	if cc := reCachedTokens.FindAllStringSubmatch(bodyStr, -1); len(cc) > 0 && len(cc[len(cc)-1]) > 1 {
		cachedTokens, _ = strconv.Atoi(cc[len(cc)-1][1])
	}
	if mv := reModelVersion.FindAllStringSubmatch(bodyStr, -1); len(mv) > 0 && len(mv[len(mv)-1]) > 1 {
		hitModel = strings.TrimSpace(mv[len(mv)-1][1])
	}
	return inTokens, outTokens, cachedTokens, hitModel
}

func maskSummaryHeadersForLog(headers http.Header) map[string]interface{} {
	if len(headers) == 0 {
		return nil
	}
	out := make(map[string]interface{}, len(headers))
	for k, vals := range headers {
		if len(vals) == 0 {
			continue
		}
		if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "x-goog-api-key") {
			out[k] = "Bearer ***"
			continue
		}
		if len(vals) == 1 {
			out[k] = vals[0]
		} else {
			out[k] = append([]string(nil), vals...)
		}
	}
	return out
}

func (ic *IdleCompactor) recordSummaryRequestLog(
	targetURL, sessionKey, effectiveModel, reqID string,
	acc *account.Account,
	outboundHeaders http.Header,
	payloadBytes []byte,
	statusCode int,
	respBody []byte,
	firstByteMs, durationMs int64,
	reqErr error,
) {
	ic.mu.Lock()
	statsTracker := ic.statsTracker
	usageTracker := ic.usageTracker
	errLogger := ic.errLogger
	ic.mu.Unlock()

	if statsTracker == nil && usageTracker == nil && errLogger == nil {
		return
	}

	parsedURL, _ := url.Parse(targetURL)
	host := ""
	path := "/v1internal:streamGenerateContent?alt=sse"
	if parsedURL != nil {
		host = parsedURL.Host
		if uri := parsedURL.RequestURI(); uri != "" {
			path = uri
		}
	}

	accEmail := ""
	accID := ""
	provider := "antigravity"
	if acc != nil {
		accEmail = acc.Email
		accID = acc.ID
		if strings.TrimSpace(acc.Provider) != "" {
			provider = acc.Provider
		}
	}

	inTokens, outTokens, cachedTokens, hitModel := 0, 0, 0, ""
	if statusCode == http.StatusOK {
		inTokens, outTokens, cachedTokens, hitModel = extractSummaryUsageAndModel(respBody)
	}

	cacheStatus := "MISS"
	if cachedTokens > 0 {
		cacheStatus = "HIT"
	}
	if statusCode == 0 && reqErr != nil {
		statusCode = http.StatusBadGateway
	}

	if strings.TrimSpace(reqID) == "" {
		reqID = fmt.Sprintf("compact-%d", time.Now().UnixNano())
	}

	var reqBodyObj interface{}
	if len(payloadBytes) > 0 {
		if json.Unmarshal(payloadBytes, &reqBodyObj) != nil {
			reqBodyObj = string(payloadBytes)
		}
	}

	if statsTracker != nil {
		statsTracker.AddRequestLog(&stats.RequestLog{
			ID:             reqID,
			Timestamp:      time.Now().Format("01/02 15:04:05"),
			Method:         http.MethodPost,
			Host:           host,
			Path:           path,
			Model:          effectiveModel,
			HitModel:       hitModel,
			InTokens:       inTokens,
			OutTokens:      outTokens,
			CachedTokens:   cachedTokens,
			CacheStatus:    cacheStatus,
			StatusCode:     statusCode,
			Account:        accEmail,
			RequestBody:    reqBodyObj,
			RequestHeaders: maskSummaryHeadersForLog(outboundHeaders),
			SessionID:      sessionKey,
			DurationMs:     durationMs,
			FirstByteMs:    firstByteMs,
			IsCompact:      true,
		})

		if statusCode == http.StatusOK && (inTokens > 0 || outTokens > 0 || cachedTokens > 0) {
			statsTracker.TrackRequest(effectiveModel, inTokens, outTokens, cachedTokens)
			statsTracker.TrackRequestForPool(effectiveModel, inTokens, outTokens, cachedTokens, stats.PoolKeyForProvider(provider, ""))
		} else if statusCode >= 400 {
			statsTracker.TrackError(1)
		}
	}

	if usageTracker != nil && statusCode == http.StatusOK && (inTokens > 0 || outTokens > 0 || cachedTokens > 0) {
		usageTracker.RecordUsage(stats.UsageSample{
			ModelName:    effectiveModel,
			InTokens:     inTokens,
			OutTokens:    outTokens,
			CachedTokens: cachedTokens,
			Account: &stats.AccountMeta{
				ID:       accID,
				Email:    accEmail,
				Provider: provider,
			},
		})
	}

	if errLogger != nil && statusCode >= 400 {
		reason := fmt.Sprintf("上下文压缩上游返回 HTTP %d", statusCode)
		if reqErr != nil {
			reason = reqErr.Error()
		}
		errLogger.Log("ERROR", path, effectiveModel, accEmail, 1, reason)
	}
}

func (ic *IdleCompactor) handleSummaryUpstreamError(
	sessionKey, currentModel, effectiveModel string,
	acc *account.Account,
	statusCode int,
	respBody []byte,
	onRejected func(string),
) {
	if ic.accountMgr == nil || acc == nil {
		return
	}
	accID := acc.ID
	email := acc.Email
	modelForCooldown := strings.TrimSpace(currentModel)
	if modelForCooldown == "" || modelForCooldown == "unknown" {
		modelForCooldown = effectiveModel
	}

	bodyStr := string(respBody)
	bodyLower := strings.ToLower(bodyStr)
	reject := func() {
		if onRejected != nil {
			onRejected(accID)
		}
	}

	if statusCode == http.StatusTooManyRequests || statusCode == http.StatusForbidden || statusCode == http.StatusPaymentRequired {
		isCreditExempt := strings.Contains(bodyLower, "credit") ||
			strings.Contains(bodyLower, "balance") ||
			strings.Contains(bodyLower, "overage") ||
			strings.Contains(bodyLower, "insufficient credits") ||
			strings.Contains(bodyLower, "insufficient balance") ||
			strings.Contains(bodyLower, "insufficient funds") ||
			strings.Contains(bodyLower, "billing")
		if isCreditExempt {
			ic.logf("❌ [超时自动压缩-风控隔离] 账号 %s 摘要返回积分耗尽 (HTTP %d)，标记 5 分钟冷静期并排除本轮主请求复用...", email, statusCode)
			ic.accountMgr.UpdateAccountCredits(accID, 0)
			ic.accountMgr.SetAccountCooldown(accID, time.Now().UnixNano()/1e6+5*60*1000, modelForCooldown)
			reject()
			return
		}

		isLongTermQuota := strings.Contains(bodyLower, "daily") ||
			strings.Contains(bodyLower, "resettime") ||
			strings.Contains(bodyLower, "reset_time") ||
			strings.Contains(bodyLower, "quota limit") ||
			strings.Contains(bodyLower, "duration") ||
			strings.Contains(bodyLower, "sustainable") ||
			strings.Contains(bodyLower, "per day") ||
			strings.Contains(bodyLower, "perminutequota")
		if isLongTermQuota {
			ic.logf("⚠️ [超时自动压缩-风控隔离] 账号 %s 摘要返回配额耗尽 (HTTP %d)，标记 5 分钟冷静期并排除本轮主请求复用...", email, statusCode)
			ic.accountMgr.SetAccountCooldown(accID, time.Now().UnixNano()/1e6+5*60*1000, modelForCooldown)
			reject()
			return
		}

		isRateLimited := strings.Contains(bodyStr, "RESOURCE_EXHAUSTED") ||
			strings.Contains(bodyStr, "RATE_LIMIT_EXCEEDED") ||
			strings.Contains(bodyStr, "exhausted") ||
			strings.Contains(bodyStr, "limit") ||
			strings.Contains(bodyLower, "rate") ||
			strings.Contains(bodyLower, "quota")
		if isRateLimited {
			ic.logf("⚠️ [超时自动压缩-风控隔离] 账号 %s 摘要触发速率限制 (HTTP %d)，标记 10s 短冷静期并排除本轮主请求复用...", email, statusCode)
			ic.accountMgr.SetAccountCooldown(accID, time.Now().UnixNano()/1e6+10*1000, modelForCooldown)
			reject()
			return
		}

		if statusCode == http.StatusForbidden {
			sentinel, valURL := classifyAccountForbidden403(respBody)
			switch sentinel {
			case errTosViolationSentinel:
				ic.logf("🚫 [超时自动压缩-TOS隔离] 账号 %s 摘要返回 403 TOS_VIOLATION，已自动停用并解绑会话，排除本轮主请求重试...", email)
				ic.accountMgr.UpdateAccountEnabled(accID, false)
			case errValidationRequiredSentinel:
				if valURL == "" {
					valURL = quota.ExtractValidationURL(respBody)
				}
				if valURL != "" {
					ic.accountMgr.UpdateAccountValidationURL(accID, valURL)
				}
				ic.logf("🛡️ [超时自动压缩-验证隔离] 账号 %s 摘要返回 403 VALIDATION_REQUIRED，已挂起 30 分钟冷静期并解绑会话...", email)
				ic.accountMgr.SetAccountCooldown(accID, time.Now().UnixNano()/1e6+30*60*1000, modelForCooldown)
			default:
				ic.logf("⚠️ [超时自动压缩-权限隔离] 账号 %s 摘要返回 403 拒绝访问，已挂起 5 分钟冷静期并解绑会话...", email)
				ic.accountMgr.SetAccountCooldown(accID, time.Now().UnixNano()/1e6+5*60*1000, modelForCooldown)
			}
			if ic.sessionRouter != nil {
				ic.sessionRouter.UnbindSession(sessionKey)
			}
			reject()
			return
		}
	}

	if statusCode == http.StatusServiceUnavailable && strings.Contains(bodyStr, "MODEL_CAPACITY_EXHAUSTED") {
		ic.logf("⚠️ [超时自动压缩-容量隔离] 账号 %s 摘要返回 503 MODEL_CAPACITY_EXHAUSTED，标记 60s 冷静期并排除本轮主请求复用...", email)
		ic.accountMgr.SetAccountCooldown(accID, time.Now().UnixNano()/1e6+60*1000, modelForCooldown)
		reject()
	}
}

func (ic *IdleCompactor) resolveHTTPClient(accKey string) *http.Client {
	if ic.client != nil && ic.client.Transport != nil {
		if _, isStd := ic.client.Transport.(*http.Transport); !isStd {
			return ic.client
		}
	}
	if accKey != "" {
		return netutil.GetAccountClient(accKey, idleCompactSummaryTimeout)
	}
	if ic.client != nil {
		return ic.client
	}
	return netutil.NewClient(idleCompactSummaryTimeout)
}

func extractSummaryTextFromResponse(respBody []byte) (string, error) {
	trimmed := bytes.TrimSpace(respBody)
	if len(trimmed) == 0 {
		return "", errors.New("empty summary response body")
	}
	if bytes.Contains(trimmed, []byte("data:")) && (trimmed[0] != '{' && trimmed[0] != '[') {
		var sb strings.Builder
		for _, rawLine := range strings.Split(string(trimmed), "\n") {
			line := strings.TrimSpace(rawLine)
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "" || payload == "[DONE]" {
				continue
			}
			if partText, err := extractNonThoughtText([]byte(payload)); err == nil && partText != "" {
				sb.WriteString(partText)
			}
		}
		text := strings.TrimSpace(sb.String())
		if text == "" {
			return "", errors.New("summary sse stream text is empty")
		}
		return text, nil
	}
	return extractSummaryTextFromJSON(trimmed)
}

func extractNonThoughtText(jsonFrame []byte) (string, error) {
	type candidateText struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	var wrapper struct {
		candidateText
		Response *candidateText `json:"response"`
	}
	if err := json.Unmarshal(jsonFrame, &wrapper); err != nil {
		return "", err
	}
	target := &wrapper.candidateText
	if len(target.Candidates) == 0 && wrapper.Response != nil {
		target = wrapper.Response
	}
	if len(target.Candidates) == 0 {
		return "", errors.New("empty candidates in summary response")
	}
	var sb strings.Builder
	for _, part := range target.Candidates[0].Content.Parts {
		if part.Thought {
			continue
		}
		if part.Text != "" {
			sb.WriteString(part.Text)
		}
	}
	return sb.String(), nil
}

func extractSummaryTextFromJSON(respBody []byte) (string, error) {
	text, err := extractNonThoughtText(respBody)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", errors.New("summary text is empty")
	}
	return trimmed, nil
}
