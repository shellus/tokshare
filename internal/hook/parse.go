// Package hook 负责解析 CLI/Claude statusLine stdin 载荷和 App 插件响应，
// 并以仅含配额、账号、会话 ID 的脱敏格式写入和消费本地 spool。
package hook

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"tokshare/internal/collect"
	"tokshare/internal/model"
)

const defaultAnthropicBaseURL = "https://api.anthropic.com"

// Record 是落入本地 spool 的脱敏记录。
// 隐私约束：绝不保留工作目录、会话标题、文件路径、对话内容或完整 API KEY。
type Record struct {
	Client       model.Client        `json:"client"`
	At           int64               `json:"at"`
	SessionID    string              `json:"session_id,omitempty"`
	Account      *model.Account      `json:"account,omitempty"`
	Observations []model.Observation `json:"observations,omitempty"`
}

// ToBatch 将一组 spool 记录转换为 agent 消费的 collect.Batch。
func ToBatch(recs []*Record, parseErrors int) collect.Batch {
	batch := collect.Batch{ParseErrors: parseErrors}
	for _, r := range recs {
		if r == nil {
			continue
		}
		if r.Account != nil && r.Account.Key != "" {
			if r.SessionID != "" {
				batch.Sessions = append(batch.Sessions, collect.SessionAccount{
					Client:    r.Client,
					SessionID: r.SessionID,
					At:        r.At,
					Account:   *r.Account,
				})
			} else {
				batch.Accounts = append(batch.Accounts, collect.ClientAccount{
					Client:  r.Client,
					At:      r.At,
					Account: *r.Account,
				})
			}
		}
		for _, obs := range r.Observations {
			var accCopy *model.Account
			if r.Account != nil {
				c := *r.Account
				accCopy = &c
				if obs.AccountRef == "" {
					obs.AccountRef = c.Key
				}
			}
			batch.Observations = append(batch.Observations, collect.RawObservation{
				Obs:       obs,
				SessionID: r.SessionID,
				Account:   accCopy,
			})
		}
	}
	return batch
}

// ParseStatusLine 按客户端类型解析 statusLine stdin JSON；client 为空时根据载荷自动识别。
func ParseStatusLine(client model.Client, stdin []byte, getenv func(string) string, now int64) (*Record, error) {
	if client == "" {
		var probe struct {
			Product string          `json:"product"`
			Quota   json.RawMessage `json:"quota"`
		}
		if err := json.Unmarshal(stdin, &probe); err != nil {
			return nil, err
		}
		if strings.EqualFold(probe.Product, "antigravity") || len(probe.Quota) > 0 {
			client = model.ClientAntigravityCLI
		} else {
			client = model.ClientClaudeCode
		}
	}
	switch client {
	case model.ClientAntigravityCLI:
		return ParseAntigravityStatusLine(stdin, now)
	case model.ClientClaudeCode:
		return ParseClaudeStatusLine(stdin, getenv, now)
	default:
		return nil, fmt.Errorf("不支持的 statusLine 客户端: %s", client)
	}
}

type agyStatusLinePayload struct {
	ConversationID string                      `json:"conversation_id"`
	SessionID      string                      `json:"session_id"`
	Email          string                      `json:"email"`
	PlanTier       string                      `json:"plan_tier"`
	Quota          map[string]agyQuotaPoolInfo `json:"quota"`
}

type agyQuotaPoolInfo struct {
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         string   `json:"reset_time"`
	ResetInSeconds    int64    `json:"reset_in_seconds"`
	Disabled          bool     `json:"disabled"`
}

// ParseAntigravityStatusLine 解析 Antigravity CLI statusLine stdin JSON。
// 载荷不含账号也不含有效配额时返回 (nil, nil)（如启动 authenticating 阶段）。
func ParseAntigravityStatusLine(stdin []byte, now int64) (*Record, error) {
	var p agyStatusLinePayload
	if err := json.Unmarshal(stdin, &p); err != nil {
		return nil, err
	}
	sid := strings.TrimSpace(p.ConversationID)
	if sid == "" {
		sid = strings.TrimSpace(p.SessionID)
	}
	planTier := strings.TrimSpace(p.PlanTier)

	var acc *model.Account
	if email := strings.TrimSpace(p.Email); email != "" {
		a := model.LoginAccount(model.ProviderGoogle, email, "")
		a.PlanTier = planTier
		acc = &a
	}

	var obs []model.Observation
	if len(p.Quota) > 0 {
		pools := make([]string, 0, len(p.Quota))
		for k := range p.Quota {
			pools = append(pools, k)
		}
		sort.Strings(pools)
		accKey := ""
		if acc != nil {
			accKey = acc.Key
		}
		for _, pool := range pools {
			q := p.Quota[pool]
			if q.RemainingFraction == nil {
				continue
			}
			resetAt := parseRFC3339Millis(q.ResetTime)
			if resetAt == 0 && q.ResetInSeconds > 0 {
				resetAt = now + q.ResetInSeconds*1000
			}
			used := clampTinyNoise(1.0 - *q.RemainingFraction)
			obs = append(obs, model.Observation{
				AccountRef:   accKey,
				QuotaPool:    pool,
				UsedFraction: used,
				ResetAt:      resetAt,
				ObservedAt:   now,
				Client:       model.ClientAntigravityCLI,
				Disabled:     q.Disabled,
				PlanTier:     planTier,
			})
		}
	}

	if acc == nil && len(obs) == 0 {
		return nil, nil
	}
	return &Record{
		Client:       model.ClientAntigravityCLI,
		At:           now,
		SessionID:    sid,
		Account:      acc,
		Observations: obs,
	}, nil
}

type claudeStatusLinePayload struct {
	SessionID  string            `json:"session_id"`
	RateLimits *claudeRateLimits `json:"rate_limits"`
}

type claudeRateLimits struct {
	FiveHour *claudeWindow `json:"five_hour"`
	SevenDay *claudeWindow `json:"seven_day"`
}

type claudeWindow struct {
	UsedPercentage *float64 `json:"used_percentage"`
	ResetsAt       int64    `json:"resets_at"`
}

// ClaudeAPIAccountFromEnv 从环境变量就地生成脱敏后的 Anthropic API 账号；非 API 模式返回 nil。
func ClaudeAPIAccountFromEnv(getenv func(string) string) *model.Account {
	if getenv == nil {
		getenv = os.Getenv
	}
	rawKey := firstNonEmpty(getenv("ANTHROPIC_API_KEY"), getenv("ANTHROPIC_AUTH_TOKEN"))
	rawBase := strings.TrimSpace(getenv("ANTHROPIC_BASE_URL"))
	if rawKey == "" && rawBase == "" {
		return nil
	}
	base := model.NormalizeBaseURL(rawBase)
	if base == "" {
		if rawKey == "" {
			return nil
		}
		base = defaultAnthropicBaseURL
	}
	a := model.APIAccount(model.ProviderAnthropic, base, rawKey)
	return &a
}

// ParseClaudeStatusLine 解析 Claude Code statusLine stdin JSON，并按当前进程环境变量就地计算 API 脱敏账号。
func ParseClaudeStatusLine(stdin []byte, getenv func(string) string, now int64) (*Record, error) {
	var p claudeStatusLinePayload
	if err := json.Unmarshal(stdin, &p); err != nil {
		return nil, err
	}
	sid := strings.TrimSpace(p.SessionID)
	acc := ClaudeAPIAccountFromEnv(getenv)
	accKey := ""
	if acc != nil {
		accKey = acc.Key
	}

	var obs []model.Observation
	if p.RateLimits != nil {
		if w := p.RateLimits.FiveHour; w != nil && w.UsedPercentage != nil {
			obs = append(obs, model.Observation{
				AccountRef:   accKey,
				QuotaPool:    "five_hour",
				UsedFraction: *w.UsedPercentage / 100.0,
				ResetAt:      epochToMillis(w.ResetsAt),
				WindowMin:    300,
				ObservedAt:   now,
				Client:       model.ClientClaudeCode,
			})
		}
		if w := p.RateLimits.SevenDay; w != nil && w.UsedPercentage != nil {
			obs = append(obs, model.Observation{
				AccountRef:   accKey,
				QuotaPool:    "seven_day",
				UsedFraction: *w.UsedPercentage / 100.0,
				ResetAt:      epochToMillis(w.ResetsAt),
				WindowMin:    10080,
				ObservedAt:   now,
				Client:       model.ClientClaudeCode,
			})
		}
	}

	if acc == nil && len(obs) == 0 {
		return nil, nil
	}
	return &Record{
		Client:       model.ClientClaudeCode,
		At:           now,
		SessionID:    sid,
		Account:      acc,
		Observations: obs,
	}, nil
}

type appPluginPayload struct {
	Email      string `json:"email"`
	UserStatus *struct {
		Email    string `json:"email"`
		PlanInfo *struct {
			PlanName  string `json:"planName"`
			TeamsTier string `json:"teamsTier"`
		} `json:"planInfo"`
		PlanStatus *struct {
			PlanInfo *struct {
				PlanName  string `json:"planName"`
				TeamsTier string `json:"teamsTier"`
			} `json:"planInfo"`
		} `json:"planStatus"`
		UserTier *struct {
			Name string `json:"name"`
		} `json:"userTier"`
		CascadeModelConfigData *struct {
			ClientModelConfigs []struct {
				Label     string `json:"label"`
				Model     string `json:"model"`
				QuotaInfo *struct {
					RemainingFraction *float64 `json:"remainingFraction"`
					ResetTime         string   `json:"resetTime"`
				} `json:"quotaInfo"`
			} `json:"clientModelConfigs"`
		} `json:"cascadeModelConfigData"`
	} `json:"userStatus"`
	// Groups 为早期平铺结构（groups[] 直接带 bucketId）；当前 App 返回 response.groups[].buckets[]。
	Groups   []appQuotaBucket `json:"groups"`
	Response *struct {
		Groups []struct {
			Buckets []appQuotaBucket `json:"buckets"`
		} `json:"groups"`
	} `json:"response"`
}

type appQuotaBucket struct {
	BucketID          string   `json:"bucketId"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remainingFraction"`
	ResetTime         string   `json:"resetTime"`
}

// quotaBuckets 汇总两种结构中的全部分组池。
func (p *appPluginPayload) quotaBuckets() []appQuotaBucket {
	out := append([]appQuotaBucket(nil), p.Groups...)
	if p.Response != nil {
		for _, g := range p.Response.Groups {
			out = append(out, g.Buckets...)
		}
	}
	return out
}

// AppQuotaBuckets 返回额度接口响应中的分组池名与窗口原值，仅供诊断核对池名，不含额度数值与账号。
func AppQuotaBuckets(body []byte, limit int) []string {
	var p appPluginPayload
	if json.Unmarshal(body, &p) != nil {
		return nil
	}
	var out []string
	for _, b := range p.quotaBuckets() {
		if len(out) >= limit {
			break
		}
		s := truncateDiagText(strings.TrimSpace(b.BucketID))
		if w := strings.TrimSpace(b.Window); w != "" {
			s += " window=" + truncateDiagText(w)
		}
		out = append(out, s)
	}
	return out
}

// ParseAppPluginResponse 解析 Antigravity App 插件从本机 GetUserStatus 或 RetrieveUserQuotaSummary 得到的响应。
//
// 配额池与周期策略：
//   - GetUserStatus 的 clientModelConfigs[].quotaInfo 仅按单个模型返回 remainingFraction/resetTime，
//     既无窗口长度字段（无法可靠区分 5h 与 7d，也不能从 resetTime-now 推断，因 7d 临近重置时同样 <=5h），
//     也无法与 CLI 的分组池名（gemini-5h/gemini-weekly/3p-5h/3p-weekly）安全归并；
//     为避免误建按模型的“未知窗口”或重复周期，此处只提取账号（email/planTier），不产出单模型配额观测。
//   - RetrieveUserQuotaSummary 的 response.groups[].buckets[]（早期为平铺的 groups[]）携带分组 bucketId 与 window 字段；
//     仅当 bucketId 非空且窗口长度可明确判定（window 字段解析出有效分钟数，或 bucketId 本身含 5h/weekly 等窗口标识）
//     时才产出观测，池名直接取 bucketId（与 CLI 池名保持同一命名空间），无法确定窗口的一律丢弃。
func ParseAppPluginResponse(body []byte, now int64) (*Record, error) {
	var p appPluginPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, err
	}
	email := strings.TrimSpace(p.Email)
	planTier := ""
	if p.UserStatus != nil {
		if email == "" {
			email = strings.TrimSpace(p.UserStatus.Email)
		}
		if p.UserStatus.PlanInfo != nil {
			planTier = firstNonEmpty(p.UserStatus.PlanInfo.PlanName, p.UserStatus.PlanInfo.TeamsTier)
		}
		if planTier == "" && p.UserStatus.PlanStatus != nil && p.UserStatus.PlanStatus.PlanInfo != nil {
			planTier = firstNonEmpty(p.UserStatus.PlanStatus.PlanInfo.PlanName, p.UserStatus.PlanStatus.PlanInfo.TeamsTier)
		}
		if planTier == "" && p.UserStatus.UserTier != nil {
			planTier = strings.TrimSpace(p.UserStatus.UserTier.Name)
		}
	}
	var acc *model.Account
	accKey := ""
	if email != "" {
		a := model.LoginAccount(model.ProviderGoogle, email, "")
		a.PlanTier = planTier
		acc = &a
		accKey = a.Key
	}

	var obs []model.Observation
	// GetUserStatus.clientModelConfigs[].quotaInfo 不产出观测，理由见函数注释。
	for _, g := range p.quotaBuckets() {
		if g.RemainingFraction == nil {
			continue
		}
		pool := strings.TrimSpace(g.BucketID)
		if pool == "" {
			continue
		}
		winMin := parseWindowLabel(g.Window)
		if winMin == 0 {
			winMin = inferWindowFromBucketID(pool)
		}
		if winMin == 0 {
			// 无法确定对应 5h 还是 7d 窗口，丢弃以免误建“未知窗口”周期
			continue
		}
		obs = append(obs, model.Observation{
			AccountRef:   accKey,
			QuotaPool:    pool,
			UsedFraction: clampTinyNoise(1.0 - *g.RemainingFraction),
			ResetAt:      parseRFC3339Millis(g.ResetTime),
			WindowMin:    winMin,
			ObservedAt:   now,
			Client:       model.ClientAntigravityApp,
			PlanTier:     planTier,
		})
	}

	if acc == nil && len(obs) == 0 {
		return nil, nil
	}
	return &Record{
		Client:       model.ClientAntigravityApp,
		At:           now,
		Account:      acc,
		Observations: obs,
	}, nil
}

func parseRFC3339Millis(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.UTC().UnixMilli()
}

func epochToMillis(v int64) int64 {
	if v <= 0 {
		return 0
	}
	if v >= 1_000_000_000_000 {
		return v
	}
	return v * 1000
}

// parseWindowLabel 识别窗口标签：5h/7d/weekly 等简写、FIVE_HOUR/WEEKLY 等枚举名、18000s/604800s 等时长；其余返回 0。
func parseWindowLabel(w string) int {
	l := strings.ToLower(strings.TrimSpace(w))
	switch l {
	case "5h", "five_hour", "5_hour":
		return 300
	case "7d", "weekly", "seven_day", "7_day":
		return 10080
	case "":
		return 0
	}
	if d, err := time.ParseDuration(l); err == nil {
		switch d {
		case 5 * time.Hour:
			return 300
		case 7 * 24 * time.Hour:
			return 10080
		}
		return 0
	}
	if strings.Contains(l, "five_hour") || strings.Contains(l, "fivehour") || strings.HasSuffix(l, "_5h") {
		return 300
	}
	if strings.Contains(l, "weekly") || strings.Contains(l, "seven_day") || strings.Contains(l, "sevenday") || strings.HasSuffix(l, "_7d") {
		return 10080
	}
	return 0
}

func inferWindowFromBucketID(bucketID string) int {
	lower := strings.ToLower(strings.TrimSpace(bucketID))
	for _, tok := range strings.FieldsFunc(lower, func(r rune) bool {
		return r == '-' || r == '_' || r == '/' || r == ':' || r == ' ' || r == '.'
	}) {
		if w := parseWindowLabel(tok); w > 0 {
			return w
		}
	}
	return 0
}

func clampTinyNoise(v float64) float64 {
	if v < 0 && v > -1e-9 {
		return 0
	}
	if v > 1 && v < 1+1e-9 {
		return 1
	}
	return v
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
