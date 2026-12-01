package hook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"tokshare/internal/config"
	"tokshare/internal/model"
)

// TestHelperStatusLineCmd 充当测试用的“原 statusLine 命令”子进程。
func TestHelperStatusLineCmd(t *testing.T) {
	if os.Getenv("TOKSHARE_HOOK_TEST_HELPER") != "1" {
		return
	}
	in, _ := io.ReadAll(os.Stdin)
	prefix := os.Getenv("TOKSHARE_HOOK_TEST_PREFIX")
	stderrMsg := os.Getenv("TOKSHARE_HOOK_TEST_STDERR")
	_, _ = os.Stdout.Write([]byte(prefix))
	_, _ = os.Stdout.Write(in)
	if stderrMsg != "" {
		_, _ = os.Stderr.Write([]byte(stderrMsg))
	}
	code, _ := strconv.Atoi(os.Getenv("TOKSHARE_HOOK_TEST_EXIT"))
	os.Exit(code)
}

func helperCmdLine(t *testing.T, client model.Client, extraArgs string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" && client != model.ClientClaudeCode {
		cmd := fmt.Sprintf(`"%s" -test.run=^TestHelperStatusLineCmd$`, exe)
		if extraArgs != "" {
			cmd += " " + extraArgs
		}
		return cmd
	}
	if runtime.GOOS == "windows" {
		exe = filepath.ToSlash(exe)
	}
	escaped := "'" + strings.ReplaceAll(exe, "'", `'\''`) + "'"
	cmd := escaped + " -test.run='^TestHelperStatusLineCmd$'"
	if extraArgs != "" {
		cmd += " " + extraArgs
	}
	return cmd
}

func TestRunStatusLine_PreservesStdoutStderrExitCodeAndStdin(t *testing.T) {
	payload := `{"email":"alice@example.com","quota":{"gemini_5h":{"remaining_fraction":0.8}}}`
	cases := []struct {
		name      string
		prefix    string
		stderrMsg string
		exitCode  int
	}{
		{name: "zero_exit_exact_bytes", prefix: "STATUS:", stderrMsg: "", exitCode: 0},
		{name: "nonzero_exit_and_stderr", prefix: "OUT\nLINE2:", stderrMsg: "warn: something", exitCode: 42},
		{name: "exit_code_7_no_newline", prefix: "", stderrMsg: "err", exitCode: 7},
	}

	origCmd := helperCmdLine(t, model.ClientAntigravityCLI, "")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := append(os.Environ(),
				"TOKSHARE_HOOK_TEST_HELPER=1",
				"TOKSHARE_HOOK_TEST_PREFIX="+tc.prefix,
				"TOKSHARE_HOOK_TEST_STDERR="+tc.stderrMsg,
				"TOKSHARE_HOOK_TEST_EXIT="+strconv.Itoa(tc.exitCode),
			)

			// 直接运行原命令作为基准。
			directCmd := shellCommand(context.Background(), model.ClientAntigravityCLI, origCmd, env)
			directCmd.Stdin = strings.NewReader(payload)
			directCmd.Env = env
			var directOut, directErr bytes.Buffer
			directCmd.Stdout = &directOut
			directCmd.Stderr = &directErr
			directCode := 0
			if err := directCmd.Run(); err != nil {
				directCode = directCmd.ProcessState.ExitCode()
			}

			// 经 tokshare hook 外壳转发。
			var spooledClient model.Client
			var spooledRaw []byte
			var hookOut, hookErr bytes.Buffer
			gotCode := RunStatusLine(context.Background(), StatusLineOptions{
				Client:          model.ClientAntigravityCLI,
				OriginalCommand: origCmd,
				Spooler: SpoolFunc(func(c model.Client, raw []byte, _ []string) error {
					spooledClient = c
					spooledRaw = append([]byte(nil), raw...)
					return nil
				}),
				Stdin:  strings.NewReader(payload),
				Stdout: &hookOut,
				Stderr: &hookErr,
				Env:    env,
			})

			if gotCode != directCode || gotCode != tc.exitCode {
				t.Fatalf("exit code = %d, direct = %d, want %d", gotCode, directCode, tc.exitCode)
			}
			if !bytes.Equal(hookOut.Bytes(), directOut.Bytes()) {
				t.Fatalf("stdout mismatch:\ngot:  %q\nwant: %q", hookOut.Bytes(), directOut.Bytes())
			}
			if !bytes.Equal(hookErr.Bytes(), directErr.Bytes()) {
				t.Fatalf("stderr mismatch:\ngot:  %q\nwant: %q", hookErr.Bytes(), directErr.Bytes())
			}
			if spooledClient != model.ClientAntigravityCLI {
				t.Fatalf("spooled client = %q, want %q", spooledClient, model.ClientAntigravityCLI)
			}
			if string(spooledRaw) != payload {
				t.Fatalf("spooled raw = %q, want %q", spooledRaw, payload)
			}
		})
	}
}

func TestRunStatusLine_SpoolErrorPanicAndTimeoutDoNotAffectOriginal(t *testing.T) {
	payload := `{"rate_limits":{"five_hour":{"used_percentage":15}}}`
	origCmd := helperCmdLine(t, model.ClientClaudeCode, "")
	env := append(os.Environ(),
		"TOKSHARE_HOOK_TEST_HELPER=1",
		"TOKSHARE_HOOK_TEST_PREFIX=OK|",
		"TOKSHARE_HOOK_TEST_EXIT=3",
	)

	t.Run("spool_error", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := RunStatusLine(context.Background(), StatusLineOptions{
			Client:          model.ClientClaudeCode,
			OriginalCommand: origCmd,
			Spooler: SpoolFunc(func(model.Client, []byte, []string) error {
				return errors.New("disk full")
			}),
			Stdin:  strings.NewReader(payload),
			Stdout: &out,
			Stderr: &errBuf,
			Env:    env,
		})
		if code != 3 || out.String() != "OK|"+payload || errBuf.Len() != 0 {
			t.Fatalf("unexpected result: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	})

	t.Run("spool_panic", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := RunStatusLine(context.Background(), StatusLineOptions{
			Client:          model.ClientClaudeCode,
			OriginalCommand: origCmd,
			Spooler: SpoolFunc(func(model.Client, []byte, []string) error {
				panic("unexpected panic in spooler")
			}),
			Stdin:  strings.NewReader(payload),
			Stdout: &out,
			Stderr: &errBuf,
			Env:    env,
		})
		if code != 3 || out.String() != "OK|"+payload || errBuf.Len() != 0 {
			t.Fatalf("unexpected result: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
	})

	t.Run("spool_50ms_budget", func(t *testing.T) {
		block := make(chan struct{})
		defer close(block)

		var out, errBuf bytes.Buffer
		start := time.Now()
		code := RunStatusLine(context.Background(), StatusLineOptions{
			Client:          model.ClientAntigravityCLI,
			OriginalCommand: "", // 无原命令时可精确测出 50ms 预算
			Budget:          50 * time.Millisecond,
			Spooler: SpoolFunc(func(model.Client, []byte, []string) error {
				<-block
				return nil
			}),
			Stdin:  strings.NewReader(payload),
			Stdout: &out,
			Stderr: &errBuf,
		})
		elapsed := time.Since(start)
		if code != 0 || out.Len() != 0 || errBuf.Len() != 0 {
			t.Fatalf("unexpected result: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}
		if elapsed > 400*time.Millisecond {
			t.Fatalf("spool budget not enforced: elapsed=%v", elapsed)
		}
	})
}

func TestRunStatusLine_NoOriginalCommandOutputsNothing(t *testing.T) {
	var called bool
	var out, errBuf bytes.Buffer
	code := RunStatusLine(context.Background(), StatusLineOptions{
		Client: model.ClientAntigravityCLI,
		Spooler: SpoolFunc(func(model.Client, []byte, []string) error {
			called = true
			return nil
		}),
		Stdin:  strings.NewReader(`{"email":"bob@example.com"}`),
		Stdout: &out,
		Stderr: &errBuf,
	})
	if code != 0 || !called || out.Len() != 0 || errBuf.Len() != 0 {
		t.Fatalf("code=%d called=%v out=%q err=%q", code, called, out.String(), errBuf.String())
	}
}

func TestSavedStatusLine_RoundTripAndDisabled(t *testing.T) {
	layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}

	f := false
	tr := true
	if err := SaveStatusLineState(layout, SavedStatusLine{
		Client:          model.ClientAntigravityCLI,
		HadOriginal:     true,
		OriginalCommand: "echo hi",
		OriginalEnabled: &f,
	}); err != nil {
		t.Fatal(err)
	}
	st, err := LoadSavedStatusLine(layout, model.ClientAntigravityCLI)
	if err != nil {
		t.Fatal(err)
	}
	if st.ActiveOriginalCommand() != "" {
		t.Fatalf("disabled original command should not be active, got %q", st.ActiveOriginalCommand())
	}

	st.OriginalEnabled = &tr
	if st.ActiveOriginalCommand() != "echo hi" {
		t.Fatalf("enabled original command = %q, want %q", st.ActiveOriginalCommand(), "echo hi")
	}
}

func TestRunStatusLine_ClientSpecificShellSyntax(t *testing.T) {
	// 1. Claude Code 原命令支持 POSIX/Bash 语法（~/.claude/statusline.sh、$HOME、管道、反引号）
	t.Run("claude_bash_home_tilde_and_pipe", func(t *testing.T) {
		if runtime.GOOS == "windows" && FindGitBash(os.Environ()) == "" {
			t.Skip("Git Bash not available on this Windows host")
		}
		fakeHome := t.TempDir()
		claudeDir := filepath.Join(fakeHome, ".claude")
		if err := os.MkdirAll(claudeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		script := filepath.Join(claudeDir, "statusline.sh")
		if err := os.WriteFile(script, []byte("#!/usr/bin/env sh\nread line\nprintf 'SH:%s:%s' \"$TOK_TAG\" \"$line\"\nexit 5\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		homeForShell := fakeHome
		if runtime.GOOS == "windows" {
			homeForShell = filepath.ToSlash(fakeHome)
		}
		env := append(os.Environ(), "HOME="+homeForShell, "TOK_TAG=BASH_OK")

		var out, errBuf bytes.Buffer
		code := RunStatusLine(context.Background(), StatusLineOptions{
			Client:          model.ClientClaudeCode,
			OriginalCommand: `sh ~/.claude/statusline.sh`,
			Stdin:           strings.NewReader("PAYLOAD\n"),
			Stdout:          &out,
			Stderr:          &errBuf,
			Env:             env,
		})
		if code != 5 || out.String() != "SH:BASH_OK:PAYLOAD" {
			t.Fatalf("claude bash script failed: code=%d out=%q err=%q", code, out.String(), errBuf.String())
		}

		// 验证 $HOME 与管道（Git Bash/MSYS2 会把 %TEMP% 映射为 /tmp，按目录尾段校验）
		var out2 bytes.Buffer
		code2 := RunStatusLine(context.Background(), StatusLineOptions{
			Client:          model.ClientClaudeCode,
			OriginalCommand: `printf '%s' "$HOME" | cat`,
			Stdout:          &out2,
			Env:             env,
		})
		tail := filepath.Base(filepath.Dir(fakeHome)) + "/" + filepath.Base(fakeHome)
		if code2 != 0 || !strings.HasSuffix(filepath.ToSlash(out2.String()), tail) {
			t.Fatalf("claude $HOME pipe failed: code=%d out=%q want suffix %q", code2, out2.String(), tail)
		}
	})

	// 2. Antigravity CLI 在 Windows 上按实测走 cmd.exe（支持 %ENV% 变量与带空格路径）
	if runtime.GOOS == "windows" {
		t.Run("antigravity_cli_windows_cmd_env", func(t *testing.T) {
			env := append(os.Environ(), "TOKSHARE_CMD_VAR=AGY_CMD_OK")
			var out bytes.Buffer
			code := RunStatusLine(context.Background(), StatusLineOptions{
				Client:          model.ClientAntigravityCLI,
				OriginalCommand: `echo %TOKSHARE_CMD_VAR%`,
				Stdout:          &out,
				Env:             env,
			})
			if code != 0 || strings.TrimSpace(out.String()) != "AGY_CMD_OK" {
				t.Fatalf("agy cmd failed: code=%d out=%q", code, out.String())
			}
		})
	}
}
