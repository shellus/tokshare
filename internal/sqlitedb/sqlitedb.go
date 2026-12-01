// Package sqlitedb 是全项目唯一的 SQLite 打开与迁移入口。
package sqlitedb

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

func dsn(path string, readOnly bool) string {
	p := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" {
		p = "/" + p
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	if readOnly {
		q.Set("mode", "ro")
	} else {
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)")
		q.Add("_pragma", "foreign_keys(ON)")
		q.Set("_txlock", "immediate")
	}
	return (&url.URL{Scheme: "file", Path: p, RawQuery: q.Encode()}).String()
}

// Open 以读写方式打开 tokshare 自有数据库。
func Open(path string) (*sql.DB, error) {
	return open(dsn(path, false))
}

// OpenReadOnly 打开第三方工具的数据库，只能读。
func OpenReadOnly(path string) (*sql.DB, error) {
	return open(dsn(path, true))
}

func open(d string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", d)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// Migrate 按顺序执行 migrations，版本记入 user_version。
// 已有数据且需要升级时先备份到 backupPath（为空则不备份），供版本回退恢复。
// 数据库版本高于程序时拒绝打开。
func Migrate(db *sql.DB, migrations []string, backupPath string) error {
	var v int
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		return err
	}
	if v > len(migrations) {
		return fmt.Errorf("数据库版本 %d 高于程序支持的 %d", v, len(migrations))
	}
	if v == len(migrations) {
		return nil
	}
	if v > 0 && backupPath != "" {
		// VACUUM INTO 要求目标不存在；先写临时文件再替换，避免中断后丢失旧备份。
		tmp := backupPath + ".tmp"
		if err := os.Remove(tmp); err != nil && !os.IsNotExist(err) {
			return err
		}
		if _, err := db.Exec("VACUUM INTO ?", tmp); err != nil {
			return fmt.Errorf("迁移前备份: %w", err)
		}
		if err := os.Rename(tmp, backupPath); err != nil {
			return fmt.Errorf("迁移前备份: %w", err)
		}
	}
	for i := v; i < len(migrations); i++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("迁移 %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}
