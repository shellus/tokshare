package ota

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"tokshare/internal/config"
)

// LauncherOptions 配置 tokshare-launcher 的进程监控与回退参数。
type LauncherOptions struct {
	Layout        config.Layout
	AgentArgs     []string      // 默认 ["agent"]
	HealthTimeout time.Duration // 默认 2 分钟
	MaxCrashes    int           // 默认 3
	PollInterval  time.Duration // 默认 500ms
	CrashBackoff  time.Duration // 默认 1s
	NormalBackoff time.Duration // 默认 2s
	Stdout        io.Writer
	Stderr        io.Writer
	Logf          func(format string, args ...any)
	OnHealthy     func(version string)
	OnRollback    func(failedVersion, reason string)
}

// Launcher 持续拉起 bin/tokshare agent，负责升级后的健康确认与失败自动回退。
type Launcher struct {
	opts LauncherOptions
}

func NewLauncher(opts LauncherOptions) *Launcher {
	if len(opts.AgentArgs) == 0 {
		opts.AgentArgs = []string{"agent"}
	}
	if opts.HealthTimeout <= 0 {
		opts.HealthTimeout = DefaultHealthTimeout
	}
	if opts.MaxCrashes <= 0 {
		opts.MaxCrashes = DefaultMaxCrashes
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = 500 * time.Millisecond
	}
	if opts.CrashBackoff <= 0 {
		opts.CrashBackoff = time.Second
	}
	if opts.NormalBackoff <= 0 {
		opts.NormalBackoff = 2 * time.Second
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	return &Launcher{opts: opts}
}

// Run 阻塞运行，直到 ctx 取消。
func (l *Launcher) Run(ctx context.Context) error {
	tokPath := filepath.Join(l.opts.Layout.Bin(), BinaryName("tokshare", runtime.GOOS))
	backoff := l.opts.NormalBackoff

	for {
		if ctx.Err() != nil {
			return nil
		}

		// 若尚未启动就已超过崩溃阈值，先回退再拉起。
		st, err := LoadState(l.opts.Layout)
		if err != nil {
			st = &UpdateState{}
		}
		if st.Pending != nil && st.Pending.CrashCount >= l.opts.MaxCrashes {
			l.rollback(st, fmt.Sprintf("crash_loop_%d", l.opts.MaxCrashes))
			continue
		}

		startedAt := time.Now()
		exitCode, restartReq, timedOut, startErr := l.runOnce(ctx, tokPath, st.Pending)
		if ctx.Err() != nil {
			return nil
		}

		if startErr != nil {
			l.opts.Logf("launcher: 启动 %s 失败: %v", tokPath, startErr)
		}

		if restartReq || exitCode == ExitCodeRestartForUpgrade {
			l.opts.Logf("launcher: 收到升级重启请求，立即重启新版")
			backoff = l.opts.NormalBackoff
			continue
		}

		// 重新读取状态以感知运行期间是否已完成健康确认或外部发起新升级。
		st, err = LoadState(l.opts.Layout)
		if err != nil {
			st = &UpdateState{}
		}

		if st.Pending != nil {
			if l.tryConfirmHealth(st) {
				backoff = l.opts.NormalBackoff
				continue
			}
			if timedOut {
				l.rollback(st, "health_timeout")
				backoff = l.opts.NormalBackoff
				continue
			}
			st.Pending.CrashCount++
			st.LastStatus = fmt.Sprintf("crash:%s:%d/%d", st.Pending.Version, st.Pending.CrashCount, l.opts.MaxCrashes)
			_ = SaveState(l.opts.Layout, st)
			l.opts.Logf("launcher: 新版 %s 启动异常退出（code=%d，第 %d/%d 次）",
				st.Pending.Version, exitCode, st.Pending.CrashCount, l.opts.MaxCrashes)

			if st.Pending.CrashCount >= l.opts.MaxCrashes {
				l.rollback(st, fmt.Sprintf("crash_loop_%d", l.opts.MaxCrashes))
				backoff = l.opts.NormalBackoff
				continue
			}
			if !sleepCtx(ctx, l.opts.CrashBackoff) {
				return nil
			}
			continue
		}

		// 正常态（无 pending 升级）意外退出：退避重启。
		if time.Since(startedAt) > time.Minute {
			backoff = l.opts.NormalBackoff
		}
		if !sleepCtx(ctx, backoff) {
			return nil
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
		}
	}
}

func (l *Launcher) runOnce(ctx context.Context, tokPath string, pending *PendingUpgrade) (exitCode int, restartReq bool, timedOut bool, startErr error) {
	cmd := exec.Command(tokPath, l.opts.AgentArgs...)
	cmd.Env = withEnv(os.Environ(), "TOKSHARE_HOME", l.opts.Layout.Root)
	cmd.Stdout = l.opts.Stdout
	cmd.Stderr = l.opts.Stderr
	configureAgentCmd(cmd)

	if err := cmd.Start(); err != nil {
		return 1, false, false, err
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	ticker := time.NewTicker(l.opts.PollInterval)
	defer ticker.Stop()

	var healthTimer *time.Timer
	var healthCh <-chan time.Time
	watchingPending := pending != nil
	if watchingPending {
		healthTimer = time.NewTimer(l.opts.HealthTimeout)
		defer healthTimer.Stop()
		healthCh = healthTimer.C
	}

	for {
		select {
		case <-ctx.Done():
			terminateProcess(cmd)
			<-waitCh
			return 0, false, false, nil

		case err := <-waitCh:
			if ConsumeRestartRequest(l.opts.Layout) {
				return 0, true, false, nil
			}
			if err == nil {
				return 0, false, false, nil
			}
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				return exitErr.ExitCode(), false, false, nil
			}
			return 1, false, false, nil

		case <-healthCh:
			// 超时前再最后检查一次健康标记。
			if st, err := LoadState(l.opts.Layout); err == nil && st.Pending != nil && l.tryConfirmHealth(st) {
				watchingPending = false
				healthCh = nil
				continue
			}
			l.opts.Logf("launcher: 新版在 %v 内未写入健康标记，中止并回退", l.opts.HealthTimeout)
			terminateProcess(cmd)
			<-waitCh
			return 1, false, true, nil

		case <-ticker.C:
			if ConsumeRestartRequest(l.opts.Layout) {
				terminateProcess(cmd)
				<-waitCh
				return 0, true, false, nil
			}
			if watchingPending {
				if st, err := LoadState(l.opts.Layout); err == nil {
					if st.Pending == nil || l.tryConfirmHealth(st) {
						watchingPending = false
						if healthTimer != nil {
							healthTimer.Stop()
						}
						healthCh = nil
					}
				}
			}
		}
	}
}

func (l *Launcher) tryConfirmHealth(st *UpdateState) bool {
	if st == nil || st.Pending == nil {
		return false
	}
	m, err := LoadHealthMarker(l.opts.Layout)
	if err != nil {
		return false
	}
	if m.Version != st.Pending.Version || m.At < st.Pending.StartedAt {
		return false
	}
	confirmedVer := m.Version
	st.Pending = nil
	st.LastStatus = "ok:" + confirmedVer
	_ = SaveState(l.opts.Layout, st)
	l.opts.Logf("launcher: 新版 %s 健康确认通过", confirmedVer)
	if l.opts.OnHealthy != nil {
		l.opts.OnHealthy(confirmedVer)
	}
	return true
}

func (l *Launcher) rollback(st *UpdateState, reason string) {
	if st == nil || st.Pending == nil {
		return
	}
	p := st.Pending
	tokDst := filepath.Join(l.opts.Layout.Bin(), BinaryName("tokshare", runtime.GOOS))
	if err := RollbackBinary(tokDst); err != nil {
		l.opts.Logf("launcher: 回退主程序失败: %v", err)
	}
	if p.LauncherUpdated {
		launcherDst := filepath.Join(l.opts.Layout.Bin(), BinaryName("tokshare-launcher", runtime.GOOS))
		_ = RollbackBinary(launcherDst)
	}
	if err := RestoreStateDB(l.opts.Layout, p.StateBackupPath, p.HadStateDB); err != nil {
		l.opts.Logf("launcher: 恢复状态库失败: %v", err)
	}
	_ = os.Remove(HealthPath(l.opts.Layout))

	now := time.Now().UTC().UnixMilli()
	st.AddBlacklist(p.Version, reason, now)
	st.LastStatus = fmt.Sprintf("rollback:%s->%s:%s", p.Version, p.PrevVersion, reason)
	st.Pending = nil
	_ = SaveState(l.opts.Layout, st)
	l.opts.Logf("launcher: 已回退 %s -> %s（原因: %s），已加入黑名单", p.Version, p.PrevVersion, reason)
	if l.opts.OnRollback != nil {
		l.opts.OnRollback(p.Version, reason)
	}
}

func terminateProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func withEnv(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, e := range env {
		if strings.HasPrefix(e, prefix) || (runtime.GOOS == "windows" && strings.EqualFold(e[:min(len(e), len(prefix))], prefix)) {
			out = append(out, prefix+val)
			replaced = true
		} else {
			out = append(out, e)
		}
	}
	if !replaced {
		out = append(out, prefix+val)
	}
	return out
}
