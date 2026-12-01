package server

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestConfigPlaintextUpgradePreservesCommentsAndOrder(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	// 包含 Unicode 明文（恰好在 72 字节内）、注释与自定义顺序。
	secret := "测试密码-Unicode-Key-123"
	content := `# 顶部注释
version: 1
# 监听地址注释
listen: "127.0.0.1:18080"
data_dir: "./data"
trusted_proxies:
  - "127.0.0.1/32"
self_register: true
admin:
  # 管理员密码注释
  password: "` + secret + `"
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	cm, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	cfg := cm.Current()
	if !strings.HasPrefix(cfg.AdminPasswordHash, "$2a$") && !strings.HasPrefix(cfg.AdminPasswordHash, "$2b$") {
		t.Fatalf("expected bcrypt hash, got unexpected format")
	}
	if !VerifyAdminPassword(cfg.AdminPasswordHash, secret) {
		t.Fatal("VerifyAdminPassword failed for upgraded Unicode password")
	}
	if VerifyAdminPassword(cfg.AdminPasswordHash, "wrong-password") {
		t.Fatal("VerifyAdminPassword unexpectedly succeeded for wrong password")
	}
	if cfg.DataDir != filepath.Join(dir, "data") {
		t.Fatalf("expected relative data_dir resolved against config dir, got %s", cfg.DataDir)
	}

	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	afterStr := string(after)
	if strings.Contains(afterStr, secret) {
		t.Fatal("plaintext password still present in config.yaml after upgrade")
	}
	for _, want := range []string{"# 顶部注释", "# 监听地址注释", "# 管理员密码注释"} {
		if !strings.Contains(afterStr, want) {
			t.Fatalf("comment lost after writeback: %s", want)
		}
	}
	// 验证字段顺序未被重排。
	idxListen := strings.Index(afterStr, "listen:")
	idxDataDir := strings.Index(afterStr, "data_dir:")
	idxAdmin := strings.Index(afterStr, "admin:")
	if !(idxListen < idxDataDir && idxDataDir < idxAdmin) {
		t.Fatalf("field order changed after writeback:\n%s", afterStr)
	}

	// 再次加载不应重新生成 hash。
	cm2, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("second LoadConfig failed: %v", err)
	}
	if cm2.Current().AdminPasswordHash != cfg.AdminPasswordHash {
		t.Fatal("existing bcrypt hash was unexpectedly regenerated")
	}
}

func TestConfigBcryptPrefixesAndInvalid2Prefix(t *testing.T) {
	baseHashBytes, err := bcrypt.GenerateFromPassword([]byte("synthetic-pass"), 4)
	if err != nil {
		t.Fatal(err)
	}
	baseHash := string(baseHashBytes) // $2a$...
	hash2b := "$2b$" + baseHash[4:]
	hash2y := "$2y$" + baseHash[4:]

	for _, tc := range []struct {
		name string
		hash string
	}{
		{"2a", baseHash},
		{"2b", hash2b},
		{"2y", hash2y},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "config.yaml")
			raw := "version: 1\nlisten: 127.0.0.1:8080\ndata_dir: ./data\nadmin:\n  password: \"" + tc.hash + "\"\n"
			if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			cm, err := LoadConfig(p)
			if err != nil {
				t.Fatalf("LoadConfig(%s) failed: %v", tc.name, err)
			}
			if cm.Current().AdminPasswordHash != tc.hash {
				t.Fatalf("hash modified for %s", tc.name)
			}
			if !VerifyAdminPassword(cm.Current().AdminPasswordHash, "synthetic-pass") {
				t.Fatalf("VerifyAdminPassword failed for %s", tc.name)
			}
		})
	}

	// 非法 $2* 前缀不得回退为明文，且错误信息不能泄露原值。
	for _, bad := range []string{"$2$12$invalid", "$2x$12$invalid", "$2z$12$invalid", "$2a$12$short"} {
		dir := t.TempDir()
		p := filepath.Join(dir, "config.yaml")
		raw := "version: 1\nlisten: 127.0.0.1:8080\ndata_dir: ./data\nadmin:\n  password: \"" + bad + "\"\n"
		if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadConfig(p)
		if err == nil {
			t.Fatalf("expected error for invalid bcrypt prefix %q", bad)
		}
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error leaked sensitive value: %v", err)
		}
	}
}

func TestConfig72ByteBoundary(t *testing.T) {
	// 恰好 72 字节 UTF-8（24 个 3 字节中文字符）应允许；73 字节应拒绝。
	pw72 := strings.Repeat("密", 24) // 72 bytes
	pw73 := pw72 + "a"              // 73 bytes

	dir := t.TempDir()
	p73 := filepath.Join(dir, "c73.yaml")
	raw73 := "version: 1\nlisten: 127.0.0.1:8080\ndata_dir: ./data\nadmin:\n  password: \"" + pw73 + "\"\n"
	if err := os.WriteFile(p73, []byte(raw73), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(p73); err == nil {
		t.Fatal("expected error for 73-byte password")
	} else if strings.Contains(err.Error(), pw73) {
		t.Fatalf("error leaked password: %v", err)
	}

	p72 := filepath.Join(dir, "c72.yaml")
	raw72 := "version: 1\nlisten: 127.0.0.1:8080\ndata_dir: ./data\nadmin:\n  password: \"" + pw72 + "\"\n"
	if err := os.WriteFile(p72, []byte(raw72), 0o600); err != nil {
		t.Fatal(err)
	}
	cm, err := LoadConfig(p72)
	if err != nil {
		t.Fatalf("expected 72-byte password to succeed: %v", err)
	}
	hash := cm.Current().AdminPasswordHash
	if !VerifyAdminPassword(hash, pw72) {
		t.Fatal("expected 72-byte password verification to succeed")
	}
	// 登录端也必须拒绝会被 bcrypt 截断的 73 字节输入！
	if VerifyAdminPassword(hash, pw73) {
		t.Fatal("VerifyAdminPassword must reject >72 byte input instead of truncating")
	}
}

func TestConfigStrictSchemaRejectsInvalidAndDoesNotModifyFile(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{"unknown_field", "version: 1\nlisten: 127.0.0.1:8080\ndata_dir: ./data\nunknown_key: 1\nadmin:\n  password: \"plain\"\n"},
		{"duplicate_key", "version: 1\nlisten: 127.0.0.1:8080\nlisten: 127.0.0.1:8081\ndata_dir: ./data\n"},
		{"alias", "version: 1\nlisten: &a \"127.0.0.1:8080\"\ndata_dir: *a\n"},
		{"merge_key", "version: 1\n<<: {listen: \"127.0.0.1:8080\"}\ndata_dir: ./data\n"},
		{"dangerous_key", "version: 1\nlisten: 127.0.0.1:8080\ndata_dir: ./data\n__proto__: 1\n"},
		{"multi_doc", "version: 1\nlisten: 127.0.0.1:8080\ndata_dir: ./data\n---\nversion: 1\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "config.yaml")
			if err := os.WriteFile(p, []byte(tc.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadConfig(p); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			got, _ := os.ReadFile(p)
			if string(got) != tc.yaml {
				t.Fatalf("file was modified on rejected config (%s)", tc.name)
			}
		})
	}
}

func TestConfigAtomicReplaceFailurePreservesOriginal(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	orig := "version: 1\nlisten: 127.0.0.1:8080\ndata_dir: ./data\nadmin:\n  password: \"plain-secret\"\n"
	if err := os.WriteFile(p, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	failRename := func(oldpath, newpath string) error {
		return errors.New("simulated rename failure")
	}
	_, err := loadConfigWithOptions(p, defaultLockTimeout, defaultLockStale, failRename)
	if err == nil {
		t.Fatal("expected error when atomic rename fails")
	}
	got, _ := os.ReadFile(p)
	if string(got) != orig {
		t.Fatal("original file changed after rename failure")
	}
	// 临时文件与锁文件必须已清理。
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "config.yaml" {
		t.Fatalf("expected leftover temp/lock files cleaned up, got %v", entries)
	}
}

func TestConfigConcurrentFirstLoadUpgradesOnce(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	raw := "version: 1\nlisten: 127.0.0.1:8080\ndata_dir: ./data\nadmin:\n  password: \"concurrent-pass\"\n"
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	const n = 5
	hashes := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(idx int) {
			defer wg.Done()
			cm, err := LoadConfig(p)
			if err != nil {
				errs[idx] = err
				return
			}
			hashes[idx] = cm.Current().AdminPasswordHash
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d failed: %v", i, err)
		}
	}
	for i := 1; i < n; i++ {
		if hashes[i] != hashes[0] {
			t.Fatalf("concurrent loads produced different hashes: %q vs %q", hashes[0], hashes[i])
		}
	}
}

func TestConfigUpdateSelfRegisterAndStaleLock(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	raw := "# keep comment\nversion: 1\nlisten: 127.0.0.1:8080\ndata_dir: ./data\nself_register: true\nadmin:\n  password: \"\"\n"
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	// 模拟一个陈旧锁。
	lockPath := p + ".lock"
	if err := os.WriteFile(lockPath, []byte("99999 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(lockPath, old, old)

	cm, err := loadConfigWithOptions(p, time.Second, 100*time.Millisecond, os.Rename)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if err := cm.UpdateSelfRegister(false); err != nil {
		t.Fatalf("UpdateSelfRegister failed: %v", err)
	}
	if cm.Current().SelfRegister {
		t.Fatal("expected SelfRegister to be false")
	}
	got, _ := os.ReadFile(p)
	if !strings.Contains(string(got), "# keep comment") || !strings.Contains(string(got), "self_register: false") {
		t.Fatalf("unexpected written yaml:\n%s", string(got))
	}
}
