//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"debug/pe"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tokshare/internal/config"
	"tokshare/internal/install"
)

const imageSubsystemWindowsGUI = 2

func TestWindowsGUILauncher_ScheduledTaskRunsWindowlessAndLogs(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real Windows GUI launcher scheduled task test in short mode")
	}

	tmp := t.TempDir()
	layout := config.Layout{Root: filepath.Join(tmp, ".tokshare")}
	if err := os.MkdirAll(layout.Bin(), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. 按 release.yml 相同参数构建 windowsgui 子系统的 tokshare-launcher.exe
	launcherExe := filepath.Join(layout.Bin(), "tokshare-launcher.exe")
	buildCmd := exec.Command("go", "build", "-ldflags", "-H=windowsgui", "-o", launcherExe, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build windowsgui launcher failed: %v\n%s", err, string(out))
	}

	// 2. 用 PE 头校验确实为 IMAGE_SUBSYSTEM_WINDOWS_GUI（不会弹出控制台窗口）
	pef, err := pe.Open(launcherExe)
	if err != nil {
		t.Fatal(err)
	}
	var subsystem uint16
	switch oh := pef.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		subsystem = oh.Subsystem
	case *pe.OptionalHeader32:
		subsystem = oh.Subsystem
	default:
		pef.Close()
		t.Fatalf("unexpected PE optional header type %T", pef.OptionalHeader)
	}
	pef.Close()
	if subsystem != imageSubsystemWindowsGUI {
		t.Fatalf("launcher PE subsystem = %d, want %d (IMAGE_SUBSYSTEM_WINDOWS_GUI)", subsystem, imageSubsystemWindowsGUI)
	}

	// 3. 放入一个极简测试用 tokshare.exe，打印日志并写标记文件后常驻（验证 CREATE_NO_WINDOW 子进程）
	markerFile := filepath.Join(layout.Root, "agent-started.txt")
	fakeAgentSrc := filepath.Join(tmp, "fake_agent.go")
	src := `package main
import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)
func main() {
	root := os.Getenv("TOKSHARE_HOME")
	fmt.Println("WINDOWLESS_AGENT_LOG_OK")
	_ = os.WriteFile(filepath.Join(root, "agent-started.txt"), []byte("ok"), 0o600)
	time.Sleep(30 * time.Second)
}
`
	if err := os.WriteFile(fakeAgentSrc, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	tokExe := filepath.Join(layout.Bin(), "tokshare.exe")
	if out, err := exec.Command("go", "build", "-o", tokExe, fakeAgentSrc).CombinedOutput(); err != nil {
		t.Fatalf("build fake agent failed: %v\n%s", err, string(out))
	}

	// 4. 用唯一测试任务名注册真实 Windows 用户级计划任务并立即运行，验证日志落盘后立即停止并删除任务
	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		t.Fatal(err)
	}
	taskName := "tokshare-test-gui-" + hex.EncodeToString(rnd[:])
	autoCfg := install.AutostartConfig{
		OS:          "windows",
		HomeDir:     tmp,
		Layout:      layout,
		LauncherBin: launcherExe,
		TaskName:    taskName,
		CustomHome:  true,
		StartNow:    true,
	}

	defer func() {
		_ = install.UninstallAutostart(context.Background(), autoCfg)
		// 保险起见：终止可能仍挂在后台的测试用 fake tokshare.exe（通过唯一路径匹配，绝不碰其他进程）
		_, _ = exec.Command("powershell", "-NoProfile", "-Command",
			`Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -eq '`+launcherExe+`' -or $_.ExecutablePath -eq '`+tokExe+`' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`).CombinedOutput()
	}()

	if err := install.InstallAutostart(context.Background(), autoCfg); err != nil {
		t.Fatalf("InstallAutostart failed: %v", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(layout.Log()); err == nil && strings.Contains(string(b), "WINDOWLESS_AGENT_LOG_OK") {
			if _, serr := os.Stat(markerFile); serr == nil {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	logBytes, err := os.ReadFile(layout.Log())
	if err != nil || !strings.Contains(string(logBytes), "WINDOWLESS_AGENT_LOG_OK") {
		t.Fatalf("expected agent log to be captured by windowsgui launcher; err=%v log=%q", err, string(logBytes))
	}

	// 立即停止并删除测试计划任务并核验已清除
	if err := install.UninstallAutostart(context.Background(), autoCfg); err != nil {
		t.Fatalf("UninstallAutostart failed: %v", err)
	}
	exists, _ := install.QueryWindowsTask(context.Background(), autoCfg)
	if exists {
		t.Fatalf("test scheduled task %s still exists after uninstall", taskName)
	}
}
