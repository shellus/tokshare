//go:build windows

package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildWindowsPTYCommand(t *testing.T) {
	app, cmd := buildWindowsPTYCommand(`C:\Users\demo\AppData\Local\agy\proxy-shim\agy.cmd`)
	if !strings.HasSuffix(strings.ToLower(app), "cmd.exe") {
		t.Fatalf("expected cmd.exe for .cmd shim, got %q", app)
	}
	if !strings.Contains(cmd, `/d /c ""C:\Users\demo\AppData\Local\agy\proxy-shim\agy.cmd""`) {
		t.Fatalf("unexpected cmdLine for .cmd shim: %q", cmd)
	}

	app2, cmd2 := buildWindowsPTYCommand(`C:\Program Files\agy\agy.exe`)
	if app2 != `C:\Program Files\agy\agy.exe` || !strings.Contains(cmd2, "agy.exe") {
		t.Fatalf("unexpected exe command: app=%q cmd=%q", app2, cmd2)
	}
}

func TestRunInPTY_WindowsConPTYAndJobKill(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "started.txt")
	script := filepath.Join(dir, "fake-agy.cmd")
	// 写标记文件后长时间阻塞，验证 ConPTY 能执行 .cmd 并在 ctx 取消时通过 Job Object 立即终止进程树。
	// 同时在脚本里输出一段文本，验证 stdout 走 ConPTY 排空而非泄露到父进程管道（STARTF_USESTDHANDLES 回归）。
	content := "@echo off\r\necho CONPTY_ONLY_OUTPUT\r\necho ok > \"" + marker + "\"\r\nping -n 30 127.0.0.1 >nul\r\n"
	if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- runInPTY(ctx, script, dir, os.Environ())
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if _, err := os.Stat(marker); err != nil {
		cancel()
		<-done
		t.Fatalf("ConPTY .cmd script did not create marker: %v", err)
	}

	cancelAt := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if elapsed := time.Since(cancelAt); elapsed > 4*time.Second {
			t.Fatalf("ConPTY cancel took too long: %v", elapsed)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("runInPTY did not exit after ctx cancel")
	}
}
