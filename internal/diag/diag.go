// Package diag 生成 agent 的只读诊断快照与诊断结论，是 agent 上报与 `tokshare doctor` 的唯一实现。
// 快照只含状态、计数、版本、错误摘要与接口字段名，不含对话内容、会话标题、工作目录、代码或凭据。
package diag

import (
	"context"
	"fmt"
	"sort"
	"time"

	"tokshare/internal/agent"
	"tokshare/internal/config"
	"tokshare/internal/hook"
	"tokshare/internal/install"
	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

// 诊断结论代码，网页与文档按代码引用。
const (
	CodeAppPluginNotIntegrated = "app_plugin_not_integrated"
	CodeAppPluginNotRunning    = "app_plugin_not_running"
	CodeAppPluginStale         = "app_plugin_stale"
	CodeAppPluginOutdated      = "app_plugin_outdated"
	CodeAppPluginEnvMissing    = "app_plugin_env_missing"
	CodeAppPluginLSError       = "app_plugin_ls_error"
	CodeAppPluginNoAccount     = "app_plugin_no_account"
	CodeAppPluginNoQuota       = "app_plugin_no_quota"
	CodeAppOldSessions         = "app_old_sessions"
	CodeStatusLineMissing      = "statusline_missing"
	CodeAttributionUnknown     = "attribution_unknown"
	CodeQuotaProbeFailing      = "quota_probe_failing"
	CodeClockSkew              = "clock_skew"
	CodeParseErrors            = "parse_errors"

	LevelError = "error"
	LevelWarn  = "warn"
	LevelInfo  = "info"
)

const (
	recentWindow      = 24 * time.Hour
	pluginStaleAfter  = 10 * time.Minute
	clockSkewLimitMS  = 2 * 60 * 1000
	probeFailureLimit = 3

	actionRestartApp = "完全退出 Antigravity App（不是关窗口）后重新打开"
	actionReinstall  = "重新运行安装命令（网页「主机」页的「添加机器」可复制）"
)

// 第三方接入目标名，与 install 的目标 ID 一致。
const (
	TargetAppPlugin        = install.TargetAntigravityAppPlugin
	TargetCLIStatusLine    = install.TargetAntigravityCLIStatusLine
	TargetClaudeStatusLine = install.TargetClaudeCodeStatusLine
)

// Source 描述生成诊断所需的本机资源。
type Source struct {
	Layout            config.Layout
	Store             *agent.Store
	AgentVersion      string
	QuotaProbeEnabled bool
}

// Collect 读取本机状态生成诊断快照，并填入诊断结论。
func Collect(ctx context.Context, src Source, now time.Time) (*protocol.Diagnostics, error) {
	nowMS := now.UTC().UnixMilli()
	d := &protocol.Diagnostics{
		CollectedAt:  nowMS,
		AgentVersion: src.AgentVersion,
	}
	if src.Store != nil {
		d.ClockOffsetMS, _, _ = src.Store.GetMetaInt64(ctx, "clock_offset_ms")
		clients, err := src.Store.DiagClients(ctx, nowMS-recentWindow.Milliseconds())
		if err != nil {
			return nil, err
		}
		d.Clients = clients
		if qp, err := src.Store.GetQuotaProbeStatus(ctx); err == nil {
			d.QuotaProbe = &protocol.QuotaProbeDiag{
				Enabled:             src.QuotaProbeEnabled,
				LastAttemptAt:       qp.LastAttemptAt,
				LastSuccessAt:       qp.LastSuccessAt,
				LastResult:          qp.LastResult,
				LastError:           qp.LastError,
				ConsecutiveFailures: qp.ConsecutiveFailures,
			}
		}
	}
	if st, err := hook.ReadPluginStatus(src.Layout.PluginStatus()); err == nil {
		d.Plugin = st
	}

	appOK, appReason := install.IsAppPluginIntegrated(src.Layout)
	cliOK, cliReason := install.IsStatusLineIntegrated(src.Layout, model.ClientAntigravityCLI)
	ccOK, ccReason := install.IsStatusLineIntegrated(src.Layout, model.ClientClaudeCode)
	d.Integrations = []protocol.IntegrationStatus{
		{Target: TargetAppPlugin, OK: appOK, Reason: appReason},
		{Target: TargetCLIStatusLine, OK: cliOK, Reason: cliReason},
		{Target: TargetClaudeStatusLine, OK: ccOK, Reason: ccReason},
	}

	d.Findings = Evaluate(d, nowMS)
	return d, nil
}

// Evaluate 根据诊断快照得出诊断结论（纯函数），按严重程度排序。
func Evaluate(d *protocol.Diagnostics, nowMS int64) []protocol.Finding {
	var out []protocol.Finding
	add := func(f protocol.Finding) { out = append(out, f) }

	clients := make(map[model.Client]protocol.ClientDiag, len(d.Clients))
	for _, c := range d.Clients {
		clients[c.Client] = c
	}
	integ := make(map[string]protocol.IntegrationStatus, len(d.Integrations))
	for _, it := range d.Integrations {
		integ[it.Target] = it
	}

	app := clients[model.ClientAntigravityApp]
	evaluateAppPlugin(d, app, integ[TargetAppPlugin], nowMS, add)

	for _, sl := range []struct {
		target string
		client model.Client
	}{
		{TargetCLIStatusLine, model.ClientAntigravityCLI},
		{TargetClaudeStatusLine, model.ClientClaudeCode},
	} {
		it, ok := integ[sl.target]
		if ok && !it.OK && clients[sl.client].Recent > 0 {
			add(protocol.Finding{
				Code:    CodeStatusLineMissing,
				Level:   LevelInfo,
				Message: fmt.Sprintf("%s 的 statusLine 未接入（%s），账号与额度只能靠推断", sl.client, it.Reason),
				Action:  actionReinstall,
			})
		}
	}

	for _, c := range d.Clients {
		if c.Client == model.ClientAntigravityApp {
			continue // App 的未归属由插件相关结论说明
		}
		if c.Recent > 0 && c.RecentUnknown*2 > c.Recent {
			add(protocol.Finding{
				Code:    CodeAttributionUnknown,
				Level:   LevelWarn,
				Message: fmt.Sprintf("最近 24 小时 %s 的 %d 条用量中有 %d 条未归属账号", c.Client, c.Recent, c.RecentUnknown),
				Action:  "在网页「账号归属」为这段时间手动指定账号；如果一直如此，请把诊断转给管理员",
			})
		}
		if c.ParseErrors > 0 {
			add(protocol.Finding{
				Code:    CodeParseErrors,
				Level:   LevelInfo,
				Message: fmt.Sprintf("%s 有 %d 条记录解析失败", c.Client, c.ParseErrors),
				Action:  "通常随自动升级修复；如果持续增长，请把诊断转给管理员",
			})
		}
	}

	if qp := d.QuotaProbe; qp != nil && qp.Enabled && qp.ConsecutiveFailures >= probeFailureLimit {
		add(protocol.Finding{
			Code:    CodeQuotaProbeFailing,
			Level:   LevelWarn,
			Message: fmt.Sprintf("Antigravity CLI 额度探针连续失败 %d 次：%s", qp.ConsecutiveFailures, qp.LastError),
			Action:  "在终端正常运行一次 agy 并确认已登录",
		})
	}

	if abs(d.ClockOffsetMS) > clockSkewLimitMS {
		add(protocol.Finding{
			Code:    CodeClockSkew,
			Level:   LevelWarn,
			Message: fmt.Sprintf("本机时钟与服务器相差 %d 秒（已自动校正）", d.ClockOffsetMS/1000),
			Action:  "在系统设置中开启自动对时",
		})
	}

	rank := map[string]int{LevelError: 0, LevelWarn: 1, LevelInfo: 2}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Level] < rank[out[j].Level] })
	if out == nil {
		out = []protocol.Finding{}
	}
	return out
}

func evaluateAppPlugin(d *protocol.Diagnostics, app protocol.ClientDiag, it protocol.IntegrationStatus, nowMS int64, add func(protocol.Finding)) {
	if !it.OK {
		if app.Recent > 0 {
			add(protocol.Finding{
				Code:    CodeAppPluginNotIntegrated,
				Level:   LevelWarn,
				Message: fmt.Sprintf("Antigravity App 有用量，但账号插件未接入（%s），App 用量无法归属账号", it.Reason),
				Action:  actionReinstall + "，然后" + actionRestartApp,
			})
		}
		return
	}

	p := d.Plugin
	if p == nil {
		if app.Recent > 0 {
			add(protocol.Finding{
				Code:    CodeAppPluginNotRunning,
				Level:   LevelWarn,
				Message: "App 账号插件没有运行，或仍是不会上报状态的旧版本",
				Action:  actionRestartApp,
			})
		}
		return
	}

	stale := nowMS-p.UpdatedAt > pluginStaleAfter.Milliseconds()
	if stale {
		if app.LastEventAt > p.UpdatedAt+pluginStaleAfter.Milliseconds() {
			add(protocol.Finding{
				Code:    CodeAppPluginStale,
				Level:   LevelWarn,
				Message: fmt.Sprintf("App 有新用量，但账号插件已 %d 分钟没有更新", (nowMS-p.UpdatedAt)/60000),
				Action:  actionRestartApp,
			})
		}
		return // 插件已停止时，下面基于其最近状态的结论没有意义
	}

	if p.Version != "" && d.AgentVersion != "" && p.Version != d.AgentVersion {
		add(protocol.Finding{
			Code:    CodeAppPluginOutdated,
			Level:   LevelWarn,
			Message: fmt.Sprintf("App 账号插件进程仍是 %s，客户端已是 %s", p.Version, d.AgentVersion),
			Action:  "运行 tokshare doctor --fix，或" + actionRestartApp,
			AutoFix: true,
		})
	}

	if p.EnvMissing {
		add(protocol.Finding{
			Code:    CodeAppPluginEnvMissing,
			Level:   LevelError,
			Message: "App 账号插件没有拿到 App 注入的本机连接信息",
			Action:  actionRestartApp + "；仍出现请把诊断转给管理员",
		})
		return
	}

	var okCalls, account, obs int
	var firstErr string
	for _, c := range p.Calls {
		if c.Error == "" {
			okCalls++
		} else if firstErr == "" {
			firstErr = c.Endpoint + ": " + c.Error
		}
		if c.Account {
			account++
		}
		obs += c.Observations
	}
	switch {
	case len(p.Calls) > 0 && okCalls == 0:
		add(protocol.Finding{
			Code:    CodeAppPluginLSError,
			Level:   LevelError,
			Message: "App 账号插件请求本机 App 服务失败：" + firstErr,
			Action:  actionRestartApp + "；仍出现请把诊断转给管理员",
		})
		return
	case okCalls > 0 && account == 0:
		add(protocol.Finding{
			Code:    CodeAppPluginNoAccount,
			Level:   LevelWarn,
			Message: "App 账号插件能连上 App，但识别不出登录账号",
			Action:  "确认 App 已登录；仍出现请把诊断转给管理员",
		})
	}
	if okCalls > 0 && obs == 0 {
		add(protocol.Finding{
			Code:    CodeAppPluginNoQuota,
			Level:   LevelInfo,
			Message: "App 账号插件拿不到额度百分比（不影响用量统计与份额），接口结构已随诊断上报",
		})
	}

	if p.Account != "" && app.RecentUnknown > 0 {
		add(protocol.Finding{
			Code:  CodeAppOldSessions,
			Level: LevelInfo,
			Message: fmt.Sprintf("最近 24 小时有 %d 条 App 用量未归属账号，它们来自安装或切换账号之前就开始的对话（App 按对话开始时的账号归属）",
				app.RecentUnknown),
			Action: "在 App 里新建对话即可自动归属；旧对话的用量可在网页「账号归属」手动指定",
		})
	}
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
