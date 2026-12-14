//go:build windows

package install

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestHelperProcess_WindowsInstall(t *testing.T) {
	switch os.Getenv("TOKSHARE_WIN_TEST_HELPER") {
	case "sleep":
		time.Sleep(60 * time.Second)
	case "purge-self":
		root := os.Getenv("TOKSHARE_WIN_TEST_PURGE_ROOT")
		if err := purgeDirectory(root); err != nil {
			t.Fatalf("purgeDirectory(%q) failed: %v", root, err)
		}
	default:
		return
	}
}

func copySelfExe(t *testing.T, dst string) {
	t.Helper()
	src, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestStopInstallProcesses_OnlyKillsTargetInstallDir(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "install-a")
	dirB := filepath.Join(t.TempDir(), "install-b")
	// 故意使用 dirA 的前缀作为 dirAPrefix 兄弟目录，验证不会误杀前缀相似的其他安装。
	dirAPrefix := dirA + "2"

	exeA := filepath.Join(dirA, "bin", "tokshare.exe")
	exeAPrev := filepath.Join(dirA, "bin", "tokshare-launcher.exe.prev")
	exeB := filepath.Join(dirB, "bin", "tokshare.exe")
	exeAPrefix := filepath.Join(dirAPrefix, "bin", "tokshare.exe")

	for _, dst := range []string{exeA, exeAPrev, exeB, exeAPrefix} {
		copySelfExe(t, dst)
	}

	startSleep := func(exe string) (*exec.Cmd, <-chan error) {
		cmd := exec.Command(exe, "-test.run=^TestHelperProcess_WindowsInstall$")
		cmd.Env = append(os.Environ(), "TOKSHARE_WIN_TEST_HELPER=sleep")
		if err := cmd.Start(); err != nil {
			t.Fatalf("start %s failed: %v", exe, err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		return cmd, done
	}

	cmdA, doneA := startSleep(exeA)
	cmdAPrev, doneAPrev := startSleep(exeAPrev)
	cmdB, doneB := startSleep(exeB)
	cmdAPrefix, doneAPrefix := startSleep(exeAPrefix)
	defer func() {
		for _, c := range []*exec.Cmd{cmdA, cmdAPrev, cmdB, cmdAPrefix} {
			if c.Process != nil {
				_ = c.Process.Kill()
			}
		}
	}()

	// 给子进程一点时间完成启动
	time.Sleep(300 * time.Millisecond)

	if err := stopInstallProcesses(context.Background(), dirA); err != nil {
		t.Fatalf("stopInstallProcesses(dirA) failed: %v", err)
	}

	// dirA 下的两个进程必须都已退出
	for name, ch := range map[string]<-chan error{"exeA": doneA, "exeAPrev": doneAPrev} {
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatalf("expected %s inside dirA to be terminated", name)
		}
	}

	// dirB 与 dirA2 的同名进程必须继续存活
	for name, ch := range map[string]<-chan error{"exeB": doneB, "exeAPrefix": doneAPrefix} {
		select {
		case err := <-ch:
			t.Fatalf("process %s outside dirA was unexpectedly terminated (err=%v)", name, err)
		case <-time.After(300 * time.Millisecond):
		}
	}

	// 验证 listInstallProcesses 排除当前进程自身
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	procs, err := listInstallProcesses(filepath.Dir(selfExe), uint32(os.Getpid()))
	if err != nil {
		t.Fatalf("listInstallProcesses failed: %v", err)
	}
	for _, p := range procs {
		if p.pid == uint32(os.Getpid()) {
			t.Fatalf("listInstallProcesses must exclude self pid %d", os.Getpid())
		}
	}
}

func TestPurgeDirectory_SelfInsideInstallDir(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".tokshare")
	selfCopy := filepath.Join(root, "bin", "tokshare.exe")
	copySelfExe(t, selfCopy)

	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(selfCopy, "-test.run=^TestHelperProcess_WindowsInstall$")
	cmd.Env = append(os.Environ(),
		"TOKSHARE_WIN_TEST_HELPER=purge-self",
		"TOKSHARE_WIN_TEST_PURGE_ROOT="+root,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("self-purge subprocess failed: %v\n%s", err, string(out))
	}

	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected install dir %s to be deleted after self-purge, stat err=%v", root, err)
	}
}
