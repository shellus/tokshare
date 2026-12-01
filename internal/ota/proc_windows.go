//go:build windows

package ota

import (
	"os/exec"
	"syscall"
)

func configureAgentCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
	}
}
