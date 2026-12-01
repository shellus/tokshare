package ota

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tokshare/internal/config"
)

func genKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func makeTestArchive(t *testing.T, dir, version, goos, goarch string, files map[string][]byte) (filename, hashHex string, size int64) {
	t.Helper()
	if goos == "windows" {
		filename = "tokshare_" + version + "_" + goos + "_" + goarch + ".zip"
		full := filepath.Join(dir, filename)
		f, err := os.Create(full)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		for name, content := range files {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(content); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		filename = "tokshare_" + version + "_" + goos + "_" + goarch + ".tar.gz"
		full := filepath.Join(dir, filename)
		f, err := os.Create(full)
		if err != nil {
			t.Fatal(err)
		}
		gw := gzip.NewWriter(f)
		tw := tar.NewWriter(gw)
		for name, content := range files {
			hdr := &tar.Header{
				Name: name,
				Mode: 0o755,
				Size: int64(len(content)),
			}
			if err := tw.WriteHeader(hdr); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write(content); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	h, sz, err := fileSHA256AndSize(filepath.Join(dir, filename))
	if err != nil {
		t.Fatal(err)
	}
	return filename, h, sz
}

// 内置主备两把发布公钥；没有公钥时必须拒绝一切清单，非发布私钥签名的清单必须被内置公钥拒绝。
func TestDefaultPublicKeys(t *testing.T) {
	if n := len(DefaultPublicKeys()); n != 2 {
		t.Fatalf("应内置主备两把不同的公钥，got %d", n)
	}
	_, priv := genKeyPair(t)
	raw, err := SignManifest(ReleaseManifest{
		Version: "v1.0.0",
		Channel: "stable",
		Artifacts: []ReleaseArtifact{{
			OS: "linux", Arch: "amd64", File: "tokshare_v1.0.0_linux_amd64.tar.gz",
			SHA256: strings.Repeat("a", 64), Size: 10,
		}},
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySignedManifest(raw, nil); !errors.Is(err, ErrNoPublicKeys) {
		t.Fatalf("got err=%v, want ErrNoPublicKeys", err)
	}
	if _, err := VerifySignedManifest(raw, DefaultPublicKeys()); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("got err=%v, want ErrInvalidSignature", err)
	}
}

func TestVersionComparison(t *testing.T) {
	if !VersionGreater("v1.0.1", "v1.0.0") {
		t.Fatal("v1.0.1 should be > v1.0.0")
	}
	if !VersionGreater("v1.0.0", "v1.0.0-beta.2") {
		t.Fatal("v1.0.0 should be > v1.0.0-beta.2")
	}
	if !VersionGreater("v1.0.0-beta.10", "v1.0.0-beta.2") {
		t.Fatal("v1.0.0-beta.10 should be > v1.0.0-beta.2")
	}
	if VersionGreater("v1.0.0", "v1.0.0") {
		t.Fatal("equal version must not be greater")
	}
	if VersionGreater("v0.9.9", "v1.0.0") {
		t.Fatal("older version must not be greater")
	}
	if ChannelFromVersion("v1.2.0-beta.1") != "beta" || ChannelFromVersion("v1.2.0") != "stable" {
		t.Fatal("unexpected ChannelFromVersion")
	}
}

func TestVerifyAndRejectBadPackages(t *testing.T) {
	pub1, priv1 := genKeyPair(t)
	pub2, priv2 := genKeyPair(t)
	_, roguePriv := genKeyPair(t)

	distDir := t.TempDir()
	fname, hashHex, sz := makeTestArchive(t, distDir, "v1.2.0", runtime.GOOS, runtime.GOARCH, map[string][]byte{
		BinaryName("tokshare", runtime.GOOS): []byte("fake-bin"),
	})

	baseManifest := ReleaseManifest{
		SchemaVersion: ManifestSchemaVersion,
		Version:       "v1.2.0",
		Channel:       "stable",
		PublishedAt:   time.Now().UTC().UnixMilli(),
		Artifacts: []ReleaseArtifact{{
			OS: runtime.GOOS, Arch: runtime.GOARCH, File: fname, SHA256: hashHex, Size: sz,
		}},
	}

	// 主备公钥：用备私钥签，应被 [pub1, pub2] 接受。
	signedByBackup, err := SignManifest(baseManifest, priv2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySignedManifest(signedByBackup, []ed25519.PublicKey{pub1, pub2}); err != nil {
		t.Fatalf("backup key signature should verify: %v", err)
	}

	// 1. 签名错误被拒
	rogueSigned, err := SignManifest(baseManifest, roguePriv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySignedManifest(rogueSigned, []ed25519.PublicKey{pub1, pub2}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("rogue signature: got %v, want ErrInvalidSignature", err)
	}

	// 2. 篡改载荷被拒
	var env SignedManifest
	if err := json.Unmarshal(signedByBackup, &env); err != nil {
		t.Fatal(err)
	}
	rawPayload, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		t.Fatal(err)
	}
	tamperedPayload := bytes.Replace(rawPayload, []byte("v1.2.0"), []byte("v9.9.9"), 1)
	if bytes.Equal(rawPayload, tamperedPayload) {
		t.Fatal("test setup error: payload unchanged")
	}
	env.Payload = base64.StdEncoding.EncodeToString(tamperedPayload)
	tampered, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifySignedManifest(tampered, []ed25519.PublicKey{pub1, pub2}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered manifest: got %v, want ErrInvalidSignature", err)
	}

	// 3. 版本不高被拒
	m, err := VerifySignedManifest(signedByBackup, []ed25519.PublicKey{pub1, pub2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SelectArtifact(m, "v1.2.0", "stable", runtime.GOOS, runtime.GOARCH); !errors.Is(err, ErrVersionNotNewer) {
		t.Fatalf("same version: got %v, want ErrVersionNotNewer", err)
	}
	if _, err := SelectArtifact(m, "v2.0.0", "stable", runtime.GOOS, runtime.GOARCH); !errors.Is(err, ErrVersionNotNewer) {
		t.Fatalf("downgrade: got %v, want ErrVersionNotNewer", err)
	}

	// 4. 平台不符被拒
	if _, err := SelectArtifact(m, "v1.0.0", "stable", "plan9", "riscv64"); !errors.Is(err, ErrPlatformNotFound) {
		t.Fatalf("platform mismatch: got %v, want ErrPlatformNotFound", err)
	}

	// 5. 通道不符被拒
	if _, err := SelectArtifact(m, "v1.0.0", "beta", runtime.GOOS, runtime.GOARCH); !errors.Is(err, ErrChannelMismatch) {
		t.Fatalf("channel mismatch: got %v, want ErrChannelMismatch", err)
	}

	// 6. 哈希不符被拒（服务器把文件换成了假字节但长度相同）
	goodSigned, err := SignManifest(baseManifest, priv1)
	if err != nil {
		t.Fatal(err)
	}
	badServerDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badServerDir, ManifestFilename("stable")), goodSigned, 0o644); err != nil {
		t.Fatal(err)
	}
	corruptBytes := make([]byte, sz)
	for i := range corruptBytes {
		corruptBytes[i] = 'X'
	}
	if err := os.WriteFile(filepath.Join(badServerDir, fname), corruptBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	badSrv := httptest.NewServer(DownloadHandler(badServerDir))
	defer badSrv.Close()

	_, err = DownloadAndVerify(context.Background(), FetchOptions{
		Sources:        []Source{ServerSource{BaseURL: badSrv.URL}},
		PublicKeys:     []ed25519.PublicKey{pub1},
		CurrentVersion: "v1.0.0",
		Channel:        "stable",
		SkipSelfCheck:  true,
	})
	if !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("corrupted download: got %v, want ErrHashMismatch", err)
	}
}

func TestMultiSourceFallbackOnCompromisedServer(t *testing.T) {
	pub, priv := genKeyPair(t)
	_, roguePriv := genKeyPair(t)

	goodDir := t.TempDir()
	fname, hashHex, sz := makeTestArchive(t, goodDir, "v1.1.0", runtime.GOOS, runtime.GOARCH, map[string][]byte{
		BinaryName("tokshare", runtime.GOOS): []byte("good-binary"),
	})
	m := ReleaseManifest{
		SchemaVersion: ManifestSchemaVersion,
		Version:       "v1.1.0",
		Channel:       "stable",
		PublishedAt:   time.Now().UTC().UnixMilli(),
		Artifacts: []ReleaseArtifact{{
			OS: runtime.GOOS, Arch: runtime.GOARCH, File: fname, SHA256: hashHex, Size: sz,
		}},
	}
	goodManifest, err := SignManifest(m, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goodDir, ManifestFilename("stable")), goodManifest, 0o644); err != nil {
		t.Fatal(err)
	}

	// 服务器 1 被攻破：下发伪造签名的更高版本
	badDir := t.TempDir()
	rogueM := m
	rogueM.Version = "v9.9.9"
	rogueManifest, err := SignManifest(rogueM, roguePriv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, ManifestFilename("stable")), rogueManifest, 0o644); err != nil {
		t.Fatal(err)
	}

	badSrv := httptest.NewServer(DownloadHandler(badDir))
	defer badSrv.Close()
	goodSrv := httptest.NewServer(DownloadHandler(goodDir))
	defer goodSrv.Close()

	dl, err := DownloadAndVerify(context.Background(), FetchOptions{
		Sources:        BuildSources([]string{badSrv.URL, goodSrv.URL}, ""),
		PublicKeys:     []ed25519.PublicKey{pub},
		CurrentVersion: "v1.0.0",
		Channel:        "stable",
		SkipSelfCheck:  true,
	})
	if err != nil {
		t.Fatalf("fallback download failed: %v", err)
	}
	defer dl.Cleanup()
	if dl.Manifest.Version != "v1.1.0" {
		t.Fatalf("got version %s, want v1.1.0", dl.Manifest.Version)
	}
}

func TestMirrorSyncWithProxyAndOfflineImport(t *testing.T) {
	pub, priv := genKeyPair(t)
	srcDir := t.TempDir()
	fname, hashHex, sz := makeTestArchive(t, srcDir, "v1.3.0", "linux", "amd64", map[string][]byte{
		"tokshare": []byte("linux-bin"),
	})
	m := ReleaseManifest{
		SchemaVersion: ManifestSchemaVersion,
		Version:       "v1.3.0",
		Channel:       "stable",
		PublishedAt:   time.Now().UTC().UnixMilli(),
		Artifacts: []ReleaseArtifact{{
			OS: "linux", Arch: "amd64", File: fname, SHA256: hashHex, Size: sz,
		}},
	}
	signed, err := SignManifest(m, priv)
	if err != nil {
		t.Fatal(err)
	}
	manifestFile := filepath.Join(srcDir, ManifestFilename("stable"))
	if err := os.WriteFile(manifestFile, signed, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. 离线导入测试
	importDest := t.TempDir()
	imported, err := ImportRelease(manifestFile, srcDir, importDest, []ed25519.PublicKey{pub})
	if err != nil {
		t.Fatalf("ImportRelease failed: %v", err)
	}
	if imported.Version != "v1.3.0" {
		t.Fatalf("imported version = %s", imported.Version)
	}
	latest := LatestVersions(importDest, []ed25519.PublicKey{pub})
	if latest["stable"] != "v1.3.0" {
		t.Fatalf("LatestVersions = %v", latest)
	}

	// 2. 模拟 GitHub API + HTTP 代理同步测试
	var assetSrvURL string
	ghMux := http.NewServeMux()
	ghMux.HandleFunc("/repos/example/tokshare/releases", func(w http.ResponseWriter, r *http.Request) {
		rels := []githubRelease{{
			TagName: "v1.3.0",
			Assets: []githubAsset{
				{Name: ManifestFilename("stable"), BrowserDownloadURL: assetSrvURL + "/assets/" + ManifestFilename("stable")},
				{Name: fname, BrowserDownloadURL: assetSrvURL + "/assets/" + fname},
			},
		}}
		_ = json.NewEncoder(w).Encode(rels)
	})
	ghMux.HandleFunc("/assets/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/assets/")
		http.ServeFile(w, r, filepath.Join(srcDir, name))
	})
	ghSrv := httptest.NewServer(ghMux)
	defer ghSrv.Close()
	assetSrvURL = ghSrv.URL

	// 前向 HTTP 代理
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		req, err := http.NewRequestWithContext(r.Context(), r.Method, r.RequestURI, r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()

	mirrorDir := t.TempDir()
	res, err := SyncFromGitHub(context.Background(), MirrorConfig{
		Dir:           mirrorDir,
		GitHubRepo:    "example/tokshare",
		GitHubAPIBase: ghSrv.URL,
		ProxyURL:      proxySrv.URL,
		PublicKeys:    []ed25519.PublicKey{pub},
		Channels:      []string{"stable"},
	})
	if err != nil {
		t.Fatalf("SyncFromGitHub failed: %v", err)
	}
	if res.Updated["stable"] != "v1.3.0" {
		t.Fatalf("res.Updated = %v", res.Updated)
	}
	if proxyHits.Load() < 3 {
		t.Fatalf("expected requests via proxy, got %d hits", proxyHits.Load())
	}

	// 3. 断点续传：产物已完整落盘但清单尚未写入时，重跑不再下载产物；产物损坏则重新下载。
	var assetHits atomic.Int32
	countSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, fname) {
			assetHits.Add(1)
		}
		ghMux.ServeHTTP(w, r)
	}))
	defer countSrv.Close()
	assetSrvURL = countSrv.URL
	resync := func() {
		t.Helper()
		if err := os.Remove(filepath.Join(mirrorDir, ManifestFilename("stable"))); err != nil {
			t.Fatal(err)
		}
		r2, err := SyncFromGitHub(context.Background(), MirrorConfig{
			Dir: mirrorDir, GitHubRepo: "example/tokshare", GitHubAPIBase: countSrv.URL,
			PublicKeys: []ed25519.PublicKey{pub}, Channels: []string{"stable"},
		})
		if err != nil || r2.Updated["stable"] != "v1.3.0" {
			t.Fatalf("resync: %+v err=%v", r2, err)
		}
	}
	resync()
	if n := assetHits.Load(); n != 0 {
		t.Fatalf("已校验产物不应重复下载，got %d", n)
	}
	if err := os.WriteFile(filepath.Join(mirrorDir, fname), []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	resync()
	if n := assetHits.Load(); n != 1 {
		t.Fatalf("损坏产物应重新下载一次，got %d", n)
	}

	// 验证 DownloadHandler 拒绝路径穿越并正常返回文件
	dlSrv := httptest.NewServer(DownloadHandler(mirrorDir))
	defer dlSrv.Close()
	resp, err := http.Get(dlSrv.URL + "/download/" + ManifestFilename("stable"))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("download manifest failed: err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	resp2, err := http.Get(dlSrv.URL + "/download/..%2fsecret")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("path traversal status = %d, want 404", resp2.StatusCode)
	}
}

func TestAgentUpdater_PoliciesAnd426(t *testing.T) {
	pub, priv := genKeyPair(t)
	srvDir := t.TempDir()
	fname, hashHex, sz := makeTestArchive(t, srvDir, "v2.0.0", runtime.GOOS, runtime.GOARCH, map[string][]byte{
		BinaryName("tokshare", runtime.GOOS): []byte("v2-binary"),
	})
	m := ReleaseManifest{
		SchemaVersion: ManifestSchemaVersion,
		Version:       "v2.0.0",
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
	defer srv.Close()

	// 1. notify 策略：通知但不替换二进制
	layoutNotify := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	notifiedCh := make(chan string, 1)
	uNotify := NewAgentUpdater(AgentUpdaterOptions{
		Layout:         layoutNotify,
		CurrentVersion: "v1.0.0",
		Policy:         "notify",
		Channel:        "stable",
		Sources:        []Source{ServerSource{BaseURL: srv.URL}},
		PublicKeys:     []ed25519.PublicKey{pub},
		CheckInterval:  time.Hour,
		MaxJitter:      10 * time.Millisecond,
		SkipSelfCheck:  true,
		OnNotify:       func(ver string) { notifiedCh <- ver },
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { uNotify.Run(ctx); close(done) }()
	uNotify.OnHeartbeat(map[string]string{"stable": "v2.0.0"})
	select {
	case v := <-notifiedCh:
		if v != "v2.0.0" {
			t.Fatalf("notified %s, want v2.0.0", v)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for notify")
	}
	cancel()
	<-done
	if _, err := os.Stat(filepath.Join(layoutNotify.Bin(), BinaryName("tokshare", runtime.GOOS))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("notify policy should not install binary")
	}

	// 2. off 策略：426 也不能强制升级
	layoutOff := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	uOff := NewAgentUpdater(AgentUpdaterOptions{
		Layout:         layoutOff,
		CurrentVersion: "v1.0.0",
		Policy:         "off",
		Channel:        "stable",
		Sources:        []Source{ServerSource{BaseURL: srv.URL}},
		PublicKeys:     []ed25519.PublicKey{pub},
		SkipSelfCheck:  true,
	})
	uOff.OnProtocolUpgradeRequired()
	if got := uOff.Status(); got != "upgrade_required:policy_off" {
		t.Fatalf("off status = %q", got)
	}

	// 3. auto 策略 + 426：立即无延迟替换并触发 OnRestart
	layoutAuto := config.Layout{Root: filepath.Join(t.TempDir(), ".tokshare")}
	restartCh := make(chan string, 1)
	uAuto := NewAgentUpdater(AgentUpdaterOptions{
		Layout:         layoutAuto,
		CurrentVersion: "v1.0.0",
		Policy:         "auto",
		Channel:        "stable",
		Sources:        []Source{ServerSource{BaseURL: srv.URL}},
		PublicKeys:     []ed25519.PublicKey{pub},
		CheckInterval:  time.Hour,
		MaxJitter:      10 * time.Minute, // 426 应忽略此长延迟立即执行
		SkipSelfCheck:  true,
		OnRestart:      func(ver string) { restartCh <- ver },
	})
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { uAuto.Run(ctx2); close(done2) }()
	uAuto.OnProtocolUpgradeRequired()
	select {
	case v := <-restartCh:
		if v != "v2.0.0" {
			t.Fatalf("restarted %s, want v2.0.0", v)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("426 should trigger immediate upgrade without waiting for 10m jitter")
	}
	cancel2()
	<-done2

	sum := sha256.Sum256([]byte("v2-binary"))
	gotSum, _, err := fileSHA256AndSize(filepath.Join(layoutAuto.Bin(), BinaryName("tokshare", runtime.GOOS)))
	if err != nil || gotSum != hex.EncodeToString(sum[:]) {
		t.Fatalf("replaced binary mismatch: err=%v got=%s", err, gotSum)
	}
}
