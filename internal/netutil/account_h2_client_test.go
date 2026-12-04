package netutil

import (
	"testing"
	"time"
)

func TestAccountH2ClientIsolationAndReset(t *testing.T) {
	t.Cleanup(func() {
		ResetAllAccountTransports()
	})

	cA1 := GetAccountH2Client("acc-h2-alpha", 15*time.Second)
	cA2 := GetAccountH2Client("acc-h2-alpha", 15*time.Second)
	cB := GetAccountH2Client("acc-h2-beta", 15*time.Second)

	if cA1.Transport != cA2.Transport {
		t.Fatalf("expected same account key to reuse H2 transport")
	}
	if cA1.Transport == cB.Transport {
		t.Fatalf("expected different accounts to get isolated H2 transports")
	}

	trA := GetAccountH2Transport("acc-h2-alpha")
	if !trA.ForceAttemptHTTP2 {
		t.Fatalf("expected H2 transport ForceAttemptHTTP2=true")
	}
	if trA.TLSClientConfig == nil || trA.TLSClientConfig.ClientSessionCache != nil {
		t.Fatalf("expected ClientSessionCache=nil to prevent cross-account session resumption")
	}
	if len(trA.TLSClientConfig.NextProtos) == 0 || trA.TLSClientConfig.NextProtos[0] != "h2" {
		t.Fatalf("expected H2 ALPN NextProtos to prefer h2, got %v", trA.TLSClientConfig.NextProtos)
	}

	// 验证与 HTTP/1.1 Transport 完全解耦隔离
	http1Tr := GetAccountTransport("acc-h2-alpha")
	if http1Tr == trA || http1Tr.ForceAttemptHTTP2 {
		t.Fatalf("expected HTTP/1.1 transport to stay isolated and keep ForceAttemptHTTP2=false")
	}

	ResetAllAccountTransports()
	trA2 := GetAccountH2Transport("acc-h2-alpha")
	if trA2 == trA {
		t.Fatalf("expected ResetAllAccountTransports to rebuild H2 transports")
	}
}
