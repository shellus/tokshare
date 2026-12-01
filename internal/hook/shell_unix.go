//go:build !windows

package hook

import (
	"context"
	"os/exec"

	"tokshare/internal/model"
)

// FindGitBash 仅在 Windows 上用于查找 Git Bash；Unix 平台返回空。
func FindGitBash(_ []string) string { return "" }

func shellCommand(ctx context.Context, client model.Client, command string, _ []string) *exec.Cmd {
	if client == model.ClientClaudeCode {
		if bashPath, err := exec.LookPath("bash"); err == nil {
			return exec.CommandContext(ctx, bashPath, "-c", command)
		}
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}
