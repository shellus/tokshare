package ota

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	MaxManifestBytes = 2 << 20   // 2 MiB
	MaxArtifactBytes = 128 << 20 // 128 MiB
)

// Source 抽象一个发布下载源（目标服务器 /download 或 GitHub Releases）。
type Source interface {
	Name() string
	FetchManifest(ctx context.Context, client *http.Client, channel string) ([]byte, error)
	DownloadAsset(ctx context.Context, client *http.Client, version, filename string) (io.ReadCloser, error)
}

// ServerSource 指向某台 tokshare 服务端的 /download 镜像。
type ServerSource struct {
	BaseURL string // 例如 https://example.com
}

func (s ServerSource) Name() string {
	return strings.TrimRight(s.BaseURL, "/") + "/download"
}

func (s ServerSource) FetchManifest(ctx context.Context, client *http.Client, channel string) ([]byte, error) {
	u := strings.TrimRight(s.BaseURL, "/") + "/download/" + ManifestFilename(channel)
	return httpGetBytes(ctx, client, u, MaxManifestBytes)
}

func (s ServerSource) DownloadAsset(ctx context.Context, client *http.Client, _, filename string) (io.ReadCloser, error) {
	if err := validateAssetFilename(filename); err != nil {
		return nil, err
	}
	u := strings.TrimRight(s.BaseURL, "/") + "/download/" + filename
	return httpGetStream(ctx, client, u)
}

// GitHubSource 指向 GitHub Releases（用作所有目标服务器失败时的最后兜底源）。
type GitHubSource struct {
	Repo    string // owner/repo
	APIBase string // 默认 https://api.github.com
}

func (g GitHubSource) Name() string {
	return "github:" + g.Repo
}

func (g GitHubSource) apiBase() string {
	if strings.TrimSpace(g.APIBase) != "" {
		return strings.TrimRight(g.APIBase, "/")
	}
	return "https://api.github.com"
}

type githubRelease struct {
	TagName    string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Assets     []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func (g GitHubSource) listReleases(ctx context.Context, client *http.Client) ([]githubRelease, error) {
	if strings.TrimSpace(g.Repo) == "" {
		return nil, errors.New("未配置 GitHub 仓库")
	}
	u := g.apiBase() + "/repos/" + strings.Trim(g.Repo, "/") + "/releases?per_page=20"
	b, err := httpGetBytes(ctx, client, u, MaxManifestBytes)
	if err != nil {
		return nil, err
	}
	var releases []githubRelease
	if err := json.Unmarshal(b, &releases); err != nil {
		return nil, err
	}
	return releases, nil
}

func (g GitHubSource) FetchManifest(ctx context.Context, client *http.Client, channel string) ([]byte, error) {
	releases, err := g.listReleases(ctx, client)
	if err != nil {
		return nil, err
	}
	want := ManifestFilename(channel)
	for _, rel := range releases {
		if rel.Draft {
			continue
		}
		for _, a := range rel.Assets {
			if a.Name == want && a.BrowserDownloadURL != "" {
				return httpGetBytes(ctx, client, a.BrowserDownloadURL, MaxManifestBytes)
			}
		}
	}
	return nil, fmt.Errorf("未找到 %s 通道清单", channel)
}

func (g GitHubSource) DownloadAsset(ctx context.Context, client *http.Client, version, filename string) (io.ReadCloser, error) {
	if err := validateAssetFilename(filename); err != nil {
		return nil, err
	}
	releases, err := g.listReleases(ctx, client)
	if err != nil {
		return nil, err
	}
	for _, rel := range releases {
		if rel.Draft {
			continue
		}
		if version != "" && rel.TagName != version && strings.TrimPrefix(rel.TagName, "v") != strings.TrimPrefix(version, "v") {
			continue
		}
		for _, a := range rel.Assets {
			if a.Name == filename && a.BrowserDownloadURL != "" {
				return httpGetStream(ctx, client, a.BrowserDownloadURL)
			}
		}
	}
	return nil, fmt.Errorf("GitHub Release %s 中未找到产物 %s", version, filename)
}

// BuildSources 按规范顺序构造下载源：各目标服务器 /download 优先，最后 GitHub Releases。
func BuildSources(serverURLs []string, githubRepo string) []Source {
	seen := map[string]bool{}
	var sources []Source
	for _, u := range serverURLs {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		sources = append(sources, ServerSource{BaseURL: u})
	}
	if strings.TrimSpace(githubRepo) != "" {
		sources = append(sources, GitHubSource{Repo: strings.TrimSpace(githubRepo)})
	}
	return sources
}

// DownloadedRelease 是已验签、已校验哈希并解包到临时目录的新版程序。
type DownloadedRelease struct {
	Manifest    *ReleaseManifest
	Artifact    *ReleaseArtifact
	SourceName  string
	TempDir     string
	TokshareBin string
	LauncherBin string
	SelfChecked bool
}

// Cleanup 删除临时下载和解包目录。
func (d *DownloadedRelease) Cleanup() {
	if d != nil && d.TempDir != "" {
		_ = os.RemoveAll(d.TempDir)
	}
}

// FetchOptions 控制下载与校验行为。
type FetchOptions struct {
	Sources        []Source
	PublicKeys     []ed25519.PublicKey
	CurrentVersion string
	Channel        string
	OS             string // 默认 runtime.GOOS
	Arch           string // 默认 runtime.GOARCH
	State          *UpdateState
	HTTPClient     *http.Client
	TempRoot       string
	SkipSelfCheck  bool // 跨平台单元测试用，生产环境为 false
	SelfCheckArgs  []string
}

// CheckManifest 依次从多个下载源拉取并验签清单，返回第一个有效且更新的清单。
func CheckManifest(ctx context.Context, opts FetchOptions) (*ReleaseManifest, *ReleaseArtifact, Source, error) {
	if len(opts.PublicKeys) == 0 {
		return nil, nil, nil, ErrNoPublicKeys
	}
	goos := opts.OS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.Arch
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	if len(opts.Sources) == 0 {
		return nil, nil, nil, errors.New("未配置任何下载源")
	}

	var errs []error
	for _, src := range opts.Sources {
		raw, err := src.FetchManifest(ctx, httpClient, opts.Channel)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src.Name(), err))
			continue
		}
		m, err := VerifySignedManifest(raw, opts.PublicKeys)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src.Name(), err))
			continue
		}
		art, err := SelectArtifact(m, opts.CurrentVersion, opts.Channel, goos, goarch)
		if err != nil {
			// 版本不高于当前或平台不符属于确定性拒绝，直接记录并尝试下一个源（或汇总返回）。
			errs = append(errs, fmt.Errorf("%s: %w", src.Name(), err))
			continue
		}
		if opts.State != nil && opts.State.IsBlacklisted(m.Version) {
			return nil, nil, nil, fmt.Errorf("%w: %s", ErrBlacklisted, m.Version)
		}
		return m, art, src, nil
	}
	return nil, nil, nil, errors.Join(errs...)
}

// DownloadAndVerify 从下载源拉取已验签清单、下载对应平台产物、校验 SHA-256 与大小、解包并自检。
func DownloadAndVerify(ctx context.Context, opts FetchOptions) (*DownloadedRelease, error) {
	if len(opts.PublicKeys) == 0 {
		return nil, ErrNoPublicKeys
	}
	goos := opts.OS
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := opts.Arch
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 2 * time.Minute}
	}
	if len(opts.Sources) == 0 {
		return nil, errors.New("未配置任何下载源")
	}

	var errs []error
	for _, src := range opts.Sources {
		raw, err := src.FetchManifest(ctx, httpClient, opts.Channel)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src.Name(), err))
			continue
		}
		m, err := VerifySignedManifest(raw, opts.PublicKeys)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src.Name(), err))
			continue
		}
		art, err := SelectArtifact(m, opts.CurrentVersion, opts.Channel, goos, goarch)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src.Name(), err))
			continue
		}
		if opts.State != nil && opts.State.IsBlacklisted(m.Version) {
			return nil, fmt.Errorf("%w: %s", ErrBlacklisted, m.Version)
		}

		dl, err := downloadOne(ctx, httpClient, src, m, art, goos, opts)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", src.Name(), err))
			continue
		}
		return dl, nil
	}
	return nil, errors.Join(errs...)
}

func downloadOne(ctx context.Context, client *http.Client, src Source, m *ReleaseManifest, art *ReleaseArtifact, goos string, opts FetchOptions) (*DownloadedRelease, error) {
	if opts.TempRoot != "" {
		if err := os.MkdirAll(opts.TempRoot, 0o700); err != nil {
			return nil, err
		}
	}
	tmpDir, err := os.MkdirTemp(opts.TempRoot, "tokshare-ota-*")
	if err != nil {
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	rc, err := src.DownloadAsset(ctx, client, m.Version, art.File)
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	archivePath := filepath.Join(tmpDir, art.File)
	if err := writeAndVerifyHash(archivePath, rc, art.Size, art.SHA256); err != nil {
		return nil, err
	}

	extractDir := filepath.Join(tmpDir, "extract")
	if err := os.MkdirAll(extractDir, 0o700); err != nil {
		return nil, err
	}
	if err := extractArchive(archivePath, extractDir); err != nil {
		return nil, err
	}

	tokName := BinaryName("tokshare", goos)
	launcherName := BinaryName("tokshare-launcher", goos)
	tokPath := filepath.Join(extractDir, tokName)
	if _, err := os.Stat(tokPath); err != nil {
		return nil, fmt.Errorf("升级包缺少 %s", tokName)
	}
	var launcherPath string
	lp := filepath.Join(extractDir, launcherName)
	if _, err := os.Stat(lp); err == nil {
		launcherPath = lp
	}

	selfChecked := false
	if !opts.SkipSelfCheck && goos == runtime.GOOS {
		if err := selfCheckBinary(ctx, tokPath, opts.SelfCheckArgs); err != nil {
			return nil, err
		}
		selfChecked = true
	}

	cleanup = false
	return &DownloadedRelease{
		Manifest:    m,
		Artifact:    art,
		SourceName:  src.Name(),
		TempDir:     tmpDir,
		TokshareBin: tokPath,
		LauncherBin: launcherPath,
		SelfChecked: selfChecked,
	}, nil
}

func BinaryName(base, goos string) string {
	if goos == "windows" {
		return base + ".exe"
	}
	return base
}

func writeAndVerifyHash(dstPath string, r io.Reader, expectedSize int64, expectedSHA256 string) error {
	if expectedSize <= 0 || expectedSize > MaxArtifactBytes {
		return fmt.Errorf("%w: 预期大小 %d 超出限制", ErrSizeMismatch, expectedSize)
	}
	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	limited := io.LimitReader(r, expectedSize+1)
	n, err := io.Copy(io.MultiWriter(f, h), limited)
	cerr := f.Close()
	if err != nil {
		_ = os.Remove(dstPath)
		return err
	}
	if cerr != nil {
		_ = os.Remove(dstPath)
		return cerr
	}
	if n != expectedSize {
		_ = os.Remove(dstPath)
		return fmt.Errorf("%w: 实际=%d 预期=%d", ErrSizeMismatch, n, expectedSize)
	}
	gotHash := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(gotHash, expectedSHA256) {
		_ = os.Remove(dstPath)
		return fmt.Errorf("%w: 实际=%s 预期=%s", ErrHashMismatch, gotHash, expectedSHA256)
	}
	return nil
}

func extractArchive(archivePath, destDir string) error {
	lower := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return extractZip(archivePath, destDir)
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return extractTarGz(archivePath, destDir)
	default:
		return fmt.Errorf("不支持的归档格式: %s", filepath.Base(archivePath))
	}
}

func extractZip(archivePath, destDir string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := filepath.Base(strings.ReplaceAll(f.Name, `\`, "/"))
		if err := validateAssetFilename(name); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = writeExtractedFile(filepath.Join(destDir, name), rc)
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func extractTarGz(archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := filepath.Base(strings.ReplaceAll(hdr.Name, `\`, "/"))
		if err := validateAssetFilename(name); err != nil {
			return err
		}
		if err := writeExtractedFile(filepath.Join(destDir, name), tr); err != nil {
			return err
		}
	}
	return nil
}

func writeExtractedFile(dst string, r io.Reader) error {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, MaxArtifactBytes+1))
	cerr := f.Close()
	if err != nil {
		return err
	}
	if cerr != nil {
		return cerr
	}
	if n > MaxArtifactBytes {
		_ = os.Remove(dst)
		return errors.New("解压文件超出大小限制")
	}
	return nil
}

func selfCheckBinary(ctx context.Context, binPath string, args []string) error {
	if len(args) == 0 {
		args = []string{"version"}
	}
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(checkCtx, binPath, args...)
	configureAgentCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %v (%s)", ErrSelfCheckFailed, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func httpGetBytes(ctx context.Context, client *http.Client, u string, maxBytes int64) ([]byte, error) {
	rc, err := httpGetStream(ctx, client, u)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("响应体超过上限 %d 字节", maxBytes)
	}
	return b, nil
}

func httpGetStream(ctx context.Context, client *http.Client, u string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "tokshare/"+Version)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, u)
	}
	return resp.Body, nil
}
