package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"tokshare/internal/config"
	"tokshare/internal/ota"
)

// defaultGitHubRepo 是所有目标服务器不可达时的兜底 GitHub Releases 仓库，构建期可由 -ldflags 注入。
var defaultGitHubRepo = ""

func init() {
	register("update", "检查并升级客户端，或调整 OTA 策略（auto/notify/off）与通道", runUpdate)
}

func runUpdate(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	checkOnly := fs.Bool("check", false, "仅检查是否有新版本，不下载替换")
	statusOnly := fs.Bool("status", false, "查看当前版本、策略、通道与升级状态")
	policy := fs.String("policy", "", "设置升级策略：auto / notify / off")
	channel := fs.String("channel", "", "设置升级通道：stable / beta")
	githubRepo := fs.String("github-repo", defaultGitHubRepo, "兜底 GitHub Releases 仓库（owner/repo）")
	if err := fs.Parse(args); err != nil {
		return err
	}

	root, err := config.Home()
	if err != nil {
		return err
	}
	layout := config.Layout{Root: root}

	cfg, err := config.Load(layout.Config())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// 支持快捷位置参数：tokshare update auto|notify|off
	if *policy == "" && fs.NArg() == 1 {
		switch fs.Arg(0) {
		case "auto", "notify", "off":
			*policy = fs.Arg(0)
		}
	}

	// 修改策略或通道
	if *policy != "" || *channel != "" {
		if *policy != "" {
			cfg.Update.Policy = *policy
		}
		if *channel != "" {
			cfg.Update.Channel = *channel
		}
		if err := config.Save(layout.Config(), cfg); err != nil {
			return err
		}
		fmt.Printf("已更新配置：policy=%s channel=%s\n", cfg.Update.Policy, cfg.Update.Channel)
		return nil
	}

	st, _ := ota.LoadState(layout)
	if *statusOnly {
		fmt.Printf("当前版本: %s\n", ota.Version)
		fmt.Printf("升级策略: %s\n", cfg.Update.Policy)
		fmt.Printf("升级通道: %s\n", cfg.Update.Channel)
		fmt.Printf("公钥状态: %v（共 %d 把）\n", ota.Enabled(), len(ota.DefaultPublicKeys()))
		if st != nil && st.LastStatus != "" {
			fmt.Printf("最近状态: %s\n", st.LastStatus)
		}
		if st != nil && len(st.Blacklist) > 0 {
			fmt.Println("黑名单版本:")
			for _, b := range st.Blacklist {
				fmt.Printf("  - %s (%s)\n", b.Version, b.Reason)
			}
		}
		return nil
	}

	keys := ota.DefaultPublicKeys()
	if len(keys) == 0 {
		return ota.ErrNoPublicKeys
	}

	var servers []string
	for _, t := range cfg.Targets {
		servers = append(servers, t.Server)
	}
	sources := ota.BuildSources(servers, *githubRepo)
	fetchOpts := ota.FetchOptions{
		Sources:        sources,
		PublicKeys:     keys,
		CurrentVersion: ota.Version,
		Channel:        cfg.Update.Channel,
		State:          st,
	}

	ctx := context.Background()
	if *checkOnly {
		m, _, src, err := ota.CheckManifest(ctx, fetchOpts)
		if err != nil {
			if errors.Is(err, ota.ErrVersionNotNewer) {
				fmt.Printf("当前已是最新版本 (%s)\n", ota.Version)
				return nil
			}
			return err
		}
		fmt.Printf("发现新版本 %s（通道 %s，来源 %s）\n", m.Version, m.Channel, src.Name())
		return nil
	}

	newVer, err := ota.CheckAndApply(ctx, layout, fetchOpts)
	if err != nil {
		return err
	}
	if newVer == "" {
		fmt.Printf("当前已是最新版本 (%s)\n", ota.Version)
		return nil
	}
	_ = ota.RequestRestart(layout)
	fmt.Printf("已升级到 %s，已通知 launcher 重启生效。\n", newVer)
	return nil
}
