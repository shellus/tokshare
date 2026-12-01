package main

import (
	"tokshare/internal/agent"
	"tokshare/internal/config"
	"tokshare/internal/model"
)

// version 可在构建时通过 -ldflags "-X main.version=vX.Y.Z" 注入。
var version = "dev"

// agentDepsFunc 是测试可替换的装配入口，默认指向 assembleAgentDeps。
var agentDepsFunc = assembleAgentDeps

// assembleAgentDeps 是 agent 外部依赖（采集器、账号源、切换日志、切换策略、OTA）的唯一装配点。
// 并行 owner 交付各采集器与 OTA 实现后，只需在此函数内接线即可。
func assembleAgentDeps(layout config.Layout, cfg *config.Config) agent.Deps {
	_ = layout
	_ = cfg
	return agent.Deps{
		Collectors:     nil, // TODO: 接入 antigravity-cli / antigravity-app / codex / claude-code 采集器
		AccountSources: nil, // TODO: 接入各客户端 AccountSource
		SwitchLogs:     nil, // TODO: 接入 Antigravity CLI SwitchLog
		FollowsSwitch:  map[model.Client]bool{},
		Updater:        nil, // TODO: 接入 internal/ota 的 UpdateNotifier 实现
		AgentVersion:   version,
	}
}
