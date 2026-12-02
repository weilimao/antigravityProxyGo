package session

import (
	"fmt"
	"testing"
	"time"
)

func TestActivityTracker_RecordGetTouchAndFilter(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

	tracker := NewActivityTracker()
	tracker.SetNowFunc(func() time.Time { return now })
	tracker.Init(dir)

	// 无子会话后缀的伴生裸键应被严格忽略
	tracker.Record("acc:ag", 99999, "gemini-2.5-flash")
	if _, ok := tracker.Get("acc:ag"); ok {
		t.Fatalf("expected companion bare key acc:ag to be ignored")
	}

	// 主会话正常记录
	sk := "acc:ag:176976a4"
	tracker.Record(sk, 55000, "gemini-3-pro")

	got, ok := tracker.Get(sk)
	if !ok {
		t.Fatalf("expected activity entry for %s", sk)
	}
	if got.LastInTokens != 55000 || got.LastModel != "gemini-3-pro" {
		t.Fatalf("unexpected activity: %+v", got)
	}

	// inTokens==0 时不应覆盖之前已知的有效 LastInTokens
	now = now.Add(2 * time.Minute)
	tracker.Record(sk, 0, "")
	got2, ok := tracker.Get(sk)
	if !ok || got2.LastInTokens != 55000 {
		t.Fatalf("expected LastInTokens preserved as 55000, got %+v", got2)
	}
	if got2.LastActiveMS != now.UnixNano()/int64(time.Millisecond) {
		t.Fatalf("expected LastActiveMS updated on Record")
	}

	// Touch 刷新时间戳
	now = now.Add(3 * time.Minute)
	tracker.Touch(sk)
	got3, ok := tracker.Get(sk)
	if !ok || got3.LastActiveMS != now.UnixNano()/int64(time.Millisecond) {
		t.Fatalf("expected LastActiveMS updated on Touch, got %+v", got3)
	}

	// 持久化并从磁盘恢复
	tracker.SaveToDisk()
	tracker2 := NewActivityTracker()
	tracker2.SetNowFunc(func() time.Time { return now })
	tracker2.Init(dir)
	got4, ok := tracker2.Get(sk)
	if !ok || got4.LastInTokens != 55000 {
		t.Fatalf("expected reloaded activity with 55000 tokens, got %+v (ok=%v)", got4, ok)
	}

	// 超过 24 小时 TTL 后应自动失效
	now = now.Add(25 * time.Hour)
	if _, ok := tracker2.Get(sk); ok {
		t.Fatalf("expected activity entry to expire after 24h TTL")
	}
}

func TestActivityTracker_CapacityEviction(t *testing.T) {
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	tracker := NewActivityTracker()
	tracker.SetNowFunc(func() time.Time { return now })

	for i := 0; i < activityMaxEntries+50; i++ {
		now = now.Add(time.Second)
		tracker.Record(fmt.Sprintf("acc:ag:sess%04d", i), 1000+i, "gemini-3-pro")
	}

	// 最老的 50 条应被淘汰
	if _, ok := tracker.Get("acc:ag:sess0000"); ok {
		t.Fatalf("expected oldest session to be evicted")
	}
	// 最新的记录应仍在
	if _, ok := tracker.Get(fmt.Sprintf("acc:ag:sess%04d", activityMaxEntries+49)); !ok {
		t.Fatalf("expected newest session to remain")
	}
}

func TestIsCompanionRequestPayload(t *testing.T) {
	if !IsCompanionRequestPayload([]byte(`{"requestType":"checkpoint","requestId":"checkpoint/abc"}`)) {
		t.Errorf("expected checkpoint requestType to be companion")
	}
	if !IsCompanionRequestPayload([]byte(`{"requestType":"agent_monitoring"}`)) {
		t.Errorf("expected agent_monitoring to be companion")
	}
	if !IsCompanionRequestPayload([]byte(`{"requestId":"tab_jump/12345"}`)) {
		t.Errorf("expected tab_jump requestId prefix to be companion")
	}
	if IsCompanionRequestPayload([]byte(`{"requestType":"agent","requestId":"agent/c001/1700/t001/1","request":{"labels":{"cascade_id":"c001"}}}`)) {
		t.Errorf("expected main agent request NOT to be companion")
	}
}
