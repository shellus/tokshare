// Package install 实现三平台用户级自启、第三方配置（statusLine 与 App 插件）接入/备份/还原，
// 以及 install / uninstall [--purge] 安装卸载主流程。
package install

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"tokshare/internal/config"
	"tokshare/internal/ota"
)

const (
	DefaultWindowsTaskName   = "tokshare-agent"
	DefaultMacOSLaunchdLabel = "io.tokshare.agent"
	DefaultLinuxSystemdUnit  = "tokshare.service"
)

// CmdRunner 抽象系统命令执行，便于在所有平台上对三平台自启逻辑做单测。
type CmdRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

type execCmdRunner struct{}

func (execCmdRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	configureSilentCmd(cmd)
	return cmd.CombinedOutput()
}

// AutostartConfig 配置三平台用户级自启。
type AutostartConfig struct {
	OS             string // 默认 runtime.GOOS
	HomeDir        string // 默认 os.UserHomeDir()
	Layout         config.Layout
	LauncherBin    string // 默认 <Layout.Bin()>/tokshare-launcher[.exe]
	TaskName       string // Windows 计划任务名，默认 tokshare-agent
	WindowsUser    string // Windows 当前用户（DOMAIN\User），为空时自动取当前用户；非管理员注册 LogonTrigger 必需
	LaunchdLabel   string // macOS LaunchAgent label，默认 io.tokshare.agent
	SystemdService string // Linux systemd user unit 名，默认 tokshare.service
	CustomHome     bool   // 非默认 TOKSHARE_HOME 时在服务配置中显式传递 --home
	XDGConfigHome  string // Linux 测试用覆盖
	UID            string // macOS gui/<uid> 测试用覆盖
	Runner         CmdRunner
	StopProcesses  func(ctx context.Context, installRoot string) error // 可选，默认结束安装目录内残留进程（Windows）
	StartNow       bool                                                // 注册后是否立即拉起（默认由 InstallAutostart 决定；测试可按需开关）
}

func (c AutostartConfig) normalized() (AutostartConfig, error) {
	if c.OS == "" {
		c.OS = runtime.GOOS
	}
	if c.HomeDir == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return c, err
		}
		c.HomeDir = h
	}
	if c.LauncherBin == "" {
		c.LauncherBin = filepath.Join(c.Layout.Bin(), ota.BinaryName("tokshare-launcher", c.OS))
	}
	if c.TaskName == "" {
		c.TaskName = DefaultWindowsTaskName
	}
	if c.LaunchdLabel == "" {
		c.LaunchdLabel = DefaultMacOSLaunchdLabel
	}
	if c.SystemdService == "" {
		c.SystemdService = DefaultLinuxSystemdUnit
	}
	if c.Runner == nil {
		c.Runner = execCmdRunner{}
	}
	return c, nil
}

// LaunchAgentPath 返回 macOS LaunchAgent plist 路径。
func LaunchAgentPath(cfg AutostartConfig) string {
	label := cfg.LaunchdLabel
	if label == "" {
		label = DefaultMacOSLaunchdLabel
	}
	return filepath.Join(cfg.HomeDir, "Library", "LaunchAgents", label+".plist")
}

// SystemdUnitPath 返回 Linux systemd user unit 路径。
func SystemdUnitPath(cfg AutostartConfig) string {
	base := cfg.XDGConfigHome
	if base == "" {
		base = os.Getenv("XDG_CONFIG_HOME")
	}
	if base == "" {
		base = filepath.Join(cfg.HomeDir, ".config")
	}
	svc := cfg.SystemdService
	if svc == "" {
		svc = DefaultLinuxSystemdUnit
	}
	return filepath.Join(base, "systemd", "user", svc)
}

// RenderWindowsTaskXML 生成 Windows 用户级计划任务 XML（无需管理员权限、不限时长、电池可运行）。
func RenderWindowsTaskXML(cfg AutostartConfig) (string, error) {
	cfg, err := cfg.normalized()
	if err != nil {
		return "", err
	}
	winUser := cfg.WindowsUser
	if winUser == "" {
		if u, err := user.Current(); err == nil && u.Username != "" {
			winUser = u.Username
		}
	}
	var argStr string
	if cfg.CustomHome && cfg.Layout.Root != "" {
		argStr = `--home "` + cfg.Layout.Root + `"`
	}
	var cmdBuf, argBuf, userBuf strings.Builder
	_ = xml.EscapeText(&cmdBuf, []byte(cfg.LauncherBin))
	_ = xml.EscapeText(&argBuf, []byte(argStr))
	_ = xml.EscapeText(&userBuf, []byte(winUser))

	argsElem := ""
	if argStr != "" {
		argsElem = "\n      <Arguments>" + argBuf.String() + "</Arguments>"
	}
	userIDElem := ""
	if winUser != "" {
		userIDElem = "\n      <UserId>" + userBuf.String() + "</UserId>"
	}

	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>tokshare agent launcher</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>%s
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">%s
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>true</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>7</Priority>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>999</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%s</Command>%s
    </Exec>
  </Actions>
</Task>
`, userIDElem, userIDElem, cmdBuf.String(), argsElem), nil
}

// RenderMacOSLaunchAgentPlist 生成 macOS LaunchAgent plist。
func RenderMacOSLaunchAgentPlist(cfg AutostartConfig) (string, error) {
	cfg, err := cfg.normalized()
	if err != nil {
		return "", err
	}
	args := []string{cfg.LauncherBin}
	if cfg.CustomHome && cfg.Layout.Root != "" {
		args = append(args, "--home", cfg.Layout.Root)
	}
	var progArgs strings.Builder
	for _, a := range args {
		progArgs.WriteString("    <string>")
		_ = xml.EscapeText(&progArgs, []byte(a))
		progArgs.WriteString("</string>\n")
	}

	var envBlock string
	if cfg.CustomHome && cfg.Layout.Root != "" {
		var eb strings.Builder
		eb.WriteString("  <key>EnvironmentVariables</key>\n  <dict>\n    <key>TOKSHARE_HOME</key>\n    <string>")
		_ = xml.EscapeText(&eb, []byte(cfg.Layout.Root))
		eb.WriteString("</string>\n  </dict>\n")
		envBlock = eb.String()
	}

	var labelEsc, logEsc strings.Builder
	_ = xml.EscapeText(&labelEsc, []byte(cfg.LaunchdLabel))
	_ = xml.EscapeText(&logEsc, []byte(cfg.Layout.Log()))

	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
%s  </array>
%s  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, labelEsc.String(), progArgs.String(), envBlock, logEsc.String(), logEsc.String()), nil
}

// RenderLinuxSystemdUnit 生成 Linux systemd --user 单元文件。
func RenderLinuxSystemdUnit(cfg AutostartConfig) (string, error) {
	cfg, err := cfg.normalized()
	if err != nil {
		return "", err
	}
	execStart := systemdQuote(cfg.LauncherBin)
	envLine := ""
	if cfg.CustomHome && cfg.Layout.Root != "" {
		execStart += " --home " + systemdQuote(cfg.Layout.Root)
		envLine = "Environment=" + systemdQuote("TOKSHARE_HOME="+cfg.Layout.Root) + "\n"
	}
	return fmt.Sprintf(`[Unit]
Description=tokshare agent launcher
After=network-online.target

[Service]
Type=simple
%sExecStart=%s
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
`, envLine, execStart), nil
}

func systemdQuote(s string) string {
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}

// InstallAutostart 按目标操作系统注册用户级自启服务。
func InstallAutostart(ctx context.Context, cfg AutostartConfig) error {
	cfg, err := cfg.normalized()
	if err != nil {
		return err
	}
	switch cfg.OS {
	case "windows":
		return installWindowsTask(ctx, cfg)
	case "darwin":
		return installMacOSLaunchAgent(ctx, cfg)
	case "linux":
		return installLinuxSystemd(ctx, cfg)
	default:
		return fmt.Errorf("不支持的操作系统自启: %s", cfg.OS)
	}
}

// UninstallAutostart 移除用户级自启服务。
func UninstallAutostart(ctx context.Context, cfg AutostartConfig) error {
	cfg, err := cfg.normalized()
	if err != nil {
		return err
	}
	switch cfg.OS {
	case "windows":
		return uninstallWindowsTask(ctx, cfg)
	case "darwin":
		return uninstallMacOSLaunchAgent(ctx, cfg)
	case "linux":
		return uninstallLinuxSystemd(ctx, cfg)
	default:
		return fmt.Errorf("不支持的操作系统自启: %s", cfg.OS)
	}
}

// QueryWindowsTask 查询指定计划任务是否存在（主要用于验证与诊断）。
func QueryWindowsTask(ctx context.Context, cfg AutostartConfig) (bool, error) {
	cfg, err := cfg.normalized()
	if err != nil {
		return false, err
	}
	_, err = cfg.Runner.Run(ctx, "schtasks", "/Query", "/TN", cfg.TaskName)
	if err != nil {
		return false, nil
	}
	return true, nil
}

func installWindowsTask(ctx context.Context, cfg AutostartConfig) error {
	xmlContent, err := RenderWindowsTaskXML(cfg)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.Layout.Install(), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(cfg.Layout.Install(), "task-*.xml")
	if err != nil {
		return err
	}
	xmlPath := tmp.Name()
	defer os.Remove(xmlPath)
	// Windows schtasks /XML 对 UTF-8 XML 需带 UTF-8 BOM 或 UTF-16LE；写入 UTF-16LE BOM 兼容性最佳。
	if _, err := tmp.Write(encodeUTF16LEWithBOM(xmlContent)); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if out, err := cfg.Runner.Run(ctx, "schtasks", "/Create", "/TN", cfg.TaskName, "/XML", xmlPath, "/F"); err != nil {
		return fmt.Errorf("注册 Windows 计划任务失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if cfg.StartNow {
		_, _ = cfg.Runner.Run(ctx, "schtasks", "/Run", "/TN", cfg.TaskName)
	}
	return nil
}

func uninstallWindowsTask(ctx context.Context, cfg AutostartConfig) error {
	_, _ = cfg.Runner.Run(ctx, "schtasks", "/End", "/TN", cfg.TaskName)
	out, delErr := cfg.Runner.Run(ctx, "schtasks", "/Delete", "/TN", cfg.TaskName, "/F")
	if delErr != nil {
		// 若任务本来就不存在，视为幂等成功。
		exists, _ := QueryWindowsTask(ctx, cfg)
		if !exists {
			delErr = nil
		} else {
			delErr = fmt.Errorf("删除 Windows 计划任务失败: %w (%s)", delErr, strings.TrimSpace(string(out)))
		}
	}
	stopFn := cfg.StopProcesses
	if stopFn == nil {
		stopFn = stopInstallProcesses
	}
	stopErr := stopFn(ctx, cfg.Layout.Root)
	if delErr != nil {
		return delErr
	}
	return stopErr
}

func installMacOSLaunchAgent(ctx context.Context, cfg AutostartConfig) error {
	plist, err := RenderMacOSLaunchAgentPlist(cfg)
	if err != nil {
		return err
	}
	dst := LaunchAgentPath(cfg)
	if err := config.WriteFileAtomic(dst, []byte(plist), 0o644); err != nil {
		return err
	}
	uid := cfg.UID
	if uid == "" {
		uid = strconv.Itoa(os.Getuid())
	}
	domain := "gui/" + uid
	_, _ = cfg.Runner.Run(ctx, "launchctl", "bootout", domain, dst)
	if _, err := cfg.Runner.Run(ctx, "launchctl", "bootstrap", domain, dst); err != nil {
		if out, err2 := cfg.Runner.Run(ctx, "launchctl", "load", "-w", dst); err2 != nil {
			return fmt.Errorf("加载 LaunchAgent 失败: %w (%s)", err2, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func uninstallMacOSLaunchAgent(ctx context.Context, cfg AutostartConfig) error {
	dst := LaunchAgentPath(cfg)
	uid := cfg.UID
	if uid == "" {
		uid = strconv.Itoa(os.Getuid())
	}
	domain := "gui/" + uid
	if _, err := cfg.Runner.Run(ctx, "launchctl", "bootout", domain, dst); err != nil {
		_, _ = cfg.Runner.Run(ctx, "launchctl", "unload", "-w", dst)
	}
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func installLinuxSystemd(ctx context.Context, cfg AutostartConfig) error {
	unit, err := RenderLinuxSystemdUnit(cfg)
	if err != nil {
		return err
	}
	dst := SystemdUnitPath(cfg)
	if err := config.WriteFileAtomic(dst, []byte(unit), 0o644); err != nil {
		return err
	}
	if out, err := cfg.Runner.Run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload 失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if out, err := cfg.Runner.Run(ctx, "systemctl", "--user", "enable", "--now", cfg.SystemdService); err != nil {
		return fmt.Errorf("systemctl enable --now 失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	// 未启用 linger 时，用户退出全部会话后服务会停止。失败不影响安装，只提示。
	if out, err := cfg.Runner.Run(ctx, "loginctl", "enable-linger"); err != nil {
		fmt.Fprintf(os.Stderr, "提示: 启用 linger 失败（%s），退出登录后采集会暂停；可手动执行 loginctl enable-linger\n", strings.TrimSpace(string(out)))
	}
	return nil
}

func uninstallLinuxSystemd(ctx context.Context, cfg AutostartConfig) error {
	_, _ = cfg.Runner.Run(ctx, "systemctl", "--user", "disable", "--now", cfg.SystemdService)
	dst := SystemdUnitPath(cfg)
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, _ = cfg.Runner.Run(ctx, "systemctl", "--user", "daemon-reload")
	return nil
}

func encodeUTF16LEWithBOM(s string) []byte {
	// 替换声明为 UTF-16 以匹配 UTF-16LE 字节流。
	s = strings.Replace(s, `encoding="UTF-8"`, `encoding="UTF-16"`, 1)
	runes := []rune(s)
	out := make([]byte, 2, 2+len(runes)*2)
	out[0] = 0xFF
	out[1] = 0xFE
	for _, r := range runes {
		if r <= 0xFFFF {
			out = append(out, byte(r), byte(r>>8))
		} else {
			r -= 0x10000
			hi := 0xD800 + (r >> 10)
			lo := 0xDC00 + (r & 0x3FF)
			out = append(out, byte(hi), byte(hi>>8), byte(lo), byte(lo>>8))
		}
	}
	return out
}
