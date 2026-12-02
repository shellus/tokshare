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

func TestQuotaProbeConfigDefaultAndToggle(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.yaml")

	// 默认未写 quota_probe 时应为开启
	c, err := Load(p)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist, got %v", err)
	}
	if !c.QuotaProbeEnabled() {
		t.Fatal("default config should enable quota probe")
	}
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !got.QuotaProbeEnabled() {
		t.Fatal("loaded config without quota_probe should default to enabled")
	}

	// 显式关闭
	f := false
	got.QuotaProbe.Enabled = &f
	if err := Save(p, got); err != nil {
		t.Fatal(err)
	}
	got2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got2.QuotaProbeEnabled() {
		t.Fatal("explicit quota_probe.enabled=false should disable quota probe")
	}

	// 显式开启
	tr := true
	got2.QuotaProbe.Enabled = &tr
	if err := Save(p, got2); err != nil {
		t.Fatal(err)
	}
	got3, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !got3.QuotaProbeEnabled() {
		t.Fatal("explicit quota_probe.enabled=true should enable quota probe")
	}
}
