package ota

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tokshare/internal/config"
)

// MirrorConfig 配置服务端从 GitHub Releases 同步发布镜像的参数。
type MirrorConfig struct {
	Dir           string
	GitHubRepo    string // owner/repo
	GitHubAPIBase string // 可选，默认 https://api.github.com
	ProxyURL      string // 可选 HTTP/HTTPS/SOCKS5 代理，如 http://127.0.0.1:7890
	PublicKeys    []ed25519.PublicKey
	Channels      []string     // 默认 ["stable", "beta"]
	HTTPClient    *http.Client // 可选覆盖
}

// SyncResult 汇总一次服务端同步结果。
type SyncResult struct {
	Updated map[string]string // channel -> 新同步的版本
	Skipped map[string]string // channel -> 保持不变的当前版本
}

// SyncFromGitHub 供服务端定时调用：从 GitHub Releases 拉取签名清单，验签并校验所有产物哈希后原子落盘。
func SyncFromGitHub(ctx context.Context, cfg MirrorConfig) (*SyncResult, error) {
	keys := cfg.PublicKeys
	if len(keys) == 0 {
		keys = DefaultPublicKeys()
	}
	if len(keys) == 0 {
		return nil, ErrNoPublicKeys
	}
	if strings.TrimSpace(cfg.Dir) == "" {
		return nil, errors.New("缺少镜像存储目录")
	}
	if strings.TrimSpace(cfg.GitHubRepo) == "" {
		return nil, errors.New("缺少 GitHub 仓库配置")
	}
	channels := cfg.Channels
	if len(channels) == 0 {
		channels = []string{"stable", "beta"}
	}
	client, err := buildMirrorHTTPClient(cfg)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
		return nil, err
	}

	gh := GitHubSource{Repo: cfg.GitHubRepo, APIBase: cfg.GitHubAPIBase}
	releases, err := gh.listReleases(ctx, client)
	if err != nil {
		return nil, fmt.Errorf("查询 GitHub Releases 失败: %w", err)
	}

	res := &SyncResult{
		Updated: map[string]string{},
		Skipped: map[string]string{},
	}

	var errs []error
	for _, ch := range channels {
		manifestName := ManifestFilename(ch)
		var matchedRel *githubRelease
		var manifestURL string
		for i := range releases {
			rel := &releases[i]
			if rel.Draft {
				continue
			}
			for _, a := range rel.Assets {
				if a.Name == manifestName && a.BrowserDownloadURL != "" {
					matchedRel = rel
					manifestURL = a.BrowserDownloadURL
					break
				}
			}
			if matchedRel != nil {
				break
			}
		}
		if matchedRel == nil {
			continue
		}

		rawManifest, err := httpGetBytes(ctx, client, manifestURL, MaxManifestBytes)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: 下载清单失败: %w", ch, err))
			continue
		}
		m, err := VerifySignedManifest(rawManifest, keys)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: 清单验签失败: %w", ch, err))
			continue
		}
		if m.Channel != ch {
			errs = append(errs, fmt.Errorf("%s: %w", ch, ErrChannelMismatch))
			continue
		}

		// 若本地已有不低于该版本的合法清单，跳过重复下载。
		if cur := readLocalManifest(cfg.Dir, ch, keys); cur != nil && !VersionGreater(m.Version, cur.Version) {
			res.Skipped[ch] = cur.Version
			continue
		}

		// 先下载并校验所有产物，全部通过后再原子写入清单。
		assetURLs := map[string]string{}
		for _, a := range matchedRel.Assets {
			assetURLs[a.Name] = a.BrowserDownloadURL
		}
		allOK := true
		for _, art := range m.Artifacts {
			dlURL := assetURLs[art.File]
			if dlURL == "" {
				errs = append(errs, fmt.Errorf("%s: Release 缺少产物 %s", ch, art.File))
				allOK = false
				break
			}
			dst := filepath.Join(cfg.Dir, art.File)
			// 上一轮已下完且与清单一致的产物直接沿用，慢链路下可跨多轮完成同步。
			if sum, size, herr := fileSHA256AndSize(dst); herr == nil && size == art.Size && strings.EqualFold(sum, art.SHA256) {
				continue
			}
			tmp := dst + ".sync.tmp"
			rc, err := httpGetStream(ctx, client, dlURL)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: 下载 %s 失败: %w", ch, art.File, err))
				allOK = false
				break
			}
			err = writeAndVerifyHash(tmp, rc, art.Size, art.SHA256)
			rc.Close()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: 校验 %s 失败: %w", ch, art.File, err))
				allOK = false
				break
			}
			if err := os.Rename(tmp, dst); err != nil {
				_ = os.Remove(tmp)
				errs = append(errs, fmt.Errorf("%s: 落盘 %s 失败: %w", ch, art.File, err))
				allOK = false
				break
			}
		}
		if !allOK {
			continue
		}

		if err := config.WriteFileAtomic(filepath.Join(cfg.Dir, manifestName), rawManifest, 0o644); err != nil {
			errs = append(errs, fmt.Errorf("%s: 写入清单失败: %w", ch, err))
			continue
		}
		res.Updated[ch] = m.Version
	}

	return res, errors.Join(errs...)
}

// ImportRelease 实现 `tokshare server release import` 的离线导入：
// 验签清单 -> 校验目录中所有产物大小与 SHA-256 -> 禁止降级 -> 原子复制到镜像目录。
func ImportRelease(manifestPath, artifactDir, destDir string, pubKeys []ed25519.PublicKey) (*ReleaseManifest, error) {
	keys := pubKeys
	if len(keys) == 0 {
		keys = DefaultPublicKeys()
	}
	if len(keys) == 0 {
		return nil, ErrNoPublicKeys
	}
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("读取清单失败: %w", err)
	}
	m, err := VerifySignedManifest(raw, keys)
	if err != nil {
		return nil, err
	}
	if cur := readLocalManifest(destDir, m.Channel, keys); cur != nil {
		cmp, err := CompareVersion(m.Version, cur.Version)
		if err == nil && cmp < 0 {
			return nil, fmt.Errorf("%w: 导入=%s 现有=%s", ErrVersionNotNewer, m.Version, cur.Version)
		}
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, err
	}
	if artifactDir == "" {
		artifactDir = filepath.Dir(manifestPath)
	}

	for _, art := range m.Artifacts {
		src := filepath.Join(artifactDir, art.File)
		f, err := os.Open(src)
		if err != nil {
			return nil, fmt.Errorf("缺少产物 %s: %w", art.File, err)
		}
		dst := filepath.Join(destDir, art.File)
		tmp := dst + ".import.tmp"
		err = writeAndVerifyHash(tmp, f, art.Size, art.SHA256)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("校验产物 %s 失败: %w", art.File, err)
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
	}

	manifestDst := filepath.Join(destDir, ManifestFilename(m.Channel))
	if err := config.WriteFileAtomic(manifestDst, raw, 0o644); err != nil {
		return nil, err
	}
	return m, nil
}

// LatestVersions 读取镜像目录中通过验签的各通道最新版本号，供服务端心跳响应返回。
func LatestVersions(dir string, pubKeys []ed25519.PublicKey) map[string]string {
	keys := pubKeys
	if len(keys) == 0 {
		keys = DefaultPublicKeys()
	}
	if len(keys) == 0 || dir == "" {
		return nil
	}
	out := map[string]string{}
	for _, ch := range []string{"stable", "beta"} {
		if m := readLocalManifest(dir, ch, keys); m != nil {
			out[ch] = m.Version
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// DownloadHandler 返回只读的 /download/* HTTP 处理器，防止路径穿越和目录浏览。
func DownloadHandler(dir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/download/")
		name = strings.TrimPrefix(name, "/")
		if strings.HasPrefix(name, ".") || validateAssetFilename(name) != nil {
			http.NotFound(w, r)
			return
		}
		full := filepath.Join(dir, name)
		fi, err := os.Stat(full)
		if err != nil || fi.IsDir() {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, full)
	})
}

func readLocalManifest(dir, channel string, keys []ed25519.PublicKey) *ReleaseManifest {
	b, err := os.ReadFile(filepath.Join(dir, ManifestFilename(channel)))
	if err != nil {
		return nil
	}
	m, err := VerifySignedManifest(b, keys)
	if err != nil || m.Channel != channel {
		return nil
	}
	return m
}

func buildMirrorHTTPClient(cfg MirrorConfig) (*http.Client, error) {
	if cfg.HTTPClient != nil {
		return cfg.HTTPClient, nil
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if strings.TrimSpace(cfg.ProxyURL) != "" {
		pu, err := url.Parse(strings.TrimSpace(cfg.ProxyURL))
		if err != nil {
			return nil, fmt.Errorf("无效代理地址 %q: %w", cfg.ProxyURL, err)
		}
		tr.Proxy = http.ProxyURL(pu)
	}
	return &http.Client{
		Transport: tr,
		Timeout:   30 * time.Minute, // 慢代理下单个产物可能超过 5 分钟，整轮由调用方 ctx 限时
	}, nil
}
