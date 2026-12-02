// Package poolread 是拼车池读取事件的唯一入口。
// 所有池级查询必须经由本包的 Reader，并严格通过 shares 表过滤，
// 保证未共享账号、未共享时段、未贡献共享用量的主机在任何池接口中不可见，
// 且同一事件命中多段共享时只计算一次。
package poolread

import (
	"tokshare/internal/model"
)

const (
	// ClockSkewWarnMs 主机时钟偏差超过 2 分钟时校正时间并提示。
	ClockSkewWarnMs = 2 * 60 * 1000
	onlineLimitMs   = 3 * 60 * 1000
	delayedLimitMs  = 10 * 60 * 1000
)

// OnlineStatus 按最后心跳时间判定主机在线状态。
func OnlineStatus(lastHeartbeat, now int64) string {
	if lastHeartbeat <= 0 {
		return "offline"
	}
	diff := now - lastHeartbeat
	if diff <= onlineLimitMs {
		return "online"
	}
	if diff <= delayedLimitMs {
		return "delayed"
	}
	return "offline"
}

// ClockSkewWarning 判定是否超过 2 分钟偏差阈值。
func ClockSkewWarning(clockOffset int64) bool {
	if clockOffset < 0 {
		return -clockOffset > ClockSkewWarnMs
	}
	return clockOffset > ClockSkewWarnMs
}

// PriceRule 对应 prices 表中的单条计价规则。
type PriceRule struct {
	ID                   int64   `json:"id"`
	ModelPattern         string  `json:"model_pattern"`
	Provider             string  `json:"provider,omitempty"`
	EffectiveFrom        int64   `json:"effective_from"`
	InputPerMTok         float64 `json:"input_per_mtok"`
	CacheReadPerMTok     float64 `json:"cache_read_per_mtok"`
	CacheWrite5mPerMTok  float64 `json:"cache_write_5m_per_mtok"`
	CacheWrite1hPerMTok  float64 `json:"cache_write_1h_per_mtok"`
	OutputPerMTok        float64 `json:"output_per_mtok"`
	LongContextThreshold int64   `json:"long_context_threshold"`
	LongInputPerMTok     float64 `json:"long_input_per_mtok"`
	LongCacheReadPerMTok float64 `json:"long_cache_read_per_mtok"`
	LongCacheW5mPerMTok  float64 `json:"long_cache_write_5m_per_mtok"`
	LongCacheW1hPerMTok  float64 `json:"long_cache_write_1h_per_mtok"`
	LongOutputPerMTok    float64 `json:"long_output_per_mtok"`
	SourceURL            string  `json:"source_url"`
	Note                 string  `json:"note,omitempty"`
	Scope                string  `json:"scope"`
	UpdatedAt            int64   `json:"updated_at"`
}

// PriceResult 是单条事件动态计价结果。Priced=false 表示未定价模型（不得按 0 计）。
type PriceResult struct {
	CostUSD          float64 `json:"cost_usd"`
	Priced           bool    `json:"priced"`
	FallbackEarliest bool    `json:"fallback_earliest,omitempty"`
}

// Pricer 是计价包的装配点；集成时由 internal/pricing 实现并注入。
type Pricer interface {
	PriceEvent(modelName string, ts int64, tokens model.Tokens, rules []PriceRule) PriceResult
}

// UsageSummary 聚合一组未删除事件的 token 与动态计价结果。
type UsageSummary struct {
	Events         int64    `json:"events"`
	Input          int64    `json:"input"`
	CacheRead      int64    `json:"cache_read"`
	CacheWrite5m   int64    `json:"cache_write_5m"`
	CacheWrite1h   int64    `json:"cache_write_1h"`
	Output         int64    `json:"output"`
	Reasoning      int64    `json:"reasoning"`
	TotalTokens    int64    `json:"total_tokens"`
	CostUSD        *float64 `json:"cost_usd"`
	UnpricedEvents int64    `json:"unpriced_events"`
	UnpricedTokens int64    `json:"unpriced_tokens"`
}

// Add 将单条事件累加到 UsageSummary。
func (u *UsageSummary) Add(tokens model.Tokens, pr PriceResult) {
	u.Events++
	u.Input += tokens.Input
	u.CacheRead += tokens.CacheRead
	u.CacheWrite5m += tokens.CacheWrite5m
	u.CacheWrite1h += tokens.CacheWrite1h
	u.Output += tokens.Output
	u.Reasoning += tokens.Reasoning
	tot := tokens.Total()
	u.TotalTokens += tot
	if pr.Priced {
		if u.CostUSD == nil {
			v := pr.CostUSD
			u.CostUSD = &v
		} else {
			*u.CostUSD += pr.CostUSD
		}
	} else {
		u.UnpricedEvents++
		u.UnpricedTokens += tot
	}
}

// TimeSeriesPoint 是时间桶聚合点。
type TimeSeriesPoint struct {
	TS int64 `json:"ts"`
	UsageSummary
}

// PoolFilter 是拼车池总览与事件明细的通用筛选条件。
type PoolFilter struct {
	From         int64
	To           int64
	MemberID     string
	HostID       string
	Client       string
	AccountKey   string
	QuotaGroupID string
	Model        string
	Bucket       string // hour / day / auto
	TZOffsetMin  int
	Limit        int
	Offset       int
}

// ResolveBucket 根据显式参数或时间跨度确定分桶粒度。
func ResolveBucket(bucket string, from, to int64) string {
	if bucket == "hour" || bucket == "day" {
		return bucket
	}
	if from > 0 && to > from && (to-from) <= 48*3600*1000 {
		return "hour"
	}
	return "day"
}

// BucketStart 返回给定时间戳所属分桶的起点（UTC 毫秒）。
func BucketStart(ts int64, bucket string, tzOffsetMin int) int64 {
	if bucket == "hour" {
		const hourMs = 3600 * 1000
		if ts >= 0 {
			return (ts / hourMs) * hourMs
		}
		return ((ts - hourMs + 1) / hourMs) * hourMs
	}
	const dayMs = 86400 * 1000
	offsetMs := int64(tzOffsetMin) * 60 * 1000
	shifted := ts + offsetMs
	var dayStart int64
	if shifted >= 0 {
		dayStart = (shifted / dayMs) * dayMs
	} else {
		dayStart = ((shifted - dayMs + 1) / dayMs) * dayMs
	}
	return dayStart - offsetMs
}

type MemberBreakdown struct {
	UserID   string       `json:"user_id"`
	Nickname string       `json:"nickname"`
	Usage    UsageSummary `json:"usage"`
}

type PoolHostBreakdown struct {
	UserID   string       `json:"user_id"`
	Nickname string       `json:"nickname"`
	HostID   string       `json:"host_id"`
	Hostname string       `json:"hostname"`
	Usage    UsageSummary `json:"usage"`
}

type ClientBreakdown struct {
	Client string       `json:"client"`
	Usage  UsageSummary `json:"usage"`
}

type PoolAccountBreakdown struct {
	AccountKey string       `json:"account_key"`
	Label      string       `json:"label"`
	Provider   string       `json:"provider"`
	Kind       string       `json:"kind"`
	Clients    []string     `json:"clients"`
	Usage      UsageSummary `json:"usage"`
}

type ModelBreakdown struct {
	Model string       `json:"model"`
	Usage UsageSummary `json:"usage"`
}

type PoolOverview struct {
	Bucket    string                 `json:"bucket"`
	Summary   UsageSummary           `json:"summary"`
	Series    []TimeSeriesPoint      `json:"series"`
	ByMember  []MemberBreakdown      `json:"by_member"`
	ByHost    []PoolHostBreakdown    `json:"by_host"`
	ByClient  []ClientBreakdown      `json:"by_client"`
	ByAccount []PoolAccountBreakdown `json:"by_account"`
	ByModel   []ModelBreakdown       `json:"by_model"`
}

type PoolEvent struct {
	EventID       string       `json:"event_id"`
	TS            int64        `json:"ts"`
	EffectiveTS   int64        `json:"effective_ts"`
	ClockOffset   int64        `json:"clock_offset"`
	UserID        string       `json:"user_id"`
	Nickname      string       `json:"nickname"`
	HostID        string       `json:"host_id"`
	Hostname      string       `json:"hostname"`
	Client        model.Client `json:"client"`
	ClientVersion string       `json:"client_version,omitempty"`
	ParserVersion int          `json:"parser_version"`
	AccountKey    string       `json:"account_key"`
	AccountLabel  string       `json:"account_label"`
	Provider      string       `json:"provider"`
	Kind          string       `json:"kind"`
	Confidence    string       `json:"account_confidence"`
	Model         string       `json:"model"`
	ModelInferred bool         `json:"model_inferred"`
	Session       string       `json:"session,omitempty"`
	model.Tokens
	TotalTokens int64    `json:"total_tokens"`
	CostUSD     *float64 `json:"cost_usd"`
	Priced      bool     `json:"priced"`
}

type PoolEventsPage struct {
	Total  int64       `json:"total"`
	Limit  int         `json:"limit"`
	Offset int         `json:"offset"`
	Events []PoolEvent `json:"events"`
}

type PoolMember struct {
	UserID            string       `json:"user_id"`
	Nickname          string       `json:"nickname"`
	JoinedAt          int64        `json:"joined_at"`
	LeftAt            *int64       `json:"left_at"`
	Active            bool         `json:"active"`
	ActiveShareCount  int          `json:"active_share_count"`
	LastSharedEventAt int64        `json:"last_shared_event_at"`
	Usage             UsageSummary `json:"usage"`
}

type PoolHost struct {
	UserID            string `json:"user_id"`
	Nickname          string `json:"nickname"`
	HostID            string `json:"host_id"`
	Hostname          string `json:"hostname"`
	OS                string `json:"os"`
	Arch              string `json:"arch"`
	AgentVersion      string `json:"agent_version"`
	Channel           string `json:"channel"`
	UpdateStatus      string `json:"update_status"`
	FirstSeen         int64  `json:"first_seen"`
	LastHeartbeat     int64  `json:"last_heartbeat"`
	LastSharedEventAt int64  `json:"last_shared_event_at"`
	OnlineStatus      string `json:"online_status"`
	ClockOffset       int64  `json:"clock_offset"`
	ClockSkewWarning  bool   `json:"clock_skew_warning"`
	Pending           int64  `json:"pending"`
	Backfilling       bool   `json:"backfilling"`
	DuplicateHost     bool   `json:"duplicate_host"`
}

type RejectedEvent struct {
	HostID     string `json:"host_id"`
	UserID     string `json:"user_id"`
	AccountKey string `json:"account_key,omitempty"`
	At         int64  `json:"at"`
}

type SharerRef struct {
	UserID   string `json:"user_id"`
	Nickname string `json:"nickname"`
}

type PoolAccount struct {
	AccountKey         string       `json:"account_key"`
	Provider           string       `json:"provider"`
	Kind               string       `json:"kind"`
	Label              string       `json:"label"`
	PlanTier           string       `json:"plan_tier"`
	QuotaTier          string       `json:"quota_tier"`
	EffectiveQuotaTier string       `json:"effective_quota_tier"`
	QuotaTierSource    string       `json:"quota_tier_source"`
	Clients            []string     `json:"clients"`
	QuotaPools         []string     `json:"quota_pools"`
	LastUsedAt         int64        `json:"last_used_at"`
	QuotaGroupID       string       `json:"quota_group_id"`
	QuotaGroupName     string       `json:"quota_group_name"`
	ActiveSharers      []SharerRef  `json:"active_sharers"`
	Usage              UsageSummary `json:"usage"`
}

type PoolShare struct {
	ID            int64    `json:"id"`
	UserID        string   `json:"user_id"`
	Nickname      string   `json:"nickname"`
	AccountKey    string   `json:"account_key"`
	AccountLabel  string   `json:"account_label"`
	Provider      string   `json:"provider"`
	Kind          string   `json:"kind"`
	Clients       []string `json:"clients"`
	QuotaPools    []string `json:"quota_pools"`
	CreatedAt     int64    `json:"created_at"`
	ValidFrom     int64    `json:"valid_from"`
	ValidTo       *int64   `json:"valid_to"`
	Active        bool     `json:"active"`
	StartResolved bool     `json:"start_resolved"`
}

type QuotaGroupAccount struct {
	AccountKey string `json:"account_key"`
	Label      string `json:"label"`
	Provider   string `json:"provider"`
	Kind       string `json:"kind"`
	ValidFrom  int64  `json:"valid_from"`
	ValidTo    *int64 `json:"valid_to"`
}

type QuotaGroup struct {
	ID        string              `json:"id"`
	Provider  string              `json:"provider"`
	Name      string              `json:"name"`
	IsDefault bool                `json:"is_default"`
	Accounts  []QuotaGroupAccount `json:"accounts"`
}

type PoolObservation struct {
	ID                  int64        `json:"id"`
	UserID              string       `json:"user_id"`
	HostID              string       `json:"host_id"`
	AccountKey          string       `json:"account_key"`
	QuotaPool           string       `json:"quota_pool"`
	UsedFraction        float64      `json:"used_fraction"`
	ResetAt             int64        `json:"reset_at"`
	WindowMinutes       int          `json:"window_minutes"`
	ObservedAt          int64        `json:"observed_at"`
	ClockOffset         int64        `json:"clock_offset"`
	EffectiveObservedAt int64        `json:"effective_observed_at"`
	Client              model.Client `json:"client"`
	Disabled            bool         `json:"disabled"`
	PlanTier            string       `json:"plan_tier"`
}

type IncompleteMarker struct {
	ID         int64  `json:"id"`
	Reason     string `json:"reason"`
	MinTS      int64  `json:"min_ts"`
	MaxTS      int64  `json:"max_ts"`
	RecordedAt int64  `json:"recorded_at"`
}

type PoolInfo struct {
	ID                   string             `json:"id"`
	Name                 string             `json:"name"`
	OwnerUserID          *string            `json:"owner_user_id"`
	IsOwner              bool               `json:"is_owner"`
	Key                  string             `json:"key"`
	KeyFormatted         string             `json:"key_formatted"`
	InvitePath           string             `json:"invite_path"`
	CreatedAt            int64              `json:"created_at"`
	MemberCount          int                `json:"member_count"`
	ActiveShareCount     int                `json:"active_share_count"`
	HasIncompleteMarkers bool               `json:"has_incomplete_markers"`
	IncompleteMarkers    []IncompleteMarker `json:"incomplete_markers"`
}

// CycleInput 是经 PoolReader 严格按 shares 过滤后提供给 internal/cycles 的只读输入。
type CycleInput struct {
	PoolID            string
	Members           []PoolMember
	Hosts             []PoolHost
	Accounts          []PoolAccount
	AccountTiers      map[string]string
	Shares            []PoolShare
	QuotaGroups       []QuotaGroup
	Events            []PoolEvent
	Observations      []PoolObservation
	RejectedEvents    []RejectedEvent
	IncompleteMarkers []IncompleteMarker
	Prices            []PriceRule
	From              int64
	To                int64
	QuotaGroupID      string
	QuotaPool         string
}
