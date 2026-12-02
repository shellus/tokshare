package main

import (
	"context"
	"log"
	"os"
	"sync"

	"tokshare/internal/agent"
	"tokshare/internal/collect"
	"tokshare/internal/collect/antigravity"
	"tokshare/internal/collect/claudecode"
	"tokshare/internal/collect/codex"
	"tokshare/internal/config"
	"tokshare/internal/hook"
	"tokshare/internal/install"
	"tokshare/internal/model"
	"tokshare/internal/ota"
)

// agentDepsFunc 是测试可替换的装配入口，默认指向 assembleAgentDeps。
var agentDepsFunc = assembleAgentDeps

// assembleAccountSources 返回四个客户端的账号来源，供 agent 与 install 共用。
func assembleAccountSources(cfg *config.Config) []collect.AccountSource {
	dirOf := func(c model.Client) string {
		if cfg == nil || cfg.DataDir == nil {
			return ""
		}
		return cfg.DataDir[string(c)]
	}
	cliSwitchLog := antigravity.NewCLISwitchLog(dirOf(model.ClientAntigravityCLI))
	return []collect.AccountSource{
		antigravity.NewCLIAccountSourceWithLog(cliSwitchLog),
		antigravity.NewAppAccountSource(dirOf(model.ClientAntigravityApp)),
		codex.NewAccountSource(dirOf(model.ClientCodex)),
		claudecode.NewAccountSource(dirOf(model.ClientClaudeCode)),
	}
}

// assembleAgentDeps 是 agent 外部依赖（采集器、账号源、切换日志、切换策略、spool、OTA）的唯一装配点。
func assembleAgentDeps(layout config.Layout, cfg *config.Config) agent.Deps {
	dirOf := func(c model.Client) string {
		if cfg == nil || cfg.DataDir == nil {
			return ""
		}
		return cfg.DataDir[string(c)]
	}

	cliRoot := dirOf(model.ClientAntigravityCLI)
	appRoot := dirOf(model.ClientAntigravityApp)
	codexRoot := dirOf(model.ClientCodex)
	claudeRoot := dirOf(model.ClientClaudeCode)

	cliSwitchLog := antigravity.NewCLISwitchLog(cliRoot)

	follows := make(map[model.Client]bool, len(model.Clients))
	for _, c := range model.Clients {
		follows[c] = collect.PolicyOf(c).FollowsAccountSwitch
	}

	return agent.Deps{
		Collectors: []collect.Collector{
			antigravity.NewCLICollector(cliRoot),
			antigravity.NewAppCollector(appRoot),
			codex.NewCollector(codexRoot),
			claudecode.NewCollector(claudeRoot),
		},
		AccountSources: []collect.AccountSource{
			antigravity.NewCLIAccountSourceWithLog(cliSwitchLog),
			antigravity.NewAppAccountSource(appRoot),
			codex.NewAccountSource(codexRoot),
			claudecode.NewAccountSource(claudeRoot),
		},
		SwitchLogs: []collect.SwitchLog{
			cliSwitchLog,
		},
		FollowsSwitch:    follows,
		Spool:            hook.NewSpool(layout.Spool()),
		Updater:          newOTAUpdaterAdapter(layout, cfg, nil),
		AgentVersion:     ota.Version,
		QuotaProbeRunner: agent.DefaultPTYRunner(),
		StatusLineReady: func() (bool, string) {
			return install.IsStatusLineIntegrated(layout, model.ClientAntigravityCLI)
		},
	}
}

// otaUpdaterAdapter 把 ota.AgentUpdater 适配为 agent.UpdateNotifier，并支持 Run、热更新配置与优雅重启回调。
type otaUpdaterAdapter struct {
	updater    *ota.AgentUpdater
	githubRepo string

	mu        sync.Mutex
	onRestart func(newVersion string)
}

func newOTAUpdaterAdapter(layout config.Layout, cfg *config.Config, onRestart func(string)) *otaUpdaterAdapter {
	policy, channel := "auto", "stable"
	if cfg != nil {
		if cfg.Update.Policy != "" {
			policy = cfg.Update.Policy
		}
		if cfg.Update.Channel != "" {
			channel = cfg.Update.Channel
		}
	}
	a := &otaUpdaterAdapter{
		githubRepo: defaultGitHubRepo,
		onRestart:  onRestart,
	}
	a.updater = ota.NewAgentUpdater(ota.AgentUpdaterOptions{
		Layout:         layout,
		CurrentVersion: ota.Version,
		Policy:         policy,
		Channel:        channel,
		Sources:        buildOTASources(cfg, a.githubRepo),
		OnRestart: func(newVer string) {
			a.mu.Lock()
			cb := a.onRestart
			a.mu.Unlock()
			if cb != nil {
				cb(newVer)
			}
		},
		Logf: log.New(os.Stderr, "", log.LstdFlags).Printf,
	})
	return a
}

func (a *otaUpdaterAdapter) SetOnRestart(fn func(newVersion string)) {
	a.mu.Lock()
	a.onRestart = fn
	a.mu.Unlock()
}

func (a *otaUpdaterAdapter) Run(ctx context.Context) {
	a.updater.Run(ctx)
}

func (a *otaUpdaterAdapter) OnConfigChanged(cfg *config.Config) {
	if cfg == nil {
		return
	}
	a.updater.UpdateConfig(cfg.Update.Policy, cfg.Update.Channel, buildOTASources(cfg, a.githubRepo))
}

func (a *otaUpdaterAdapter) OnHeartbeatVersion(_ context.Context, _ string, latest map[string]string) {
	a.updater.OnHeartbeat(latest)
}

func (a *otaUpdaterAdapter) OnUpgradeRequired(_ context.Context, _ string) {
	a.updater.OnProtocolUpgradeRequired()
}

func (a *otaUpdaterAdapter) UpdateStatus() string {
	return a.updater.Status()
}

func (a *otaUpdaterAdapter) MarkHealthy() error {
	return a.updater.MarkHealthy()
}

func buildOTASources(cfg *config.Config, githubRepo string) []ota.Source {
	var servers []string
	if cfg != nil {
		for _, t := range cfg.Targets {
			if t.Server != "" {
				servers = append(servers, t.Server)
			}
		}
	}
	return ota.BuildSources(servers, githubRepo)
}
