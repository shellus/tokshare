//go:build windows

package hook

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	comspec := os.Getenv("COMSPEC")
	if comspec == "" {
		comspec = "cmd.exe"
	}
	exe := comspec
	if strings.ContainsAny(exe, " \t") && !strings.HasPrefix(exe, `"`) {
		exe = `"` + exe + `"`
	}
	cmd := exec.CommandContext(ctx, comspec)
	// 使用 /d 跳过 AutoRun，/s /c "..." 按 cmd 规则剥离最外层引号并原样执行内层命令（支持多组引号路径与参数）。
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
		CmdLine:       exe + ` /d /s /c "` + command + `"`,
	}
	return cmd
}
