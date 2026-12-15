package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"tokshare/internal/model"
	"tokshare/internal/pricing"
	"tokshare/internal/server/poolread"
)

// PersonalEvent 是个人空间事件明细响应条目。
type PersonalEvent struct {
	EventID       string       `json:"event_id"`
	TS            int64        `json:"ts"`
	EffectiveTS   int64        `json:"effective_ts"`
	ClockOffset   int64        `json:"clock_offset"`
	HostID        string       `json:"host_id"`
	Hostname      string       `json:"hostname"`
	Client        model.Client `json:"client"`
	ClientVersion string       `json:"client_version,omitempty"`
	ParserVersion int          `json:"parser_version"`
	AccountID     *int64       `json:"account_id"`
	AccountKey    string       `json:"account_key"`
	AccountLabel  string       `json:"account_label"`
	Provider      string       `json:"provider"`
	Kind          string       `json:"kind"`
	Confidence    string       `json:"account_confidence"`
	Model         string       `json:"model"`
	ModelInferred bool         `json:"model_inferred"`
	Session       string       `json:"session,omitempty"`
	model.Tokens
	TotalTokens int64    `json:"total_tokens"`
	CostUSD     *float64 `json:"cost_usd"`
	Priced      bool     `json:"priced"`
}

// PersonalObservation 是个人空间配额观测响应条目。
type PersonalObservation struct {
	ID                  int64        `json:"id"`
	AccountID           int64        `json:"account_id"`
	AccountKey          string       `json:"account_key"`
	HostID              string       `json:"host_id"`
	Client              model.Client `json:"client"`
	QuotaPool           string       `json:"quota_pool"`
	UsedFraction        float64      `json:"used_fraction"`
	ResetAt             int64        `json:"reset_at"`
	WindowMinutes       int          `json:"window_minutes"`
	ObservedAt          int64        `json:"observed_at"`
	ClockOffset         int64        `json:"clock_offset,omitempty"`
	EffectiveObservedAt int64        `json:"effective_observed_at"`
	Disabled            bool         `json:"disabled"`
	PlanTier            string       `json:"plan_tier"`
}

func (s *Server) generateUniqueKey(ctx context.Context) (string, string, error) {
	for i := 0; i < 8; i++ {
		k, err := GenerateKey()
		if err != nil {
			return "", "", err
		}
		h := HashSecret(k)
		var exists int
		err1 := s.db.QueryRowContext(ctx, `SELECT 1 FROM users WHERE key_hash = ?`, h).Scan(&exists)
		err2 := s.db.QueryRowContext(ctx, `SELECT 1 FROM pools WHERE key_hash = ?`, h).Scan(&exists)
		if errors.Is(err1, sql.ErrNoRows) && errors.Is(err2, sql.ErrNoRows) {
			return k, h, nil
		}
	}
	return "", "", errors.New("生成唯一 KEY 失败")
}

func userProfilePayload(id, name string, username sql.NullString, hasPassword bool, createdAt int64) map[string]any {
	var uname any
	if username.Valid {
		uname = username.String
	}
	return map[string]any{
		"id":           id,
		"name":         name,
		"username":     uname,
		"has_password": hasPassword,
		"created_at":   createdAt,
	}
}

func isSQLiteUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed")
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r, false) {
		return
	}
	if !s.cfgMgr.Current().SelfRegister {
		writeError(w, http.StatusForbidden, "self_register_disabled", "站点已关闭自助注册")
		return
	}
	ip := s.clientIP(r)
	if allowed, retry := s.limiter.CanCreate(ip); !allowed {
		writeRateLimited(w, retry, "创建频率超过限制，请明天再试")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if err := decodeJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	username, validUser := validateUsername(req.Username)
	if !validUser {
		writeError(w, http.StatusBadRequest, "bad_request", "用户名须为 3～32 位字母、数字、_、-、.")
		return
	}
	if !isValidPassword(req.Password) {
		writeError(w, http.StatusBadRequest, "bad_request", "密码长度须为 8～72 字节")
		return
	}
	name, validName := cleanText(req.Name, maxTextRunes)
	if !validName {
		writeError(w, http.StatusBadRequest, "bad_request", "名称长度不得超过 64 个字符")
		return
	}

	ctx := r.Context()
	var exists int
	err := s.readDB.QueryRowContext(ctx, `SELECT 1 FROM users WHERE lower(username) = lower(?)`, username).Scan(&exists)
	if err == nil {
		writeError(w, http.StatusConflict, "conflict", "用户名已被占用")
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "internal_error", "检查用户名失败")
		return
	}

	pwHash, err := hashUserPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "处理密码失败")
		return
	}

	if allowed, retry := s.limiter.AllowCreate(ip); !allowed {
		writeRateLimited(w, retry, "创建频率超过限制，请明天再试")
		return
	}

	id, err := generateID("usr")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "生成用户 ID 失败")
		return
	}
	rawKey, keyHash, err := s.generateUniqueKey(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "生成个人 KEY 失败")
		return
	}
	now := s.now().UnixMilli()
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO users (id, key_hash, key_plain, username, password_hash, name, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, id, keyHash, rawKey, username, pwHash, name, now); err != nil {
		if isSQLiteUniqueErr(err) {
			writeError(w, http.StatusConflict, "conflict", "用户名已被占用")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "注册账号失败")
		return
	}

	tok, err := s.createSession(ctx, "user", id, sessionTTL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "创建会话失败")
		return
	}
	setSessionCookie(w, r, s.cfgMgr.Current().TrustedProxies, cookieSession, tok, int(sessionTTL.Seconds()))
	_, _, _, isSiteAdmin := s.lookupSession(ctx, r, cookieSiteAdmin)

	writeJSON(w, http.StatusCreated, map[string]any{
		"type":       "user",
		"user":       userProfilePayload(id, name, sql.NullString{String: username, Valid: true}, true, now),
		"site_admin": isSiteAdmin,
	})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r, false) {
		return
	}
	if !s.cfgMgr.Current().SelfRegister {
		writeError(w, http.StatusForbidden, "self_register_disabled", "站点已关闭自助创建")
		return
	}

	var req struct {
		Name string `json:"name"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(r, &req, 16<<10); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
			return
		}
	}
	name, ok := cleanText(req.Name, maxTextRunes)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "名称长度不得超过 64 个字符")
		return
	}

	ip := s.clientIP(r)
	if allowed, retry := s.limiter.AllowCreate(ip); !allowed {
		writeRateLimited(w, retry, "创建频率超过限制，请明天再试")
		return
	}

	id, err := generateID("usr")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "生成空间 ID 失败")
		return
	}
	rawKey, keyHash, err := s.generateUniqueKey(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "生成个人 KEY 失败")
		return
	}
	now := s.now().UnixMilli()
	if _, err := s.db.ExecContext(r.Context(), `
		INSERT INTO users (id, key_hash, key_plain, name, created_at) VALUES (?, ?, ?, ?, ?)
	`, id, keyHash, rawKey, name, now); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "创建用户失败")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":            id,
		"name":          name,
		"key":           rawKey,
		"key_formatted": model.FormatKey(rawKey),
		"created_at":    now,
	})
}

func (s *Server) handleCreatePool(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}

	var req struct {
		Name      string `json:"name"`
		Nickname  string `json:"nickname"`
		Provider  string `json:"provider"`
		QuotaTier string `json:"quota_tier"`
	}
	if err := decodeJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	name, validName := cleanText(req.Name, maxTextRunes)
	if !validName || name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "池名称必填且不得超过 64 个字符")
		return
	}
	nick, validNick := cleanText(req.Nickname, maxTextRunes)
	if !validNick || nick == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "昵称必填且不得超过 64 个字符")
		return
	}
	provider := model.Provider(strings.ToLower(strings.TrimSpace(req.Provider)))
	if !isValidProvider(provider) {
		writeError(w, http.StatusBadRequest, "bad_request", "请选择有效的厂商（google / anthropic / openai）")
		return
	}
	quotaTier := strings.ToLower(strings.TrimSpace(req.QuotaTier))
	quotaTierLabel := ""
	if quotaTier != "" {
		if !pricing.ValidQuotaTierForProvider(provider, quotaTier) {
			writeError(w, http.StatusBadRequest, "bad_request", "套餐档位无效或与所选厂商不匹配")
			return
		}
		if spec, ok := pricing.LookupQuotaTier(quotaTier); ok {
			quotaTierLabel = spec.Label
		}
	}

	ip := s.clientIP(r)
	if allowed, retry := s.limiter.AllowCreate(ip); !allowed {
		writeRateLimited(w, retry, "创建频率超过限制，请明天再试")
		return
	}

	ctx := r.Context()
	id, err := generateID("pol")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "生成池 ID 失败")
		return
	}
	rawKey, keyHash, err := s.generateUniqueKey(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "生成拼车 KEY 失败")
		return
	}
	now := s.now().UnixMilli()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "开启事务失败")
		return
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO pools (id, key_hash, key_plain, owner_user_id, name, provider, quota_tier, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, id, keyHash, rawKey, userID, name, string(provider), quotaTier, now); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "创建拼车池失败")
		return
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO pool_members (pool_id, user_id, nickname, joined_at)
		VALUES (?, ?, ?, ?)
	`, id, userID, nick, now); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "加入拼车池失败")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}

	s.sse.Publish(SSEEvent{Scope: "user", ID: userID, Reason: "member", TS: now})
	formatted := model.FormatKey(rawKey)

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":               id,
		"name":             name,
		"provider":         string(provider),
		"quota_tier":       quotaTier,
		"quota_tier_label": quotaTierLabel,
		"nickname":         nick,
		"owner_user_id":    userID,
		"is_owner":         true,
		"key":              rawKey,
		"key_formatted":    formatted,
		"invite_path":      "/join/" + formatted,
		"created_at":       now,
	})
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r, false) {
		return
	}
	ip := s.clientIP(r)
	if allowed, retry := s.limiter.AllowAuth(ip); !allowed {
		writeRateLimited(w, retry, "鉴权失败次数过多，请稍后重试")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Key      string `json:"key"`
	}
	if err := decodeJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	ctx := r.Context()
	hasKey := strings.TrimSpace(req.Key) != ""
	hasUserPass := strings.TrimSpace(req.Username) != "" || req.Password != ""
	if hasKey && hasUserPass {
		writeError(w, http.StatusBadRequest, "bad_request", "请使用用户名密码或个人 KEY 之一登录")
		return
	}
	if !hasKey && !hasUserPass {
		writeError(w, http.StatusBadRequest, "bad_request", "请提供用户名和密码，或个人 KEY")
		return
	}

	var uid, uname, pwHash, keyPlain string
	var username sql.NullString
	var uCreated int64
	var uDisabled sql.NullInt64

	if hasKey {
		norm, normErr := model.NormalizeKey(req.Key)
		if normErr != nil {
			s.limiter.RecordAuthFailure(ip)
			writeError(w, http.StatusUnauthorized, "unauthorized", "个人 KEY 无效")
			return
		}
		kh := HashSecret(norm)
		err := s.db.QueryRowContext(ctx, `
			SELECT id, name, username, password_hash, key_plain, created_at, disabled_at
			FROM users WHERE key_hash = ?
		`, kh).Scan(&uid, &uname, &username, &pwHash, &keyPlain, &uCreated, &uDisabled)
		if err == nil {
			if uDisabled.Valid {
				writeError(w, http.StatusForbidden, "disabled", "该用户已被站点管理员停用")
				return
			}
			// 旧数据没有保存 KEY 原文时，登录成功即回填。
			if keyPlain == "" {
				_, _ = s.db.ExecContext(ctx, `UPDATE users SET key_plain = ? WHERE id = ? AND key_plain = ''`, norm, uid)
			}
		} else if errors.Is(err, sql.ErrNoRows) {
			var poolID string
			if perr := s.readDB.QueryRowContext(ctx, `SELECT id FROM pools WHERE key_hash = ?`, kh).Scan(&poolID); perr == nil {
				s.limiter.RecordAuthFailure(ip)
				writeError(w, http.StatusBadRequest, "pool_key_not_allowed", "拼车 KEY 用于加入，请登录后加入")
				return
			}
			s.limiter.RecordAuthFailure(ip)
			writeError(w, http.StatusUnauthorized, "unauthorized", "个人 KEY 无效")
			return
		} else {
			writeError(w, http.StatusInternalServerError, "internal_error", "查询账号失败")
			return
		}
	} else {
		loginUser := strings.TrimSpace(req.Username)
		if loginUser == "" || req.Password == "" {
			writeError(w, http.StatusBadRequest, "bad_request", "请输入用户名和密码")
			return
		}
		err := s.db.QueryRowContext(ctx, `
			SELECT id, name, username, password_hash, created_at, disabled_at
			FROM users WHERE lower(username) = lower(?)
		`, loginUser).Scan(&uid, &uname, &username, &pwHash, &uCreated, &uDisabled)
		if errors.Is(err, sql.ErrNoRows) {
			s.limiter.RecordAuthFailure(ip)
			writeError(w, http.StatusUnauthorized, "unauthorized", "用户名或密码错误")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "查询账号失败")
			return
		}
		if pwHash == "" || !verifyUserPassword(pwHash, req.Password) {
			s.limiter.RecordAuthFailure(ip)
			writeError(w, http.StatusUnauthorized, "unauthorized", "用户名或密码错误")
			return
		}
		if uDisabled.Valid {
			writeError(w, http.StatusForbidden, "disabled", "该账号已被站点管理员停用")
			return
		}
	}

	tok, err := s.createSession(ctx, "user", uid, sessionTTL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "创建会话失败")
		return
	}
	setSessionCookie(w, r, s.cfgMgr.Current().TrustedProxies, cookieSession, tok, int(sessionTTL.Seconds()))
	_, _, _, isSiteAdmin := s.lookupSession(ctx, r, cookieSiteAdmin)
	writeJSON(w, http.StatusOK, map[string]any{
		"type":       "user",
		"user":       userProfilePayload(uid, uname, username, pwHash != "", uCreated),
		"site_admin": isSiteAdmin,
	})
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, _, _, isSiteAdmin := s.lookupSession(ctx, r, cookieSiteAdmin)

	kind, subjectID, _, found := s.lookupSession(ctx, r, cookieSession)
	if !found || kind != "user" {
		writeJSON(w, http.StatusOK, map[string]any{
			"type":       "none",
			"site_admin": isSiteAdmin,
		})
		return
	}
	var id, name, pwHash string
	var username sql.NullString
	var createdAt int64
	var disabled sql.NullInt64
	err := s.readDB.QueryRowContext(ctx, `
		SELECT id, name, username, password_hash, created_at, disabled_at
		FROM users WHERE id = ?
	`, subjectID).Scan(&id, &name, &username, &pwHash, &createdAt, &disabled)
	if err != nil || disabled.Valid {
		writeJSON(w, http.StatusOK, map[string]any{"type": "none", "site_admin": isSiteAdmin})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"type":       "user",
		"user":       userProfilePayload(id, name, username, pwHash != "", createdAt),
		"site_admin": isSiteAdmin,
	})
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r, true) {
		return
	}
	if _, _, th, found := s.lookupSession(r.Context(), r, cookieSession); found {
		_, _ = s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE token_hash = ?`, th)
	}
	clearSessionCookie(w, r, s.cfgMgr.Current().TrustedProxies, cookieSession)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleGetMe(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var id, name, pwHash string
	var username sql.NullString
	var createdAt int64
	var hostCount, poolCount, unsharedCount, unknownCount, invalidAssignCount, invalidManualEventsCount int
	err := s.readDB.QueryRowContext(ctx, `
		SELECT u.id, u.name, u.username, u.password_hash, u.created_at,
			(SELECT COUNT(*) FROM hosts h WHERE h.user_id = u.id),
			(SELECT COUNT(*) FROM pool_members pm WHERE pm.user_id = u.id AND pm.left_at IS NULL),
			(SELECT COUNT(*) FROM accounts a WHERE a.user_id = u.id AND NOT EXISTS (SELECT 1 FROM shares s WHERE s.account_id = a.id)),
			(SELECT COUNT(*) FROM events e LEFT JOIN accounts a ON a.id = e.account_id WHERE e.user_id = u.id AND e.deleted = 0 AND `+poolread.EffectiveUnknownEventSQL("e", "a")+`),
			(SELECT COUNT(*) FROM account_assignments aa JOIN accounts a ON a.id = aa.account_id WHERE aa.user_id = u.id AND NOT `+poolread.ClientAccountMatchSQL("aa.client", "a.provider", "a.kind")+`),
			(SELECT COUNT(*) FROM events e LEFT JOIN accounts a ON a.id = e.account_id WHERE e.user_id = u.id AND e.deleted = 0 AND `+poolread.InvalidManualEventSQL("e", "a")+`)
		FROM users u WHERE u.id = ?
	`, userID).Scan(&id, &name, &username, &pwHash, &createdAt, &hostCount, &poolCount, &unsharedCount, &unknownCount, &invalidAssignCount, &invalidManualEventsCount)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取用户信息失败")
		return
	}
	resp := userProfilePayload(id, name, username, pwHash != "", createdAt)
	resp["host_count"] = hostCount
	resp["pool_count"] = poolCount
	resp["unshared_new_accounts_count"] = unsharedCount
	resp["unknown_events_count"] = unknownCount
	resp["invalid_assignments_count"] = invalidAssignCount
	resp["invalid_manual_events_count"] = invalidManualEventsCount
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handlePatchMe(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	name, valid := cleanText(req.Name, maxTextRunes)
	if !valid {
		writeError(w, http.StatusBadRequest, "bad_request", "名称长度不得超过 64 个字符")
		return
	}
	if _, err := s.db.ExecContext(r.Context(), `UPDATE users SET name = ? WHERE id = ?`, name, userID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新名称失败")
		return
	}
	var username sql.NullString
	var pwHash string
	var createdAt int64
	_ = s.db.QueryRowContext(r.Context(), `SELECT username, password_hash, created_at FROM users WHERE id = ?`, userID).Scan(&username, &pwHash, &createdAt)
	writeJSON(w, http.StatusOK, userProfilePayload(userID, name, username, pwHash != "", createdAt))
}

func (s *Server) handleGetMeKey(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	var keyPlain string
	if err := s.readDB.QueryRowContext(r.Context(), `SELECT key_plain FROM users WHERE id = ?`, userID).Scan(&keyPlain); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取个人 KEY 失败")
		return
	}
	if keyPlain == "" {
		writeError(w, http.StatusNotFound, "key_unavailable", "尚未保存个人 KEY 原文，请用个人 KEY 重新登录、等待客户端上报，或轮换 KEY")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"key":           keyPlain,
		"key_formatted": model.FormatKey(keyPlain),
	})
}

func (s *Server) handlePatchMeCredentials(w http.ResponseWriter, r *http.Request) {
	userID, viaCookie, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	var req struct {
		Username        *string `json:"username"`
		Password        *string `json:"password"`
		CurrentPassword string  `json:"current_password"`
	}
	if err := decodeJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	if req.Username == nil && req.Password == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请提供要修改的 username 或 password")
		return
	}

	ctx := r.Context()
	var curName, curPWHash string
	var curUsername sql.NullString
	var createdAt int64
	if err := s.db.QueryRowContext(ctx, `
		SELECT name, username, password_hash, created_at FROM users WHERE id = ?
	`, userID).Scan(&curName, &curUsername, &curPWHash, &createdAt); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取账号信息失败")
		return
	}

	if curPWHash != "" {
		if req.CurrentPassword == "" {
			writeError(w, http.StatusBadRequest, "bad_request", "已设置密码时，修改用户名或密码须提供 current_password")
			return
		}
		ip := s.clientIP(r)
		if allowed, retry := s.limiter.AllowAuth(ip); !allowed {
			writeRateLimited(w, retry, "鉴权失败次数过多，请稍后重试")
			return
		}
		if !verifyUserPassword(curPWHash, req.CurrentPassword) {
			s.limiter.RecordAuthFailure(ip)
			writeError(w, http.StatusUnauthorized, "unauthorized", "当前密码错误")
			return
		}
	}

	nextUsername := curUsername
	if req.Username != nil {
		u, valid := validateUsername(*req.Username)
		if !valid {
			writeError(w, http.StatusBadRequest, "bad_request", "用户名须为 3～32 位字母、数字、_、-、.")
			return
		}
		var other int
		err := s.readDB.QueryRowContext(ctx, `
			SELECT 1 FROM users WHERE lower(username) = lower(?) AND id != ?
		`, u, userID).Scan(&other)
		if err == nil {
			writeError(w, http.StatusConflict, "conflict", "用户名已被占用")
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "internal_error", "检查用户名失败")
			return
		}
		nextUsername = sql.NullString{String: u, Valid: true}
	}

	nextPWHash := curPWHash
	if req.Password != nil {
		if !isValidPassword(*req.Password) {
			writeError(w, http.StatusBadRequest, "bad_request", "密码长度须为 8～72 字节")
			return
		}
		h, err := hashUserPassword(*req.Password)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "处理密码失败")
			return
		}
		nextPWHash = h
	}

	var curTokenHash string
	if viaCookie {
		_, _, curTokenHash, _ = s.lookupSession(ctx, r, cookieSession)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "开启事务失败")
		return
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		UPDATE users SET username = ?, password_hash = ? WHERE id = ?
	`, nextUsername, nextPWHash, userID); err != nil {
		if isSQLiteUniqueErr(err) {
			writeError(w, http.StatusConflict, "conflict", "用户名已被占用")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "更新账号凭据失败")
		return
	}

	// 修改密码后吊销该用户的其他会话，保留当前 Cookie 会话。
	if req.Password != nil {
		if curTokenHash != "" {
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM sessions WHERE kind = 'user' AND subject_id = ? AND token_hash != ?
			`, userID, curTokenHash); err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "清理其他会话失败")
				return
			}
		} else {
			if _, err := tx.ExecContext(ctx, `
				DELETE FROM sessions WHERE kind = 'user' AND subject_id = ?
			`, userID); err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "清理旧会话失败")
				return
			}
		}
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}

	writeJSON(w, http.StatusOK, userProfilePayload(userID, curName, nextUsername, nextPWHash != "", createdAt))
}

func (s *Server) handleRotateMeKey(w http.ResponseWriter, r *http.Request) {
	userID, viaCookie, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	rawKey, keyHash, err := s.generateUniqueKey(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "生成新 KEY 失败")
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "开启事务失败")
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE users SET key_hash = ?, key_plain = ? WHERE id = ?`, keyHash, rawKey, userID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新 KEY 失败")
		return
	}
	// 轮换后旧 KEY 与既有个人会话立即全部失效。
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE kind = 'user' AND subject_id = ?`, userID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "清理旧会话失败")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}
	if viaCookie {
		if tok, err := s.createSession(ctx, "user", userID, sessionTTL); err == nil {
			setSessionCookie(w, r, s.cfgMgr.Current().TrustedProxies, cookieSession, tok, int(sessionTTL.Seconds()))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"key":           rawKey,
		"key_formatted": model.FormatKey(rawKey),
	})
}

func (s *Server) handleDeleteMe(w http.ResponseWriter, r *http.Request) {
	userID, viaCookie, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &req, 4<<10); err != nil || !req.Confirm {
		writeError(w, http.StatusBadRequest, "bad_request", "销毁用户数据需提供 confirm: true")
		return
	}
	ctx := r.Context()
	now := s.now().UnixMilli()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "开启事务失败")
		return
	}
	defer tx.Rollback()

	// 记录该用户在各拼车池的共享时间范围，销毁后相关周期标记为不完整。
	rows, err := tx.QueryContext(ctx, `
		SELECT pool_id, MIN(valid_from), MAX(COALESCE(valid_to, ?))
		FROM shares
		WHERE user_id = ?
		GROUP BY pool_id
	`, now, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询关联拼车池失败")
		return
	}
	type marker struct {
		poolID string
		minTS  int64
		maxTS  int64
	}
	var markers []marker
	for rows.Next() {
		var m marker
		if err := rows.Scan(&m.poolID, &m.minTS, &m.maxTS); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描关联拼车池失败")
			return
		}
		markers = append(markers, m)
	}
	rows.Close()

	// 同时找出加入过该池但无共享的池以推送成员变更通知。
	mRows, err := tx.QueryContext(ctx, `SELECT pool_id FROM pool_members WHERE user_id = ?`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询加入记录失败")
		return
	}
	notifyPools := map[string]bool{}
	for mRows.Next() {
		var pid string
		if err := mRows.Scan(&pid); err == nil {
			notifyPools[pid] = true
		}
	}
	mRows.Close()

	for _, m := range markers {
		notifyPools[m.poolID] = true
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO pool_incomplete_markers (pool_id, reason, min_ts, max_ts, recorded_at)
			VALUES (?, 'member_destroyed', ?, ?, ?)
		`, m.poolID, m.minTS, m.maxTS, now); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "写入周期不完整标记失败")
			return
		}
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE kind = 'user' AND subject_id = ?`, userID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "清理会话失败")
		return
	}
	// ON DELETE CASCADE 会一并移除该用户的 hosts、accounts、shares、pool_members、events、quota_observations 等全部数据。
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "销毁用户失败")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}

	s.cycleCache.Invalidate("user", userID)
	if viaCookie {
		clearSessionCookie(w, r, s.cfgMgr.Current().TrustedProxies, cookieSession)
	}
	for pid := range notifyPools {
		s.cycleCache.Invalidate("pool", pid)
		s.sse.Publish(SSEEvent{Scope: "pool", ID: pid, Reason: "member", TS: now})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) buildPersonalWhere(userID string, r *http.Request) (string, []any) {
	conds := []string{"e.user_id = ?", "e.deleted = 0"}
	args := []any{userID}
	if from := parseInt64Query(r, "from"); from > 0 {
		conds = append(conds, "e.effective_ts >= ?")
		args = append(args, from)
	}
	if to := parseInt64Query(r, "to"); to > 0 {
		conds = append(conds, "e.effective_ts < ?")
		args = append(args, to)
	}
	if hostID := strings.TrimSpace(r.URL.Query().Get("host_id")); hostID != "" {
		conds = append(conds, "e.host_id = ?")
		args = append(args, hostID)
	}
	if client := strings.TrimSpace(r.URL.Query().Get("client")); client != "" {
		conds = append(conds, "e.client = ?")
		args = append(args, client)
	}
	if accParam := strings.TrimSpace(r.URL.Query().Get("account_id")); accParam != "" {
		if accParam == "unknown" {
			conds = append(conds, poolread.EffectiveUnknownEventSQL("e", "a"))
		} else if aid, err := strconv.ParseInt(accParam, 10, 64); err == nil {
			conds = append(conds, "e.account_id = ? AND "+poolread.ValidEventAttributionSQL("e", "a"))
			args = append(args, aid)
		}
	}
	if mod := strings.TrimSpace(r.URL.Query().Get("model")); mod != "" {
		conds = append(conds, "e.model = ?")
		args = append(args, mod)
	}
	return strings.Join(conds, " AND "), args
}

func (s *Server) handleMeOverview(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	pricer, prices, err := s.activePricer(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
		return
	}
	where, args := s.buildPersonalWhere(userID, r)
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT e.effective_ts, e.host_id, COALESCE(h.hostname, ''),
			e.client, e.account_id, COALESCE(a.account_key, ''), COALESCE(a.label, 'unknown'),
			COALESCE(a.provider, ''), COALESCE(a.kind, ''), e.account_confidence,
			e.model,
			e.input_tokens, e.cache_read_tokens, e.cache_write_5m_tokens,
			e.cache_write_1h_tokens, e.output_tokens, e.reasoning_tokens
		FROM events e
		LEFT JOIN hosts h ON h.user_id = e.user_id AND h.host_id = e.host_id
		LEFT JOIN accounts a ON a.id = e.account_id
		WHERE `+where, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询总览失败")
		return
	}
	defer rows.Close()

	bucket := poolread.ResolveBucket(r.URL.Query().Get("bucket"), parseInt64Query(r, "from"), parseInt64Query(r, "to"))
	tzOffset := parseIntQuery(r, "tz_offset")

	type hostItem struct {
		HostID   string                `json:"host_id"`
		Hostname string                `json:"hostname"`
		Usage    poolread.UsageSummary `json:"usage"`
	}
	type accItem struct {
		AccountID  *int64                `json:"account_id"`
		AccountKey string                `json:"account_key"`
		Label      string                `json:"label"`
		Provider   string                `json:"provider"`
		Kind       string                `json:"kind"`
		Clients    []string              `json:"clients"`
		Usage      poolread.UsageSummary `json:"usage"`
	}

	var summary poolread.UsageSummary
	seriesMap := map[int64]*poolread.TimeSeriesPoint{}
	hostMap := map[string]*hostItem{}
	clientMap := map[string]*poolread.ClientBreakdown{}
	accMap := map[int64]*accItem{} // -1 表示 unknown
	accClients := map[int64]map[string]bool{}
	modelMap := map[string]*poolread.ModelBreakdown{}

	for rows.Next() {
		var effTS int64
		var hostID, hostname, client, accKey, accLabel, provider, kind, conf, mod string
		var accID sql.NullInt64
		var tok model.Tokens
		if err := rows.Scan(
			&effTS, &hostID, &hostname,
			&client, &accID, &accKey, &accLabel, &provider, &kind, &conf,
			&mod,
			&tok.Input, &tok.CacheRead, &tok.CacheWrite5m,
			&tok.CacheWrite1h, &tok.Output, &tok.Reasoning,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描总览失败")
			return
		}
		if !poolread.IsValidEventAttribution(model.Client(client), accID.Valid, model.Confidence(conf), model.Provider(provider), model.AccountKind(kind)) {
			accID = sql.NullInt64{}
			accKey = ""
			accLabel = "unknown"
			provider = ""
			kind = ""
		}
		pr := pricer.PriceEvent(mod, effTS, tok, prices)
		summary.Add(tok, pr)

		bts := poolread.BucketStart(effTS, bucket, tzOffset)
		sp, ok := seriesMap[bts]
		if !ok {
			sp = &poolread.TimeSeriesPoint{TS: bts}
			seriesMap[bts] = sp
		}
		sp.Add(tok, pr)

		hi, ok := hostMap[hostID]
		if !ok {
			hi = &hostItem{HostID: hostID, Hostname: hostname}
			hostMap[hostID] = hi
		}
		hi.Usage.Add(tok, pr)

		ci, ok := clientMap[client]
		if !ok {
			ci = &poolread.ClientBreakdown{Client: client}
			clientMap[client] = ci
		}
		ci.Usage.Add(tok, pr)

		aidKey := int64(-1)
		if accID.Valid {
			aidKey = accID.Int64
		}
		ai, ok := accMap[aidKey]
		if !ok {
			ai = &accItem{AccountKey: accKey, Label: accLabel, Provider: provider, Kind: kind}
			if accID.Valid {
				v := accID.Int64
				ai.AccountID = &v
			}
			accMap[aidKey] = ai
			accClients[aidKey] = map[string]bool{}
		}
		if client != "" {
			accClients[aidKey][client] = true
		}
		ai.Usage.Add(tok, pr)

		mi, ok := modelMap[mod]
		if !ok {
			mi = &poolread.ModelBreakdown{Model: mod}
			modelMap[mod] = mi
		}
		mi.Usage.Add(tok, pr)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取总览失败")
		return
	}

	series := make([]poolread.TimeSeriesPoint, 0, len(seriesMap))
	for _, v := range seriesMap {
		series = append(series, *v)
	}
	sort.Slice(series, func(i, j int) bool { return series[i].TS < series[j].TS })

	byHost := make([]hostItem, 0, len(hostMap))
	for _, v := range hostMap {
		byHost = append(byHost, *v)
	}
	sort.Slice(byHost, func(i, j int) bool { return byHost[i].Usage.TotalTokens > byHost[j].Usage.TotalTokens })

	byClient := make([]poolread.ClientBreakdown, 0, len(clientMap))
	for _, v := range clientMap {
		byClient = append(byClient, *v)
	}
	sort.Slice(byClient, func(i, j int) bool { return byClient[i].Usage.TotalTokens > byClient[j].Usage.TotalTokens })

	byAccount := make([]accItem, 0, len(accMap))
	for aidKey, v := range accMap {
		clients := make([]string, 0, len(accClients[aidKey]))
		for c := range accClients[aidKey] {
			clients = append(clients, c)
		}
		sort.Strings(clients)
		v.Clients = clients
		byAccount = append(byAccount, *v)
	}
	sort.Slice(byAccount, func(i, j int) bool { return byAccount[i].Usage.TotalTokens > byAccount[j].Usage.TotalTokens })

	byModel := make([]poolread.ModelBreakdown, 0, len(modelMap))
	for _, v := range modelMap {
		byModel = append(byModel, *v)
	}
	sort.Slice(byModel, func(i, j int) bool { return byModel[i].Usage.TotalTokens > byModel[j].Usage.TotalTokens })

	writeJSON(w, http.StatusOK, map[string]any{
		"bucket":     bucket,
		"summary":    summary,
		"series":     series,
		"by_host":    byHost,
		"by_client":  byClient,
		"by_account": byAccount,
		"by_model":   byModel,
	})
}

func (s *Server) handleMeEvents(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	pricer, prices, err := s.activePricer(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
		return
	}
	limit := parseIntQuery(r, "limit")
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := parseIntQuery(r, "offset")
	if offset < 0 {
		offset = 0
	}

	where, args := s.buildPersonalWhere(userID, r)
	var total int64
	if err := s.readDB.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM events e
		LEFT JOIN accounts a ON a.id = e.account_id
		WHERE `+where, args...).Scan(&total); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "统计事件总数失败")
		return
	}

	qArgs := append(append([]any(nil), args...), limit, offset)
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT e.event_id, e.ts, e.effective_ts, e.clock_offset,
			e.host_id, COALESCE(h.hostname, ''),
			e.client, e.client_version, e.parser_version,
			e.account_id, COALESCE(a.account_key, ''), COALESCE(a.label, 'unknown'),
			COALESCE(a.provider, ''), COALESCE(a.kind, ''),
			e.account_confidence, e.model, e.model_inferred, e.session,
			e.input_tokens, e.cache_read_tokens, e.cache_write_5m_tokens,
			e.cache_write_1h_tokens, e.output_tokens, e.reasoning_tokens
		FROM events e
		LEFT JOIN hosts h ON h.user_id = e.user_id AND h.host_id = e.host_id
		LEFT JOIN accounts a ON a.id = e.account_id
		WHERE `+where+`
		ORDER BY e.effective_ts DESC, e.id DESC
		LIMIT ? OFFSET ?
	`, qArgs...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询事件明细失败")
		return
	}
	defer rows.Close()

	events := make([]PersonalEvent, 0)
	for rows.Next() {
		var ev PersonalEvent
		var accID sql.NullInt64
		var modelInf int
		if err := rows.Scan(
			&ev.EventID, &ev.TS, &ev.EffectiveTS, &ev.ClockOffset,
			&ev.HostID, &ev.Hostname,
			&ev.Client, &ev.ClientVersion, &ev.ParserVersion,
			&accID, &ev.AccountKey, &ev.AccountLabel,
			&ev.Provider, &ev.Kind,
			&ev.Confidence, &ev.Model, &modelInf, &ev.Session,
			&ev.Input, &ev.CacheRead, &ev.CacheWrite5m,
			&ev.CacheWrite1h, &ev.Output, &ev.Reasoning,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描事件明细失败")
			return
		}
		if !poolread.IsValidEventAttribution(ev.Client, accID.Valid, model.Confidence(ev.Confidence), model.Provider(ev.Provider), model.AccountKind(ev.Kind)) {
			ev.AccountID = nil
			ev.AccountKey = ""
			ev.AccountLabel = "unknown"
			ev.Provider = ""
			ev.Kind = ""
			ev.Confidence = string(model.ConfidenceUnknown)
		} else if accID.Valid {
			v := accID.Int64
			ev.AccountID = &v
		}
		ev.ModelInferred = modelInf != 0
		ev.TotalTokens = ev.Tokens.Total()
		pr := pricer.PriceEvent(ev.Model, ev.EffectiveTS, ev.Tokens, prices)
		ev.Priced = pr.Priced
		if pr.Priced {
			v := pr.CostUSD
			ev.CostUSD = &v
		}
		events = append(events, ev)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total":  total,
		"limit":  limit,
		"offset": offset,
		"events": events,
	})
}

func (s *Server) handleMeHosts(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	now := s.now().UnixMilli()
	rows, err := s.readDB.QueryContext(r.Context(), `
		SELECT host_id, hostname, os, arch, agent_version, channel,
			first_seen, last_heartbeat, last_event_at, clock_offset,
			rejected_count, corrected_count, update_status, parse_errors_json,
			pending, backfilling, diagnostics_json, diagnostics_at
		FROM hosts
		WHERE user_id = ?
		ORDER BY last_heartbeat DESC, host_id ASC
	`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询主机列表失败")
		return
	}
	defer rows.Close()

	type hostResp struct {
		HostID           string           `json:"host_id"`
		Hostname         string           `json:"hostname"`
		OS               string           `json:"os"`
		Arch             string           `json:"arch"`
		AgentVersion     string           `json:"agent_version"`
		Channel          string           `json:"channel"`
		FirstSeen        int64            `json:"first_seen"`
		LastHeartbeat    int64            `json:"last_heartbeat"`
		LastEventAt      int64            `json:"last_event_at"`
		OnlineStatus     string           `json:"online_status"`
		ClockOffset      int64            `json:"clock_offset"`
		ClockSkewWarning bool             `json:"clock_skew_warning"`
		RejectedCount    int64            `json:"rejected_count"`
		CorrectedCount   int64            `json:"corrected_count"`
		UpdateStatus     string           `json:"update_status"`
		ParseErrors      map[string]int64 `json:"parse_errors"`
		Pending          int64            `json:"pending"`
		Backfilling      bool             `json:"backfilling"`
		Diagnostics      json.RawMessage  `json:"diagnostics"`
		DiagnosticsAt    int64            `json:"diagnostics_at"`
	}
	hosts := make([]hostResp, 0)
	for rows.Next() {
		var h hostResp
		var peJSON, diagJSON string
		var bf int
		if err := rows.Scan(
			&h.HostID, &h.Hostname, &h.OS, &h.Arch, &h.AgentVersion, &h.Channel,
			&h.FirstSeen, &h.LastHeartbeat, &h.LastEventAt, &h.ClockOffset,
			&h.RejectedCount, &h.CorrectedCount, &h.UpdateStatus, &peJSON,
			&h.Pending, &bf, &diagJSON, &h.DiagnosticsAt,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描主机失败")
			return
		}
		h.OnlineStatus = poolread.OnlineStatus(h.LastHeartbeat, now)
		h.ClockSkewWarning = poolread.ClockSkewWarning(h.ClockOffset)
		h.Backfilling = bf != 0
		h.ParseErrors = map[string]int64{}
		_ = json.Unmarshal([]byte(peJSON), &h.ParseErrors)
		h.Diagnostics = diagnosticsJSON(diagJSON)
		hosts = append(hosts, h)
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": hosts})
}

func (s *Server) handleMeAccounts(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT a.id, a.account_key, a.provider, a.kind, a.label, a.plan_tier, a.quota_tier, a.first_seen, a.last_seen,
			EXISTS(SELECT 1 FROM shares s WHERE s.account_id = a.id) AS ever_shared
		FROM accounts a
		WHERE a.user_id = ?
		ORDER BY a.last_seen DESC, a.id ASC
	`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询账号失败")
		return
	}
	defer rows.Close()

	type activeShareRef struct {
		ShareID            int64  `json:"share_id"`
		PoolID             string `json:"pool_id"`
		PoolName           string `json:"pool_name"`
		PoolProvider       string `json:"pool_provider"`
		PoolQuotaTier      string `json:"pool_quota_tier"`
		PoolQuotaTierLabel string `json:"pool_quota_tier_label"`
		ValidFrom          int64  `json:"valid_from"`
		StartResolved      bool   `json:"start_resolved"`
	}
	type accResp struct {
		ID                 int64                 `json:"id"`
		Key                string                `json:"key"`
		Provider           string                `json:"provider"`
		Kind               string                `json:"kind"`
		Label              string                `json:"label"`
		PlanTier           string                `json:"plan_tier"`
		QuotaTier          string                `json:"quota_tier"`
		EffectiveQuotaTier string                `json:"effective_quota_tier"`
		QuotaTierSource    string                `json:"quota_tier_source"`
		FirstSeen          int64                 `json:"first_seen"`
		LastSeen           int64                 `json:"last_seen"`
		LastUsedAt         int64                 `json:"last_used_at"`
		Clients            []string              `json:"clients"`
		QuotaPools         []string              `json:"quota_pools"`
		RecentUsage        poolread.UsageSummary `json:"recent_usage"`
		EverShared         bool                  `json:"ever_shared"`
		ActiveShares       []activeShareRef      `json:"active_shares"`
	}
	accounts := make([]accResp, 0)
	byID := map[int64]int{}
	for rows.Next() {
		var a accResp
		var ever int
		if err := rows.Scan(&a.ID, &a.Key, &a.Provider, &a.Kind, &a.Label, &a.PlanTier, &a.QuotaTier, &a.FirstSeen, &a.LastSeen, &ever); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描账号失败")
			return
		}
		a.EffectiveQuotaTier, a.QuotaTierSource = pricing.ResolveQuotaTier(model.Provider(a.Provider), a.QuotaTier, a.PlanTier)
		a.EverShared = ever != 0
		a.Clients = make([]string, 0)
		a.QuotaPools = make([]string, 0)
		a.ActiveShares = make([]activeShareRef, 0)
		byID[a.ID] = len(accounts)
		accounts = append(accounts, a)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取账号失败")
		return
	}

	if len(accounts) > 0 {
		clientSets := make(map[int64]map[string]bool, len(accounts))
		poolSets := make(map[int64]map[string]bool, len(accounts))

		// 1. 从全部有效归属的未删除事件汇总用过的客户端与最近使用时间（排除已失效的错配 manual 事件）。
		cRows, err := s.readDB.QueryContext(ctx, `
			SELECT e.account_id, e.client, MAX(e.effective_ts)
			FROM events e
			JOIN accounts a ON a.id = e.account_id
			WHERE e.user_id = ? AND e.deleted = 0 AND `+poolread.ValidEventAttributionSQL("e", "a")+`
			GROUP BY e.account_id, e.client
		`, userID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "查询账号客户端失败")
			return
		}
		for cRows.Next() {
			var aid, maxTS int64
			var client string
			if err := cRows.Scan(&aid, &client, &maxTS); err != nil {
				cRows.Close()
				writeError(w, http.StatusInternalServerError, "internal_error", "扫描账号客户端失败")
				return
			}
			idx, ok := byID[aid]
			if !ok {
				continue
			}
			if maxTS > accounts[idx].LastUsedAt {
				accounts[idx].LastUsedAt = maxTS
			}
			if client != "" {
				if clientSets[aid] == nil {
					clientSets[aid] = map[string]bool{}
				}
				clientSets[aid][client] = true
			}
		}
		if err := cRows.Err(); err != nil {
			cRows.Close()
			writeError(w, http.StatusInternalServerError, "internal_error", "读取账号客户端失败")
			return
		}
		cRows.Close()

		// 2. 从配额观测汇总对应的官方额度池，并补充仅有观测的客户端。
		oRows, err := s.readDB.QueryContext(ctx, `
			SELECT DISTINCT account_id, client, quota_pool, disabled
			FROM quota_observations
			WHERE user_id = ?
		`, userID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "查询账号额度池失败")
			return
		}
		for oRows.Next() {
			var aid int64
			var client, qpool string
			var disabled int
			if err := oRows.Scan(&aid, &client, &qpool, &disabled); err != nil {
				oRows.Close()
				writeError(w, http.StatusInternalServerError, "internal_error", "扫描账号额度池失败")
				return
			}
			if _, ok := byID[aid]; !ok {
				continue
			}
			if client != "" {
				if clientSets[aid] == nil {
					clientSets[aid] = map[string]bool{}
				}
				clientSets[aid][client] = true
			}
			if disabled == 0 && qpool != "" {
				if poolSets[aid] == nil {
					poolSets[aid] = map[string]bool{}
				}
				poolSets[aid][qpool] = true
			}
		}
		if err := oRows.Err(); err != nil {
			oRows.Close()
			writeError(w, http.StatusInternalServerError, "internal_error", "读取账号额度池失败")
			return
		}
		oRows.Close()

		// 3. 动态计算最近 7 天用量汇总（金额不落库）。
		pricer, prices, err := s.activePricer(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
			return
		}
		since7d := s.now().UnixMilli() - 7*24*3600*1000
		uRows, err := s.readDB.QueryContext(ctx, `
			SELECT e.account_id, e.effective_ts, e.model,
				e.input_tokens, e.cache_read_tokens, e.cache_write_5m_tokens,
				e.cache_write_1h_tokens, e.output_tokens, e.reasoning_tokens
			FROM events e
			JOIN accounts a ON a.id = e.account_id
			WHERE e.user_id = ? AND e.deleted = 0 AND `+poolread.ValidEventAttributionSQL("e", "a")+` AND e.effective_ts >= ?
		`, userID, since7d)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "查询账号近期用量失败")
			return
		}
		for uRows.Next() {
			var aid, effTS int64
			var mod string
			var tok model.Tokens
			if err := uRows.Scan(
				&aid, &effTS, &mod,
				&tok.Input, &tok.CacheRead, &tok.CacheWrite5m,
				&tok.CacheWrite1h, &tok.Output, &tok.Reasoning,
			); err != nil {
				uRows.Close()
				writeError(w, http.StatusInternalServerError, "internal_error", "扫描账号近期用量失败")
				return
			}
			idx, ok := byID[aid]
			if !ok {
				continue
			}
			accounts[idx].RecentUsage.Add(tok, pricer.PriceEvent(mod, effTS, tok, prices))
		}
		if err := uRows.Err(); err != nil {
			uRows.Close()
			writeError(w, http.StatusInternalServerError, "internal_error", "读取账号近期用量失败")
			return
		}
		uRows.Close()

		for i := range accounts {
			aid := accounts[i].ID
			if cs := clientSets[aid]; len(cs) > 0 {
				list := make([]string, 0, len(cs))
				for c := range cs {
					list = append(list, c)
				}
				sort.Strings(list)
				accounts[i].Clients = list
			}
			if ps := poolSets[aid]; len(ps) > 0 {
				list := make([]string, 0, len(ps))
				for p := range ps {
					list = append(list, p)
				}
				sort.Strings(list)
				accounts[i].QuotaPools = list
			}
		}
	}

	sRows, err := s.readDB.QueryContext(ctx, `
		SELECT s.id, s.account_id, s.pool_id, p.name, p.provider, p.quota_tier, s.valid_from, s.start_resolved
		FROM shares s
		JOIN pools p ON p.id = s.pool_id
		WHERE s.user_id = ? AND s.valid_to IS NULL AND p.disabled_at IS NULL
		ORDER BY s.id ASC
	`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询活跃共享失败")
		return
	}
	defer sRows.Close()
	for sRows.Next() {
		var sid, aid, vf int64
		var pid, pname, pprov, ptier string
		var resolved int
		if err := sRows.Scan(&sid, &aid, &pid, &pname, &pprov, &ptier, &vf, &resolved); err != nil {
			continue
		}
		ptierLabel := ""
		if ptier != "" {
			if spec, ok := pricing.LookupQuotaTier(ptier); ok {
				ptierLabel = spec.Label
			}
		}
		if idx, ok := byID[aid]; ok {
			accounts[idx].ActiveShares = append(accounts[idx].ActiveShares, activeShareRef{
				ShareID:            sid,
				PoolID:             pid,
				PoolName:           pname,
				PoolProvider:       pprov,
				PoolQuotaTier:      ptier,
				PoolQuotaTierLabel: ptierLabel,
				ValidFrom:          vf,
				StartResolved:      resolved != 0,
			})
			// 正在共享的账号档位随拼车池决定。
			accounts[idx].EffectiveQuotaTier = ptier
			accounts[idx].QuotaTierSource = "pool"
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": accounts})
}

func (s *Server) handlePatchMeAccount(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	accID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || accID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "无效的账号 ID")
		return
	}
	var req struct {
		QuotaTier *string `json:"quota_tier"`
	}
	if err := decodeJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	if req.QuotaTier == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请提供 quota_tier 字段")
		return
	}

	ctx := r.Context()
	var accKey, provider, kind, label, planTier string
	err = s.db.QueryRowContext(ctx, `
		SELECT account_key, provider, kind, label, plan_tier
		FROM accounts
		WHERE id = ? AND user_id = ?
	`, accID, userID).Scan(&accKey, &provider, &kind, &label, &planTier)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "账号不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询账号失败")
		return
	}

	nextTier := strings.ToLower(strings.TrimSpace(*req.QuotaTier))
	if nextTier != "" {
		if model.AccountKind(kind) != model.AccountLogin {
			writeError(w, http.StatusBadRequest, "bad_request", "仅登录账号支持设置套餐档位")
			return
		}
		if !pricing.ValidQuotaTierForProvider(model.Provider(provider), nextTier) {
			writeError(w, http.StatusBadRequest, "bad_request", "套餐档位无效或与账号提供方不匹配")
			return
		}
	}

	if _, err := s.db.ExecContext(ctx, `
		UPDATE accounts SET quota_tier = ? WHERE id = ? AND user_id = ?
	`, nextTier, accID, userID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新套餐档位失败")
		return
	}

	now := s.now().UnixMilli()
	s.cycleCache.Invalidate("user", userID)
	s.sse.Publish(SSEEvent{Scope: "user", ID: userID, Reason: "account", TS: now})
	if pids, err := s.poolRead.AffectedPoolsForAccount(ctx, userID, accID); err == nil {
		for _, pid := range pids {
			s.cycleCache.Invalidate("pool", pid)
			s.sse.Publish(SSEEvent{Scope: "pool", ID: pid, Reason: "account", TS: now})
		}
	}

	effTier, src := pricing.ResolveQuotaTier(model.Provider(provider), nextTier, planTier)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":                   accID,
		"key":                  accKey,
		"provider":             provider,
		"kind":                 kind,
		"label":                label,
		"plan_tier":            planTier,
		"quota_tier":           nextTier,
		"effective_quota_tier": effTier,
		"quota_tier_source":    src,
	})
}

func (s *Server) handleMeObservations(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	conds := []string{"o.user_id = ?"}
	args := []any{userID}
	if aid := parseInt64Query(r, "account_id"); aid > 0 {
		conds = append(conds, "o.account_id = ?")
		args = append(args, aid)
	}
	if from := parseInt64Query(r, "from"); from > 0 {
		conds = append(conds, "o.effective_observed_at >= ?")
		args = append(args, from)
	}
	if to := parseInt64Query(r, "to"); to > 0 {
		conds = append(conds, "o.effective_observed_at < ?")
		args = append(args, to)
	}
	limit := parseIntQuery(r, "limit")
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	args = append(args, limit)

	rows, err := s.readDB.QueryContext(r.Context(), `
		SELECT o.id, o.account_id, a.account_key, o.host_id, o.client,
			o.quota_pool, o.used_fraction, o.reset_at, o.window_minutes,
			o.observed_at, o.clock_offset, o.effective_observed_at, o.disabled, o.plan_tier
		FROM quota_observations o
		JOIN accounts a ON a.id = o.account_id
		WHERE `+strings.Join(conds, " AND ")+`
		ORDER BY o.effective_observed_at DESC, o.id DESC
		LIMIT ?
	`, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询配额观测失败")
		return
	}
	defer rows.Close()
	out := make([]PersonalObservation, 0)
	for rows.Next() {
		var ob PersonalObservation
		var dis int
		if err := rows.Scan(
			&ob.ID, &ob.AccountID, &ob.AccountKey, &ob.HostID, &ob.Client,
			&ob.QuotaPool, &ob.UsedFraction, &ob.ResetAt, &ob.WindowMinutes,
			&ob.ObservedAt, &ob.ClockOffset, &ob.EffectiveObservedAt, &dis, &ob.PlanTier,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描配额观测失败")
			return
		}
		ob.Disabled = dis != 0
		out = append(out, ob)
	}
	writeJSON(w, http.StatusOK, map[string]any{"observations": out})
}

func (s *Server) loadPersonalCycleInput(ctx context.Context, userID string, from, to int64, prices []PriceRule) (*PersonalCycleInput, error) {
	var userName string
	_ = s.readDB.QueryRowContext(ctx, `SELECT name FROM users WHERE id = ?`, userID).Scan(&userName)

	// 1. 主机状态（含 FirstSeen / Pending / Backfilling）。
	hRows, err := s.readDB.QueryContext(ctx, `
		SELECT host_id, hostname, os, agent_version, first_seen, last_heartbeat, last_event_at,
			clock_offset, pending, backfilling
		FROM hosts
		WHERE user_id = ?
	`, userID)
	if err != nil {
		return nil, err
	}
	defer hRows.Close()
	hosts := make([]PersonalHostMeta, 0)
	for hRows.Next() {
		var h PersonalHostMeta
		var bf int
		if err := hRows.Scan(&h.HostID, &h.Hostname, &h.OS, &h.AgentVersion,
			&h.FirstSeen, &h.LastHeartbeat, &h.LastEventAt, &h.ClockOffset, &h.Pending, &bf); err != nil {
			return nil, err
		}
		h.Backfilling = bf != 0
		hosts = append(hosts, h)
	}
	if err := hRows.Err(); err != nil {
		return nil, err
	}

	// 2. 账号元数据（正在共享的账号以所在拼车池档位为准，未共享的账号以手动档位为准）。
	aRows, err := s.readDB.QueryContext(ctx, `
		SELECT a.account_key, a.provider, a.label, a.quota_tier,
			(SELECT p.quota_tier FROM shares s JOIN pools p ON p.id = s.pool_id
			 WHERE s.account_id = a.id AND s.valid_to IS NULL AND p.disabled_at IS NULL
			 ORDER BY s.id DESC LIMIT 1) AS active_pool_tier,
			EXISTS(SELECT 1 FROM shares s JOIN pools p ON p.id = s.pool_id
			 WHERE s.account_id = a.id AND s.valid_to IS NULL AND p.disabled_at IS NULL) AS is_shared
		FROM accounts a
		WHERE a.user_id = ?
	`, userID)
	if err != nil {
		return nil, err
	}
	defer aRows.Close()
	accounts := make([]PersonalAccountMeta, 0)
	for aRows.Next() {
		var a PersonalAccountMeta
		var poolTier sql.NullString
		var isShared int
		if err := aRows.Scan(&a.Key, &a.Provider, &a.Label, &a.QuotaTier, &poolTier, &isShared); err != nil {
			return nil, err
		}
		if isShared != 0 {
			a.QuotaTier = poolTier.String
			if a.QuotaTier != "" {
				a.QuotaTierSource = "pool"
			}
		} else if a.QuotaTier != "" {
			a.QuotaTierSource = "manual"
		}
		accounts = append(accounts, a)
	}
	if err := aRows.Err(); err != nil {
		return nil, err
	}

	// 3. 个人全部未删除且归属有效的已归属事件（排除已失效的错配 manual 事件）。
	eRows, err := s.readDB.QueryContext(ctx, `
		SELECT e.event_id, e.ts, e.effective_ts, e.clock_offset,
			e.host_id, e.client, e.client_version, e.parser_version,
			a.account_key, e.account_confidence, e.model, e.model_inferred, e.session,
			e.input_tokens, e.cache_read_tokens, e.cache_write_5m_tokens,
			e.cache_write_1h_tokens, e.output_tokens, e.reasoning_tokens
		FROM events e
		JOIN accounts a ON a.id = e.account_id
		WHERE e.user_id = ? AND e.deleted = 0 AND `+poolread.ValidEventAttributionSQL("e", "a")+`
		ORDER BY e.effective_ts ASC, e.id ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer eRows.Close()
	events := make([]PersonalEvent, 0)
	for eRows.Next() {
		var ev PersonalEvent
		var modInf int
		if err := eRows.Scan(
			&ev.EventID, &ev.TS, &ev.EffectiveTS, &ev.ClockOffset,
			&ev.HostID, &ev.Client, &ev.ClientVersion, &ev.ParserVersion,
			&ev.AccountKey, &ev.Confidence, &ev.Model, &modInf, &ev.Session,
			&ev.Input, &ev.CacheRead, &ev.CacheWrite5m,
			&ev.CacheWrite1h, &ev.Output, &ev.Reasoning,
		); err != nil {
			return nil, err
		}
		ev.ModelInferred = modInf != 0
		ev.TotalTokens = ev.Tokens.Total()
		events = append(events, ev)
	}
	if err := eRows.Err(); err != nil {
		return nil, err
	}

	// 4. 个人全部配额观测。
	oRows, err := s.readDB.QueryContext(ctx, `
		SELECT o.id, o.account_id, a.account_key, o.host_id, o.client,
			o.quota_pool, o.used_fraction, o.reset_at, o.window_minutes,
			o.observed_at, o.clock_offset, o.effective_observed_at, o.disabled, o.plan_tier
		FROM quota_observations o
		JOIN accounts a ON a.id = o.account_id
		WHERE o.user_id = ?
		ORDER BY o.effective_observed_at ASC, o.id ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer oRows.Close()
	obs := make([]PersonalObservation, 0)
	for oRows.Next() {
		var ob PersonalObservation
		var dis int
		if err := oRows.Scan(
			&ob.ID, &ob.AccountID, &ob.AccountKey, &ob.HostID, &ob.Client,
			&ob.QuotaPool, &ob.UsedFraction, &ob.ResetAt, &ob.WindowMinutes,
			&ob.ObservedAt, &ob.ClockOffset, &ob.EffectiveObservedAt, &dis, &ob.PlanTier,
		); err != nil {
			return nil, err
		}
		ob.Disabled = dis != 0
		obs = append(obs, ob)
	}
	if err := oRows.Err(); err != nil {
		return nil, err
	}

	// 5. 带时间戳的被拒事件。
	rRows, err := s.readDB.QueryContext(ctx, `
		SELECT host_id, user_id, account_key, event_ts
		FROM rejected_events
		WHERE user_id = ?
		ORDER BY event_ts ASC, id ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rRows.Close()
	rejected := make([]poolread.RejectedEvent, 0)
	for rRows.Next() {
		var rej poolread.RejectedEvent
		if err := rRows.Scan(&rej.HostID, &rej.UserID, &rej.AccountKey, &rej.At); err != nil {
			return nil, err
		}
		rejected = append(rejected, rej)
	}
	if err := rRows.Err(); err != nil {
		return nil, err
	}

	return &PersonalCycleInput{
		UserID:         userID,
		UserName:       userName,
		Hosts:          hosts,
		Accounts:       accounts,
		Events:         events,
		Observations:   obs,
		RejectedEvents: rejected,
		Prices:         prices,
		From:           from,
		To:             to,
	}, nil
}

func (s *Server) handleMeCycles(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	if s.cycles == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "周期计算模块尚未装配")
		return
	}
	ctx := r.Context()
	from := parseInt64Query(r, "from")
	to := parseInt64Query(r, "to")
	accKey := strings.TrimSpace(r.URL.Query().Get("account_key"))
	qPool := strings.TrimSpace(r.URL.Query().Get("quota_pool"))
	tzOffset := parseIntQuery(r, "tz_offset")

	if bc, isBuiltin := s.cycles.(builtinCycleCalculator); isBuiltin {
		now := s.now().UnixMilli()
		if cached, gen, hit := s.cycleCache.Get("user", userID, tzOffset, now); hit {
			writeJSON(w, http.StatusOK, filterCyclesResult(cached, from, to, accKey, qPool))
			return
		} else {
			cat, overrides, err := s.pricingCatalog(ctx)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
				return
			}
			in, err := s.loadPersonalCycleInput(ctx, userID, 0, 0, overrides)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "装载个人周期数据失败")
				return
			}
			full := bc.computePersonalCyclesWithCatalog(*in, cat, now, tzOffset)
			hbs := make([]int64, len(in.Hosts))
			for i, h := range in.Hosts {
				hbs[i] = h.LastHeartbeat
			}
			exp := s.cycleCache.ComputeExpiry(now, full, hbs)
			s.cycleCache.Set("user", userID, tzOffset, gen, exp, full)
			writeJSON(w, http.StatusOK, filterCyclesResult(full, from, to, accKey, qPool))
			return
		}
	}

	_, overrides, err := s.pricingCatalog(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
		return
	}
	in, err := s.loadPersonalCycleInput(ctx, userID, from, to, overrides)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "装载个人周期数据失败")
		return
	}
	res, err := s.cycles.ComputePersonalCycles(ctx, *in)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "计算个人周期失败")
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func clientDisplayName(c model.Client) string {
	switch c {
	case model.ClientAntigravityCLI:
		return "Antigravity CLI"
	case model.ClientAntigravityApp:
		return "Antigravity App"
	case model.ClientCodex:
		return "Codex"
	case model.ClientClaudeCode:
		return "Claude Code"
	default:
		return string(c)
	}
}

func providerDisplayName(p model.Provider) string {
	switch p {
	case model.ProviderGoogle:
		return "Google"
	case model.ProviderOpenAI:
		return "OpenAI"
	case model.ProviderAnthropic:
		return "Anthropic"
	default:
		return string(p)
	}
}

func (s *Server) handleListAssignments(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	rows, err := s.readDB.QueryContext(r.Context(), `
		SELECT aa.id, aa.host_id, aa.client, aa.valid_from, aa.valid_to,
			aa.account_id, a.account_key, a.label, a.provider, a.kind, aa.created_at
		FROM account_assignments aa
		JOIN accounts a ON a.id = aa.account_id
		WHERE aa.user_id = ?
		ORDER BY aa.created_at DESC, aa.id DESC
	`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询手动归属规则失败")
		return
	}
	defer rows.Close()
	type item struct {
		ID            int64  `json:"id"`
		HostID        string `json:"host_id"`
		Client        string `json:"client"`
		ValidFrom     int64  `json:"valid_from"`
		ValidTo       int64  `json:"valid_to"`
		AccountID     int64  `json:"account_id"`
		AccountKey    string `json:"account_key"`
		AccountLabel  string `json:"account_label"`
		Provider      string `json:"provider"`
		Kind          string `json:"kind"`
		CreatedAt     int64  `json:"created_at"`
		Valid         bool   `json:"valid"`
		InvalidReason string `json:"invalid_reason,omitempty"`
	}
	out := make([]item, 0)
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.HostID, &it.Client, &it.ValidFrom, &it.ValidTo, &it.AccountID, &it.AccountKey, &it.AccountLabel, &it.Provider, &it.Kind, &it.CreatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描归属规则失败")
			return
		}
		it.InvalidReason = poolread.AssignmentInvalidReason(model.Client(it.Client), model.Provider(it.Provider), model.AccountKind(it.Kind))
		it.Valid = it.InvalidReason == ""
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"assignments": out})
}

func (s *Server) handleCreateAssignment(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	var req struct {
		HostID    string       `json:"host_id"`
		Client    model.Client `json:"client"`
		ValidFrom int64        `json:"valid_from"`
		ValidTo   int64        `json:"valid_to"`
		AccountID int64        `json:"account_id"`
	}
	if err := decodeJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	req.HostID = strings.TrimSpace(req.HostID)
	if req.HostID == "" || !isValidClient(req.Client) || req.ValidFrom < 0 || req.ValidTo <= req.ValidFrom || req.AccountID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "归属规则参数无效")
		return
	}

	ctx := r.Context()
	now := s.now().UnixMilli()
	var accKey, accLabel, accProvider, accKind string
	err := s.db.QueryRowContext(ctx, `SELECT account_key, label, provider, kind FROM accounts WHERE id = ? AND user_id = ?`, req.AccountID, userID).Scan(&accKey, &accLabel, &accProvider, &accKind)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "账号不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询账号失败")
		return
	}
	if reason := poolread.AssignmentInvalidReason(req.Client, model.Provider(accProvider), model.AccountKind(accKind)); reason != "" {
		switch reason {
		case "provider_mismatch":
			writeError(w, http.StatusBadRequest, "provider_mismatch",
				fmt.Sprintf("账号厂商不匹配：%s 仅支持 %s 账号，不能指定给 %s 账号",
					clientDisplayName(req.Client), providerDisplayName(req.Client.Provider()), providerDisplayName(model.Provider(accProvider))))
		case "api_not_supported":
			writeError(w, http.StatusBadRequest, "provider_mismatch",
				fmt.Sprintf("%s 不支持 API 类型账号，请选择 %s 登录账号",
					clientDisplayName(req.Client), providerDisplayName(req.Client.Provider())))
		default:
			writeError(w, http.StatusBadRequest, "provider_mismatch", "账号与所选客户端不匹配")
		}
		return
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "开启事务失败")
		return
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		INSERT INTO account_assignments (user_id, host_id, client, valid_from, valid_to, account_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, userID, req.HostID, string(req.Client), req.ValidFrom, req.ValidTo, req.AccountID, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "保存归属规则失败")
		return
	}
	assignID, _ := res.LastInsertId()

	// 作用于 account_confidence = 'unknown' 的事件，以及因存量厂商/类型错配已失效的 manual 事件（按 unknown 处理，可重新指定）。
	upd, err := tx.ExecContext(ctx, `
		UPDATE events
		SET account_id = ?, account_confidence = 'manual'
		WHERE user_id = ? AND host_id = ? AND client = ?
			AND effective_ts >= ? AND effective_ts < ?
			AND (
				account_confidence = 'unknown'
				OR (
					account_confidence = 'manual'
					AND (
						account_id IS NULL
						OR NOT EXISTS (
							SELECT 1 FROM accounts a
							WHERE a.id = events.account_id
								AND `+poolread.ClientAccountMatchSQL("events.client", "a.provider", "a.kind")+`
						)
					)
				)
			)
	`, req.AccountID, userID, req.HostID, string(req.Client), req.ValidFrom, req.ValidTo)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新未知用量失败")
		return
	}
	updatedEvents, _ := upd.RowsAffected()

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}

	s.cycleCache.Invalidate("user", userID)
	s.sse.Publish(SSEEvent{Scope: "user", ID: userID, Reason: "assignment", TS: now})
	if updatedEvents > 0 {
		if pids, err := s.poolRead.AffectedPoolsForRange(ctx, userID, req.AccountID, req.ValidFrom, req.ValidTo); err == nil {
			for _, pid := range pids {
				s.cycleCache.Invalidate("pool", pid)
				s.sse.Publish(SSEEvent{Scope: "pool", ID: pid, Reason: "assignment", TS: now})
			}
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"assignment": map[string]any{
			"id":            assignID,
			"host_id":       req.HostID,
			"client":        req.Client,
			"valid_from":    req.ValidFrom,
			"valid_to":      req.ValidTo,
			"account_id":    req.AccountID,
			"account_key":   accKey,
			"account_label": accLabel,
			"provider":      accProvider,
			"kind":          accKind,
			"created_at":    now,
			"valid":         true,
		},
		"updated_events": updatedEvents,
	})
}

func (s *Server) handleDeleteAssignment(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	aid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || aid <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "无效的规则 ID")
		return
	}
	ctx := r.Context()
	now := s.now().UnixMilli()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "开启事务失败")
		return
	}
	defer tx.Rollback()

	var hostID, client string
	var vf, vt, accID int64
	err = tx.QueryRowContext(ctx, `
		SELECT host_id, client, valid_from, valid_to, account_id
		FROM account_assignments
		WHERE id = ? AND user_id = ?
	`, aid, userID).Scan(&hostID, &client, &vf, &vt, &accID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "归属规则不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询归属规则失败")
		return
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM account_assignments WHERE id = ?`, aid); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "删除归属规则失败")
		return
	}
	// 将不再命中任何其他有效手动规则的 manual 事件还原为 unknown（不动已提升为 inferred/exact 的事件）。
	_, err = tx.ExecContext(ctx, `
		UPDATE events
		SET account_id = NULL, account_confidence = 'unknown'
		WHERE user_id = ? AND host_id = ? AND client = ?
			AND account_id = ? AND account_confidence = 'manual'
			AND effective_ts >= ? AND effective_ts < ?
			AND NOT EXISTS (
				SELECT 1 FROM account_assignments aa
				JOIN accounts a ON a.id = aa.account_id
				WHERE aa.user_id = events.user_id
					AND aa.host_id = events.host_id
					AND aa.client = events.client
					AND events.effective_ts >= aa.valid_from
					AND events.effective_ts < aa.valid_to
					AND `+poolread.ClientAccountMatchSQL("aa.client", "a.provider", "a.kind")+`
			)
	`, userID, hostID, client, accID, vf, vt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "还原事件归属失败")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}

	s.cycleCache.Invalidate("user", userID)
	s.sse.Publish(SSEEvent{Scope: "user", ID: userID, Reason: "assignment", TS: now})
	if pids, err := s.poolRead.AffectedPoolsForRange(ctx, userID, accID, vf, vt); err == nil {
		for _, pid := range pids {
			s.cycleCache.Invalidate("pool", pid)
			s.sse.Publish(SSEEvent{Scope: "pool", ID: pid, Reason: "assignment", TS: now})
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListMePools(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	rows, err := s.readDB.QueryContext(r.Context(), `
		SELECT pm.pool_id, p.name, p.provider, p.quota_tier, p.owner_user_id, pm.nickname, pm.joined_at, pm.left_at,
			(SELECT COUNT(*) FROM shares s WHERE s.pool_id = pm.pool_id AND s.user_id = pm.user_id AND s.valid_to IS NULL)
		FROM pool_members pm
		JOIN pools p ON p.id = pm.pool_id
		WHERE pm.user_id = ? AND p.disabled_at IS NULL
		ORDER BY pm.left_at IS NOT NULL ASC, pm.joined_at DESC
	`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询已加入拼车池失败")
		return
	}
	defer rows.Close()

	type item struct {
		PoolID           string  `json:"pool_id"`
		PoolName         string  `json:"pool_name"`
		Provider         string  `json:"provider"`
		QuotaTier        string  `json:"quota_tier"`
		QuotaTierLabel   string  `json:"quota_tier_label"`
		OwnerUserID      *string `json:"owner_user_id"`
		IsOwner          bool    `json:"is_owner"`
		Nickname         string  `json:"nickname"`
		JoinedAt         int64   `json:"joined_at"`
		LeftAt           *int64  `json:"left_at"`
		Active           bool    `json:"active"`
		ActiveShareCount int     `json:"active_share_count"`
	}
	out := make([]item, 0)
	for rows.Next() {
		var it item
		var ownerID sql.NullString
		var left sql.NullInt64
		if err := rows.Scan(&it.PoolID, &it.PoolName, &it.Provider, &it.QuotaTier, &ownerID, &it.Nickname, &it.JoinedAt, &left, &it.ActiveShareCount); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描拼车池列表失败")
			return
		}
		if it.QuotaTier != "" {
			if spec, ok := pricing.LookupQuotaTier(it.QuotaTier); ok {
				it.QuotaTierLabel = spec.Label
			}
		}
		if ownerID.Valid {
			v := ownerID.String
			it.OwnerUserID = &v
			it.IsOwner = v == userID
		}
		if left.Valid {
			v := left.Int64
			it.LeftAt = &v
		} else {
			it.Active = true
		}
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"pools": out})
}

func (s *Server) handleJoinPool(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	ip := s.clientIP(r)
	if allowed, retry := s.limiter.AllowAuth(ip); !allowed {
		writeRateLimited(w, retry, "鉴权失败次数过多，请稍后重试")
		return
	}

	var req struct {
		PoolKey  string `json:"pool_key"`
		Nickname string `json:"nickname"`
	}
	if err := decodeJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	nick, valid := cleanText(req.Nickname, maxTextRunes)
	if !valid || nick == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "昵称必填且不得超过 64 个字符")
		return
	}
	norm, normErr := model.NormalizeKey(req.PoolKey)
	if normErr != nil {
		s.limiter.RecordAuthFailure(ip)
		writeError(w, http.StatusUnauthorized, "unauthorized", "拼车 KEY 无效")
		return
	}

	ctx := r.Context()
	var poolID, poolName string
	var disabled sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT id, name, disabled_at FROM pools WHERE key_hash = ?`, HashSecret(norm)).
		Scan(&poolID, &poolName, &disabled)
	if errors.Is(err, sql.ErrNoRows) {
		s.limiter.RecordAuthFailure(ip)
		writeError(w, http.StatusUnauthorized, "unauthorized", "拼车 KEY 无效")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池失败")
		return
	}
	if disabled.Valid {
		writeError(w, http.StatusForbidden, "disabled", "该拼车池已被站点管理员停用")
		return
	}

	now := s.now().UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "开启事务失败")
		return
	}
	defer tx.Rollback()

	// 检查昵称是否已被其他成员占用。
	var otherUser string
	err = tx.QueryRowContext(ctx, `
		SELECT user_id FROM pool_members WHERE pool_id = ? AND lower(nickname) = lower(?) AND user_id != ?
	`, poolID, nick, userID).Scan(&otherUser)
	if err == nil {
		writeError(w, http.StatusConflict, "conflict", "该昵称在池内已被使用")
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "internal_error", "检查昵称冲突失败")
		return
	}

	var exLeft sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT left_at FROM pool_members WHERE pool_id = ? AND user_id = ?`, poolID, userID).Scan(&exLeft)
	if err == nil {
		if !exLeft.Valid {
			writeError(w, http.StatusConflict, "conflict", "已在该拼车池中")
			return
		}
		// 曾经退出，重新加入。
		if _, err := tx.ExecContext(ctx, `
			UPDATE pool_members SET nickname = ?, joined_at = ?, left_at = NULL WHERE pool_id = ? AND user_id = ?
		`, nick, now, poolID, userID); err != nil {
			writeError(w, http.StatusConflict, "conflict", "加入拼车池失败（可能存在昵称冲突）")
			return
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO pool_members (pool_id, user_id, nickname, joined_at) VALUES (?, ?, ?, ?)
		`, poolID, userID, nick, now); err != nil {
			writeError(w, http.StatusConflict, "conflict", "加入拼车池失败（可能存在昵称冲突）")
			return
		}
	} else {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询成员状态失败")
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}

	s.cycleCache.Invalidate("pool", poolID)
	s.sse.Publish(SSEEvent{Scope: "user", ID: userID, Reason: "member", TS: now})
	s.sse.Publish(SSEEvent{Scope: "pool", ID: poolID, Reason: "member", TS: now})

	writeJSON(w, http.StatusCreated, map[string]any{
		"pool_id":   poolID,
		"pool_name": poolName,
		"nickname":  nick,
		"joined_at": now,
	})
}

func (s *Server) leaveOrRemoveMember(ctx context.Context, poolID, userID string) (bool, error) {
	now := s.now().UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		UPDATE pool_members SET left_at = ? WHERE pool_id = ? AND user_id = ? AND left_at IS NULL
	`, now, poolID, userID)
	if err != nil {
		return false, err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return false, nil
	}
	// 退出或被移出时结束全部进行中的共享，历史保留。
	if _, err := tx.ExecContext(ctx, `
		UPDATE shares SET valid_to = ? WHERE pool_id = ? AND user_id = ? AND valid_to IS NULL
	`, now, poolID, userID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	s.cycleCache.Invalidate("pool", poolID)
	s.cycleCache.Invalidate("user", userID)
	s.sse.Publish(SSEEvent{Scope: "user", ID: userID, Reason: "member", TS: now})
	s.sse.Publish(SSEEvent{Scope: "pool", ID: poolID, Reason: "member", TS: now})
	return true, nil
}

func (s *Server) handleLeavePool(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	poolID := r.PathValue("pool_id")
	var ownerID sql.NullString
	err := s.readDB.QueryRowContext(r.Context(), `SELECT owner_user_id FROM pools WHERE id = ?`, poolID).Scan(&ownerID)
	if err == nil && ownerID.Valid && ownerID.String == userID {
		writeError(w, http.StatusConflict, "conflict", "池管理员不能退出，如需解散请销毁拼车池")
		return
	}
	removed, err := s.leaveOrRemoveMember(r.Context(), poolID, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "退出拼车池失败")
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, "not_found", "未在该拼车池中")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListMeShares(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	conds := []string{"s.user_id = ?"}
	args := []any{userID}
	if pid := strings.TrimSpace(r.URL.Query().Get("pool_id")); pid != "" {
		conds = append(conds, "s.pool_id = ?")
		args = append(args, pid)
	}
	if aid := parseInt64Query(r, "account_id"); aid > 0 {
		conds = append(conds, "s.account_id = ?")
		args = append(args, aid)
	}
	if r.URL.Query().Get("active_only") == "true" {
		conds = append(conds, "s.valid_to IS NULL")
	}

	rows, err := s.readDB.QueryContext(r.Context(), `
		SELECT s.id, s.pool_id, p.name, s.account_id, a.account_key, a.label, a.provider, a.kind,
			s.created_at, s.valid_from, s.valid_to, s.start_resolved
		FROM shares s
		JOIN pools p ON p.id = s.pool_id
		JOIN accounts a ON a.id = s.account_id
		WHERE `+strings.Join(conds, " AND ")+`
		ORDER BY s.created_at DESC, s.id DESC
	`, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询共享记录失败")
		return
	}
	defer rows.Close()

	type item struct {
		ID            int64  `json:"id"`
		PoolID        string `json:"pool_id"`
		PoolName      string `json:"pool_name"`
		AccountID     int64  `json:"account_id"`
		AccountKey    string `json:"account_key"`
		AccountLabel  string `json:"account_label"`
		Provider      string `json:"provider"`
		Kind          string `json:"kind"`
		CreatedAt     int64  `json:"created_at"`
		ValidFrom     int64  `json:"valid_from"`
		ValidTo       *int64 `json:"valid_to"`
		Active        bool   `json:"active"`
		StartResolved bool   `json:"start_resolved"`
	}
	out := make([]item, 0)
	for rows.Next() {
		var it item
		var vt sql.NullInt64
		var res int
		if err := rows.Scan(&it.ID, &it.PoolID, &it.PoolName, &it.AccountID, &it.AccountKey, &it.AccountLabel, &it.Provider, &it.Kind,
			&it.CreatedAt, &it.ValidFrom, &vt, &res); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描共享记录失败")
			return
		}
		if vt.Valid {
			v := vt.Int64
			it.ValidTo = &v
		} else {
			it.Active = true
		}
		it.StartResolved = res != 0
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": out})
}

func (s *Server) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	var req struct {
		PoolID    string `json:"pool_id"`
		AccountID int64  `json:"account_id"`
	}
	if err := decodeJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	if req.PoolID == "" || req.AccountID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "缺少 pool_id 或 account_id")
		return
	}

	ctx := r.Context()
	now := s.now().UnixMilli()

	// 1. 必须是该池的活跃成员且池未停用。
	var poolName, poolProvider string
	var poolDisabled sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT p.name, p.provider, p.disabled_at
		FROM pool_members pm
		JOIN pools p ON p.id = pm.pool_id
		WHERE pm.pool_id = ? AND pm.user_id = ? AND pm.left_at IS NULL
	`, req.PoolID, userID).Scan(&poolName, &poolProvider, &poolDisabled)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusForbidden, "forbidden", "尚未加入该拼车池")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "校验成员关系失败")
		return
	}
	if poolDisabled.Valid {
		writeError(w, http.StatusForbidden, "disabled", "该拼车池已被站点管理员停用")
		return
	}

	// 2. 账号必须属于本人，且必须为与池同厂商的登录账号。
	var accKey, accProvider, accKind, accLabel string
	err = s.db.QueryRowContext(ctx, `
		SELECT account_key, provider, kind, label FROM accounts WHERE id = ? AND user_id = ?
	`, req.AccountID, userID).Scan(&accKey, &accProvider, &accKind, &accLabel)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "账号不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询账号失败")
		return
	}
	if model.AccountKind(accKind) != model.AccountLogin {
		writeError(w, http.StatusBadRequest, "bad_request", "只允许共享登录账号，API KEY 账号不能共享进拼车池")
		return
	}
	if poolProvider == "" || accProvider != poolProvider {
		writeError(w, http.StatusBadRequest, "provider_mismatch",
			fmt.Sprintf("该拼车池仅接受 %s 登录账号，当前账号为 %s",
				providerDisplayName(model.Provider(poolProvider)), providerDisplayName(model.Provider(accProvider))))
		return
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "开启事务失败")
		return
	}
	defer tx.Rollback()

	// 3. 一个账号同一时间最多共享给一个拼车池（共登时，多人把同一账号共享给同一个池不受影响）。
	var existingPoolID string
	if err := tx.QueryRowContext(ctx, `
		SELECT s.pool_id
		FROM shares s
		JOIN pools p ON p.id = s.pool_id
		WHERE s.user_id = ? AND s.account_id = ? AND s.valid_to IS NULL AND p.disabled_at IS NULL
		LIMIT 1
	`, userID, req.AccountID).Scan(&existingPoolID); err == nil {
		if existingPoolID == req.PoolID {
			writeError(w, http.StatusConflict, "conflict", "该账号已共享到此拼车池")
		} else {
			writeError(w, http.StatusConflict, "conflict", "该账号已共享到其他拼车池，同一时间最多共享给一个拼车池")
		}
		return
	}
	var otherPoolID string
	if err := tx.QueryRowContext(ctx, `
		SELECT s.pool_id
		FROM shares s
		JOIN accounts a ON a.id = s.account_id
		JOIN pools p ON p.id = s.pool_id
		WHERE a.account_key = ? AND s.pool_id != ? AND s.valid_to IS NULL AND p.disabled_at IS NULL
		LIMIT 1
	`, accKey, req.PoolID).Scan(&otherPoolID); err == nil {
		writeError(w, http.StatusConflict, "conflict", "该账号已在其他拼车池中共享，同一时间最多共享给一个拼车池")
		return
	}

	// 4. 计算共享起点：
	//    取该账号自身及本拼车池（经 shares 过滤）各 7d 池包含 now 的当前周期的最早起点；
	//    尚无 7d 观测时取 now 且 start_resolved = 0（24h 内收到自身或同池 7d 观测时前移）。
	validFrom := now
	startResolved := 1
	earliest, found, err := findCurrent7dStartTx(ctx, tx, userID, req.AccountID, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "计算 7d 周期起点失败")
		return
	}
	poolEarliest, poolFound, err := s.findPool7dStart(ctx, req.PoolID, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "计算拼车池 7d 周期起点失败")
		return
	}
	if poolFound && (!found || poolEarliest < earliest) {
		earliest = poolEarliest
		found = true
	}
	if found {
		validFrom = earliest
		startResolved = 1
	} else {
		validFrom = now
		startResolved = 0
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO shares (pool_id, user_id, account_id, created_at, valid_from, valid_to, start_resolved)
		VALUES (?, ?, ?, ?, ?, NULL, ?)
	`, req.PoolID, userID, req.AccountID, now, validFrom, startResolved)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			writeError(w, http.StatusConflict, "conflict", "该账号已共享到其他拼车池，同一时间最多共享给一个拼车池")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", "创建共享记录失败")
		return
	}
	shareID, _ := res.LastInsertId()

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}

	s.cycleCache.Invalidate("pool", req.PoolID)
	s.cycleCache.Invalidate("user", userID)
	s.sse.Publish(SSEEvent{Scope: "user", ID: userID, Reason: "share", TS: now})
	s.sse.Publish(SSEEvent{Scope: "pool", ID: req.PoolID, Reason: "share", TS: now})

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":             shareID,
		"pool_id":        req.PoolID,
		"pool_name":      poolName,
		"account_id":     req.AccountID,
		"account_key":    accKey,
		"account_label":  accLabel,
		"provider":       accProvider,
		"kind":           accKind,
		"created_at":     now,
		"valid_from":     validFrom,
		"valid_to":       nil,
		"active":         true,
		"start_resolved": startResolved != 0,
	})
}

func findCurrent7dStartTx(ctx context.Context, tx *sql.Tx, userID string, accountID, now int64) (int64, bool, error) {
	// 排除 used_fraction <= 0 的滑动 reset 观测，防止把共享起点算早、多共享历史数据。
	rows, err := tx.QueryContext(ctx, `
		SELECT quota_pool, reset_at, window_minutes, effective_observed_at
		FROM quota_observations
		WHERE user_id = ? AND account_id = ? AND disabled = 0 AND used_fraction > 0 AND reset_at > ?
	`, userID, accountID, now)
	if err != nil {
		return 0, false, err
	}
	defer rows.Close()

	var earliest int64
	found := false
	for rows.Next() {
		var qpool string
		var resetAt, effObs int64
		var winMin int
		if err := rows.Scan(&qpool, &resetAt, &winMin, &effObs); err != nil {
			return 0, false, err
		}
		if resetAt <= effObs {
			continue
		}
		winMs, is7d := is7dWindow(winMin, qpool)
		if !is7d {
			continue
		}
		start := resetAt - winMs
		if start <= now && now < resetAt {
			if !found || start < earliest {
				earliest = start
				found = true
			}
		}
	}
	return earliest, found, rows.Err()
}

func (s *Server) handleStopShare(w http.ResponseWriter, r *http.Request) {
	userID, _, ok := s.authPersonal(w, r)
	if !ok {
		return
	}
	sid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || sid <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "无效的共享 ID")
		return
	}
	ctx := r.Context()
	now := s.now().UnixMilli()

	var poolID, poolName, accKey, accLabel, accProvider, accKind string
	var accID, createdAt, validFrom int64
	var validTo sql.NullInt64
	var resolved int
	err = s.db.QueryRowContext(ctx, `
		SELECT s.pool_id, p.name, s.account_id, a.account_key, a.label, a.provider, a.kind,
			s.created_at, s.valid_from, s.valid_to, s.start_resolved
		FROM shares s
		JOIN pools p ON p.id = s.pool_id
		JOIN accounts a ON a.id = s.account_id
		WHERE s.id = ? AND s.user_id = ?
	`, sid, userID).Scan(&poolID, &poolName, &accID, &accKey, &accLabel, &accProvider, &accKind, &createdAt, &validFrom, &validTo, &resolved)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "共享记录不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询共享记录失败")
		return
	}
	if validTo.Valid {
		writeError(w, http.StatusConflict, "conflict", "该共享已停止")
		return
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE shares SET valid_to = ? WHERE id = ?`, now, sid); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "停止共享失败")
		return
	}

	s.cycleCache.Invalidate("pool", poolID)
	s.cycleCache.Invalidate("user", userID)
	s.sse.Publish(SSEEvent{Scope: "user", ID: userID, Reason: "share", TS: now})
	s.sse.Publish(SSEEvent{Scope: "pool", ID: poolID, Reason: "share", TS: now})

	writeJSON(w, http.StatusOK, map[string]any{
		"id":             sid,
		"pool_id":        poolID,
		"pool_name":      poolName,
		"account_id":     accID,
		"account_key":    accKey,
		"account_label":  accLabel,
		"provider":       accProvider,
		"kind":           accKind,
		"created_at":     createdAt,
		"valid_from":     validFrom,
		"valid_to":       now,
		"active":         false,
		"start_resolved": resolved != 0,
	})
}
