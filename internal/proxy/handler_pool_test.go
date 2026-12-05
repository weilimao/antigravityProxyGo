package proxy

import (
	"bytes"
	"strings"
	"testing"
)

func TestReadLimitedBodyWithPool(t *testing.T) {
	small := strings.Repeat("a", 1024)
	gotSmall, err := readLimitedBodyWithPool(strings.NewReader(small), 4096)
	if err != nil {
		t.Fatalf("unexpected error reading small body: %v", err)
	}
	if string(gotSmall) != small {
		t.Fatalf("small body mismatch: len=%d want=%d", len(gotSmall), len(small))
	}

	// 超出 pooledBodyMaxCap (256KB) 的大请求与限流截断验证
	large := bytes.Repeat([]byte("b"), 300*1024)
	gotLarge, err := readLimitedBodyWithPool(bytes.NewReader(large), 280*1024)
	if err != nil {
		t.Fatalf("unexpected error reading large body: %v", err)
	}
	if len(gotLarge) != 280*1024 {
		t.Fatalf("expected limited length %d, got %d", 280*1024, len(gotLarge))
	}
	// 验证切片拷贝相互独立，后续复用 pool 不会覆盖前一次返回结果
	gotSmall[0] = 'z'
	gotSecond, err := readLimitedBodyWithPool(strings.NewReader("hello"), 1024)
	if err != nil || string(gotSecond) != "hello" {
		t.Fatalf("expected independent pooled slice, got %q err=%v", string(gotSecond), err)
	}
}
