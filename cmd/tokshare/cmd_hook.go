package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"tokshare/internal/config"
	"tokshare/internal/hook"
	"tokshare/internal/model"
	"tokshare/internal/ota"
)

// 集成测试可覆写以下变量；默认直接接 internal/hook 的解析、spool 与 App 插件进程。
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
	// `--` 之后的参数是下游状态栏命令，按空格拼接后交给 shell；未给出时沿用 install 保存的原命令。
	origCmd := strings.Join(fs.Args(), " ")
	var layout config.Layout
	if root, err := config.Home(); err == nil {
		layout = config.Layout{Root: root}
		if origCmd == "" {
			if saved, err := hook.LoadSavedStatusLine(layout, client); err == nil {
				origCmd = saved.ActiveOriginalCommand()
			}
		}
	}

	spooler := hookSpooler
	if spooler == nil && layout.Root != "" {
		sp := hook.NewSpool(layout.Spool())
		spooler = hook.SpoolFunc(func(c model.Client, raw []byte, env []string) error {
			rec, err := hook.ParseStatusLine(c, raw, envLookup(env), time.Now().UTC().UnixMilli())
			if err != nil || rec == nil {
				return err
			}
			return sp.Append(rec)
		})
	}

	code := hook.RunStatusLine(context.Background(), hook.StatusLineOptions{
		Client:          client,
		OriginalCommand: origCmd,
		Spooler:         spooler,
		Stdin:           os.Stdin,
		Stdout:          os.Stdout,
		Stderr:          os.Stderr,
		Env:             os.Environ(),
	})
	os.Exit(code)
	return nil
}

func runHookPlugin(_ []string) error {
	runner := hookPluginRunner
	if runner == nil {
		root, err := config.Home()
		if err != nil {
			return err
		}
		layout := config.Layout{Root: root}
		exe, _ := os.Executable()
		runner = hook.NewAppPluginRunner(hook.AppPluginOptions{
			Spool:       hook.NewSpool(layout.Spool()),
			StatusPath:  layout.PluginStatus(),
			Version:     ota.Version,
			WatchBinary: exe,
		})
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runner.Run(ctx)
}

func envLookup(env []string) func(string) string {
	return func(key string) string {
		prefix := key + "="
		for i := len(env) - 1; i >= 0; i-- {
			if strings.HasPrefix(env[i], prefix) {
				return env[i][len(prefix):]
			}
		}
		return os.Getenv(key)
	}
}
