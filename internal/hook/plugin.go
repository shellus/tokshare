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
	"path"
	"strings"
	"time"

	"tokshare/internal/protocol"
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

	// StatusPath 非空时，每轮轮询后把插件状态写入该文件，供 agent 随诊断上报。
	StatusPath string
	// Version 是当前插件进程的版本号，写入状态文件。
	Version string
	// WatchBinary 非空时，每轮轮询前检查该可执行文件；被 OTA 替换后插件以错误退出，
	// 由 App sidecar 的 on-failure 策略用新版本重新拉起。
	WatchBinary string
}

// ErrBinaryReplaced 表示插件所用的 tokshare 可执行文件已被替换，需要退出以加载新版本。
var ErrBinaryReplaced = errors.New("tokshare 可执行文件已更新，插件退出以加载新版本")

// AppPluginRunner 定期请求本机 Antigravity App LS 获取配额与账号并写入本地 spool。
type AppPluginRunner struct {
	opts       AppPluginOptions
	httpClient *http.Client
	status     protocol.PluginStatus
	binStamp   fileStamp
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
	r := &AppPluginRunner{opts: opts, httpClient: hc}
	r.status = protocol.PluginStatus{
		Version:   opts.Version,
		PID:       os.Getpid(),
		StartedAt: opts.Now().UTC().UnixMilli(),
	}
	if opts.WatchBinary != "" {
		r.binStamp, _ = statFile(opts.WatchBinary)
	}
	return r
}

// Run 持续轮询本机 LS 直到 ctx 取消。
// 遇到缺少环境变量或单次请求失败不异常退出，避免触发 sidecar 的 on-failure 崩溃重启循环；
// 唯一的错误退出是检测到可执行文件被替换（每次升级只发生一次）。
func (r *AppPluginRunner) Run(ctx context.Context) error {
	if err := r.tick(ctx); err != nil {
		return err
	}

	ticker := time.NewTicker(r.opts.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := r.tick(ctx); err != nil {
				return err
			}
		}
	}
}

func (r *AppPluginRunner) tick(ctx context.Context) error {
	if r.BinaryReplaced() {
		r.status.ExitReason = "binary_replaced"
		r.writeStatus()
		return ErrBinaryReplaced
	}
	_, _ = r.PollOnce(ctx)
	return nil
}

// BinaryReplaced 报告所监视的可执行文件是否已与启动时不同。
// 文件暂时不存在（替换过程中）不算替换，等下一轮再判断。
func (r *AppPluginRunner) BinaryReplaced() bool {
	if r.opts.WatchBinary == "" || r.binStamp.zero() {
		return false
	}
	cur, err := statFile(r.opts.WatchBinary)
	if err != nil {
		return false
	}
	return cur != r.binStamp
}

// Status 返回插件当前状态的副本。
func (r *AppPluginRunner) Status() protocol.PluginStatus {
	st := r.status
	st.Calls = append([]protocol.PluginCall(nil), r.status.Calls...)
	return st
}

func (r *AppPluginRunner) writeStatus() {
	if r.opts.StatusPath == "" {
		return
	}
	r.status.UpdatedAt = r.opts.Now().UTC().UnixMilli()
	_ = WritePluginStatus(r.opts.StatusPath, r.status)
}

// PollOnce 执行单次本机 LS 轮询并将有效记录写入 spool。
func (r *AppPluginRunner) PollOnce(ctx context.Context) (*Record, error) {
	defer r.writeStatus()
	rawAddr := strings.TrimSpace(r.opts.Getenv("ANTIGRAVITY_LS_ADDRESS"))
	csrf := strings.TrimSpace(r.opts.Getenv("ANTIGRAVITY_CSRF_TOKEN"))
	r.status.EnvMissing = rawAddr == "" || csrf == ""
	if r.status.EnvMissing {
		return nil, errors.New("缺少 ANTIGRAVITY_LS_ADDRESS 或 ANTIGRAVITY_CSRF_TOKEN")
	}

	baseURLs, err := normalizeLoopbackBaseURLs(rawAddr)
	if err != nil {
		return nil, err
	}

	now := r.opts.Now().UTC().UnixMilli()
	var merged *Record
	var lastErr error
	calls := make([]protocol.PluginCall, 0, 2)

	// 优先查 RetrieveUserQuotaSummary（含分组 bucketId 与窗口），再查 GetUserStatus（补齐账号 email/planTier）。
	for _, ep := range []string{lsEndpointQuotaSummary, lsEndpointUserStatus} {
		body, httpStatus, callErr := r.postLS(ctx, baseURLs, ep, csrf)
		call := protocol.PluginCall{Endpoint: path.Base(ep), At: now, HTTPStatus: httpStatus}
		if callErr != nil {
			call.Error = truncateDiagText(callErr.Error())
			calls = append(calls, call)
			lastErr = callErr
			continue
		}
		call.Fields = JSONFieldPaths(body, maxDiagFieldDepth, maxDiagFields)
		if ep == lsEndpointQuotaSummary {
			call.Buckets = AppQuotaBuckets(body, maxDiagBuckets)
		}
		rec, perr := ParseAppPluginResponse(body, now)
		if perr != nil {
			call.Error = truncateDiagText("解析失败: " + perr.Error())
		}
		if rec != nil {
			call.Account = rec.Account != nil
			call.Observations = len(rec.Observations)
		}
		calls = append(calls, call)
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

	r.status.Calls = calls
	if merged == nil {
		return nil, lastErr
	}
	if merged.Account != nil {
		r.status.Account = merged.Account.Label
		r.status.PlanTier = merged.Account.PlanTier
	}
	if r.opts.Spool != nil {
		if err := r.opts.Spool.Append(merged); err != nil {
			return merged, err
		}
	}
	r.status.LastRecordAt = now
	return merged, nil
}

// postLS 依次尝试各候选地址，返回响应体与最后一次收到的 HTTP 状态码（未收到响应时为 0）。
func (r *AppPluginRunner) postLS(ctx context.Context, baseURLs []string, endpoint, csrf string) ([]byte, int, error) {
	var lastErr error
	lastStatus := 0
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
		lastStatus = resp.StatusCode
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxPluginResponseBytes))
		resp.Body.Close()
		cancel()

		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			lastErr = fmt.Errorf("LS %s HTTP %d", path.Base(endpoint), resp.StatusCode)
			continue
		}
		return body, resp.StatusCode, nil
	}
	return nil, lastStatus, lastErr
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
