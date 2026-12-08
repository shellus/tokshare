// Package protocol 定义 agent 与 server 之间的接口载荷。
package protocol

import "tokshare/internal/model"

const (
	// Version 是上报协议版本；服务端至少兼容最近两个版本，更旧返回 426。
	Version = 1

	MaxBodyBytes = 1 << 20 // gzip 前后均不超过
	MaxItems     = 2000    // 事件 + 观测
)

// Heartbeat 随每次上报提交。
type Heartbeat struct {
	HostID       string           `json:"host_id"`
	Hostname     string           `json:"hostname"`
	OS           string           `json:"os"`
	Arch         string           `json:"arch"`
	AgentVersion string           `json:"agent_version"`
	Channel      string           `json:"channel"` // stable / beta
	UpdateStatus string           `json:"update_status,omitempty"`
	ParseErrors  map[string]int64 `json:"parse_errors,omitempty"` // 客户端 -> 解析失败数
	Pending      int64            `json:"pending"`                // 该目标未确认条数
	Backfilling  bool             `json:"backfilling"`
	Diagnostics  *Diagnostics     `json:"diagnostics,omitempty"` // 只读诊断快照，仅本人与站点管理员可见
}

// MaxDiagnosticsBytes 是诊断快照序列化后的上限，超出时服务端丢弃该快照（心跳照常落库）。
const MaxDiagnosticsBytes = 64 << 10

// Diagnostics 是 agent 周期性生成的只读诊断快照。
// 只含状态、计数、版本、错误摘要与接口字段名，不含对话内容、会话标题、工作目录、代码或凭据。
type Diagnostics struct {
	CollectedAt   int64               `json:"collected_at"`
	AgentVersion  string              `json:"agent_version"`
	ClockOffsetMS int64               `json:"clock_offset_ms"`
	Plugin        *PluginStatus       `json:"plugin,omitempty"` // Antigravity App 插件最近状态；未接入或尚未写出时为空
	Integrations  []IntegrationStatus `json:"integrations"`
	QuotaProbe    *QuotaProbeDiag     `json:"quota_probe,omitempty"`
	Clients       []ClientDiag        `json:"clients"`
	Findings      []Finding           `json:"findings"`
}

// PluginStatus 由 App 插件进程每轮轮询后写入本地状态文件，agent 原样随诊断上报。
type PluginStatus struct {
	Version      string       `json:"version"`
	PID          int          `json:"pid"`
	StartedAt    int64        `json:"started_at"`
	UpdatedAt    int64        `json:"updated_at"`
	LastRecordAt int64        `json:"last_record_at"`        // 最近一次写入 spool 的时间
	Account      string       `json:"account,omitempty"`     // 最近识别到的账号标签
	PlanTier     string       `json:"plan_tier,omitempty"`   // 最近识别到的套餐名
	Calls        []PluginCall `json:"calls"`                 // 每个 LS 接口最近一次请求结果
	EnvMissing   bool         `json:"env_missing,omitempty"` // 缺少 ANTIGRAVITY_LS_ADDRESS / CSRF 环境变量
	ExitReason   string       `json:"exit_reason,omitempty"` // 插件主动退出的原因（如检测到新版本）
}

// PluginCall 记录一次本机 LS 接口请求结果；Fields 只含响应 JSON 的字段路径，不含任何值。
type PluginCall struct {
	Endpoint     string   `json:"endpoint"`
	At           int64    `json:"at"`
	HTTPStatus   int      `json:"http_status,omitempty"`
	Error        string   `json:"error,omitempty"`
	Fields       []string `json:"fields,omitempty"`
	Account      bool     `json:"account"`
	Observations int      `json:"observations"`
	// Buckets 是额度接口返回的分组池名与窗口原值（如 "gemini-5h window=5h"），只含池名，用于核对与 CLI 池名是否一致。
	Buckets []string `json:"buckets,omitempty"`
}

// IntegrationStatus 是某项第三方接入（statusLine / App 插件）的当前状态。
type IntegrationStatus struct {
	Target string `json:"target"`
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

// QuotaProbeDiag 是 Antigravity CLI 无头额度探针的状态摘要。
type QuotaProbeDiag struct {
	Enabled             bool   `json:"enabled"`
	LastAttemptAt       int64  `json:"last_attempt_at"`
	LastSuccessAt       int64  `json:"last_success_at"`
	LastResult          string `json:"last_result,omitempty"`
	LastError           string `json:"last_error,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
}

// ClientDiag 是单个客户端的本机采集与归属摘要。
type ClientDiag struct {
	Client         model.Client `json:"client"`
	Events         int64        `json:"events"`
	LastEventAt    int64        `json:"last_event_at"`
	ParseErrors    int64        `json:"parse_errors"`
	Recent         int64        `json:"recent_24h"`         // 最近 24 小时事件数
	RecentUnknown  int64        `json:"recent_24h_unknown"` // 其中未归属账号的条数
	CurrentAccount string       `json:"current_account,omitempty"`
}

// Finding 是一条诊断结论；Action 是给本人的操作指引，AutoFix 表示 `tokshare doctor --fix` 能自动处理。
type Finding struct {
	Code    string `json:"code"`
	Level   string `json:"level"` // info / warn / error
	Message string `json:"message"`
	Action  string `json:"action,omitempty"`
	AutoFix bool   `json:"auto_fix,omitempty"`
}

type IngestRequest struct {
	Protocol     int                 `json:"protocol"`
	SentAt       int64               `json:"sent_at"`
	Heartbeat    Heartbeat           `json:"heartbeat"`
	Accounts     []model.Account     `json:"accounts,omitempty"` // 本批引用的账号
	Events       []model.Event       `json:"events,omitempty"`
	Observations []model.Observation `json:"observations,omitempty"`
}

// Reject 是逐条拒绝；Kind 为 event 或 observation，Index 是请求内下标。
// Retryable 为 true 表示暂时拒绝（如触发每日事件配额），客户端不得永久隔离，应保留并稍后重试。
type Reject struct {
	Kind      string `json:"kind"`
	Index     int    `json:"index"`
	Reason    string `json:"reason"`
	Retryable bool   `json:"retryable,omitempty"`
}

type IngestResponse struct {
	ServerTime    int64             `json:"server_time"`
	BootID        string            `json:"boot_id,omitempty"`        // 服务端进程启动标识，变化时 agent 立即对账
	LatestVersion map[string]string `json:"latest_version,omitempty"` // 通道 -> 版本
	Accepted      int               `json:"accepted"`
	Rejected      []Reject          `json:"rejected,omitempty"`
}

// DayTotal 是某主机某客户端 UTC 自然日的对账合计，按原始 TS 分日，不含已删除事件。
type DayTotal struct {
	Day    string       `json:"day"` // YYYY-MM-DD，UTC
	Client model.Client `json:"client"`
	Count  int64        `json:"count"`
	Tokens int64        `json:"tokens"` // Tokens.Total() 之和
}

type ReconcileRequest struct {
	Protocol int        `json:"protocol"`
	HostID   string     `json:"host_id"`
	Days     []DayTotal `json:"days"`
}

type DayClient struct {
	Day    string       `json:"day"`
	Client model.Client `json:"client"`
}

type ReconcileResponse struct {
	ServerTime int64       `json:"server_time"`
	Mismatched []DayClient `json:"mismatched"`
}

// Error 是所有接口的错误体。
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
