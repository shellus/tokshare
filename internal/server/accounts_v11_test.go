package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
	"tokshare/internal/server/poolread"
	"tokshare/internal/sqlitedb"
)

type sessionRespV11 struct {
	Type string `json:"type"`
	User *struct {
		ID          string  `json:"id"`
		Name        string  `json:"name"`
		Username    *string `json:"username"`
		HasPassword bool    `json:"has_password"`
		CreatedAt   int64   `json:"created_at"`
	} `json:"user"`
	SiteAdmin bool `json:"site_admin"`
}

func registerHelper(t *testing.T, srv *Server, username, password, name, ip string) (sessionRespV11, []*http.Cookie) {
	t.Helper()
	headers := map[string]string{}
	if ip != "" {
		headers["RemoteAddr"] = ip + ":10000"
	}
	rec := doReq(t, srv, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"username": username,
		"password": password,
		"name":     name,
	}, headers, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register %q failed: %d %s", username, rec.Code, rec.Body.String())
	}
	return mustDecode[sessionRespV11](t, rec), rec.Result().Cookies()
}

func TestV11RegisterLoginSessionAndValidation(t *testing.T) {
	srv, _ := newTestServer(t)

	// 1. 非法用户名与非法密码校验（含 UTF-8 超过 72 字节）。
	badRegs := []struct {
		name string
		body map[string]string
	}{
		{"short_user", map[string]string{"username": "ab", "password": "password123"}},
		{"long_user", map[string]string{"username": strings.Repeat("a", 33), "password": "password123"}},
		{"bad_chars", map[string]string{"username": "alice@test", "password": "password123"}},
		{"space_user", map[string]string{"username": "alice bob", "password": "password123"}},
		{"short_pw", map[string]string{"username": "valid_user", "password": "1234567"}},
		{"long_pw_ascii", map[string]string{"username": "valid_user", "password": strings.Repeat("p", 73)}},
		{"long_pw_utf8", map[string]string{"username": "valid_user", "password": strings.Repeat("密", 25)}}, // 75 bytes
	}
	for _, tc := range badRegs {
		rec := doReq(t, srv, http.MethodPost, "/api/v1/auth/register", tc.body, nil, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400, got %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 2. 正常注册：返回 201、下发 Cookie、响应结构与 GET /api/v1/session 一致，bcrypt cost 12，生成个人 KEY 原文。
	regResp, cookies := registerHelper(t, srv, "Alice_01.test-ok", "pass-word-1234", "Alice", "198.51.100.1")
	if regResp.Type != "user" || regResp.User == nil || regResp.User.Username == nil || *regResp.User.Username != "Alice_01.test-ok" || !regResp.User.HasPassword || regResp.User.Name != "Alice" {
		t.Fatalf("unexpected register response: %+v", regResp)
	}

	// 校验数据库中密码以 bcrypt cost 12 存储且不是明文。
	var pwHash string
	if err := srv.db.QueryRow(`SELECT password_hash FROM users WHERE id = ?`, regResp.User.ID).Scan(&pwHash); err != nil {
		t.Fatal(err)
	}
	if cost, err := bcrypt.Cost([]byte(pwHash)); err != nil || cost != 12 {
		t.Fatalf("expected bcrypt cost 12, got cost=%d err=%v", cost, err)
	}

	// GET /api/v1/session 返回相同结构。
	rec := doReq(t, srv, http.MethodGet, "/api/v1/session", nil, nil, cookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("get session failed: %d", rec.Code)
	}
	sessResp := mustDecode[sessionRespV11](t, rec)
	if sessResp.Type != "user" || sessResp.User == nil || sessResp.User.ID != regResp.User.ID || sessResp.User.Username == nil || *sessResp.User.Username != "Alice_01.test-ok" || !sessResp.User.HasPassword {
		t.Fatalf("GET /session mismatch: %+v", sessResp)
	}

	// GET /api/v1/me/key 可见个人 KEY 原文。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/key", nil, nil, cookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /me/key failed: %d %s", rec.Code, rec.Body.String())
	}
	keyResp := mustDecode[struct {
		Key          string `json:"key"`
		KeyFormatted string `json:"key_formatted"`
	}](t, rec)
	if len(keyResp.Key) != 12 || keyResp.KeyFormatted != model.FormatKey(keyResp.Key) {
		t.Fatalf("unexpected /me/key: %+v", keyResp)
	}

	// 3. 用户名不区分大小写唯一 -> 409 conflict。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"username": "alice_01.TEST-OK",
		"password": "another-password",
	}, nil, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict for duplicate username, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. 用户名密码登录（不区分大小写），响应结构同 GET /api/v1/session。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/session", map[string]string{
		"username": "alice_01.test-ok",
		"password": "pass-word-1234",
	}, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("username login failed: %d %s", rec.Code, rec.Body.String())
	}
	loginResp := mustDecode[sessionRespV11](t, rec)
	if loginResp.Type != "user" || loginResp.User == nil || loginResp.User.ID != regResp.User.ID || !loginResp.User.HasPassword {
		t.Fatalf("unexpected login response: %+v", loginResp)
	}

	// 5. 错误密码 / 不存在用户 / 超过 72 字节密码 -> 401。
	for _, body := range []map[string]string{
		{"username": "Alice_01.test-ok", "password": "wrong-password"},
		{"username": "nobody_user", "password": "pass-word-1234"},
		{"username": "Alice_01.test-ok", "password": strings.Repeat("x", 73)},
	} {
		rec = doReq(t, srv, http.MethodPost, "/api/v1/session", body, map[string]string{"RemoteAddr": "198.51.100.88:5000"}, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for bad login %v, got %d", body, rec.Code)
		}
	}

	// 6. 空请求或同时提供 key 与 username -> 400。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/session", map[string]string{}, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty session req, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/session", map[string]string{
		"username": "Alice_01.test-ok", "password": "pass-word-1234", "key": keyResp.Key,
	}, nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for ambiguous session req, got %d", rec.Code)
	}

	// 7. self_register=false 时拒绝注册。
	if err := srv.cfgMgr.UpdateSelfRegister(false); err != nil {
		t.Fatal(err)
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"username": "new_user",
		"password": "password123",
	}, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 self_register_disabled, got %d", rec.Code)
	}
}

func TestV11CredentialsUpdateAndSessionRevocation(t *testing.T) {
	srv, _ := newTestServer(t)
	origin := map[string]string{"Origin": "http://tokshare.local"}

	// 1. CLI 匿名创建用户（无用户名无密码），用 KEY 登录后无需 current_password 设置用户名与密码。
	_, cliKey := createUserHelper(t, srv, "CLIUser", "198.51.100.1")
	cliCookies1 := loginSessionHelper(t, srv, cliKey)
	cliCookies2 := loginSessionHelper(t, srv, cliKey)

	rec := doReq(t, srv, http.MethodGet, "/api/v1/session", nil, nil, cliCookies1)
	s0 := mustDecode[sessionRespV11](t, rec)
	if s0.User == nil || s0.User.Username != nil || s0.User.HasPassword {
		t.Fatalf("CLI user should start with username=null has_password=false, got %+v", s0.User)
	}

	// 空 body 拒绝。
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/credentials", map[string]any{}, origin, cliCookies1)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty credentials patch, got %d", rec.Code)
	}

	// 首次设置用户名和密码（无需 current_password）。
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/credentials", map[string]any{
		"username": "cli_alice",
		"password": "first-password-1",
	}, origin, cliCookies1)
	if rec.Code != http.StatusOK {
		t.Fatalf("initial set credentials failed: %d %s", rec.Code, rec.Body.String())
	}
	// 设置密码后，当前 Cookie 会话保持有效，另一会话被吊销。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me", nil, nil, cliCookies1)
	if rec.Code != http.StatusOK {
		t.Fatalf("current session should stay valid after setting password, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me", nil, nil, cliCookies2)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("other session should be revoked after setting password, got %d", rec.Code)
	}

	// 2. 已有密码后，改用户名或改密码都必须提供正确的 current_password。
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/credentials", map[string]any{
		"username": "cli_alice_2",
	}, origin, cliCookies1)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when missing current_password for username change, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/credentials", map[string]any{
		"password": "second-password-2",
	}, origin, cliCookies1)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when missing current_password for password change, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/credentials", map[string]any{
		"username":         "cli_alice_2",
		"current_password": "wrong-password",
	}, origin, cliCookies1)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong current_password, got %d", rec.Code)
	}

	// 3. 正确 current_password 修改大小写或新用户名 + 新密码。
	registerHelper(t, srv, "taken_name", "other-pass-1234", "Other", "198.51.100.2")
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/credentials", map[string]any{
		"username":         "TAKEN_NAME",
		"current_password": "first-password-1",
	}, origin, cliCookies1)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 for taken username, got %d %s", rec.Code, rec.Body.String())
	}

	// 修改自身大小写允许。
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/credentials", map[string]any{
		"username":         "CLI_Alice",
		"current_password": "first-password-1",
	}, origin, cliCookies1)
	if rec.Code != http.StatusOK {
		t.Fatalf("self-casing rename failed: %d %s", rec.Code, rec.Body.String())
	}

	// 修改密码并验证旧密码失效、新密码可用。
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/credentials", map[string]any{
		"password":         "second-password-2",
		"current_password": "first-password-1",
	}, origin, cliCookies1)
	if rec.Code != http.StatusOK {
		t.Fatalf("password change failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/session", map[string]string{
		"username": "cli_alice", "password": "first-password-1",
	}, nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("old password must fail, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/session", map[string]string{
		"username": "cli_alice", "password": "second-password-2",
	}, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("new password login failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestV11PersonalKeyReadBackfillAndRotate(t *testing.T) {
	srv, clk := newTestServer(t)

	// 场景 A：旧用户没有 key_plain -> GET /me/key 返回 404 key_unavailable -> 用个人 KEY 登录回填 -> 200。
	uidA, keyA := createUserHelper(t, srv, "LegacyA", "198.51.100.1")
	if _, err := srv.db.Exec(`UPDATE users SET key_plain = '' WHERE id = ?`, uidA); err != nil {
		t.Fatal(err)
	}
	tokA, err := srv.createSession(t.Context(), "user", uidA, sessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	cookiesA := []*http.Cookie{{Name: cookieSession, Value: tokA}}

	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/key", nil, nil, cookiesA)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 key_unavailable before backfill, got %d %s", rec.Code, rec.Body.String())
	}
	if pe := mustDecode[protocol.Error](t, rec); pe.Code != "key_unavailable" {
		t.Fatalf("expected code key_unavailable, got %+v", pe)
	}

	// 用小写带连字符个人 KEY 登录 -> 自动回填规范化后的 key_plain。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/session", map[string]string{
		"key": strings.ToLower(model.FormatKey(keyA)),
	}, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("key login failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/key", nil, nil, cookiesA)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after login backfill, got %d %s", rec.Code, rec.Body.String())
	}
	gotA := mustDecode[struct {
		Key          string `json:"key"`
		KeyFormatted string `json:"key_formatted"`
	}](t, rec)
	if gotA.Key != keyA || gotA.KeyFormatted != model.FormatKey(keyA) {
		t.Fatalf("backfilled key mismatch: got %+v want %s", gotA, keyA)
	}

	// 场景 B：旧用户没有 key_plain -> 客户端 Bearer ingest 上报回填 -> GET /me/key 返回 200。
	uidB, keyB := createUserHelper(t, srv, "LegacyB", "198.51.100.2")
	if _, err := srv.db.Exec(`UPDATE users SET key_plain = '' WHERE id = ?`, uidB); err != nil {
		t.Fatal(err)
	}
	tokB, err := srv.createSession(t.Context(), "user", uidB, sessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	cookiesB := []*http.Cookie{{Name: cookieSession, Value: tokB}}

	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/key", nil, nil, cookiesB)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 before ingest backfill, got %d", rec.Code)
	}
	ingestHelper(t, srv, strings.ToLower(model.FormatKey(keyB)), protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    clk.Now().UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h-legacy", Hostname: "legacy-box"},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/key", nil, nil, cookiesB)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after ingest backfill, got %d %s", rec.Code, rec.Body.String())
	}
	gotB := mustDecode[struct {
		Key string `json:"key"`
	}](t, rec)
	if gotB.Key != keyB {
		t.Fatalf("ingest backfilled key mismatch: got %q want %q", gotB.Key, keyB)
	}
}

func TestV11PoolMemberAndOwnerAuthAndLegacyPool(t *testing.T) {
	srv, _ := newTestServer(t)
	origin := map[string]string{"Origin": "http://tokshare.local"}

	ownerSess, ownerCookies := registerHelper(t, srv, "pool_owner", "owner-pass-1234", "Owner", "198.51.100.1")
	bobSess, bobCookies := registerHelper(t, srv, "pool_bob", "bob-pass-1234", "Bob", "198.51.100.2")
	_, charlieCookies := registerHelper(t, srv, "pool_charlie", "charlie-pass-12", "Charlie", "198.51.100.3")

	// 1. 未登录不能建池 -> 401。
	rec := doReq(t, srv, http.MethodPost, "/api/v1/pools", map[string]string{
		"name": "NoAuthPool", "nickname": "Anon",
	}, origin, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create pool must return 401, got %d", rec.Code)
	}

	// 2. 登录后建池，缺少 nickname -> 400；正常建池 -> 201（无 admin_code，含 key/key_formatted/invite_path/owner_user_id/is_owner）。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools", map[string]string{
		"name": "TeamPool",
	}, origin, ownerCookies)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("create pool without nickname must return 400, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools", map[string]string{
		"name": "TeamPool", "nickname": "OwnerNick",
	}, origin, ownerCookies)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create pool failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "admin_code") {
		t.Fatalf("create pool response must not include admin_code: %s", rec.Body.String())
	}
	created := mustDecode[struct {
		ID           string `json:"id"`
		Key          string `json:"key"`
		KeyFormatted string `json:"key_formatted"`
		InvitePath   string `json:"invite_path"`
		OwnerUserID  string `json:"owner_user_id"`
		IsOwner      bool   `json:"is_owner"`
	}](t, rec)
	if created.OwnerUserID != ownerSess.User.ID || !created.IsOwner || created.InvitePath != "/join/"+created.KeyFormatted {
		t.Fatalf("unexpected create pool resp: %+v", created)
	}

	// Bob 加入池。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/pools", map[string]string{
		"pool_key": created.Key, "nickname": "BobNick",
	}, origin, bobCookies)
	if rec.Code != http.StatusCreated {
		t.Fatalf("bob join failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. GET /pools/{id}：所有者看到 is_owner=true，活跃成员 Bob 看到 is_owner=false 且均能看到 key/key_formatted/invite_path/owner_user_id。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+created.ID, nil, nil, ownerCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner pool info failed: %d", rec.Code)
	}
	ownerInfo := mustDecode[poolread.PoolInfo](t, rec)
	if !ownerInfo.IsOwner || ownerInfo.OwnerUserID == nil || *ownerInfo.OwnerUserID != ownerSess.User.ID || ownerInfo.Key != created.Key || ownerInfo.InvitePath != "/join/"+created.KeyFormatted {
		t.Fatalf("unexpected owner PoolInfo: %+v", ownerInfo)
	}

	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+created.ID, nil, nil, bobCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("bob pool info failed: %d", rec.Code)
	}
	bobInfo := mustDecode[poolread.PoolInfo](t, rec)
	if bobInfo.IsOwner || bobInfo.OwnerUserID == nil || *bobInfo.OwnerUserID != ownerSess.User.ID || bobInfo.Key != created.Key || bobInfo.InvitePath != "/join/"+created.KeyFormatted {
		t.Fatalf("unexpected member PoolInfo: %+v", bobInfo)
	}

	// 4. 非成员 Charlie 访问所有池读取接口与 SSE -> 403；未登录访问 -> 401。
	readPaths := []string{
		"/api/v1/pools/" + created.ID,
		"/api/v1/pools/" + created.ID + "/overview",
		"/api/v1/pools/" + created.ID + "/events",
		"/api/v1/pools/" + created.ID + "/members",
		"/api/v1/pools/" + created.ID + "/hosts",
		"/api/v1/pools/" + created.ID + "/accounts",
		"/api/v1/pools/" + created.ID + "/shares",
		"/api/v1/pools/" + created.ID + "/quota-groups",
		"/api/v1/pools/" + created.ID + "/cycles",
		"/api/v1/stream?pool_id=" + created.ID,
	}
	for _, p := range readPaths {
		if r := doReq(t, srv, http.MethodGet, p, nil, nil, nil); r.Code != http.StatusUnauthorized {
			t.Fatalf("unauth GET %s: expected 401, got %d", p, r.Code)
		}
		if r := doReq(t, srv, http.MethodGet, p, nil, nil, charlieCookies); r.Code != http.StatusForbidden {
			t.Fatalf("non-member GET %s: expected 403, got %d", p, r.Code)
		}
	}

	// 5. 非所有者（活跃成员 Bob 和非成员 Charlie）调用任意 /admin/* 接口均返回 403。
	adminOps := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPatch, "/api/v1/pools/" + created.ID + "/admin", map[string]string{"name": "Hack"}},
		{http.MethodPost, "/api/v1/pools/" + created.ID + "/admin/rotate-key", nil},
		{http.MethodDelete, "/api/v1/pools/" + created.ID + "/admin/members/" + bobSess.User.ID, nil},
		{http.MethodPost, "/api/v1/pools/" + created.ID + "/admin/quota-groups/merge", map[string]any{"name": "g", "account_keys": []string{"a", "b"}}},
		{http.MethodPost, "/api/v1/pools/" + created.ID + "/admin/quota-groups/qg_1/split", map[string]any{"account_key": "a"}},
		{http.MethodDelete, "/api/v1/pools/" + created.ID + "/admin", map[string]bool{"confirm": true}},
	}
	for _, op := range adminOps {
		if r := doReq(t, srv, op.method, op.path, op.body, origin, bobCookies); r.Code != http.StatusForbidden {
			t.Fatalf("non-owner member %s %s: expected 403, got %d %s", op.method, op.path, r.Code, r.Body.String())
		}
		if r := doReq(t, srv, op.method, op.path, op.body, origin, charlieCookies); r.Code != http.StatusForbidden {
			t.Fatalf("non-member %s %s: expected 403, got %d", op.method, op.path, r.Code)
		}
		if r := doReq(t, srv, op.method, op.path, op.body, origin, nil); r.Code != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s: expected 401, got %d", op.method, op.path, r.Code)
		}
	}

	// 6. 所有者不能退出池 (DELETE /me/pools/{id} -> 409) 也不能移出自己 (DELETE /admin/members/{owner_id} -> 409)。
	rec = doReq(t, srv, http.MethodDelete, "/api/v1/me/pools/"+created.ID, nil, origin, ownerCookies)
	if rec.Code != http.StatusConflict {
		t.Fatalf("owner leave pool must return 409, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodDelete, "/api/v1/pools/"+created.ID+"/admin/members/"+ownerSess.User.ID, nil, origin, ownerCookies)
	if rec.Code != http.StatusConflict {
		t.Fatalf("owner remove self must return 409, got %d %s", rec.Code, rec.Body.String())
	}

	// 7. Bob 退出后成为已退出成员：访问全部池接口与 SSE 均返回 403。
	rec = doReq(t, srv, http.MethodDelete, "/api/v1/me/pools/"+created.ID, nil, origin, bobCookies)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("bob leave pool failed: %d %s", rec.Code, rec.Body.String())
	}
	for _, p := range readPaths {
		if r := doReq(t, srv, http.MethodGet, p, nil, nil, bobCookies); r.Code != http.StatusForbidden {
			t.Fatalf("ex-member GET %s: expected 403, got %d", p, r.Code)
		}
	}

	// 8. 无所有者旧池（owner_user_id IS NULL）：成员可读、不能走 /admin/*、站点管理员可停用。
	legacyPoolID := "pol_legacy_no_owner"
	legacyPoolKey := "2EGA23456789"
	if _, err := srv.db.Exec(`INSERT INTO pools (id, key_hash, key_plain, owner_user_id, name, created_at) VALUES (?, ?, '', NULL, 'LegacyPool', ?)`,
		legacyPoolID, HashSecret(legacyPoolKey), time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/pools", map[string]string{
		"pool_key": legacyPoolKey, "nickname": "BobLegacy",
	}, origin, bobCookies)
	if rec.Code != http.StatusCreated {
		t.Fatalf("join legacy pool failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+legacyPoolID, nil, nil, bobCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("read legacy pool failed: %d", rec.Code)
	}
	legInfo := mustDecode[poolread.PoolInfo](t, rec)
	if legInfo.OwnerUserID != nil || legInfo.IsOwner || legInfo.Key != "" {
		t.Fatalf("unexpected legacy pool info: %+v", legInfo)
	}
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/pools/"+legacyPoolID+"/admin", map[string]string{"name": "X"}, origin, bobCookies)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member must not manage ownerless pool, got %d", rec.Code)
	}
	siteLogin := doReq(t, srv, http.MethodPost, "/api/v1/site-admin/session", map[string]string{"password": "admin-pass-123"}, nil, nil)
	siteCookies := siteLogin.Result().Cookies()
	rec = doReq(t, srv, http.MethodPost, "/api/v1/site-admin/pools/"+legacyPoolID+"/disable", nil, origin, siteCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("site admin disable legacy pool failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+legacyPoolID, nil, nil, bobCookies)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("disabled legacy pool should return 403, got %d", rec.Code)
	}
}

func TestV11InviteLookupAndRateLimit(t *testing.T) {
	srv, _ := newTestServer(t)
	origin := map[string]string{"Origin": "http://tokshare.local"}

	_, ownerCookies := registerHelper(t, srv, "inv_owner", "owner-pass-1234", "Owner", "198.51.100.1")
	_, bobCookies := registerHelper(t, srv, "inv_bob", "bob-pass-1234", "Bob", "198.51.100.2")

	rec := doReq(t, srv, http.MethodPost, "/api/v1/pools", map[string]string{
		"name": "InvitePool", "nickname": "Owner",
	}, origin, ownerCookies)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create pool failed: %d", rec.Code)
	}
	created := mustDecode[struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}](t, rec)

	// 1. 无需登录即可查询邀请（支持小写与连字符），仅返回 pool_name 与 member_count。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/invites/"+strings.ToLower(model.FormatKey(created.Key)), nil, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("invite lookup failed: %d %s", rec.Code, rec.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) != 2 || raw["pool_name"] != "InvitePool" || raw["member_count"] != float64(1) {
		t.Fatalf("unexpected invite payload (must only have pool_name & member_count): %v", raw)
	}

	// Bob 加入后 member_count 变为 2。
	doReq(t, srv, http.MethodPost, "/api/v1/me/pools", map[string]string{
		"pool_key": created.Key, "nickname": "Bob",
	}, origin, bobCookies)
	rec = doReq(t, srv, http.MethodGet, "/api/v1/invites/"+created.Key, nil, nil, nil)
	inv := mustDecode[struct {
		PoolName    string `json:"pool_name"`
		MemberCount int    `json:"member_count"`
	}](t, rec)
	if inv.PoolName != "InvitePool" || inv.MemberCount != 2 {
		t.Fatalf("expected member_count=2, got %+v", inv)
	}

	// 2. 无效邀请码返回 404 并计入鉴权失败限流（10 次/分钟，第 11 次返回 429）。
	for i := 0; i < 10; i++ {
		rec = doReq(t, srv, http.MethodGet, "/api/v1/invites/BADK-1234-5678", nil,
			map[string]string{"RemoteAddr": "203.0.113.55:4444"}, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("attempt %d: expected 404, got %d", i+1, rec.Code)
		}
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/invites/BADK-1234-5678", nil,
		map[string]string{"RemoteAddr": "203.0.113.55:4444"}, nil)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 on 11th invalid invite, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. 站点管理员停用池后，邀请接口返回 403 disabled。
	siteLogin := doReq(t, srv, http.MethodPost, "/api/v1/site-admin/session", map[string]string{"password": "admin-pass-123"}, nil, nil)
	siteCookies := siteLogin.Result().Cookies()
	doReq(t, srv, http.MethodPost, "/api/v1/site-admin/pools/"+created.ID+"/disable", nil, origin, siteCookies)
	rec = doReq(t, srv, http.MethodGet, "/api/v1/invites/"+created.Key, nil, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disabled pool invite, got %d", rec.Code)
	}
}

func TestV11MigrationFromLegacyV2Database(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tokshare.db")

	// 1. 构造真实的旧版 v2 数据库（仅运行 migrations[:2]），写入既有用户、主机、账号、事件、旧池与旧会话。
	rawDB, err := sqlitedb.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlitedb.Migrate(rawDB, migrations[:2], ""); err != nil {
		rawDB.Close()
		t.Fatalf("seed v2 migrate failed: %v", err)
	}

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	oldUserID := "usr_existing_001"
	oldUserKey := "ABCD2345EFGH"
	oldPoolID := "pol_legacy_001"
	oldPoolKey := "WXYZ6789MNPR"
	oldUserSessionTok := "legacy-user-session-token-001"
	oldPoolSessionTok := "legacy-pool-session-token-001"
	oldPoolAdminTok := "legacy-pool-admin-token-001"

	if _, err := rawDB.Exec(`INSERT INTO users (id, key_hash, name, created_at) VALUES (?, ?, 'ProdUser', ?)`,
		oldUserID, HashSecret(oldUserKey), now-86400_000); err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec(`INSERT INTO pools (id, key_hash, admin_hash, name, created_at) VALUES (?, ?, ?, 'OldPool', ?)`,
		oldPoolID, HashSecret(oldPoolKey), HashSecret("ADMIN12345678901"), now-86400_000); err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec(`INSERT INTO hosts (user_id, host_id, hostname, os, arch, agent_version, channel, first_seen, last_heartbeat, last_event_at)
		VALUES (?, 'host-prod-1', 'prod-laptop', 'linux', 'amd64', '1.0.0', 'stable', ?, ?, ?)`,
		oldUserID, now-3600_000, now, now); err != nil {
		t.Fatal(err)
	}
	accRes, err := rawDB.Exec(`INSERT INTO accounts (user_id, account_key, provider, kind, label, plan_tier, first_seen, last_seen)
		VALUES (?, 'login|anthropic|prod@example.invalid|org-1', 'anthropic', 'login', 'prod@example.invalid', 'pro', ?, ?)`,
		oldUserID, now-3600_000, now)
	if err != nil {
		t.Fatal(err)
	}
	accID, _ := accRes.LastInsertId()
	if _, err := rawDB.Exec(`INSERT INTO events (
			user_id, host_id, event_id, ts, clock_offset, effective_ts, received_at,
			client, client_version, parser_version, deleted, account_id, account_confidence,
			model, model_inferred, session, input_tokens, output_tokens
		) VALUES (?, 'host-prod-1', 'ev-prod-1', ?, 0, ?, ?, 'claude-code', '1.0.0', 1, 0, ?, 'exact', 'claude-sonnet-4-5', 0, 's1', 500, 200)`,
		oldUserID, now-1000, now-1000, now, accID); err != nil {
		t.Fatal(err)
	}
	exp := now + 7*86400_000
	for _, s := range []struct{ tok, kind, sub string }{
		{oldUserSessionTok, "user", oldUserID},
		{oldPoolSessionTok, "pool", oldPoolID},
		{oldPoolAdminTok, "pool_admin", oldPoolID},
	} {
		if _, err := rawDB.Exec(`INSERT INTO sessions (token_hash, kind, subject_id, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
			HashSecret(s.tok), s.kind, s.sub, now-1000, exp); err != nil {
			t.Fatal(err)
		}
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	// 2. 用新版 Server 打开该旧库 -> 自动备份并无损升级至 v3。
	clk := newFakeClock(time.UnixMilli(now))
	adminHash, _ := bcrypt.GenerateFromPassword([]byte("admin-pass-123"), 4)
	srv, err := New(Options{
		Config: NewMemoryConfigManager(ServerConfig{
			Listen:            "127.0.0.1:0",
			DataDir:           dir,
			DownloadDir:       filepath.Join(dir, "downloads"),
			SelfRegister:      true,
			AdminPasswordHash: string(adminHash),
		}),
		DBPath: dbPath,
		Now:    clk.Now,
	})
	if err != nil {
		t.Fatalf("open legacy v2 DB with v3 server failed: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	// 校验 user_version == len(migrations) 且迁移前备份存在。
	var ver int
	if err := srv.db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != len(migrations) {
		t.Fatalf("expected user_version=%d, got %d err=%v", len(migrations), ver, err)
	}
	if _, err := os.Stat(dbPath + ".bak"); err != nil {
		t.Fatalf("expected pre-migration backup %s.bak: %v", dbPath, err)
	}

	// 校验旧 pool / pool_admin 会话已清理，user 会话仍保留。
	var oldPoolSessCnt int
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE kind IN ('pool', 'pool_admin')`).Scan(&oldPoolSessCnt)
	if oldPoolSessCnt != 0 {
		t.Fatalf("expected legacy pool/pool_admin sessions purged, got %d", oldPoolSessCnt)
	}

	// 校验旧 user 会话仍可访问已有事件与主机（数据零损失）。
	userCookies := []*http.Cookie{{Name: cookieSession, Value: oldUserSessionTok}}
	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/overview", nil, nil, userCookies)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total_tokens":700`) {
		t.Fatalf("legacy user events lost after migration: %d %s", rec.Code, rec.Body.String())
	}

	// 校验旧用户初始 username=null, has_password=false, GET /me/key -> 404 key_unavailable。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/session", nil, nil, userCookies)
	sResp := mustDecode[sessionRespV11](t, rec)
	if sResp.Type != "user" || sResp.User == nil || sResp.User.Username != nil || sResp.User.HasPassword {
		t.Fatalf("unexpected migrated user session: %+v", sResp)
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/key", nil, nil, userCookies)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 key_unavailable for migrated user, got %d", rec.Code)
	}

	// 客户端用旧个人 KEY 上报 -> 自动回填 key_plain，GET /me/key 恢复 200！
	ingestHelper(t, srv, oldUserKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now + 5000,
		Heartbeat: protocol.Heartbeat{HostID: "host-prod-1", Hostname: "prod-laptop"},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/key", nil, nil, userCookies)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), oldUserKey) {
		t.Fatalf("expected /me/key backfilled after ingest: %d %s", rec.Code, rec.Body.String())
	}

	// 迁移后的旧用户可通过 /me/credentials 设置用户名和密码，然后用用户名密码登录。
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/credentials", map[string]any{
		"username": "prod_user",
		"password": "prod-new-pass-123",
	}, map[string]string{"Origin": "http://tokshare.local"}, userCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("migrated user set credentials failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/session", map[string]string{
		"username": "prod_user",
		"password": "prod-new-pass-123",
	}, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("migrated user password login failed: %d %s", rec.Code, rec.Body.String())
	}

	// 校验旧池 owner_user_id 为 NULL 且 admin_hash 列已删除。
	var ownerID sql.NullString
	if err := srv.db.QueryRow(`SELECT owner_user_id FROM pools WHERE id = ?`, oldPoolID).Scan(&ownerID); err != nil || ownerID.Valid {
		t.Fatalf("expected legacy pool owner_user_id=NULL, got valid=%v err=%v", ownerID.Valid, err)
	}
	if _, err := srv.db.Exec(`SELECT admin_hash FROM pools LIMIT 1`); err == nil {
		t.Fatal("expected admin_hash column dropped from pools")
	}
}

func TestV11RegisterAndCreateCombinedRateLimit(t *testing.T) {
	srv, _ := newTestServer(t)
	ipHdr := map[string]string{"RemoteAddr": "198.51.100.200:9000"}

	// 注册 1 个用户（1/20）
	_, regCookies := registerHelper(t, srv, "rl_user_1", "password123", "U1", "198.51.100.200")
	// 匿名创建 18 个用户（19/20）
	for i := 0; i < 18; i++ {
		rec := doReq(t, srv, http.MethodPost, "/api/v1/users", map[string]string{"name": "anon"}, ipHdr, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("anon user %d failed: %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
	// 创建 1 个池（20/20）
	rec := doReq(t, srv, http.MethodPost, "/api/v1/pools", map[string]string{
		"name": "RLPool", "nickname": "U1",
	}, map[string]string{
		"RemoteAddr": "198.51.100.200:9000",
		"Origin":     "http://tokshare.local",
	}, regCookies)
	if rec.Code != http.StatusCreated {
		t.Fatalf("20th creation (pool) should succeed, got %d %s", rec.Code, rec.Body.String())
	}

	// 第 21 次注册触发 429 rate_limited。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"username": "rl_user_21",
		"password": "password123",
	}, ipHdr, nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("21st creation (register) should return 429, got %d %s", rec.Code, rec.Body.String())
	}
}
