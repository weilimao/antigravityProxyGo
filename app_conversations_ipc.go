package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"antigravity-proxy/internal/conversations"
	"antigravity-proxy/internal/db"
	"antigravity-proxy/internal/hosting"
)

func buildHostingTaskRefMap() (map[string]string, error) {
	tasks, err := db.ListHostingTasks()
	if err != nil {
		return nil, err
	}
	refs := make(map[string]string, len(tasks))
	for _, t := range tasks {
		id := strings.TrimSpace(t.LastCascadeID)
		if id != "" {
			refs[id] = t.Name
		}
	}
	return refs, nil
}

func (a *App) ensureConversationsService() *conversations.Service {
	if a.conversationsSvc != nil {
		return a.conversationsSvc
	}
	if a.hostingClient == nil {
		a.hostingClient = hosting.NewHubClient()
	}
	a.conversationsSvc = conversations.NewService(
		a.hostingClient,
		conversations.WithTaskRefProvider(buildHostingTaskRefMap),
	)
	return a.conversationsSvc
}

// handleConversationsIPC 处理「会话管理」菜单（Antigravity 本地工作区与历史会话管理）的前端 IPC 调用。
// 与代理号池会话绑定 (app_session_ipc.go / sessions:*) 保持完全独立的命名空间 conversations:*。
func (a *App) handleConversationsIPC(channel string, args []interface{}) (string, bool, error) {
	if !strings.HasPrefix(channel, "conversations:") {
		return "", false, nil
	}

	marshalResponse := func(val interface{}) (string, error) {
		b, err := json.Marshal(val)
		if err != nil {
			return `{"success":false,"error":"JSON serialization error"}`, nil
		}
		return string(b), nil
	}

	decodeArg0 := func(dst interface{}) {
		if len(args) == 0 || args[0] == nil {
			return
		}
		raw, err := json.Marshal(args[0])
		if err != nil {
			return
		}
		_ = json.Unmarshal(raw, dst)
	}

	svc := a.ensureConversationsService()

	switch channel {
	case "conversations:status":
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		status := svc.GetStatus(ctx)
		data, _ := marshalResponse(map[string]interface{}{
			"success": true,
			"status":  status,
		})
		return data, true, nil

	case "conversations:source-summaries":
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		summaries := svc.GetSourceSummaries(ctx)
		data, _ := marshalResponse(map[string]interface{}{
			"success":   true,
			"summaries": summaries,
		})
		return data, true, nil

	case "conversations:list":
		var filter conversations.ListFilter
		decodeArg0(&filter)
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		result, err := svc.List(ctx, filter)
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{
				"success": false,
				"error":   err.Error(),
			})
			return data, true, nil
		}
		data, _ := marshalResponse(map[string]interface{}{
			"success": true,
			"data":    result,
		})
		return data, true, nil

	case "conversations:select-filtered":
		var req conversations.SelectFilteredRequest
		decodeArg0(&req)
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		selection, err := svc.SelectFiltered(ctx, req)
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{
				"success": false,
				"error":   err.Error(),
			})
			return data, true, nil
		}
		data, _ := marshalResponse(map[string]interface{}{
			"success":   true,
			"selection": selection,
		})
		return data, true, nil

	case "conversations:delete":
		var req conversations.DeleteRequest
		decodeArg0(&req)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := svc.Delete(ctx, req)
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{
				"success": false,
				"error":   err.Error(),
			})
			return data, true, nil
		}
		srcLabel := conversations.SourceDisplayLabel(conversations.NormalizeClientSource(string(req.Source)))
		a.AddLog(fmt.Sprintf("🗑️ [会话管理/%s] 已永久删除会话 %s (预计释放 %.2f MB)", srcLabel, res.ConversationID, float64(res.FreedBytes)/(1024*1024)))
		data, _ := marshalResponse(map[string]interface{}{
			"success": true,
			"result":  res,
		})
		return data, true, nil

	case "conversations:batch-delete":
		var req conversations.BatchDeleteRequest
		decodeArg0(&req)
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		res, err := svc.BatchDelete(ctx, req)
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{
				"success": false,
				"error":   err.Error(),
			})
			return data, true, nil
		}
		srcLabel := conversations.SourceDisplayLabel(conversations.NormalizeClientSource(string(req.Source)))
		a.AddLog(fmt.Sprintf(
			"🗑️ [会话管理/%s] 批量删除完成: 成功 %d 条，跳过 %d 条，失败 %d 条 (预计释放 %.2f MB)",
			srcLabel, len(res.DeletedIDs), len(res.SkippedItems), len(res.FailedItems), float64(res.FreedBytes)/(1024*1024),
		))
		data, _ := marshalResponse(map[string]interface{}{
			"success": true,
			"result":  res,
		})
		return data, true, nil

	case "conversations:archive":
		var req conversations.ArchiveRequest
		decodeArg0(&req)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		res, err := svc.SetArchived(ctx, req)
		if err != nil {
			data, _ := marshalResponse(map[string]interface{}{
				"success": false,
				"error":   err.Error(),
			})
			return data, true, nil
		}
		actionLabel := "归档"
		if !req.Archived {
			actionLabel = "取消归档"
		}
		a.AddLog(fmt.Sprintf("📦 [会话管理] %s完成: 成功 %d 条，失败 %d 条", actionLabel, len(res.UpdatedIDs), len(res.FailedItems)))
		data, _ := marshalResponse(map[string]interface{}{
			"success": true,
			"result":  res,
		})
		return data, true, nil
	}

	return "", false, nil
}
