package db

import (
	"fmt"
	"testing"
	"time"
)

func TestPruneUserRequestLogs_LimitTo150(t *testing.T) {
	dir := t.TempDir()
	if err := InitDB(dir); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	defer func() {
		CloseDB()
		GlobalDB = nil
	}()

	userID := "test-user-limit-150"

	// 连续插入 160 条记录，每次 InsertRequestLog 都会自动调用 PruneUserRequestLogs
	for i := 1; i <= 160; i++ {
		log := &RequestLog{
			ReqID:      fmt.Sprintf("req-limit-%d", i),
			Timestamp:  time.Now().Add(time.Duration(i) * time.Second).Format(time.RFC3339),
			Mode:       "local",
			UserID:     userID,
			ModelName:  "gpt-4o",
			DurationMs: 100,
			StatusCode: 200,
		}
		if err := InsertRequestLog(log); err != nil {
			t.Fatalf("InsertRequestLog(%d): %v", i, err)
		}
	}

	// 显式触发用户日志修剪 (对应后台维护清理或特定用户容量控制)
	if err := PruneUserRequestLogs(userID, 150); err != nil {
		t.Fatalf("PruneUserRequestLogs failed: %v", err)
	}

	// 验证表中只保留最新的 150 条
	var count int
	err := GlobalDB.QueryRow(`SELECT COUNT(*) FROM request_logs WHERE user_id = ?`, userID).Scan(&count)
	if err != nil {
		t.Fatalf("Query count failed: %v", err)
	}
	if count != 150 {
		t.Fatalf("Expected 150 logs remaining, but got %d", count)
	}

	// 验证最旧的 10 条 (req-limit-1 ~ req-limit-10) 已经被淘汰
	for i := 1; i <= 10; i++ {
		reqID := fmt.Sprintf("req-limit-%d", i)
		var exists int
		_ = GlobalDB.QueryRow(`SELECT 1 FROM request_logs WHERE req_id = ?`, reqID).Scan(&exists)
		if exists == 1 {
			t.Errorf("Expected %s to be pruned, but it still exists", reqID)
		}
	}

	// 验证最新的 (req-limit-11 ~ req-limit-160) 都存在
	for i := 11; i <= 160; i += 20 {
		reqID := fmt.Sprintf("req-limit-%d", i)
		var exists int
		_ = GlobalDB.QueryRow(`SELECT 1 FROM request_logs WHERE req_id = ?`, reqID).Scan(&exists)
		if exists != 1 {
			t.Errorf("Expected %s to exist, but it was deleted", reqID)
		}
	}
}

func TestPruneAllUsersRequestLogs(t *testing.T) {
	dir := t.TempDir()
	if err := InitDB(dir); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	defer func() {
		CloseDB()
		GlobalDB = nil
	}()

	userA := "user-batch-a"
	userB := "user-batch-b"

	// 插入一批数据，绕过 InsertRequestLog 的自动 prune (直接 SQL insert) 模拟存量数据膨胀
	query := `
		INSERT INTO request_logs (
			server_log_id, req_id, timestamp, mode, user_id, model_name,
			in_tokens, out_tokens, cached_tokens, cost, input_cost, output_cost, cached_cost, duration_ms, first_byte_ms, status_code,
			method, host, path, session_id, family, reasoning_effort,
			request_body, request_headers, cache_status
		) VALUES (0, ?, ?, 'local', ?, 'test', 0, 0, 0, 0, 0, 0, 0, 0, 0, 200, 'POST', '', '', '', '', '', '', '', '')
	`

	for i := 1; i <= 160; i++ {
		_, err := GlobalDB.Exec(query, fmt.Sprintf("req-a-%d", i), time.Now().Format(time.RFC3339), userA)
		if err != nil {
			t.Fatalf("Direct insert A failed: %v", err)
		}
		_, err = GlobalDB.Exec(query, fmt.Sprintf("req-b-%d", i), time.Now().Format(time.RFC3339), userB)
		if err != nil {
			t.Fatalf("Direct insert B failed: %v", err)
		}
	}

	// 验证插入前各自有 160 条
	var countA, countB int
	_ = GlobalDB.QueryRow(`SELECT COUNT(*) FROM request_logs WHERE user_id = ?`, userA).Scan(&countA)
	_ = GlobalDB.QueryRow(`SELECT COUNT(*) FROM request_logs WHERE user_id = ?`, userB).Scan(&countB)
	if countA != 160 || countB != 160 {
		t.Fatalf("Pre-condition failed: countA=%d, countB=%d", countA, countB)
	}

	// 执行全局批量修剪
	if err := PruneAllUsersRequestLogs(150); err != nil {
		t.Fatalf("PruneAllUsersRequestLogs failed: %v", err)
	}

	// 验证全局硬上限兜底生效: 全表总数严格 <= 150 条
	var totalCount int
	_ = GlobalDB.QueryRow(`SELECT COUNT(*) FROM request_logs`).Scan(&totalCount)
	if totalCount != 150 {
		t.Errorf("Expected total logs to be strictly 150, got %d", totalCount)
	}
}

func TestPruneGlobalRequestLogs_Strict150Limit(t *testing.T) {
	dir := t.TempDir()
	if err := InitDB(dir); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	defer func() {
		CloseDB()
		GlobalDB = nil
	}()

	// 模拟多用户交替产生 200 条请求
	users := []string{"user-alpha", "user-beta", "user-gamma", "user-delta"}
	for i := 1; i <= 200; i++ {
		uid := users[i%len(users)]
		log := &RequestLog{
			ReqID:      fmt.Sprintf("req-multi-%d", i),
			Timestamp:  time.Now().Add(time.Duration(i) * time.Second).Format(time.RFC3339),
			Mode:       "local",
			UserID:     uid,
			ModelName:  "claude-3-5-sonnet",
			DurationMs: 120,
			StatusCode: 200,
		}
		if err := InsertRequestLog(log); err != nil {
			t.Fatalf("InsertRequestLog(%d): %v", i, err)
		}
	}

	// 显式触发全局日志修剪 (对应后台定时维护协程执行的全局 FIFO 淘汰逻辑)
	if err := PruneGlobalRequestLogs(150); err != nil {
		t.Fatalf("PruneGlobalRequestLogs failed: %v", err)
	}

	// 验证无论多少个用户，修剪后全表总记录数均严格保持在 150 条以内
	var totalCount int
	err := GlobalDB.QueryRow(`SELECT COUNT(*) FROM request_logs`).Scan(&totalCount)
	if err != nil {
		t.Fatalf("Query count failed: %v", err)
	}
	if totalCount != 150 {
		t.Fatalf("Expected total 150 logs in database, but got %d", totalCount)
	}

	// 验证最旧的 50 条 (req-multi-1 ~ req-multi-50) 已被完全剔除
	for i := 1; i <= 50; i++ {
		reqID := fmt.Sprintf("req-multi-%d", i)
		var exists int
		_ = GlobalDB.QueryRow(`SELECT 1 FROM request_logs WHERE req_id = ?`, reqID).Scan(&exists)
		if exists == 1 {
			t.Errorf("Expected oldest log %s to be pruned, but found", reqID)
		}
	}

	// 验证最新的 150 条 (req-multi-51 ~ req-multi-200) 均保留
	for i := 51; i <= 200; i += 25 {
		reqID := fmt.Sprintf("req-multi-%d", i)
		var exists int
		_ = GlobalDB.QueryRow(`SELECT 1 FROM request_logs WHERE req_id = ?`, reqID).Scan(&exists)
		if exists != 1 {
			t.Errorf("Expected recent log %s to exist, but missing", reqID)
		}
	}
}

func TestPruneExpiredRequestLogsAndMaintenance(t *testing.T) {
	dir := t.TempDir()
	if err := InitDB(dir); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() {
		CloseDB()
		GlobalDB = nil
	})

	now := time.Now()
	oldTS := now.AddDate(0, 0, -45).Format(time.RFC3339)
	recentTS := now.AddDate(0, 0, -2).Format(time.RFC3339)

	for i := 0; i < 5; i++ {
		if err := InsertRequestLog(&RequestLog{
			ReqID:     fmt.Sprintf("expired-%d", i),
			Timestamp: oldTS,
			Mode:      "local",
			UserID:    "u1",
			ModelName: "gemini-2.5-pro",
			InTokens:  100,
		}); err != nil {
			t.Fatalf("InsertRequestLog expired: %v", err)
		}
	}
	for i := 0; i < 3; i++ {
		if err := InsertRequestLog(&RequestLog{
			ReqID:     fmt.Sprintf("recent-%d", i),
			Timestamp: recentTS,
			Mode:      "local",
			UserID:    "u1",
			ModelName: "gemini-2.5-flash",
			InTokens:  200,
		}); err != nil {
			t.Fatalf("InsertRequestLog recent: %v", err)
		}
	}

	deleted, _, err := RunDatabaseMaintenance(30)
	if err != nil {
		t.Fatalf("RunDatabaseMaintenance failed: %v", err)
	}
	if deleted != 5 {
		t.Fatalf("expected 5 expired logs deleted, got %d", deleted)
	}

	var remaining int
	if err := GlobalDB.QueryRow(`SELECT COUNT(*) FROM request_logs`).Scan(&remaining); err != nil {
		t.Fatalf("count remaining: %v", err)
	}
	if remaining != 3 {
		t.Fatalf("expected 3 recent logs remaining, got %d", remaining)
	}

	// 验证近 7 天窗口统计完全保留
	stats7d := QueryModelStatsSince(now.AddDate(0, 0, -7).Format(time.RFC3339))
	if m, ok := stats7d["gemini-2.5-flash"]; !ok || m.Reqs != 3 {
		t.Fatalf("expected 3 recent gemini-2.5-flash stats in 7d window, got %+v", stats7d)
	}
}


