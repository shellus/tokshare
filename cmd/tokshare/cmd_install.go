package main

import (
	"context"
	"flag"
	"os"
	"path/filepath"

	"tokshare/internal/collect"
	"tokshare/internal/config"
	"tokshare/internal/install"
)

// installAccountSources 默认使用四个客户端的真实 AccountSource，测试可覆写。
var installAccountSources = assembleAccountSources

func init() {
	register("install", "写配置、接入配额、注册自启（支持个人 KEY 与拼车 KEY）", runInstall)
}

func runInstall(args []string) error {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	server := fs.String("server", "", "服务端地址（如 https://tokshare.example.com）")
	key := fs.String("key", "", "12 位个人 KEY")
	pool := fs.String("pool", "", "12 位拼车 KEY")
	name := fs.String("name", "", "加入拼车池时的昵称")
	channel := fs.String("channel", "", "OTA 通道（stable 或 beta）")
	policy := fs.String("policy", "", "OTA 策略（auto、notify 或 off）")
	nonInteractive := fs.Bool("non-interactive", false, "非交互模式（不自动共享任何账号）")
	forceInteractive := fs.Bool("interactive", false, "强制交互模式（即使 stdin 为管道也读取交互输入）")
	skipAutostart := fs.Bool("skip-autostart", false, "跳过注册系统自启")
	if err := fs.Parse(args); err != nil {
		return err
	}

	root, err := config.Home()
	if err != nil {
		return err
	}
	layout := config.Layout{Root: root}

	var sources []collect.AccountSource
	if installAccountSources != nil {
		cfg, _ := config.Load(layout.Config())
		sources = installAccountSources(cfg)
	}

	interactive := !*nonInteractive && (*forceInteractive || isTerminal(os.Stdin))
	customHome := os.Getenv("TOKSHARE_HOME") != ""
	if !customHome {
		if u, err := os.UserHomeDir(); err == nil {
			customHome = filepath.Clean(root) != filepath.Clean(filepath.Join(u, ".tokshare"))
		}
	}

	_, err = install.Install(context.Background(), install.InstallOptions{
		Layout:         layout,
		ServerURL:      *server,
		PersonalKey:    *key,
		PoolKey:        *pool,
		Nickname:       *name,
		Channel:        *channel,
		Policy:         *policy,
		Interactive:    interactive,
		In:             os.Stdin,
		Out:            os.Stdout,
		AccountSources: sources,
		SkipAutostart:  *skipAutostart,
		Autostart: install.AutostartConfig{
			TaskName:   os.Getenv("TOKSHARE_TASK_NAME"),
			CustomHome: customHome,
			StartNow:   true,
		},
	})
	return err
}

func isTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
