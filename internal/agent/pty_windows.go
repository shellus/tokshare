//go:build windows

package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ptyRows                          = 40
	ptyCols                          = 120
	procThreadAttributePseudoConsole = 0x00020016
)

var (
	modKernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procCreatePseudoConsole     = modKernel32.NewProc("CreatePseudoConsole")
	procUpdateProcThreadAttrWin = modKernel32.NewProc("UpdateProcThreadAttribute")
)

func runInPTY(ctx context.Context, binPath, dir string, env []string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := procCreatePseudoConsole.Find(); err != nil {
		return fmt.Errorf("当前 Windows 版本不支持 ConPTY: %w", err)
	}

	var ptyInRead, ptyInWrite windows.Handle
	if err := windows.CreatePipe(&ptyInRead, &ptyInWrite, nil, 0); err != nil {
		return fmt.Errorf("创建 ConPTY 输入管道失败: %w", err)
	}
	defer func() {
		if ptyInRead != 0 {
			_ = windows.CloseHandle(ptyInRead)
		}
		if ptyInWrite != 0 {
			_ = windows.CloseHandle(ptyInWrite)
		}
	}()

	var ptyOutRead, ptyOutWrite windows.Handle
	if err := windows.CreatePipe(&ptyOutRead, &ptyOutWrite, nil, 0); err != nil {
		return fmt.Errorf("创建 ConPTY 输出管道失败: %w", err)
	}
	defer func() {
		if ptyOutWrite != 0 {
			_ = windows.CloseHandle(ptyOutWrite)
		}
		if ptyOutRead != 0 {
			_ = windows.CloseHandle(ptyOutRead)
		}
	}()

	var hPC windows.Handle
	size := windows.Coord{X: ptyCols, Y: ptyRows}
	if err := windows.CreatePseudoConsole(size, ptyInRead, ptyOutWrite, 0, &hPC); err != nil {
		return fmt.Errorf("CreatePseudoConsole 失败: %w", err)
	}
	// ConPTY 已持有输入读端与输出写端，父进程立即关闭自身副本，以便 ClosePseudoConsole 后读端能收到 EOF。
	_ = windows.CloseHandle(ptyInRead)
	ptyInRead = 0
	_ = windows.CloseHandle(ptyOutWrite)
	ptyOutWrite = 0

	attrList, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		windows.ClosePseudoConsole(hPC)
		return fmt.Errorf("初始化 ProcThreadAttributeList 失败: %w", err)
	}
	defer attrList.Delete()

	// 按微软文档，PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE 的 lpValue 直接传 HPCON 句柄值本身，
	// 经 LazyProc.Call 传递 uintptr 可避免 unsafe.Pointer 转换告警。
	r1, _, uerr := procUpdateProcThreadAttrWin.Call(
		uintptr(unsafe.Pointer(attrList.List())),
		0,
		procThreadAttributePseudoConsole,
		uintptr(hPC),
		unsafe.Sizeof(hPC),
		0,
		0,
	)
	if r1 == 0 {
		windows.ClosePseudoConsole(hPC)
		return fmt.Errorf("UpdateProcThreadAttribute 失败: %w", uerr)
	}

	// Job Object 确保终止或关闭时一并结束 cmd.exe / proxy-shim / agy.exe 及其全部子进程。
	job, err := createKillOnCloseJob()
	if err != nil {
		windows.ClosePseudoConsole(hPC)
		return err
	}
	defer func() {
		if job != 0 {
			_ = windows.CloseHandle(job)
		}
	}()

	appName, cmdLine := buildWindowsPTYCommand(binPath)
	appNamePtr, err := windows.UTF16PtrFromString(appName)
	if err != nil {
		windows.ClosePseudoConsole(hPC)
		return err
	}
	cmdLinePtr, err := windows.UTF16PtrFromString(cmdLine)
	if err != nil {
		windows.ClosePseudoConsole(hPC)
		return err
	}

	if dir == "" {
		dir = os.TempDir()
	}
	dirPtr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		windows.ClosePseudoConsole(hPC)
		return err
	}

	envBlock := createWindowsEnvBlock(env)
	var envPtr *uint16
	if len(envBlock) > 0 {
		envPtr = &envBlock[0]
	}

	var si windows.StartupInfoEx
	si.StartupInfo.Cb = uint32(unsafe.Sizeof(si))
	// 显式置 STARTF_USESTDHANDLES 且标准句柄留 0：当父进程（如后台服务/计划任务）自身
	// 持有管道重定向的 stdio 时，防止子进程继承父进程的管道而绕过 ConPTY 导致非 TTY 模式。
	si.StartupInfo.Flags = windows.STARTF_USESTDHANDLES
	si.ProcThreadAttributeList = attrList.List()

	var pi windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_SUSPENDED | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcess(
		appNamePtr,
		cmdLinePtr,
		nil,
		nil,
		false,
		flags,
		envPtr,
		dirPtr,
		&si.StartupInfo,
		&pi,
	); err != nil {
		windows.ClosePseudoConsole(hPC)
		return fmt.Errorf("CreateProcess 启动 ConPTY 子进程失败: %w", err)
	}

	jobAssigned := true
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		jobAssigned = false
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Thread)
		_ = windows.CloseHandle(pi.Process)
		windows.ClosePseudoConsole(hPC)
		return fmt.Errorf("ResumeThread 失败: %w", err)
	}
	_ = windows.CloseHandle(pi.Thread)
	defer func() { _ = windows.CloseHandle(pi.Process) }()

	// 持续丢弃 ConPTY 输出，防止子进程阻塞且防止 ClosePseudoConsole 死锁；绝不记录任何输出内容。
	outFile := os.NewFile(uintptr(ptyOutRead), "conpty-out")
	ptyOutRead = 0 // 由 outFile 接管关闭
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		_, _ = io.Copy(io.Discard, outFile)
	}()

	waitCh := make(chan error, 1)
	go func() {
		_, werr := windows.WaitForSingleObject(pi.Process, windows.INFINITE)
		if werr != nil {
			waitCh <- werr
			return
		}
		var code uint32
		if gerr := windows.GetExitCodeProcess(pi.Process, &code); gerr == nil && code != 0 {
			waitCh <- fmt.Errorf("进程退出码 %d", code)
			return
		}
		waitCh <- nil
	}()

	var runErr error
	select {
	case err := <-waitCh:
		runErr = err
	case <-ctx.Done():
		if jobAssigned {
			_ = windows.TerminateJobObject(job, 1)
		} else {
			_ = windows.TerminateProcess(pi.Process, 1)
		}
		killWait := time.NewTimer(3 * time.Second)
		select {
		case <-waitCh:
		case <-killWait.C:
		}
		killWait.Stop()
		runErr = ctx.Err()
	}

	// 关闭顺序：先关闭输入写端与 ConPTY（此时读端仍在排空，避免死锁），再等排空完成并关闭读端。
	if ptyInWrite != 0 {
		_ = windows.CloseHandle(ptyInWrite)
		ptyInWrite = 0
	}
	windows.ClosePseudoConsole(hPC)
	_ = outFile.Close()
	<-drainDone
	return runErr
}

func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("CreateJobObject 失败: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("SetInformationJobObject 失败: %w", err)
	}
	return job, nil
}

// buildWindowsPTYCommand 兼容 .cmd/.bat（例如 AppData/Local/agy/proxy-shim/agy.cmd）与直接可执行文件。
func buildWindowsPTYCommand(binPath string) (appName, cmdLine string) {
	ext := strings.ToLower(filepath.Ext(binPath))
	if ext == ".cmd" || ext == ".bat" {
		comspec := os.Getenv("ComSpec")
		if comspec == "" {
			comspec = `C:\Windows\System32\cmd.exe`
		}
		// cmd /d /c ""C:\path\agy.cmd"" 在路径含或不含空格时均能稳定执行。
		return comspec, fmt.Sprintf(`%s /d /c ""%s""`, syscall.EscapeArg(comspec), binPath)
	}
	return binPath, syscall.EscapeArg(binPath)
}

func createWindowsEnvBlock(env []string) []uint16 {
	if len(env) == 0 {
		env = os.Environ()
	}
	sorted := make([]string, 0, len(env))
	for _, kv := range env {
		if kv == "" {
			continue
		}
		sorted = append(sorted, kv)
	}
	sort.Slice(sorted, func(i, j int) bool {
		ki, _, _ := strings.Cut(sorted[i], "=")
		kj, _, _ := strings.Cut(sorted[j], "=")
		return strings.ToUpper(ki) < strings.ToUpper(kj)
	})
	var out []uint16
	for _, kv := range sorted {
		out = append(out, utf16.Encode([]rune(kv))...)
		out = append(out, 0)
	}
	if len(out) == 0 {
		out = append(out, 0)
	}
	out = append(out, 0)
	return out
}
