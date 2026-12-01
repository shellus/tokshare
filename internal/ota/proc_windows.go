//go:build windows

package ota

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func configureAgentCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}
