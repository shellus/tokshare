package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTripAndUnknownField(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x", "config.yaml")
	c, err := Load(p)
	if !errors.Is(err, os.ErrNotExist) || len(c.HostID) != 32 {
		t.Fatal(c, err)
	}
	c.Targets = []Target{{"https://example.com", "SYNTHETIC"}}
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(p); err != nil || got.HostID != c.HostID || len(got.Targets) != 1 {
		t.Fatal(got, err)
	}
	os.WriteFile(p, []byte("version: 1\nhost_id: a\nfoo: 1\n"), 0o600)
	if _, err := Load(p); err == nil {
		t.Fatal("未知字段应拒绝")
	}
}
