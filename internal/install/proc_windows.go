//go:build windows

package install

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	createNoWindow  = 0x08000000
	detachedProcess = 0x00000008
)

func configureSilentCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
}

type winProcInfo struct {
	pid  uint32
	path string
}

// stopInstallProcesses 结束可执行文件完整路径属于 installRoot 的所有进程（排除当前进程自身）。
// 优先结束 tokshare-launcher*，再结束其余子进程，并等待进程句柄退出释放文件锁。
func stopInstallProcesses(ctx context.Context, installRoot string) error {
	if strings.TrimSpace(installRoot) == "" {
		return nil
	}
	selfPID := uint32(os.Getpid())

	const maxRounds = 5
	var lastErrs []string

	for round := 0; round < maxRounds; round++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		targets, err := listInstallProcesses(installRoot, selfPID)
		if err != nil {
			return err
		}
		if len(targets) == 0 {
			return nil
		}

		// 优先终止 launcher，避免在终止 agent 后被重新拉起。
		sort.SliceStable(targets, func(i, j int) bool {
			li := isLauncherExe(targets[i].path)
			lj := isLauncherExe(targets[j].path)
			if li != lj {
				return li
			}
			return targets[i].pid < targets[j].pid
		})

		lastErrs = nil
		terminatedAny := false
		for _, p := range targets {
			if err := ctx.Err(); err != nil {
				return err
			}
			ok, err := terminateVerifiedProcess(p.pid, installRoot)
			if err != nil {
				lastErrs = append(lastErrs, fmt.Sprintf("pid=%d(%s): %v", p.pid, filepath.Base(p.path), err))
				continue
			}
			if ok {
				terminatedAny = true
			}
		}

		// 再次确认是否还有新拉起的进程；若本轮未能结束任何剩余进程，不再空转。
		if !terminatedAny && len(lastErrs) > 0 {
			return fmt.Errorf("停止安装目录 %s 下的残留进程失败: %s", installRoot, strings.Join(lastErrs, "; "))
		}
		time.Sleep(100 * time.Millisecond)
	}

	remaining, err := listInstallProcesses(installRoot, selfPID)
	if err != nil {
		return err
	}
	if len(remaining) > 0 {
		var desc []string
		for _, p := range remaining {
			desc = append(desc, fmt.Sprintf("pid=%d(%s)", p.pid, filepath.Base(p.path)))
		}
		return fmt.Errorf("停止安装目录 %s 下的进程超时，仍残留: %s", installRoot, strings.Join(desc, ", "))
	}
	return nil
}

func isLauncherExe(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return strings.HasPrefix(base, "tokshare-launcher")
}

func listInstallProcesses(installRoot string, excludePID uint32) ([]winProcInfo, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("枚举进程快照失败: %w", err)
	}
	defer windows.CloseHandle(snap)

	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := windows.Process32First(snap, &pe); err != nil {
		if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取进程列表失败: %w", err)
	}

	var matched []winProcInfo
	for {
		pid := pe.ProcessID
		if pid != 0 && pid != excludePID {
			if exePath, ok := queryProcessImagePathByPID(pid); ok && isPathWithinDir(exePath, installRoot) {
				matched = append(matched, winProcInfo{pid: pid, path: exePath})
			}
		}
		if err := windows.Process32Next(snap, &pe); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return matched, fmt.Errorf("遍历进程列表失败: %w", err)
		}
	}
	return matched, nil
}

func queryProcessImagePathByPID(pid uint32) (string, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	return queryProcessImagePath(h)
}

func queryProcessImagePath(h windows.Handle) (string, bool) {
	size := uint32(1024)
	for size <= 32768 {
		buf := make([]uint16, size)
		n := size
		err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n)
		if err == nil {
			return windows.UTF16ToString(buf[:n]), true
		}
		if errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			size *= 2
			continue
		}
		return "", false
	}
	return "", false
}

// terminateVerifiedProcess 以 TERMINATE|SYNCHRONIZE 打开进程，再次核对可执行文件路径归属 installRoot 后结束并等待退出。
func terminateVerifiedProcess(pid uint32, installRoot string) (bool, error) {
	h, err := windows.OpenProcess(
		windows.PROCESS_TERMINATE|windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION,
		false,
		pid,
	)
	if err != nil {
		// 进程可能已退出（ERROR_INVALID_PARAMETER），视为无需再杀。
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return false, nil
		}
		return false, err
	}
	defer windows.CloseHandle(h)

	exePath, ok := queryProcessImagePath(h)
	if !ok || !isPathWithinDir(exePath, installRoot) {
		return false, nil
	}

	if err := windows.TerminateProcess(h, 1); err != nil {
		// 若进程恰好已退出，WaitForSingleObject 会立即返回 WAIT_OBJECT_0。
		event, werr := windows.WaitForSingleObject(h, 0)
		if werr == nil && event == windows.WAIT_OBJECT_0 {
			return true, nil
		}
		return false, err
	}

	_, _ = windows.WaitForSingleObject(h, 5000)
	return true, nil
}

// purgeDirectory 删除安装目录。Windows 下若当前正在执行的卸载程序位于 root 内，
// 先把自身改名移出到系统临时目录以便同步清空 root，并在进程退出后由后台命令清理临时副本；
// 跨卷无法改名时则先删净其余文件，再由后台命令在退出后移除剩余目录。
func purgeDirectory(root string) error {
	if root == "" {
		return nil
	}

	selfExe, err := os.Executable()
	if err == nil && isPathWithinDir(selfExe, root) {
		tmpExe := makeTempSelfPath()
		if renameErr := os.Rename(selfExe, tmpExe); renameErr == nil {
			_ = scheduleWindowsDeferredDelete(tmpExe, false)
			return removeAllWithRetry(root, 2*time.Second)
		}
		// 跨卷无法改名：先尽可能删掉除自身外的全部数据，再安排退出后删除剩余目录。
		_ = os.RemoveAll(root)
		if schedErr := scheduleWindowsDeferredDelete(root, true); schedErr != nil {
			return fmt.Errorf("安排退出后删除 %s 失败: %w", root, schedErr)
		}
		return nil
	}

	return removeAllWithRetry(root, 2*time.Second)
}

func makeTempSelfPath() string {
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	name := fmt.Sprintf("tokshare-uninstall-%d-%s.exe", os.Getpid(), hex.EncodeToString(rnd[:]))
	return filepath.Join(os.TempDir(), name)
}

func removeAllWithRetry(root string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		err := os.RemoveAll(root)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return lastErr
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func scheduleWindowsDeferredDelete(target string, isDir bool) error {
	comspec := os.Getenv("ComSpec")
	if comspec == "" {
		comspec = "cmd.exe"
	}
	var cmdLine string
	var envKey string
	if isDir {
		envKey = "TOKSHARE_PURGE_DIR"
		cmdLine = fmt.Sprintf(`"%s" /C "for /L %%i in (1,1,15) do @(rmdir /S /Q "%%TOKSHARE_PURGE_DIR%%" >nul 2>&1 & if not exist "%%TOKSHARE_PURGE_DIR%%" exit /b 0 & ping -n 2 127.0.0.1 >nul)"`, comspec)
	} else {
		envKey = "TOKSHARE_PURGE_FILE"
		cmdLine = fmt.Sprintf(`"%s" /C "for /L %%i in (1,1,15) do @(del /F /Q "%%TOKSHARE_PURGE_FILE%%" >nul 2>&1 & if not exist "%%TOKSHARE_PURGE_FILE%%" exit /b 0 & ping -n 2 127.0.0.1 >nul)"`, comspec)
	}
	cmd := exec.Command(comspec)
	cmd.Dir = os.TempDir()
	cmd.Env = append(os.Environ(), envKey+"="+target)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow | detachedProcess,
		CmdLine:       cmdLine,
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}
