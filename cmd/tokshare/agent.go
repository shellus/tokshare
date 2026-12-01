package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"tokshare/internal/agent"
	"tokshare/internal/config"
)

func init() {
	register("agent", "前台运行采集与上报，由系统服务拉起", func(args []string) error {
		return runAgent(args, os.Stdout, os.Stderr)
	})
}

func runAgent(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	fs.SetOutput(stderr)
	once := fs.Bool("once", false, "执行一轮扫描与上报后退出")
	if err := fs.Parse(args); err != nil {
		return err
	}

	home, err := config.Home()
	if err != nil {
		return err
	}
	layout := config.Layout{Root: home}

	cfg, err := config.Load(layout.Config())
	if errors.Is(err, os.ErrNotExist) {
		if err := config.Save(layout.Config(), cfg); err != nil {
			return fmt.Errorf("初始化配置失败: %w", err)
		}
	} else if err != nil {
		return err
	}

	store, err := agent.OpenStore(layout.StateDB(), layout.StateBak())
	if err != nil {
		return fmt.Errorf("打开状态库失败: %w", err)
	}
	defer store.Close()

	if store.Rebuilt {
		fmt.Fprintln(stderr, "提示: 检测到本地状态库损坏，已重建并将全量重扫")
	}

	deps := agentDepsFunc(layout, cfg)
	ag, err := agent.New(cfg, store, deps, agent.Options{
		ConfigPath: layout.Config(),
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *once {
		if err := ag.RunOnce(ctx); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "单轮扫描与上报完成")
		return nil
	}

	err = ag.Run(ctx)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
