package main

import (
	"os"
	"path/filepath"
	"testing"

	"tokshare/internal/config"
)

func TestRegisteredInstallAndOTACommands(t *testing.T) {
	for _, name := range []string{"install", "uninstall", "hook", "update", "version"} {
		if _, ok := commands[name]; !ok {
			t.Fatalf("missing registered command %q", name)
		}
	}

	tmpHome := filepath.Join(t.TempDir(), ".tokshare")
	t.Setenv("TOKSHARE_HOME", tmpHome)

	if err := runUpdate([]string{"--policy", "notify", "--channel", "beta"}); err != nil {
		t.Fatalf("runUpdate policy/channel failed: %v", err)
	}
	cfg, err := config.Load(config.Layout{Root: tmpHome}.Config())
	if err != nil {
		t.Fatalf("load saved config: %v", err)
	}
	if cfg.Update.Policy != "notify" || cfg.Update.Channel != "beta" {
		t.Fatalf("unexpected update config: %+v", cfg.Update)
	}
	if err := runUpdate([]string{"--status"}); err != nil {
		t.Fatalf("runUpdate --status failed: %v", err)
	}
	// 默认构建未注入公钥，尝试升级应明确拒绝。
	if err := runUpdate([]string{}); err == nil {
		t.Fatal("expected runUpdate to refuse upgrade when no public keys are configured")
	}

	if _, err := os.Stat(config.Layout{Root: tmpHome}.Config()); err != nil {
		t.Fatalf("config.yaml missing: %v", err)
	}
}
