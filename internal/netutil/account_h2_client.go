package netutil

import (
	"crypto/tls"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"
)

// account_h2_client.go: 为需要原生 HTTP/2（如 aicode.googleapis.com 的 gRPC / h2 通道）
// 提供按账号物理隔离的 HTTP/2 Transport 池，与 account_client.go 中维持 HTTP/1.1 指纹
// （ForceAttemptHTTP2=false）的 CloudCode 连接池完全解耦、互不干扰。

var (
	accountH2TransportsMu sync.RWMutex
	accountH2Transports   = make(map[string]*http.Transport)

	sharedH2Transport *http.Transport
	sharedH2Once      sync.Once
)

func getSharedH2Transport() *http.Transport {
	sharedH2Once.Do(func() {
		sharedH2Transport = NewIsolatedH2Transport()
	})
	return sharedH2Transport
}

// NewIsolatedH2Transport 创建支持 HTTP/2（h2 ALPN）且禁用跨号 TLS Session Ticket 复用的独立 Transport。
func NewIsolatedH2Transport() *http.Transport {
	tr := &http.Transport{
		Proxy:                 GetSystemProxy,
		DialContext:           DialContext,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     true,
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true,
			ClientSessionCache: nil,
			NextProtos:         []string{"h2", "http/1.1"},
		},
	}
	_ = http2.ConfigureTransport(tr)
	return tr
}

// GetAccountH2Transport 获取或创建指定账号键专属的 HTTP/2 *http.Transport。
// 若 accountKey 为空，则回退至全局共享 HTTP/2 Transport。
func GetAccountH2Transport(accountKey string) *http.Transport {
	key := NormalizeAccountTransportKey(accountKey)
	if key == "" {
		return getSharedH2Transport()
	}

	accountH2TransportsMu.RLock()
	tr, exists := accountH2Transports[key]
	accountH2TransportsMu.RUnlock()
	if exists && tr != nil {
		return tr
	}

	accountH2TransportsMu.Lock()
	defer accountH2TransportsMu.Unlock()
	if tr, exists = accountH2Transports[key]; exists && tr != nil {
		return tr
	}
	if len(accountH2Transports) >= 256 {
		for k, oldTr := range accountH2Transports {
			if strings.HasPrefix(k, "tok-") {
				delete(accountH2Transports, k)
				if oldTr != nil {
					oldTr.CloseIdleConnections()
				}
			}
		}
	}
	tr = NewIsolatedH2Transport()
	accountH2Transports[key] = tr
	return tr
}

// GetAccountH2Client 返回绑定指定账号专属 HTTP/2 连接池的 *http.Client。
func GetAccountH2Client(accountKey string, timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: GetAccountH2Transport(accountKey),
		Timeout:   timeout,
	}
}

// CloseAccountH2IdleConnections 仅关闭指定账号 HTTP/2 连接池中的空闲连接。
func CloseAccountH2IdleConnections(accountKey string) {
	key := NormalizeAccountTransportKey(accountKey)
	if key == "" {
		if sharedH2Transport != nil {
			sharedH2Transport.CloseIdleConnections()
		}
		return
	}
	accountH2TransportsMu.RLock()
	tr, exists := accountH2Transports[key]
	accountH2TransportsMu.RUnlock()
	if exists && tr != nil {
		tr.CloseIdleConnections()
	}
}

// CloseAccountH2Transport 关闭并移除指定账号的专属 HTTP/2 Transport。
func CloseAccountH2Transport(accountKey string) {
	key := NormalizeAccountTransportKey(accountKey)
	if key == "" {
		return
	}
	accountH2TransportsMu.Lock()
	tr, exists := accountH2Transports[key]
	if exists {
		delete(accountH2Transports, key)
	}
	accountH2TransportsMu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

// ResetAllAccountH2Transports 关闭并清空所有账号的专属 HTTP/2 连接池及共享 HTTP/2 连接池。
func ResetAllAccountH2Transports() {
	accountH2TransportsMu.Lock()
	oldMap := accountH2Transports
	accountH2Transports = make(map[string]*http.Transport)
	accountH2TransportsMu.Unlock()

	for _, tr := range oldMap {
		if tr != nil {
			tr.CloseIdleConnections()
		}
	}
	if sharedH2Transport != nil {
		sharedH2Transport.CloseIdleConnections()
	}
}
