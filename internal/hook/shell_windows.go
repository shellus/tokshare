//go:build windows

package hook

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"tokshare/internal/model"
)

const createNoWindow = 0x08000000

// FindGitBash 按 Claude Code 在 Windows 上的规则定位 Git Bash：
// 1. 环境变量 CLAUDE_CODE_GIT_BASH_PATH
// 2. PATH 中的 bash.exe（跳过 WSL 的 System32\bash.exe）
// 3. Git for Windows 常见安装路径
func FindGitBash(env []string) string {
	if p := lookupEnv(env, "CLAUDE_CODE_GIT_BASH_PATH"); p != "" {
		if isRegularFile(p) {
			return p
		}
	}
	if p, err := exec.LookPath("bash.exe"); err == nil {
		low := strings.ToLower(filepath.Clean(p))
		if !strings.Contains(low, `\system32\bash.exe`) && !strings.Contains(low, `\sysnative\bash.exe`) && isRegularFile(p) {
			return p
		}
	}
	var candidates []string
	if pf := lookupEnv(env, "ProgramFiles"); pf != "" {
		candidates = append(candidates,
			filepath.Join(pf, "Git", "bin", "bash.exe"),
			filepath.Join(pf, "Git", "usr", "bin", "bash.exe"),
		)
	}
	if pf86 := lookupEnv(env, "ProgramFiles(x86)"); pf86 != "" {
		candidates = append(candidates,
			filepath.Join(pf86, "Git", "bin", "bash.exe"),
			filepath.Join(pf86, "Git", "usr", "bin", "bash.exe"),
		)
	}
	if local := lookupEnv(env, "LOCALAPPDATA"); local != "" {
		candidates = append(candidates,
			filepath.Join(local, "Programs", "Git", "bin", "bash.exe"),
			filepath.Join(local, "Programs", "Git", "usr", "bin", "bash.exe"),
		)
	}
	candidates = append(candidates,
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files\Git\usr\bin\bash.exe`,
		`C:\Program Files (x86)\Git\bin\bash.exe`,
	)
	for _, c := range candidates {
		if isRegularFile(c) {
			return c
		}
	}
	return ""
}

// shellCommand 按各客户端在 Windows 上实测的 statusLine 执行 shell 构造子进程：
//   - Claude Code：优先 Git Bash（bash.exe -c），无 Git Bash 时回退 pwsh / powershell -NoProfile -NonInteractive -Command
//   - Antigravity CLI（及默认）：cmd.exe /d /s /c "..."
//
// 所有子进程均附带 CREATE_NO_WINDOW + HideWindow，避免闪窗。
func shellCommand(ctx context.Context, client model.Client, command string, env []string) *exec.Cmd {
	if client == model.ClientClaudeCode {
		if bashPath := FindGitBash(env); bashPath != "" {
			cmd := exec.CommandContext(ctx, bashPath, "-c", command)
			cmd.SysProcAttr = &syscall.SysProcAttr{
				HideWindow:    true,
				CreationFlags: createNoWindow,
			}
			return cmd
		}
		ps := "powershell.exe"
		if p, err := exec.LookPath("pwsh.exe"); err == nil {
			ps = p
		}
		cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", command)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: createNoWindow,
		}
		return cmd
	}

	comspec := lookupEnv(env, "COMSPEC")
	if comspec == "" {
		comspec = "cmd.exe"
	}
	exe := comspec
	if strings.ContainsAny(exe, " \t") && !strings.HasPrefix(exe, `"`) {
		exe = `"` + exe + `"`
	}
	cmd := exec.CommandContext(ctx, comspec)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
		CmdLine:       exe + ` /d /s /c "` + command + `"`,
	}
	return cmd
}

func lookupEnv(env []string, key string) string {
	for _, kv := range env {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		if strings.EqualFold(kv[:i], key) {
			return kv[i+1:]
		}
	}
	return os.Getenv(key)
}

func isRegularFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}
