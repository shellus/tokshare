package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"tokshare/internal/sqlitedb"
)

// BackupDatabase 使用 SQLite 在线 VACUUM INTO 导出一致性快照，并以只读方式打开校验完整性后原子落盘。
func BackupDatabase(ctx context.Context, dbPath, destPath string) error {
	dbPath = strings.TrimSpace(dbPath)
	destPath = strings.TrimSpace(destPath)
	if dbPath == "" {
		return errors.New("backup: 缺少源数据库路径")
	}
	if destPath == "" {
		return errors.New("backup: 缺少备份目标路径")
	}

	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		return fmt.Errorf("backup: 解析源路径失败: %w", err)
	}
	absDest, err := filepath.Abs(destPath)
	if err != nil {
		return fmt.Errorf("backup: 解析目标路径失败: %w", err)
	}
	if absDB == absDest {
		return errors.New("backup: 目标路径不能与源数据库相同")
	}

	srcInfo, err := os.Stat(absDB)
	if err != nil {
		return fmt.Errorf("backup: 源数据库不可访问: %w", err)
	}
	if srcInfo.IsDir() {
		return errors.New("backup: 源数据库路径不能为目录")
	}
	if destInfo, derr := os.Stat(absDest); derr == nil {
		if destInfo.IsDir() {
			return errors.New("backup: 目标路径不能为目录")
		}
		if os.SameFile(srcInfo, destInfo) {
			return errors.New("backup: 目标路径不能指向源数据库")
		}
	}

	destDir := filepath.Dir(absDest)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return fmt.Errorf("backup: 创建备份目录失败: %w", err)
	}

	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return fmt.Errorf("backup: 生成临时文件名失败: %w", err)
	}
	tmpPath := filepath.Join(destDir, ".tokshare-backup-"+hex.EncodeToString(rnd)+".tmp")
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	srcDB, err := sqlitedb.Open(absDB)
	if err != nil {
		return fmt.Errorf("backup: 打开源数据库失败: %w", err)
	}
	_, execErr := srcDB.ExecContext(ctx, "VACUUM INTO ?", tmpPath)
	_ = srcDB.Close()
	if execErr != nil {
		return fmt.Errorf("backup: VACUUM INTO 执行失败: %w", execErr)
	}

	if err := verifyBackupDatabase(ctx, tmpPath); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o600)
	if err := os.Rename(tmpPath, absDest); err != nil {
		return fmt.Errorf("backup: 原子落盘失败: %w", err)
	}
	cleanup = false
	return nil
}

func verifyBackupDatabase(ctx context.Context, path string) error {
	chkDB, err := sqlitedb.OpenReadOnly(path)
	if err != nil {
		return fmt.Errorf("backup: 校验打开备份库失败: %w", err)
	}
	defer chkDB.Close()

	var quickCheck string
	if err := chkDB.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&quickCheck); err != nil {
		return fmt.Errorf("backup: 校验 quick_check 失败: %w", err)
	}
	if strings.ToLower(strings.TrimSpace(quickCheck)) != "ok" {
		return fmt.Errorf("backup: 备份库完整性校验失败: %s", quickCheck)
	}

	var userVersion int
	if err := chkDB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&userVersion); err != nil {
		return fmt.Errorf("backup: 读取 user_version 失败: %w", err)
	}
	if userVersion <= 0 {
		return fmt.Errorf("backup: 备份库 schema 版本异常 (%d)", userVersion)
	}

	var tables int
	if err := chkDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'").Scan(&tables); err != nil || tables == 0 {
		return errors.New("backup: 备份库中未检测到任何数据表")
	}
	return nil
}
