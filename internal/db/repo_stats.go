package db

import (
	"database/sql"
	"fmt"
	"time"
)

var LastInsertError string

// RequestLog represents a single request entry in DB
type RequestLog struct {
	ID           int64   `json:"id"` // SQLite rowid/autoincrement
	ServerLogID  int64   `json:"server_log_id"`
	ReqID        string  `json:"req_id"`
	Timestamp    string  `json:"timestamp"` // ISO8601 string
	Mode         string  `json:"mode"`
	UserID       string  `json:"user_id"`
	ModelName    string  `json:"model_name"`
	InTokens     int     `json:"in_tokens"`
	OutTokens    int     `json:"out_tokens"`
	CachedTokens int     `json:"cached_tokens"`
	Cost         float64 `json:"cost"`
	InputCost    float64 `json:"input_cost"`
	OutputCost   float64 `json:"output_cost"`
	CachedCost   float64 `json:"cached_cost"`
	DurationMs   int64   `json:"duration_ms"`
	FirstByteMs  int64   `json:"first_byte_ms"`
	StatusCode   int     `json:"status_code"`
	Method       string  `json:"method"`
	Host         string  `json:"host"`
	Path         string  `json:"path"`
	SessionID    string  `json:"session_id"`
	// Family 标记请求所属协议族(gemini/claude 直连默认 "", NVIDIA 号池链路记 "nvidia")。
	// 供远程聚合查询按族过滤, 与 stats.RequestLog.Family / RequestLogLite.Family 同义。
	Family string `json:"family"`
	// HitModel 记录上游返回的真实命中模型版本(如 modelVersion: "gemini-3.8-flash-n")。
	HitModel string `json:"hit_model"`
	// ReasoningEffort 记录命中上游的思考等级(映射折叠后真正发给上游的值, 非客户端原始意图档)。
	// 供前端请求日志「模型」列追加 (档) 后缀展示。空串 = 未开思考 / 全局关 / 无该概念。
	// 与 stats.RequestLog.ReasoningEffort / RequestLogLite.ReasoningEffort 同义。
	ReasoningEffort string `json:"reasoning_effort"`
	// RequestBody/RequestHeaders: 本地模式请求报文(Truncate 后的 JSON 文本, 空串=未存)。
	// 仅最新 N 条保留(PruneLocalRequestBodies 周期置空老行), 供「查看详情」跨重启可读。
	RequestBody    string `json:"request_body"`
	RequestHeaders string `json:"request_headers"`
	// CacheStatus 缓存命中标记(HIT/MISS/NONE), 与 stats.RequestLog.CacheStatus 同义。
	CacheStatus string `json:"cache_status"`
	// IsCompact 标记本次请求是否为代理侧上下文自动压缩摘要请求。
	IsCompact bool `json:"is_compact"`
}

// InsertRequestLog inserts a new request log into the database
func InsertRequestLog(log *RequestLog) error {
	if GlobalDB == nil {
		return fmt.Errorf("database not initialized")
	}

	isCompactInt := 0
	if log.IsCompact {
		isCompactInt = 1
	}

	query := `
		INSERT INTO request_logs (
			server_log_id, req_id, timestamp, mode, user_id, model_name,
			in_tokens, out_tokens, cached_tokens, cost, input_cost, output_cost, cached_cost, duration_ms, first_byte_ms, status_code,
			method, host, path, session_id, family, hit_model, reasoning_effort,
			request_body, request_headers, cache_status, is_compact
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`

	res, err := GlobalDB.Exec(query,
		log.ServerLogID, log.ReqID, log.Timestamp, log.Mode, log.UserID, log.ModelName,
		log.InTokens, log.OutTokens, log.CachedTokens, log.Cost, log.InputCost, log.OutputCost, log.CachedCost, log.DurationMs, log.FirstByteMs, log.StatusCode,
		log.Method, log.Host, log.Path, log.SessionID, log.Family, log.HitModel, log.ReasoningEffort,
		log.RequestBody, log.RequestHeaders, log.CacheStatus, isCompactInt,
	)
	if err != nil {
		LastInsertError = err.Error()
		return err
	}
	LastInsertError = ""
	id, _ := res.LastInsertId()
	log.ID = id
	// 性能优化：移出同步 PruneGlobalRequestLogs(150)。
	// 避免在每次请求落库的热点路径上同步发起全表子查询 DELETE，消除高并发下 SQLite 库级排他写锁竞争。
	// 全局旧日志清理完全交给后台定时维护协程 (bootstrap.go 中 10 分钟定时 ticker) 异步执行。
	return nil
}

// GetMaxServerLogID retrieves the maximum server_log_id for a given user and mode
func GetMaxServerLogID(userID, mode string) int64 {
	if GlobalDB == nil {
		return 0
	}
	row := GlobalDB.QueryRow(`SELECT max(server_log_id) FROM request_logs WHERE user_id = ? AND mode = ?`, userID, mode)
	var maxID sql.NullInt64
	if err := row.Scan(&maxID); err == nil && maxID.Valid {
		return maxID.Int64
	}
	return 0
}

// GetRequestLogsSince retrieves logs for a user/mode that were created after lastID
func GetRequestLogsSince(userID, mode string, lastID int64, limit int) ([]*RequestLog, error) {
	if GlobalDB == nil {
		return nil, fmt.Errorf("database not initialized")
	}

	query := `
		SELECT
			id, server_log_id, req_id, timestamp, mode, user_id, model_name,
			in_tokens, out_tokens, cached_tokens, cost, input_cost, output_cost, cached_cost, duration_ms, first_byte_ms, status_code,
			method, host, path, session_id, family, hit_model, reasoning_effort
		FROM request_logs
		WHERE user_id = ? AND mode = ? AND id > ?
		ORDER BY id ASC
		LIMIT ?
	`

	rows, err := GlobalDB.Query(query, userID, mode, lastID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []*RequestLog
	for rows.Next() {
		var l RequestLog
		if err := rows.Scan(
			&l.ID, &l.ServerLogID, &l.ReqID, &l.Timestamp, &l.Mode, &l.UserID, &l.ModelName,
			&l.InTokens, &l.OutTokens, &l.CachedTokens, &l.Cost, &l.InputCost, &l.OutputCost, &l.CachedCost, &l.DurationMs, &l.FirstByteMs, &l.StatusCode,
			&l.Method, &l.Host, &l.Path, &l.SessionID, &l.Family, &l.HitModel, &l.ReasoningEffort,
		); err != nil {
			return nil, err
		}
		logs = append(logs, &l)
	}

	return logs, nil
}

// GetTokensForUserModelFamilySince calculates total tokens for a specific model family since a given timestamp
func GetTokensForUserModelFamilySince(userID string, modelKeyword string, sinceIso string) (int64, error) {
	if GlobalDB == nil {
		return 0, fmt.Errorf("database not initialized")
	}

	query := `
		SELECT SUM(in_tokens + out_tokens) 
		FROM request_logs 
		WHERE user_id = ? 
		AND model_name LIKE ? 
		AND timestamp >= ?
	`
	likePattern := "%" + modelKeyword + "%"
	row := GlobalDB.QueryRow(query, userID, likePattern, sinceIso)

	var total sql.NullInt64
	if err := row.Scan(&total); err != nil {
		return 0, err
	}

	if !total.Valid {
		return 0, nil
	}
	return total.Int64, nil
}

// GetOldestRequestTimestampSince retrieves the timestamp of the oldest request for a specific model family since a given timestamp
func GetOldestRequestTimestampSince(userID string, modelKeyword string, sinceIso string) (string, error) {
	if GlobalDB == nil {
		return "", fmt.Errorf("database not initialized")
	}

	query := `
		SELECT MIN(timestamp) 
		FROM request_logs 
		WHERE user_id = ? 
		AND model_name LIKE ? 
		AND timestamp >= ?
	`
	likePattern := "%" + modelKeyword + "%"
	row := GlobalDB.QueryRow(query, userID, likePattern, sinceIso)

	var firstTimestamp sql.NullString
	if err := row.Scan(&firstTimestamp); err != nil {
		return "", err
	}

	if !firstTimestamp.Valid {
		return "", nil
	}
	return firstTimestamp.String, nil
}

// GetMaxLogID retrieves the maximum local id for a given user and mode
func GetMaxLogID(userID, mode string) int64 {
	if GlobalDB == nil {
		return 0
	}
	row := GlobalDB.QueryRow(`SELECT max(id) FROM request_logs WHERE user_id = ? AND mode = ?`, userID, mode)
	var maxID sql.NullInt64
	if err := row.Scan(&maxID); err == nil && maxID.Valid {
		return maxID.Int64
	}
	return 0
}

// HasServerLogID checks if a log with the given server_log_id already exists locally for this user and mode
func HasServerLogID(userID string, serverLogID int64, mode string) bool {
	if GlobalDB == nil {
		return false
	}
	row := GlobalDB.QueryRow(`SELECT 1 FROM request_logs WHERE user_id = ? AND server_log_id = ? AND mode = ? LIMIT 1`, userID, serverLogID, mode)
	var val int
	if err := row.Scan(&val); err == nil {
		return true
	}
	return false
}

// QueryRecentLocalRequests 读取最新 limit 条 mode='local' 请求日志(含 request_body/request_headers/cache_status),
// 按 id DESC 返回(最新在前)。供 stats.Tracker 启动时从 DB 回填内存环:请求列表与详情弹窗跨重启可用,
// 替代旧实现中 stats.json 携带 150 条完整报文的 12MB 级持久化。DB 未初始化或查询失败返回 nil。
func QueryRecentLocalRequests(limit int) []*RequestLog {
	if GlobalDB == nil || limit <= 0 {
		return nil
	}
	query := `
		SELECT
			id, server_log_id, req_id, timestamp, mode, user_id, model_name,
			in_tokens, out_tokens, cached_tokens, cost, input_cost, output_cost, cached_cost, duration_ms, first_byte_ms, status_code,
			method, host, path, session_id, family, hit_model, reasoning_effort,
			request_body, request_headers, cache_status, is_compact
		FROM request_logs
		WHERE mode = 'local'
		ORDER BY id DESC
		LIMIT ?
	`
	rows, err := GlobalDB.Query(query, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()

	var logs []*RequestLog
	for rows.Next() {
		var l RequestLog
		var isCompactInt int
		if err := rows.Scan(
			&l.ID, &l.ServerLogID, &l.ReqID, &l.Timestamp, &l.Mode, &l.UserID, &l.ModelName,
			&l.InTokens, &l.OutTokens, &l.CachedTokens, &l.Cost, &l.InputCost, &l.OutputCost, &l.CachedCost, &l.DurationMs, &l.FirstByteMs, &l.StatusCode,
			&l.Method, &l.Host, &l.Path, &l.SessionID, &l.Family, &l.HitModel, &l.ReasoningEffort,
			&l.RequestBody, &l.RequestHeaders, &l.CacheStatus, &isCompactInt,
		); err != nil {
			return nil
		}
		l.IsCompact = isCompactInt != 0
		logs = append(logs, &l)
	}
	return logs
}

// PruneLocalRequestBodies 将 mode='local' 老行的 request_body/request_headers 置空,
// 仅保留最新 keep 条的报文(与内存环 MaxRequestLogs 口径一致), 防 request_logs 随报文累积无限膨胀。
// 标量字段一律保留(user_hourly_trends 重建与远端聚合依赖全量标量历史)。幂等、可随时重跑。
func PruneLocalRequestBodies(keep int) error {
	if GlobalDB == nil || keep < 0 {
		return nil
	}
	_, err := GlobalDB.Exec(`
		UPDATE request_logs
		SET request_body = '', request_headers = ''
		WHERE mode = 'local'
		  AND (request_body <> '' OR request_headers <> '')
		  AND id <= (SELECT IFNULL(MAX(id), 0) FROM request_logs WHERE mode = 'local') - ?
	`, keep)
	return err
}

// UpsertLocalRequestLog 按 req_id 幂等落一条本地模式日志:已存在则仅回填报文与缓存标记
// (旧双写时代 DB 里可能已有同 req_id 的标量行,如 stats.json 存量迁移),不存在则整行插入。
// 传入 log.Mode 为空时兜底 "local"。返回 affected 语义: true=整行插入, false=仅更新报文。
func UpsertLocalRequestLog(log *RequestLog) (bool, error) {
	if GlobalDB == nil {
		return false, fmt.Errorf("database not initialized")
	}
	if log.Mode == "" {
		log.Mode = "local"
	}
	isCompactInt := 0
	if log.IsCompact {
		isCompactInt = 1
	}
	res, err := GlobalDB.Exec(`
		UPDATE request_logs
		SET request_body = ?, request_headers = ?, cache_status = ?, is_compact = ?
		WHERE req_id = ? AND mode = 'local'
	`, log.RequestBody, log.RequestHeaders, log.CacheStatus, isCompactInt, log.ReqID)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected > 0 {
		return false, nil
	}
	if err := InsertRequestLog(log); err != nil {
		return false, err
	}
	return true, nil
}

// GetQuotaWindowStart retrieves the window_start time for a quota type.
func GetQuotaWindowStart(userID string, quotaType string) (string, error) {
	if GlobalDB == nil {
		return "", fmt.Errorf("database not initialized")
	}
	var windowStart string
	err := GlobalDB.QueryRow(`SELECT window_start FROM quota_windows WHERE user_id = ? AND quota_type = ?`, userID, quotaType).Scan(&windowStart)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", err
	}
	return windowStart, nil
}

// SetQuotaWindowStart sets the window_start time for a quota type.
func SetQuotaWindowStart(userID string, quotaType string, windowStart string) error {
	if GlobalDB == nil {
		return fmt.Errorf("database not initialized")
	}
	_, err := GlobalDB.Exec(`
		REPLACE INTO quota_windows (user_id, quota_type, window_start) 
		VALUES (?, ?, ?)
	`, userID, quotaType, windowStart)
	return err
}

// PruneUserRequestLogs 删除指定用户超过 maxLogs 条限制的最旧请求日志 (FIFO 淘汰),
// 保证每个用户在 request_logs 中最多保留 maxLogs 条记录, 防止内存与磁盘膨胀。
func PruneUserRequestLogs(userID string, maxLogs int) error {
	if GlobalDB == nil || maxLogs <= 0 {
		return nil
	}
	if userID == "" {
		_, err := GlobalDB.Exec(`
			DELETE FROM request_logs
			WHERE (user_id IS NULL OR user_id = '')
			  AND id <= (
				SELECT id FROM request_logs
				WHERE (user_id IS NULL OR user_id = '')
				ORDER BY id DESC
				LIMIT 1 OFFSET ?
			  )
		`, maxLogs)
		return err
	}
	_, err := GlobalDB.Exec(`
		DELETE FROM request_logs
		WHERE user_id = ?
		  AND id <= (
			SELECT id FROM request_logs
			WHERE user_id = ?
			ORDER BY id DESC
			LIMIT 1 OFFSET ?
		  )
	`, userID, userID, maxLogs)
	return err
}

// PruneAllUsersRequestLogs 遍历清理数据库中所有用户超出 maxPerUser 条的旧请求日志。
func PruneAllUsersRequestLogs(maxPerUser int) error {
	if GlobalDB == nil || maxPerUser <= 0 {
		return nil
	}
	rows, err := GlobalDB.Query(`SELECT DISTINCT user_id FROM request_logs WHERE user_id IS NOT NULL AND user_id != ''`)
	if err != nil {
		return err
	}
	defer rows.Close()

	var userIDs []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err == nil && uid != "" {
			userIDs = append(userIDs, uid)
		}
	}
	_ = rows.Close()

	for _, uid := range userIDs {
		_ = PruneUserRequestLogs(uid, maxPerUser)
	}

	// 额外清理空用户
	_ = PruneUserRequestLogs("", maxPerUser)

	// 全局上限硬兜底: 无论多少用户, 数据库内最多保留 maxPerUser 条
	_ = PruneGlobalRequestLogs(maxPerUser)
	return nil
}

// PruneGlobalRequestLogs 将 request_logs 全表记录严格限制在最新的 maxLogs 条内 (全局 FIFO 淘汰),
// 保证系统全局请求日志总数不超过 maxLogs 条, 防止数据库磁盘膨胀。
func PruneGlobalRequestLogs(maxLogs int) error {
	if GlobalDB == nil || maxLogs <= 0 {
		return nil
	}
	_, err := GlobalDB.Exec(`
		DELETE FROM request_logs
		WHERE id <= (
			SELECT id FROM request_logs
			ORDER BY id DESC
			LIMIT 1 OFFSET ?
		)
	`, maxLogs)
	return err
}

// PruneExpiredRequestLogs 按保留天数分批淘汰过期 request_logs 明细及过期 ocr_cache 记录，
// 防止桌面端本地 SQLite 文件与页缓存无限膨胀（同时保留近 30 天记录以覆盖全部近 7 天查询与导出）。
func PruneExpiredRequestLogs(retentionDays int) (int64, error) {
	if GlobalDB == nil || retentionDays <= 0 {
		return 0, nil
	}
	cutoffISO := time.Now().AddDate(0, 0, -retentionDays).Format(time.RFC3339)
	const batchLimit = 5000
	var totalDeleted int64

	for {
		res, err := GlobalDB.Exec(`
			DELETE FROM request_logs
			WHERE id IN (
				SELECT id FROM request_logs
				WHERE length(timestamp) >= 19
				  AND julianday(timestamp) < julianday(?)
				LIMIT ?
			)
		`, cutoffISO, batchLimit)
		if err != nil {
			return totalDeleted, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return totalDeleted, err
		}
		totalDeleted += affected
		if affected < batchLimit {
			break
		}
	}

	// 顺带清理已过期的 OCR 缓存行
	_, _ = GlobalDB.Exec(`
		DELETE FROM ocr_cache
		WHERE expires_at != '' AND julianday(expires_at) < julianday('now')
	`)

	return totalDeleted, nil
}

// RunDatabaseMaintenance 执行桌面端低频数据库维护：
// 1. 清理超出 retentionDays 天的历史明细；
// 2. 执行 PRAGMA wal_checkpoint(TRUNCATE) 控制 WAL 日志体积；
// 3. 当大量删除行或空闲页占比过高时触发一次 VACUUM 回收磁盘与页面碎片。
func RunDatabaseMaintenance(retentionDays int) (int64, bool, error) {
	if GlobalDB == nil {
		return 0, false, nil
	}
	deleted, err := PruneExpiredRequestLogs(retentionDays)
	if err != nil {
		return deleted, false, err
	}

	_, _ = GlobalDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)

	var freelistPages, totalPages int64
	_ = GlobalDB.QueryRow(`PRAGMA freelist_count;`).Scan(&freelistPages)
	_ = GlobalDB.QueryRow(`PRAGMA page_count;`).Scan(&totalPages)

	shouldVacuum := deleted >= 5000 || freelistPages >= 4096 || (totalPages > 4096 && freelistPages > totalPages/4)
	if !shouldVacuum {
		return deleted, false, nil
	}

	if _, err := GlobalDB.Exec(`VACUUM;`); err != nil {
		return deleted, false, err
	}
	_, _ = GlobalDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	return deleted, true, nil
}

