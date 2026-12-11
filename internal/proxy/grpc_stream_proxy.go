package proxy

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
	"antigravity-proxy/internal/stats"
)

const maxGRPCStreamCaptureBytes = 32 * 1024

// boundedStreamCapture 在不阻塞流式传输的前提下，仅捕获前 maxBytes 字节的报文样本用于抓包诊断。
type boundedStreamCapture struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	maxBytes int
}

func newBoundedStreamCapture(maxBytes int) *boundedStreamCapture {
	return &boundedStreamCapture{maxBytes: maxBytes}
}

func (c *boundedStreamCapture) Write(p []byte) {
	if c == nil || len(p) == 0 || c.maxBytes <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rem := c.maxBytes - c.buf.Len()
	if rem <= 0 {
		return
	}
	if len(p) > rem {
		p = p[:rem]
	}
	_, _ = c.buf.Write(p)
}

func (c *boundedStreamCapture) Bytes() []byte {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.buf.Bytes())
}

// teeStreamReadCloser 在边读边转发请求流时旁路截取首段样本，完全透传 Read/Close 行为，绝不提前缓冲至 EOF。
type teeStreamReadCloser struct {
	rc      io.ReadCloser
	capture *boundedStreamCapture
}

func (t *teeStreamReadCloser) Read(p []byte) (int, error) {
	n, err := t.rc.Read(p)
	if n > 0 && t.capture != nil {
		t.capture.Write(p[:n])
	}
	return n, err
}

func (t *teeStreamReadCloser) Close() error {
	if t.rc != nil {
		return t.rc.Close()
	}
	return nil
}

// grpcStreamRoundTripper 返回用于全双工 gRPC 转发的底层 RoundTripper（直连不经过 http.Client.Timeout 整包超时限制）。
func (h *ProxyHandler) grpcStreamRoundTripper(outHeaders http.Header, useRemoteRelay bool) http.RoundTripper {
	if h.client != nil && h.client.Transport != nil {
		if _, isStdTransport := h.client.Transport.(*http.Transport); !isStdTransport {
			return h.client.Transport
		}
	}
	if useRemoteRelay {
		return h.getRemoteH2Transport()
	}
	auth := ""
	if outHeaders != nil {
		auth = strings.TrimSpace(outHeaders.Get("Authorization"))
	}
	return netutil.GetAccountH2Transport(auth)
}

// prepareGRPCOutboundHeaders 克隆入站请求头并剥离 HTTP/1.1 hop-by-hop 头、内部中继头及冲突指纹头，
// 同时保留 HTTP/2 gRPC 必需的 Te: trailers 与 Content-Type: application/grpc*。
func (h *ProxyHandler) prepareGRPCOutboundHeaders(r *http.Request, targetHost, targetUrl string) (http.Header, string) {
	outHeaders := r.Header.Clone()
	if outHeaders == nil {
		outHeaders = make(http.Header)
	}

	if outHeaders.Get("Authorization") != "" {
		outHeaders.Del("x-goog-api-key")
		outHeaders.Del("X-Goog-Api-Key")
		if parsedUrl, err := url.Parse(targetUrl); err == nil {
			q := parsedUrl.Query()
			if q.Get("key") != "" {
				q.Del("key")
				parsedUrl.RawQuery = q.Encode()
				targetUrl = parsedUrl.String()
			}
		}
	}

	hopAndInternalHeaders := []string{
		"Connection",
		"Proxy-Connection",
		"Keep-Alive",
		"Transfer-Encoding",
		"Upgrade",
		"Content-Length",
		"Host",
		"X-Relay-User-Id",
		"X-Relay-Api-Key-Id",
		"X-Antigravity-Original-Path",
		"X-Antigravity-Original-Method",
		"X-Antigravity-Req-ID",
		"X-Antigravity-Client-Session",
	}
	for _, hdr := range hopAndInternalHeaders {
		outHeaders.Del(hdr)
		outHeaders.Del(strings.ToLower(hdr))
	}
	sanitizeConflictingClientHeaders(outHeaders)
	outHeaders.Set("Host", targetHost)

	ua := outHeaders.Get("User-Agent")
	if !isNativeOfficialAntigravityClient(ua) {
		if h.accountMgr != nil {
			outHeaders.Set("User-Agent", h.accountMgr.GetAntigravityUserAgent())
		} else {
			outHeaders.Set("User-Agent", account.FormatAntigravityUserAgent(account.DefaultAntigravityCliVersion))
		}
	}
	return outHeaders, targetUrl
}

// serveGRPCStream 以零缓冲全双工模式透传 HTTP/2 gRPC 流（支持双向流如 StreamVoice、服务端流与一元 gRPC）。
// 关键不变量：
//  1. 绝不在上游 RoundTrip 返回前读取整个 r.Body，确保客户端保持请求流开启时上游可同步下发响应头与下行帧；
//  2. 绝不在收到完整响应前缓冲 resp.Body，每读到一帧立即 Flush 写回客户端；
//  3. 不设整包 Client.Timeout / 固定请求超时，仅跟随下游 r.Context() 生命周期联动取消；
//  4. 响应 EOF 后通过 http.TrailerPrefix 动态回写 Grpc-Status / Grpc-Message 等 HTTP/2 尾帧。
func (h *ProxyHandler) serveGRPCStream(
	w http.ResponseWriter,
	r *http.Request,
	targetHost string,
	targetPath string,
	startTime time.Time,
	useRemoteRelay bool,
	relayUserID string,
	relayAPIKeyID string,
) {
	firstByteRec := stats.NewFirstByteRecorder(startTime)
	logPrefix := fmt.Sprintf("[gRPCStream][%s -> %s%s]", r.Method, targetHost, r.URL.Path)
	if h.logFn != nil {
		h.logFn(fmt.Sprintf("%s 🔄 启动全双工 HTTP/2 gRPC 流式透传 (remoteRelay=%v)", logPrefix, useRemoteRelay))
	}

	targetUrl := "https://" + targetHost + targetPath
	outHeaders, sanitizedUrl := h.prepareGRPCOutboundHeaders(r, targetHost, targetUrl)
	targetUrl = sanitizedUrl

	reqSample := newBoundedStreamCapture(maxGRPCStreamCaptureBytes)
	var reqBody io.ReadCloser = http.NoBody
	if r.Body != nil {
		reqBody = &teeStreamReadCloser{rc: r.Body, capture: reqSample}
	}

	proxyReq, errReq := http.NewRequestWithContext(r.Context(), r.Method, targetUrl, reqBody)
	if errReq != nil {
		if h.logFn != nil {
			h.logFn(fmt.Sprintf("%s ❌ 构造上游 gRPC 请求失败: %v", logPrefix, errReq))
		}
		writeGRPCStatusResponse(w, "13", sanitizeGRPCMessage(fmt.Sprintf("failed to build upstream gRPC request: %v", errReq)))
		return
	}
	proxyReq.Host = targetHost
	proxyReq.Header = outHeaders
	proxyReq.ContentLength = -1

	rt := h.grpcStreamRoundTripper(outHeaders, useRemoteRelay)
	resp, errDo := rt.RoundTrip(proxyReq)
	if errDo != nil {
		if r.Context().Err() != nil {
			if h.logFn != nil {
				h.logFn(fmt.Sprintf("%s ⏹️ 下游客户端已取消 gRPC 流连接", logPrefix))
			}
			return
		}
		if h.logFn != nil {
			h.logFn(fmt.Sprintf("%s ❌ 上游 gRPC 建连/握手失败: %v", logPrefix, errDo))
		}
		logged := false
		if h.statsTracker != nil && h.errLogger != nil {
			h.logRequestToTracker(&logged, http.StatusBadGateway, errDo.Error(), targetPath, 0, reqSample.Bytes(), "grpc-stream", "直连", 0, r, 0, 0, "", startTime, targetHost, firstByteRec, "")
		}
		writeGRPCStatusResponse(w, "14", sanitizeGRPCMessage(fmt.Sprintf("upstream gRPC unavailable: %v", errDo)))
		return
	}
	defer resp.Body.Close()

	for k, values := range resp.Header {
		if strings.EqualFold(k, "Trailer") || strings.EqualFold(k, "Content-Length") {
			continue
		}
		for _, v := range values {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)

	flusher, hasFlusher := w.(http.Flusher)
	if hasFlusher {
		flusher.Flush()
	}

	cancelChan := make(chan struct{})
	go func() {
		select {
		case <-r.Context().Done():
			_ = resp.Body.Close()
		case <-cancelChan:
		}
	}()
	defer close(cancelChan)

	respSample := newBoundedStreamCapture(maxGRPCStreamCaptureBytes)
	buf := make([]byte, 16*1024)
	var upstreamReadErr error
	var clientWriteErr error

	for {
		n, errRead := resp.Body.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			firstByteRec.MarkFirstByte()
			respSample.Write(chunk)
			if _, errWrite := w.Write(chunk); errWrite != nil {
				clientWriteErr = errWrite
				break
			}
			if hasFlusher {
				flusher.Flush()
			}
		}
		if errRead != nil {
			if errRead != io.EOF {
				upstreamReadErr = errRead
			}
			break
		}
	}

	// 响应流结束后，使用 http.TrailerPrefix 动态写入全部 HTTP/2 Trailers（如 Grpc-Status / Grpc-Message）
	for k, values := range resp.Trailer {
		prefixedKey := http.TrailerPrefix + http.CanonicalHeaderKey(k)
		w.Header()[prefixedKey] = append([]string(nil), values...)
	}
	if upstreamReadErr != nil && len(resp.Trailer) == 0 && clientWriteErr == nil && r.Context().Err() == nil {
		w.Header()[http.TrailerPrefix+"Grpc-Status"] = []string{"14"}
		w.Header()[http.TrailerPrefix+"Grpc-Message"] = []string{sanitizeGRPCMessage(upstreamReadErr.Error())}
	}

	errDetail := ""
	if upstreamReadErr != nil && r.Context().Err() == nil {
		errDetail = upstreamReadErr.Error()
		if h.logFn != nil {
			h.logFn(fmt.Sprintf("%s ⚠️ 上游 gRPC 响应流读取中断: %v", logPrefix, upstreamReadErr))
		}
	}
	if clientWriteErr != nil && h.logFn != nil {
		h.logFn(fmt.Sprintf("%s ⚠️ 下游 gRPC 写入中断: %v", logPrefix, clientWriteErr))
	}

	if h.packetCap != nil {
		h.packetCap.SavePacket(r.Method, targetHost, targetPath, r.Header, reqSample.Bytes(), resp.Header, respSample.Bytes(), resp.StatusCode)
	}
	logged := false
	if h.statsTracker != nil && h.errLogger != nil {
		h.logRequestToTracker(&logged, resp.StatusCode, errDetail, targetPath, 0, reqSample.Bytes(), "grpc-stream", "直连", 0, r, 0, 0, "", startTime, targetHost, firstByteRec, "")
	}
	if h.relayStatsCallback != nil && relayUserID != "" {
		durationMs := firstByteRec.StreamDurationMs(time.Now())
		if durationMs <= 0 {
			durationMs = 1
		}
		firstByteMs := firstByteRec.FirstByteMs(time.Since(startTime).Milliseconds())
		if firstByteMs <= 0 {
			firstByteMs = 1
		}
		h.relayStatsCallback("直连", relayUserID, relayAPIKeyID, "grpc-stream", 0, 0, 0, r.Method, targetHost, targetPath, "", durationMs, firstByteMs, resp.StatusCode, r.Header.Get("X-Antigravity-Req-ID"))
	}
}

func sanitizeGRPCMessage(msg string) string {
	msg = strings.ReplaceAll(msg, "\r", " ")
	msg = strings.ReplaceAll(msg, "\n", " ")
	return strings.TrimSpace(msg)
}
