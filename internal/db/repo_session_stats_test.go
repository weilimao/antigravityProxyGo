package db

import (
	"testing"
	"time"
)

func TestQuerySessionStats_NilAndEmpty(t *testing.T) {
	prev := GlobalDB
	GlobalDB = nil
	defer func() { GlobalDB = prev }()

	res := QuerySessionStats([]string{"acc:ag:11111111"}, false, "")
	if res == nil || len(res) != 0 {
		t.Fatalf("expected empty non-nil map when GlobalDB is nil, got %+v", res)
	}
}

func TestQuerySessionStats_AggregationAndDedup(t *testing.T) {
	dir := t.TempDir()
	if err := InitDB(dir); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	defer func() {
		CloseDB()
		GlobalDB = nil
	}()

	// 验证复合索引已创建
	var idxCount int
	if err := GlobalDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_req_logs_session_mode'`).Scan(&idxCount); err != nil {
		t.Fatalf("query index failed: %v", err)
	}
	if idxCount != 1 {
		t.Fatalf("expected idx_req_logs_session_mode to exist, got count=%d", idxCount)
	}

	t1 := time.Date(2026, 12, 26, 9, 0, 0, 0, time.Local).Format(time.RFC3339)
	t2 := time.Date(2026, 12, 26, 9, 5, 0, 0, time.Local).Format(time.RFC3339)
	t3 := time.Date(2026, 12, 26, 9, 10, 0, 0, time.Local).Format(time.RFC3339)

	logs := []*RequestLog{
		// 会话 A 第 1 条 (local, 命中缓存)
		{
			ReqID: "req-a-1", Timestamp: t1, Mode: "local", UserID: "u1", ModelName: "gemini-4-neon",
			InTokens: 100000, OutTokens: 500, CachedTokens: 90000,
			Cost: 0.055, InputCost: 0.015, OutputCost: 0.005, CachedCost: 0.035,
			StatusCode: 200, SessionID: "acc:ag:aaaaaaaa", CacheStatus: "HIT", IsCompact: false,
		},
		// 会话 A 第 1 条在 remote_relay 的重复落库（同 req_id，必须去重，保留 local）
		{
			ReqID: "req-a-1", Timestamp: t1, Mode: "remote_relay", UserID: "u1", ModelName: "gemini-4-neon",
			InTokens: 100000, OutTokens: 500, CachedTokens: 90000,
			Cost: 0.999, InputCost: 0.999, OutputCost: 0.0, CachedCost: 0.0,
			StatusCode: 200, SessionID: "acc:ag:aaaaaaaa", CacheStatus: "MISS", IsCompact: false,
		},
		// 会话 A 第 2 条 (local, 异常 500, 上下文压缩)
		{
			ReqID: "req-a-2", Timestamp: t2, Mode: "local", UserID: "u1", ModelName: "gemini-3.5-flash-lite",
			InTokens: 20000, OutTokens: 200, CachedTokens: 0,
			Cost: 0.01, InputCost: 0.008, OutputCost: 0.002, CachedCost: 0.0,
			StatusCode: 500, SessionID: "acc:ag:aaaaaaaa", CacheStatus: "MISS", IsCompact: true,
		},
		// 会话 A 第 3 条 (独立 remote_relay 记录，无 local 双写，应保留)
		{
			ReqID: "req-a-3", Timestamp: t3, Mode: "remote_relay", UserID: "u1", ModelName: "gemini-4-neon",
			InTokens: 10000, OutTokens: 300, CachedTokens: 5000,
			Cost: 0.005, InputCost: 0.002, OutputCost: 0.001, CachedCost: 0.002,
			StatusCode: 200, SessionID: "acc:ag:aaaaaaaa", CacheStatus: "HIT", IsCompact: false,
		},
		// 会话 A 远端同步记录（mode='remote'，本地查询不得计入）
		{
			ReqID: "req-a-remote", Timestamp: t3, Mode: "remote", UserID: "remote_u1", ModelName: "gemini-4-neon",
			InTokens: 8000, OutTokens: 100, CachedTokens: 4000,
			Cost: 0.123, InputCost: 0.1, OutputCost: 0.01, CachedCost: 0.013,
			StatusCode: 200, SessionID: "acc:ag:aaaaaaaa", CacheStatus: "HIT",
		},
		// 其他用户的远端记录（远端查询必须按 user_id 隔离）
		{
			ReqID: "req-a-remote-other", Timestamp: t3, Mode: "remote", UserID: "remote_u2", ModelName: "gemini-4-neon",
			InTokens: 99999, OutTokens: 999, CachedTokens: 0,
			Cost: 9.99, InputCost: 9.99, OutputCost: 0, CachedCost: 0,
			StatusCode: 200, SessionID: "acc:ag:aaaaaaaa", CacheStatus: "MISS",
		},
		// 会话 B
		{
			ReqID: "req-b-1", Timestamp: t1, Mode: "local", UserID: "u2", ModelName: "gemini-4-helium",
			InTokens: 50000, OutTokens: 1000, CachedTokens: 45000,
			Cost: 0.025, InputCost: 0.01, OutputCost: 0.005, CachedCost: 0.01,
			StatusCode: 200, SessionID: "acc:ag:bbbbbbbb", CacheStatus: "HIT",
		},
	}

	for _, l := range logs {
		if err := InsertRequestLog(l); err != nil {
			t.Fatalf("InsertRequestLog(%s) failed: %v", l.ReqID, err)
		}
	}

	// 1. 本地模式查询（含空白、'-'、重复项清洗）
	localRes := QuerySessionStats([]string{"", "-", "acc:ag:aaaaaaaa", "acc:ag:aaaaaaaa", "acc:ag:bbbbbbbb"}, false, "")
	if len(localRes) != 2 {
		t.Fatalf("expected 2 sessions in local mode, got %d (%+v)", len(localRes), localRes)
	}

	a := localRes["acc:ag:aaaaaaaa"]
	if a == nil {
		t.Fatalf("missing session A")
	}
	if a.RequestCount != 3 || a.SuccessCount != 2 || a.ErrorCount != 1 || a.HitCount != 2 || a.CompactCount != 1 {
		t.Errorf("session A counts mismatch: %+v", a)
	}
	if a.InTokens != 130000 || a.OutTokens != 1000 || a.TotalTokens != 131000 || a.CachedTokens != 95000 {
		t.Errorf("session A tokens mismatch: %+v", a)
	}
	if a.TotalCost != 0.07 || a.InputCost != 0.025 || a.OutputCost != 0.008 || a.CachedCost != 0.037 {
		t.Errorf("session A costs mismatch: %+v", a)
	}
	if a.FirstTimestamp != "12/26 09:00:00" || a.LastTimestamp != "12/26 09:10:00" {
		t.Errorf("session A timestamps mismatch: first=%s last=%s", a.FirstTimestamp, a.LastTimestamp)
	}

	b := localRes["acc:ag:bbbbbbbb"]
	if b == nil || b.RequestCount != 1 || b.TotalTokens != 51000 || b.TotalCost != 0.025 {
		t.Errorf("session B mismatch: %+v", b)
	}

	// 2. 远端模式查询（严格按 mode='remote' AND user_id='remote_u1' 隔离）
	remoteRes := QuerySessionStats([]string{"acc:ag:aaaaaaaa", "acc:ag:bbbbbbbb"}, true, "remote_u1")
	if len(remoteRes) != 1 {
		t.Fatalf("expected only session A in remote mode for remote_u1, got %+v", remoteRes)
	}
	ra := remoteRes["acc:ag:aaaaaaaa"]
	if ra == nil || ra.RequestCount != 1 || ra.TotalTokens != 8100 || ra.CachedTokens != 4000 || ra.TotalCost != 0.123 {
		t.Errorf("remote session A mismatch: %+v", ra)
	}

	// 3. 空/无效入参边界保护
	emptyRes := QuerySessionStats([]string{"", "  ", "-"}, false, "")
	if len(emptyRes) != 0 {
		t.Fatalf("expected empty result for invalid sessionIDs, got %+v", emptyRes)
	}
}
