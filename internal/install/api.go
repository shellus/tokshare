package install

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"runtime"
	"strings"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/ota"
	"tokshare/internal/protocol"
)

// PoolInfo 是加入拼车池后服务端返回的摘要。
type PoolInfo struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// AssignmentRequest 是“最近 7 天是否一直使用当前账号”的手动归属请求。
// 区间口径为半开 [From, To)，与服务端 account_assignments 的 [valid_from, valid_to) 一致。
type AssignmentRequest struct {
	HostID  string        `json:"host_id"`
	Client  model.Client  `json:"client"`
	From    int64         `json:"from"` // UTC 毫秒（含）
	To      int64         `json:"to"`   // UTC 毫秒（不含）
	Account model.Account `json:"account"`
}

// ServerClient 定义安装阶段与服务端交互的最小接口，便于接线调整与测试。
type ServerClient interface {
	CreateUser(ctx context.Context) (personalKey string, err error)
	Login(ctx context.Context, key string) (spaceKind string, err error)
	JoinPool(ctx context.Context, poolKey, nickname string) (PoolInfo, error)
	ShareAccount(ctx context.Context, poolID string, acct model.Account) error
	AssignAccount(ctx context.Context, req AssignmentRequest) error
}

// HTTPServerClient 按 docs/dev-spec/api.md 与真实 tokshare 服务端交互。
type HTTPServerClient struct {
	BaseURL     string
	Client      *http.Client
	PersonalKey string
	HostID      string
	Channel     string
}

func NewHTTPServerClient(baseURL string, httpClient *http.Client) (*HTTPServerClient, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil, errors.New("缺少 --server 地址")
	}
	if httpClient == nil {
		jar, _ := cookiejar.New(nil)
		httpClient = &http.Client{
			Timeout: 30 * time.Second,
			Jar:     jar,
		}
	} else if httpClient.Jar == nil {
		jar, _ := cookiejar.New(nil)
		cloned := *httpClient
		cloned.Jar = jar
		httpClient = &cloned
	}
	return &HTTPServerClient{BaseURL: baseURL, Client: httpClient}, nil
}

func (c *HTTPServerClient) CreateUser(ctx context.Context) (string, error) {
	var resp struct {
		Key string `json:"key"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/users", map[string]any{}, &resp); err != nil {
		return "", err
	}
	if resp.Key == "" {
		return "", errors.New("服务端未返回个人 KEY")
	}
	return model.NormalizeKey(resp.Key)
}

func (c *HTTPServerClient) Login(ctx context.Context, key string) (string, error) {
	var resp struct {
		Type string `json:"type"`
		Kind string `json:"kind"` // 兼容早期 mock
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/session", map[string]string{"key": key}, &resp); err != nil {
		return "", err
	}
	kind := firstNonEmpty(resp.Type, resp.Kind)
	if kind == "user" || kind == "" {
		if norm, err := model.NormalizeKey(key); err == nil {
			c.PersonalKey = norm
		} else {
			c.PersonalKey = strings.TrimSpace(key)
		}
	}
	return kind, nil
}

func (c *HTTPServerClient) JoinPool(ctx context.Context, poolKey, nickname string) (PoolInfo, error) {
	var resp struct {
		PoolID   string `json:"pool_id"`
		PoolName string `json:"pool_name"`
		ID       string `json:"id"`
		Name     string `json:"name"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/me/pools", map[string]string{
		"pool_key": poolKey,
		"nickname": nickname,
	}, &resp)
	return PoolInfo{
		ID:   firstNonEmpty(resp.PoolID, resp.ID),
		Name: firstNonEmpty(resp.PoolName, resp.Name),
	}, err
}

// ShareAccount 将本地检测到的账号共享到指定拼车池。
// 若该账号尚未上报到服务端，先发一次轻量 bootstrap ingest（仅心跳 + 账号元数据，无事件）在服务端落库，
// 随后取回服务端 account_id 并调用 POST /api/v1/me/shares。
func (c *HTTPServerClient) ShareAccount(ctx context.Context, poolID string, acct model.Account) error {
	accountID, err := c.ensureAccountID(ctx, acct)
	if err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodPost, "/api/v1/me/shares", map[string]any{
		"pool_id":    poolID,
		"account_id": accountID,
	}, nil)
}

// AssignAccount 提交“最近 7 天是否一直使用当前账号”的手动归属规则。
// 若该主机或账号尚未上报到服务端，先发一次轻量 bootstrap ingest 建档再提交 POST /api/v1/me/assignments。
func (c *HTTPServerClient) AssignAccount(ctx context.Context, req AssignmentRequest) error {
	if req.HostID != "" && c.HostID == "" {
		c.HostID = req.HostID
	}
	accountID, err := c.ensureAccountID(ctx, req.Account)
	if err != nil {
		return err
	}
	return c.doJSON(ctx, http.MethodPost, "/api/v1/me/assignments", map[string]any{
		"host_id":    req.HostID,
		"client":     req.Client,
		"valid_from": req.From,
		"valid_to":   req.To,
		"account_id": accountID,
	}, nil)
}

func (c *HTTPServerClient) ensureAccountID(ctx context.Context, acct model.Account) (int64, error) {
	if id, ok, err := c.lookupAccountID(ctx, acct.Key); err != nil {
		return 0, err
	} else if ok {
		return id, nil
	}

	// 新账号尚未上报到服务端：发一次轻量心跳 + 账号元数据注册主机与账号，再取 account_id。
	if err := c.bootstrapAccount(ctx, acct); err != nil {
		return 0, fmt.Errorf("首次注册账号 %s 到服务端失败: %w", acct.Label, err)
	}
	id, ok, err := c.lookupAccountID(ctx, acct.Key)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("账号 %s 注册后仍未在服务端找到", acct.Label)
	}
	return id, nil
}

func (c *HTTPServerClient) lookupAccountID(ctx context.Context, accountKey string) (int64, bool, error) {
	var resp struct {
		Accounts []struct {
			ID  int64  `json:"id"`
			Key string `json:"key"`
		} `json:"accounts"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/me/accounts", nil, &resp); err != nil {
		return 0, false, err
	}
	for _, a := range resp.Accounts {
		if a.Key == accountKey {
			return a.ID, true, nil
		}
	}
	return 0, false, nil
}

func (c *HTTPServerClient) bootstrapAccount(ctx context.Context, acct model.Account) error {
	if c.PersonalKey == "" {
		return errors.New("缺少个人 KEY，无法执行首次账号上报")
	}
	hostID := c.HostID
	if hostID == "" {
		hostID = "install-bootstrap"
	}
	ch := c.Channel
	if ch == "" {
		ch = "stable"
	}
	hostname, _ := os.Hostname()
	if len(hostname) > 64 {
		hostname = hostname[:64]
	}
	payload := protocol.IngestRequest{
		Protocol: protocol.Version,
		SentAt:   time.Now().UTC().UnixMilli(),
		Heartbeat: protocol.Heartbeat{
			HostID:       hostID,
			Hostname:     hostname,
			OS:           runtime.GOOS,
			Arch:         runtime.GOARCH,
			AgentVersion: ota.Version,
			Channel:      ch,
		},
		Accounts: []model.Account{acct},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	if _, err := gw.Write(raw); err != nil {
		return err
	}
	if err := gw.Close(); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/v1/ingest", bytes.NewReader(gzBuf.Bytes()))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.PersonalKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Origin", c.BaseURL)
	req.Header.Set("User-Agent", "tokshare/"+ota.Version)

	resp, err := c.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var pe protocol.Error
		if json.Unmarshal(respBytes, &pe) == nil && pe.Message != "" {
			return fmt.Errorf("HTTP %d (%s): %s", resp.StatusCode, pe.Code, pe.Message)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return nil
}

func (c *HTTPServerClient) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bodyReader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.PersonalKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.PersonalKey)
	}
	req.Header.Set("Origin", c.BaseURL)
	req.Header.Set("User-Agent", "tokshare/"+ota.Version)

	resp, err := c.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var pe protocol.Error
		if json.Unmarshal(respBytes, &pe) == nil && pe.Message != "" {
			return fmt.Errorf("HTTP %d (%s): %s", resp.StatusCode, pe.Code, pe.Message)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	if out != nil && len(bytes.TrimSpace(respBytes)) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("解析服务端响应失败: %w", err)
		}
	}
	return nil
}
