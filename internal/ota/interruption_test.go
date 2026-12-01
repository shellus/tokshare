package ota

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tokshare/internal/config"
	"tokshare/internal/sqlitedb"
)

func insertStateItem(t *testing.T, layout config.Layout, val string) {
	t.Helper()
	db, err := sqlitedb.Open(layout.StateDB())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO items(val) VALUES (?)`, val); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeInterruption_StepByStep(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real-process interruption tests in short mode")
	}

	buildDir := t.TempDir()
	binV0 := buildFakeAgent(t, buildDir, "v0.1.0", "healthy")
	binV1 := buildFakeAgent(t, buildDir, "v1.0.0", "healthy")
	binV2Good := buildFakeAgent(t, buildDir, "v1.1.0", "healthy")
	binV2Crash := buildFakeAgent(t, buildDir, "v1.2.0", "crash")

	hashV1, _, err := fileSHA256AndSize(binV1)
	if err != nil {
		t.Fatal(err)
	}
	hashV2Good, _, err := fileSHA256AndSize(binV2Good)
	if err != nil {
		t.Fatal(err)
	}
	hashV2Crash, _, err := fileSHA256AndSize(binV2Crash)
	if err != nil {
		t.Fatal(err)
	}

	// 场景 A：备份完 state.db、尚未写 Pending 就中断 -> 旧版照常运行，无黑名单，状态库不动。
	t.Run("interrupt_after_backup_before_pending", func(t *testing.T) {
		layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
		initTestStateDB(t, layout, "row-1")
		tokDst := filepath.Join(layout.Bin(), BinaryName("tokshare", runtime.GOOS))
		if err := ReplaceBinary(binV1, tokDst); err != nil {
			t.Fatal(err)
		}
		if _, err := BackupStateDB(layout); err != nil {
			t.Fatal(err)
		}
		insertStateItem(t, layout, "row-2-after-backup")

		launcher := NewLauncher(LauncherOptions{
			Layout:        layout,
			HealthTimeout: 3 * time.Second,
			PollInterval:  50 * time.Millisecond,
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { _ = launcher.Run(ctx); close(done) }()
		waitForRunLog(t, layout, "v1.0.0 healthy", 5*time.Second)
		cancel()
		<-done

		_, vals := readStateDBState(t, layout)
		if len(vals) != 2 || vals[1] != "row-2-after-backup" {
			t.Fatalf("state.db should remain untouched, got %v", vals)
		}
	})

	// 场景 B：已写 PendingUpgrade、尚未替换 bin/tokshare 就中断（且磁盘上残留更早升级的 v0.1.0 .prev）
	// 期望：launcher 识别为“未替换”，清除 Pending、不进黑名单、不动状态库、绝不误用旧 .prev，继续运行 v1.0.0。
	t.Run("interrupt_after_pending_before_replace_with_stale_prev", func(t *testing.T) {
		layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
		initTestStateDB(t, layout, "row-1")
		tokDst := filepath.Join(layout.Bin(), BinaryName("tokshare", runtime.GOOS))

		// 先放 v0.1.0 再替换为 v1.0.0，故意留下 v0.1.0 的旧 .prev
		if err := ReplaceBinary(binV0, tokDst); err != nil {
			t.Fatal(err)
		}
		if err := ReplaceBinary(binV1, tokDst); err != nil {
			t.Fatal(err)
		}

		hadDB, err := BackupStateDB(layout)
		if err != nil {
			t.Fatal(err)
		}
		// 备份后写入新数据，验证 launcher 绝不会恢复旧 state.db.bak
		insertStateItem(t, layout, "row-2-live")

		// 写入 Pending（模拟 ApplyUpgrade 刚写完 Pending、还未替换二进制就崩溃）
		if err := SaveState(layout, &UpdateState{
			Pending: &PendingUpgrade{
				Version:         "v1.2.0",
				PrevVersion:     "v1.0.0",
				OldSHA256:       hashV1,
				NewSHA256:       hashV2Crash,
				StartedAt:       time.Now().UTC().UnixMilli(),
				CrashCount:      0,
				StateBackupPath: layout.StateBak(),
				HadStateDB:      hadDB,
			},
			LastStatus: "applying:v1.2.0",
		}); err != nil {
			t.Fatal(err)
		}
		// 留下一个中途复制的 .new 文件
		if err := os.WriteFile(tokDst+".new", []byte("partial"), 0o755); err != nil {
			t.Fatal(err)
		}

		launcher := NewLauncher(LauncherOptions{
			Layout:        layout,
			HealthTimeout: 3 * time.Second,
			PollInterval:  50 * time.Millisecond,
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { _ = launcher.Run(ctx); close(done) }()
		waitForRunLog(t, layout, "v1.0.0 healthy", 5*time.Second)
		cancel()
		<-done

		st, err := LoadState(layout)
		if err != nil {
			t.Fatal(err)
		}
		if st.Pending != nil {
			t.Fatalf("Pending should be cleared when binary was not replaced: %+v", st.Pending)
		}
		if st.IsBlacklisted("v1.2.0") {
			t.Fatalf("v1.2.0 must NOT be blacklisted when replacement never happened")
		}
		if _, err := os.Stat(tokDst + ".new"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stray .new should be cleaned up")
		}
		curHash, _, _ := fileSHA256AndSize(tokDst)
		if curHash != hashV1 {
			t.Fatalf("tokshare binary changed unexpectedly (must not roll back to stale v0.1.0 .prev)")
		}
		_, vals := readStateDBState(t, layout)
		if len(vals) != 2 || vals[1] != "row-2-live" {
			t.Fatalf("state.db must NOT be restored when upgrade did not replace binary: %v", vals)
		}
	})

	// 场景 C：在 bin/tokshare -> .prev 之后、.new -> bin/tokshare 之前断电（主程序暂时缺失）
	// 期望：launcher 核对 .prev == OldSHA256 后把 .prev 挪回 bin/tokshare，清 Pending、不进黑名单、不动状态库，继续旧版。
	t.Run("interrupt_mid_swap_missing_main_binary", func(t *testing.T) {
		layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
		initTestStateDB(t, layout, "row-1")
		tokDst := filepath.Join(layout.Bin(), BinaryName("tokshare", runtime.GOOS))
		if err := ReplaceBinary(binV1, tokDst); err != nil {
			t.Fatal(err)
		}
		hadDB, err := BackupStateDB(layout)
		if err != nil {
			t.Fatal(err)
		}
		insertStateItem(t, layout, "row-2-live")

		if err := SaveState(layout, &UpdateState{
			Pending: &PendingUpgrade{
				Version:         "v1.1.0",
				PrevVersion:     "v1.0.0",
				OldSHA256:       hashV1,
				NewSHA256:       hashV2Good,
				StartedAt:       time.Now().UTC().UnixMilli(),
				StateBackupPath: layout.StateBak(),
				HadStateDB:      hadDB,
			},
		}); err != nil {
			t.Fatal(err)
		}

		// 模拟刚执行完 Rename(tokDst, tokDst+".prev") 还没来得及 Rename(staged, tokDst)
		if err := os.Rename(tokDst, tokDst+".prev"); err != nil {
			t.Fatal(err)
		}
		if err := copyFileAtomic(binV2Good, tokDst+".new", 0o755); err != nil {
			t.Fatal(err)
		}

		launcher := NewLauncher(LauncherOptions{
			Layout:        layout,
			HealthTimeout: 3 * time.Second,
			PollInterval:  50 * time.Millisecond,
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { _ = launcher.Run(ctx); close(done) }()
		waitForRunLog(t, layout, "v1.0.0 healthy", 5*time.Second)
		cancel()
		<-done

		st, err := LoadState(layout)
		if err != nil {
			t.Fatal(err)
		}
		if st.Pending != nil || st.IsBlacklisted("v1.1.0") {
			t.Fatalf("unexpected state after mid-swap recovery: %+v", st)
		}
		_, vals := readStateDBState(t, layout)
		if len(vals) != 2 || vals[1] != "row-2-live" {
			t.Fatalf("state.db must NOT be touched on mid-swap recovery: %v", vals)
		}
	})

	// 场景 D：刚完成 bin/tokshare 替换即断电（ApplyUpgrade 还没返回）
	// 期望：由于 Pending 已先于替换落盘，launcher 识别为“已替换”，对健康新版完成确认，对崩溃新版执行回退。
	t.Run("interrupt_right_after_swap_still_has_rollback_protection", func(t *testing.T) {
		layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
		initTestStateDB(t, layout, "before-crash")
		tokDst := filepath.Join(layout.Bin(), BinaryName("tokshare", runtime.GOOS))
		if err := ReplaceBinary(binV1, tokDst); err != nil {
			t.Fatal(err)
		}

		// ApplyUpgrade 先写 Pending 再替换二进制，模拟完整替换后立刻由新 launcher 接管
		if err := ApplyUpgrade(layout, &DownloadedRelease{
			Manifest:    &ReleaseManifest{Version: "v1.2.0", Channel: "stable"},
			TokshareBin: binV2Crash,
		}, "v1.0.0"); err != nil {
			t.Fatal(err)
		}

		rollbackCh := make(chan string, 1)
		launcher := NewLauncher(LauncherOptions{
			Layout:        layout,
			HealthTimeout: 3 * time.Second,
			MaxCrashes:    3,
			PollInterval:  50 * time.Millisecond,
			CrashBackoff:  30 * time.Millisecond,
			OnRollback:    func(ver, reason string) { rollbackCh <- ver + ":" + reason },
		})
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { _ = launcher.Run(ctx); close(done) }()
		select {
		case got := <-rollbackCh:
			if got != "v1.2.0:crash_loop_3" {
				t.Fatalf("got rollback %q", got)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timeout waiting for rollback")
		}
		waitForRunLog(t, layout, "v1.0.0 healthy", 5*time.Second)
		cancel()
		<-done

		uv, vals := readStateDBState(t, layout)
		if uv != 1 || len(vals) != 1 || vals[0] != "before-crash" {
			t.Fatalf("state.db not restored: uv=%d vals=%v", uv, vals)
		}
	})

	// 场景 E：.prev 缺失或 .prev 是更早版本（与 Pending.OldSHA256 不符）导致 RollbackBinary 失败
	// 期望：绝不回退到错误版本、绝不恢复旧 state.db、绝不清 Pending 装作成功！
	t.Run("rollback_failure_preserves_pending_and_does_not_restore_statedb", func(t *testing.T) {
		for _, mode := range []string{"missing_prev", "wrong_prev_hash"} {
			t.Run(mode, func(t *testing.T) {
				layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
				initTestStateDB(t, layout, "before-upgrade")
				tokDst := filepath.Join(layout.Bin(), BinaryName("tokshare", runtime.GOOS))
				if err := ReplaceBinary(binV1, tokDst); err != nil {
					t.Fatal(err)
				}
				if err := ApplyUpgrade(layout, &DownloadedRelease{
					Manifest:    &ReleaseManifest{Version: "v1.2.0", Channel: "stable"},
					TokshareBin: binV2Crash,
				}, "v1.0.0"); err != nil {
					t.Fatal(err)
				}

				if mode == "missing_prev" {
					if err := os.Remove(tokDst + ".prev"); err != nil {
						t.Fatal(err)
					}
				} else {
					// 把 .prev 偷换成更早的 v0.1.0，模拟过期 .prev
					if err := copyFileAtomic(binV0, tokDst+".prev", 0o755); err != nil {
						t.Fatal(err)
					}
				}

				failedCh := make(chan error, 1)
				rolledBack := false
				launcher := NewLauncher(LauncherOptions{
					Layout:        layout,
					HealthTimeout: 3 * time.Second,
					MaxCrashes:    3,
					PollInterval:  50 * time.Millisecond,
					CrashBackoff:  30 * time.Millisecond,
					NormalBackoff: 500 * time.Millisecond,
					OnRollback:    func(string, string) { rolledBack = true },
					OnRollbackFailed: func(_ string, _ string, err error) {
						select {
						case failedCh <- err:
						default:
						}
					},
				})
				ctx, cancel := context.WithCancel(context.Background())
				done := make(chan struct{})
				go func() { _ = launcher.Run(ctx); close(done) }()
				select {
				case err := <-failedCh:
					if !errors.Is(err, ErrPrevMismatch) {
						t.Fatalf("expected ErrPrevMismatch, got %v", err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("timeout waiting for OnRollbackFailed")
				}
				cancel()
				<-done

				if rolledBack {
					t.Fatal("OnRollback must NOT fire when RollbackBinary failed")
				}
				st, err := LoadState(layout)
				if err != nil {
					t.Fatal(err)
				}
				if st.Pending == nil {
					t.Fatal("Pending must NOT be cleared when RollbackBinary failed")
				}
				if !strings.HasPrefix(st.LastStatus, "rollback_failed:") {
					t.Fatalf("expected rollback_failed status, got %q", st.LastStatus)
				}
				// v1.2.0 崩溃前把 user_version 改成了 99；因为二进制没回退成功，状态库绝对不能被悄悄恢复成 v1！
				uv, vals := readStateDBState(t, layout)
				if uv != 99 || len(vals) != 1 || vals[0] != "corrupted-by-v1.2.0" {
					t.Fatalf("state.db MUST NOT be restored when binary rollback failed! got uv=%d vals=%v", uv, vals)
				}
				// 且 bin/tokshare 绝不能变成 v0.1.0
				curHash, _, _ := fileSHA256AndSize(tokDst)
				if curHash != hashV2Crash {
					t.Fatalf("bin/tokshare must remain unchanged on verified rollback refusal")
				}
			})
		}
	})
}
