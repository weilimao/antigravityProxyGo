package hostingmcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// RunStdioBridge 以 stdio 模式运行 MCP 转发桥，将每行 JSON-RPC 转发到运行中桌面端的本地 MCP HTTP 端口。
func RunStdioBridge(mcpURL string, stdin io.Reader, stdout io.Writer) error {
	if strings.TrimSpace(mcpURL) == "" {
		mcpURL = "http://127.0.0.1:18766/mcp"
	}
	if stdin == nil {
		stdin = os.Stdin
	}
	if stdout == nil {
		stdout = os.Stdout
	}

	client := &http.Client{Timeout: 25 * time.Second}
	scanner := bufio.NewScanner(stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var sessionID string

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		req, err := http.NewRequest(http.MethodPost, mcpURL, bytes.NewBufferString(line))
		if err != nil {
			writeStdioRPCError(stdout, line, -32603, err.Error())
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}

		resp, err := client.Do(req)
		if err != nil {
			writeStdioRPCError(stdout, line, -32000,
				fmt.Sprintf("无法连接桌面端 Hosting MCP 服务 (%s)，请先启动 Antigravity Proxy 桌面端并开启 MCP 服务: %v", mcpURL, err))
			continue
		}

		if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
			sessionID = sid
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMCPRequestBytes))
		_ = resp.Body.Close()

		if readErr != nil {
			writeStdioRPCError(stdout, line, -32603, readErr.Error())
			continue
		}
		if resp.StatusCode == http.StatusAccepted || len(bytes.TrimSpace(respBody)) == 0 {
			continue
		}
		if resp.StatusCode >= 400 {
			writeStdioRPCError(stdout, line, -32001, fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody))))
			continue
		}

		_, _ = fmt.Fprintf(stdout, "%s\n", strings.TrimSpace(string(respBody)))
	}

	return scanner.Err()
}

func writeStdioRPCError(out io.Writer, reqLine string, code int, msg string) {
	var parsed struct {
		ID json.RawMessage `json:"id"`
	}
	_ = json.Unmarshal([]byte(reqLine), &parsed)
	if len(parsed.ID) == 0 || string(parsed.ID) == "null" {
		return
	}
	resp := jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      parsed.ID,
		Error: &jsonRPCError{
			Code:    code,
			Message: msg,
		},
	}
	b, _ := json.Marshal(resp)
	_, _ = fmt.Fprintf(out, "%s\n", string(b))
}
