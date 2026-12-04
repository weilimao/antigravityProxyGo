package proxy

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/net/http2"
)

// proxy_h2_mitm.go: MITM 目标域名判定与 HTTP/2 (h2 ALPN) 差异化连接分发器。
// 职责：
//  1. 维持既有 CloudCode / Vertex 域名的 HTTP/1.1 ALPN 行为零变化；
//  2. 对 aicode.googleapis.com 按需协商 "h2" / "http/1.1"，当官方客户端（如 grpc.ClientConn）
//     协商使用 h2 时，通过 http2.Server.ServeConn 透传请求至同一个 ProxyHandler 处理。

// isAICodeHost 判断目标主机名是否为消费者/个人版 AICode 域名（aicode.googleapis.com）。
// 企业版 businessaicode.googleapis.com 保持原隧道直通。
func isAICodeHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if idx := strings.IndexByte(h, ':'); idx >= 0 {
		h = h[:idx]
	}
	return h == "aicode.googleapis.com"
}

// isMITMTargetHost 判断 CONNECT 隧道的目标主机是否需要被 MITM 解密拦截。
func isMITMTargetHost(host string) bool {
	return strings.Contains(host, "generativelanguage.googleapis.com") ||
		strings.Contains(host, "cloudcode-pa.googleapis.com") ||
		strings.Contains(host, "cloudaicompanion.googleapis.com") ||
		strings.Contains(host, "aiplatform.googleapis.com") ||
		isAICodeHost(host)
}

// buildMITMTLSConfig 构造 MITM TLS 服务端配置。
// 仅对支持原生 HTTP/2 gRPC 的 aicode.googleapis.com 宣告 "h2" ALPN；
// 既有 CloudCode / Vertex 域名沿用原始配置以保留完全一致的 TLS/HTTP1.1 指纹。
func buildMITMTLSConfig(cert *tls.Certificate, host string) *tls.Config {
	cfg := &tls.Config{
		Certificates: []tls.Certificate{*cert},
	}
	if isAICodeHost(host) {
		cfg.NextProtos = []string{"h2", "http/1.1"}
	}
	return cfg
}

// dispatchMITMConn 根据握手后的 ALPN 协议将解密连接分发至 HTTP/2 或 HTTP/1.1 服务通道。
func (pe *ProxyEngine) dispatchMITMConn(tlsClientConn *tls.Conn, host, relayUserID, relayAPIKeyID string, connectStart time.Time) {
	var connToEnqueue net.Conn = tlsClientConn
	if relayUserID != "" {
		connToEnqueue = &MetadataConn{
			Conn:          tlsClientConn,
			RelayUserID:   relayUserID,
			RelayAPIKeyID: relayAPIKeyID,
		}
	}

	proto := tlsClientConn.ConnectionState().NegotiatedProtocol
	if proto == "h2" {
		pe.logFn(fmt.Sprintf("🔗 [CONNECT 计时] H2 MITM 隧道建立完成 (%s): %dms", host, time.Since(connectStart).Milliseconds()))
		go pe.serveHTTP2MITMConn(connToEnqueue, relayUserID, relayAPIKeyID)
		return
	}

	pe.logFn(fmt.Sprintf("🔗 [CONNECT 计时] 隧道建立完成 (%s): %dms", host, time.Since(connectStart).Milliseconds()))
	select {
	case pe.mitmListener.conns <- connToEnqueue:
	case <-time.After(3 * time.Second): // 允许排队等待最长 3 秒，避免高并发下瞬间溢出丢弃
		tlsClientConn.Close()
	}
}

func (pe *ProxyEngine) serveHTTP2MITMConn(conn net.Conn, relayUserID, relayAPIKeyID string) {
	defer conn.Close()
	ctx := context.Background()
	if relayUserID != "" {
		ctx = context.WithValue(ctx, RelayUserCtxKey, relayUserID)
	}
	if relayAPIKeyID != "" {
		ctx = context.WithValue(ctx, RelayAPIKeyCtxKey, relayAPIKeyID)
	}
	h2Srv := &http2.Server{}
	h2Srv.ServeConn(conn, &http2.ServeConnOpts{
		Context: ctx,
		Handler: pe.handler,
	})
}
