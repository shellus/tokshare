// Package cycles 实现周期归并、额度组归属、份额、K 校准、缺口、可疑区间、覆盖完整性与自然窗口计算（纯函数）。
// 不访问数据库，不读取系统时钟（当前时间由 Input.Now 传入）。
package cycles

import (
	"math"
	"strconv"
	"strings"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/pricing"
)

const (
	// ClockOffsetThresholdMs 是主机时钟校正阈值（architecture.md：超过 2 分钟才校正）。
	ClockOffsetThresholdMs int64 = 2 * 60 * 1000

	// OnlineThresholdMs 与 DelayedThresholdMs 定义主机在线状态（requirements.md：3 分钟内在线，3~10 分钟延迟，>10 分钟离线）。
	OnlineThresholdMs  int64 = 3 * 60 * 1000
	DelayedThresholdMs int64 = 10 * 60 * 1000

	// RetiredHostThresholdMs 是长期退役主机阈值（cycles.md：最后心跳早于周期起点 7 天以上不计入“离线后尚未补报”）。
	RetiredHostThresholdMs int64 = 7 * 24 * 60 * 60 * 1000

	// 归并容差（cycles.md：5h 池 5 分钟，7d 池 30 分钟）。
	Tolerance5hMs int64 = 5 * 60 * 1000
	Tolerance7dMs int64 = 30 * 60 * 1000

	// ConflictMinDurationMs 是冲突判定的持续时间下限（cycles.md：30 分钟）。
	ConflictMinDurationMs int64 = 30 * 60 * 1000

	// EarlyResetDropThreshold 是提前重置判定的同账号下降阈值（cycles.md：超过 5 个百分点）。
	EarlyResetDropThreshold = 0.05

	// EarlyResetConfirmDurationMs 是同 reset_at 下判定提前重置/补额的持续低位确认窗口（cycles.md：5 分钟）。
	EarlyResetConfirmDurationMs int64 = 5 * 60 * 1000

	// ExhaustedThreshold 是额度耗尽后用量分界线（cycles.md：used >= 99.5%）。
	ExhaustedThreshold = 0.995

	// K 校准常量（cycles.md）。
	KMinUsedFraction = 0.10
	KMinSamples      = 5
	KMaxSamples      = 20
	KPercentile      = 0.75
	GapNoiseRatio    = 0.10

	// 可疑区间常量（cycles.md）。
	SuspiciousMinDelta    = 0.02
	SuspiciousPadBeforeMs = 15 * 60 * 1000
	SuspiciousPadAfterMs  = 2 * 60 * 1000

	// 统计覆盖率常量（cycles.md）：已用不足 3% 不展示覆盖率；低于 80% 视为明显低于 100%。
	CoverageMinUsedFraction = 0.03
	CoverageLowThreshold    = 0.80

	CoverageStatusLow          = "low"
	CoverageStatusNormal       = "normal"
	CoverageStatusOver100      = "over_100"
	CoverageStatusUsedTooSmall = "used_too_small"

	UnknownWindowLabel     = "未知窗口"
	UnofficialLabel        = "非官方周期"
	FixedUnderreportCaveat = "若有人从始至终漏报固定比例，K 会被同比压低，未上报缺口 G 无法发现。"
)

// Mode 区分拼车池计算与个人空间计算。
type Mode string

const (
	ModePool     Mode = "pool"
	ModePersonal Mode = "personal"
)

// HostStatus 表示主机在线状态。
type HostStatus string

const (
	HostOnline  HostStatus = "online"
	HostDelayed HostStatus = "delayed"
	HostOffline HostStatus = "offline"
)

// CycleStatus 表示周期状态。
type CycleStatus string

const (
	StatusActive     CycleStatus = "active"
	StatusEnded      CycleStatus = "ended"
	StatusEarlyReset CycleStatus = "early_reset"
	StatusConflict   CycleStatus = "conflict"
)

// KStatus 表示周期中 K 校准的可用性。
type KStatus string

const (
	KStatusCalibrated          KStatus = "calibrated"
	KStatusInsufficientSamples KStatus = "insufficient_samples"
	KStatusUnavailable         KStatus = "unavailable"
)

// IncompleteReason 列出导致周期“覆盖不完整”的原因码。
type IncompleteReason string

const (
	IncompleteMemberJoined      IncompleteReason = "member_joined"
	IncompleteShareStarted      IncompleteReason = "share_started"
	IncompleteShareStopped      IncompleteReason = "share_stopped"
	IncompleteQuotaGroupChanged IncompleteReason = "quota_group_changed"
	IncompleteRejectedEvents    IncompleteReason = "rejected_events"
	IncompleteUnpricedModel     IncompleteReason = "unpriced_model"
	IncompleteHostOffline       IncompleteReason = "host_offline_unbackfilled"
	IncompleteMemberDestroyed   IncompleteReason = "member_destroyed"
	IncompleteConflict          IncompleteReason = "conflict"
)

// Member 表示池内成员。
type Member struct {
	UserID      string `json:"user_id"`
	Nickname    string `json:"nickname"`
	JoinedAt    int64  `json:"joined_at"`
	LeftAt      int64  `json:"left_at,omitempty"`
	DestroyedAt int64  `json:"destroyed_at,omitempty"`
}

// Host 表示一台客户端安装及其最新心跳状态。
type Host struct {
	HostID        string `json:"host_id"`
	UserID        string `json:"user_id"`
	Hostname      string `json:"hostname"`
	OS            string `json:"os,omitempty"`
	AgentVersion  string `json:"agent_version,omitempty"`
	FirstSeen     int64  `json:"first_seen,omitempty"`
	LastHeartbeat int64  `json:"last_heartbeat"`
	LastEventAt   int64  `json:"last_event_at,omitempty"`
	ClockOffset   int64  `json:"clock_offset,omitempty"`
	RejectedCount int64  `json:"rejected_count,omitempty"`
	Pending       int64  `json:"pending,omitempty"`
	Backfilling   bool   `json:"backfilling,omitempty"`
}

// Share 表示个人空间将某账号在 [ValidFrom, ValidTo) 内共享给拼车池。ValidTo==0 表示仍在共享。
type Share struct {
	UserID     string `json:"user_id"`
	AccountKey string `json:"account_key"`
	ValidFrom  int64  `json:"valid_from"`
	ValidTo    int64  `json:"valid_to,omitempty"`
}

// QuotaGroup 描述池管理员创建的额度组元数据。
type QuotaGroup struct {
	ID       string         `json:"id"`
	Provider model.Provider `json:"provider,omitempty"`
	Name     string         `json:"name"`
}

// GroupAssignment 描述账号在 [ValidFrom, ValidTo) 内归属的额度组。
// ValidFrom==0 表示自最早历史生效；ValidTo==0 表示持续有效。
type GroupAssignment struct {
	GroupID    string `json:"group_id"`
	AccountKey string `json:"account_key"`
	ValidFrom  int64  `json:"valid_from"`
	ValidTo    int64  `json:"valid_to,omitempty"`
}

// SharedEvent 是已通过 shares 过滤、附带归属主机与个人空间的统一事件。
type SharedEvent struct {
	model.Event
	UserID string `json:"user_id"`
	HostID string `json:"host_id"`
}

// SharedObservation 是已通过 shares 过滤、附带归属主机与个人空间的配额观测。
type SharedObservation struct {
	model.Observation
	UserID string `json:"user_id"`
	HostID string `json:"host_id"`
}

// RejectedEvent 记录带时间戳的被拒事件，用于精确判定受影响周期。
type RejectedEvent struct {
	HostID     string `json:"host_id"`
	UserID     string `json:"user_id,omitempty"`
	AccountKey string `json:"account_key,omitempty"`
	At         int64  `json:"at"`
}

// PoolRule 定义“模型 -> 额度池”的可配置映射规则（支持 * 通配，大小写不敏感）。
type PoolRule struct {
	Provider            model.Provider `json:"provider,omitempty"`
	Client              model.Client   `json:"client,omitempty"`
	ModelPattern        string         `json:"model_pattern"`
	ExcludeModelPattern string         `json:"exclude_model_pattern,omitempty"`
	PoolPattern         string         `json:"pool_pattern"`
}

// Input 是 Compute 的完整入参；所有时间均为 UTC 毫秒。
type Input struct {
	Now              int64               `json:"now"`
	TodayStart       int64               `json:"today_start,omitempty"`
	Mode             Mode                `json:"mode,omitempty"`
	Pricing          *pricing.Catalog    `json:"-"`
	PoolRules        []PoolRule          `json:"pool_rules,omitempty"`
	Members          []Member            `json:"members,omitempty"`
	Hosts            []Host              `json:"hosts,omitempty"`
	Shares           []Share             `json:"shares,omitempty"`
	QuotaGroups      []QuotaGroup        `json:"quota_groups,omitempty"`
	GroupAssignments []GroupAssignment   `json:"group_assignments,omitempty"`
	AccountTiers     map[string]string   `json:"account_tiers,omitempty"` // account_key -> 手动设置的参考档位 ID
	Events           []SharedEvent       `json:"events,omitempty"`
	Observations     []SharedObservation `json:"observations,omitempty"`
	RejectedEvents   []RejectedEvent     `json:"rejected_events,omitempty"`
}

// AccountUsage 表示某成员在单个账号上的用量明细（供周期页展开查看）。
// USD 为 API 列表价折算美元；仅当周期应用了模型额度权重时填充 QuotaUSD（按权重折算的额度等值美元）。
type AccountUsage struct {
	AccountKey    string       `json:"account_key"`
	Tokens        model.Tokens `json:"tokens"`
	USD           float64      `json:"usd"`
	QuotaUSD      float64      `json:"quota_usd,omitempty"`
	EventCount    int64        `json:"event_count"`
	UnpricedCount int64        `json:"unpriced_count,omitempty"`
}

// MemberUsage 表示某池成员在一个周期或自然窗口内的用量与份额。
// USD 为 API 列表价折算美元；Share 按额度等值美元（QuotaUSD，未加权时等于 USD）计算。
type MemberUsage struct {
	UserID        string         `json:"user_id"`
	Nickname      string         `json:"nickname"`
	Tokens        model.Tokens   `json:"tokens"`
	USD           float64        `json:"usd"`
	QuotaUSD      float64        `json:"quota_usd,omitempty"`
	Share         float64        `json:"share"`
	EventCount    int64          `json:"event_count"`
	UnpricedCount int64          `json:"unpriced_count,omitempty"`
	Accounts      []AccountUsage `json:"accounts,omitempty"`
}

// AppliedQuotaWeight 记录周期内实际生效的模型额度倍率（仅展示权重不为 1 的模型）。
type AppliedQuotaWeight struct {
	Model  string  `json:"model"`
	Weight float64 `json:"weight"`
}

// ModelUsage 汇总未匹配池或未定价模型的用量。
type ModelUsage struct {
	Model           string       `json:"model"`
	NormalizedModel string       `json:"normalized_model"`
	QuotaGroupID    string       `json:"quota_group_id,omitempty"`
	Tokens          model.Tokens `json:"tokens"`
	USD             float64      `json:"usd,omitempty"`
	EventCount      int64        `json:"event_count"`
}

// PostExhaustionUsage 单列官方额度达到 99.5% 之后到重置之间的用量（不计入份额）。
type PostExhaustionUsage struct {
	From       int64         `json:"from"`
	To         int64         `json:"to"`
	Tokens     model.Tokens  `json:"tokens"`
	USD        float64       `json:"usd"`
	EventCount int64         `json:"event_count"`
	Members    []MemberUsage `json:"members,omitempty"`
}

// ConflictObservation 展示产生冲突的各主机/账号各自给出的观测。
type ConflictObservation struct {
	AccountKey   string  `json:"account_key"`
	HostID       string  `json:"host_id"`
	UserID       string  `json:"user_id,omitempty"`
	ResetAt      int64   `json:"reset_at"`
	UsedFraction float64 `json:"used_fraction"`
	ObservedAt   int64   `json:"observed_at"`
}

// OfflineHostSummary 列出可疑区间内处于离线状态的主机。
type OfflineHostSummary struct {
	HostID        string `json:"host_id"`
	Hostname      string `json:"hostname"`
	UserID        string `json:"user_id"`
	Nickname      string `json:"nickname,omitempty"`
	LastHeartbeat int64  `json:"last_heartbeat"`
}

// SuspiciousInterval 表示一段“无人上报的消耗”。
type SuspiciousInterval struct {
	From         int64                `json:"from"`
	To           int64                `json:"to"`
	WindowFrom   int64                `json:"window_from"`
	WindowTo     int64                `json:"window_to"`
	FromUsed     float64              `json:"from_used"`
	ToUsed       float64              `json:"to_used"`
	DeltaUsed    float64              `json:"delta_used"`
	OfflineHosts []OfflineHostSummary `json:"offline_hosts,omitempty"`
}

// KCalibration 汇报每个 (额度组, 池) 当前档位的 K 校准结果。
type KCalibration struct {
	QuotaGroupID string  `json:"quota_group_id"`
	QuotaPool    string  `json:"quota_pool"`
	PlanTier     string  `json:"plan_tier,omitempty"`
	Status       KStatus `json:"status"`
	K            float64 `json:"k,omitempty"`
	SampleCount  int     `json:"sample_count"`
	WindowSize   int     `json:"window_size"`
}

// QuotaValue 表示周期的社区实测 API 等值美元参考与 tokshare 统计覆盖率。
// 仅在账号有确定档位且命中内置参考表时填充；无档位或无参考值时为 nil。
type QuotaValue struct {
	TierID          string                   `json:"tier_id"`
	TierLabel       string                   `json:"tier_label"`
	TierSource      string                   `json:"tier_source"` // "manual" / "auto"
	TotalUSD        float64                  `json:"total_usd"`
	UsedUSD         float64                  `json:"used_usd"`
	RangeMinUSD     float64                  `json:"range_min_usd,omitempty"`
	RangeMaxUSD     float64                  `json:"range_max_usd,omitempty"`
	AsOf            string                   `json:"as_of"`
	Note            string                   `json:"note,omitempty"`
	Sources         []pricing.QuotaRefSource `json:"sources,omitempty"`
	CoverageShown   bool                     `json:"coverage_shown"`
	CoverageRatio   *float64                 `json:"coverage_ratio,omitempty"`
	CoveragePercent *float64                 `json:"coverage_percent,omitempty"`
	CoverageStatus  string                   `json:"coverage_status"` // "low" / "normal" / "over_100" / "used_too_small"
}

// Cycle 表示一个官方配额周期的完整计算结果。
type Cycle struct {
	ID                   string                `json:"id"`
	QuotaGroupID         string                `json:"quota_group_id"`
	QuotaGroupName       string                `json:"quota_group_name"`
	Provider             model.Provider        `json:"provider,omitempty"`
	QuotaPool            string                `json:"quota_pool"`
	PlanTier             string                `json:"plan_tier,omitempty"`
	QuotaTier            string                `json:"quota_tier,omitempty"`
	QuotaTierLabel       string                `json:"quota_tier_label,omitempty"`
	QuotaTierSource      string                `json:"quota_tier_source,omitempty"`
	QuotaValue           *QuotaValue           `json:"quota_value,omitempty"`
	WindowMinutes        int                   `json:"window_minutes,omitempty"`
	UnknownWindow        bool                  `json:"unknown_window,omitempty"`
	UnknownWindowLabel   string                `json:"unknown_window_label,omitempty"`
	StartsAt             int64                 `json:"starts_at"`
	EndsAt               int64                 `json:"ends_at"`
	ResetAt              int64                 `json:"reset_at"`
	Status               CycleStatus           `json:"status"`
	EarlyReset           bool                  `json:"early_reset,omitempty"`
	EarlyResetAt         int64                 `json:"early_reset_at,omitempty"`
	Conflict             bool                  `json:"conflict,omitempty"`
	ConflictHint         string                `json:"conflict_hint,omitempty"`
	ConflictObservations []ConflictObservation `json:"conflict_observations,omitempty"`
	UsedFraction         float64               `json:"used_fraction"`
	UsedPercent          float64               `json:"used_percent"`
	ExhaustedAt          int64                 `json:"exhausted_at,omitempty"`
	ObservationCount     int                   `json:"observation_count"`
	LastObservedAt       int64                 `json:"last_observed_at,omitempty"`

	ReportedUSD         float64              `json:"reported_usd"`
	QuotaUSD            float64              `json:"quota_usd,omitempty"`
	QuotaWeighted       bool                 `json:"quota_weighted,omitempty"`
	AppliedWeights      []AppliedQuotaWeight `json:"applied_weights,omitempty"`
	Tokens              model.Tokens         `json:"tokens"`
	EventCount          int64                `json:"event_count"`
	BeforeEarliestPrice bool                 `json:"before_earliest_price,omitempty"`
	Members             []MemberUsage        `json:"members,omitempty"`

	KStatus            KStatus `json:"k_status"`
	K                  float64 `json:"k,omitempty"`
	KSampleCount       int     `json:"k_sample_count"`
	ExpectedUSD        float64 `json:"expected_usd,omitempty"`
	GapUSD             float64 `json:"gap_usd"`
	RawGapUSD          float64 `json:"raw_gap_usd,omitempty"`
	GapNoiseSuppressed bool    `json:"gap_noise_suppressed,omitempty"`
	GapShare           float64 `json:"gap_share"`

	Complete          bool               `json:"complete"`
	IncompleteReasons []IncompleteReason `json:"incomplete_reasons,omitempty"`

	PostExhaustion      *PostExhaustionUsage `json:"post_exhaustion,omitempty"`
	SuspiciousIntervals []SuspiciousInterval `json:"suspicious_intervals,omitempty"`
	UnpricedModels      []ModelUsage         `json:"unpriced_models,omitempty"`
	UnmatchedModels     []ModelUsage         `json:"unmatched_models,omitempty"`
}

// NaturalWindow 在无观测时提供“今天、近 5 小时、近 7 天”非官方统计窗口。
type NaturalWindow struct {
	Kind            string        `json:"kind"` // today / last_5h / last_7d
	Label           string        `json:"label"`
	Unofficial      bool          `json:"unofficial"`
	UnofficialLabel string        `json:"unofficial_label"`
	QuotaGroupID    string        `json:"quota_group_id,omitempty"`
	QuotaGroupName  string        `json:"quota_group_name,omitempty"`
	StartsAt        int64         `json:"starts_at"`
	EndsAt          int64         `json:"ends_at"`
	ReportedUSD     float64       `json:"reported_usd"`
	Tokens          model.Tokens  `json:"tokens"`
	EventCount      int64         `json:"event_count"`
	Members         []MemberUsage `json:"members,omitempty"`
	UnpricedModels  []ModelUsage  `json:"unpriced_models,omitempty"`
}

// Result 是 Compute 的完整输出，可直接序列化为接口响应。
type Result struct {
	GeneratedAt     int64           `json:"generated_at"`
	Cycles          []Cycle         `json:"cycles"`
	NaturalWindows  []NaturalWindow `json:"natural_windows,omitempty"`
	UnmatchedModels []ModelUsage    `json:"unmatched_models,omitempty"`
	Calibrations    []KCalibration  `json:"calibrations,omitempty"`
	Caveats         []string        `json:"caveats,omitempty"`
}

// CorrectedTime 按主机时钟偏差校正时间戳。
// 按 architecture.md，仅当 |clockOffset| > 2 分钟时减去偏差。
func CorrectedTime(ts, clockOffset int64) int64 {
	if clockOffset > ClockOffsetThresholdMs || clockOffset < -ClockOffsetThresholdMs {
		return ts - clockOffset
	}
	return ts
}

// HostOnlineStatus 按最后心跳与当前时间计算主机在线状态。
func HostOnlineStatus(lastHeartbeat, now int64) HostStatus {
	if lastHeartbeat <= 0 {
		return HostOffline
	}
	age := now - lastHeartbeat
	if age <= OnlineThresholdMs {
		return HostOnline
	}
	if age <= DelayedThresholdMs {
		return HostDelayed
	}
	return HostOffline
}

// ParseWindowDuration 解析额度池窗口长度：优先取数据源 windowMin，其次从池名解析 5h/weekly 等。
func ParseWindowDuration(windowMin int, quotaPool string) (time.Duration, bool) {
	if windowMin > 0 {
		return time.Duration(windowMin) * time.Minute, true
	}
	lower := strings.ToLower(strings.TrimSpace(quotaPool))
	if lower == "" {
		return 0, false
	}
	if strings.Contains(lower, "five_hour") || strings.Contains(lower, "five-hour") || strings.Contains(lower, "5_hour") || strings.Contains(lower, "5-hour") {
		return 5 * time.Hour, true
	}
	if strings.Contains(lower, "seven_day") || strings.Contains(lower, "seven-day") || strings.Contains(lower, "7_day") || strings.Contains(lower, "7-day") {
		return 7 * 24 * time.Hour, true
	}

	tokens := strings.FieldsFunc(lower, func(r rune) bool {
		return r == '-' || r == '_' || r == '/' || r == ':' || r == ' ' || r == '.'
	})
	for _, tok := range tokens {
		switch tok {
		case "5h", "5hour", "5hr", "300m":
			return 5 * time.Hour, true
		case "weekly", "week", "7d", "7day", "1w", "10080m":
			return 7 * 24 * time.Hour, true
		case "daily", "1d", "24h":
			return 24 * time.Hour, true
		case "monthly", "30d":
			return 30 * 24 * time.Hour, true
		}
		if len(tok) >= 2 {
			unit := tok[len(tok)-1]
			if n, err := strconv.Atoi(tok[:len(tok)-1]); err == nil && n > 0 {
				switch unit {
				case 'h':
					return time.Duration(n) * time.Hour, true
				case 'd':
					return time.Duration(n) * 24 * time.Hour, true
				case 'w':
					return time.Duration(n) * 7 * 24 * time.Hour, true
				}
			}
		}
	}
	return 0, false
}

// resetToleranceMs 返回该窗口对应的 reset_at 归并容差（毫秒）。
func resetToleranceMs(windowDur time.Duration) int64 {
	if windowDur > 24*time.Hour {
		return Tolerance7dMs
	}
	return Tolerance5hMs
}

// DefaultPoolRules 返回默认的“模型 -> 额度池”映射规则。
func DefaultPoolRules() []PoolRule {
	return []PoolRule{
		// Google / Antigravity Gemini 池（gemini-5h / gemini-weekly）
		{ModelPattern: "gemini-*", PoolPattern: "*gemini*"},
		// Antigravity 第三方模型池（3p-5h / 3p-weekly）：仅对 Antigravity 客户端的非 Gemini 模型生效，
		// 不得把 Claude Code、Codex 的同名模型算入 3p 池。
		{Client: model.ClientAntigravityCLI, ModelPattern: "*", ExcludeModelPattern: "gemini*", PoolPattern: "3p-*"},
		{Client: model.ClientAntigravityApp, ModelPattern: "*", ExcludeModelPattern: "gemini*", PoolPattern: "3p-*"},
		// Anthropic / Antigravity 分模型池与通用 Claude 池（five_hour / seven_day）
		{ModelPattern: "claude-opus-*", PoolPattern: "*opus*"},
		{ModelPattern: "claude-sonnet-*", PoolPattern: "*sonnet*"},
		{ModelPattern: "claude-haiku-*", PoolPattern: "*haiku*"},
		{ModelPattern: "claude-*", PoolPattern: "*claude*"},
		{ModelPattern: "claude-*", PoolPattern: "five_hour"},
		{ModelPattern: "claude-*", PoolPattern: "seven_day"},
		{ModelPattern: "claude-*", PoolPattern: "5h"},
		{ModelPattern: "claude-*", PoolPattern: "7d"},
		{ModelPattern: "claude-*", PoolPattern: "weekly"},
		// OpenAI / Codex / Antigravity GPT 池（codex-5h / codex-weekly）
		{ModelPattern: "gpt-*", PoolPattern: "*gpt*"},
		{ModelPattern: "gpt-*", PoolPattern: "*codex*"},
		{ModelPattern: "gpt-*", PoolPattern: "*openai*"},
		{ModelPattern: "gpt-*", PoolPattern: "primary"},
		{ModelPattern: "gpt-*", PoolPattern: "secondary"},
		{ModelPattern: "o1*", PoolPattern: "*codex*"},
		{ModelPattern: "o1*", PoolPattern: "primary"},
		{ModelPattern: "o1*", PoolPattern: "secondary"},
		{ModelPattern: "o3*", PoolPattern: "*codex*"},
		{ModelPattern: "o3*", PoolPattern: "primary"},
		{ModelPattern: "o3*", PoolPattern: "secondary"},
		{ModelPattern: "o4*", PoolPattern: "*codex*"},
		{ModelPattern: "o4*", PoolPattern: "primary"},
		{ModelPattern: "o4*", PoolPattern: "secondary"},
		{Client: model.ClientCodex, ModelPattern: "o*", PoolPattern: "*codex*"},
		{Client: model.ClientCodex, ModelPattern: "o*", PoolPattern: "*openai*"},
		{Client: model.ClientCodex, ModelPattern: "o*", PoolPattern: "primary"},
		{Client: model.ClientCodex, ModelPattern: "o*", PoolPattern: "secondary"},
		{Client: model.ClientCodex, ModelPattern: "codex-*", PoolPattern: "*codex*"},
		{Client: model.ClientCodex, ModelPattern: "codex-*", PoolPattern: "*openai*"},
		{Client: model.ClientCodex, ModelPattern: "codex-*", PoolPattern: "primary"},
		{Client: model.ClientCodex, ModelPattern: "codex-*", PoolPattern: "secondary"},
	}
}

// MatchModelToPool 判断给定模型在配置规则下是否属于目标额度池。
func MatchModelToPool(rules []PoolRule, provider model.Provider, client model.Client, rawModel, quotaPool string) bool {
	rawLower := strings.ToLower(strings.TrimSpace(rawModel))
	norm := pricing.NormalizeModel(rawModel)
	poolLower := strings.ToLower(strings.TrimSpace(quotaPool))
	if poolLower == "" || (rawLower == "" && norm == "") {
		return false
	}
	for _, r := range rules {
		if r.Provider != "" && provider != "" && r.Provider != provider {
			continue
		}
		if r.Client != "" && r.Client != client {
			continue
		}
		mp := strings.ToLower(strings.TrimSpace(r.ModelPattern))
		pp := strings.ToLower(strings.TrimSpace(r.PoolPattern))
		if mp == "" || pp == "" {
			continue
		}
		if !wildcardMatch(pp, poolLower) {
			continue
		}
		if ex := strings.ToLower(strings.TrimSpace(r.ExcludeModelPattern)); ex != "" {
			if wildcardMatch(ex, norm) || wildcardMatch(ex, rawLower) {
				continue
			}
		}
		if wildcardMatch(mp, norm) || wildcardMatch(mp, rawLower) {
			return true
		}
	}
	return false
}

// wildcardMatch 支持 *（匹配任意长度任意字符）与 ?（匹配单个字节）。
func wildcardMatch(pattern, s string) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(s) {
		if pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == s[si]) {
			pi++
			si++
		} else if pi < len(pattern) && pattern[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

func addTokens(a, b model.Tokens) model.Tokens {
	return model.Tokens{
		Input:        a.Input + b.Input,
		CacheRead:    a.CacheRead + b.CacheRead,
		CacheWrite5m: a.CacheWrite5m + b.CacheWrite5m,
		CacheWrite1h: a.CacheWrite1h + b.CacheWrite1h,
		Output:       a.Output + b.Output,
		Reasoning:    a.Reasoning + b.Reasoning,
	}
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// ResolveQuotaGroup 按时刻查询账号所属额度组；未命中任何有效期记录时，账号自成一组（返回 accountKey）。
func ResolveQuotaGroup(accountKey string, at int64, assignments []GroupAssignment) string {
	var best *GroupAssignment
	for i := range assignments {
		a := &assignments[i]
		if a.AccountKey != accountKey {
			continue
		}
		if a.ValidFrom > 0 && at < a.ValidFrom {
			continue
		}
		if a.ValidTo > 0 && at >= a.ValidTo {
			continue
		}
		if best == nil || a.ValidFrom >= best.ValidFrom {
			best = a
		}
	}
	if best != nil && best.GroupID != "" {
		return best.GroupID
	}
	return accountKey
}
