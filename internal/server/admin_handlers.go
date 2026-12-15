package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"tokshare/internal/pricing"
	"tokshare/internal/server/poolread"
)

const placeholderSPAHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>tokshare</title>
</head>
<body>
  <h1>tokshare</h1>
  <p>Web 前端构建产物尚未放入 web/dist，API 服务已就绪。</p>
</body>
</html>
`

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "ok",
		"server_time":   s.now().UnixMilli(),
		"self_register": s.cfgMgr.Current().SelfRegister,
	})
}

func (s *Server) handlePublicPrices(w http.ResponseWriter, r *http.Request) {
	cat, overrides, err := s.pricingCatalog(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"prices":    cat.Entries(),
		"overrides": overrides,
	})
}

func (s *Server) handlePublicQuotaRefs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, pricing.DefaultQuotaRefs())
}

// --- SSE ---

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	kind, subjectID, _, found := s.lookupSession(ctx, r, cookieSession)
	if !found || kind != "user" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "需要登录会话")
		return
	}

	reqPoolID := strings.TrimSpace(r.URL.Query().Get("pool_id"))
	var scope, id string

	var disabled sql.NullInt64
	if err := s.readDB.QueryRowContext(ctx, `SELECT disabled_at FROM users WHERE id = ?`, subjectID).Scan(&disabled); err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "会话无效")
		return
	}
	if disabled.Valid {
		writeError(w, http.StatusForbidden, "disabled", "该个人空间已被站点管理员停用")
		return
	}
	if reqPoolID != "" {
		var poolDisabled sql.NullInt64
		err := s.readDB.QueryRowContext(ctx, `
			SELECT p.disabled_at
			FROM pool_members pm
			JOIN pools p ON p.id = pm.pool_id
			WHERE pm.pool_id = ? AND pm.user_id = ? AND pm.left_at IS NULL
		`, reqPoolID, subjectID).Scan(&poolDisabled)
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
		scope, id = "pool", reqPoolID
	} else {
		scope, id = "user", subjectID
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "internal_error", "不支持流式响应")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, cancel := s.sse.Subscribe(scope, id)
	defer cancel()

	readyPayload, _ := json.Marshal(map[string]any{
		"scope": scope,
		"id":    id,
		"ts":    s.now().UnixMilli(),
	})
	_, _ = fmt.Fprintf(w, "event: ready\ndata: %s\n\n", readyPayload)
	flusher.Flush()

	ticker := time.NewTicker(s.sseKeepalive)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-ch:
			b, _ := json.Marshal(ev)
			_, _ = fmt.Fprintf(w, "event: changed\ndata: %s\n\n", b)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

// --- 站点管理 ---

func (s *Server) handleSiteAdminLogin(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r, false) {
		return
	}
	ip := s.clientIP(r)
	if allowed, retry := s.limiter.AllowAuth(ip); !allowed {
		writeRateLimited(w, retry, "鉴权失败次数过多，请稍后重试")
		return
	}
	hash := s.cfgMgr.Current().AdminPasswordHash
	if hash == "" {
		writeError(w, http.StatusForbidden, "forbidden", "站点管理员登录未启用")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req, 4<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	if !VerifyAdminPassword(hash, req.Password) {
		s.limiter.RecordAuthFailure(ip)
		writeError(w, http.StatusUnauthorized, "unauthorized", "管理员密码错误")
		return
	}
	tok, err := s.createSession(r.Context(), "site_admin", "site_admin", adminCookieTTL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "创建管理员会话失败")
		return
	}
	setSessionCookie(w, r, s.cfgMgr.Current().TrustedProxies, cookieSiteAdmin, tok, int(adminCookieTTL.Seconds()))
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true})
}

func (s *Server) handleSiteAdminSession(w http.ResponseWriter, r *http.Request) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true})
}

func (s *Server) handleSiteAdminLogout(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r, true) {
		return
	}
	if _, _, th, found := s.lookupSession(r.Context(), r, cookieSiteAdmin); found {
		_, _ = s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE token_hash = ?`, th)
	}
	clearSessionCookie(w, r, s.cfgMgr.Current().TrustedProxies, cookieSiteAdmin)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSiteAdminOverview(w http.ResponseWriter, r *http.Request) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	ctx := r.Context()
	var usersTotal, usersDisabled, poolsTotal, poolsDisabled, hostsTotal, eventsTotal int64
	_ = s.readDB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN disabled_at IS NOT NULL THEN 1 ELSE 0 END), 0) FROM users`).Scan(&usersTotal, &usersDisabled)
	_ = s.readDB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN disabled_at IS NOT NULL THEN 1 ELSE 0 END), 0) FROM pools`).Scan(&poolsTotal, &poolsDisabled)
	_ = s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM hosts`).Scan(&hostsTotal)
	_ = s.readDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE deleted = 0`).Scan(&eventsTotal)
	writeJSON(w, http.StatusOK, map[string]any{
		"users_total":    usersTotal,
		"users_disabled": usersDisabled,
		"pools_total":    poolsTotal,
		"pools_disabled": poolsDisabled,
		"hosts_total":    hostsTotal,
		"events_total":   eventsTotal,
		"self_register":  s.cfgMgr.Current().SelfRegister,
	})
}

func (s *Server) handleSiteAdminGetSettings(w http.ResponseWriter, r *http.Request) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"self_register": s.cfgMgr.Current().SelfRegister})
}

func (s *Server) handleSiteAdminPatchSettings(w http.ResponseWriter, r *http.Request) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	var req struct {
		SelfRegister *bool `json:"self_register"`
	}
	if err := decodeJSON(r, &req, 4<<10); err != nil || req.SelfRegister == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "缺少 self_register 布尔字段")
		return
	}
	if err := s.cfgMgr.UpdateSelfRegister(*req.SelfRegister); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新站点配置失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"self_register": s.cfgMgr.Current().SelfRegister})
}

func (s *Server) handleSiteAdminListUsers(w http.ResponseWriter, r *http.Request) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	rows, err := s.readDB.QueryContext(r.Context(), `
		SELECT u.id, u.username, u.name, u.created_at, u.disabled_at,
			(SELECT COUNT(*) FROM hosts h WHERE h.user_id = u.id),
			(SELECT COUNT(*) FROM events e WHERE e.user_id = u.id AND e.deleted = 0)
		FROM users u
		ORDER BY u.created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询个人空间列表失败")
		return
	}
	defer rows.Close()
	type item struct {
		ID         string  `json:"id"`
		Username   *string `json:"username"`
		Name       string  `json:"name"`
		CreatedAt  int64   `json:"created_at"`
		DisabledAt *int64  `json:"disabled_at"`
		HostCount  int64   `json:"host_count"`
		EventCount int64   `json:"event_count"`
	}
	out := make([]item, 0)
	for rows.Next() {
		var it item
		var uname sql.NullString
		var dis sql.NullInt64
		if err := rows.Scan(&it.ID, &uname, &it.Name, &it.CreatedAt, &dis, &it.HostCount, &it.EventCount); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描空间列表失败")
			return
		}
		if uname.Valid {
			v := uname.String
			it.Username = &v
		}
		if dis.Valid {
			v := dis.Int64
			it.DisabledAt = &v
		}
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out})
}

func (s *Server) setUserDisabled(w http.ResponseWriter, r *http.Request, disable bool) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	uid := r.PathValue("id")
	var val any
	if disable {
		val = s.now().UnixMilli()
	}
	res, err := s.db.ExecContext(r.Context(), `UPDATE users SET disabled_at = ? WHERE id = ?`, val, uid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新空间状态失败")
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		writeError(w, http.StatusNotFound, "not_found", "个人空间不存在")
		return
	}
	if disable {
		_, _ = s.db.ExecContext(r.Context(), `DELETE FROM sessions WHERE kind = 'user' AND subject_id = ?`, uid)
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": uid, "disabled": disable, "disabled_at": val})
}

func (s *Server) handleSiteAdminDisableUser(w http.ResponseWriter, r *http.Request) {
	s.setUserDisabled(w, r, true)
}

func (s *Server) handleSiteAdminEnableUser(w http.ResponseWriter, r *http.Request) {
	s.setUserDisabled(w, r, false)
}

func (s *Server) handleSiteAdminListPools(w http.ResponseWriter, r *http.Request) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	rows, err := s.readDB.QueryContext(r.Context(), `
		SELECT p.id, p.name, p.provider, p.quota_tier, p.owner_user_id, p.created_at, p.disabled_at,
			(SELECT COUNT(*) FROM pool_members pm WHERE pm.pool_id = p.id AND pm.left_at IS NULL)
		FROM pools p
		ORDER BY p.created_at DESC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池列表失败")
		return
	}
	defer rows.Close()
	type item struct {
		ID          string  `json:"id"`
		Name        string  `json:"name"`
		Provider    string  `json:"provider"`
		QuotaTier   string  `json:"quota_tier"`
		OwnerUserID *string `json:"owner_user_id"`
		CreatedAt   int64   `json:"created_at"`
		DisabledAt  *int64  `json:"disabled_at"`
		MemberCount int64   `json:"member_count"`
	}
	out := make([]item, 0)
	for rows.Next() {
		var it item
		var ownerID sql.NullString
		var dis sql.NullInt64
		if err := rows.Scan(&it.ID, &it.Name, &it.Provider, &it.QuotaTier, &ownerID, &it.CreatedAt, &dis, &it.MemberCount); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描拼车池列表失败")
			return
		}
		if ownerID.Valid {
			v := ownerID.String
			it.OwnerUserID = &v
		}
		if dis.Valid {
			v := dis.Int64
			it.DisabledAt = &v
		}
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"pools": out})
}

func (s *Server) setPoolDisabled(w http.ResponseWriter, r *http.Request, disable bool) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	pid := r.PathValue("id")
	var val any
	if disable {
		val = s.now().UnixMilli()
	}
	res, err := s.db.ExecContext(r.Context(), `UPDATE pools SET disabled_at = ? WHERE id = ?`, val, pid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新拼车池状态失败")
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		writeError(w, http.StatusNotFound, "not_found", "拼车池不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": pid, "disabled": disable, "disabled_at": val})
}

func (s *Server) handleSiteAdminDisablePool(w http.ResponseWriter, r *http.Request) {
	s.setPoolDisabled(w, r, true)
}

func (s *Server) handleSiteAdminEnablePool(w http.ResponseWriter, r *http.Request) {
	s.setPoolDisabled(w, r, false)
}

func (s *Server) handleSiteAdminListPrices(w http.ResponseWriter, r *http.Request) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	cat, overrides, err := s.pricingCatalog(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
		return
	}
	rows, err := s.readDB.QueryContext(r.Context(), `SELECT model, COUNT(*), MAX(ts) FROM events WHERE deleted = 0 GROUP BY model ORDER BY COUNT(*) DESC, model`)
	if err != nil {
		writeError(w, 500, "internal_error", "读取未定价模型失败")
		return
	}
	defer rows.Close()
	type missingPrice struct {
		Model  string `json:"model"`
		Events int64  `json:"events"`
	}
	missing := []missingPrice{}
	for rows.Next() {
		var item missingPrice
		var latest int64
		if err := rows.Scan(&item.Model, &item.Events, &latest); err != nil {
			writeError(w, 500, "internal_error", "读取未定价模型失败")
			return
		}
		if _, found, _ := cat.Lookup(item.Model, latest); !found {
			missing = append(missing, item)
		}
	}
	if rows.Err() != nil {
		writeError(w, 500, "internal_error", "读取未定价模型失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"prices":   overrides,
		"builtin":  pricing.Default().Entries(),
		"unpriced": missing,
	})
}

type pricePayload struct {
	ModelPattern         string  `json:"model_pattern"`
	Provider             string  `json:"provider"`
	EffectiveFrom        int64   `json:"effective_from"`
	InputPerMTok         float64 `json:"input_per_mtok"`
	CacheReadPerMTok     float64 `json:"cache_read_per_mtok"`
	CacheWrite5mPerMTok  float64 `json:"cache_write_5m_per_mtok"`
	CacheWrite1hPerMTok  float64 `json:"cache_write_1h_per_mtok"`
	OutputPerMTok        float64 `json:"output_per_mtok"`
	LongContextThreshold int64   `json:"long_context_threshold"`
	LongInputPerMTok     float64 `json:"long_input_per_mtok"`
	LongCacheReadPerMTok float64 `json:"long_cache_read_per_mtok"`
	LongCacheW5mPerMTok  float64 `json:"long_cache_write_5m_per_mtok"`
	LongCacheW1hPerMTok  float64 `json:"long_cache_write_1h_per_mtok"`
	LongOutputPerMTok    float64 `json:"long_output_per_mtok"`
	SourceURL            string  `json:"source_url"`
	Note                 string  `json:"note"`
}

func (p *pricePayload) validate() bool {
	p.ModelPattern = strings.TrimSpace(p.ModelPattern)
	p.Provider = strings.TrimSpace(p.Provider)
	p.SourceURL = strings.TrimSpace(p.SourceURL)
	p.Note = strings.TrimSpace(p.Note)
	if p.ModelPattern == "" || len(p.ModelPattern) > 128 || len(p.SourceURL) > 512 || len(p.Provider) > 32 || len(p.Note) > 256 {
		return false
	}
	if p.InputPerMTok < 0 || p.CacheReadPerMTok < 0 || p.CacheWrite5mPerMTok < 0 ||
		p.CacheWrite1hPerMTok < 0 || p.OutputPerMTok < 0 || p.LongContextThreshold < 0 ||
		p.LongInputPerMTok < 0 || p.LongCacheReadPerMTok < 0 || p.LongCacheW5mPerMTok < 0 ||
		p.LongCacheW1hPerMTok < 0 || p.LongOutputPerMTok < 0 {
		return false
	}
	return true
}

func (s *Server) handleSiteAdminCreatePrice(w http.ResponseWriter, r *http.Request) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	var req pricePayload
	if err := decodeJSON(r, &req, 32<<10); err != nil || !req.validate() {
		writeError(w, http.StatusBadRequest, "bad_request", "价格规则参数无效")
		return
	}
	now := s.now().UnixMilli()
	res, err := s.db.ExecContext(r.Context(), `
		INSERT INTO prices (
			model_pattern, provider, effective_from,
			input_per_mtok, cache_read_per_mtok, cache_write_5m_per_mtok, cache_write_1h_per_mtok, output_per_mtok,
			long_context_threshold, long_input_per_mtok, long_cache_read_per_mtok,
			long_cache_write_5m_per_mtok, long_cache_write_1h_per_mtok, long_output_per_mtok,
			source_url, note, scope, pool_id, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'site', NULL, ?)
	`, req.ModelPattern, req.Provider, req.EffectiveFrom,
		req.InputPerMTok, req.CacheReadPerMTok, req.CacheWrite5mPerMTok, req.CacheWrite1hPerMTok, req.OutputPerMTok,
		req.LongContextThreshold, req.LongInputPerMTok, req.LongCacheReadPerMTok,
		req.LongCacheW5mPerMTok, req.LongCacheW1hPerMTok, req.LongOutputPerMTok,
		req.SourceURL, req.Note, now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "创建价格规则失败")
		return
	}
	id, _ := res.LastInsertId()
	s.invalidatePrices()
	writeJSON(w, http.StatusCreated, PriceRule{
		ID:                   id,
		ModelPattern:         req.ModelPattern,
		Provider:             req.Provider,
		EffectiveFrom:        req.EffectiveFrom,
		InputPerMTok:         req.InputPerMTok,
		CacheReadPerMTok:     req.CacheReadPerMTok,
		CacheWrite5mPerMTok:  req.CacheWrite5mPerMTok,
		CacheWrite1hPerMTok:  req.CacheWrite1hPerMTok,
		OutputPerMTok:        req.OutputPerMTok,
		LongContextThreshold: req.LongContextThreshold,
		LongInputPerMTok:     req.LongInputPerMTok,
		LongCacheReadPerMTok: req.LongCacheReadPerMTok,
		LongCacheW5mPerMTok:  req.LongCacheW5mPerMTok,
		LongCacheW1hPerMTok:  req.LongCacheW1hPerMTok,
		LongOutputPerMTok:    req.LongOutputPerMTok,
		SourceURL:            req.SourceURL,
		Note:                 req.Note,
		Scope:                "site",
		UpdatedAt:            now,
	})
}

func (s *Server) handleSiteAdminUpdatePrice(w http.ResponseWriter, r *http.Request) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "无效的价格规则 ID")
		return
	}
	var req pricePayload
	if err := decodeJSON(r, &req, 32<<10); err != nil || !req.validate() {
		writeError(w, http.StatusBadRequest, "bad_request", "价格规则参数无效")
		return
	}
	now := s.now().UnixMilli()
	res, err := s.db.ExecContext(r.Context(), `
		UPDATE prices SET
			model_pattern = ?, provider = ?, effective_from = ?,
			input_per_mtok = ?, cache_read_per_mtok = ?, cache_write_5m_per_mtok = ?,
			cache_write_1h_per_mtok = ?, output_per_mtok = ?,
			long_context_threshold = ?, long_input_per_mtok = ?, long_cache_read_per_mtok = ?,
			long_cache_write_5m_per_mtok = ?, long_cache_write_1h_per_mtok = ?, long_output_per_mtok = ?,
			source_url = ?, note = ?, updated_at = ?
		WHERE id = ? AND scope = 'site'
	`, req.ModelPattern, req.Provider, req.EffectiveFrom,
		req.InputPerMTok, req.CacheReadPerMTok, req.CacheWrite5mPerMTok,
		req.CacheWrite1hPerMTok, req.OutputPerMTok,
		req.LongContextThreshold, req.LongInputPerMTok, req.LongCacheReadPerMTok,
		req.LongCacheW5mPerMTok, req.LongCacheW1hPerMTok, req.LongOutputPerMTok,
		req.SourceURL, req.Note, now, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新价格规则失败")
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		writeError(w, http.StatusNotFound, "not_found", "价格规则不存在")
		return
	}
	s.invalidatePrices()
	writeJSON(w, http.StatusOK, PriceRule{
		ID:                   id,
		ModelPattern:         req.ModelPattern,
		Provider:             req.Provider,
		EffectiveFrom:        req.EffectiveFrom,
		InputPerMTok:         req.InputPerMTok,
		CacheReadPerMTok:     req.CacheReadPerMTok,
		CacheWrite5mPerMTok:  req.CacheWrite5mPerMTok,
		CacheWrite1hPerMTok:  req.CacheWrite1hPerMTok,
		OutputPerMTok:        req.OutputPerMTok,
		LongContextThreshold: req.LongContextThreshold,
		LongInputPerMTok:     req.LongInputPerMTok,
		LongCacheReadPerMTok: req.LongCacheReadPerMTok,
		LongCacheW5mPerMTok:  req.LongCacheW5mPerMTok,
		LongCacheW1hPerMTok:  req.LongCacheW1hPerMTok,
		LongOutputPerMTok:    req.LongOutputPerMTok,
		SourceURL:            req.SourceURL,
		Note:                 req.Note,
		Scope:                "site",
		UpdatedAt:            now,
	})
}

func (s *Server) handleSiteAdminDeletePrice(w http.ResponseWriter, r *http.Request) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "无效的价格规则 ID")
		return
	}
	res, err := s.db.ExecContext(r.Context(), `DELETE FROM prices WHERE id = ? AND scope = 'site'`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "删除价格规则失败")
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		writeError(w, http.StatusNotFound, "not_found", "价格规则不存在")
		return
	}
	s.invalidatePrices()
	w.WriteHeader(http.StatusNoContent)
}

// --- 内嵌网页 SPA ---

func (s *Server) handleAPINotFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "接口不存在")
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean != "" && clean != "." && !strings.HasPrefix(clean, ".") {
		if f, err := s.webFS.Open(clean); err == nil {
			defer f.Close()
			if info, serr := f.Stat(); serr == nil && !info.IsDir() {
				if rs, ok := f.(io.ReadSeeker); ok {
					http.ServeContent(w, r, info.Name(), info.ModTime(), rs)
					return
				}
			}
		}
	}
	// SPA 回退到 index.html；若当前仅存在 .gitkeep 占位，则返回内建占位页。
	if f, err := s.webFS.Open("index.html"); err == nil {
		defer f.Close()
		if info, serr := f.Stat(); serr == nil && !info.IsDir() {
			if rs, ok := f.(io.ReadSeeker); ok {
				http.ServeContent(w, r, "index.html", info.ModTime(), rs)
				return
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, placeholderSPAHTML)
	}
}

// diagnosticsJSON 把库中的诊断快照原样转为响应字段；为空或损坏时返回 JSON null。
func diagnosticsJSON(raw string) json.RawMessage {
	if raw == "" || !json.Valid([]byte(raw)) {
		return json.RawMessage("null")
	}
	return json.RawMessage(raw)
}

// handleSiteAdminListHosts 列出全站主机及其最近诊断快照，供站点管理员远程排查。
func (s *Server) handleSiteAdminListHosts(w http.ResponseWriter, r *http.Request) {
	if !s.authSiteAdmin(w, r) {
		return
	}
	now := s.now().UnixMilli()
	rows, err := s.readDB.QueryContext(r.Context(), `
		SELECT h.user_id, u.username, u.name, h.host_id, h.hostname, h.os, h.arch,
			h.agent_version, h.channel, h.first_seen, h.last_heartbeat, h.last_event_at,
			h.update_status, h.pending, h.diagnostics_json, h.diagnostics_at
		FROM hosts h JOIN users u ON u.id = h.user_id
		ORDER BY h.last_heartbeat DESC, h.host_id ASC
	`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询主机列表失败")
		return
	}
	defer rows.Close()
	type item struct {
		UserID        string          `json:"user_id"`
		Username      *string         `json:"username"`
		UserName      string          `json:"user_name"`
		HostID        string          `json:"host_id"`
		Hostname      string          `json:"hostname"`
		OS            string          `json:"os"`
		Arch          string          `json:"arch"`
		AgentVersion  string          `json:"agent_version"`
		Channel       string          `json:"channel"`
		FirstSeen     int64           `json:"first_seen"`
		LastHeartbeat int64           `json:"last_heartbeat"`
		LastEventAt   int64           `json:"last_event_at"`
		OnlineStatus  string          `json:"online_status"`
		UpdateStatus  string          `json:"update_status"`
		Pending       int64           `json:"pending"`
		Diagnostics   json.RawMessage `json:"diagnostics"`
		DiagnosticsAt int64           `json:"diagnostics_at"`
	}
	out := make([]item, 0)
	for rows.Next() {
		var it item
		var uname sql.NullString
		var diagRaw string
		if err := rows.Scan(&it.UserID, &uname, &it.UserName, &it.HostID, &it.Hostname, &it.OS, &it.Arch,
			&it.AgentVersion, &it.Channel, &it.FirstSeen, &it.LastHeartbeat, &it.LastEventAt,
			&it.UpdateStatus, &it.Pending, &diagRaw, &it.DiagnosticsAt); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描主机列表失败")
			return
		}
		if uname.Valid {
			v := uname.String
			it.Username = &v
		}
		it.OnlineStatus = poolread.OnlineStatus(it.LastHeartbeat, now)
		it.Diagnostics = diagnosticsJSON(diagRaw)
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": out})
}
