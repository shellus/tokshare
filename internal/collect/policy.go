package collect

import "tokshare/internal/model"

// AccountPolicy 描述某客户端在运行中切换账号与会话自证账号上的行为，供归属模块使用。
type AccountPolicy struct {
	// FollowsAccountSwitch 表示运行中换账号时，已打开的旧会话是否跟随新账号。
	// false 时旧会话按会话开始时的账号归属；true 时按事件时刻的账号归属。
	FollowsAccountSwitch bool
	// SessionProvesAccount 表示该客户端是否存在会话级直接账号证据（如 statusLine 带 email 或 API 环境变量）。
	SessionProvesAccount bool
	// Verified 表示 FollowsAccountSwitch 是否已通过实机切换账号验证；false 表示保守默认规则。
	Verified bool
}

// PolicyOf 返回指定客户端的账号切换与会话自证规则（依据 gvm 实测结论）：
// - claude-code (2.1.333)：实测 OAuth 与 settings.json env 切换均立即跟随，按事件时刻归属。
// - codex (0.172.0)：实测 API Key 与 ChatGPT OAuth 均不跟随，按会话开始时刻归属。
// - antigravity-cli (1.5.18/1.5.20)：实测单账号磁盘凭据移除后旧会话继续工作，按不跟随处理（双账号切换待用户复核）。
// - antigravity-app：未实测，采用不跟随的保守默认。
func PolicyOf(c model.Client) AccountPolicy {
	switch c {
	case model.ClientAntigravityCLI:
		return AccountPolicy{FollowsAccountSwitch: false, SessionProvesAccount: true, Verified: true}
	case model.ClientAntigravityApp:
		return AccountPolicy{FollowsAccountSwitch: false, SessionProvesAccount: false, Verified: false}
	case model.ClientCodex:
		return AccountPolicy{FollowsAccountSwitch: false, SessionProvesAccount: false, Verified: true}
	case model.ClientClaudeCode:
		return AccountPolicy{FollowsAccountSwitch: true, SessionProvesAccount: true, Verified: true}
	default:
		return AccountPolicy{}
	}
}
