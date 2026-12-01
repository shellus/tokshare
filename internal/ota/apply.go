package ota

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"tokshare/internal/config"
	"tokshare/internal/sqlitedb"
)

// BackupStateDB 把 state.db 备份到 state.db.bak，供升级失败回退时恢复。
// 优先通过 SQLite VACUUM INTO 一致性快照（自动合并 WAL），失败时退化为文件复制。
func BackupStateDB(layout config.Layout) (hadDB bool, err error) {
	src := layout.StateDB()
	if _, statErr := os.Stat(src); errors.Is(statErr, os.ErrNotExist) {
		return false, nil
	} else if statErr != nil {
		return false, statErr
	}

	dst := layout.StateBak()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return true, err
	}
	tmp := dst + ".tmp"
	_ = os.Remove(tmp)

	// 尝试用 SQLite VACUUM INTO 生成自包含快照。
	if db, openErr := sqlitedb.OpenReadOnly(src); openErr == nil {
		_, vacErr := db.Exec("VACUUM INTO ?", tmp)
		_ = db.Close()
		if vacErr == nil {
			if err := os.Rename(tmp, dst); err != nil {
				_ = os.Remove(tmp)
				return true, err
			}
			return true, nil
		}
		_ = os.Remove(tmp)
	}

	// 回退到原子文件复制（例如测试或非标准场景）。
	if err := copyFileAtomic(src, dst, 0o600); err != nil {
		return true, err
	}
	return true, nil
}

// RestoreStateDB 从备份恢复状态库，并清理残留的 -wal/-shm 文件。
func RestoreStateDB(layout config.Layout, backupPath string, hadDB bool) error {
	dst := layout.StateDB()
	_ = os.Remove(dst + "-wal")
	_ = os.Remove(dst + "-shm")

	if !hadDB {
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if backupPath == "" {
		backupPath = layout.StateBak()
	}
	if _, err := os.Stat(backupPath); err != nil {
		return fmt.Errorf("状态库备份不存在: %w", err)
	}
	return copyFileAtomic(backupPath, dst, 0o600)
}

// ReplaceBinary 用改名法替换可执行文件（Windows 允许改名正在运行的 .exe）。
// 旧文件改名为 <dst>.prev，再放入新文件；若放入失败则自动换回旧文件。
func ReplaceBinary(newSrc, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	staged := dst + ".new"
	prev := dst + ".prev"

	if err := copyFileAtomic(newSrc, staged, 0o755); err != nil {
		return fmt.Errorf("准备新二进制失败: %w", err)
	}

	hadOld := false
	if _, err := os.Stat(dst); err == nil {
		hadOld = true
		// 清理上一次残留的 .prev（Windows 若仍被旧进程占用则改名让位）。
		if err := os.Remove(prev); err != nil && !errors.Is(err, os.ErrNotExist) {
			_ = os.Rename(prev, prev+".old")
		}
		if err := os.Rename(dst, prev); err != nil {
			_ = os.Remove(staged)
			return fmt.Errorf("备份旧二进制失败: %w", err)
		}
	}

	if err := os.Rename(staged, dst); err != nil {
		_ = os.Remove(staged)
		if hadOld {
			_ = os.Rename(prev, dst)
		}
		return fmt.Errorf("替换新二进制失败: %w", err)
	}
	return nil
}

// RollbackBinary 把 <dst>.prev 换回 <dst>。
func RollbackBinary(dst string) error {
	prev := dst + ".prev"
	if _, err := os.Stat(prev); err != nil {
		return fmt.Errorf("缺少可回退的旧版本 %s: %w", prev, err)
	}
	failed := dst + ".failed"
	_ = os.Remove(failed)
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, failed); err != nil {
			return fmt.Errorf("移开失败版本出错: %w", err)
		}
	}
	if err := os.Rename(prev, dst); err != nil {
		_ = os.Rename(failed, dst)
		return fmt.Errorf("恢复旧版本出错: %w", err)
	}
	_ = os.Remove(failed)
	return nil
}

// ApplyUpgrade 备份状态库、记录 PendingUpgrade、清除旧健康标记并用改名法替换 bin/tokshare（及 launcher）。
func ApplyUpgrade(layout config.Layout, dl *DownloadedRelease, currentVersion string) error {
	if dl == nil || dl.Manifest == nil || dl.TokshareBin == "" {
		return errors.New("无效的下载结果")
	}

	hadDB, err := BackupStateDB(layout)
	if err != nil {
		return fmt.Errorf("升级前备份状态库失败: %w", err)
	}

	tokDst := filepath.Join(layout.Bin(), BinaryName("tokshare", runtime.GOOS))
	if err := ReplaceBinary(dl.TokshareBin, tokDst); err != nil {
		return err
	}

	launcherUpdated := false
	if dl.LauncherBin != "" {
		launcherDst := filepath.Join(layout.Bin(), BinaryName("tokshare-launcher", runtime.GOOS))
		if err := ReplaceBinary(dl.LauncherBin, launcherDst); err == nil {
			launcherUpdated = true
		}
	}

	// 清除旧版本的健康标记，迫使新版本在 2 分钟内重新写健康标记。
	_ = os.Remove(HealthPath(layout))

	st, err := LoadState(layout)
	if err != nil {
		st = &UpdateState{}
	}
	st.Pending = &PendingUpgrade{
		Version:         dl.Manifest.Version,
		PrevVersion:     currentVersion,
		StartedAt:       time.Now().UTC().UnixMilli(),
		CrashCount:      0,
		StateBackupPath: layout.StateBak(),
		HadStateDB:      hadDB,
		LauncherUpdated: launcherUpdated,
	}
	st.AvailableVer = ""
	st.LastStatus = "applying:" + dl.Manifest.Version
	st.LastCheckAt = time.Now().UTC().UnixMilli()
	if err := SaveState(layout, st); err != nil {
		return err
	}
	return nil
}

// CheckAndApply 执行一次完整的“检查 -> 下载验签 -> 自检 -> 替换”流程。
// 返回升级后的版本号；若无需升级返回 ("", nil)。
func CheckAndApply(ctx context.Context, layout config.Layout, opts FetchOptions) (string, error) {
	st, err := LoadState(layout)
	if err != nil {
		st = &UpdateState{}
	}
	opts.State = st
	if opts.TempRoot == "" {
		opts.TempRoot = filepath.Join(layout.Update(), "tmp")
	}
	dl, err := DownloadAndVerify(ctx, opts)
	if err != nil {
		if errors.Is(err, ErrVersionNotNewer) {
			return "", nil
		}
		return "", err
	}
	defer dl.Cleanup()

	if err := ApplyUpgrade(layout, dl, opts.CurrentVersion); err != nil {
		return "", err
	}
	return dl.Manifest.Version, nil
}

func copyFileAtomic(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tokshare-copy-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, dst)
}
