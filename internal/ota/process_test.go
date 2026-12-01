package ota

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tokshare/internal/config"
	"tokshare/internal/sqlitedb"
)

// buildFakeAgent 编译一个真实的独立可执行程序，模拟 tokshare 的 version 与 agent 子命令。
// mode 取值：
//   - "healthy": 写健康标记并记录运行版本，常驻直到被终止
//   - "crash":   修改/破坏 state.db（验证回退恢复），随即以退出码 2 崩溃
//   - "hang":    不写健康标记，一直挂起（验证 2 分钟健康超时回退）
func buildFakeAgent(t *testing.T, outDir, version, mode string) string {
	t.Helper()
	srcDir := filepath.Join(outDir, "src_"+strings.ReplaceAll(version, ".", "_")+"_"+mode)
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf(`package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const (
	fakeVer  = %q
	fakeMode = %q
)

func sqliteDSN(path string) string {
	p := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" {
		p = "/" + p
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	return (&url.URL{Scheme: "file", Path: p, RawQuery: q.Encode()}).String()
}

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "version" {
		fmt.Println(fakeVer)
		return
	}
	root := os.Getenv("TOKSHARE_HOME")
	if root == "" {
		os.Exit(9)
	}
	// 记录启动历史，供测试核对真实进程运行序列。
	logPath := filepath.Join(root, "runs.log")
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		fmt.Fprintf(f, "%%s %%s\n", fakeVer, fakeMode)
		f.Close()
	}

	switch fakeMode {
	case "crash":
		// 模拟新版迁移把 state.db 升到高版本并改坏数据，随后崩溃。
		if db, err := sql.Open("sqlite", sqliteDSN(filepath.Join(root, "state.db"))); err == nil {
			_, _ = db.Exec("PRAGMA user_version = 99")
			_, _ = db.Exec("DELETE FROM items")
			_, _ = db.Exec("INSERT INTO items(val) VALUES('corrupted-by-' || ?)", fakeVer)
			_ = db.Close()
		}
		os.Exit(2)
	case "hang":
		for {
			time.Sleep(time.Hour)
		}
	case "healthy":
		if err := os.MkdirAll(filepath.Join(root, "update"), 0o700); err != nil {
			os.Exit(3)
		}
		marker := map[string]any{
			"version": fakeVer,
			"pid":     os.Getpid(),
			"at":      time.Now().UTC().UnixMilli(),
		}
		b, _ := json.Marshal(marker)
		if err := os.WriteFile(filepath.Join(root, "update", "healthy.json"), b, 0o600); err != nil {
			os.Exit(3)
		}
		for {
			time.Sleep(50 * time.Millisecond)
		}
	}
}
`, version, mode)

	srcFile := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(srcFile, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(outDir, BinaryName("tokshare-"+version+"-"+mode, runtime.GOOS))
	cmd := exec.Command("go", "build", "-o", binPath, srcFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake agent %s/%s failed: %v\n%s", version, mode, err, string(out))
	}
	return binPath
}

func initTestStateDB(t *testing.T, layout config.Layout, marker string) {
	t.Helper()
	if err := os.MkdirAll(layout.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sqlitedb.Open(layout.StateDB())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := sqlitedb.Migrate(db, []string{
		`CREATE TABLE items (val TEXT NOT NULL);`,
	}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO items(val) VALUES (?)`, marker); err != nil {
		t.Fatal(err)
	}
}

func readStateDBState(t *testing.T, layout config.Layout) (userVer int, vals []string) {
	t.Helper()
	db, err := sqlitedb.OpenReadOnly(layout.StateDB())
	if err != nil {
		t.Fatalf("open state.db: %v", err)
	}
	defer db.Close()
	if err := db.QueryRow("PRAGMA user_version").Scan(&userVer); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query("SELECT val FROM items ORDER BY val")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		vals = append(vals, v)
	}
	return userVer, vals
}

func waitForRunLog(t *testing.T, layout config.Layout, substr string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(filepath.Join(layout.Root, "runs.log"))
		if err == nil && strings.Contains(string(b), substr) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	b, _ := os.ReadFile(filepath.Join(layout.Root, "runs.log"))
	t.Fatalf("timeout waiting for %q in runs.log; got:\n%s", substr, string(b))
}

func TestRealProcess_UpgradeOldToNewAndCrashRollback(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real-process OTA test in short mode")
	}

	buildDir := t.TempDir()
	binV1 := buildFakeAgent(t, buildDir, "v1.0.0", "healthy")
	binV2Good := buildFakeAgent(t, buildDir, "v1.1.0", "healthy")
	binV3Crash := buildFakeAgent(t, buildDir, "v1.2.0", "crash")
	binV4Hang := buildFakeAgent(t, buildDir, "v1.3.0", "hang")

	pub, priv := genKeyPair(t)

	// 准备三个版本的签名下载源
	makeSource := func(ver, binPath string) (*httptest.Server, Source) {
		srvDir := t.TempDir()
		rawBin, err := os.ReadFile(binPath)
		if err != nil {
			t.Fatal(err)
		}
		fname, hashHex, sz := makeTestArchive(t, srvDir, ver, runtime.GOOS, runtime.GOARCH, map[string][]byte{
			BinaryName("tokshare", runtime.GOOS): rawBin,
		})
		m := ReleaseManifest{
			SchemaVersion: ManifestSchemaVersion,
			Version:       ver,
			Channel:       "stable",
			PublishedAt:   time.Now().UTC().UnixMilli(),
			Artifacts: []ReleaseArtifact{{
				OS: runtime.GOOS, Arch: runtime.GOARCH, File: fname, SHA256: hashHex, Size: sz,
			}},
		}
		signed, err := SignManifest(m, priv)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srvDir, ManifestFilename("stable")), signed, 0o644); err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(DownloadHandler(srvDir))
		return srv, ServerSource{BaseURL: srv.URL}
	}

	// ---- 子测试 1：旧版 v1.0.0 -> 新版 v1.1.0 全流程（真实进程 + Windows 改名替换 + 健康确认） ----
	t.Run("old_to_new_healthy_upgrade", func(t *testing.T) {
		layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
		initTestStateDB(t, layout, "seed-v1")
		tokDst := filepath.Join(layout.Bin(), BinaryName("tokshare", runtime.GOOS))
		if err := ReplaceBinary(binV1, tokDst); err != nil {
			t.Fatal(err)
		}

		srv, src := makeSource("v1.1.0", binV2Good)
		defer srv.Close()

		healthyCh := make(chan string, 2)
		launcher := NewLauncher(LauncherOptions{
			Layout:        layout,
			HealthTimeout: 5 * time.Second,
			PollInterval:  50 * time.Millisecond,
			CrashBackoff:  50 * time.Millisecond,
			NormalBackoff: 100 * time.Millisecond,
			OnHealthy:     func(ver string) { healthyCh <- ver },
		})

		ctx, cancel := context.WithCancel(context.Background())
		launcherDone := make(chan struct{})
		go func() {
			_ = launcher.Run(ctx)
			close(launcherDone)
		}()
		defer func() {
			cancel()
			<-launcherDone
		}()

		// 等 v1.0.0 真实启动
		waitForRunLog(t, layout, "v1.0.0 healthy", 5*time.Second)

		// 在 v1.0.0 进程运行期间直接下载、验签、自检、替换并请求重启
		newVer, err := CheckAndApply(context.Background(), layout, FetchOptions{
			Sources:        []Source{src},
			PublicKeys:     []ed25519.PublicKey{pub},
			CurrentVersion: "v1.0.0",
			Channel:        "stable",
		})
		if err != nil {
			t.Fatalf("CheckAndApply failed: %v", err)
		}
		if newVer != "v1.1.0" {
			t.Fatalf("newVer = %s, want v1.1.0", newVer)
		}
		if err := RequestRestart(layout); err != nil {
			t.Fatal(err)
		}

		// 等待 launcher 启动新版并完成健康确认
		select {
		case ver := <-healthyCh:
			if ver != "v1.1.0" {
				t.Fatalf("confirmed version = %s, want v1.1.0", ver)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timeout waiting for v1.1.0 health confirmation")
		}

		waitForRunLog(t, layout, "v1.1.0 healthy", 5*time.Second)
		st, err := LoadState(layout)
		if err != nil {
			t.Fatal(err)
		}
		if st.Pending != nil || st.LastStatus != "ok:v1.1.0" {
			t.Fatalf("unexpected state after healthy upgrade: %+v", st)
		}
	})

	// ---- 子测试 2：启动即崩溃版本（v1.2.0）连续崩溃 3 次 -> 自动回退 + 黑名单 + 恢复 state.db ----
	t.Run("crash_loop_3_rollback_blacklist_and_state_restore", func(t *testing.T) {
		layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
		initTestStateDB(t, layout, "original-before-upgrade")
		tokDst := filepath.Join(layout.Bin(), BinaryName("tokshare", runtime.GOOS))
		if err := ReplaceBinary(binV1, tokDst); err != nil {
			t.Fatal(err)
		}

		srv, src := makeSource("v1.2.0", binV3Crash)
		defer srv.Close()

		rollbackCh := make(chan string, 1)
		launcher := NewLauncher(LauncherOptions{
			Layout:        layout,
			HealthTimeout: 5 * time.Second,
			MaxCrashes:    3,
			PollInterval:  50 * time.Millisecond,
			CrashBackoff:  50 * time.Millisecond,
			NormalBackoff: 100 * time.Millisecond,
			OnRollback: func(ver, reason string) {
				rollbackCh <- ver + ":" + reason
			},
		})

		ctx, cancel := context.WithCancel(context.Background())
		launcherDone := make(chan struct{})
		go func() {
			_ = launcher.Run(ctx)
			close(launcherDone)
		}()
		defer func() {
			cancel()
			<-launcherDone
		}()

		waitForRunLog(t, layout, "v1.0.0 healthy", 5*time.Second)

		// 升级到会改坏 state.db 并崩溃的 v1.2.0（注意其 version 自检能过，运行 agent 时崩溃）
		newVer, err := CheckAndApply(context.Background(), layout, FetchOptions{
			Sources:        []Source{src},
			PublicKeys:     []ed25519.PublicKey{pub},
			CurrentVersion: "v1.0.0",
			Channel:        "stable",
		})
		if err != nil || newVer != "v1.2.0" {
			t.Fatalf("CheckAndApply v1.2.0: ver=%s err=%v", newVer, err)
		}
		if err := RequestRestart(layout); err != nil {
			t.Fatal(err)
		}

		select {
		case rb := <-rollbackCh:
			if rb != "v1.2.0:crash_loop_3" {
				t.Fatalf("rollback = %q, want v1.2.0:crash_loop_3", rb)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("timeout waiting for crash_loop_3 rollback")
		}

		// 等待旧版 v1.0.0 重新启动（在 runs.log 中出现至少两次）
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			b, _ := os.ReadFile(filepath.Join(layout.Root, "runs.log"))
			if strings.Count(string(b), "v1.0.0 healthy") >= 2 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		logBytes, _ := os.ReadFile(filepath.Join(layout.Root, "runs.log"))
		if strings.Count(string(logBytes), "v1.2.0 crash") != 3 {
			t.Fatalf("expected 3 crash runs of v1.2.0, log:\n%s", string(logBytes))
		}
		if strings.Count(string(logBytes), "v1.0.0 healthy") < 2 {
			t.Fatalf("expected v1.0.0 restarted after rollback, log:\n%s", string(logBytes))
		}

		// 核对黑名单与失败原因上报
		st, err := LoadState(layout)
		if err != nil {
			t.Fatal(err)
		}
		if !st.IsBlacklisted("v1.2.0") {
			t.Fatalf("v1.2.0 should be blacklisted: %+v", st)
		}
		if !strings.Contains(st.LastStatus, "rollback:v1.2.0->v1.0.0:crash_loop_3") {
			t.Fatalf("unexpected LastStatus: %q", st.LastStatus)
		}

		// 核对 state.db 已从备份恢复（user_version=1 且原始行完好）
		uv, vals := readStateDBState(t, layout)
		if uv != 1 || len(vals) != 1 || vals[0] != "original-before-upgrade" {
			t.Fatalf("state.db not restored: user_version=%d vals=%v", uv, vals)
		}

		// 再次尝试升级到黑名单版本 v1.2.0 必须被拒
		_, err = CheckAndApply(context.Background(), layout, FetchOptions{
			Sources:        []Source{src},
			PublicKeys:     []ed25519.PublicKey{pub},
			CurrentVersion: "v1.0.0",
			Channel:        "stable",
		})
		if !errors.Is(err, ErrBlacklisted) {
			t.Fatalf("blacklisted version should be rejected, got: %v", err)
		}
	})

	// ---- 子测试 3：超时未写健康标记（v1.3.0） -> 超时回退 + 黑名单 ----
	t.Run("health_timeout_rollback", func(t *testing.T) {
		layout := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
		initTestStateDB(t, layout, "before-hang")
		tokDst := filepath.Join(layout.Bin(), BinaryName("tokshare", runtime.GOOS))
		if err := ReplaceBinary(binV1, tokDst); err != nil {
			t.Fatal(err)
		}

		srv, src := makeSource("v1.3.0", binV4Hang)
		defer srv.Close()

		rollbackCh := make(chan string, 1)
		launcher := NewLauncher(LauncherOptions{
			Layout:        layout,
			HealthTimeout: 600 * time.Millisecond,
			PollInterval:  50 * time.Millisecond,
			CrashBackoff:  50 * time.Millisecond,
			NormalBackoff: 100 * time.Millisecond,
			OnRollback:    func(ver, reason string) { rollbackCh <- ver + ":" + reason },
		})

		ctx, cancel := context.WithCancel(context.Background())
		launcherDone := make(chan struct{})
		go func() {
			_ = launcher.Run(ctx)
			close(launcherDone)
		}()
		defer func() {
			cancel()
			<-launcherDone
		}()

		waitForRunLog(t, layout, "v1.0.0 healthy", 5*time.Second)

		if _, err := CheckAndApply(context.Background(), layout, FetchOptions{
			Sources:        []Source{src},
			PublicKeys:     []ed25519.PublicKey{pub},
			CurrentVersion: "v1.0.0",
			Channel:        "stable",
		}); err != nil {
			t.Fatal(err)
		}
		if err := RequestRestart(layout); err != nil {
			t.Fatal(err)
		}

		select {
		case rb := <-rollbackCh:
			if rb != "v1.3.0:health_timeout" {
				t.Fatalf("rollback = %q, want v1.3.0:health_timeout", rb)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("timeout waiting for health_timeout rollback")
		}

		st, err := LoadState(layout)
		if err != nil {
			t.Fatal(err)
		}
		if !st.IsBlacklisted("v1.3.0") {
			t.Fatalf("v1.3.0 should be blacklisted")
		}
	})
}
