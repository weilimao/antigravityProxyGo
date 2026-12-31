package account

import (
	"errors"
	"net/url"
	"sort"
	"strings"
	"time"
)

// account_other.go: Other 号池(自定义多上游组)的账号构造、校验、录入与组级管理。
//
// 设计:Other 号池是「一批自定义 OpenAI/Anthropic 兼容上游」的容器,内部按 GroupID 细分多个上游组
// (如 deepseek 组、openai 组、第三方中继组),每组可挂多个账号(BaseURL 相同、多 Key)做组内轮换。
// 与 NVIDIA 号池(NvidiaAccountInput 单账号一套档位)不同,Other 号池的维度是「组」而非「档位」,
// 故本文件提供组级管理 API(GetOtherGroups/AddOtherAccount 按组聚合)与组级 LB 策略(otherLBModes)。
//
// Provider 约定:Provider 固定 "other",ScopeType 固定 "other",GroupID/GroupName/Formats 承载组身份与协议能力。
// API Key 复用 AccessToken 字段(与 NVIDIA 同源),BaseURL 复用现有字段(同组各账号应共享同 BaseURL)。

// otherProvider / otherScopeType 是 Other 号池账号的固定 Provider/ScopeType 标识。
const (
	otherProvider = "other"
	otherScope    = "other"
)

// OtherAccountInput 是从前端/IPC 接收的 Other 号池账号录入参数(组内单账号)。
// 前端以单对象 JSON 透传(非位置参数),避免与 nvidia:add 的 8 位置参数风格耦合。
type OtherAccountInput struct {
	GroupID      string   // 组标识,如 "openai";前端校验仅小写字母数字下划线/连字符
	GroupName    string   // 组显示名,如 "OpenAI 上游组";留空则回退 GroupID
	BaseURL      string   // 组上游 URL(http/https,同组共享)
	APIKey       string   // 该账号的 Key(可选;本地部署免鉴权大模型可留空)
	ClearAPIKey  bool     // 仅编辑态生效:true 时显式清空已保存的 APIKey
	Formats      []string // 该组原生协议,子集 ["openai","anthropic"],至少一项
	Label        string   // 可选展示名,留空按组名/默认模型/Key前6位或Host自动生成
	DefaultModel string   // 可选默认模型(供档位透传兜底,首期不强制)
}

// OtherGroupInfo 是组级汇总信息,供前端「按组渲染模型获取按钮」与组选择器使用。
type OtherGroupInfo struct {
	GroupID      string   `json:"groupId"`
	GroupName    string   `json:"groupName"`
	BaseURL      string   `json:"baseUrl"`
	Formats      []string `json:"formats"`
	AccountCount int      `json:"accountCount"`
	EnabledCount int      `json:"enabledCount"`
	// LbMode 是该组当前 LB 算法(round-robin/sticky),供前端组 tab 下拉展示。
	LbMode string `json:"lbMode"`
	// MaxConcurrency 是该组单账号在途并发上限(回显供前端组 tab input 回填)。
	// 已经 GetOtherMaxConcurrency 规整:v<=0(0/负数)= 未配置,回退默认 10,与选号热路径
	// 同口径,故回显永远 >=10 或用户配置的正数,前端无需再做 0 兜底。
	MaxConcurrency int `json:"maxConcurrency"`
	// WorkerProxyURL 是该组 Cloudflare Worker 出口代理 URL(回显供前端组 tab input 回填)。
	WorkerProxyURL string `json:"workerProxyUrl,omitempty"`
	// WorkerProxyEnabled 是该组是否启用 Worker 代理出口(回显供前端组 tab checkbox 回填)。
	WorkerProxyEnabled bool `json:"workerProxyEnabled"`
	// Cooldown 是该组自定义冷却策略(远端状态码→冷却时长+模型过滤),nil=未配置。
	// 回显供前端组 tab 冷却配置控件回填,见 OtherCooldownRule(account_other.go)。
	Cooldown *OtherCooldownRule `json:"cooldown,omitempty"`
}

// reserveOtherProviderGroupIDs 是禁止用作 GroupID 的保留值,避免与现有号池 Provider 冲突导致路由歧义。
var reserveOtherGroupIDs = map[string]bool{
	"antigravity": true, "project": true, "nvidia": true, "google": true, "gcp": true,
	"gemini-cli": true, "2fa": true, "": true, "all": true, "other": true,
	"grok": true, // Grok(x.ai) 是独立一级号池,禁止用作 Other 组名,避免路由歧义
}

// ValidateOtherAccountInput 校验 Other 账号录入参数(允许 APIKey 留空以支持本地免鉴权大模型)。
func ValidateOtherAccountInput(in OtherAccountInput) error {
	return validateOtherFields(in, false)
}

// validateOtherFields 校验 Other 账号字段。requireKey 为 false 时允许 APIKey 留空
// (Other 号池新增与编辑态均允许留空;编辑态是否清空既有 Key 由 ClearAPIKey 控制)。
// 安全红线:GroupID 规范化后仅小写字母/数字/下划线/连字符且非保留值;BaseURL 必须 http/https;Formats 至少一项且仅 openai/anthropic。
func validateOtherFields(in OtherAccountInput, requireKey bool) error {
	in.GroupID = strings.ToLower(strings.TrimSpace(in.GroupID))
	if in.GroupID == "" {
		return errors.New("groupId 不能为空")
	}
	if reserveOtherGroupIDs[in.GroupID] {
		return errors.New("groupId 与现有号池 Provider 冲突: " + in.GroupID)
	}
	for _, c := range in.GroupID {
		isAllowed := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
		if !isAllowed {
			return errors.New("groupId 仅允许小写字母/数字/下划线/连字符: " + in.GroupID)
		}
	}
	in.BaseURL = strings.TrimSpace(in.BaseURL)
	if in.BaseURL == "" {
		return errors.New("baseUrl 不能为空")
	}
	u, err := url.Parse(in.BaseURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("baseUrl 必须是合法的 http/https 地址")
	}
	if requireKey && strings.TrimSpace(in.APIKey) == "" {
		return errors.New("apiKey 不能为空")
	}
	if len(in.Formats) == 0 {
		return errors.New("formats 至少勾选一项(openai/anthropic)")
	}
	for _, f := range in.Formats {
		fl := strings.ToLower(strings.TrimSpace(f))
		if fl != "openai" && fl != "anthropic" {
			return errors.New("formats 仅支持 openai/anthropic: " + f)
		}
	}
	return nil
}

// normalizeOtherFormats 去重并规范化 Formats 为小写排序后的稳定切片(便于持久化与比对)。
func normalizeOtherFormats(formats []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, 2)
	for _, f := range formats {
		fl := strings.ToLower(strings.TrimSpace(f))
		if fl == "" || seen[fl] {
			continue
		}
		seen[fl] = true
		out = append(out, fl)
	}
	// 稳定排序:openai 在前 anthropic 在后(便于日志与展示一致)
	if len(out) == 2 && out[0] == "anthropic" {
		out[0], out[1] = out[1], out[0]
	}
	return out
}

// buildOtherAccountDefaultLabel 生成 Other 账号留空展示名时的默认显示名。
// 有 APIKey 时保持既有 "{GroupName}-{defaultModel?}-{Key前6位}" 格式;
// 无 APIKey 时避免出现尾随连字符,优先使用 "{GroupName}-{defaultModel}",其次 "{GroupName}-{host}",再其次 "{GroupName}"。
func buildOtherAccountDefaultLabel(groupName, defaultModel, apiKey, baseURL string) string {
	trimmedKey := strings.TrimSpace(apiKey)
	if trimmedKey != "" {
		keyTail := trimmedKey
		if len(keyTail) > 6 {
			keyTail = keyTail[:6]
		}
		if defaultModel != "" {
			return groupName + "-" + defaultModel + "-" + keyTail
		}
		return groupName + "-" + keyTail
	}
	if defaultModel != "" {
		return groupName + "-" + defaultModel
	}
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil && u.Host != "" {
		return groupName + "-" + u.Host
	}
	return groupName
}

// NewOtherAccount 根据 input 构造一个未入库的 Other Account。
// 不会触碰 Manager 全局锁,调用方负责 AddAccount 落库。
func NewOtherAccount(in OtherAccountInput) *Account {
	groupID := strings.ToLower(strings.TrimSpace(in.GroupID))
	groupName := strings.TrimSpace(in.GroupName)
	if groupName == "" {
		groupName = groupID
	}
	baseURL := strings.TrimSpace(strings.TrimRight(in.BaseURL, "/"))
	label := strings.TrimSpace(in.Label)
	defaultModel := strings.TrimSpace(in.DefaultModel)
	trimmedKey := strings.TrimSpace(in.APIKey)
	if label == "" {
		label = buildOtherAccountDefaultLabel(groupName, defaultModel, trimmedKey, baseURL)
	}
	return &Account{
		Email:        label,
		Provider:     otherProvider,
		ScopeType:    otherScope,
		GroupID:      groupID,
		GroupName:    groupName,
		Formats:      normalizeOtherFormats(in.Formats),
		AccessToken:  trimmedKey, // 复用 AccessToken 存 API Key,与 NVIDIA 同源;本地免鉴权上游允许为空
		BaseURL:      baseURL,
		DefaultModel: defaultModel,
		Enabled:      true,
		AddedAt:      time.Now().Format(time.RFC3339),
		Cooldowns:    make(map[string]int64),
	}
}

// AddOtherAccount 校验 + 构造 + 入库,返回新账号 ID 与 error。
// 组不存在时隐式建组(无独立「建组」动作,首个账号即建组);
// 非空 Key 按 (GroupID+APIKey) 去重;空 Key 按 (GroupID+BaseURL+DefaultModel) 去重,避免不同本地端点误撞。
func (m *Manager) AddOtherAccount(in OtherAccountInput) (string, error) {
	if err := ValidateOtherAccountInput(in); err != nil {
		return "", err
	}
	acc := NewOtherAccount(in)
	accKey := strings.TrimSpace(acc.GetAccessToken())
	accBaseURL := strings.TrimRight(strings.TrimSpace(acc.BaseURL), "/")
	accDefaultModel := strings.TrimSpace(acc.DefaultModel)
	m.RLock()
	for _, a := range m.accounts {
		if a == nil || a.Provider != otherProvider || a.GroupID != acc.GroupID {
			continue
		}
		existingKey := strings.TrimSpace(a.GetAccessToken())
		if accKey != "" {
			if existingKey == accKey {
				m.RUnlock()
				return "", errors.New("该组下已存在相同 APIKey 的账号")
			}
			continue
		}
		existingBaseURL := strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
		existingDefaultModel := strings.TrimSpace(a.DefaultModel)
		if existingKey == "" && existingBaseURL == accBaseURL && existingDefaultModel == accDefaultModel {
			m.RUnlock()
			return "", errors.New("该组下已存在相同 BaseURL 与默认模型的无 Key 账号")
		}
	}
	m.RUnlock()
	m.AddAccount(acc)
	// 同步同组历史账号的 GroupName(若新增账号填了新组名,保持同组各账号一致)
	if strings.TrimSpace(acc.GroupName) != "" {
		m.Lock()
		for _, a := range m.accounts {
			if a != nil && a.Provider == otherProvider && a.GroupID == acc.GroupID {
				a.GroupName = acc.GroupName
			}
		}
		m.Unlock()
	}
	return acc.ID, nil
}

// UpdateOtherAccount 就地更新已有 other 账号的可编辑字段(GroupID/GroupName/BaseURL/APIKey/Formats/展示名/默认模型)。
// APIKey 留空表示保持不变(前端编辑时若不改 Key 则传空),故跳过 key 必填校验。
// 返回更新后的账号,账号不存在或非 other 类型时报错。
func (m *Manager) UpdateOtherAccount(id string, in OtherAccountInput) (*Account, error) {
	if err := validateOtherFields(in, false); err != nil {
		return nil, err
	}

	m.Lock()
	var target *Account
	for _, a := range m.accounts {
		if a.ID == id && a.Provider == otherProvider {
			target = a
			break
		}
	}
	if target == nil {
		m.Unlock()
		return nil, errors.New("账号不存在或非 Other 类型")
	}

	groupID := strings.ToLower(strings.TrimSpace(in.GroupID))
	groupName := strings.TrimSpace(in.GroupName)
	if groupName == "" {
		groupName = groupID
	}
	baseURL := strings.TrimSpace(strings.TrimRight(in.BaseURL, "/"))
	label := strings.TrimSpace(in.Label)
	defaultModel := strings.TrimSpace(in.DefaultModel)
	if label == "" {
		effectiveKey := strings.TrimSpace(in.APIKey)
		if effectiveKey == "" && !in.ClearAPIKey {
			effectiveKey = target.GetAccessToken()
		}
		label = buildOtherAccountDefaultLabel(groupName, defaultModel, effectiveKey, baseURL)
	}
	target.GroupID = groupID
	target.GroupName = groupName
	target.BaseURL = baseURL
	target.Formats = normalizeOtherFormats(in.Formats)
	target.DefaultModel = defaultModel
	target.Email = label
	// ClearAPIKey 为 true 时显式清空既有 Key;否则 APIKey 留空保持不变,非空则覆盖。
	if in.ClearAPIKey {
		target.SetAccessToken("")
	} else if strings.TrimSpace(in.APIKey) != "" {
		target.SetAccessToken(strings.TrimSpace(in.APIKey))
	}

	// 同步更新同组其它账号的 GroupName(保持组展示名在同组各账号间一致,避免 GetOtherGroups 聚合时取到旧组名)
	for _, a := range m.accounts {
		if a != nil && a.Provider == otherProvider && a.GroupID == groupID {
			a.GroupName = groupName
		}
	}

	// 先释放写锁再 SaveAccounts(内部会 RLock;写锁持有时不可再 RLock,否则自死锁)。
	m.Unlock()

	// 定向落盘:只重写 Other provider 分区,不触碰其它号池大文件。
	_ = m.SaveAccountsFor(true, otherProvider)
	if m.OnAccountsUpdated != nil {
		go m.OnAccountsUpdated(m.accounts)
	}
	return target, nil
}

// GetOtherGroups 返回当前所有 Other 组的汇总信息(按 GroupID 聚合),前端按组渲染模型获取按钮用。
// 组内多账号取首个账号的 BaseURL/Formats 作为组级元数据(同组各账号应共享同 BaseURL/Formats,
// AddOtherAccount 校验链不强制同组追加账号时 BaseURL/Formats 一致,但前端录入时以组为单位填天然保证)。
func (m *Manager) GetOtherGroups() []OtherGroupInfo {
	m.RLock()
	defer m.RUnlock()
	groupMap := make(map[string]*OtherGroupInfo)
	order := make([]string, 0)
	for _, a := range m.accounts {
		if a == nil || a.Provider != otherProvider || strings.TrimSpace(a.GroupID) == "" {
			continue
		}
		gid := a.GroupID
		gi, ok := groupMap[gid]
		if !ok {
			gi = &OtherGroupInfo{
				GroupID:   gid,
				GroupName: a.GroupName,
				BaseURL:   a.BaseURL,
				Formats:   append([]string{}, a.Formats...),
				LbMode:    m.otherLBModes[strings.ToLower(strings.TrimSpace(gid))],
				// MaxConcurrency 回显该组单账号在途并发上限,与选号热路径同口径:
				// 经 getOtherMaxConcurrencyUnsafe 内建 v<=0 → defaultMaxConcurrency(10) 回退,
				// 故未配置组回显 10 而非 0,与 NVIDIA/Antigravity/Project 三池 emitter 回退范式对齐,
				// 前端组 tab input 显示与实际限流行为一致(均按 10)。
				MaxConcurrency:     m.getOtherMaxConcurrencyUnsafe(gid),
				WorkerProxyURL:     m.getOtherWorkerProxyURLUnsafe(gid),
				WorkerProxyEnabled: m.isOtherWorkerProxyEnabledUnsafe(gid),
			}
			if cr := m.otherCooldownRules[gid]; cr != nil {
				cp := *cr
				gi.Cooldown = &cp
			}
			if gi.LbMode == "" {
				gi.LbMode = "round-robin"
			}
			groupMap[gid] = gi
			order = append(order, gid)
		}
		gi.AccountCount++
		if a.Enabled {
			gi.EnabledCount++
		}
	}
	out := make([]OtherGroupInfo, 0, len(order))
	for _, gid := range order {
		out = append(out, *groupMap[gid])
	}
	return out
}

// GetEnabledOtherAccounts 返回某组下所有已启用且配置有效的 Other 账号(不受 CooldownUntil 过滤)。
// 专供模型列表拉取等不消耗 Token 的只读探针接口使用,与 GetEnabledNvidiaAccounts 同口径。
func (m *Manager) GetEnabledOtherAccounts(groupID string) []*Account {
	gid := strings.ToLower(strings.TrimSpace(groupID))
	m.RLock()
	defer m.RUnlock()
	var result []*Account
	for _, acc := range m.accounts {
		if acc != nil && acc.Provider == otherProvider && strings.TrimSpace(acc.GroupID) == gid &&
			acc.Enabled && strings.TrimSpace(acc.BaseURL) != "" {
			result = append(result, acc)
		}
	}
	return result
}

// IsOtherAvailable 供负载均衡调用的 Other 账号可用谓词。
// Other 号池支持本地免鉴权大模型,允许 AccessToken 为空;仅要求 Provider 匹配、启用且配了 BaseURL。
func IsOtherAvailable(a *Account) bool {
	return a != nil && a.Provider == otherProvider && a.Enabled && strings.TrimSpace(a.BaseURL) != ""
}

// ============ 组级 LB 模式 ============

// GetOtherLBMode 返回某组 LB 算法,空组回退默认 round-robin。
func (m *Manager) GetOtherLBMode(groupID string) string {
	gid := strings.ToLower(strings.TrimSpace(groupID))
	m.RLock()
	defer m.RUnlock()
	if m.otherLBModes == nil {
		return "round-robin"
	}
	if v, ok := m.otherLBModes[gid]; ok && v != "" {
		return v
	}
	return "round-robin"
}

// SetOtherLBMode 设置某组 LB 算法并持久化到 accounts_pool.json(经 poolConfigOnDisk.OtherLBModes)。
func (m *Manager) SetOtherLBMode(groupID, mode string) {
	gid := strings.ToLower(strings.TrimSpace(groupID))
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = "round-robin"
	}
	m.Lock()
	if m.otherLBModes == nil {
		m.otherLBModes = make(map[string]string)
	}
	m.otherLBModes[gid] = mode
	m.Unlock()
	_ = m.SaveAccountsFor(true, poolPartKind)
}

// GetOtherGroupFormats 返回某组首个启用账号的 Formats,供中继转发层决定上游端点与协议转译方向。
// 组内无可用账号时返回 nil。
func (m *Manager) GetOtherGroupFormats(groupID string) []string {
	gid := strings.ToLower(strings.TrimSpace(groupID))
	m.RLock()
	defer m.RUnlock()
	for _, acc := range m.accounts {
		if acc != nil && acc.Provider == otherProvider && strings.TrimSpace(acc.GroupID) == gid &&
			acc.Enabled && len(acc.Formats) > 0 {
			return append([]string{}, acc.Formats...)
		}
	}
	return nil
}

// ============ 组级 Cloudflare Worker 出口代理配置 ============

// GetOtherWorkerProxyURL 返回某组 Cloudflare Worker 出口代理 URL。未配置返回空串。
func (m *Manager) GetOtherWorkerProxyURL(groupID string) string {
	gid := strings.ToLower(strings.TrimSpace(groupID))
	m.RLock()
	defer m.RUnlock()
	return m.getOtherWorkerProxyURLUnsafe(gid)
}

// getOtherWorkerProxyURLUnsafe 是 GetOtherWorkerProxyURL 的无锁内联版,供 GetOtherGroups
// 在已持 RLock 的临界区内直接调用,避免递归加锁死锁。
func (m *Manager) getOtherWorkerProxyURLUnsafe(gid string) string {
	if m.otherWorkerProxyURLs == nil {
		return ""
	}
	return strings.TrimSpace(m.otherWorkerProxyURLs[gid])
}

// SetOtherWorkerProxyURL 设置某组 Cloudflare Worker 出口代理 URL 并持久化到 accounts_pool.json。
func (m *Manager) SetOtherWorkerProxyURL(groupID, url string) error {
	gid := strings.ToLower(strings.TrimSpace(groupID))
	m.Lock()
	if m.otherWorkerProxyURLs == nil {
		m.otherWorkerProxyURLs = make(map[string]string)
	}
	m.otherWorkerProxyURLs[gid] = strings.TrimSpace(url)
	m.Unlock()
	return m.SaveAccountsFor(true, poolPartKind)
}

// IsOtherWorkerProxyEnabled 返回某组是否启用了 Cloudflare Worker 出口代理。
// 启用 = true 且 URL 非空(与 NVIDIA IsNvidiaWorkerProxyEnabled 同口径)。
func (m *Manager) IsOtherWorkerProxyEnabled(groupID string) bool {
	gid := strings.ToLower(strings.TrimSpace(groupID))
	m.RLock()
	defer m.RUnlock()
	return m.isOtherWorkerProxyEnabledUnsafe(gid)
}

// isOtherWorkerProxyEnabledUnsafe 是 IsOtherWorkerProxyEnabled 的无锁内联版,供 GetOtherGroups
// 在已持 RLock 的临界区内直接调用。
func (m *Manager) isOtherWorkerProxyEnabledUnsafe(gid string) bool {
	if m.otherWorkerProxyEnabled == nil {
		return false
	}
	return m.otherWorkerProxyEnabled[gid] && m.getOtherWorkerProxyURLUnsafe(gid) != ""
}

// SetOtherWorkerProxyEnabled 设置某组是否启用 Cloudflare Worker 出口代理并持久化到 accounts_pool.json。
func (m *Manager) SetOtherWorkerProxyEnabled(groupID string, enabled bool) error {
	gid := strings.ToLower(strings.TrimSpace(groupID))
	m.Lock()
	if m.otherWorkerProxyEnabled == nil {
		m.otherWorkerProxyEnabled = make(map[string]bool)
	}
	m.otherWorkerProxyEnabled[gid] = enabled
	m.Unlock()
	return m.SaveAccountsFor(true, poolPartKind)
}

// ============ 组级自定义冷却策略(远端状态码 → 冷却) ============

// DefaultOtherCooldownSecs 是组级自定义冷却时长缺省值:启用规则但未填时长时回退 60s。
const DefaultOtherCooldownSecs = 60

// maxOtherCooldownSecs 是冷却时长入参上限(7 天),防手滑填 999999 把账号冻到天荒地老。
const maxOtherCooldownSecs = 7 * 24 * 3600

// OtherCooldownRule 是 Other 号池单个上游组的自定义冷却策略(组级一份,存 accounts_pool.json)。
//
// 语义:该组账号向上游请求失败且远端返回 StatusCodes 中的状态码时,把该账号按 CooldownSecs 写入
// 冷却(冷却键为 "other" 类别,选号热路径 GetAvailableAccountsForChannelAndGroup 原生过滤,零改动)。
//   - Enabled=false 或 StatusCodes 为空 → 该组永不因远端错误写冷却(与历史行为一致:仅换号不冷却);
//   - Models 为空 → 任意模型失败都触发;非空 → 仅入站/上游模型名命中(大小写不敏感精确匹配,
//     或 trailing-* 前缀匹配)才触发,未命中模型仍只换号不冷却;
//   - 该规则只影响「是否写冷却/冷却多久」,换号重试行为不受影响(仍按既有链路换下一账号)。
type OtherCooldownRule struct {
	// Enabled 是否启用该组自定义冷却。
	Enabled bool `json:"enabled"`
	// StatusCodes 触发冷却的远端 HTTP 状态码集合(如 429/401/403/402/500..599),合法域 [100,599]。
	StatusCodes []int `json:"statusCodes,omitempty"`
	// CooldownSecs 冷却时长(秒),[1,604800];0/负数在 Set 时规整为 DefaultOtherCooldownSecs(60)。
	CooldownSecs int `json:"cooldownSecs,omitempty"`
	// Models 模型白名单(可选):空=全部模型;非空=仅命中模型触发冷却。支持 trailing-* 前缀通配。
	Models []string `json:"models,omitempty"`
}

// normalizeOtherCooldownRule 规整冷却规则:状态码去重/排序/钳合法域,时长钳正并回退默认,
// 模型去空格/去重(大小写不敏感,保留首个原始大小写)。返回 nil 表示规则为空(等价未启用)。
func normalizeOtherCooldownRule(rule *OtherCooldownRule) *OtherCooldownRule {
	if rule == nil {
		return nil
	}
	out := &OtherCooldownRule{Enabled: rule.Enabled, CooldownSecs: rule.CooldownSecs}
	codeSeen := make(map[int]bool, len(rule.StatusCodes))
	for _, c := range rule.StatusCodes {
		if c < 100 || c > 599 || codeSeen[c] {
			continue
		}
		codeSeen[c] = true
		out.StatusCodes = append(out.StatusCodes, c)
	}
	sort.Ints(out.StatusCodes)
	if out.CooldownSecs <= 0 {
		out.CooldownSecs = DefaultOtherCooldownSecs
	}
	if out.CooldownSecs > maxOtherCooldownSecs {
		out.CooldownSecs = maxOtherCooldownSecs
	}
	modelSeen := make(map[string]bool, len(rule.Models))
	for _, mm := range rule.Models {
		t := strings.TrimSpace(mm)
		if t == "" {
			continue
		}
		k := strings.ToLower(t)
		if modelSeen[k] {
			continue
		}
		modelSeen[k] = true
		out.Models = append(out.Models, t)
	}
	if len(out.StatusCodes) == 0 {
		// 无状态码的规则永远不可能触发,视作空规则(仍保留 Enabled 标记供前端回显,不落码)。
		out.Models = nil
		out.StatusCodes = nil
		return out
	}
	return out
}

// otherCooldownRuleMatchesModel 判定模型是否命中规则白名单:白名单空=全放行;
// 否则大小写不敏感精确匹配或 trailing-* 前缀匹配任一白名单项。
func otherCooldownRuleMatchesModel(rule *OtherCooldownRule, models []string) bool {
	if len(rule.Models) == 0 {
		return true
	}
	for _, m := range models {
		t := strings.ToLower(strings.TrimSpace(m))
		if t == "" {
			continue
		}
		for _, pat := range rule.Models {
			p := strings.ToLower(pat)
			if strings.HasSuffix(p, "*") {
				if strings.HasPrefix(t, strings.TrimSuffix(p, "*")) {
					return true
				}
				continue
			}
			if t == p {
				return true
			}
		}
	}
	return false
}

// GetOtherCooldownRule 返回某组自定义冷却规则(未配置返回零值规则 Enabled=false)。
func (m *Manager) GetOtherCooldownRule(groupID string) OtherCooldownRule {
	gid := strings.ToLower(strings.TrimSpace(groupID))
	m.RLock()
	defer m.RUnlock()
	if m.otherCooldownRules == nil {
		return OtherCooldownRule{}
	}
	if r := m.otherCooldownRules[gid]; r != nil {
		return *r
	}
	return OtherCooldownRule{}
}

// SetOtherCooldownRule 设置某组自定义冷却规则并持久化到 accounts_pool.json。
// 入参先经 normalizeOtherCooldownRule 规整(非法状态码剔除、时长回退默认、模型去重),
// StatusCodes 为空且 Enabled=false 时清除该组规则。返回规整后的规则供 IPC 回显/日志。
func (m *Manager) SetOtherCooldownRule(groupID string, rule OtherCooldownRule) OtherCooldownRule {
	gid := strings.ToLower(strings.TrimSpace(groupID))
	if gid == "" {
		return OtherCooldownRule{}
	}
	nr := normalizeOtherCooldownRule(&rule)
	m.Lock()
	if m.otherCooldownRules == nil {
		m.otherCooldownRules = make(map[string]*OtherCooldownRule)
	}
	if nr == nil || (!nr.Enabled && len(nr.StatusCodes) == 0 && len(nr.Models) == 0) {
		delete(m.otherCooldownRules, gid)
		m.Unlock()
		return OtherCooldownRule{}
	}
	m.otherCooldownRules[gid] = nr
	snapshot := *nr
	m.Unlock()
	_ = m.SaveAccountsFor(true, poolPartKind)
	return snapshot
}

// GetOtherCooldownDurationMs 是转发热路径的冷却裁决:该组该状态码该模型应写多长的账号冷却(ms)。
// 0 = 不冷却(未配置/未启用/状态码未命中/模型白名单未命中)。models 可传多个候选
// (入站模型名与上游模型名),任一命中白名单即算命中。
func (m *Manager) GetOtherCooldownDurationMs(groupID string, statusCode int, models ...string) int64 {
	gid := strings.ToLower(strings.TrimSpace(groupID))
	m.RLock()
	defer m.RUnlock()
	if m.otherCooldownRules == nil {
		return 0
	}
	r := m.otherCooldownRules[gid]
	if r == nil || !r.Enabled || len(r.StatusCodes) == 0 {
		return 0
	}
	hit := false
	for _, c := range r.StatusCodes {
		if c == statusCode {
			hit = true
			break
		}
	}
	if !hit {
		return 0
	}
	if !otherCooldownRuleMatchesModel(r, models) {
		return 0
	}
	return int64(r.CooldownSecs) * 1000
}
