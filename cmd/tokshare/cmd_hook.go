package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"syscall"

	"tokshare/internal/config"
	"tokshare/internal/hook"
	"tokshare/internal/model"
)

// 集成接线点：由采集器模块注入载荷落盘实现与 Antigravity App 插件入口。
var (
	hookSpooler      hook.Spooler
	hookPluginRunner hook.PluginRunner
)

func init() {
	register("hook", "供第三方 statusLine 与 App 插件调用（statusline / plugin）", runHook)
}

func runHook(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: tokshare hook <statusline|plugin>")
	}
	switch args[0] {
	case "statusline":
		return runHookStatusLine(args[1:])
	case "plugin":
		return runHookPlugin(args[1:])
	default:
		return errors.New("未知 hook 子命令（应为 statusline 或 plugin）")
	}
}

func runHookStatusLine(args []string) error {
	fs := flag.NewFlagSet("hook statusline", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // 任何错误均不得污染 statusLine 的 stdout/stderr
	clientStr := fs.String("client", "", "客户端标识（antigravity-cli / claude-code）")
	_ = fs.Parse(args)

	client := model.Client(*clientStr)
	var origCmd string
	if root, err := config.Home(); err == nil {
		if saved, err := hook.LoadSavedStatusLine(config.Layout{Root: root}, client); err == nil {
			origCmd = saved.ActiveOriginalCommand()
		}
	}

	code := hook.RunStatusLine(context.Background(), hook.StatusLineOptions{
		Client:          client,
		OriginalCommand: origCmd,
		Spooler:         hookSpooler,
		Stdin:           os.Stdin,
		Stdout:          os.Stdout,
		Stderr:          os.Stderr,
		Env:             os.Environ(),
	})
	os.Exit(code)
	return nil
}

func runHookPlugin(_ []string) error {
	if hookPluginRunner == nil {
		return errors.New("App 插件采集器尚未接线")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return hookPluginRunner.Run(ctx)
}
