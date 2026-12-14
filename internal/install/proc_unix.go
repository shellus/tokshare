//go:build !windows

package install

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

func configureSilentCmd(_ *exec.Cmd) {}

func stopInstallProcesses(_ context.Context, _ string) error { return nil }

func purgeDirectory(root string) error {
	if root == "" {
		return nil
	}
	err := os.RemoveAll(root)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
