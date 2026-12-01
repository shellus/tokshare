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

var (
	// ErrPrevMismatch 表示 .prev 文件缺失或哈希与 Pending.OldSHA256 不一致，拒绝回退。
	ErrPrevMismatch = errors.New("旧版本文件缺失或哈希与升级前不符，拒绝回退")
)

// RollbackBinaryVerified 先校验 <dst>.prev 的 SHA-256 与 expectedPrevSHA256 严格一致，再把 .prev 换回 <dst>。
// 防止回退到更早一次升级残留的无关 .prev 文件。
func RollbackBinaryVerified(dst, expectedPrevSHA256 string) error {
	if expectedPrevSHA256 == "" {
		return fmt.Errorf("%w: 缺少升级前二进制哈希记录", ErrPrevMismatch)
	}
	prev := dst + ".prev"
	prevHash, _, err := fileSHA256AndSize(prev)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPrevMismatch, err)
	}
	if !stringsEqualFoldASCII(prevHash, expectedPrevSHA256) {
		return fmt.Errorf("%w: .prev=%s 期望=%s", ErrPrevMismatch, prevHash, expectedPrevSHA256)
	}
	return RollbackBinary(dst)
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

// ApplyUpgrade 按崩溃安全顺序执行升级：
// 1. 计算旧/新二进制 SHA-256
// 2. 备份 state.db 到 state.db.bak
// 3. 清除旧健康标记并先持久化 PendingUpgrade（含 OldSHA256/NewSHA256）
// 4. 用改名法替换 bin/tokshare（及可选 launcher）
// 任意步骤中断后，launcher 启动均可通过比对当前文件哈希准确判断“已替换”或“未替换”。
func ApplyUpgrade(layout config.Layout, dl *DownloadedRelease, currentVersion string) error {
	if dl == nil || dl.Manifest == nil || dl.TokshareBin == "" {
		return errors.New("无效的下载结果")
	}

	tokDst := filepath.Join(layout.Bin(), BinaryName("tokshare", runtime.GOOS))
	launcherDst := filepath.Join(layout.Bin(), BinaryName("tokshare-launcher", runtime.GOOS))

	newHash, _, err := fileSHA256AndSize(dl.TokshareBin)
	if err != nil {
		return fmt.Errorf("计算新版哈希失败: %w", err)
	}
	var oldHash string
	if h, _, err := fileSHA256AndSize(tokDst); err == nil {
		oldHash = h
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("计算旧版哈希失败: %w", err)
	}

	var oldLauncherHash, newLauncherHash string
	if dl.LauncherBin != "" {
		if h, _, err := fileSHA256AndSize(dl.LauncherBin); err == nil {
			newLauncherHash = h
		}
		if h, _, err := fileSHA256AndSize(launcherDst); err == nil {
			oldLauncherHash = h
		}
	}

	hadDB, err := BackupStateDB(layout)
	if err != nil {
		return fmt.Errorf("升级前备份状态库失败: %w", err)
	}

	// 清除旧版本健康标记，并先于二进制替换写入 PendingUpgrade，避免替换后断电丢失回退保护。
	_ = os.Remove(HealthPath(layout))

	st, err := LoadState(layout)
	if err != nil {
		st = &UpdateState{}
	}
	now := time.Now().UTC().UnixMilli()
	st.Pending = &PendingUpgrade{
		Version:           dl.Manifest.Version,
		PrevVersion:       currentVersion,
		OldSHA256:         oldHash,
		NewSHA256:         newHash,
		OldLauncherSHA256: oldLauncherHash,
		NewLauncherSHA256: newLauncherHash,
		StartedAt:         now,
		CrashCount:        0,
		StateBackupPath:   layout.StateBak(),
		HadStateDB:        hadDB,
	}
	st.AvailableVer = ""
	st.LastStatus = "applying:" + dl.Manifest.Version
	st.LastCheckAt = now
	if err := SaveState(layout, st); err != nil {
		return fmt.Errorf("写入升级待确认状态失败: %w", err)
	}

	if err := ReplaceBinary(dl.TokshareBin, tokDst); err != nil {
		// 替换失败且旧二进制仍在原位时清理 Pending，不污染黑名单也不触碰状态库。
		if curHash, _, hErr := fileSHA256AndSize(tokDst); hErr == nil && oldHash != "" && stringsEqualFoldASCII(curHash, oldHash) {
			st.Pending = nil
			st.LastStatus = "aborted:" + dl.Manifest.Version
			_ = SaveState(layout, st)
		}
		return err
	}

	if dl.LauncherBin != "" {
		if err := ReplaceBinary(dl.LauncherBin, launcherDst); err == nil {
			st.Pending.LauncherUpdated = true
			_ = SaveState(layout, st)
		}
	}
	return nil
}

func stringsEqualFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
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
