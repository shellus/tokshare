package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestReleaseTool_ManifestSignVerifyAndMissingKeyFails(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	distDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(distDir, "tokshare_v1.0.0_linux_amd64.tar.gz"), []byte("synthetic-tar-gz"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(distDir, "tokshare_v1.0.0_windows_amd64.zip"), []byte("synthetic-zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	outManifest := filepath.Join(distDir, "manifest-stable.json")

	// 1. 缺失私钥必须失败且不写出未签名清单
	t.Setenv("TOKSHARE_TEST_MISSING_KEY", "")
	if err := run([]string{
		"manifest",
		"--version", "v1.0.0",
		"--channel", "stable",
		"--dir", distDir,
		"--out", outManifest,
		"--key-env", "TOKSHARE_TEST_MISSING_KEY",
	}); err == nil {
		t.Fatal("expected failure when private key env is empty")
	}
	if _, err := os.Stat(outManifest); !os.IsNotExist(err) {
		t.Fatalf("unsigned manifest must not be created")
	}

	// 2. 提供临时测试私钥生成签名清单并校验
	t.Setenv("TOKSHARE_TEST_PRIV_KEY", hex.EncodeToString(priv.Seed()))
	if err := run([]string{
		"manifest",
		"--version", "v1.0.0",
		"--channel", "stable",
		"--dir", distDir,
		"--out", outManifest,
		"--key-env", "TOKSHARE_TEST_PRIV_KEY",
	}); err != nil {
		t.Fatalf("manifest sign failed: %v", err)
	}

	if err := run([]string{
		"verify",
		"--manifest", outManifest,
		"--dir", distDir,
		"--pubkey", hex.EncodeToString(pub),
	}); err != nil {
		t.Fatalf("verify failed: %v", err)
	}

	// 3. 错误公钥校验必须失败
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := run([]string{
		"verify",
		"--manifest", outManifest,
		"--dir", distDir,
		"--pubkey", hex.EncodeToString(otherPub),
	}); err == nil {
		t.Fatal("expected verify failure with wrong public key")
	}
}
