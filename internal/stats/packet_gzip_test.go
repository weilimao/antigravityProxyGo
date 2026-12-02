package stats

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"testing"
)

func TestSavePacket_DecompressesGzipRequestAndResponse(t *testing.T) {
	compress := func(raw []byte) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(raw); err != nil {
			t.Fatalf("gzip write: %v", err)
		}
		if err := gz.Close(); err != nil {
			t.Fatalf("gzip close: %v", err)
		}
		return buf.Bytes()
	}

	reqPlain := []byte(`{"project":"demo-proj","request":{"contents":[{"text":"hi"}]}}`)
	resPlain := []byte(`{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`)

	pc := NewPacketCapturer(nil, nil, func() bool { return true })
	pkt := pc.SavePacket(
		"POST",
		"daily-cloudcode-pa.googleapis.com",
		"/v1internal:generateContent",
		map[string][]string{"Content-Encoding": {"gzip"}},
		compress(reqPlain),
		map[string][]string{"content-encoding": {"gzip"}},
		compress(resPlain),
		200,
	)
	if pkt == nil {
		t.Fatalf("expected captured packet, got nil")
	}

	reqRaw, ok := pkt.ReqBody.(json.RawMessage)
	if !ok || !bytes.Equal(reqRaw, reqPlain) {
		t.Fatalf("expected decoded json.RawMessage reqBody %q, got %T (%v)", string(reqPlain), pkt.ReqBody, pkt.ReqBody)
	}
	resRaw, ok := pkt.ResBody.(json.RawMessage)
	if !ok || !bytes.Equal(resRaw, resPlain) {
		t.Fatalf("expected decoded json.RawMessage resBody %q, got %T (%v)", string(resPlain), pkt.ResBody, pkt.ResBody)
	}
}
