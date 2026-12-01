//go:build !windows

package install

import "os/exec"

func configureSilentCmd(_ *exec.Cmd) {}
