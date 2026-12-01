package server

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tokshare/internal/ota"
	"tokshare/scripts"
)

var (
	embeddedInstallSH = bytes.ReplaceAll(scripts.InstallSH, []byte("\r\n"), []byte("\n"))
	// 文件保留 BOM 供 PowerShell 5.1 直接运行；对外下发须去掉，否则 irm 得到的文本以 U+FEFF 开头，
	// [scriptblock]::Create 会因 [CmdletBinding()] 不是首条语句而解析失败。
	embeddedInstallPS1 = bytes.TrimPrefix(scripts.InstallPS1, []byte("\xef\xbb\xbf"))
)

// otaLatestVersionProvider 从 download_dir 中已验签的发布清单读取各通道最新客户端版本。
type otaLatestVersionProvider struct {
	srv *Server
}

func (p otaLatestVersionProvider) LatestVersions() map[string]string {
	dlDir := p.srv.cfgMgr.Current().DownloadDir
	return ota.LatestVersions(dlDir, p.srv.otaPubKeys)
}

// SyncOTANow 立即执行一次从 GitHub Releases 同步并验签发布镜像；httpClient 为空时按配置构造（含代理）。
func (s *Server) SyncOTANow(ctx context.Context, httpClient *http.Client) (*ota.SyncResult, error) {
	cfg := s.cfgMgr.Current()
	return ota.SyncFromGitHub(ctx, ota.MirrorConfig{
		Dir:           cfg.DownloadDir,
		GitHubRepo:    cfg.OTA.GitHubRepo,
		GitHubAPIBase: cfg.OTA.GitHubAPIBase,
		ProxyURL:      cfg.OTA.ProxyURL,
		PublicKeys:    s.otaPubKeys,
		Channels:      cfg.OTA.Channels,
		HTTPClient:    httpClient,
	})
}

// StartOTASyncLoop 在后台按配置的间隔同步 GitHub Releases 并验签落盘；若未启用则直接返回。
func (s *Server) StartOTASyncLoop(ctx context.Context) {
	cfg := s.cfgMgr.Current()
	if !cfg.OTA.SyncEnabled {
		return
	}
	interval := cfg.OTA.SyncInterval
	if interval < time.Minute {
		interval = time.Hour
	}

	runOnce := func() {
		syncCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		res, err := s.SyncOTANow(syncCtx, nil)
		if res != nil && len(res.Updated) > 0 {
			log.Printf("ota sync updated releases: %v", res.Updated)
		}
		if err != nil {
			log.Printf("ota sync warning: %v", err)
		}
	}

	go func() {
		runOnce()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runOnce()
			}
		}
	}()
}

// handleDownload 提供内嵌安装脚本及经内置 Ed25519 公钥验签的清单与发布产物；
// 未验签的清单、未被有效清单引用的文件、内容被篡改的产物及任何路径穿越均返回 404。
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	name := strings.TrimPrefix(r.URL.Path, "/download/")
	if !isSafeDownloadFilename(name) {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("X-Content-Type-Options", "nosniff")

	// install.sh 与 install.ps1 内嵌进服务端程序，随版本走，不从磁盘目录读取。
	switch name {
	case "install.sh":
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		http.ServeContent(w, r, "install.sh", time.Time{}, bytes.NewReader(embeddedInstallSH))
		return
	case "install.ps1":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		http.ServeContent(w, r, "install.ps1", time.Time{}, bytes.NewReader(embeddedInstallPS1))
		return
	}

	dlDir := s.cfgMgr.Current().DownloadDir
	if dlDir == "" || len(s.otaPubKeys) == 0 {
		http.NotFound(w, r)
		return
	}

	// 1. 签名清单请求：仅允许 manifest-stable.json / manifest-beta.json，且必须通过 Ed25519 验签与通道匹配。
	if channel, ok := manifestChannelForName(name); ok {
		raw, modTime, _, ok := readVerifiedManifest(dlDir, channel, s.otaPubKeys)
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		http.ServeContent(w, r, name, modTime, bytes.NewReader(raw))
		return
	}

	// 2. 发布产物请求：必须被某个已验签清单引用，且磁盘文件的大小与 SHA-256 与清单完全一致。
	art, ok := findVerifiedArtifact(dlDir, name, s.otaPubKeys)
	if !ok {
		http.NotFound(w, r)
		return
	}
	serveVerifiedArtifact(w, r, dlDir, art)
}

func isSafeDownloadFilename(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, '\x00') {
		return false
	}
	return filepath.Base(name) == name
}

func manifestChannelForName(name string) (string, bool) {
	switch name {
	case ota.ManifestFilename("stable"):
		return "stable", true
	case ota.ManifestFilename("beta"):
		return "beta", true
	default:
		return "", false
	}
}

func openRegularFileInDir(dir, name string) (*os.File, os.FileInfo, error) {
	absRoot, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, err
	}
	full := filepath.Join(absRoot, name)
	absFull, err := filepath.Abs(full)
	if err != nil || filepath.Dir(absFull) != absRoot {
		return nil, nil, os.ErrNotExist
	}
	lfi, err := os.Lstat(absFull)
	if err != nil || !lfi.Mode().IsRegular() {
		return nil, nil, os.ErrNotExist
	}
	f, err := os.Open(absFull)
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, os.ErrNotExist
	}
	return f, fi, nil
}

func readVerifiedManifest(dlDir, channel string, pubKeys []ed25519.PublicKey) ([]byte, time.Time, *ota.ReleaseManifest, bool) {
	f, fi, err := openRegularFileInDir(dlDir, ota.ManifestFilename(channel))
	if err != nil {
		return nil, time.Time{}, nil, false
	}
	defer f.Close()
	if fi.Size() <= 0 || fi.Size() > ota.MaxManifestBytes {
		return nil, time.Time{}, nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, ota.MaxManifestBytes+1))
	if err != nil || int64(len(raw)) > ota.MaxManifestBytes {
		return nil, time.Time{}, nil, false
	}
	m, err := ota.VerifySignedManifest(raw, pubKeys)
	if err != nil || m.Channel != channel {
		return nil, time.Time{}, nil, false
	}
	return raw, fi.ModTime(), m, true
}

func findVerifiedArtifact(dlDir, name string, pubKeys []ed25519.PublicKey) (ota.ReleaseArtifact, bool) {
	for _, ch := range []string{"stable", "beta"} {
		_, _, m, ok := readVerifiedManifest(dlDir, ch, pubKeys)
		if !ok {
			continue
		}
		for _, art := range m.Artifacts {
			if art.File == name {
				return art, true
			}
		}
	}
	return ota.ReleaseArtifact{}, false
}

func serveVerifiedArtifact(w http.ResponseWriter, r *http.Request, dlDir string, art ota.ReleaseArtifact) {
	f, fi, err := openRegularFileInDir(dlDir, art.File)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	if fi.Size() != art.Size {
		http.NotFound(w, r)
		return
	}

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil || n != art.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), art.SHA256) {
		http.NotFound(w, r)
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, art.File, fi.ModTime(), f)
}
