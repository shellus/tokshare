package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

type fakeClock struct {
	mu  sync.Mutex
	cur time.Time
}

func newFakeClock(t time.Time) *fakeClock {
	return &fakeClock{cur: t.UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cur = c.cur.Add(d)
}

func newTestServer(t *testing.T, opts ...func(*Options, *ServerConfig)) (*Server, *fakeClock) {
	t.Helper()
	dir := t.TempDir()
	adminHash, err := bcrypt.GenerateFromPassword([]byte("admin-pass-123"), 4)
	if err != nil {
		t.Fatal(err)
	}
	cfg := ServerConfig{
		Listen:            "127.0.0.1:0",
		DataDir:           dir,
		DownloadDir:       filepath.Join(dir, "downloads"),
		TrustedProxies:    []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")},
		SelfRegister:      true,
		AdminPasswordHash: string(adminHash),
	}
	clk := newFakeClock(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	so := Options{
		Now: clk.Now,
	}
	for _, fn := range opts {
		fn(&so, &cfg)
	}
	if so.Config == nil {
		so.Config = NewMemoryConfigManager(cfg)
	}
	srv, err := New(so)
	if err != nil {
		t.Fatalf("New server failed: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv, clk
}

func doReq(t *testing.T, h http.Handler, method, path string, body any, headers map[string]string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var rBody io.Reader
	if body != nil {
		switch v := body.(type) {
		case []byte:
			rBody = bytes.NewReader(v)
		case string:
			rBody = strings.NewReader(v)
		default:
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			rBody = bytes.NewReader(b)
		}
	}
	req := httptest.NewRequest(method, "http://tokshare.local"+path, rBody)
	req.RemoteAddr = "198.51.100.10:12345"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		if k == "RemoteAddr" {
			req.RemoteAddr = v
			continue
		}
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func mustDecode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode json failed (status %d, body %q): %v", rec.Code, rec.Body.String(), err)
	}
	return v
}

func createUserHelper(t *testing.T, srv *Server, name string, ip string) (id, key string) {
	t.Helper()
	headers := map[string]string{}
	if ip != "" {
		headers["RemoteAddr"] = ip + ":10000"
	}
	rec := doReq(t, srv, http.MethodPost, "/api/v1/users", map[string]string{"name": name}, headers, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create user failed: %d %s", rec.Code, rec.Body.String())
	}
	res := mustDecode[struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}](t, rec)
	return res.ID, res.Key
}

func createPoolHelper(t *testing.T, srv *Server, ownerKey, name, nickname, ip string) (id, key string) {
	t.Helper()
	return createPoolWithProviderHelper(t, srv, ownerKey, name, nickname, "google", "", ip)
}

func createPoolWithProviderHelper(t *testing.T, srv *Server, ownerKey, name, nickname, provider, quotaTier, ip string) (id, key string) {
	t.Helper()
	headers := map[string]string{
		"Authorization": "Bearer " + ownerKey,
	}
	if ip != "" {
		headers["RemoteAddr"] = ip + ":10000"
	}
	body := map[string]string{
		"name":     name,
		"nickname": nickname,
		"provider": provider,
	}
	if quotaTier != "" {
		body["quota_tier"] = quotaTier
	}
	rec := doReq(t, srv, http.MethodPost, "/api/v1/pools", body, headers, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create pool failed: %d %s", rec.Code, rec.Body.String())
	}
	res := mustDecode[struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}](t, rec)
	return res.ID, res.Key
}

func loginSessionHelper(t *testing.T, srv *Server, key string) []*http.Cookie {
	t.Helper()
	rec := doReq(t, srv, http.MethodPost, "/api/v1/session", map[string]string{"key": key}, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login session failed: %d %s", rec.Code, rec.Body.String())
	}
	return rec.Result().Cookies()
}

func TestSecurityKeysHashAndPlainStorage(t *testing.T) {
	srv, _ := newTestServer(t)
	uid, ukey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	pid, pkey := createPoolHelper(t, srv, ukey, "PoolA", "Alice", "198.51.100.2")

	var uHash, uPlain string
	if err := srv.db.QueryRow(`SELECT key_hash, key_plain FROM users WHERE id = ?`, uid).Scan(&uHash, &uPlain); err != nil {
		t.Fatal(err)
	}
	if uHash == ukey || uHash != HashSecret(ukey) || uPlain != ukey {
		t.Fatalf("user key storage mismatch: hash=%q plain=%q", uHash, uPlain)
	}
	var pHash, pPlain, ownerID string
	if err := srv.db.QueryRow(`SELECT key_hash, key_plain, owner_user_id FROM pools WHERE id = ?`, pid).Scan(&pHash, &pPlain, &ownerID); err != nil {
		t.Fatal(err)
	}
	if pHash == pkey || pHash != HashSecret(pkey) || pPlain != pkey || ownerID != uid {
		t.Fatalf("pool storage mismatch: hash=%q plain=%q owner=%q", pHash, pPlain, ownerID)
	}

	// 验证大小写与连字符归一登录均正常。
	rec := doReq(t, srv, http.MethodPost, "/api/v1/session", map[string]string{"key": strings.ToLower(model.FormatKey(ukey))}, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("normalized key login failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSecurityRateLimitsAndTrustedProxies(t *testing.T) {
	srv, clk := newTestServer(t)

	// 1. 不可信直连来源伪造 X-Forwarded-For 必须被忽略（仍按 RemoteAddr 限流）。
	for i := 0; i < 10; i++ {
		rec := doReq(t, srv, http.MethodPost, "/api/v1/session",
			map[string]string{"key": "BADKEY123456"},
			map[string]string{
				"RemoteAddr":      "203.0.113.9:5000",
				"X-Forwarded-For": "198.51.100." + string(rune('1'+i)),
			}, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, rec.Code)
		}
	}
	// 第 11 次触发 10 次/分钟 限流。
	rec := doReq(t, srv, http.MethodPost, "/api/v1/session",
		map[string]string{"key": "BADKEY123456"},
		map[string]string{"RemoteAddr": "203.0.113.9:5000", "X-Forwarded-For": "198.51.100.99"}, nil)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got %d %s", rec.Code, rec.Body.String())
	}

	// 来自可信代理 (127.0.0.1) 的其他客户端 IP 不受上述限流影响。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/session",
		map[string]string{"key": "BADKEY123456"},
		map[string]string{"RemoteAddr": "127.0.0.1:5000", "X-Forwarded-For": "198.51.100.77"}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("trusted proxy distinct client should not be rate limited, got %d", rec.Code)
	}

	// 推进 61 秒后窗口恢复。
	clk.Advance(61 * time.Second)
	rec = doReq(t, srv, http.MethodPost, "/api/v1/session",
		map[string]string{"key": "BADKEY123456"},
		map[string]string{"RemoteAddr": "203.0.113.9:5000"}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected rate limit reset after 1m, got %d", rec.Code)
	}

	// 2. 注册/创建空间/池限流：按 IP 20 个/天。
	var lastKey string
	for i := 0; i < 19; i++ {
		rec = doReq(t, srv, http.MethodPost, "/api/v1/users", map[string]string{"name": "u"},
			map[string]string{"RemoteAddr": "198.51.100.55:1111"}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %d failed: %d %s", i+1, rec.Code, rec.Body.String())
		}
		lastKey = mustDecode[struct {
			Key string `json:"key"`
		}](t, rec).Key
	}
	// 第 20 次创建池仍在配额内。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools", map[string]string{"name": "p", "nickname": "owner", "provider": "google"},
		map[string]string{"RemoteAddr": "198.51.100.55:1111", "Authorization": "Bearer " + lastKey}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 20th create (pool) to succeed, got %d %s", rec.Code, rec.Body.String())
	}
	// 第 21 次触发按 IP 20/天限流。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools", map[string]string{"name": "p2", "nickname": "owner", "provider": "google"},
		map[string]string{"RemoteAddr": "198.51.100.55:1111", "Authorization": "Bearer " + lastKey}, nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 21st create from same IP to hit 429, got %d", rec.Code)
	}

	// 3. 创建全站 200 个/天限流（通过可信代理模拟不同 IP）。
	// 已经创建了 20 个，再创建 180 个后第 201 个触发 429。
	for i := 0; i < 180; i++ {
		rec = doReq(t, srv, http.MethodPost, "/api/v1/users", map[string]string{"name": "u"},
			map[string]string{
				"RemoteAddr":      "127.0.0.1:8000",
				"X-Forwarded-For": netip.AddrFrom4([4]byte{192, 0, byte(2 + i/200), byte(1 + i%200)}).String(),
			}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("site create %d failed: %d %s", i+21, rec.Code, rec.Body.String())
		}
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/users", map[string]string{"name": "overflow"},
		map[string]string{"RemoteAddr": "127.0.0.1:8000", "X-Forwarded-For": "192.0.2.250"}, nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 201st site create to hit 429, got %d", rec.Code)
	}
}

func TestSecurityOriginCheckAndTextLimits(t *testing.T) {
	srv, _ := newTestServer(t)
	_, ukey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	cookies := loginSessionHelper(t, srv, ukey)

	// Cookie 鉴权写操作缺少 Origin -> 403。
	rec := doReq(t, srv, http.MethodPatch, "/api/v1/me", map[string]string{"name": "New"}, nil, cookies)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing Origin on cookie write, got %d", rec.Code)
	}
	// 错误 Origin -> 403。
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me", map[string]string{"name": "New"},
		map[string]string{"Origin": "https://evil.invalid"}, cookies)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin write, got %d", rec.Code)
	}
	// 正确 Origin -> 200。
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me", map[string]string{"name": "Alice2"},
		map[string]string{"Origin": "http://tokshare.local"}, cookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for same-origin write, got %d %s", rec.Code, rec.Body.String())
	}

	// 文本长度 > 64 个 Unicode 字符被拒绝。
	tooLong := strings.Repeat("字", 65)
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me", map[string]string{"name": tooLong},
		map[string]string{"Origin": "http://tokshare.local"}, cookies)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >64 rune name, got %d", rec.Code)
	}
	ok64 := strings.Repeat("字", 64)
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me", map[string]string{"name": ok64},
		map[string]string{"Origin": "http://tokshare.local"}, cookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for 64 rune name, got %d", rec.Code)
	}
}

func TestSecurityKeyRotationAndPoolKeyMisuse(t *testing.T) {
	srv, clk := newTestServer(t)
	_, aliceKey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	_, bobKey := createUserHelper(t, srv, "Bob", "198.51.100.2")
	pid, pkey := createPoolHelper(t, srv, aliceKey, "PoolA", "Alice", "198.51.100.3")

	// 误用拼车 KEY 上报必须明确提示 pool_key_not_allowed (401)。
	rec := doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    clk.Now().UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1"},
	}, map[string]string{"Authorization": "Bearer " + pkey}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for pool key ingest, got %d", rec.Code)
	}
	errBody := mustDecode[protocol.Error](t, rec)
	if errBody.Code != "pool_key_not_allowed" {
		t.Fatalf("expected pool_key_not_allowed, got %q", errBody.Code)
	}

	// 误用拼车 KEY 登录会话返回 400 pool_key_not_allowed。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/session", map[string]string{"key": pkey}, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for pool key session login, got %d %s", rec.Code, rec.Body.String())
	}
	errBody = mustDecode[protocol.Error](t, rec)
	if errBody.Code != "pool_key_not_allowed" || !strings.Contains(errBody.Message, "拼车 KEY 用于加入") {
		t.Fatalf("unexpected pool key login error: %+v", errBody)
	}

	// Bob 加入池。
	aliceCookies := loginSessionHelper(t, srv, aliceKey)
	bobCookies := loginSessionHelper(t, srv, bobKey)
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/pools",
		map[string]string{"pool_key": pkey, "nickname": "Bob"},
		map[string]string{"Origin": "http://tokshare.local"}, bobCookies)
	if rec.Code != http.StatusCreated {
		t.Fatalf("join pool failed: %d %s", rec.Code, rec.Body.String())
	}

	// 轮换拼车 KEY（所有者 Alice 操作）：旧拼车 KEY 失效，但已加入成员 Bob 不受影响！
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools/"+pid+"/admin/rotate-key", nil,
		map[string]string{"Origin": "http://tokshare.local"}, aliceCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate pool key failed: %d %s", rec.Code, rec.Body.String())
	}
	newPoolKey := mustDecode[struct {
		Key string `json:"key"`
	}](t, rec).Key

	// 旧拼车 KEY 无法查询邀请或加入。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/invites/"+pkey, nil, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected old pool key invite 404, got %d", rec.Code)
	}
	// 新拼车 KEY 邀请可用。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/invites/"+newPoolKey, nil, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected new pool key invite 200, got %d %s", rec.Code, rec.Body.String())
	}
	// 已加入成员 Bob 不受拼车 KEY 轮换影响，且 GET /pools/{id} 返回新拼车 KEY。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid, nil, nil, bobCookies)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), newPoolKey) {
		t.Fatalf("joined member must keep access and see new pool key, got %d %s", rec.Code, rec.Body.String())
	}

	// 轮换个人 KEY：旧个人 KEY 与旧个人会话立即失效；当前 Cookie 刷新后仍可用，且保存新 KEY 原文。
	uCookiesOld := loginSessionHelper(t, srv, aliceKey)
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/rotate-key", nil,
		map[string]string{"Origin": "http://tokshare.local"}, aliceCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate personal key failed: %d %s", rec.Code, rec.Body.String())
	}
	newUserKey := mustDecode[struct {
		Key string `json:"key"`
	}](t, rec).Key
	refreshedCookies := rec.Result().Cookies()

	// 旧会话被吊销。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me", nil, nil, uCookiesOld)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected old user session invalidated, got %d", rec.Code)
	}
	// 旧个人 KEY 无法上报。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		Heartbeat: protocol.Heartbeat{HostID: "h1"},
	}, map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected old user key rejected on ingest, got %d", rec.Code)
	}
	// 新 Cookie 与新个人 KEY 可用，且 /me/key 返回新 KEY 原文。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/key", nil, nil, refreshedCookies)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), newUserKey) {
		t.Fatalf("refreshed cookie /me/key should return new key, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me", nil, map[string]string{"Authorization": "Bearer " + newUserKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("new user key should work, got %d", rec.Code)
	}
}

func TestSecurityCleanupAndDailyQuota(t *testing.T) {
	srv, clk := newTestServer(t, func(o *Options, _ *ServerConfig) {
		o.DailyEventQuota = 3
		o.HostBackfillQuota = 2
	})

	// 1. 清理任务测试：创建 2 个个人空间（1 个从未上报，1 个有上报）和 2 个池（1 个无成员旧池，1 个有成员池）。
	uEmptyID, _ := createUserHelper(t, srv, "Empty", "198.51.100.1")
	uActiveID, uActiveKey := createUserHelper(t, srv, "Active", "198.51.100.2")
	pActiveID, _ := createPoolHelper(t, srv, uActiveKey, "ActivePool", "Active", "198.51.100.4")
	// 构造 1 个无成员无共享的空池（例如所有者注销后遗留的旧池）。
	pEmptyID := "pol_empty_cleanup"
	if _, err := srv.db.Exec(`INSERT INTO pools (id, key_hash, key_plain, owner_user_id, name, created_at) VALUES (?, ?, '', NULL, 'EmptyPool', ?)`,
		pEmptyID, HashSecret("EMPT12345678"), clk.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}

	// Active 上报心跳。
	rec := doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    clk.Now().UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box"},
	}, map[string]string{"Authorization": "Bearer " + uActiveKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("ingest failed: %d", rec.Code)
	}

	// 推进 6 天：都不应被清理。
	clk.Advance(6 * 24 * time.Hour)
	res, err := srv.RunCleanup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.DeletedUsers != 0 || res.DeletedPools != 0 {
		t.Fatalf("expected nothing deleted before 7d, got %+v", res)
	}

	// 再推进 2 天（共 8 天）：未上报用户与空池应被删除，有数据的用户与有成员的池保留。
	clk.Advance(2 * 24 * time.Hour)
	res, err = srv.RunCleanup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.DeletedUsers != 1 || res.DeletedPools != 1 {
		t.Fatalf("expected 1 user + 1 pool deleted after 7d, got %+v", res)
	}
	var cnt int
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM users WHERE id = ?`, uEmptyID).Scan(&cnt)
	if cnt != 0 {
		t.Fatal("empty user should be deleted")
	}
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM users WHERE id = ?`, uActiveID).Scan(&cnt)
	if cnt != 1 {
		t.Fatal("active user must NOT be deleted")
	}
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM pools WHERE id = ?`, pEmptyID).Scan(&cnt)
	if cnt != 0 {
		t.Fatal("empty pool should be deleted")
	}
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM pools WHERE id = ?`, pActiveID).Scan(&cnt)
	if cnt != 1 {
		t.Fatal("active pool must NOT be deleted")
	}

	// 2. 每日配额 (3) + 新主机首次补录配额 (2) = 5 条；第 6 条返回 429，次日恢复。
	makeEv := func(id string) model.Event {
		return model.Event{
			EventID: id, TS: clk.Now().UnixMilli(), Client: model.ClientClaudeCode,
			ParserVersion: 1, Confidence: model.ConfidenceUnknown, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: 10, Output: 5},
		}
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    clk.Now().UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1"},
		Events:    []model.Event{makeEv("e1"), makeEv("e2"), makeEv("e3"), makeEv("e4"), makeEv("e5")},
	}, map[string]string{"Authorization": "Bearer " + uActiveKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("first 5 events (3 daily + 2 backfill) should pass, got %d %s", rec.Code, rec.Body.String())
	}

	// 第 6 条超出配额 -> HTTP 200 + Retryable=true + Retry-After，且不记入 rejected_events。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    clk.Now().UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1"},
		Events:    []model.Event{makeEv("e6")},
	}, map[string]string{"Authorization": "Bearer " + uActiveKey}, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 200 with Retry-After when daily+backfill exhausted, got %d %s", rec.Code, rec.Body.String())
	}
	qResp := mustDecode[protocol.IngestResponse](t, rec)
	if qResp.Accepted != 0 || len(qResp.Rejected) != 1 || !qResp.Rejected[0].Retryable || qResp.Rejected[0].Reason != "daily_quota_exceeded" {
		t.Fatalf("expected retryable quota reject, got %+v", qResp)
	}
	var rejRows int
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM rejected_events`).Scan(&rejRows)
	if rejRows != 0 {
		t.Fatalf("retryable quota rejects must NOT be persisted to rejected_events, got %d", rejRows)
	}

	// 纯心跳在配额耗尽时仍应成功。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    clk.Now().UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1"},
	}, map[string]string{"Authorization": "Bearer " + uActiveKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("heartbeat-only ingest should succeed even when event quota exhausted, got %d", rec.Code)
	}

	// 推进到次日 UTC，恢复每日配额。
	clk.Advance(24 * time.Hour)
	rec = doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    clk.Now().UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1"},
		Events:    []model.Event{makeEv("e6")},
	}, map[string]string{"Authorization": "Bearer " + uActiveKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("next day ingest should succeed, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestSecuritySiteAdminControlsAnd72ByteLogin(t *testing.T) {
	srv, _ := newTestServer(t)
	uid, ukey := createUserHelper(t, srv, "Alice", "198.51.100.1")

	// 超过 72 字节密码登录被拒。
	rec := doReq(t, srv, http.MethodPost, "/api/v1/site-admin/session",
		map[string]string{"password": strings.Repeat("a", 73)}, nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for >72 byte password, got %d", rec.Code)
	}

	// 正确管理员密码登录。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/site-admin/session",
		map[string]string{"password": "admin-pass-123"}, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("site admin login failed: %d %s", rec.Code, rec.Body.String())
	}
	adminCookies := rec.Result().Cookies()

	// 关闭自助创建开关。
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/site-admin/settings",
		map[string]bool{"self_register": false},
		map[string]string{"Origin": "http://tokshare.local"}, adminCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch settings failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/users", map[string]string{"name": "Bob"}, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 self_register_disabled, got %d", rec.Code)
	}

	// 停用 Alice 后，上报与会话立即被拒 (403 disabled)。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/site-admin/users/"+uid+"/disable", nil,
		map[string]string{"Origin": "http://tokshare.local"}, adminCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable user failed: %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me", nil, map[string]string{"Authorization": "Bearer " + ukey}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disabled user, got %d", rec.Code)
	}

	// 重新启用后恢复。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/site-admin/users/"+uid+"/enable", nil,
		map[string]string{"Origin": "http://tokshare.local"}, adminCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable user failed: %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me", nil, map[string]string{"Authorization": "Bearer " + ukey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after re-enable, got %d", rec.Code)
	}

	// 站点管理员价格 CRUD。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/site-admin/prices", map[string]any{
		"model_pattern":   "claude-sonnet-4-5",
		"effective_from":  1735689600000,
		"input_per_mtok":  3.0,
		"output_per_mtok": 15.0,
		"source_url":      "https://example.invalid/pricing",
	}, map[string]string{"Origin": "http://tokshare.local"}, adminCookies)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create price failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/prices", nil, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "claude-sonnet-4-5") {
		t.Fatalf("public prices missing created rule: %d %s", rec.Code, rec.Body.String())
	}
}

func TestConfigExampleYAMLLoadsCleanly(t *testing.T) {
	examplePath := filepath.Join("..", "..", "config.example.yaml")
	raw, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatalf("read config.example.yaml: %v", err)
	}
	tmp := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cm, err := LoadConfig(tmp)
	if err != nil {
		t.Fatalf("config.example.yaml failed to load: %v", err)
	}
	if !VerifyAdminPassword(cm.Current().AdminPasswordHash, "CHANGE_ME_ADMIN_PASSWORD") {
		t.Fatal("upgraded example password verification failed")
	}
}
