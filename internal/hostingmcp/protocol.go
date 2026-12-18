package hostingmcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"antigravity-proxy/internal/db"
	"antigravity-proxy/internal/hosting"
)

const (
	defaultProtocolVersion = "2025-03-26"
	legacyProtocolVersion  = "2024-11-05"
	defaultServerName      = "antigravity-hosting-mcp"
)

// HostingService 定义 MCP 服务依赖的「悠闲托管」业务能力接口（依赖注入边界）。
type HostingService interface {
	ListWorkspaces(ctx context.Context) ([]hosting.WorkspaceProject, error)
	ListModels(ctx context.Context) ([]hosting.ModelOption, error)
	ListTasks() ([]db.HostingTask, error)
	GetTask(id int64) (*db.HostingTask, error)
	SaveTask(task *db.HostingTask) error
	ListLogs(limit, offset int) ([]db.HostingRunLog, int, error)
	TestPreScript(ctx context.Context, script string, input hosting.PreScriptContext) hosting.PreScriptResult
	RunTaskNow(id int64) error
	ToggleTask(id int64, enabled bool) error
	NotifyUpdated()
	Logf(format string, args ...any)
}

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Dispatcher 负责分发标准 MCP JSON-RPC 2.0 请求。
type Dispatcher struct {
	svc           HostingService
	serverName    string
	serverVersion string
}

// NewDispatcher 创建 MCP 协议分发器。
func NewDispatcher(svc HostingService, serverVersion string) *Dispatcher {
	ver := strings.TrimSpace(serverVersion)
	if ver == "" {
		ver = "1.0.0"
	}
	return &Dispatcher{
		svc:           svc,
		serverName:    defaultServerName,
		serverVersion: ver,
	}
}

// HandleRaw 解析单条 JSON-RPC 消息并执行；若为 notification 则返回 (nil, true, nil)。
func (d *Dispatcher) HandleRaw(ctx context.Context, raw []byte) ([]byte, bool, error) {
	var req jsonRPCRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		resp := jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &jsonRPCError{Code: -32700, Message: "Parse error: " + err.Error()},
		}
		out, _ := json.Marshal(resp)
		return out, false, nil
	}

	if req.JSONRPC == "" {
		req.JSONRPC = "2.0"
	}

	isNotification := len(req.ID) == 0 || string(req.ID) == "null"
	if strings.HasPrefix(req.Method, "notifications/") {
		return nil, true, nil
	}

	res, rpcErr := d.dispatchMethod(ctx, req.Method, req.Params)
	if isNotification {
		return nil, true, nil
	}

	id := req.ID
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	resp := jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
	}
	if rpcErr != nil {
		resp.Error = rpcErr
	} else {
		resp.Result = res
	}
	out, err := json.Marshal(resp)
	if err != nil {
		return nil, false, err
	}
	return out, false, nil
}

func (d *Dispatcher) dispatchMethod(ctx context.Context, method string, params json.RawMessage) (any, *jsonRPCError) {
	switch method {
	case "initialize":
		return d.handleInitialize(params), nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": listToolDefinitions()}, nil
	case "tools/call":
		return d.handleToolsCall(ctx, params)
	case "resources/list":
		return map[string]any{"resources": listResourceDefinitions()}, nil
	case "resources/read":
		return d.handleResourceRead(params)
	case "prompts/list":
		return map[string]any{"prompts": listPromptDefinitions()}, nil
	case "prompts/get":
		return d.handlePromptGet(params)
	default:
		return nil, &jsonRPCError{
			Code:    -32601,
			Message: fmt.Sprintf("Method not found: %s", method),
		}
	}
}

func (d *Dispatcher) handleInitialize(params json.RawMessage) map[string]any {
	var initReq struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if len(params) > 0 {
		_ = json.Unmarshal(params, &initReq)
	}
	protoVer := defaultProtocolVersion
	switch strings.TrimSpace(initReq.ProtocolVersion) {
	case legacyProtocolVersion, "2024-10-07":
		protoVer = initReq.ProtocolVersion
	case defaultProtocolVersion, "2025-06-18":
		protoVer = initReq.ProtocolVersion
	}

	return map[string]any{
		"protocolVersion": protoVer,
		"capabilities": map[string]any{
			"tools": map[string]any{
				"listChanged": false,
			},
			"resources": map[string]any{
				"subscribe":   false,
				"listChanged": false,
			},
			"prompts": map[string]any{
				"listChanged": false,
			},
		},
		"serverInfo": map[string]any{
			"name":    d.serverName,
			"version": d.serverVersion,
		},
		"instructions": "你已接入 Antigravity Proxy「悠闲托管」MCP 服务。帮用户编写托管前置检查 JS 脚本时，建议按以下顺序操作：" +
			"1) 调用 hosting_get_prescript_spec 获取沙箱内置 API 与返回值规范；" +
			"2) 调用 hosting_list_tasks / hosting_list_workspaces 了解目标任务与工程路径；" +
			"3) 调用 hosting_test_prescript 在真实 goja 沙箱试运行并确认无语法/运行时报错且返回 true/false 或 {proceed, reason} 符合预期；" +
			"4) 调用 hosting_set_prescript（或 hosting_save_task）写入任务并自动刷新桌面端界面。",
	}
}
