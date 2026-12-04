package proxy

import (
	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// IdleCompactRequestMeta 携带入站主请求协议上下文，用于使代理触发的摘要压缩请求
// 在目标 Host、User-Agent、Project 隔离与上下文信封字段上与官方原生压缩严格对齐。
type IdleCompactRequestMeta struct {
	TargetHost            string
	InboundUserAgent      string
	RawBodyProject        string
	RawTopUserAgent       string
	RawEnabledCreditTypes []string
	RawSystemInstruction  json.RawMessage
	AccountSwitching      bool
	Channel               string
	PreferredAccountID    string
	ExcludedAccountIDs    map[string]bool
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
	available, effectiveModel := ic.pickAvailableAccountsWithFallback(channel, effectiveModel, currentModel, meta.ExcludedAccountIDs)
	if len(available) == 0 {
		return "", effectiveModel, fmt.Errorf("no available account for summary model %s", effectiveModel)
	}

	acc := ic.pickAlignedSummaryAccount(channel, sessionKey, currentModel, effectiveModel, available, meta.PreferredAccountID)
	if acc == nil {
		return "", effectiveModel, errors.New("failed to pick account for compaction summary")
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
	targetURL, payloadBytes, err := ic.buildSummaryUpstreamRequest(acc, sessionKey, effectiveModel, summaryContents, meta)
	if err != nil {
		return "", effectiveModel, err
	}

	outboundUA := ic.resolveSummaryOutboundUA(meta.InboundUserAgent)
	httpClient := ic.resolveHTTPClient(accKey)

	statusCode, respBody, err := ic.executeSummaryHTTP(ctx, httpClient, acc, accKey, targetURL, token, outboundUA, payloadBytes)
	if statusCode == http.StatusUnauthorized && !refreshedOnce && refreshFn != nil {
		if newTok, rErr := refreshFn(acc); rErr == nil && strings.TrimSpace(newTok) != "" {
			token = strings.TrimSpace(newTok)
			acc.SetAccessToken(token)
			ic.accountMgr.UpdateAccessToken(acc.ID, token)
			statusCode, respBody, err = ic.executeSummaryHTTP(ctx, httpClient, acc, accKey, targetURL, token, outboundUA, payloadBytes)
		}
	}
	if err != nil {
		return "", effectiveModel, err
	}
	if statusCode != http.StatusOK {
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

func (ic *IdleCompactor) pickAvailableAccountsWithFallback(channel, summaryModel, currentModel string, excluded map[string]bool) ([]*account.Account, string) {
	effective := strings.TrimSpace(summaryModel)
	available := filterIdleCompactExcluded(ic.accountMgr.GetAvailableAccountsForChannel(channel, effective), excluded)
	if len(available) == 0 || poolAllProbedRejectModel(available, effective) {
		fallbackModel := strings.TrimSpace(currentModel)
		if fallbackModel != "" && fallbackModel != "unknown" && fallbackModel != "antigravity-core" && !strings.EqualFold(fallbackModel, effective) {
			if mainAvail := filterIdleCompactExcluded(ic.accountMgr.GetAvailableAccountsForChannel(channel, fallbackModel), excluded); len(mainAvail) > 0 {
				ic.logf("⚠️ [超时自动压缩] 号池无可用账号支持摘要模型 %s，已自动回退当前对话主模型 %s", effective, fallbackModel)
				effective = fallbackModel
				available = mainAvail
			}
		}
	}

	isPoolEnabled := ic.isChannelPoolEnabled(channel)
	if !isPoolEnabled && len(available) > 1 {
		available = available[:1]
	}
	return available, effective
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

func (ic *IdleCompactor) pickAlignedSummaryAccount(
	channel, sessionKey, currentModel, summaryModel string,
	available []*account.Account,
	preferredAccountID string,
) *account.Account {
	if len(available) == 0 {
		return nil
	}
	if preferredAccountID != "" {
		for _, a := range available {
			if a != nil && a.ID == preferredAccountID {
				return a
			}
		}
	}
	if ic.sessionRouter != nil {
		if sticky := ic.sessionRouter.FindStickyAccount(sessionKey, available); sticky != nil {
			return sticky
		}
	}

	limit := ic.accountMgr.GetAntigravityMaxConcurrency()
	if channel == "project" {
		limit = ic.accountMgr.GetProjectMaxConcurrency()
	}
	filtered := ic.accountMgr.FilterByConcurrency(available, limit)
	candidates := filtered
	if len(candidates) == 0 {
		candidates = available
	}

	// 冷恢复未绑定时，优先挑选同时支持当前主对话模型的账号并预先完成粘性绑定，
	// 确保紧随其后的主对话与本次摘要落在同一账号和同一隔离连接池。
	canBindSession := ic.sessionRouter != nil
	if canBindSession && currentModel != "" && currentModel != "unknown" && currentModel != "antigravity-core" && !strings.EqualFold(currentModel, summaryModel) {
		mainAvail := ic.accountMgr.GetAvailableAccountsForChannel(channel, currentModel)
		mainSet := make(map[string]bool, len(mainAvail))
		for _, ma := range mainAvail {
			if ma != nil {
				mainSet[ma.ID] = true
			}
		}
		var common []*account.Account
		for _, a := range candidates {
			if a != nil && mainSet[a.ID] {
				common = append(common, a)
			}
		}
		if len(common) > 0 {
			candidates = common
		} else {
			// 若摘要模型与主模型可用账号完全不相交，仅临时借用不强制绑死主会话
			canBindSession = false
		}
	}

	if canBindSession && len(filtered) > 0 {
		routable := ic.accountMgr.SelectPriorityTierAccounts(candidates, channel, summaryModel)
		if assigned := ic.sessionRouter.GetOrAssignAccount(sessionKey, routable, nil); assigned != nil {
			return assigned
		}
	}
	return ic.accountMgr.LeastLoadedAccount(candidates)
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

func buildSummaryGenerationConfig(model string) map[string]interface{} {
	cfg := map[string]interface{}{
		"maxOutputTokens": 8192,
	}
	if supportsDisableThinkingForSummary(model) {
		cfg["thinkingConfig"] = map[string]interface{}{
			"includeThoughts": false,
		}
	}
	return cfg
}

func (ic *IdleCompactor) buildSummaryUpstreamRequest(
	acc *account.Account,
	sessionKey string,
	effectiveModel string,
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
		reqMap := map[string]interface{}{
			"contents":         summaryContents,
			"generationConfig": genConfig,
		}
		if len(meta.RawSystemInstruction) > 0 {
			reqMap["systemInstruction"] = meta.RawSystemInstruction
		}
		payloadBytes, err := marshalJSONNoEscapeHTML(reqMap)
		return targetURL, payloadBytes, err
	}

	host := resolveSummaryAntigravityHost(meta.TargetHost)
	targetURL := "https://" + host + "/v1internal:streamGenerateContent?alt=sse"
	accKey := resolveSummaryAccountKey(acc)

	innerReq := map[string]interface{}{
		"contents":         summaryContents,
		"sessionId":        account.AccountSessionID(accKey, sessionKey),
		"generationConfig": genConfig,
	}
	if len(meta.RawSystemInstruction) > 0 {
		innerReq["systemInstruction"] = meta.RawSystemInstruction
	}

	topUA := meta.RawTopUserAgent
	if topUA == "" {
		topUA = "antigravity"
	}
	creditTypes := meta.RawEnabledCreditTypes
	if len(creditTypes) == 0 {
		creditTypes = []string{"GOOGLE_ONE_AI"}
	}

	envelope := map[string]interface{}{
		"requestId":          account.NewAntigravityRequestID("checkpoint"),
		"model":              effectiveModel,
		"userAgent":          topUA,
		"requestType":        "checkpoint",
		"enabledCreditTypes": creditTypes,
		"request":            innerReq,
	}
	if proj := ic.resolveOwnSummaryAccountProject(acc, meta.RawBodyProject); proj != "" {
		envelope["project"] = proj
	}

	payloadBytes, err := marshalJSONNoEscapeHTML(envelope)
	return targetURL, payloadBytes, err
}

func (ic *IdleCompactor) executeSummaryHTTP(
	ctx context.Context,
	httpClient *http.Client,
	acc *account.Account,
	accKey string,
	targetURL string,
	token string,
	outboundUA string,
	payloadBytes []byte,
) (int, []byte, error) {
	doOnce := func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payloadBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		if acc.Provider == "project" {
			req.Header.Set("x-goog-user-project", acc.ProjectID)
		} else {
			req.Header.Set("User-Agent", outboundUA)
		}
		sanitizeConflictingClientHeaders(req.Header)
		return httpClient.Do(req)
	}

	resp, err := doOnce()
	if err != nil && ctx.Err() == nil && isTransientNetworkErr(err) {
		netutil.CloseAccountIdleConnections(accKey)
		resp, err = doOnce()
		if err != nil && isTransientNetworkErr(err) {
			netutil.CloseAccountIdleConnections(accKey)
		}
	}
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, respBody, nil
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
