// Package collect 定义采集器与 agent 本地库之间的唯一边界。
// 采集器只负责“原始记录 -> 统一事件”；账号归属、去重、上报、计价不在采集器内实现。
package collect

import (
	"context"

	"tokshare/internal/model"
)

// RawEvent 是尚未归属账号的事件。SessionID 为原始会话 ID，只在本机用于归属，不上报。
// SessionStart 是会话开始时间（毫秒），用于不跟随切换的客户端；未知为 0。
// AccountHint 仅当源记录自身能确定账号时给出。
type RawEvent struct {
	Event        model.Event
	SessionID    string
	SessionStart int64
	AccountHint  *model.Account
	SourcePath   string
}

// RawObservation 的 Account 为 nil 表示源记录自身不带账号，由归属模块按会话与切换规则决定或丢弃。
type RawObservation struct {
	Obs          model.Observation
	SessionID    string
	SessionStart int64
	Account      *model.Account
}

// SessionAccount 是“某会话在某时刻使用某账号”的直接证据（如 statusLine）。
type SessionAccount struct {
	Client    model.Client
	SessionID string
	At        int64
	Account   model.Account
}

// ClientAccount 是“某客户端在某时刻处于某账号”的客户端级观测（无会话 ID，如 App 插件轮询）。
type ClientAccount struct {
	Client  model.Client
	At      int64
	Account model.Account
}

// Cursor 是一个源文件的读取位置，State 由采集器自定义（如 Codex 的累计值与当前模型）。
type Cursor struct {
	Path    string
	Size    int64
	ModTime int64
	Offset  int64
	State   []byte
}

// Batch 是一次读取的结果。本地库必须在同一事务内写入内容并推进游标。
type Batch struct {
	Events       []RawEvent
	Observations []RawObservation
	Sessions     []SessionAccount
	Accounts     []ClientAccount
	Cursor       Cursor
	ParseErrors  int
}

// Source 是一个待读文件。
type Source struct {
	Path    string
	Size    int64
	ModTime int64
}

// Collector 由四个客户端各实现一份。
type Collector interface {
	Client() model.Client
	ParserVersion() int
	// Discover 列出当前存在的源文件。
	Discover(ctx context.Context) ([]Source, error)
	// Read 从游标读取，分批回调。文件变小或被替换时自行从头重读。只处理以换行结尾的完整行。
	Read(ctx context.Context, src Source, cur Cursor, emit func(Batch) error) error
}

// AccountSource 返回客户端当前登录的账号；nil 表示当前无法确定。agent 每 10 秒调用一次。
type AccountSource interface {
	Client() model.Client
	Current(ctx context.Context) (*model.Account, error)
}

// SwitchLog 由能从日志得到历史切换记录的客户端实现（Antigravity CLI 的 applyAuthResult）。
type SwitchLog interface {
	Client() model.Client
	Switches(ctx context.Context, since int64) ([]AccountSwitch, error)
}

type AccountSwitch struct {
	At      int64
	Account *model.Account // nil 表示登出
}
