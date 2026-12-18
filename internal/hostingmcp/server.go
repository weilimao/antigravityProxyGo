package hostingmcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultListenHost    = "127.0.0.1"
	maxMCPRequestBytes   = 2 * 1024 * 1024
	sseKeepAliveInterval = 25 * time.Second
)

// ServerStatus 描述本地 Hosting MCP 服务运行状态。
type ServerStatus struct {
	Running bool   `json:"running"`
	Port    int    `json:"port"`
	BaseURL string `json:"baseUrl"`
	MCPURL  string `json:"mcpUrl"`
	SSEURL  string `json:"sseUrl"`
	Error   string `json:"error,omitempty"`
}

type sseSession struct {
	id string
	ch chan []byte
}

// Server 提供本机回环 HTTP MCP 服务（同时兼容 Streamable HTTP 与 Legacy SSE）。
type Server struct {
	dispatcher *Dispatcher
	port       int

	mu          sync.Mutex
	running     bool
	lastErr     string
	listener    net.Listener
	httpServer  *http.Server
	sseSessions map[string]*sseSession
	streamSess  map[string]bool
}

// NewServer 创建 Hosting MCP HTTP 服务实例。
func NewServer(svc HostingService, port int, serverVersion string) *Server {
	if port <= 0 {
		port = 18766
	}
	return &Server{
		dispatcher:  NewDispatcher(svc, serverVersion),
		port:        port,
		sseSessions: make(map[string]*sseSession),
		streamSess:  make(map[string]bool),
	}
}

// Handler 返回可直接挂载到 httptest.NewServer 的 HTTP 路由处理器。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/mcp", s.handleStreamableMCP)
	mux.HandleFunc("/sse", s.handleSSEConnect)
	mux.HandleFunc("/message", s.handleSSEMessage)
	return withLoopbackSecurity(mux)
}

// Start 在 127.0.0.1:<port> 启动本地 MCP HTTP 服务。
func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running {
		return nil
	}

	addr := fmt.Sprintf("%s:%d", defaultListenHost, s.port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.lastErr = err.Error()
		return fmt.Errorf("启动 Hosting MCP 服务失败 (%s): %w", addr, err)
	}

	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok && tcpAddr.Port > 0 {
		s.port = tcpAddr.Port
	}

	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.listener = ln
	s.httpServer = srv
	s.running = true
	s.lastErr = ""

	go func() {
		err := srv.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.mu.Lock()
			s.lastErr = err.Error()
			s.running = false
			s.mu.Unlock()
		}
	}()
	return nil
}

// Stop 优雅关闭 MCP HTTP 服务并清理所有活跃 SSE 会话。
func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	srv := s.httpServer
	s.running = false
	for id, sess := range s.sseSessions {
		close(sess.ch)
		delete(s.sseSessions, id)
	}
	s.streamSess = make(map[string]bool)
	s.mu.Unlock()

	if srv != nil {
		if ctx == nil {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(context.Background(), 800*time.Millisecond)
			defer cancel()
		}
		return srv.Shutdown(ctx)
	}
	return nil
}

// Status 返回当前 MCP 服务状态与连接 URL。
func (s *Server) Status() ServerStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	base := fmt.Sprintf("http://%s:%d", defaultListenHost, s.port)
	return ServerStatus{
		Running: s.running,
		Port:    s.port,
		BaseURL: base,
		MCPURL:  base + "/mcp",
		SSEURL:  base + "/sse",
		Error:   s.lastErr,
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	st := s.Status()
	_, _ = fmt.Fprintf(w, `{"ok":true,"running":%t,"port":%d}`, st.Running, st.Port)
}

func (s *Server) handleStreamableMCP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodOptions:
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodDelete:
		sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
		if sid != "" {
			s.mu.Lock()
			delete(s.streamSess, sid)
			s.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodGet:
		if !strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") {
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		s.serveStreamableGET(w, r)
		return
	case http.MethodPost:
		// 继续向下处理
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxMCPRequestBytes))
	if err != nil {
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}

	sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
	if sid == "" {
		sid = newSessionID()
		s.mu.Lock()
		s.streamSess[sid] = true
		s.mu.Unlock()
	}

	respBytes, isNotify, err := s.dispatcher.HandleRaw(r.Context(), body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Mcp-Session-Id", sid)
	if isNotify || len(respBytes) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(respBytes)
}

func (s *Server) serveStreamableGET(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ticker := time.NewTicker(sseKeepAliveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = w.Write([]byte(": keepalive\n\n"))
			flusher.Flush()
		}
	}
}

func (s *Server) handleSSEConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	sid := newSessionID()
	sess := &sseSession{
		id: sid,
		ch: make(chan []byte, 32),
	}
	s.mu.Lock()
	s.sseSessions[sid] = sess
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if cur, exists := s.sseSessions[sid]; exists && cur == sess {
			delete(s.sseSessions, sid)
			close(sess.ch)
		}
		s.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	_, _ = fmt.Fprintf(w, "event: endpoint\ndata: /message?sessionId=%s\n\n", sid)
	flusher.Flush()

	ticker := time.NewTicker(sseKeepAliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg, open := <-sess.ch:
			if !open {
				return
			}
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", string(msg))
			flusher.Flush()
		case <-ticker.C:
			_, _ = w.Write([]byte(": keepalive\n\n"))
			flusher.Flush()
		}
	}
}

func (s *Server) handleSSEMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	sid := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if sid == "" {
		http.Error(w, "Missing sessionId", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	sess, ok := s.sseSessions[sid]
	s.mu.Unlock()
	if !ok {
		http.Error(w, "Unknown or expired sessionId", http.StatusNotFound)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxMCPRequestBytes))
	if err != nil {
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}

	respBytes, isNotify, err := s.dispatcher.HandleRaw(r.Context(), body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if !isNotify && len(respBytes) > 0 {
		select {
		case sess.ch <- respBytes:
		case <-time.After(3 * time.Second):
			http.Error(w, "SSE client backpressure timeout", http.StatusGatewayTimeout)
			return
		}
	}
	w.WriteHeader(http.StatusAccepted)
}

func withLoopbackSecurity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" {
			if !isLocalhostOrigin(origin) {
				http.Error(w, "Forbidden non-local Origin", http.StatusForbidden)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept, Mcp-Session-Id")
			w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id")
		}
		next.ServeHTTP(w, r)
	})
}

func isLocalhostOrigin(rawOrigin string) bool {
	u, err := url.Parse(rawOrigin)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func newSessionID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
