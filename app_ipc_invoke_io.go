package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"antigravity-proxy/internal/db"
	"antigravity-proxy/internal/dialogs"
	"antigravity-proxy/internal/stats"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// handleIOInvokeIPC 处理 IPCInvoke 的日志/详情通道:request:get-details/
// retry-error-logs:get/clear/export/request-logs:export。从 app_ipc.go IPCInvoke 尾部
// switch 抽离(段A request:get-details + 段BC retry-error-logs 串 + request-logs:export),
// 2-tuple marshalResponse 改写为 3-tuple(子处理器返 (string, bool, error)),未命中 fall-through。
// 逻辑逐行等价;sibling 内 case 重排,channel 互不重叠 first-match 无功能差异。
// request-logs:export 经 db.QueryAllRequestLogs 查询数据库,CSV/JSON 双格式导出。
func (a *App) handleIOInvokeIPC(channel string, args []interface{}) (string, bool, error) {
	marshalResponse := func(val interface{}) (string, bool, error) {
		b, err := json.Marshal(val)
		if err != nil {
			return `{"success":false,"error":"JSON serialization error"}`, true, nil
		}
		return string(b), true, nil
	}

	getStringArg := func(idx int) string {
		if idx < len(args) {
			if s, ok := args[idx].(string); ok {
				return s
			}
		}
		return ""
	}

	switch channel {
	case "request:get-details":
		// On-demand fetch of the (truncated) requestBody / requestHeaders for
		// the details modal. The hot-path stats-updated payload only carries
		// scalar request metadata, so heavy bodies are pulled here when the
		// user actually opens a log entry. Returns nil when the id has aged
		// out of the 50-entry recent window (or in remote mode).
		reqID := getStringArg(0)
		body, headers := a.statsTracker.GetRequestDetails(reqID)
		return marshalResponse(map[string]interface{}{
			"requestBody":    body,
			"requestHeaders": headers,
		})

	case "retry-error-logs:get":
		return marshalResponse(a.errLogger.GetLogs())

	case "retry-error-logs:clear":
		logType := getStringArg(0)
		a.errLogger.ClearLogs(logType)
		a.statsTracker.ClearRetriesOrErrors(logType)
		wailsRuntime.EventsEmit(a.ctx, "stats-updated", a.getStatsPayload(false))
		return marshalResponse(true)

	case "retry-error-logs:export":
		logs := a.errLogger.GetLogs()
		filePath, ok, _ := a.dialogSvc.Save(a.ctx, dialogs.SaveRequest{
			Title:       "导出重试与报错日志",
			DefaultName: fmt.Sprintf("antigravity_retry_error_logs_%d.json", time.Now().Unix()),
			Filters: []dialogs.FileFilter{
				{DisplayName: "JSON Files", Pattern: "*.json"},
				{DisplayName: "CSV Files", Pattern: "*.csv"},
			},
		})
		if !ok {
			return marshalResponse(false)
		}

		var content []byte
		if strings.HasSuffix(filePath, ".csv") {
			var csv strings.Builder
			csv.WriteString("\uFEFF时间,类型,尝试/状态,账号,目标模型,接口路径,错误/异常详情\n")
			for _, log := range logs {
				logType := "最终失败"
				if log.Type == "RETRY" {
					logType = fmt.Sprintf("第 %d 次", log.Attempt)
				}
				csv.WriteString(fmt.Sprintf("\"%s\",\"%s\",\"%s\",\"%s\",\"%s\",\"%s\",\"%s\"\n",
					log.Timestamp, log.Type, logType, log.Account, log.Model, log.Path, strings.ReplaceAll(log.Error, "\"", "\"\"")))
			}
			content = []byte(csv.String())
		} else {
			content, _ = json.MarshalIndent(logs, "", "  ")
		}

		_ = os.WriteFile(filePath, content, 0644)
		a.dialogSvc.RevealFile(filePath)
		return marshalResponse(true)

	case "request-logs:export":
		logs, err := db.QueryAllRequestLogs()
		if err != nil {
			a.AddLog(fmt.Sprintf("❌ [请求日志导出] 查询数据库失败: %v", err))
			return marshalResponse(false)
		}
		filePath, ok, _ := a.dialogSvc.Save(a.ctx, dialogs.SaveRequest{
			Title:       "导出请求日志",
			DefaultName: fmt.Sprintf("antigravity_request_logs_%d.json", time.Now().Unix()),
			Filters: []dialogs.FileFilter{
				{DisplayName: "JSON Files", Pattern: "*.json"},
				{DisplayName: "CSV Files", Pattern: "*.csv"},
			},
		})
		if !ok {
			return marshalResponse(false)
		}

		var content []byte
		if strings.HasSuffix(filePath, ".csv") {
			var csv strings.Builder
			csv.WriteString("\uFEFF时间,模式,账号/用户,请求方式,域名,路径,模型,输入Token,输出Token,缓存Token,总成本,首帧响应时间(ms),耗时(ms),状态码,会话ID\n")
			for _, log := range logs {
				formattedTime := log.Timestamp
				if t, err := time.Parse(time.RFC3339, log.Timestamp); err == nil {
					formattedTime = t.Local().Format("2006-01-02 15:04:05")
				}
				csv.WriteString(fmt.Sprintf("\"%s\",\"%s\",\"%s\",\"%s\",\"%s\",\"%s\",\"%s\",%d,%d,%d,%f,%d,%d,%d,\"%s\"\n",
					formattedTime, log.Mode, log.UserID, log.Method, log.Host, log.Path, log.ModelName,
					log.InTokens, log.OutTokens, log.CachedTokens, log.Cost, log.FirstByteMs, log.DurationMs, log.StatusCode, log.SessionID))
			}
			content = []byte(csv.String())
		} else {
			content, _ = json.MarshalIndent(logs, "", "  ")
		}

		if err := os.WriteFile(filePath, content, 0644); err != nil {
			a.AddLog(fmt.Sprintf("❌ [请求日志导出] 写盘失败: %v", err))
			return marshalResponse(false)
		}
		a.AddLog(fmt.Sprintf("📥 [请求日志导出] 成功导出请求日志到: %s", filePath))
		a.dialogSvc.RevealFile(filePath)
		return marshalResponse(true)

	case "usage:get":
		// 按需拉取全量账号用量聚合快照（替代随 stats-updated 每 30s 广播 520KB 载荷导致 V8 堆与 IPC 膨胀）。
		if a.remoteRelay != nil && a.remoteRelay.GetConfig().Connected {
			return marshalResponse(map[string]interface{}{
				"accounts": map[string]interface{}{},
			})
		}
		if a.usageTracker == nil {
			return marshalResponse(map[string]interface{}{
				"accounts": map[string]interface{}{},
			})
		}
		return marshalResponse(a.usageTracker.GetPayload())

	case "stats:model-range":
		// 模型统计表按时间范围筛选(全部/今日/近三日/近七天)。
		// 修复核心根因: 'all' 范围属于全量历史累计, 数据源必须采用 statsTracker 内存/stats.json 全量快照;
		// 绝对不能从定期剪枝(FIFO)的 SQLite request_logs 聚合, 否则会导致 99% 的历史模型与请求量丢失。
		// 今日/近三日/近七天范围继续走 request_logs DB 聚合按时间窗口切片。
		rangeKey := getStringArg(0)
		now := time.Now()
		var since string
		switch rangeKey {
		case "today":
			since = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Format(time.RFC3339)
		case "3d":
			since = now.Add(-72 * time.Hour).Format(time.RFC3339)
		case "7d":
			since = now.Add(-7 * 24 * time.Hour).Format(time.RFC3339)
		case "all", "":
			var models interface{}
			if a.statsTracker != nil {
				models = a.statsTracker.GetModelStatsCopy()
			} else {
				models = db.QueryModelStatsSince("")
			}
			var accounts interface{}
			if a.usageTracker != nil {
				if usagePayload := a.usageTracker.GetPayload(); usagePayload != nil {
					if uState, ok := usagePayload.(stats.UsageState); ok && len(uState.Accounts) > 0 {
						accounts = uState.Accounts
					}
				}
			}
			if accounts == nil {
				accounts = db.QueryAccountStatsSince("")
			}
			return marshalResponse(map[string]interface{}{
				"range": rangeKey,
				"stats": map[string]interface{}{
					"models":   models,
					"accounts": accounts,
				},
			})
		default:
			return "", false, nil // 未识别 range, 交后续 handler fall-through
		}
		models := db.QueryModelStatsSince(since)
		accounts := db.QueryAccountStatsSince(since)
		return marshalResponse(map[string]interface{}{
			"range": rangeKey,
			"stats": map[string]interface{}{
				"models":   models,
				"accounts": accounts,
			},
		})

	case "stats:session-summary":
		// 按会话 ID 批量聚合 request_logs 中的请求次数、消耗金额、总 Token 与缓存命中，
		// 避免仅依赖前端 150 条内存窗口导致长对话汇总失真；同时严格隔离本地与远端模式。
		var sessionIDs []string
		if len(args) > 0 {
			switch raw := args[0].(type) {
			case []interface{}:
				sessionIDs = make([]string, 0, len(raw))
				for _, item := range raw {
					if s, ok := item.(string); ok {
						sessionIDs = append(sessionIDs, s)
					}
				}
			case string:
				sessionIDs = []string{raw}
			}
		}
		isRemote := a.remoteRelay != nil && a.remoteRelay.GetConfig().Connected
		remoteUserKey := ""
		scope := "db_30d"
		if isRemote {
			remoteUserKey = a.remoteRelay.GetConfig().UserKey
			scope = "remote_db"
		}
		summaries := db.QuerySessionStats(sessionIDs, isRemote, remoteUserKey)
		return marshalResponse(map[string]interface{}{
			"scope":     scope,
			"summaries": summaries,
		})
	}

	return "", false, nil
}
