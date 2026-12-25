package conversations

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// IsConversationRunning 判断会话是否处于运行中或中止中活跃态。
func IsConversationRunning(runState string) bool {
	return runState == RunStateRunning || runState == RunStateCancelling
}

// EffectiveUpdateTime 在 state.updateTime 缺失时回退 metadata.createTime。
func EffectiveUpdateTime(updateTime, createTime string) string {
	u := strings.TrimSpace(updateTime)
	if u != "" {
		return u
	}
	return strings.TrimSpace(createTime)
}

// ParseTimestamp 解析 RFC3339 / RFC3339Nano 时间戳，空字符串返回零值且不报错。
func ParseTimestamp(raw string) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, nil
	}
	if ts, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return ts, nil
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return ts, nil
	}
	return time.Time{}, fmt.Errorf("无效的时间格式: %s", raw)
}

func resolveItemTimeForField(item ConversationItem, timeField string) string {
	if timeField == "created" {
		return item.CreateTime
	}
	return item.EffectiveUpdateTime
}

func compareTimestampStr(a, b string) int {
	ta, errA := ParseTimestamp(a)
	tb, errB := ParseTimestamp(b)
	if errA == nil && errB == nil && !ta.IsZero() && !tb.IsZero() {
		if ta.Before(tb) {
			return -1
		}
		if ta.After(tb) {
			return 1
		}
		return 0
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// FilterAndSort 对会话列表执行项目、时间区间、关键词、运行态、归档态过滤与排序，返回命中切片及总磁盘字节数。
func FilterAndSort(items []ConversationItem, filter ListFilter) ([]ConversationItem, int64, error) {
	startTS, err := ParseTimestamp(filter.StartTime)
	if err != nil {
		return nil, 0, fmt.Errorf("起始时间参数非法: %w", err)
	}
	endTS, err := ParseTimestamp(filter.EndTime)
	if err != nil {
		return nil, 0, fmt.Errorf("结束时间参数非法: %w", err)
	}

	timeField := strings.TrimSpace(strings.ToLower(filter.TimeField))
	if timeField != "created" {
		timeField = "updated"
	}

	projectKey := strings.TrimSpace(filter.ProjectKey)
	keyword := strings.ToLower(strings.TrimSpace(filter.Keyword))
	runFilter := strings.TrimSpace(strings.ToLower(filter.RunState))
	archiveFilter := strings.TrimSpace(strings.ToLower(filter.ArchiveFilter))

	matched := make([]ConversationItem, 0, len(items))
	var matchedBytes int64

	for _, item := range items {
		if projectKey != "" && item.ProjectKey != projectKey {
			continue
		}

		switch runFilter {
		case "running":
			if !item.IsRunning {
				continue
			}
		case "idle":
			if item.IsRunning {
				continue
			}
		}

		switch archiveFilter {
		case "archived":
			if !item.Archived {
				continue
			}
		case "active":
			if item.Archived {
				continue
			}
		}

		if keyword != "" {
			haystackTitle := strings.ToLower(item.Title)
			haystackSummary := strings.ToLower(item.Summary)
			haystackID := strings.ToLower(item.ID)
			haystackProj := strings.ToLower(item.ProjectName)
			if !strings.Contains(haystackTitle, keyword) &&
				!strings.Contains(haystackSummary, keyword) &&
				!strings.Contains(haystackID, keyword) &&
				!strings.Contains(haystackProj, keyword) {
				continue
			}
		}

		if !startTS.IsZero() || !endTS.IsZero() {
			rawTime := resolveItemTimeForField(item, timeField)
			itemTS, tsErr := ParseTimestamp(rawTime)
			if tsErr != nil || itemTS.IsZero() {
				continue
			}
			if !startTS.IsZero() && itemTS.Before(startTS) {
				continue
			}
			if !endTS.IsZero() && itemTS.After(endTS) {
				continue
			}
		}

		matched = append(matched, item)
		matchedBytes += item.SizeBytes
	}

	sortBy := strings.TrimSpace(strings.ToLower(filter.SortBy))
	sort.SliceStable(matched, func(i, j int) bool {
		switch sortBy {
		case "updated_asc":
			if cmp := compareTimestampStr(matched[i].EffectiveUpdateTime, matched[j].EffectiveUpdateTime); cmp != 0 {
				return cmp < 0
			}
		case "created_desc":
			if cmp := compareTimestampStr(matched[i].CreateTime, matched[j].CreateTime); cmp != 0 {
				return cmp > 0
			}
		case "created_asc":
			if cmp := compareTimestampStr(matched[i].CreateTime, matched[j].CreateTime); cmp != 0 {
				return cmp < 0
			}
		case "size_desc":
			if matched[i].SizeBytes != matched[j].SizeBytes {
				return matched[i].SizeBytes > matched[j].SizeBytes
			}
			if cmp := compareTimestampStr(matched[i].EffectiveUpdateTime, matched[j].EffectiveUpdateTime); cmp != 0 {
				return cmp > 0
			}
		default: // "updated_desc"
			if cmp := compareTimestampStr(matched[i].EffectiveUpdateTime, matched[j].EffectiveUpdateTime); cmp != 0 {
				return cmp > 0
			}
		}
		return matched[i].ID < matched[j].ID
	})

	return matched, matchedBytes, nil
}

// Paginate 对已排序切片执行安全分页（删除末页最后一条时自动回退至有效末页）。
func Paginate(items []ConversationItem, page, pageSize int) ([]ConversationItem, int, int) {
	if pageSize <= 0 {
		pageSize = DefaultPageSize
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}
	if page <= 0 {
		page = 1
	}

	total := len(items)
	if total == 0 {
		return []ConversationItem{}, 1, pageSize
	}

	totalPages := (total + pageSize - 1) / pageSize
	if page > totalPages {
		page = totalPages
	}

	start := (page - 1) * pageSize
	end := start + pageSize
	if end > total {
		end = total
	}
	pageSlice := make([]ConversationItem, end-start)
	copy(pageSlice, items[start:end])
	return pageSlice, page, pageSize
}
