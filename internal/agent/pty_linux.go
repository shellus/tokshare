//go:build linux

package agent

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func openPTY() (ptmx, pts *os.File, err error) {
	masterFd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("打开 /dev/ptmx 失败: %w", err)
	}
	ptmx = os.NewFile(uintptr(masterFd), "/dev/ptmx")
	cleanup := true
	defer func() {
		if cleanup && ptmx != nil {
			_ = ptmx.Close()
		}
	}()

	n, err := unix.IoctlGetUint32(masterFd, unix.TIOCGPTN)
	if err != nil {
		return nil, nil, fmt.Errorf("TIOCGPTN 失败: %w", err)
	}
	if err := unix.IoctlSetPointerInt(masterFd, unix.TIOCSPTLCK, 0); err != nil {
		return nil, nil, fmt.Errorf("TIOCSPTLCK 失败: %w", err)
	}

	slavePath := fmt.Sprintf("/dev/pts/%d", n)
	slaveFd, err := unix.Open(slavePath, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("打开 %s 失败: %w", slavePath, err)
	}
	pts = os.NewFile(uintptr(slaveFd), slavePath)
	cleanup = false
	return ptmx, pts, nil
}
