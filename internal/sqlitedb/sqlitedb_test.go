package sqlitedb

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateBackupAndReadOnly(t *testing.T) {
	dir := t.TempDir()
	p, bak := filepath.Join(dir, "a b.db"), filepath.Join(dir, "a.bak")
	db, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := []string{"CREATE TABLE t(x)"}
	if err := Migrate(db, m, bak); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bak); err == nil {
		t.Fatal("首次建库不应备份")
	}
	m = append(m, "ALTER TABLE t ADD COLUMN y")
	if err := Migrate(db, m, bak); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bak); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(db, m[:1], bak); err == nil {
		t.Fatal("版本过高应拒绝")
	}
	ro, err := OpenReadOnly(p)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.Exec("INSERT INTO t(x) VALUES(1)"); err == nil {
		t.Fatal("只读库不应可写")
	}
}
