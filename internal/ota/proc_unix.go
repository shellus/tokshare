//go:build !windows

package ota

import "os/exec"

func configureAgentCmd(_ *exec.Cmd) {}
