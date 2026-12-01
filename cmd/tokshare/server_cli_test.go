package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"tokshare/internal/ota"
	"tokshare/internal/server"
	"tokshare/internal/sqlitedb"
)

func TestServerBackupAndReleaseImportCLI(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfgContent := fmt.Sprintf("version: 1\nlisten: \"127.0.0.1:0\"\ndata_dir: %q\nself_register: true\n", filepath.Join(dir, "data"))
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatal(err)
	}

	cm, err := server.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(server.Options{Config: cm})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. 测试 `tokshare server backup --config ... <out>` 与 `tokshare server --config ... backup <out>`。
	bak1 := filepath.Join(dir, "backups", "b1.db")
	if err := runServer([]string{"backup", "--config", cfgPath, bak1}); err != nil {
		t.Fatalf("server backup failed: %v", err)
	}
	chk, err := sqlitedb.OpenReadOnly(bak1)
	if err != nil {
		t.Fatalf("open backup 1: %v", err)
	}
	_ = chk.Close()

	bak2 := filepath.Join(dir, "backups", "b2.db")
	if err := runServer([]string{"--config", cfgPath, "backup", bak2}); err != nil {
		t.Fatalf("server --config backup failed: %v", err)
	}
	chk2, err := sqlitedb.OpenReadOnly(bak2)
	if err != nil {
		t.Fatalf("open backup 2: %v", err)
	}
	_ = chk2.Close()

	// 2. 测试 `tokshare server release import`：有效签名导入成功，伪造签名拒绝。
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, wrongPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	stageDir := filepath.Join(dir, "stage")
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	artFile := "tokshare_0.2.0_linux_amd64.tar.gz"
	artData := []byte("signed-cli-import-payload")
	sum := sha256.Sum256(artData)
	if err := os.WriteFile(filepath.Join(stageDir, artFile), artData, 0o644); err != nil {
		t.Fatal(err)
	}

	m := ota.ReleaseManifest{
		SchemaVersion: ota.ManifestSchemaVersion,
		Version:       "0.2.0",
		Channel:       "stable",
		PublishedAt:   1764576000000,
		Artifacts: []ota.ReleaseArtifact{{
			OS:     "linux",
			Arch:   "amd64",
			File:   artFile,
			SHA256: hex.EncodeToString(sum[:]),
			Size:   int64(len(artData)),
		}},
	}
	badRaw, err := ota.SignManifest(m, wrongPriv)
	if err != nil {
		t.Fatal(err)
	}
	badManifestPath := filepath.Join(stageDir, "bad-manifest.json")
	if err := os.WriteFile(badManifestPath, badRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runServerReleaseImport([]string{"--config", cfgPath, badManifestPath}, "", []ed25519.PublicKey{pub}); err == nil {
		t.Fatalf("expected invalid signature manifest import to fail")
	}

	goodRaw, err := ota.SignManifest(m, priv)
	if err != nil {
		t.Fatal(err)
	}
	goodManifestPath := filepath.Join(stageDir, "manifest-stable.json")
	if err := os.WriteFile(goodManifestPath, goodRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runServerReleaseImport([]string{"--config", cfgPath, goodManifestPath}, "", []ed25519.PublicKey{pub}); err != nil {
		t.Fatalf("valid manifest import failed: %v", err)
	}

	lv := ota.LatestVersions(cm.Current().DownloadDir, []ed25519.PublicKey{pub})
	if lv["stable"] != "0.2.0" {
		t.Fatalf("expected imported stable=0.2.0, got %v", lv)
	}
}
