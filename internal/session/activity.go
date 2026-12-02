package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"antigravity-proxy/internal/fileutil"
)

const (
	// activityTTLMS 会话活跃度记录保留窗口：24 小时（远大于 sessionTTLMS 30 分钟账号粘性 TTL，
	// 以便长时间离开后重新对话时仍能准确计算不活跃时长与上一轮输入 Token 数）。
	activityTTLMS           int64 = 24 * 60 * 60 * 1000
	activityMaxEntries            = 2000
	activityPersistFilename       = "session_activity.json"
	activitySaveDelay             = 3 * time.Second
)

// SessionActivity 记录单条主会话最近一次成功推理的时间戳、输入 Token 数及模型名。
type SessionActivity struct {
	LastActiveMS int64  `json:"lastActiveMs"`
	LastInTokens int    `json:"lastInTokens"`
	LastModel    string `json:"lastModel,omitempty"`
}

// ActivityTracker 独立追踪主对话会话的活跃度与上下文体积，与 30 分钟账号粘性 GC 解耦。
type ActivityTracker struct {
	mu          sync.RWMutex
	activities  map[string]SessionActivity
	persistPath string
	saveTimer   *time.Timer
	saveTimerMu sync.Mutex
	nowFn       func() time.Time
}

// NewActivityTracker 创建会话活跃度追踪器。
func NewActivityTracker() *ActivityTracker {
	return &ActivityTracker{
		activities: make(map[string]SessionActivity),
		nowFn:      time.Now,
	}
}

// SetNowFunc 注入时钟函数（主要用于确定性单元测试）。
func (t *ActivityTracker) SetNowFunc(fn func() time.Time) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if fn == nil {
		t.nowFn = time.Now
	} else {
		t.nowFn = fn
	}
}

func (t *ActivityTracker) nowMSLocked() int64 {
	if t.nowFn != nil {
		return t.nowFn().UnixNano() / int64(time.Millisecond)
	}
	return time.Now().UnixNano() / int64(time.Millisecond)
}

// Init 初始化持久化路径并从磁盘恢复未过期的会话活跃记录。
func (t *ActivityTracker) Init(dataDir string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if strings.TrimSpace(dataDir) != "" {
		t.persistPath = filepath.Join(dataDir, activityPersistFilename)
	} else {
		t.persistPath = ""
	}
	t.mu.Unlock()

	t.LoadFromDisk()
}

// UpdatePath 在数据目录迁移或模式切换时先刷盘旧数据再切换到新目录并重载。
func (t *ActivityTracker) UpdatePath(newDataDir string) {
	if t == nil {
		return
	}
	t.SaveToDisk()

	t.mu.Lock()
	if strings.TrimSpace(newDataDir) != "" {
		t.persistPath = filepath.Join(newDataDir, activityPersistFilename)
	} else {
		t.persistPath = ""
	}
	t.mu.Unlock()

	t.LoadFromDisk()
}

// Get 查询指定会话在 24 小时有效期内的活跃记录。
func (t *ActivityTracker) Get(sessionKey string) (SessionActivity, bool) {
	if t == nil || strings.TrimSpace(sessionKey) == "" {
		return SessionActivity{}, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()

	entry, ok := t.activities[sessionKey]
	if !ok {
		return SessionActivity{}, false
	}
	nowMS := t.nowMSLocked()
	if nowMS-entry.LastActiveMS > activityTTLMS {
		return SessionActivity{}, false
	}
	return entry, true
}

// Record 记录主对话完成后的活跃时间与输入 Token 数。
// 严格忽略无子会话后缀的伴生裸键，防止伴生请求污染主会话活跃度与 Token 统计。
func (t *ActivityTracker) Record(sessionKey string, inTokens int, model string) {
	if t == nil || !HasSubSessionSuffix(sessionKey) {
		return
	}

	t.mu.Lock()
	nowMS := t.nowMSLocked()
	entry := t.activities[sessionKey]
	entry.LastActiveMS = nowMS
	if inTokens > 0 {
		entry.LastInTokens = inTokens
	}
	if trimmedModel := strings.TrimSpace(model); trimmedModel != "" {
		entry.LastModel = trimmedModel
	}
	t.activities[sessionKey] = entry
	t.evictIfNeededLocked(nowMS)
	t.mu.Unlock()

	t.scheduleSave()
}

// Touch 仅刷新已存在主会话的活跃时间戳。
func (t *ActivityTracker) Touch(sessionKey string) {
	if t == nil || !HasSubSessionSuffix(sessionKey) {
		return
	}

	t.mu.Lock()
	entry, ok := t.activities[sessionKey]
	if ok {
		entry.LastActiveMS = t.nowMSLocked()
		t.activities[sessionKey] = entry
	}
	t.mu.Unlock()

	if ok {
		t.scheduleSave()
	}
}

func (t *ActivityTracker) evictIfNeededLocked(nowMS int64) {
	for k, v := range t.activities {
		if nowMS-v.LastActiveMS > activityTTLMS {
			delete(t.activities, k)
		}
	}
	if len(t.activities) <= activityMaxEntries {
		return
	}

	type kv struct {
		key        string
		lastActive int64
	}
	items := make([]kv, 0, len(t.activities))
	for k, v := range t.activities {
		items = append(items, kv{key: k, lastActive: v.LastActiveMS})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].lastActive < items[j].lastActive
	})
	removeCount := len(t.activities) - activityMaxEntries
	for i := 0; i < removeCount; i++ {
		delete(t.activities, items[i].key)
	}
}

// LoadFromDisk 从磁盘加载未过期的会话活跃记录。
func (t *ActivityTracker) LoadFromDisk() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.persistPath == "" {
		return
	}
	if _, err := os.Stat(t.persistPath); os.IsNotExist(err) {
		t.activities = make(map[string]SessionActivity)
		return
	}
	data, err := os.ReadFile(t.persistPath)
	if err != nil {
		fmt.Printf("[SessionActivity] Failed to read %s: %v\n", t.persistPath, err)
		return
	}

	var parsed map[string]SessionActivity
	if err := json.Unmarshal(data, &parsed); err != nil {
		fmt.Printf("[SessionActivity] Failed to parse %s: %v\n", t.persistPath, err)
		return
	}

	nowMS := t.nowMSLocked()
	t.activities = make(map[string]SessionActivity, len(parsed))
	for k, v := range parsed {
		if !HasSubSessionSuffix(k) {
			continue
		}
		if nowMS-v.LastActiveMS <= activityTTLMS {
			t.activities[k] = v
		}
	}
	t.evictIfNeededLocked(nowMS)
}

// SaveToDisk 原子化将内存中的活跃记录快照写入磁盘。
func (t *ActivityTracker) SaveToDisk() {
	if t == nil {
		return
	}
	t.mu.RLock()
	path := t.persistPath
	if path == "" {
		t.mu.RUnlock()
		return
	}
	nowMS := t.nowMSLocked()
	snapshot := make(map[string]SessionActivity, len(t.activities))
	for k, v := range t.activities {
		if nowMS-v.LastActiveMS <= activityTTLMS {
			snapshot[k] = v
		}
	}
	t.mu.RUnlock()

	bytesData, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	if err := fileutil.WriteFileAtomic(path, bytesData, 0644); err != nil {
		fmt.Printf("[SessionActivity] Failed to persist %s: %v\n", path, err)
	}
}

func (t *ActivityTracker) scheduleSave() {
	t.saveTimerMu.Lock()
	defer t.saveTimerMu.Unlock()

	if t.saveTimer != nil {
		return
	}
	t.saveTimer = time.AfterFunc(activitySaveDelay, func() {
		t.SaveToDisk()
		t.saveTimerMu.Lock()
		t.saveTimer = nil
		t.saveTimerMu.Unlock()
	})
}
