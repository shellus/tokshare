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
