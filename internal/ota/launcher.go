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
	Layout           config.Layout
	AgentArgs        []string      // 默认 ["agent"]
	HealthTimeout    time.Duration // 默认 2 分钟
	MaxCrashes       int           // 默认 3
	PollInterval     time.Duration // 默认 500ms
	CrashBackoff     time.Duration // 默认 1s
	NormalBackoff    time.Duration // 默认 2s
	Stdout           io.Writer
	Stderr           io.Writer
	Logf             func(format string, args ...any)
	OnHealthy        func(version string)
	OnRollback       func(failedVersion, reason string)
	OnRollbackFailed func(failedVersion, reason string, err error)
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

		// 先校验 Pending 状态与磁盘实际二进制是否一致（处理任意步骤中断）。
		st, err := LoadState(l.opts.Layout)
		if err != nil {
			st = &UpdateState{}
		}
		l.reconcilePending(st, tokPath)
		if st.Pending != nil && st.Pending.CrashCount >= l.opts.MaxCrashes {
			if l.rollback(st, fmt.Sprintf("crash_loop_%d", l.opts.MaxCrashes)) {
				continue
			}
			// 回退失败时不得清 Pending 或装作成功，退避等待人工介入或下轮重试。
			if !sleepCtx(ctx, backoff) {
				return nil
			}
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
		l.reconcilePending(st, tokPath)

		if st.Pending != nil {
			if l.tryConfirmHealth(st) {
				backoff = l.opts.NormalBackoff
				continue
			}
			if timedOut {
				if l.rollback(st, "health_timeout") {
					backoff = l.opts.NormalBackoff
					continue
				}
				if !sleepCtx(ctx, backoff) {
					return nil
				}
				continue
			}
			st.Pending.CrashCount++
			st.LastStatus = fmt.Sprintf("crash:%s:%d/%d", st.Pending.Version, st.Pending.CrashCount, l.opts.MaxCrashes)
			_ = SaveState(l.opts.Layout, st)
			l.opts.Logf("launcher: 新版 %s 启动异常退出（code=%d，第 %d/%d 次）",
				st.Pending.Version, exitCode, st.Pending.CrashCount, l.opts.MaxCrashes)

			if st.Pending.CrashCount >= l.opts.MaxCrashes {
				if l.rollback(st, fmt.Sprintf("crash_loop_%d", l.opts.MaxCrashes)) {
					backoff = l.opts.NormalBackoff
					continue
				}
				if !sleepCtx(ctx, backoff) {
					return nil
				}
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

// reconcilePending 根据磁盘上 bin/tokshare 的实际哈希判定“已替换/未替换”：
//   - 未替换（当前仍为 OldSHA256，或替换中途断电导致主程序缺失但 .prev == OldSHA256）：
//     恢复旧主程序（若缺失）、清理 .new、清除 Pending（不进黑名单、不动状态库），继续旧版。
//   - 已替换（当前 == NewSHA256）：保留 Pending，照常健康确认与回退。
//   - 外部替换（既非 OldSHA256 也非 NewSHA256）：清除 Pending，不覆盖外部文件也不动状态库。
func (l *Launcher) reconcilePending(st *UpdateState, tokPath string) {
	if st == nil || st.Pending == nil {
		return
	}
	p := st.Pending
	if p.NewSHA256 == "" && p.OldSHA256 == "" {
		return
	}

	curHash, curErr := fileSHA256Only(tokPath)
	if curErr == nil {
		if p.NewSHA256 != "" && stringsEqualFoldASCII(curHash, p.NewSHA256) {
			return // 已替换为新版，继续正常健康确认/回退流程
		}
		if p.OldSHA256 != "" && stringsEqualFoldASCII(curHash, p.OldSHA256) {
			// 未发生替换：清除 Pending，不进黑名单、不动状态库、不动旧 .prev。
			_ = os.Remove(tokPath + ".new")
			abortedVer := p.Version
			st.Pending = nil
			st.LastStatus = "aborted:" + abortedVer
			_ = SaveState(l.opts.Layout, st)
			l.opts.Logf("launcher: 检测到升级 %s 未完成替换（当前仍为旧版），已清除 Pending 继续运行旧版", abortedVer)
			return
		}
		// 磁盘上的程序既不是旧版也不是待确认的新版（例如被外部手动替换）。
		abortedVer := p.Version
		st.Pending = nil
		st.LastStatus = "aborted_external:" + abortedVer
		_ = SaveState(l.opts.Layout, st)
		l.opts.Logf("launcher: 二进制与 Pending(%s) 均不匹配，已清除 Pending", abortedVer)
		return
	}

	// 主程序缺失：检查是否在 tokshare -> tokshare.prev 之后、tokshare.new -> tokshare 之前中断。
	if errors.Is(curErr, os.ErrNotExist) && p.OldSHA256 != "" {
		prevPath := tokPath + ".prev"
		if prevHash, err := fileSHA256Only(prevPath); err == nil && stringsEqualFoldASCII(prevHash, p.OldSHA256) {
			if err := os.Rename(prevPath, tokPath); err == nil {
				_ = os.Remove(tokPath + ".new")
				abortedVer := p.Version
				st.Pending = nil
				st.LastStatus = "aborted:" + abortedVer
				_ = SaveState(l.opts.Layout, st)
				l.opts.Logf("launcher: 检测到升级 %s 在切换中途中断，已恢复原二进制并清除 Pending", abortedVer)
				return
			}
		}
	}
}

func fileSHA256Only(path string) (string, error) {
	h, _, err := fileSHA256AndSize(path)
	return h, err
}

func (l *Launcher) rollback(st *UpdateState, reason string) bool {
	if st == nil || st.Pending == nil {
		return false
	}
	p := st.Pending
	tokDst := filepath.Join(l.opts.Layout.Bin(), BinaryName("tokshare", runtime.GOOS))
	if err := RollbackBinaryVerified(tokDst, p.OldSHA256); err != nil {
		// 严格规则：RollbackBinary 失败时不得恢复旧状态库、不得清 Pending 装作成功。
		st.LastStatus = fmt.Sprintf("rollback_failed:%s:%v", p.Version, err)
		_ = SaveState(l.opts.Layout, st)
		l.opts.Logf("launcher: 回退主程序失败（保留 Pending 且不恢复状态库）: %v", err)
		if l.opts.OnRollbackFailed != nil {
			l.opts.OnRollbackFailed(p.Version, reason, err)
		}
		return false
	}
	if p.LauncherUpdated && p.OldLauncherSHA256 != "" {
		launcherDst := filepath.Join(l.opts.Layout.Bin(), BinaryName("tokshare-launcher", runtime.GOOS))
		_ = RollbackBinaryVerified(launcherDst, p.OldLauncherSHA256)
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
	return true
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
