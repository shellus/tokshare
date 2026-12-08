package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"tokshare/internal/agent"
	"tokshare/internal/config"
	"tokshare/internal/diag"
	"tokshare/internal/ota"
	"tokshare/internal/protocol"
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
	probe := fs.Bool("probe", false, "立即执行一次 Antigravity CLI 额度探针后退出")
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

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	runCtx, cancelRun := context.WithCancel(sigCtx)
	defer cancelRun()

	var restartForUpgrade atomic.Bool

	deps := agentDepsFunc(layout, cfg)
	if deps.AgentVersion == "" {
		deps.AgentVersion = ota.Version
	}
	if deps.Diagnostics == nil {
		agentVersion := deps.AgentVersion
		deps.Diagnostics = func(ctx context.Context, now time.Time) (*protocol.Diagnostics, error) {
			return diag.Collect(ctx, diagSource(layout, store, agentVersion), now)
		}
	}
	if setter, ok := deps.Updater.(interface{ SetOnRestart(func(string)) }); ok {
		setter.SetOnRestart(func(newVer string) {
			fmt.Fprintf(stderr, "提示: OTA 已替换至 %s，准备优雅退出以重启新版\n", newVer)
			restartForUpgrade.Store(true)
			cancelRun()
		})
	}

	ag, err := agent.New(cfg, store, deps, agent.Options{
		ConfigPath:             layout.Config(),
		InitialAssignmentsPath: filepath.Join(layout.Install(), "initial_assignments.json"),
	})
	if err != nil {
		return err
	}

	if *probe {
		st, err := ag.ProbeQuotaOnce(runCtx)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "额度探针完成: 结果=%s 观测=%d 时间=%s\n",
			probeResultLabel(st.LastResult), st.LastObsCount, formatTS(st.LastSuccessAt))
		return nil
	}

	if *once {
		if err := ag.RunOnce(runCtx); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "单轮扫描与上报完成")
		return nil
	}

	err = ag.Run(runCtx)
	if restartForUpgrade.Load() {
		// 先由 defer store.Close() 落盘退出，再以 ExitCodeRestartForUpgrade 通知 launcher 立即重启新版。
		return exitCodeError{code: ota.ExitCodeRestartForUpgrade}
	}
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
