package hosting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/dop251/goja"
)

const (
	defaultPreScriptTimeout  = 15 * time.Second
	maxPreScriptLogs         = 100
	maxPreScriptHTTPBodySize = 4 * 1024 * 1024
	maxPreScriptFileReadSize = 2 * 1024 * 1024
	maxPreScriptCmdOutput    = 512 * 1024
	maxPreScriptOutputChars  = 32 * 1024
)

// PreScriptContext 为前置 JS 脚本注入的上下文信息。
type PreScriptContext struct {
	TaskID        int64  `json:"taskId"`
	TaskName      string `json:"taskName"`
	WorkspaceURI  string `json:"workspaceUri"`
	WorkspacePath string `json:"workspacePath"`
	TriggerSource string `json:"triggerSource"`
	Prompt        string `json:"prompt"`
	LastStatus    string `json:"lastStatus"`
	LastCascadeID string `json:"lastCascadeId"`
	LastRunTime   string `json:"lastRunTime"`
}

// PreScriptResult 表示前置 JS 脚本执行结果。
type PreScriptResult struct {
	Proceed    bool     `json:"proceed"`
	Reason     string   `json:"reason,omitempty"`
	Data       any      `json:"data,omitempty"`
	OutputText string   `json:"outputText,omitempty"`
	Logs       []string `json:"logs"`
	RawValue   any      `json:"rawValue,omitempty"`
	DurationMs int64    `json:"durationMs"`
	Error      string   `json:"error,omitempty"`
}

// PreScriptRunner 抽象前置脚本执行器，便于调度器解耦与单元测试替身注入。
type PreScriptRunner interface {
	Run(ctx context.Context, script string, input PreScriptContext) PreScriptResult
}

// GojaPreScriptRunner 基于纯 Go ECMAScript 引擎 goja 的前置脚本沙箱执行器。
type GojaPreScriptRunner struct {
	httpClient *http.Client
	timeout    time.Duration
}

// NewGojaPreScriptRunner 创建默认前置脚本执行器。
func NewGojaPreScriptRunner(httpClient *http.Client, timeout time.Duration) *GojaPreScriptRunner {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultPreScriptTimeout}
	}
	if timeout <= 0 {
		timeout = defaultPreScriptTimeout
	}
	return &GojaPreScriptRunner{
		httpClient: httpClient,
		timeout:    timeout,
	}
}

// Run 在带超时熔断的 goja 沙箱中执行用户前置 JS 脚本。
func (r *GojaPreScriptRunner) Run(ctx context.Context, script string, input PreScriptContext) PreScriptResult {
	start := time.Now()
	result := PreScriptResult{
		Proceed: false,
		Logs:    []string{},
	}

	trimmed := strings.TrimSpace(script)
	if trimmed == "" {
		result.Error = "前置脚本内容为空"
		result.DurationMs = time.Since(start).Milliseconds()
		return result
	}

	if ctx == nil {
		ctx = context.Background()
	}
	execCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	vm := goja.New()
	done := make(chan struct{})
	defer close(done)

	go func() {
		select {
		case <-execCtx.Done():
			vm.Interrupt("前置脚本执行超时或被取消")
		case <-done:
		}
	}()

	defer func() {
		if rec := recover(); rec != nil && result.Error == "" {
			result.Proceed = false
			result.Error = fmt.Sprintf("前置脚本执行异常: %v", rec)
			result.DurationMs = time.Since(start).Milliseconds()
		}
	}()

	appendLog := func(args ...goja.Value) {
		if len(result.Logs) >= maxPreScriptLogs {
			return
		}
		parts := make([]string, 0, len(args))
		for _, arg := range args {
			parts = append(parts, formatGojaValue(arg))
		}
		result.Logs = append(result.Logs, strings.Join(parts, " "))
	}

	r.installSandboxGlobals(vm, execCtx, input, appendLog)

	// 将用户脚本包装在单行起头的 IIFE 中，使报错行号与用户编辑框行号对齐。
	wrapped := "(function(ctx){" + script + "\n})(__agp_ctx__)"
	val, err := vm.RunString(wrapped)
	result.DurationMs = time.Since(start).Milliseconds()
	if err != nil {
		result.Proceed = false
		result.Error = formatGojaError(err)
		return result
	}

	proceed, reason, dataVal, rawVal, evalErr := parsePreScriptReturnValue(val)
	result.RawValue = rawVal
	result.Data = dataVal
	if evalErr != "" {
		result.Proceed = false
		result.Error = evalErr
		return result
	}
	result.Proceed = proceed
	result.Reason = reason
	result.OutputText = buildPreScriptOutputText(dataVal, reason, result.Logs)
	return result
}

func (r *GojaPreScriptRunner) installSandboxGlobals(
	vm *goja.Runtime,
	execCtx context.Context,
	input PreScriptContext,
	appendLog func(args ...goja.Value),
) {
	ctxMap := map[string]any{
		"taskId":        input.TaskID,
		"taskName":      input.TaskName,
		"workspaceUri":  input.WorkspaceURI,
		"workspacePath": input.WorkspacePath,
		"triggerSource": input.TriggerSource,
		"prompt":        input.Prompt,
		"lastStatus":    input.LastStatus,
		"lastCascadeId": input.LastCascadeID,
		"lastRunTime":   input.LastRunTime,
	}
	_ = vm.Set("__agp_ctx__", ctxMap)
	_ = vm.Set("ctx", ctxMap)

	consoleObj := vm.NewObject()
	logFn := func(call goja.FunctionCall) goja.Value {
		appendLog(call.Arguments...)
		return goja.Undefined()
	}
	_ = consoleObj.Set("log", logFn)
	_ = consoleObj.Set("info", logFn)
	_ = consoleObj.Set("warn", logFn)
	_ = consoleObj.Set("error", logFn)
	_ = vm.Set("console", consoleObj)
	_ = vm.Set("log", logFn)

	httpObj := vm.NewObject()
	_ = httpObj.Set("request", func(call goja.FunctionCall) goja.Value {
		return r.jsHTTPRequest(vm, execCtx, call.Arguments)
	})
	_ = httpObj.Set("get", func(call goja.FunctionCall) goja.Value {
		return r.jsHTTPMethod(vm, execCtx, http.MethodGet, call.Arguments, false)
	})
	_ = httpObj.Set("post", func(call goja.FunctionCall) goja.Value {
		return r.jsHTTPMethod(vm, execCtx, http.MethodPost, call.Arguments, true)
	})
	_ = vm.Set("http", httpObj)

	fsObj := vm.NewObject()
	_ = fsObj.Set("exists", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return vm.ToValue(false)
		}
		target := resolveSandboxPath(input.WorkspacePath, call.Argument(0).String())
		if target == "" {
			return vm.ToValue(false)
		}
		_, err := os.Stat(target)
		return vm.ToValue(err == nil)
	})
	_ = fsObj.Set("readText", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("fs.readText requires a path argument"))
		}
		target := resolveSandboxPath(input.WorkspacePath, call.Argument(0).String())
		if target == "" {
			panic(vm.NewTypeError("invalid file path"))
		}
		f, err := os.Open(target)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxPreScriptFileReadSize))
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(string(data))
	})
	_ = vm.Set("fs", fsObj)

	_ = vm.Set("exec", func(call goja.FunctionCall) goja.Value {
		return jsExecCommand(vm, execCtx, input.WorkspacePath, call.Arguments)
	})
	_ = vm.Set("sleep", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return goja.Undefined()
		}
		ms := call.Argument(0).ToInteger()
		if ms <= 0 {
			return goja.Undefined()
		}
		timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-execCtx.Done():
			panic(vm.NewGoError(execCtx.Err()))
		case <-timer.C:
		}
		return goja.Undefined()
	})
}

func (r *GojaPreScriptRunner) jsHTTPMethod(
	vm *goja.Runtime,
	execCtx context.Context,
	method string,
	args []goja.Value,
	hasBody bool,
) goja.Value {
	if len(args) == 0 {
		panic(vm.NewTypeError(fmt.Sprintf("http.%s requires a url argument", strings.ToLower(method))))
	}
	opts := map[string]any{
		"url":    args[0].String(),
		"method": method,
	}
	optIndex := 1
	if hasBody && len(args) > 1 && !goja.IsUndefined(args[1]) && !goja.IsNull(args[1]) {
		opts["body"] = args[1].Export()
		optIndex = 2
	}
	if len(args) > optIndex && !goja.IsUndefined(args[optIndex]) && !goja.IsNull(args[optIndex]) {
		if extra, ok := args[optIndex].Export().(map[string]any); ok {
			if _, hasHeaders := extra["headers"]; hasHeaders {
				opts["headers"] = extra["headers"]
			} else if _, hasTimeout := extra["timeoutMs"]; !hasTimeout {
				// 允许第二个/第三个参数直接传入 header 键值对象，如 http.get(url, { Authorization: "Bearer ..." })
				opts["headers"] = extra
			}
			if timeoutVal, ok := extra["timeoutMs"]; ok {
				opts["timeoutMs"] = timeoutVal
			}
		}
	}
	return r.performHTTPRequest(vm, execCtx, opts)
}

func (r *GojaPreScriptRunner) jsHTTPRequest(vm *goja.Runtime, execCtx context.Context, args []goja.Value) goja.Value {
	if len(args) == 0 {
		panic(vm.NewTypeError("http.request requires options or url"))
	}
	var opts map[string]any
	if args[0].ExportType().Kind().String() == "string" {
		opts = map[string]any{"url": args[0].String()}
		if len(args) > 1 && !goja.IsUndefined(args[1]) && !goja.IsNull(args[1]) {
			if extra, ok := args[1].Export().(map[string]any); ok {
				for k, v := range extra {
					opts[k] = v
				}
			}
		}
	} else if m, ok := args[0].Export().(map[string]any); ok {
		opts = m
	} else {
		panic(vm.NewTypeError("http.request expects url string or options object"))
	}
	return r.performHTTPRequest(vm, execCtx, opts)
}

func (r *GojaPreScriptRunner) performHTTPRequest(vm *goja.Runtime, execCtx context.Context, opts map[string]any) goja.Value {
	rawURL := strings.TrimSpace(fmt.Sprint(opts["url"]))
	if rawURL == "" || rawURL == "<nil>" {
		panic(vm.NewTypeError("http request url cannot be empty"))
	}

	method := http.MethodGet
	if m, ok := opts["method"].(string); ok && strings.TrimSpace(m) != "" {
		method = strings.ToUpper(strings.TrimSpace(m))
	}

	var bodyReader io.Reader
	autoJSONContentType := false
	if rawBody, exists := opts["body"]; exists && rawBody != nil {
		switch v := rawBody.(type) {
		case string:
			bodyReader = strings.NewReader(v)
		case []byte:
			bodyReader = bytes.NewReader(v)
		default:
			encoded, err := json.Marshal(v)
			if err != nil {
				panic(vm.NewGoError(err))
			}
			bodyReader = bytes.NewReader(encoded)
			autoJSONContentType = true
		}
	}

	reqCtx := execCtx
	var reqCancel context.CancelFunc
	if rawTimeout, ok := opts["timeoutMs"]; ok {
		if timeoutMs := toInt64(rawTimeout); timeoutMs > 0 {
			reqCtx, reqCancel = context.WithTimeout(execCtx, time.Duration(timeoutMs)*time.Millisecond)
			defer reqCancel()
		}
	}

	req, err := http.NewRequestWithContext(reqCtx, method, rawURL, bodyReader)
	if err != nil {
		panic(vm.NewGoError(err))
	}

	hasContentType := false
	if headersMap, ok := opts["headers"].(map[string]any); ok {
		for k, v := range headersMap {
			key := strings.TrimSpace(k)
			if key == "" || v == nil {
				continue
			}
			if strings.EqualFold(key, "Content-Type") {
				hasContentType = true
			}
			req.Header.Set(key, fmt.Sprint(v))
		}
	}
	if autoJSONContentType && !hasContentType {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		panic(vm.NewGoError(err))
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxPreScriptHTTPBodySize))
	if err != nil {
		panic(vm.NewGoError(err))
	}
	respBody := string(respBytes)

	headersOut := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		if len(vals) > 0 {
			headersOut[strings.ToLower(k)] = strings.Join(vals, ", ")
		}
	}

	respObj := vm.NewObject()
	_ = respObj.Set("status", resp.StatusCode)
	_ = respObj.Set("ok", resp.StatusCode >= 200 && resp.StatusCode < 300)
	_ = respObj.Set("body", respBody)
	_ = respObj.Set("headers", headersOut)
	_ = respObj.Set("json", func(call goja.FunctionCall) goja.Value {
		var parsed any
		if err := json.Unmarshal(respBytes, &parsed); err != nil {
			panic(vm.NewGoError(fmt.Errorf("response body is not valid JSON: %w", err)))
		}
		return vm.ToValue(parsed)
	})
	return respObj
}

func parsePreScriptReturnValue(val goja.Value) (bool, string, any, any, string) {
	if val == nil || goja.IsUndefined(val) {
		return false, "前置脚本未显式 return true/false（返回 undefined）", nil, nil, ""
	}
	if goja.IsNull(val) {
		return false, "前置脚本返回 null", nil, nil, ""
	}

	exported := val.Export()
	switch v := exported.(type) {
	case bool:
		if !v {
			return false, "前置脚本返回 false", nil, v, ""
		}
		return true, "", nil, v, ""
	case map[string]any:
		rawProceed, hasProceed := v["proceed"]
		if !hasProceed {
			return false, "", nil, v, "前置脚本返回对象时必须包含布尔字段 proceed（如 return { proceed: true, reason: '...', data: ... }）"
		}
		proceed, ok := rawProceed.(bool)
		if !ok {
			return false, "", nil, v, "前置脚本返回对象的 proceed 字段必须为布尔值"
		}
		reason := ""
		if rawReason, exists := v["reason"]; exists && rawReason != nil {
			reason = strings.TrimSpace(fmt.Sprint(rawReason))
		}
		if !proceed && reason == "" {
			reason = "前置脚本返回 proceed=false"
		}
		dataVal := extractPreScriptPayload(v)
		return proceed, reason, dataVal, v, ""
	default:
		return false, "", nil, exported, fmt.Sprintf("前置脚本必须返回布尔值 true/false 或 { proceed: boolean, reason?: string, data?: any }，当前返回类型: %T", exported)
	}
}

func extractPreScriptPayload(obj map[string]any) any {
	if len(obj) == 0 {
		return nil
	}
	// 1. 优先识别显式数据字段；若对象仅包含单个显式承载字段且无其他自定义业务字段，直接取其值。
	preferredKeys := []string{"data", "result", "payload", "output", "content", "text", "prompt"}
	extraKeys := make([]string, 0, len(obj))
	for k := range obj {
		if k == "proceed" || k == "reason" {
			continue
		}
		extraKeys = append(extraKeys, k)
	}
	if len(extraKeys) == 0 {
		return nil
	}
	if len(extraKeys) == 1 {
		for _, pk := range preferredKeys {
			if extraKeys[0] == pk {
				return obj[pk]
			}
		}
	}
	// 2. 包含多个业务字段（如 { proceed: true, projectId: 20, bugs: [...] }），保留全部业务字段返回。
	out := make(map[string]any, len(extraKeys))
	for _, k := range extraKeys {
		out[k] = obj[k]
	}
	return out
}

func buildPreScriptOutputText(dataVal any, reason string, logs []string) string {
	var text string
	switch {
	case dataVal != nil:
		text = formatPreScriptDataValue(dataVal)
	case strings.TrimSpace(reason) != "":
		text = strings.TrimSpace(reason)
	case len(logs) > 0:
		text = strings.TrimSpace(strings.Join(logs, "\n"))
	}
	if text == "" {
		return ""
	}
	return truncateUTF8ByRunes(text, maxPreScriptOutputChars)
}

func formatPreScriptDataValue(val any) string {
	if val == nil {
		return ""
	}
	switch v := val.(type) {
	case string:
		return strings.TrimSpace(v)
	case bool, int, int64, float64:
		return fmt.Sprint(v)
	default:
		if b, err := json.MarshalIndent(v, "", "  "); err == nil {
			return string(b)
		}
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
		return fmt.Sprint(v)
	}
}

func truncateUTF8ByRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "\n...[结果过长，已截断]"
}

// BuildPromptWithPreScriptResult 将前置脚本返回的结果注入或附加到任务 Prompt 中。
func BuildPromptWithPreScriptResult(basePrompt string, res PreScriptResult) string {
	prompt := strings.TrimSpace(basePrompt)
	output := strings.TrimSpace(res.OutputText)
	if output == "" {
		output = strings.TrimSpace(buildPreScriptOutputText(res.Data, res.Reason, res.Logs))
	}
	if output == "" {
		return prompt
	}

	hasPlaceholder := strings.Contains(prompt, "{{scriptResult}}") || strings.Contains(prompt, "{{preScriptResult}}")
	if hasPlaceholder {
		replaced := strings.ReplaceAll(prompt, "{{scriptResult}}", output)
		replaced = strings.ReplaceAll(replaced, "{{preScriptResult}}", output)
		return replaced
	}

	if prompt == "" {
		return output
	}
	return prompt + "\n\n---\n【前置检查脚本返回结果】\n" + output
}

func formatGojaValue(val goja.Value) string {
	if val == nil || goja.IsUndefined(val) {
		return "undefined"
	}
	if goja.IsNull(val) {
		return "null"
	}
	exported := val.Export()
	switch v := exported.(type) {
	case string:
		return v
	case bool, int, int64, float64:
		return fmt.Sprint(v)
	default:
		if b, err := json.Marshal(v); err == nil {
			return string(b)
		}
		return fmt.Sprint(v)
	}
}

func formatGojaError(err error) string {
	if err == nil {
		return ""
	}
	var interrupted *goja.InterruptedError
	if errors.As(err, &interrupted) {
		return fmt.Sprint(interrupted.Value())
	}
	return err.Error()
}

func toInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	default:
		return 0
	}
}
