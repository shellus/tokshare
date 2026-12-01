package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/ota"
	"tokshare/internal/protocol"
	"tokshare/internal/sqlitedb"
	"tokshare/scripts"
)

func TestRound4PoolAdminGetSessionNoLeakage(t *testing.T) {
	srv, _ := newTestServer(t)

	_, ukey := createUserHelper(t, srv, "Alice", "198.51.100.10")
	p1, p1Key, p1Admin := createPoolHelper(t, srv, "PoolOne", "198.51.100.11")
	p2, _, _ := createPoolHelper(t, srv, "PoolTwo", "198.51.100.12")

	assertAuthResp := func(rec *httptest.ResponseRecorder, want bool, label string) {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d (%s)", label, rec.Code, rec.Body.String())
		}
		var raw map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("%s: invalid json: %v", label, err)
		}
		if len(raw) != 1 {
			t.Fatalf("%s: must only contain 'authenticated' field, got %v", label, raw)
		}
		got, ok := raw["authenticated"].(bool)
		if !ok || got != want {
			t.Fatalf("%s: authenticated=%v want=%v (raw=%v)", label, raw["authenticated"], want, raw)
		}
	}

	// 1. 未认证：存在与不存在的池响应完全一致，均为 200 {"authenticated": false}。
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, nil), false, "existing pool unauth")
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/pol_nonexistent/admin/session", nil, nil, nil), false, "missing pool unauth")

	// 2. 普通个人会话、拼车会话、站点管理员会话均不具备池管理会话。
	uCookies := loginSessionHelper(t, srv, ukey)
	pCookies := loginSessionHelper(t, srv, p1Key)
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, uCookies), false, "user cookie")
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, pCookies), false, "pool cookie")

	siteLogin := doReq(t, srv, http.MethodPost, "/api/v1/site-admin/session", map[string]string{"password": "admin-pass-123"}, nil, nil)
	if siteLogin.Code != http.StatusOK {
		t.Fatalf("site admin login failed: %d", siteLogin.Code)
	}
	siteCookies := siteLogin.Result().Cookies()
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, siteCookies), false, "site admin cookie")

	// 3. 登录 PoolOne 管理会话（同时验证 16 位管理码大小写与连字符规范化）。
	formattedAdmin := strings.ToLower(formatAdminCode(p1Admin))
	loginRec := doReq(t, srv, http.MethodPost, "/api/v1/pools/"+p1+"/admin/session", map[string]string{"admin_code": formattedAdmin}, nil, nil)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("pool admin login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	adminCookies := loginRec.Result().Cookies()
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, adminCookies), true, "pool1 authed")
	// 持有 PoolOne 管理 Cookie 查询 PoolTwo 或不存在池必须返回 false。
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p2+"/admin/session", nil, nil, adminCookies), false, "pool1 cookie on pool2")
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/pol_missing/admin/session", nil, nil, adminCookies), false, "pool1 cookie on missing")

	// 4. 站点管理员停用池后，不再返回 authenticated=true，且不返回 403 disabled 泄露状态。
	originHdr := map[string]string{"Origin": "http://tokshare.local"}
	disRec := doReq(t, srv, http.MethodPost, "/api/v1/site-admin/pools/"+p1+"/disable", nil, originHdr, siteCookies)
	if disRec.Code != http.StatusOK {
		t.Fatalf("disable pool failed: %d", disRec.Code)
	}
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, adminCookies), false, "disabled pool with cookie")
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, nil), false, "disabled pool without cookie")

	// 重新启用后，原已吊销会话仍为 false；重新登录管理码后恢复 true。
	enRec := doReq(t, srv, http.MethodPost, "/api/v1/site-admin/pools/"+p1+"/enable", nil, originHdr, siteCookies)
	if enRec.Code != http.StatusOK {
		t.Fatalf("enable pool failed: %d", enRec.Code)
	}
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, adminCookies), false, "revoked cookie after re-enable")
	reloginRec := doReq(t, srv, http.MethodPost, "/api/v1/pools/"+p1+"/admin/session", map[string]string{"admin_code": p1Admin}, nil, nil)
	if reloginRec.Code != http.StatusOK {
		t.Fatalf("re-login pool admin failed: %d", reloginRec.Code)
	}
	adminCookies = reloginRec.Result().Cookies()
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, adminCookies), true, "re-enabled and re-logged in")

	// 5. 轮换管理码后旧管理会话立即失效，刷新后的新 Cookie 仍有效。
	rotRec := doReq(t, srv, http.MethodPost, "/api/v1/pools/"+p1+"/admin/rotate-admin-code", nil, originHdr, adminCookies)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("rotate admin code failed: %d", rotRec.Code)
	}
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, adminCookies), false, "old cookie after rotate")
	newAdminCookies := rotRec.Result().Cookies()
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, newAdminCookies), true, "new cookie after rotate")

	// 6. 注销池管理会话后返回 false。
	delRec := doReq(t, srv, http.MethodDelete, "/api/v1/pools/"+p1+"/admin/session", nil, originHdr, newAdminCookies)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("delete pool admin session failed: %d", delRec.Code)
	}
	assertAuthResp(doReq(t, srv, http.MethodGet, "/api/v1/pools/"+p1+"/admin/session", nil, nil, newAdminCookies), false, "after logout")
}

func TestRound4EmbeddedInstallScriptsAndVerifiedDownloadsAndOTASyncProxy(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, roguePriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	// 构造真实签名发布包。
	artifactName := "tokshare_1.2.3_linux_amd64.tar.gz"
	artifactBytes := []byte("fake-verified-release-tarball-content-v1.2.3")
	sum := sha256.Sum256(artifactBytes)
	manifest := ota.ReleaseManifest{
		SchemaVersion: ota.ManifestSchemaVersion,
		Version:       "1.2.3",
		Channel:       "stable",
		PublishedAt:   1764576000000,
		Artifacts: []ota.ReleaseArtifact{{
			OS:     "linux",
			Arch:   "amd64",
			File:   artifactName,
			SHA256: hex.EncodeToString(sum[:]),
			Size:   int64(len(artifactBytes)),
		}},
	}
	signedManifest, err := ota.SignManifest(manifest, priv)
	if err != nil {
		t.Fatal(err)
	}

	// 构造本地假 GitHub Releases API 与本地 HTTP 代理。
	var ghServer *httptest.Server
	ghServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/example/tokshare/releases":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"tag_name": "v1.2.3",
					"draft":    false,
					"assets": []map[string]any{
						{"name": "manifest-stable.json", "browser_download_url": ghServer.URL + "/assets/manifest-stable.json"},
						{"name": artifactName, "browser_download_url": ghServer.URL + "/assets/" + artifactName},
					},
				},
			})
		case "/assets/manifest-stable.json":
			_, _ = w.Write(signedManifest)
		case "/assets/" + artifactName:
			_, _ = w.Write(artifactBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghServer.Close()

	var proxyHits atomic.Int64
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		outReq, err := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp, err := http.DefaultTransport.RoundTrip(outReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxyServer.Close()

	dir := t.TempDir()
	dlDir := filepath.Join(dir, "downloads")
	cm := NewMemoryConfigManager(ServerConfig{
		Listen:       "127.0.0.1:0",
		DataDir:      dir,
		DownloadDir:  dlDir,
		SelfRegister: true,
		OTA: OTAConfig{
			SyncEnabled:   true,
			GitHubRepo:    "example/tokshare",
			GitHubAPIBase: ghServer.URL,
			ProxyURL:      proxyServer.URL,
			SyncInterval:  time.Hour,
			Channels:      []string{"stable"},
		},
	})
	clk := newFakeClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	srv, err := New(Options{
		Config:        cm,
		Now:           clk.Now,
		OTAPublicKeys: []ed25519.PublicKey{pub},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	// 1. 即使 download_dir 中放入伪造脚本，/download/install.sh 与 install.ps1 仍只返回内嵌版本。
	if err := os.WriteFile(filepath.Join(dlDir, "install.sh"), []byte("FORGED_SH"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dlDir, "install.ps1"), []byte("FORGED_PS1"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := doReq(t, srv, http.MethodGet, "/download/install.sh", nil, nil, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "FORGED_SH") || bytes.Contains(rec.Body.Bytes(), []byte("\r\n")) {
		t.Fatalf("install.sh must come from embedded LF script, got code=%d len=%d", rec.Code, rec.Body.Len())
	}
	if !bytes.Equal(rec.Body.Bytes(), bytes.ReplaceAll(scripts.InstallSH, []byte("\r\n"), []byte("\n"))) {
		t.Fatalf("install.sh content mismatch with embedded script")
	}
	rec = doReq(t, srv, http.MethodGet, "/download/install.ps1", nil, nil, nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), embeddedInstallPS1) {
		t.Fatalf("install.ps1 must come from embedded script, got code=%d", rec.Code)
	}
	if !bytes.HasPrefix(scripts.InstallPS1, []byte("\xef\xbb\xbf")) || bytes.Contains(rec.Body.Bytes(), []byte("\xef\xbb\xbf")) {
		t.Fatal("install.ps1 文件须带 BOM，对外下发不得带 BOM")
	}

	// 2. 放入未签名清单、伪造私钥签名清单、未引用文件 -> 均不得对外提供，且不出现在 LatestVersions。
	rogueSigned, err := ota.SignManifest(manifest, roguePriv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dlDir, "manifest-stable.json"), rogueSigned, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dlDir, artifactName), artifactBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dlDir, "rogue.bin"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 通道错位：将合法签名的 stable 清单放到 manifest-beta.json 也不得放行。
	if err := os.WriteFile(filepath.Join(dlDir, "manifest-beta.json"), signedManifest, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/download/manifest-stable.json",
		"/download/manifest-beta.json",
		"/download/" + artifactName,
		"/download/rogue.bin",
	} {
		if r := doReq(t, srv, http.MethodGet, path, nil, nil, nil); r.Code != http.StatusNotFound {
			t.Fatalf("unverified %s must return 404, got %d", path, r.Code)
		}
	}
	if lv := srv.latestVersions(); len(lv) != 0 {
		t.Fatalf("unverified manifests must not populate LatestVersions, got %v", lv)
	}

	// 3. 经 HTTP 代理从 GitHub 同步并验签落盘；先移除预置产物，确保清单与产物都经代理下载。
	if err := os.Remove(filepath.Join(dlDir, artifactName)); err != nil {
		t.Fatal(err)
	}
	res, err := srv.SyncOTANow(context.Background(), nil)
	if err != nil {
		t.Fatalf("SyncOTANow failed: %v", err)
	}
	if proxyHits.Load() < 3 {
		t.Fatalf("expected requests to go through configured HTTP proxy, got %d hits", proxyHits.Load())
	}
	if res.Updated["stable"] != "1.2.3" {
		t.Fatalf("expected stable=1.2.3 updated, got %+v", res)
	}

	// 已验签的清单与产物均可正常下载；rogue.bin 仍为 404。
	rec = doReq(t, srv, http.MethodGet, "/download/manifest-stable.json", nil, nil, nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), signedManifest) {
		t.Fatalf("verified manifest download failed: %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodGet, "/download/"+artifactName, nil, nil, nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), artifactBytes) {
		t.Fatalf("verified artifact download failed: %d", rec.Code)
	}
	if r := doReq(t, srv, http.MethodGet, "/download/rogue.bin", nil, nil, nil); r.Code != http.StatusNotFound {
		t.Fatalf("unreferenced file must remain 404, got %d", r.Code)
	}

	// 4. 心跳响应 LatestVersion 来自已验签清单。
	_, ukey := createUserHelper(t, srv, "SyncUser", "198.51.100.20")
	ingRec := doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    clk.Now().UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h-ota", Hostname: "box", OS: "linux", Arch: "amd64", AgentVersion: "1.0.0"},
	}, map[string]string{"Authorization": "Bearer " + ukey}, nil)
	if ingRec.Code != http.StatusOK {
		t.Fatalf("ingest failed: %d %s", ingRec.Code, ingRec.Body.String())
	}
	var ingResp protocol.IngestResponse
	if err := json.Unmarshal(ingRec.Body.Bytes(), &ingResp); err != nil {
		t.Fatal(err)
	}
	if ingResp.LatestVersion["stable"] != "1.2.3" {
		t.Fatalf("expected latest_version.stable=1.2.3, got %v", ingResp.LatestVersion)
	}

	// 5. 篡改磁盘上产物的单个字节（保持大小不变）-> 下载立即拒绝并返回 404。
	tampered := append([]byte(nil), artifactBytes...)
	tampered[0] ^= 0xFF
	if err := os.WriteFile(filepath.Join(dlDir, artifactName), tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := doReq(t, srv, http.MethodGet, "/download/"+artifactName, nil, nil, nil); r.Code != http.StatusNotFound {
		t.Fatalf("tampered artifact must return 404, got %d", r.Code)
	}
}

func TestRound4ConfigExampleAndOTAConfigValidation(t *testing.T) {
	// 验证仓库中的 config.example.yaml 可被 LoadConfig 严格校验通过（复制到临时目录避免修改仓库文件）。
	exampleBytes, err := os.ReadFile(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatalf("read config.example.yaml: %v", err)
	}
	tmpCfg := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(tmpCfg, exampleBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	cm, err := LoadConfig(tmpCfg)
	if err != nil {
		t.Fatalf("config.example.yaml failed validation: %v", err)
	}
	cfg := cm.Current()
	if cfg.OTA.SyncEnabled || cfg.OTA.SyncInterval != time.Hour || len(cfg.OTA.Channels) != 2 {
		t.Fatalf("unexpected default OTA config: %+v", cfg.OTA)
	}

	// 校验非法 OTA 配置被拒。
	badCases := []string{
		"version: 1\nlisten: \"127.0.0.1:8080\"\ndata_dir: \"./data\"\nota:\n  sync_enabled: true\n  github_repo: \"invalid-repo\"\n",
		"version: 1\nlisten: \"127.0.0.1:8080\"\ndata_dir: \"./data\"\nota:\n  sync_interval: \"10s\"\n",
		"version: 1\nlisten: \"127.0.0.1:8080\"\ndata_dir: \"./data\"\nota:\n  channels: [\"nightly\"]\n",
		"version: 1\nlisten: \"127.0.0.1:8080\"\ndata_dir: \"./data\"\nota:\n  proxy_url: \"ftp://127.0.0.1:21\"\n",
	}
	for i, content := range badCases {
		p := filepath.Join(t.TempDir(), "bad.yaml")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(p); err == nil {
			t.Fatalf("bad OTA config case %d should fail", i)
		}
	}
}

func TestRound4SQLiteOnlineBackupAndVerify(t *testing.T) {
	srv, clk := newTestServer(t)
	_, ukey := createUserHelper(t, srv, "BackupUser", "198.51.100.30")
	acc := model.LoginAccount(model.ProviderAnthropic, "bak@example.invalid", "org-bak")
	rec := doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    clk.Now().UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h-bak", Hostname: "bak-box", OS: "linux", Arch: "amd64", AgentVersion: "0.1.0"},
		Accounts:  []model.Account{acc},
		Events: []model.Event{{
			EventID:       "ev-bak-1",
			TS:            clk.Now().UnixMilli(),
			Client:        model.ClientClaudeCode,
			ParserVersion: 1,
			AccountRef:    acc.Key,
			Confidence:    model.ConfidenceExact,
			Model:         "claude-sonnet-4-5",
			Tokens:        model.Tokens{Input: 1000, Output: 500},
		}},
	}, map[string]string{"Authorization": "Bearer " + ukey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("ingest failed: %d %s", rec.Code, rec.Body.String())
	}

	srcDBPath := filepath.Join(srv.cfgMgr.Current().DataDir, "tokshare.db")
	backupPath := filepath.Join(t.TempDir(), "nested", "tokshare-backup.db")

	// 1. 服务运行期间在线备份（WAL 模式）。
	if err := BackupDatabase(context.Background(), srcDBPath, backupPath); err != nil {
		t.Fatalf("online backup failed: %v", err)
	}

	// 验证备份文件可只读打开且包含已提交数据。
	chkDB, err := sqlitedb.OpenReadOnly(backupPath)
	if err != nil {
		t.Fatalf("open backup readonly failed: %v", err)
	}
	defer chkDB.Close()
	var evCount int
	if err := chkDB.QueryRow(`SELECT COUNT(*) FROM events WHERE event_id = 'ev-bak-1'`).Scan(&evCount); err != nil || evCount != 1 {
		t.Fatalf("backup missing committed event: count=%d err=%v", evCount, err)
	}
	_ = chkDB.Close()

	// 2. 再次备份覆盖同一目标文件应原子成功。
	if err := BackupDatabase(context.Background(), srcDBPath, backupPath); err != nil {
		t.Fatalf("overwrite backup failed: %v", err)
	}

	// 3. 禁止覆盖源数据库本身或备份不存在的数据库。
	if err := BackupDatabase(context.Background(), srcDBPath, srcDBPath); err == nil {
		t.Fatalf("backing up onto source DB must fail")
	}
	if err := BackupDatabase(context.Background(), filepath.Join(t.TempDir(), "missing.db"), backupPath); err == nil {
		t.Fatalf("backing up missing DB must fail")
	}
}
