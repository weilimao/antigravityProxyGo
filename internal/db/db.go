package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "github.com/glebarez/go-sqlite"
)

var (
	GlobalDB *sql.DB
	dbMutex  sync.Mutex
)

// InitDB initializes the global SQLite database instance
func InitDB(dataDir string) error {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	if GlobalDB != nil {
		return nil
	}

	dbPath := filepath.Join(dataDir, "antigravity.db")

	// Create directory if not exists
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return fmt.Errorf("failed to create db directory: %w", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return fmt.Errorf("failed to open sqlite database: %w", err)
	}

	// Configure connection pool to save memory
	db.SetMaxOpenConns(6) // Limit concurrent readers in WAL mode to control memory
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(time.Hour)

	if err := db.Ping(); err != nil {
		return fmt.Errorf("failed to ping database: %w", err)
	}

	GlobalDB = db
	return runMigrations(db, dataDir)
}

// CloseDB closes the database connection
func CloseDB() {
	dbMutex.Lock()
	defer dbMutex.Unlock()
	if GlobalDB != nil {
		_ = GlobalDB.Close()
		GlobalDB = nil
	}
}

func runMigrations(db *sql.DB, dataDir string) error {
	// Enable WAL mode, busy timeout, and limit memory cache size per connection to 2MB (-2000 pages)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000; PRAGMA cache_size=-2000;`); err != nil {
		log.Printf("Warning: Failed to enable WAL mode/busy timeout/cache limit: %v\n", err)
	}

	schemas := []string{
		`CREATE TABLE IF NOT EXISTS request_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			server_log_id INTEGER NOT NULL DEFAULT 0,
			req_id TEXT NOT NULL,
			timestamp TEXT NOT NULL,
			mode TEXT NOT NULL,
			user_id TEXT,
			model_name TEXT NOT NULL,
			in_tokens INTEGER NOT NULL DEFAULT 0,
			out_tokens INTEGER NOT NULL DEFAULT 0,
			cached_tokens INTEGER NOT NULL DEFAULT 0,
			cost REAL NOT NULL DEFAULT 0.0,
			input_cost REAL NOT NULL DEFAULT 0.0,
			output_cost REAL NOT NULL DEFAULT 0.0,
			cached_cost REAL NOT NULL DEFAULT 0.0,
			duration_ms INTEGER NOT NULL DEFAULT 0,
			first_byte_ms INTEGER NOT NULL DEFAULT 0,
			status_code INTEGER NOT NULL DEFAULT 200,
			method TEXT NOT NULL DEFAULT '',
			host TEXT NOT NULL DEFAULT '',
			path TEXT NOT NULL DEFAULT '',
			session_id TEXT NOT NULL DEFAULT '',
			family TEXT NOT NULL DEFAULT '',
		-- reasoning_effort: 命中上游的思考等级(low/medium/high/max/none 等, 映射折叠后真正发给
		-- 上游的值, 非客户端原始意图档)。供前端请求日志「模型」列追加 (档) 后缀展示。
		-- 空串=客户端未开思考 / 全局关 / 上游无 reasoning_effort 概念(gemini/claude 直连)。
		reasoning_effort TEXT NOT NULL DEFAULT '',
		-- hit_model: 上游真正返回命中的模型版本(如 modelVersion: "gemini-3.8-flash-n")。
		hit_model TEXT NOT NULL DEFAULT '',
		-- request_body/request_headers: 本地模式请求报文(Truncate 截断后的 JSON 文本, 空串=未存)。
		-- 仅最新 N 条保留(由 PruneLocalRequestBodies 依 stats.MaxRequestLogs 口径周期性置空老行),
		-- 供「查看详情」弹窗跨重启可读; 标量历史行永久保留(hourly trends 重建依赖)。
		request_body TEXT NOT NULL DEFAULT '',
		request_headers TEXT NOT NULL DEFAULT '',
		-- cache_status: 缓存命中标记(HIT/MISS/NONE), 与 stats.RequestLog.CacheStatus 同义,
		-- 供 DB 回填内存环后前端「缓存」列与命中筛选还原展示。空串=旧数据未采集。
		cache_status TEXT NOT NULL DEFAULT '',
		-- is_compact: 上下文自动压缩摘要请求标记(1=上下文压缩请求, 0=常规请求)。
		is_compact INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`,
		`CREATE INDEX IF NOT EXISTS idx_req_logs_user_mode ON request_logs(user_id, mode);`,
		`CREATE INDEX IF NOT EXISTS idx_req_logs_user_timestamp ON request_logs(user_id, timestamp);`,
		`CREATE INDEX IF NOT EXISTS idx_req_logs_timestamp ON request_logs(timestamp);`,
		`CREATE INDEX IF NOT EXISTS idx_req_logs_session_mode ON request_logs(session_id, mode);`,
		`CREATE TABLE IF NOT EXISTS user_hourly_trends (
			user_id TEXT NOT NULL,
			hour_bucket TEXT NOT NULL,
			requests INTEGER NOT NULL DEFAULT 0,
			in_tokens INTEGER NOT NULL DEFAULT 0,
			out_tokens INTEGER NOT NULL DEFAULT 0,
			cached_tokens INTEGER NOT NULL DEFAULT 0,
			cost REAL NOT NULL DEFAULT 0.0,
			input_cost REAL NOT NULL DEFAULT 0.0,
			output_cost REAL NOT NULL DEFAULT 0.0,
			cached_cost REAL NOT NULL DEFAULT 0.0,
			PRIMARY KEY (user_id, hour_bucket)
		);`,
		`CREATE TABLE IF NOT EXISTS auto_trigger_tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			account_ids TEXT NOT NULL,
			model_names TEXT NOT NULL,
			account_models TEXT DEFAULT '{}',
			prompt TEXT NOT NULL,
			trigger_type TEXT NOT NULL,
			interval_seconds INTEGER DEFAULT 0,
			next_trigger_time TEXT,
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS auto_trigger_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id INTEGER NOT NULL,
			task_name TEXT NOT NULL,
			trigger_type TEXT NOT NULL,
			account_email TEXT NOT NULL,
			model_name TEXT NOT NULL,
			status TEXT NOT NULL,
			message TEXT,
			trigger_time TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_auto_trigger_history_task ON auto_trigger_history(task_id);`,
		`CREATE TABLE IF NOT EXISTS schema_meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS quota_windows (
			user_id TEXT NOT NULL,
			quota_type TEXT NOT NULL,
			window_start TEXT NOT NULL,
			PRIMARY KEY (user_id, quota_type)
		);`,
		`CREATE TABLE IF NOT EXISTS ocr_cache (
			cache_key TEXT PRIMARY KEY,
			ocr_text TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			expires_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_ocr_cache_expires ON ocr_cache(expires_at);`,
		// benchmark_results: 模型测速(首帧/耗时)最新结果, 每模型一行(PRIMARY KEY=model)。
		// ttft_ms=首字响应延迟, total_ms=端到端总耗时, prev_*=上一轮值(供前端趋势箭头),
		// status=ok/warning/error, error=失败原因(空=成功), tested_at=本轮测试时刻(RFC3339)。
		// 由 internal/benchmark 调度器经 UpsertBenchmarkResult 写入(旧 current→prev 再覆盖)。
		`CREATE TABLE IF NOT EXISTS benchmark_results (
			model TEXT PRIMARY KEY,
			ttft_ms INTEGER NOT NULL DEFAULT 0,
			total_ms INTEGER NOT NULL DEFAULT 0,
			prev_ttft_ms INTEGER NOT NULL DEFAULT 0,
			prev_total_ms INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'ok',
			status_code INTEGER NOT NULL DEFAULT 0,
			error TEXT NOT NULL DEFAULT '',
			tested_at TEXT NOT NULL DEFAULT ''
		);`,
		// hosting_tasks: 悠闲托管定时任务表，按周期或每日定时向 Antigravity 桌面端工作区派发 /goal 任务。
		`CREATE TABLE IF NOT EXISTS hosting_tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			workspace_uri TEXT NOT NULL,
			workspace_path TEXT NOT NULL,
			prompt TEXT NOT NULL,
			model_id TEXT NOT NULL DEFAULT '',
			execution_model_id TEXT NOT NULL DEFAULT '',
			enable_goal INTEGER NOT NULL DEFAULT 1,
			slash_command TEXT NOT NULL DEFAULT '',
			slash_command_type TEXT NOT NULL DEFAULT '',
			slash_command_plugin TEXT NOT NULL DEFAULT '',
			slash_commands_json TEXT NOT NULL DEFAULT '',
			schedule_type TEXT NOT NULL DEFAULT 'interval',
			interval_seconds INTEGER NOT NULL DEFAULT 3600,
			daily_time TEXT NOT NULL DEFAULT '02:00',
			next_run_time TEXT,
			last_run_time TEXT,
			last_cascade_id TEXT NOT NULL DEFAULT '',
			last_status TEXT NOT NULL DEFAULT '',
			pre_script_enabled INTEGER NOT NULL DEFAULT 0,
			pre_script TEXT NOT NULL DEFAULT '',
			pre_script_inject_result INTEGER NOT NULL DEFAULT 0,
			concurrency_policy TEXT NOT NULL DEFAULT 'self',
			ai_prompt_enabled INTEGER NOT NULL DEFAULT 0,
			ai_prompt_model TEXT NOT NULL DEFAULT '',
			ai_prompt_fallback TEXT NOT NULL DEFAULT 'fallback',
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);`,
		// hosting_run_logs: 悠闲托管任务派发与执行结果日志表。
		`CREATE TABLE IF NOT EXISTS hosting_run_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id INTEGER NOT NULL,
			task_name TEXT NOT NULL,
			workspace_path TEXT NOT NULL,
			cascade_id TEXT NOT NULL DEFAULT '',
			trigger_source TEXT NOT NULL DEFAULT 'timer',
			status TEXT NOT NULL,
			message TEXT NOT NULL DEFAULT '',
			started_at TEXT NOT NULL,
			finished_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_hosting_run_logs_task ON hosting_run_logs(task_id);`,
		`CREATE INDEX IF NOT EXISTS idx_hosting_run_logs_started ON hosting_run_logs(started_at);`,
	}

	for _, schema := range schemas {
		if _, err := db.Exec(schema); err != nil {
			return fmt.Errorf("migration failed for schema %s: %w", schema, err)
		}
	}

	// Add new columns if not exist (for existing databases)
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN server_log_id INTEGER NOT NULL DEFAULT 0;`)
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN input_cost REAL NOT NULL DEFAULT 0.0;`)
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN output_cost REAL NOT NULL DEFAULT 0.0;`)
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN cached_cost REAL NOT NULL DEFAULT 0.0;`)
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN method TEXT NOT NULL DEFAULT '';`)
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN host TEXT NOT NULL DEFAULT '';`)
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN path TEXT NOT NULL DEFAULT '';`)
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN session_id TEXT NOT NULL DEFAULT '';`)
	// family: 协议族标记(""=gemini/claude 直连, "nvidia"=NVIDIA 号池链路), 供按族聚合/过滤。
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN family TEXT NOT NULL DEFAULT '';`)
	// first_byte_ms: 首字耗时(TTFT, 毫秒), 供 NVIDIA 等链路经 stats.FirstByteRecorder 采集后
	// 落入 RequestLog.FirstByteMs → 仪表盘读出。置于 family 之后, 与 repo_stats / repo_query 的
	// SELECT/INSERT 列序一致; 幂等 ALTER 兼容既有库(列已存在时 SQLite 返回 "duplicate column" 错误,
	// 忽略即可)。旧数据默认 0, 等价于"未采集"。
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN first_byte_ms INTEGER NOT NULL DEFAULT 0;`)
	// reasoning_effort: 命中上游的思考等级(见建表注释), 供前端请求日志「模型」列追加 (档) 后缀展示。
	// 置于 first_byte_ms 之后, 与 repo_stats / repo_query 的 SELECT/INSERT 列序一致; 幂等 ALTER 兼容
	// 既有库(列已存在时 SQLite 返回 "duplicate column" 错误, 忽略即可)。旧数据默认空串 = 不渲染后缀。
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT '';`)
	// hit_model: 上游真正返回命中的模型版本(如 modelVersion: "gemini-3.8-flash-n"), 幂等 ALTER。
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN hit_model TEXT NOT NULL DEFAULT '';`)
	// request_body/request_headers: 本地模式请求报文落库(替代 stats.json 全量持久化的 12MB JSON 膨胀)。
	// 幂等 ALTER 兼容既有库(列已存在时 "duplicate column" 错误, 忽略即可)。旧数据默认空串。
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN request_body TEXT NOT NULL DEFAULT '';`)
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN request_headers TEXT NOT NULL DEFAULT '';`)
	// cache_status: 缓存命中标记(HIT/MISS/NONE), 幂等 ALTER, 旧数据默认空串(前端不渲染即视为未知)。
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN cache_status TEXT NOT NULL DEFAULT '';`)
	// is_compact: 上下文自动压缩摘要请求标记(0=常规请求, 1=上下文压缩), 幂等 ALTER 兼容存量库。
	_, _ = db.Exec(`ALTER TABLE request_logs ADD COLUMN is_compact INTEGER NOT NULL DEFAULT 0;`)
	// benchmark_results: 存量数据库平滑升级, 补充 status_code 字段
	_, _ = db.Exec(`ALTER TABLE benchmark_results ADD COLUMN status_code INTEGER NOT NULL DEFAULT 0;`)
	// auto_trigger_tasks: 存量数据库平滑升级, 补充 account_models 字段 (各账号独立模型映射)
	_, _ = db.Exec(`ALTER TABLE auto_trigger_tasks ADD COLUMN account_models TEXT DEFAULT '{}';`)
	// hosting_tasks: 存量数据库平滑升级, 补充 JS 前置检查脚本字段与并发策略字段
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN pre_script_enabled INTEGER NOT NULL DEFAULT 0;`)
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN pre_script TEXT NOT NULL DEFAULT '';`)
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN pre_script_inject_result INTEGER NOT NULL DEFAULT 0;`)
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN concurrency_policy TEXT NOT NULL DEFAULT 'self';`)
	// hosting_tasks: 存量数据库平滑升级, 补充 AI 动态生成派发指令配置字段与 Orchestrator 自定义执行器字段
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN ai_prompt_enabled INTEGER NOT NULL DEFAULT 0;`)
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN ai_prompt_model TEXT NOT NULL DEFAULT '';`)
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN ai_prompt_fallback TEXT NOT NULL DEFAULT 'fallback';`)
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN execution_model_id TEXT NOT NULL DEFAULT '';`)
	// hosting_tasks: 存量数据库平滑升级, 补充斜杠指令字段（与 enable_goal 双向兼容）
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN slash_command TEXT NOT NULL DEFAULT '';`)
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN slash_command_type TEXT NOT NULL DEFAULT '';`)
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN slash_command_plugin TEXT NOT NULL DEFAULT '';`)
	_, _ = db.Exec(`ALTER TABLE hosting_tasks ADD COLUMN slash_commands_json TEXT NOT NULL DEFAULT '';`)

	// --- Versioned Migrations ---
	migrationVersion := getMigrationVersion(db)

	if migrationVersion < 1 {
		runMigrationV1(db, dataDir)
		setMigrationVersion(db, 1)
	}

	// V2: Repair polluted user_hourly_trends data.
	// Bug: V1 migrations ran on every startup, causing an accumulation cycle:
	//   Step 1 merged u.Key → u.ID (additive) → deleted u.Key → Step 3 re-created u.Key from request_logs → next restart repeated.
	// Fix: Rebuild user_hourly_trends from the authoritative request_logs source.
	if migrationVersion < 2 {
		runMigrationV2Repair(db)
		setMigrationVersion(db, 2)
	}

	return nil
}

// getMigrationVersion reads the current migration version from schema_meta.
func getMigrationVersion(db *sql.DB) int {
	var version int
	row := db.QueryRow("SELECT CAST(value AS INTEGER) FROM schema_meta WHERE key = 'migration_version'")
	if err := row.Scan(&version); err != nil {
		return 0
	}
	return version
}

// setMigrationVersion persists the migration version to schema_meta.
func setMigrationVersion(db *sql.DB, version int) {
	_, _ = db.Exec("INSERT OR REPLACE INTO schema_meta (key, value) VALUES ('migration_version', ?)", fmt.Sprintf("%d", version))
}

// runMigrationV1 performs one-time data migrations: ID mapping, dedup, and request_logs aggregation.
func runMigrationV1(db *sql.DB, dataDir string) {
	// 1. Resolve and map client-side raw keys (e.g. "weilimao") to server-side user IDs (e.g. hash)
	relayUsersPath := filepath.Join(dataDir, "relay_users.json")
	if bytes, err := os.ReadFile(relayUsersPath); err == nil {
		var users []struct {
			ID  string `json:"id"`
			Key string `json:"key"`
		}
		if err := json.Unmarshal(bytes, &users); err == nil {
			for _, u := range users {
				if u.ID != "" && u.Key != "" {
					// RECOVERY: If any local logs were already corrupted by previous versions, restore them back to the UserKey.
					_, _ = db.Exec("UPDATE request_logs SET user_id = ? WHERE user_id = ? AND mode = 'remote'", u.Key, u.ID)

					// Merge existing hourly trends from old key to new ID
					_, _ = db.Exec(`
						INSERT INTO user_hourly_trends (
							user_id, hour_bucket, requests, in_tokens, out_tokens, cached_tokens, cost, input_cost, output_cost, cached_cost
						)
						SELECT ?, hour_bucket, requests, in_tokens, out_tokens, cached_tokens, cost, input_cost, output_cost, cached_cost
						FROM user_hourly_trends
						WHERE user_id = ?
						ON CONFLICT(user_id, hour_bucket) DO UPDATE SET
							requests = requests + excluded.requests,
							in_tokens = in_tokens + excluded.in_tokens,
							out_tokens = out_tokens + excluded.out_tokens,
							cached_tokens = cached_tokens + excluded.cached_tokens,
							cost = cost + excluded.cost,
							input_cost = input_cost + excluded.input_cost,
							output_cost = output_cost + excluded.output_cost,
							cached_cost = cached_cost + excluded.cached_cost;
					`, u.ID, u.Key)

					// Delete old key entries
					_, _ = db.Exec("DELETE FROM user_hourly_trends WHERE user_id = ?", u.Key)
				}
			}
		}
	}

	// 2. Deduplicate existing remote logs to clean up any duplicates created by the previous bug
	_, _ = db.Exec(`DELETE FROM request_logs WHERE mode = 'remote' AND server_log_id > 0 AND id NOT IN (SELECT MIN(id) FROM request_logs WHERE mode = 'remote' AND server_log_id > 0 GROUP BY server_log_id);`)

	// 3. Migrate existing request logs into user_hourly_trends
	_, _ = db.Exec(`
		INSERT OR IGNORE INTO user_hourly_trends (
			user_id, hour_bucket, requests, in_tokens, out_tokens, cached_tokens, cost, input_cost, output_cost, cached_cost
		)
		SELECT 
			user_id,
			substr(timestamp, 6, 2) || '/' || substr(timestamp, 9, 2) || ' ' || substr(timestamp, 12, 2) || ':00' as hour_bucket,
			count(*),
			sum(in_tokens),
			sum(out_tokens),
			sum(cached_tokens),
			sum(cost),
			sum(input_cost),
			sum(output_cost),
			sum(cached_cost)
		FROM request_logs
		WHERE mode = 'remote' AND user_id IS NOT NULL AND timestamp IS NOT NULL AND length(timestamp) >= 19
		GROUP BY user_id, hour_bucket;
	`)

	// 4. Clean up any invalid formatted trend rows starting with year format e.g. "2026-"
	_, _ = db.Exec("DELETE FROM user_hourly_trends WHERE hour_bucket LIKE '202%';")
}

// runMigrationV2Repair rebuilds user_hourly_trends from the authoritative request_logs to fix
// data polluted by V1 migrations that ran on every startup (additive accumulation bug).
func runMigrationV2Repair(db *sql.DB) {
	// Clear all polluted trends data
	_, _ = db.Exec("DELETE FROM user_hourly_trends")

	// Rebuild from the authoritative request_logs source
	_, _ = db.Exec(`
		INSERT INTO user_hourly_trends (
			user_id, hour_bucket, requests, in_tokens, out_tokens, cached_tokens, cost, input_cost, output_cost, cached_cost
		)
		SELECT 
			user_id,
			substr(timestamp, 6, 2) || '/' || substr(timestamp, 9, 2) || ' ' || substr(timestamp, 12, 2) || ':00' as hour_bucket,
			count(*),
			sum(in_tokens),
			sum(out_tokens),
			sum(cached_tokens),
			sum(cost),
			sum(input_cost),
			sum(output_cost),
			sum(cached_cost)
		FROM request_logs
		WHERE user_id IS NOT NULL AND timestamp IS NOT NULL AND length(timestamp) >= 19
		GROUP BY user_id, hour_bucket;
	`)

	// Clean up any invalid formatted trend rows
	_, _ = db.Exec("DELETE FROM user_hourly_trends WHERE hour_bucket LIKE '202%';")
}
