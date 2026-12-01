//go:build windows

package install

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func configureSilentCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}
