package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

// PoolInfo 是加入拼车池后服务端返回的摘要。
type PoolInfo struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// AssignmentRequest 是“最近 7 天是否一直使用当前账号”的手动归属请求。
type AssignmentRequest struct {
	HostID  string        `json:"host_id"`
	Client  model.Client  `json:"client"`
	From    int64         `json:"from"` // UTC 毫秒
	To      int64         `json:"to"`   // UTC 毫秒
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

// HTTPServerClient 按 architecture.md 接口约定调用 tokshare 服务端。
type HTTPServerClient struct {
	BaseURL string
	Client  *http.Client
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
	if err := c.postJSON(ctx, "/api/v1/users", map[string]any{}, &resp); err != nil {
		return "", err
	}
	if resp.Key == "" {
		return "", errors.New("服务端未返回个人 KEY")
	}
	return model.NormalizeKey(resp.Key)
}

func (c *HTTPServerClient) Login(ctx context.Context, key string) (string, error) {
	var resp struct {
		Kind string `json:"kind"`
	}
	if err := c.postJSON(ctx, "/api/v1/session", map[string]string{"key": key}, &resp); err != nil {
		return "", err
	}
	return resp.Kind, nil
}

func (c *HTTPServerClient) JoinPool(ctx context.Context, poolKey, nickname string) (PoolInfo, error) {
	var resp PoolInfo
	err := c.postJSON(ctx, "/api/v1/me/pools", map[string]string{
		"pool_key": poolKey,
		"nickname": nickname,
	}, &resp)
	return resp, err
}

func (c *HTTPServerClient) ShareAccount(ctx context.Context, poolID string, acct model.Account) error {
	return c.postJSON(ctx, "/api/v1/me/shares", map[string]any{
		"pool_id":     poolID,
		"account_key": acct.Key,
		"account":     acct,
	}, nil)
}

func (c *HTTPServerClient) AssignAccount(ctx context.Context, req AssignmentRequest) error {
	return c.postJSON(ctx, "/api/v1/me/assignments", req, nil)
}

func (c *HTTPServerClient) postJSON(ctx context.Context, path string, body any, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", c.BaseURL)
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
