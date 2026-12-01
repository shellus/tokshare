package main

import (
	"tokshare/internal/agent"
	"tokshare/internal/collect"
	"tokshare/internal/collect/antigravity"
	"tokshare/internal/collect/claudecode"
	"tokshare/internal/collect/codex"
	"tokshare/internal/config"
	"tokshare/internal/hook"
	"tokshare/internal/model"
)

// version 可在构建时通过 -ldflags "-X main.version=vX.Y.Z" 注入。
var version = "dev"

// agentDepsFunc 是测试可替换的装配入口，默认指向 assembleAgentDeps。
var agentDepsFunc = assembleAgentDeps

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
		FollowsSwitch: follows,
		Spool:         hook.NewSpool(layout.Spool()),
		Updater:       nil, // 留待 install/OTA 合入后接线
		AgentVersion:  version,
	}
}
