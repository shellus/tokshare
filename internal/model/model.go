// Package model 定义采集端与服务端共用的统一事件、账号与配额观测。
package model

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Client 是产生用量的工具。
type Client string

const (
	ClientAntigravityCLI Client = "antigravity-cli"
	ClientAntigravityApp Client = "antigravity-app"
	ClientCodex          Client = "codex"
	ClientClaudeCode     Client = "claude-code"
)

// Clients 列出 v1 支持的全部客户端。
var Clients = []Client{ClientAntigravityCLI, ClientAntigravityApp, ClientCodex, ClientClaudeCode}

// Provider 返回客户端对应的模型/额度提供方；未知客户端返回空字符串。
func (c Client) Provider() Provider {
	switch c {
	case ClientAntigravityCLI, ClientAntigravityApp:
		return ProviderGoogle
	case ClientCodex:
		return ProviderOpenAI
	case ClientClaudeCode:
		return ProviderAnthropic
	default:
		return ""
	}
}

// SupportsAPI 报告该客户端是否支持 API 类账号。
func (c Client) SupportsAPI() bool {
	switch c {
	case ClientCodex, ClientClaudeCode:
		return true
	default:
		return false
	}
}

// AcceptsAccount 报告给定提供方与账号类型是否可归属于该客户端：
// 提供方须与客户端厂商一致；若账号为 API 类型，则该客户端须支持 API 模式。
func (c Client) AcceptsAccount(p Provider, k AccountKind) bool {
	want := c.Provider()
	if want == "" || want != p {
		return false
	}
	if k == AccountAPI && !c.SupportsAPI() {
		return false
	}
	return k == AccountLogin || k == AccountAPI
}

// Confidence 是账号归属可信度。
type Confidence string

const (
	ConfidenceUnknown  Confidence = "unknown"
	ConfidenceInferred Confidence = "inferred"
	ConfidenceManual   Confidence = "manual"
	ConfidenceExact    Confidence = "exact"
)

// Rank 用于归属提升比较：unknown < manual < inferred < exact。
// manual 只作用于 unknown，采集到的 inferred/exact 会覆盖它。
func (c Confidence) Rank() int {
	switch c {
	case ConfidenceManual:
		return 1
	case ConfidenceInferred:
		return 2
	case ConfidenceExact:
		return 3
	}
	return 0
}

// AccountKind 区分登录账号与 API 后端。
type AccountKind string

const (
	AccountLogin AccountKind = "login"
	AccountAPI   AccountKind = "api"
)

// Provider 是额度提供方。
type Provider string

const (
	ProviderGoogle    Provider = "google"
	ProviderOpenAI    Provider = "openai"
	ProviderAnthropic Provider = "anthropic"
)

// Account 是脱敏后的账号。Key 是唯一标识，Label 用于显示。
type Account struct {
	Key      string      `json:"key"`
	Provider Provider    `json:"provider"`
	Kind     AccountKind `json:"kind"`
	Label    string      `json:"label"`
	PlanTier string      `json:"plan_tier,omitempty"`
}

// LoginAccount 生成登录账号：提供方 + 邮箱 + 工作空间/组织 ID。
func LoginAccount(p Provider, email, workspaceID string) Account {
	email = strings.ToLower(strings.TrimSpace(email))
	return Account{
		Key:      strings.Join([]string{"login", string(p), email, workspaceID}, "|"),
		Provider: p, Kind: AccountLogin, Label: email,
	}
}

// APIAccount 生成 API 账号。baseURL 必须已经 NormalizeBaseURL；apiKey 为空表示 KEY 不可见。
func APIAccount(p Provider, baseURL, apiKey string) Account {
	masked := MaskAPIKey(apiKey)
	label := baseURL
	if masked != "" {
		label += " " + masked
	}
	return Account{
		Key:      strings.Join([]string{"api", baseURL, masked}, "|"),
		Provider: p, Kind: AccountAPI, Label: label,
	}
}

// MaskAPIKey 返回“前 4 位 + SHA-256 前 8 位十六进制”；短于 12 位只返回哈希。
// 这是 API KEY 离开采集器的唯一允许形式。
func MaskAPIKey(key string) string {
	if key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	h := hex.EncodeToString(sum[:])[:8]
	if len(key) < 12 {
		return h
	}
	return key[:4] + "-" + h
}

// SessionHash 返回会话 ID 的短哈希，事件只携带它。
func SessionHash(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])[:16]
}

// Tokens 的各分量互斥；Reasoning 已含于 Output，仅展示。
type Tokens struct {
	Input        int64 `json:"input"`
	CacheRead    int64 `json:"cache_read"`
	CacheWrite5m int64 `json:"cache_write_5m"`
	CacheWrite1h int64 `json:"cache_write_1h"`
	Output       int64 `json:"output"`
	Reasoning    int64 `json:"reasoning"`
}

// Total 是互斥分量合计，不含 Reasoning。对账与展示都用它。
func (t Tokens) Total() int64 {
	return t.Input + t.CacheRead + t.CacheWrite5m + t.CacheWrite1h + t.Output
}

// Max 在两条同 event_id、同 parser_version 的记录间整条取舍，与到达顺序无关：
// 优先取 Total 较大的一条；相等取 Output 较大的一条；仍相等按固定字段次序比较。
func (t Tokens) Max(o Tokens) Tokens {
	if compareTokens(o, t) > 0 {
		return o
	}
	return t
}

func compareTokens(a, b Tokens) int {
	if d := cmp.Compare(a.Total(), b.Total()); d != 0 {
		return d
	}
	if d := cmp.Compare(a.Output, b.Output); d != 0 {
		return d
	}
	if d := cmp.Compare(a.CacheRead, b.CacheRead); d != 0 {
		return d
	}
	if d := cmp.Compare(a.CacheWrite1h, b.CacheWrite1h); d != 0 {
		return d
	}
	if d := cmp.Compare(a.CacheWrite5m, b.CacheWrite5m); d != 0 {
		return d
	}
	if d := cmp.Compare(a.Input, b.Input); d != 0 {
		return d
	}
	return cmp.Compare(a.Reasoning, b.Reasoning)
}

// Event 是统一用量事件。时间为 UTC 毫秒。
type Event struct {
	EventID       string     `json:"event_id"`
	TS            int64      `json:"ts"`
	Client        Client     `json:"client"`
	ClientVersion string     `json:"client_version,omitempty"`
	ParserVersion int        `json:"parser_version"`
	ClockOffset   int64      `json:"clock_offset"` // 主机时钟 - 服务器时钟，毫秒；校正时间 = TS - ClockOffset
	Deleted       bool       `json:"deleted,omitempty"`
	AccountRef    string     `json:"account_ref,omitempty"` // Account.Key；未知为空
	Confidence    Confidence `json:"account_confidence"`
	Model         string     `json:"model"`
	ModelInferred bool       `json:"model_inferred,omitempty"` // CHECKPOINT 等归入最近模型
	Session       string     `json:"session,omitempty"`
	Tokens
}

// Observation 是一次官方配额观测。
type Observation struct {
	AccountRef   string  `json:"account_ref"`
	QuotaPool    string  `json:"quota_pool"` // 不透明池名
	UsedFraction float64 `json:"used_fraction"`
	ResetAt      int64   `json:"reset_at"`
	WindowMin    int     `json:"window_minutes,omitempty"` // 数据源未给出时为 0
	ObservedAt   int64   `json:"observed_at"`
	ClockOffset  int64   `json:"clock_offset"`
	Client       Client  `json:"client"`
	Disabled     bool    `json:"disabled,omitempty"`
	PlanTier     string  `json:"plan_tier,omitempty"`
}
