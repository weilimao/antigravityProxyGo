package db

import (
	"fmt"
	"math"
	"strings"
	"time"
)

const maxSessionStatsQueryIDs = 200

// SessionStatsSummary 聚合单个会话在 request_logs 中的累计消耗明细。
// InTokens 含缓存命中部分（与全站 stats.GlobalStats 口径一致），TotalTokens = InTokens + OutTokens。
type SessionStatsSummary struct {
	SessionID      string  `json:"sessionId"`
	RequestCount   int     `json:"requestCount"`
	SuccessCount   int     `json:"successCount"`
	ErrorCount     int     `json:"errorCount"`
	HitCount       int     `json:"hitCount"`
	CompactCount   int     `json:"compactCount"`
	InTokens       int     `json:"inTokens"`
	OutTokens      int     `json:"outTokens"`
	TotalTokens    int     `json:"totalTokens"`
	CachedTokens   int     `json:"cachedTokens"`
	TotalCost      float64 `json:"totalCost"`
	InputCost      float64 `json:"inputCost"`
	OutputCost     float64 `json:"outputCost"`
	CachedCost     float64 `json:"cachedCost"`
	FirstTimestamp string  `json:"firstTimestamp"`
	LastTimestamp  string  `json:"lastTimestamp"`
}

func roundCost6(v float64) float64 {
	return math.Round(v*1000000.0) / 1000000.0
}

func formatSessionTimestamp(raw string) string {
	if raw == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.Local().Format("01/02 15:04:05")
	}
	return raw
}

func sanitizeSessionIDs(sessionIDs []string) []string {
	if len(sessionIDs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(sessionIDs))
	cleaned := make([]string, 0, len(sessionIDs))
	for _, raw := range sessionIDs {
		sid := strings.TrimSpace(raw)
		if sid == "" || sid == "-" {
			continue
		}
		if _, exists := seen[sid]; exists {
			continue
		}
		seen[sid] = struct{}{}
		cleaned = append(cleaned, sid)
		if len(cleaned) >= maxSessionStatsQueryIDs {
			break
		}
	}
	return cleaned
}

// QuerySessionStats 按 session_id 批量聚合 request_logs 中的请求次数、Token、缓存命中与成本。
//   - remoteMode=false（本地模式）：覆盖 mode IN ('local', 'remote_relay')，按 req_id 去重（优先 local），
//     防止本地代理与中继钩子双写同一请求造成金额与 Token 翻倍。
//   - remoteMode=true（远端模式）：严格过滤 mode='remote' AND user_id=?，按 req_id/server_log_id 去重，
//     防止混入本地历史或其他租户数据。
func QuerySessionStats(sessionIDs []string, remoteMode bool, remoteUserID string) map[string]*SessionStatsSummary {
	out := make(map[string]*SessionStatsSummary)
	if GlobalDB == nil {
		return out
	}

	cleaned := sanitizeSessionIDs(sessionIDs)
	if len(cleaned) == 0 {
		return out
	}

	placeholders := make([]string, len(cleaned))
	args := make([]interface{}, 0, len(cleaned)+1)
	for i, sid := range cleaned {
		placeholders[i] = "?"
		args = append(args, sid)
	}
	inClause := strings.Join(placeholders, ",")

	var query string
	if remoteMode {
		args = append(args, remoteUserID)
		query = fmt.Sprintf(`
			WITH scoped AS (
				SELECT
					session_id,
					timestamp,
					status_code,
					in_tokens,
					out_tokens,
					cached_tokens,
					cost,
					input_cost,
					output_cost,
					cached_cost,
					cache_status,
					is_compact,
					ROW_NUMBER() OVER (
						PARTITION BY CASE
							WHEN req_id <> '' THEN req_id
							WHEN server_log_id > 0 THEN 'srv:' || CAST(server_log_id AS TEXT)
							ELSE 'id:' || CAST(id AS TEXT)
						END
						ORDER BY id ASC
					) AS rn
				FROM request_logs
				WHERE session_id IN (%s)
				  AND mode = 'remote'
				  AND user_id = ?
			)
			SELECT
				session_id,
				COUNT(*),
				COALESCE(SUM(CASE WHEN status_code < 400 THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN status_code >= 400 THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN cache_status = 'HIT' OR cached_tokens > 0 THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN is_compact != 0 THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(in_tokens), 0),
				COALESCE(SUM(out_tokens), 0),
				COALESCE(SUM(cached_tokens), 0),
				COALESCE(SUM(cost), 0),
				COALESCE(SUM(input_cost), 0),
				COALESCE(SUM(output_cost), 0),
				COALESCE(SUM(cached_cost), 0),
				COALESCE(MIN(timestamp), ''),
				COALESCE(MAX(timestamp), '')
			FROM scoped
			WHERE rn = 1
			GROUP BY session_id
		`, inClause)
	} else {
		query = fmt.Sprintf(`
			WITH scoped AS (
				SELECT
					session_id,
					timestamp,
					status_code,
					in_tokens,
					out_tokens,
					cached_tokens,
					cost,
					input_cost,
					output_cost,
					cached_cost,
					cache_status,
					is_compact,
					ROW_NUMBER() OVER (
						PARTITION BY CASE
							WHEN req_id <> '' THEN req_id
							ELSE 'id:' || CAST(id AS TEXT)
						END
						ORDER BY CASE WHEN mode = 'local' THEN 0 ELSE 1 END, id ASC
					) AS rn
				FROM request_logs
				WHERE session_id IN (%s)
				  AND mode IN ('local', 'remote_relay')
			)
			SELECT
				session_id,
				COUNT(*),
				COALESCE(SUM(CASE WHEN status_code < 400 THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN status_code >= 400 THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN cache_status = 'HIT' OR cached_tokens > 0 THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN is_compact != 0 THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(in_tokens), 0),
				COALESCE(SUM(out_tokens), 0),
				COALESCE(SUM(cached_tokens), 0),
				COALESCE(SUM(cost), 0),
				COALESCE(SUM(input_cost), 0),
				COALESCE(SUM(output_cost), 0),
				COALESCE(SUM(cached_cost), 0),
				COALESCE(MIN(timestamp), ''),
				COALESCE(MAX(timestamp), '')
			FROM scoped
			WHERE rn = 1
			GROUP BY session_id
		`, inClause)
	}

	rows, err := GlobalDB.Query(query, args...)
	if err != nil {
		return out
	}
	defer rows.Close()

	for rows.Next() {
		var s SessionStatsSummary
		var firstTS, lastTS string
		if err := rows.Scan(
			&s.SessionID,
			&s.RequestCount,
			&s.SuccessCount,
			&s.ErrorCount,
			&s.HitCount,
			&s.CompactCount,
			&s.InTokens,
			&s.OutTokens,
			&s.CachedTokens,
			&s.TotalCost,
			&s.InputCost,
			&s.OutputCost,
			&s.CachedCost,
			&firstTS,
			&lastTS,
		); err != nil {
			continue
		}
		s.TotalTokens = s.InTokens + s.OutTokens
		s.TotalCost = roundCost6(s.TotalCost)
		s.InputCost = roundCost6(s.InputCost)
		s.OutputCost = roundCost6(s.OutputCost)
		s.CachedCost = roundCost6(s.CachedCost)
		s.FirstTimestamp = formatSessionTimestamp(firstTS)
		s.LastTimestamp = formatSessionTimestamp(lastTS)
		out[s.SessionID] = &s
	}

	return out
}
