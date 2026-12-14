package main

import (
	"context"
	"flag"
	"os"

	"tokshare/internal/config"
	"tokshare/internal/install"
)

func init() {
	register("uninstall", "还原第三方配置并移除自启（--purge 同时删除配置与本地状态库）", runUninstall)
}

func runUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	purge := fs.Bool("purge", false, "同时删除配置、host_id 与本地状态库")
	skipAutostart := fs.Bool("skip-autostart", false, "跳过移除系统自启")
	if err := fs.Parse(args); err != nil {
		return err
	}

	root, err := config.Home()
	if err != nil {
		return err
	}
	_, err = install.Uninstall(context.Background(), install.UninstallOptions{
		Layout:        config.Layout{Root: root},
		Purge:         *purge,
		SkipAutostart: *skipAutostart,
		Autostart: install.AutostartConfig{
			TaskName: os.Getenv("TOKSHARE_TASK_NAME"),
		},
		Out: os.Stdout,
	})
	return err
}
