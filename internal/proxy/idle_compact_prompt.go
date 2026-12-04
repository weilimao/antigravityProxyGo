package proxy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// officialCompactionPrompt 对齐 Antigravity language_server.exe 内置上下文压缩的 7 大章节结构化模板，
// 确保摘要完整保留任务目标、已修改文件、排查报错、已放弃方案、活跃上下文与待办约束。
const officialCompactionPrompt = `You have been working on the task described above but have not yet completed it. Write a continuation summary that will allow you (or another instance of yourself) to resume work efficiently in a future context window where the full conversation history will NOT be available—only this summary.

This summary is all that will be available to you going forward in the future context window. Do not call any tools, simply just provide the summary based on the information available in the current context window.

Your summary must be structured, concise, and actionable. Optimize for enabling immediate resumption with zero redundant work.

Include the following sections:

1. **Task Overview**
   - The user's core request, success criteria, and requested deliverables. Record any target IDs, URLs, or reporting recipients from the request.
   - Scope boundaries or task-specific constraints
   - Any ambiguities that were resolved (and how)

2. **Progress**
   - What has been completed, with concrete references (file paths, test or verification commands run and their outcomes, resource identifiers, tool outputs, URLs, etc.)
   - Key plans, design docs, or artifacts produced and their current state
   - Skills, documentation, or reference files that were read or inspected
   - What is in progress or only inspected/planned, and its current state. Distinguish completed edits from files that were only read or partially edited, and do not mark unverified test commands as completed or passed.

3. **Key Findings**
   - Technical constraints, requirements, or domain details uncovered
   - Decisions made and their rationale

4. **Errors & Fixes**
   - All errors, failed commands, or test/build failures encountered during the session, with specific error messages and root causes.
   - How each error was fixed or worked around, and any user feedback on the error
   - Approaches that were tried and abandoned (and why—this prevents repeating them)

5. **Active Context**
   - State of any external resources, sessions, environments, or multi-agent context
   - Relevant intermediate results, hypotheses, or working assumptions
   - Dependencies between components or steps

6. **Next Steps**
   - Remaining steps in priority order, preserving specific uncompleted items
   - Remaining files to create, modify, or delete, with key changes needed in each
   - Remaining verification steps, test or build commands, or cleanup required

7. **Commitments & Constraints**
   - Standing rules, personas, or formatting requirements
   - Promises made to the user and explicit boundaries on approach or scope

Be concise but complete—err on the side of including concrete details needed to resume without re-reading old turns.`

const (
	maxUserDirectivesKeep  = 5
	maxDirectiveRunes      = 300
	nativeCompactionMarker = "# Resuming from a compaction"
	contextSummaryOpenTag  = "<CONTEXT_SUMMARY>"
	contextSummaryCloseTag = "</CONTEXT_SUMMARY>"
)

type compactRawContent struct {
	Role  string            `json:"role,omitempty"`
	Parts []json.RawMessage `json:"parts,omitempty"`
}

type compactRawPart struct {
	Text             string           `json:"text,omitempty"`
	InlineData       json.RawMessage  `json:"inlineData,omitempty"`
	FileData         json.RawMessage  `json:"fileData,omitempty"`
	FunctionCall     *json.RawMessage `json:"functionCall,omitempty"`
	FunctionResponse *json.RawMessage `json:"functionResponse,omitempty"`
}

// contentsEnvelope 封装从请求体中无损拆解出的 contents 容器，
// 以便原地替换 contents 后原样保持外层与内层全部键顺序、空白及原始字节。
type contentsEnvelope struct {
	rawBody   []byte
	topMap    map[string]json.RawMessage
	innerMap  map[string]json.RawMessage
	isWrapped bool
	contents  []json.RawMessage
}

func marshalJSONNoEscapeHTML(v interface{}) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func marshalRawSliceAsJSONArray(items []json.RawMessage) []byte {
	totalLen := 2 + len(items)
	for _, item := range items {
		totalLen += len(item)
	}
	buf := make([]byte, 0, totalLen)
	buf = append(buf, '[')
	wrote := false
	for _, item := range items {
		trimmed := bytes.TrimSpace(item)
		if len(trimmed) == 0 {
			continue
		}
		if wrote {
			buf = append(buf, ',')
		}
		buf = append(buf, trimmed...)
		wrote = true
	}
	buf = append(buf, ']')
	return buf
}

func findJSONFieldValueSpan(objBytes []byte, field string) (int, int, bool) {
	i := skipJSONWS(objBytes, 0)
	if i >= len(objBytes) || objBytes[i] != '{' {
		return 0, 0, false
	}
	i++
	for {
		i = skipJSONWS(objBytes, i)
		if i >= len(objBytes) || objBytes[i] == '}' {
			return 0, 0, false
		}
		key, next, ok := scanJSONString(objBytes, i)
		if !ok {
			return 0, 0, false
		}
		next = skipJSONWS(objBytes, next)
		if next >= len(objBytes) || objBytes[next] != ':' {
			return 0, 0, false
		}
		valStart := skipJSONWS(objBytes, next+1)
		valEnd, ok := skipJSONValue(objBytes, valStart)
		if !ok {
			return 0, 0, false
		}
		if key == field {
			return valStart, valEnd, true
		}
		after := skipJSONWS(objBytes, valEnd)
		if after < len(objBytes) && objBytes[after] == ',' {
			i = after + 1
			continue
		}
		return 0, 0, false
	}
}

func replaceContentsInPlace(body []byte, isWrapped bool, newContentsJSON []byte) ([]byte, bool) {
	var absStart, absEnd int
	if isWrapped {
		reqStart, reqEnd, ok := findJSONFieldValueSpan(body, "request")
		if !ok {
			return nil, false
		}
		cStart, cEnd, ok := findJSONFieldValueSpan(body[reqStart:reqEnd], "contents")
		if !ok {
			return nil, false
		}
		absStart = reqStart + cStart
		absEnd = reqStart + cEnd
	} else {
		cStart, cEnd, ok := findJSONFieldValueSpan(body, "contents")
		if !ok {
			return nil, false
		}
		absStart = cStart
		absEnd = cEnd
	}
	out := make([]byte, 0, len(body)-(absEnd-absStart)+len(newContentsJSON))
	out = append(out, body[:absStart]...)
	out = append(out, newContentsJSON...)
	out = append(out, body[absEnd:]...)
	return out, true
}

func parseContentsEnvelope(bodyBytes []byte) (*contentsEnvelope, bool) {
	if len(bodyBytes) == 0 {
		return nil, false
	}
	var topMap map[string]json.RawMessage
	if err := json.Unmarshal(bodyBytes, &topMap); err != nil || topMap == nil {
		return nil, false
	}

	if rawReq, hasReq := topMap["request"]; hasReq {
		var innerMap map[string]json.RawMessage
		if err := json.Unmarshal(rawReq, &innerMap); err == nil && innerMap != nil {
			if rawContents, hasContents := innerMap["contents"]; hasContents {
				var contents []json.RawMessage
				if err := json.Unmarshal(rawContents, &contents); err == nil {
					return &contentsEnvelope{
						rawBody:   bodyBytes,
						topMap:    topMap,
						innerMap:  innerMap,
						isWrapped: true,
						contents:  contents,
					}, true
				}
			}
		}
	}

	if rawContents, hasContents := topMap["contents"]; hasContents {
		var contents []json.RawMessage
		if err := json.Unmarshal(rawContents, &contents); err == nil {
			return &contentsEnvelope{
				rawBody:   bodyBytes,
				topMap:    topMap,
				isWrapped: false,
				contents:  contents,
			}, true
		}
	}

	return nil, false
}

func (e *contentsEnvelope) marshalWithContents(newContents []json.RawMessage) ([]byte, error) {
	encodedContents := marshalRawSliceAsJSONArray(newContents)
	if len(e.rawBody) > 0 {
		if inPlace, ok := replaceContentsInPlace(e.rawBody, e.isWrapped, encodedContents); ok {
			return inPlace, nil
		}
	}
	if e.isWrapped {
		e.innerMap["contents"] = encodedContents
		encodedInner, err := marshalJSONNoEscapeHTML(e.innerMap)
		if err != nil {
			return nil, err
		}
		e.topMap["request"] = encodedInner
	} else {
		e.topMap["contents"] = encodedContents
	}
	return marshalJSONNoEscapeHTML(e.topMap)
}

// estimateContentsTokens 快速估算 contents 的输入 Token 数。
// 对 inlineData / fileData 二进制大块按固定 258 Token 计，避免 base64 长度误膨胀触发。
func estimateContentsTokens(contents []json.RawMessage) int {
	total := 0
	for _, raw := range contents {
		var msg compactRawContent
		if err := json.Unmarshal(raw, &msg); err != nil {
			total += len(raw)/4 + 4
			continue
		}
		total += 4 // per-message role/framing overhead
		for _, pRaw := range msg.Parts {
			var p compactRawPart
			if err := json.Unmarshal(pRaw, &p); err != nil {
				total += len(pRaw)/4 + 2
				continue
			}
			if len(p.InlineData) > 0 || len(p.FileData) > 0 {
				total += 258
			}
			if p.Text != "" {
				total += estimateTextTokens(p.Text)
			}
			if p.FunctionCall != nil {
				total += estimateTextTokens(string(*p.FunctionCall)) + 8
			}
			if p.FunctionResponse != nil {
				total += estimateTextTokens(string(*p.FunctionResponse)) + 8
			}
		}
	}
	return total
}

// estimateEnvelopeTokensWithContents 估算包含 systemInstruction、tools 与指定 contents 在内的整包真实上下文 Token 数。
func estimateEnvelopeTokensWithContents(env *contentsEnvelope, contents []json.RawMessage) int {
	total := estimateContentsTokens(contents)
	if env == nil {
		return total
	}
	src := env.topMap
	if env.isWrapped && env.innerMap != nil {
		src = env.innerMap
	}
	if src != nil {
		if rawSys, ok := src["systemInstruction"]; ok && len(rawSys) > 0 && string(bytes.TrimSpace(rawSys)) != "null" {
			total += estimateTextTokens(string(rawSys))
		}
		if rawTools, ok := src["tools"]; ok && len(rawTools) > 0 && string(bytes.TrimSpace(rawTools)) != "null" {
			total += estimateTextTokens(string(rawTools))
		}
	}
	return total
}

func estimateTextTokens(s string) int {
	if s == "" {
		return 0
	}
	asciiBytes := 0
	nonASCII := 0
	for _, r := range s {
		if r < 128 {
			asciiBytes++
		} else {
			nonASCII++
		}
	}
	// 经验估算：ASCII ~4 bytes/token，CJK/非 ASCII ~1.5 tokens/rune
	tokens := asciiBytes/4 + (nonASCII*3+1)/2
	if tokens == 0 {
		tokens = 1
	}
	return tokens
}

// isPureUserTurn 判断单条消息是否为纯用户输入轮次起点（不含 functionResponse）。
// 仅在纯 user 轮次起点处切分，才能绝对保证不拆散 model(functionCall) 与 user(functionResponse) 配对。
func isPureUserTurn(raw json.RawMessage) bool {
	var msg compactRawContent
	if err := json.Unmarshal(raw, &msg); err != nil {
		return false
	}
	role := strings.ToLower(strings.TrimSpace(msg.Role))
	if role != "user" && role != "" {
		return false
	}
	if len(msg.Parts) == 0 {
		return false
	}
	for _, pRaw := range msg.Parts {
		var p compactRawPart
		if err := json.Unmarshal(pRaw, &p); err != nil {
			continue
		}
		if p.FunctionResponse != nil {
			return false
		}
	}
	return true
}

// findSafeCompactSplitIndex 从尾部向前定位安全切分下标 splitIdx，使 contents[splitIdx:] 保留最近
// keepRecentTurns 个完整用户轮次（含其后的工具调用链与尾部 thoughtSignature），contents[:splitIdx] 被压缩。
// 若历史不足以安全切分则返回 -1。
func findSafeCompactSplitIndex(contents []json.RawMessage, keepRecentTurns int) int {
	if keepRecentTurns <= 0 {
		keepRecentTurns = 2
	}
	if len(contents) < 4 {
		return -1
	}

	userTurnsFound := 0
	for i := len(contents) - 1; i >= 0; i-- {
		if isPureUserTurn(contents[i]) {
			userTurnsFound++
			if userTurnsFound == keepRecentTurns {
				if i < 2 {
					return -1
				}
				return i
			}
		}
	}
	return -1
}

func isModelTurn(raw json.RawMessage) bool {
	var msg compactRawContent
	if err := json.Unmarshal(raw, &msg); err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(msg.Role), "model")
}

// findSafeCompactSplitIndexWithMode 多级定位安全切分下标：
//  1. 优先按 keepRecentTurns 个纯 user 轮次切分，合并入 recent[0]（mergeIntoFirstRecent = true）；
//  2. 若纯 user 轮次不足（如前置已有 <CONTEXT_SUMMARY> 后连续几十轮工具调用），降级为保留最近 1 个纯 user 轮次；
//  3. 若整段长上下文位于单次 user 指令的工具调用循环内，回退定位尾部安全 model 轮次起点（不拆散 functionCall/functionResponse 配对），
//     由调用方前置独立 user(<CONTEXT_SUMMARY>) 节点（mergeIntoFirstRecent = false）。
func findSafeCompactSplitIndexWithMode(contents []json.RawMessage, keepRecentTurns int) (splitIdx int, mergeIntoFirstRecent bool) {
	if keepRecentTurns <= 0 {
		keepRecentTurns = 2
	}
	if len(contents) < 4 {
		return -1, false
	}

	if idx := findSafeCompactSplitIndex(contents, keepRecentTurns); idx >= 2 {
		return idx, true
	}
	if keepRecentTurns > 1 {
		if idx := findSafeCompactSplitIndex(contents, 1); idx >= 2 {
			return idx, true
		}
	}

	tailKeep := keepRecentTurns * 2
	if tailKeep < 2 {
		tailKeep = 2
	}
	target := len(contents) - tailKeep
	if target < 2 {
		target = 2
	}
	if target > len(contents)-1 {
		target = len(contents) - 1
	}

	for i := target; i >= 2; i-- {
		if isPureUserTurn(contents[i]) {
			return i, true
		}
		if isModelTurn(contents[i]) {
			return i, false
		}
	}
	for i := target + 1; i < len(contents); i++ {
		if isPureUserTurn(contents[i]) {
			return i, true
		}
		if isModelTurn(contents[i]) {
			return i, false
		}
	}
	return -1, false
}

// extractUserDirectives 从待压缩的旧消息中提取用户纯文本指令（用于确定性保底，防止摘要遗忘原始诉求）。
func extractUserDirectives(older []json.RawMessage) []string {
	var all []string
	for _, raw := range older {
		if !isPureUserTurn(raw) {
			continue
		}
		var msg compactRawContent
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		var texts []string
		for _, pRaw := range msg.Parts {
			var p compactRawPart
			if err := json.Unmarshal(pRaw, &p); err == nil && p.Text != "" {
				trimmed := strings.TrimSpace(p.Text)
				if trimmed == "" ||
					strings.Contains(trimmed, nativeCompactionMarker) ||
					strings.Contains(trimmed, contextSummaryOpenTag) {
					continue
				}
				texts = append(texts, trimmed)
			}
		}
		if len(texts) > 0 {
			joined := strings.Join(texts, " ")
			if utf8.RuneCountInString(joined) > maxDirectiveRunes {
				runes := []rune(joined)
				joined = string(runes[:maxDirectiveRunes]) + "..."
			}
			all = append(all, joined)
		}
	}
	if len(all) > maxUserDirectivesKeep {
		all = all[len(all)-maxUserDirectivesKeep:]
	}
	return all
}

// isNativeCompactedContents 检测当前请求体是否已由客户端原生 /compact 压缩过，
// 以便及时失效代理侧旧锚点避免冲突。
func isNativeCompactedContents(contents []json.RawMessage) bool {
	limit := 2
	if len(contents) < limit {
		limit = len(contents)
	}
	for i := 0; i < limit; i++ {
		s := string(contents[i])
		if strings.Contains(s, nativeCompactionMarker) || strings.Contains(s, contextSummaryOpenTag) {
			return true
		}
	}
	return false
}

func hashContentsPrefix(contents []json.RawMessage, count int) string {
	if count <= 0 || count > len(contents) {
		return ""
	}
	h := sha256.New()
	for i := 0; i < count; i++ {
		_, _ = fmt.Fprintf(h, "%d:", len(contents[i]))
		h.Write(contents[i])
		h.Write([]byte{'|'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func formatContextSummaryText(summaryText string, userDirectives []string) string {
	var sb strings.Builder
	if len(userDirectives) > 0 {
		sb.WriteString("# USER Objective:\n")
		for i, d := range userDirectives {
			sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, d))
		}
		sb.WriteString("\n")
	}
	sb.WriteString(contextSummaryOpenTag + "\n")
	sb.WriteString("The following is a summary of the conversation history that has been truncated to fit within the context window:\n\n")
	sb.WriteString(strings.TrimSpace(summaryText))
	sb.WriteString("\n" + contextSummaryCloseTag)
	return sb.String()
}

// buildStandaloneSummaryUserContent 当 recent[0] 为 model 工具调用起点时，生成独立 user 角色摘要节点
// 前置于 recent 之前，以严格维持 Gemini user/model 角色交替与工具配对约束。
func buildStandaloneSummaryUserContent(summaryText string, userDirectives []string) (json.RawMessage, error) {
	return marshalJSONNoEscapeHTML(map[string]interface{}{
		"role":  "user",
		"parts": []map[string]string{{"text": formatContextSummaryText(summaryText, userDirectives)}},
	})
}

// mergeAnchorSummaryIntoFirstRecent 将官方原版 <CONTEXT_SUMMARY> 包装文本段前置并入保留首轮
// recent[0]（纯 user 轮）的 parts 头部：
//  1. 彻底消除伪造的 model 确认回复与自造开场白；
//  2. 保持严格的 user/model 交替，且 recent[0] 原有 parts 字节零改动；
//  3. 跨后续轮次保持 contents[0] 字节级恒定以最大化云端 KV Cache 命中率。
func mergeAnchorSummaryIntoFirstRecent(firstRecent json.RawMessage, summaryText string, userDirectives []string) (json.RawMessage, error) {
	summaryPartBytes, err := marshalJSONNoEscapeHTML(map[string]string{
		"text": formatContextSummaryText(summaryText, userDirectives),
	})
	if err != nil {
		return nil, err
	}

	var parsed compactRawContent
	if err := json.Unmarshal(firstRecent, &parsed); err != nil {
		return nil, err
	}
	newParts := make([]json.RawMessage, 0, 1+len(parsed.Parts))
	newParts = append(newParts, summaryPartBytes)
	newParts = append(newParts, parsed.Parts...)
	encodedParts := marshalRawSliceAsJSONArray(newParts)

	if pStart, pEnd, ok := findJSONFieldValueSpan(firstRecent, "parts"); ok {
		out := make([]byte, 0, len(firstRecent)-(pEnd-pStart)+len(encodedParts))
		out = append(out, firstRecent[:pStart]...)
		out = append(out, encodedParts...)
		out = append(out, firstRecent[pEnd:]...)
		return out, nil
	}

	fallbackMsg := map[string]interface{}{
		"role":  "user",
		"parts": newParts,
	}
	return marshalJSONNoEscapeHTML(fallbackMsg)
}

func appendTextPartToUserContent(raw json.RawMessage, text string) (json.RawMessage, error) {
	partBytes, err := marshalJSONNoEscapeHTML(map[string]string{
		"text": text,
	})
	if err != nil {
		return nil, err
	}
	var parsed compactRawContent
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	newParts := make([]json.RawMessage, 0, len(parsed.Parts)+1)
	newParts = append(newParts, parsed.Parts...)
	newParts = append(newParts, partBytes)
	encodedParts := marshalRawSliceAsJSONArray(newParts)

	if pStart, pEnd, ok := findJSONFieldValueSpan(raw, "parts"); ok {
		out := make([]byte, 0, len(raw)-(pEnd-pStart)+len(encodedParts))
		out = append(out, raw[:pStart]...)
		out = append(out, encodedParts...)
		out = append(out, raw[pEnd:]...)
		return out, nil
	}
	return marshalJSONNoEscapeHTML(map[string]interface{}{
		"role":  "user",
		"parts": newParts,
	})
}

// buildSummaryPromptContents 组装发往摘要模型的历史切片 + 7 章节摘要指令。
// 对 inlineData 大块二进制做占位替换，避免轻量/纯文本摘要模型因二进制媒体负载拒收或超时。
// 若历史末尾本就是 user 轮次，则将摘要指令自然合并入该 user 轮次 parts 尾部，避免伪造合成 model 回复。
func buildSummaryPromptContents(older []json.RawMessage) ([]json.RawMessage, error) {
	sanitized := make([]json.RawMessage, 0, len(older)+1)
	var lastRole string

	for _, raw := range older {
		var msg map[string]json.RawMessage
		if err := json.Unmarshal(raw, &msg); err != nil || msg == nil {
			continue
		}
		if rRaw, ok := msg["role"]; ok {
			var rStr string
			if json.Unmarshal(rRaw, &rStr) == nil {
				lastRole = strings.ToLower(strings.TrimSpace(rStr))
			}
		}
		if pRaw, ok := msg["parts"]; ok {
			var parts []map[string]json.RawMessage
			if json.Unmarshal(pRaw, &parts) == nil {
				changed := false
				for idx, part := range parts {
					if _, hasInline := part["inlineData"]; hasInline {
						parts[idx] = map[string]json.RawMessage{
							"text": json.RawMessage(`"[media attachment omitted during context compaction]"`),
						}
						changed = true
					}
				}
				if changed {
					if newPRaw, err := marshalJSONNoEscapeHTML(parts); err == nil {
						msg["parts"] = newPRaw
						if newMsgRaw, err := marshalJSONNoEscapeHTML(msg); err == nil {
							sanitized = append(sanitized, newMsgRaw)
							continue
						}
					}
				}
			}
		}
		sanitized = append(sanitized, raw)
	}

	if lastRole == "user" && len(sanitized) > 0 {
		if merged, err := appendTextPartToUserContent(sanitized[len(sanitized)-1], officialCompactionPrompt); err == nil {
			sanitized[len(sanitized)-1] = merged
			return sanitized, nil
		}
	}

	promptBytes, err := marshalJSONNoEscapeHTML(map[string]interface{}{
		"role":  "user",
		"parts": []map[string]string{{"text": officialCompactionPrompt}},
	})
	if err != nil {
		return nil, err
	}
	sanitized = append(sanitized, promptBytes)
	return sanitized, nil
}
