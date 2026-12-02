//go:build !linux && !darwin && !windows

package agent

import (
	"context"
	"fmt"
	"runtime"
)

func runInPTY(_ context.Context, _, _ string, _ []string) error {
	return fmt.Errorf("当前平台 %s 暂不支持无头伪终端探针", runtime.GOOS)
}
