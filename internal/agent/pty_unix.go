//go:build linux || darwin

package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	ptyRows = 40
	ptyCols = 120
)

func runInPTY(ctx context.Context, binPath, dir string, env []string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	ptmx, pts, err := openPTY()
	if err != nil {
		return err
	}

	_ = unix.IoctlSetWinsize(int(ptmx.Fd()), unix.TIOCSWINSZ, &unix.Winsize{
		Row: ptyRows,
		Col: ptyCols,
	})

	if dir == "" {
		dir = os.TempDir()
	}
	childEnv := withEnvOverride(env, "TERM", "xterm-256color")

	cmd := exec.Command(binPath)
	cmd.Stdin = pts
	cmd.Stdout = pts
	cmd.Stderr = pts
	cmd.Dir = dir
	cmd.Env = childEnv
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}

	if err := cmd.Start(); err != nil {
		_ = pts.Close()
		_ = ptmx.Close()
		return fmt.Errorf("启动 PTY 子进程失败: %w", err)
	}
	// 父进程立即关闭从端，仅由子进程持有。
	_ = pts.Close()

	// 持续丢弃伪终端输出，防止子进程因缓冲区满阻塞；绝不记录任何输出内容。
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		_, _ = io.Copy(io.Discard, ptmx)
	}()

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var runErr error
	select {
	case err := <-waitCh:
		runErr = err
		_ = ptmx.Close()
	case <-ctx.Done():
		pid := cmd.Process.Pid
		// 先向整个进程组发 SIGTERM 并关闭主端触发 SIGHUP，短时等待后强杀进程组。
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		_ = ptmx.Close()

		grace := time.NewTimer(1 * time.Second)
		select {
		case <-waitCh:
			grace.Stop()
		case <-grace.C:
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			killWait := time.NewTimer(3 * time.Second)
			select {
			case <-waitCh:
			case <-killWait.C:
			}
			killWait.Stop()
		}
		runErr = ctx.Err()
	}

	<-drainDone
	return runErr
}

func withEnvOverride(base []string, key, val string) []string {
	if len(base) == 0 {
		base = os.Environ()
	}
	prefix := key + "="
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, kv := range base {
		if strings.HasPrefix(kv, prefix) {
			out = append(out, prefix+val)
			replaced = true
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, prefix+val)
	}
	return out
}
