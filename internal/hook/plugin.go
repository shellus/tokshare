package hook

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	defaultPluginPollInterval   = 20 * time.Second
	defaultPluginRequestTimeout = 5 * time.Second
	maxPluginResponseBytes      = 2 << 20

	lsEndpointQuotaSummary = "/exa.language_server_pb.LanguageServerService/RetrieveUserQuotaSummary"
	lsEndpointUserStatus   = "/exa.language_server_pb.LanguageServerService/GetUserStatus"
)

// AppPluginOptions 配置 Antigravity App sidecar 插件进程。
// 严格遵守项目约束：只读取官方插件注入的 ANTIGRAVITY_LS_ADDRESS 与 ANTIGRAVITY_CSRF_TOKEN，
// 且仅允许访问本机环回地址，不读取进程内存/命令行/凭据文件，不直连 Google 后端。
type AppPluginOptions struct {
	Spool        *Spool
	PollInterval time.Duration
	Timeout      time.Duration
	Getenv       func(string) string
	Now          func() time.Time
	HTTPClient   *http.Client
}

// AppPluginRunner 定期请求本机 Antigravity App LS 获取配额与账号并写入本地 spool。
type AppPluginRunner struct {
	opts       AppPluginOptions
	httpClient *http.Client
}

// NewAppPluginRunner 构造 Antigravity App 插件运行器。
func NewAppPluginRunner(opts AppPluginOptions) *AppPluginRunner {
	if opts.PollInterval <= 0 {
		opts.PollInterval = defaultPluginPollInterval
	}
	if opts.Timeout <= 0 {
		opts.Timeout = defaultPluginRequestTimeout
	}
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	hc := opts.HTTPClient
	if hc == nil {
		// 本机 LS 可能使用自签名 HTTPS，仅限本机环回校验通过后调用。
		tr := &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // loopback-only LS
		}
		hc = &http.Client{Timeout: opts.Timeout, Transport: tr}
	}
	return &AppPluginRunner{opts: opts, httpClient: hc}
}

// Run 持续轮询本机 LS 直到 ctx 取消。
// 遇到缺少环境变量或单次请求失败不异常退出，避免触发 sidecar 的 on-failure 崩溃重启循环。
func (r *AppPluginRunner) Run(ctx context.Context) error {
	_, _ = r.PollOnce(ctx)

	ticker := time.NewTicker(r.opts.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			_, _ = r.PollOnce(ctx)
		}
	}
}

// PollOnce 执行单次本机 LS 轮询并将有效记录写入 spool。
func (r *AppPluginRunner) PollOnce(ctx context.Context) (*Record, error) {
	rawAddr := strings.TrimSpace(r.opts.Getenv("ANTIGRAVITY_LS_ADDRESS"))
	csrf := strings.TrimSpace(r.opts.Getenv("ANTIGRAVITY_CSRF_TOKEN"))
	if rawAddr == "" || csrf == "" {
		return nil, errors.New("缺少 ANTIGRAVITY_LS_ADDRESS 或 ANTIGRAVITY_CSRF_TOKEN")
	}

	baseURLs, err := normalizeLoopbackBaseURLs(rawAddr)
	if err != nil {
		return nil, err
	}

	now := r.opts.Now().UTC().UnixMilli()
	var merged *Record
	var lastErr error

	// 优先查 RetrieveUserQuotaSummary（含分组 bucketId 与窗口），再查 GetUserStatus（补齐账号 email/planTier）。
	for _, ep := range []string{lsEndpointQuotaSummary, lsEndpointUserStatus} {
		body, callErr := r.postLS(ctx, baseURLs, ep, csrf)
		if callErr != nil {
			lastErr = callErr
			continue
		}
		rec, perr := ParseAppPluginResponse(body, now)
		if perr != nil || rec == nil {
			continue
		}
		if merged == nil {
			merged = rec
		} else {
			if merged.Account == nil && rec.Account != nil {
				merged.Account = rec.Account
				for i := range merged.Observations {
					if merged.Observations[i].AccountRef == "" {
						merged.Observations[i].AccountRef = rec.Account.Key
					}
				}
			}
			merged.Observations = append(merged.Observations, rec.Observations...)
		}
	}

	if merged == nil {
		return nil, lastErr
	}
	if r.opts.Spool != nil {
		if err := r.opts.Spool.Append(merged); err != nil {
			return merged, err
		}
	}
	return merged, nil
}

func (r *AppPluginRunner) postLS(ctx context.Context, baseURLs []string, endpoint, csrf string) ([]byte, error) {
	var lastErr error
	for _, base := range baseURLs {
		reqCtx, cancel := context.WithTimeout(ctx, r.opts.Timeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base+endpoint, bytes.NewReader([]byte("{}")))
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connect-Protocol-Version", "1")
		// 同时携带 Antigravity 2.x（x-antigravity-csrf-token）与旧版 LS（X-Codeium-Csrf-Token）CSRF 头，仅发往已校验的环回地址。
		req.Header.Set("X-Antigravity-Csrf-Token", csrf)
		req.Header.Set("X-Codeium-Csrf-Token", csrf)

		resp, err := r.httpClient.Do(req)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxPluginResponseBytes))
		resp.Body.Close()
		cancel()

		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			lastErr = fmt.Errorf("LS %s HTTP %d", endpoint, resp.StatusCode)
			continue
		}
		return body, nil
	}
	return nil, lastErr
}

// normalizeLoopbackBaseURLs 严格校验地址指向本机环回，防止向外部主机泄露 CSRF 令牌。
func normalizeLoopbackBaseURLs(raw string) ([]string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return nil, errors.New("空地址")
	}

	hasScheme := strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://")
	parseTarget := raw
	if !hasScheme {
		parseTarget = "https://" + raw
	}
	u, err := url.Parse(parseTarget)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("无效的 LS 地址: %q", raw)
	}
	host := u.Hostname()
	if !isLoopbackHost(host) {
		return nil, fmt.Errorf("拒绝非本机环回 LS 地址: %q", host)
	}

	if hasScheme {
		return []string{u.Scheme + "://" + u.Host}, nil
	}
	// Antigravity 2.x 本机 LS 默认明文 HTTP（host:port 无 scheme），失败时回退自签名 HTTPS。
	return []string{"http://" + u.Host, "https://" + u.Host}, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
