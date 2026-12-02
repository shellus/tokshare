//go:build darwin

package agent

import (
	"bytes"
	"fmt"
	"os"
	"unsafe"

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

	if err := unix.IoctlSetInt(masterFd, unix.TIOCPTYGRANT, 0); err != nil {
		return nil, nil, fmt.Errorf("TIOCPTYGRANT 失败: %w", err)
	}
	if err := unix.IoctlSetInt(masterFd, unix.TIOCPTYUNLK, 0); err != nil {
		return nil, nil, fmt.Errorf("TIOCPTYUNLK 失败: %w", err)
	}

	var nameBuf [128]byte
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(masterFd), uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&nameBuf[0]))); errno != 0 {
		return nil, nil, fmt.Errorf("TIOCPTYGNAME 失败: %w", errno)
	}
	idx := bytes.IndexByte(nameBuf[:], 0)
	if idx <= 0 {
		return nil, nil, fmt.Errorf("TIOCPTYGNAME 返回无效路径")
	}
	slavePath := string(nameBuf[:idx])
	slaveFd, err := unix.Open(slavePath, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("打开 %s 失败: %w", slavePath, err)
	}
	pts = os.NewFile(uintptr(slaveFd), slavePath)
	cleanup = false
	return ptmx, pts, nil
}
