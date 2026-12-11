package proxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"antigravity-proxy/internal/account"
	"antigravity-proxy/internal/netutil"
	"antigravity-proxy/internal/pricing"
	"antigravity-proxy/internal/session"
	"antigravity-proxy/internal/stats"
	"golang.org/x/net/http2"
)

type mockStreamRemoteRelay struct {
	connected bool
}

func (m *mockStreamRemoteRelay) IsConnected() bool { return m.connected }
func (m *mockStreamRemoteRelay) DialThroughRemote(targetHostPort string) (net.Conn, error) {
	return nil, io.EOF
}
func (m *mockStreamRemoteRelay) GetConfig() RemoteConfig                     { return RemoteConfig{} }
func (m *mockStreamRemoteRelay) FetchAndSaveRemoteLogDetail(string, string) error { return nil }

func newGRPCTestHandler(t *testing.T, dataDir string, captureOn bool) (*ProxyHandler, *stats.PacketCapturer) {
	t.Helper()
	accMgr := account.NewManager()
	accMgr.Init(dataDir)
	accMgr.SetPoolMode(true)
	sessionRouter := session.NewRouter()
	sessionRouter.Init(dataDir)
	pricingMgr := pricing.NewManager()
	packetCap := stats.NewPacketCapturer(nil, nil, func() bool { return captureOn })

	h := NewProxyHandler(
		accMgr,
		sessionRouter,
		stats.NewTracker(pricingMgr),
		stats.NewUsageTracker(pricingMgr),
		stats.NewRetryErrorLogger(),
		packetCap,
		func(s string) { t.Log(s) },
		nil, nil, nil, nil,
		func() int { return 1 },
		func() int { return 0 },
		func() int64 { return 10 * 1024 * 1024 },
		func() int { return 10 },
		nil, nil,
	)
	t.Cleanup(netutil.ResetAllAccountTransports)
	t.Cleanup(h.ResetRemoteClient)
	return h, packetCap
}

func startMITMH2TestServer(t *testing.T, handler http.Handler) (*httptest.Server, *http2.Transport) {
	t.Helper()
	dataDir := t.TempDir()
	cm := NewCertManager()
	caCertPath := filepath.Join(dataDir, "certs", "certs", "ca.pem")
	caKeyPath := filepath.Join(dataDir, "certs", "keys", "ca.private.key")
	if err := cm.Init(caCertPath, caKeyPath); err != nil {
		t.Fatalf("certMgr init failed: %v", err)
	}
	cert, err := cm.GetCertificate("aicode.googleapis.com")
	if err != nil {
		t.Fatalf("GetCertificate failed: %v", err)
	}
	caPEM, err := os.ReadFile(caCertPath)
	if err != nil {
		t.Fatalf("read ca.pem failed: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)

	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = true
	srv.TLS = buildMITMTLSConfig(cert, "aicode.googleapis.com")
	srv.StartTLS()
	t.Cleanup(srv.Close)

	tr := &http2.Transport{
		TLSClientConfig: &tls.Config{
			RootCAs:    pool,
			ServerName: "aicode.googleapis.com",
		},
	}
	t.Cleanup(tr.CloseIdleConnections)
	return srv, tr
}

func TestGRPCStream_BidirectionalFullDuplexWithoutClientEOF(t *testing.T) {
	dataDir := t.TempDir()
	h, _ := newGRPCTestHandler(t, dataDir, false)

	// 上游模拟 Google StreamVoice 双向流服务端：收到第一帧后不等待请求 EOF 立即回写第一帧并 Flush
	var upstreamSawFrame1 = make(chan []byte, 1)
	var upstreamSawFrame2 = make(chan []byte, 1)
	upstreamSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, _ := w.(http.Flusher)

		firstChunk := make([]byte, 64)
		n1, err1 := r.Body.Read(firstChunk)
		if err1 != nil && err1 != io.EOF {
			t.Errorf("upstream read frame1 error: %v", err1)
			return
		}
		upstreamSawFrame1 <- append([]byte(nil), firstChunk[:n1]...)

		w.Header().Set("Content-Type", "application/grpc")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("srv-listening-frame"))
		if flusher != nil {
			flusher.Flush()
		}

		// 继续读取客户端后续音频帧直到客户端主动结束请求流
		rest, errRest := io.ReadAll(r.Body)
		if errRest != nil {
			t.Errorf("upstream read rest error: %v", errRest)
			return
		}
		upstreamSawFrame2 <- rest

		_, _ = w.Write([]byte("|srv-final-frame"))
		if flusher != nil {
			flusher.Flush()
		}
		w.Header()[http.TrailerPrefix+"Grpc-Status"] = []string{"0"}
		w.Header()[http.TrailerPrefix+"Grpc-Message"] = []string{"voice-ok"}
	}))
	upstreamSrv.EnableHTTP2 = true
	upstreamSrv.StartTLS()
	defer upstreamSrv.Close()

	upstreamURL, _ := url.Parse(upstreamSrv.URL)
	upstreamTr := &http2.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	defer upstreamTr.CloseIdleConnections()

	// 把 aicode.googleapis.com 重定向至本地 HTTP/2 测试上游
	h.client.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		cloned := req.Clone(req.Context())
		cloned.URL.Scheme = "https"
		cloned.URL.Host = upstreamURL.Host
		return upstreamTr.RoundTrip(cloned)
	})

	mitmSrv, clientTr := startMITMH2TestServer(t, h)
	client := &http.Client{Transport: clientTr}

	pr, pw := io.Pipe()
	req, err := http.NewRequest("POST", mitmSrv.URL+"/google.gca.aicode.v1alpha.JetskiRemoteAgentProxyService/StreamVoice", pr)
	if err != nil {
		t.Fatalf("new request failed: %v", err)
	}
	req.Host = "aicode.googleapis.com"
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("Te", "trailers")
	req.Header.Set("Authorization", "Bearer ya29.voice-test")
	req.Header.Set("User-Agent", "antigravity/hub/2.38.0 (aidev_client; os_type=windows; arch=amd64; cl=1035709027) grpc-go/1.87.0-dev")

	type respResult struct {
		resp *http.Response
		err  error
	}
	respCh := make(chan respResult, 1)
	go func() {
		resp, errDo := client.Do(req)
		respCh <- respResult{resp: resp, err: errDo}
	}()

	// 1. 仅写入初始化帧，故意保持 pw 打开不关闭（无 EOF）
	if _, err := pw.Write([]byte("cli-init-frame")); err != nil {
		t.Fatalf("write init frame failed: %v", err)
	}

	var resp *http.Response
	select {
	case res := <-respCh:
		if res.err != nil {
			t.Fatalf("client.Do failed: %v", res.err)
		}
		resp = res.resp
	case <-time.After(2 * time.Second):
		t.Fatal("deadlock: proxy blocked waiting for client EOF before forwarding StreamVoice")
	}
	defer resp.Body.Close()

	// 2. 在请求流仍然保持开启的条件下，必须立刻读到服务端下发的 listening 帧
	firstRespCh := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 128)
		n, _ := resp.Body.Read(buf)
		firstRespCh <- buf[:n]
	}()

	select {
	case got := <-firstRespCh:
		if string(got) != "srv-listening-frame" {
			t.Fatalf("expected first streamed frame %q, got %q", "srv-listening-frame", string(got))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("deadlock: proxy buffered upstream StreamVoice response instead of flushing immediately")
	}

	select {
	case f1 := <-upstreamSawFrame1:
		if string(f1) != "cli-init-frame" {
			t.Fatalf("unexpected frame1 at upstream: %q", string(f1))
		}
	case <-time.After(time.Second):
		t.Fatal("upstream did not receive frame1 in time")
	}

	// 3. 继续发送第二帧音频并关闭请求流，验证尾帧与 HTTP/2 Trailer 完整闭环
	if _, err := pw.Write([]byte("|cli-audio-frame")); err != nil {
		t.Fatalf("write audio frame failed: %v", err)
	}
	if err := pw.Close(); err != nil {
		t.Fatalf("close pipe writer failed: %v", err)
	}

	select {
	case f2 := <-upstreamSawFrame2:
		if string(f2) != "|cli-audio-frame" {
			t.Fatalf("unexpected frame2 at upstream: %q", string(f2))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not receive frame2 after client EOF")
	}

	tailBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read remaining response body failed: %v", err)
	}
	if string(tailBytes) != "|srv-final-frame" {
		t.Fatalf("expected final frame %q, got %q", "|srv-final-frame", string(tailBytes))
	}
	if got := resp.Trailer.Get("Grpc-Status"); got != "0" {
		t.Fatalf("expected Grpc-Status=0 trailer, got %q (all=%v)", got, resp.Trailer)
	}
	if got := resp.Trailer.Get("Grpc-Message"); got != "voice-ok" {
		t.Fatalf("expected Grpc-Message=voice-ok trailer, got %q", got)
	}
}

func TestGRPCStream_ClientCancelPropagatesToUpstream(t *testing.T) {
	dataDir := t.TempDir()
	h, _ := newGRPCTestHandler(t, dataDir, false)

	upstreamStarted := make(chan struct{})
	upstreamCanceled := make(chan struct{})
	upstreamSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(upstreamStarted)
		w.Header().Set("Content-Type", "application/grpc")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
		close(upstreamCanceled)
	}))
	upstreamSrv.EnableHTTP2 = true
	upstreamSrv.StartTLS()
	defer upstreamSrv.Close()

	upstreamURL, _ := url.Parse(upstreamSrv.URL)
	upstreamTr := &http2.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	defer upstreamTr.CloseIdleConnections()

	h.client.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		cloned := req.Clone(req.Context())
		cloned.URL.Scheme = "https"
		cloned.URL.Host = upstreamURL.Host
		return upstreamTr.RoundTrip(cloned)
	})

	mitmSrv, clientTr := startMITMH2TestServer(t, h)
	client := &http.Client{Transport: clientTr}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pr, pw := io.Pipe()
	defer pw.Close()
	req, _ := http.NewRequestWithContext(ctx, "POST", mitmSrv.URL+"/google.gca.aicode.v1alpha.JetskiRemoteAgentProxyService/StreamVoice", pr)
	req.Host = "aicode.googleapis.com"
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("Authorization", "Bearer ya29.cancel-test")

	go func() {
		_, _ = pw.Write([]byte("init"))
	}()
	go func() {
		resp, err := client.Do(req)
		if err == nil && resp != nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-upstreamStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not receive StreamVoice request in time")
	}

	cancel()

	select {
	case <-upstreamCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("client cancellation did not propagate to upstream gRPC stream")
	}
}

func TestGRPCStream_LargeStreamBoundedCaptureAndHeaderSanitize(t *testing.T) {
	dataDir := t.TempDir()
	h, packetCap := newGRPCTestHandler(t, dataDir, true)

	const payloadSize = 64 * 1024
	reqPayload := bytes.Repeat([]byte("A"), payloadSize)
	respPayload := bytes.Repeat([]byte("B"), payloadSize)

	var seenHeaders http.Header
	var mu sync.Mutex

	upstreamSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenHeaders = r.Header.Clone()
		mu.Unlock()

		gotReq, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read large req failed: %v", err)
			return
		}
		if len(gotReq) != payloadSize {
			t.Errorf("expected %d req bytes, got %d", payloadSize, len(gotReq))
			return
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(respPayload)
		w.Header()[http.TrailerPrefix+"Grpc-Status"] = []string{"0"}
	}))
	upstreamSrv.EnableHTTP2 = true
	upstreamSrv.StartTLS()
	defer upstreamSrv.Close()

	upstreamURL, _ := url.Parse(upstreamSrv.URL)
	upstreamTr := &http2.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	defer upstreamTr.CloseIdleConnections()

	h.client.Transport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		cloned := req.Clone(req.Context())
		cloned.URL.Scheme = "https"
		cloned.URL.Host = upstreamURL.Host
		return upstreamTr.RoundTrip(cloned)
	})

	mitmSrv, clientTr := startMITMH2TestServer(t, h)
	client := &http.Client{Transport: clientTr}

	req, _ := http.NewRequest("POST", mitmSrv.URL+"/google.gca.aicode.v1alpha.JetskiRemoteAgentProxyService/StreamVoice", bytes.NewReader(reqPayload))
	req.Host = "aicode.googleapis.com"
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("Te", "trailers")
	req.Header.Set("Authorization", "Bearer ya29.large-stream")
	req.Header.Set("User-Agent", "antigravity/hub/2.38.0 (aidev_client; os_type=windows; arch=amd64; cl=1035709027) grpc-go/1.87.0-dev")
	req.Header.Set("X-Relay-User-Id", "leak-user")
	req.Header.Set("Sec-Fetch-Site", "cross-site")

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("large gRPC request failed: %v", err)
	}
	defer resp.Body.Close()
	gotResp, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read large resp failed: %v", err)
	}
	if len(gotResp) != payloadSize {
		t.Fatalf("expected %d response bytes, got %d", payloadSize, len(gotResp))
	}
	if got := resp.Trailer.Get("Grpc-Status"); got != "0" {
		t.Fatalf("expected Grpc-Status=0, got %q", got)
	}

	mu.Lock()
	hClone := seenHeaders
	mu.Unlock()
	if hClone.Get("X-Relay-User-Id") != "" {
		t.Fatalf("expected X-Relay-User-Id stripped, got %q", hClone.Get("X-Relay-User-Id"))
	}
	if hClone.Get("Sec-Fetch-Site") != "" {
		t.Fatalf("expected Sec-Fetch-Site stripped, got %q", hClone.Get("Sec-Fetch-Site"))
	}
	if hClone.Get("Te") != "trailers" {
		t.Fatalf("expected Te=trailers preserved, got %q", hClone.Get("Te"))
	}

	packets := packetCap.GetPackets()
	if len(packets) != 1 {
		t.Fatalf("expected 1 captured packet, got %d", len(packets))
	}
	if s, ok := packets[0].ReqBody.(string); !ok || len(s) > maxGRPCStreamCaptureBytes {
		t.Fatalf("expected bounded req capture <= %d bytes, got %T len=%d", maxGRPCStreamCaptureBytes, packets[0].ReqBody, len(s))
	}
	if s, ok := packets[0].ResBody.(string); !ok || len(s) > maxGRPCStreamCaptureBytes {
		t.Fatalf("expected bounded res capture <= %d bytes, got %T len=%d", maxGRPCStreamCaptureBytes, packets[0].ResBody, len(s))
	}
}

func TestGRPCStream_RemoteRelayH2TransportSelection(t *testing.T) {
	dataDir := t.TempDir()
	h, _ := newGRPCTestHandler(t, dataDir, false)
	h.getRemoteRelay = func() RemoteRelayInterface {
		return &mockStreamRemoteRelay{connected: true}
	}

	rt := h.grpcStreamRoundTripper(http.Header{"Authorization": []string{"Bearer ya29.remote"}}, true)
	tr, ok := rt.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("expected *http.Transport for remote H2 relay, got %T", rt)
	}
	if !tr.ForceAttemptHTTP2 {
		t.Fatalf("expected ForceAttemptHTTP2=true on remote H2 transport")
	}

	h.ResetRemoteClient()
	h.remoteClientMu.Lock()
	afterReset := h.remoteH2Transport
	h.remoteClientMu.Unlock()
	if afterReset != nil {
		t.Fatalf("expected remoteH2Transport cleared on ResetRemoteClient")
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
