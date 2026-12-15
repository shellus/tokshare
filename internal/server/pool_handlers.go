package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"tokshare/internal/model"
	"tokshare/internal/pricing"
	"tokshare/internal/server/poolread"
)

// 本文件承载拼车池的全部 HTTP 接口。
// 约束：拼车池的一切数据读取只经由 s.poolRead（poolread.Reader），绝不直接查事件、观测或主机表。

func parsePoolFilter(r *http.Request) poolread.PoolFilter {
	return poolread.PoolFilter{
		From:        parseInt64Query(r, "from"),
		To:          parseInt64Query(r, "to"),
		MemberID:    strings.TrimSpace(r.URL.Query().Get("member_id")),
		HostID:      strings.TrimSpace(r.URL.Query().Get("host_id")),
		Client:      strings.TrimSpace(r.URL.Query().Get("client")),
		AccountKey:  strings.TrimSpace(r.URL.Query().Get("account_key")),
		Model:       strings.TrimSpace(r.URL.Query().Get("model")),
		Bucket:      strings.TrimSpace(r.URL.Query().Get("bucket")),
		TZOffsetMin: parseIntQuery(r, "tz_offset"),
		Limit:       parseIntQuery(r, "limit"),
		Offset:      parseIntQuery(r, "offset"),
	}
}

func (s *Server) handleGetInvite(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if allowed, retry := s.limiter.AllowAuth(ip); !allowed {
		writeRateLimited(w, retry, "请求过于频繁，请稍后重试")
		return
	}
	norm, err := model.NormalizeKey(r.PathValue("pool_key"))
	if err != nil {
		s.limiter.RecordAuthFailure(ip)
		writeError(w, http.StatusNotFound, "not_found", "邀请码无效")
		return
	}
	var poolName, poolProvider, poolQuotaTier string
	var disabled sql.NullInt64
	var memberCount int
	err = s.readDB.QueryRowContext(r.Context(), `
		SELECT p.name, p.provider, p.quota_tier, p.disabled_at,
			(SELECT COUNT(*) FROM pool_members pm WHERE pm.pool_id = p.id AND pm.left_at IS NULL)
		FROM pools p
		WHERE p.key_hash = ?
	`, HashSecret(norm)).Scan(&poolName, &poolProvider, &poolQuotaTier, &disabled, &memberCount)
	if errors.Is(err, sql.ErrNoRows) {
		s.limiter.RecordAuthFailure(ip)
		writeError(w, http.StatusNotFound, "not_found", "邀请码无效")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询邀请信息失败")
		return
	}
	if disabled.Valid {
		writeError(w, http.StatusForbidden, "disabled", "该拼车池已被站点管理员停用")
		return
	}
	tierLabel := ""
	if poolQuotaTier != "" {
		if spec, ok := pricing.LookupQuotaTier(poolQuotaTier); ok {
			tierLabel = spec.Label
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pool_name":        poolName,
		"provider":         poolProvider,
		"quota_tier":       poolQuotaTier,
		"quota_tier_label": tierLabel,
		"member_count":     memberCount,
	})
}

func (s *Server) handlePoolInfo(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	userID, ok := s.authPoolRead(w, r, poolID)
	if !ok {
		return
	}
	info, err := s.poolRead.PoolInfo(r.Context(), poolID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "拼车池不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取拼车池信息失败")
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handlePoolOverview(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolRead(w, r, poolID); !ok {
		return
	}
	pricer, prices, err := s.activePricer(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
		return
	}
	ov, err := s.poolRead.Overview(r.Context(), poolID, parsePoolFilter(r), pricer, prices)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池总览失败")
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handlePoolEvents(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolRead(w, r, poolID); !ok {
		return
	}
	pricer, prices, err := s.activePricer(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
		return
	}
	page, err := s.poolRead.Events(r.Context(), poolID, parsePoolFilter(r), pricer, prices)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池事件失败")
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) handlePoolMembers(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolRead(w, r, poolID); !ok {
		return
	}
	pricer, prices, err := s.activePricer(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
		return
	}
	members, err := s.poolRead.Members(r.Context(), poolID, parseInt64Query(r, "from"), parseInt64Query(r, "to"), pricer, prices)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池成员失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": members})
}

func (s *Server) handlePoolHosts(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolRead(w, r, poolID); !ok {
		return
	}
	hosts, err := s.poolRead.Hosts(r.Context(), poolID, s.now().UnixMilli())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池主机失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": hosts})
}

func (s *Server) handlePoolAccounts(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolRead(w, r, poolID); !ok {
		return
	}
	pricer, prices, err := s.activePricer(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
		return
	}
	accounts, err := s.poolRead.Accounts(r.Context(), poolID, parseInt64Query(r, "from"), parseInt64Query(r, "to"), pricer, prices)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池账号失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": accounts})
}

func (s *Server) handlePoolShares(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolRead(w, r, poolID); !ok {
		return
	}
	shares, err := s.poolRead.Shares(r.Context(), poolID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池共享记录失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": shares})
}

func (s *Server) handlePoolCycles(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolRead(w, r, poolID); !ok {
		return
	}
	if s.cycles == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "周期计算模块尚未装配")
		return
	}
	ctx := r.Context()
	from := parseInt64Query(r, "from")
	to := parseInt64Query(r, "to")
	qPool := strings.TrimSpace(r.URL.Query().Get("quota_pool"))
	tzOffset := parseIntQuery(r, "tz_offset")

	// 若使用内建 cycles 实现，启用按拼车池隔离的缓存（只缓存经 poolread 过滤的完整历史结果，随后再应用查询筛选以保证 K 校准准确）。
	if bc, isBuiltin := s.cycles.(builtinCycleCalculator); isBuiltin {
		now := s.now().UnixMilli()
		if cached, gen, hit := s.cycleCache.Get("pool", poolID, tzOffset, now); hit {
			writeJSON(w, http.StatusOK, filterCyclesResult(cached, from, to, "", qPool))
			return
		} else {
			cat, overrides, err := s.pricingCatalog(ctx)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
				return
			}
			in, err := s.poolRead.LoadCycleInput(ctx, poolID, 0, 0, "", now, catalogPricer{cat: cat}, overrides)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "装载周期输入数据失败")
				return
			}
			full := bc.computePoolCyclesWithCatalog(*in, cat, now, tzOffset)
			hbs := make([]int64, len(in.Hosts))
			for i, h := range in.Hosts {
				hbs[i] = h.LastHeartbeat
			}
			exp := s.cycleCache.ComputeExpiry(now, full, hbs)
			s.cycleCache.Set("pool", poolID, tzOffset, gen, exp, full)
			writeJSON(w, http.StatusOK, filterCyclesResult(full, from, to, "", qPool))
			return
		}
	}

	pricer, prices, err := s.activePricer(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
		return
	}
	in, err := s.poolRead.LoadCycleInput(
		ctx, poolID,
		from, to, qPool,
		s.now().UnixMilli(),
		pricer, prices,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "装载周期输入数据失败")
		return
	}
	res, err := s.cycles.ComputePoolCycles(ctx, *in)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "计算池周期失败")
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// --- 拼车池管理接口（仅池管理员） ---

func (s *Server) handlePoolAdminUpdate(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	ownerID, ok := s.authPoolOwner(w, r, poolID)
	if !ok {
		return
	}
	var req struct {
		Name      *string `json:"name"`
		QuotaTier *string `json:"quota_tier"`
	}
	if err := decodeJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	if req.Name == nil && req.QuotaTier == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "请提供要修改的 name 或 quota_tier")
		return
	}

	ctx := r.Context()
	var curName, curProvider, curTier string
	if err := s.db.QueryRowContext(ctx, `SELECT name, provider, quota_tier FROM pools WHERE id = ?`, poolID).
		Scan(&curName, &curProvider, &curTier); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池失败")
		return
	}

	nextName := curName
	if req.Name != nil {
		name, valid := cleanText(*req.Name, maxTextRunes)
		if !valid || name == "" {
			writeError(w, http.StatusBadRequest, "bad_request", "池名称必填且不得超过 64 个字符")
			return
		}
		nextName = name
	}

	nextTier := curTier
	tierChanged := false
	if req.QuotaTier != nil {
		t := strings.ToLower(strings.TrimSpace(*req.QuotaTier))
		if t != "" {
			if curProvider == "" {
				writeError(w, http.StatusBadRequest, "bad_request", "该拼车池未设置厂商，无法配置套餐档位")
				return
			}
			if !pricing.ValidQuotaTierForProvider(model.Provider(curProvider), t) {
				writeError(w, http.StatusBadRequest, "bad_request", "套餐档位无效或与拼车池厂商不匹配")
				return
			}
		}
		nextTier = t
		tierChanged = nextTier != curTier
	}

	if _, err := s.db.ExecContext(ctx, `UPDATE pools SET name = ?, quota_tier = ? WHERE id = ?`, nextName, nextTier, poolID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新拼车池设置失败")
		return
	}

	now := s.now().UnixMilli()
	if tierChanged {
		s.cycleCache.Invalidate("pool", poolID)
		// 通知当前正在向该池共享账号的用户刷新个人周期缓存与账号页。
		if uRows, err := s.readDB.QueryContext(ctx, `SELECT DISTINCT user_id FROM shares WHERE pool_id = ? AND valid_to IS NULL`, poolID); err == nil {
			for uRows.Next() {
				var uid string
				if err := uRows.Scan(&uid); err == nil {
					s.cycleCache.Invalidate("user", uid)
					s.sse.Publish(SSEEvent{Scope: "user", ID: uid, Reason: "account", TS: now})
				}
			}
			uRows.Close()
		}
	}
	s.sse.Publish(SSEEvent{Scope: "pool", ID: poolID, Reason: "pool", TS: now})
	info, err := s.poolRead.PoolInfo(ctx, poolID, ownerID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"id": poolID, "name": nextName, "provider": curProvider, "quota_tier": nextTier})
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handlePoolAdminRotateKey(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolOwner(w, r, poolID); !ok {
		return
	}
	ctx := r.Context()
	rawKey, keyHash, err := s.generateUniqueKey(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "生成新拼车 KEY 失败")
		return
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE pools SET key_hash = ?, key_plain = ? WHERE id = ?`, keyHash, rawKey, poolID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "轮换拼车 KEY 失败")
		return
	}
	s.sse.Publish(SSEEvent{Scope: "pool", ID: poolID, Reason: "pool", TS: s.now().UnixMilli()})
	formatted := model.FormatKey(rawKey)
	writeJSON(w, http.StatusOK, map[string]any{
		"key":           rawKey,
		"key_formatted": formatted,
		"invite_path":   "/join/" + formatted,
	})
}

func (s *Server) handlePoolAdminRemoveMember(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	ownerID, ok := s.authPoolOwner(w, r, poolID)
	if !ok {
		return
	}
	targetUserID := r.PathValue("user_id")
	if targetUserID == ownerID {
		writeError(w, http.StatusConflict, "conflict", "池管理员不能移出自己，如需解散请销毁拼车池")
		return
	}
	removed, err := s.leaveOrRemoveMember(r.Context(), poolID, targetUserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "移出成员失败")
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, "not_found", "成员不在该拼车池中")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePoolAdminDestroy(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolOwner(w, r, poolID); !ok {
		return
	}
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := decodeJSON(r, &req, 4<<10); err != nil || !req.Confirm {
		writeError(w, http.StatusBadRequest, "bad_request", "销毁拼车池需提供 confirm: true")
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

	var notifyUsers []string
	if mRows, err := tx.QueryContext(ctx, `SELECT user_id FROM pool_members WHERE pool_id = ? AND left_at IS NULL`, poolID); err == nil {
		for mRows.Next() {
			var uid string
			if err := mRows.Scan(&uid); err == nil {
				notifyUsers = append(notifyUsers, uid)
			}
		}
		mRows.Close()
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM pools WHERE id = ?`, poolID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "销毁拼车池失败")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}
	s.cycleCache.Invalidate("pool", poolID)
	for _, uid := range notifyUsers {
		s.sse.Publish(SSEEvent{Scope: "user", ID: uid, Reason: "member", TS: now})
	}
	w.WriteHeader(http.StatusNoContent)
}
