package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"tokshare/internal/model"
	"tokshare/internal/server/poolread"
)

// 本文件承载拼车池的全部 HTTP 接口。
// 约束：拼车池的一切数据读取只经由 s.poolRead（poolread.Reader），绝不直接查事件、观测或主机表。

func parsePoolFilter(r *http.Request) poolread.PoolFilter {
	return poolread.PoolFilter{
		From:         parseInt64Query(r, "from"),
		To:           parseInt64Query(r, "to"),
		MemberID:     strings.TrimSpace(r.URL.Query().Get("member_id")),
		HostID:       strings.TrimSpace(r.URL.Query().Get("host_id")),
		Client:       strings.TrimSpace(r.URL.Query().Get("client")),
		AccountKey:   strings.TrimSpace(r.URL.Query().Get("account_key")),
		QuotaGroupID: strings.TrimSpace(r.URL.Query().Get("quota_group_id")),
		Model:        strings.TrimSpace(r.URL.Query().Get("model")),
		Bucket:       strings.TrimSpace(r.URL.Query().Get("bucket")),
		TZOffsetMin:  parseIntQuery(r, "tz_offset"),
		Limit:        parseIntQuery(r, "limit"),
		Offset:       parseIntQuery(r, "offset"),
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
	var poolName string
	var disabled sql.NullInt64
	var memberCount int
	err = s.readDB.QueryRowContext(r.Context(), `
		SELECT p.name, p.disabled_at,
			(SELECT COUNT(*) FROM pool_members pm WHERE pm.pool_id = p.id AND pm.left_at IS NULL)
		FROM pools p
		WHERE p.key_hash = ?
	`, HashSecret(norm)).Scan(&poolName, &disabled, &memberCount)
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
	writeJSON(w, http.StatusOK, map[string]any{
		"pool_name":    poolName,
		"member_count": memberCount,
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

func (s *Server) handlePoolQuotaGroups(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolRead(w, r, poolID); !ok {
		return
	}
	groups, err := s.poolRead.QuotaGroups(r.Context(), poolID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池额度组失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"quota_groups": groups})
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
	qgID := strings.TrimSpace(r.URL.Query().Get("quota_group_id"))
	qPool := strings.TrimSpace(r.URL.Query().Get("quota_pool"))
	tzOffset := parseIntQuery(r, "tz_offset")

	// 若使用内建 cycles 实现，启用按拼车池隔离的缓存（只缓存经 poolread 过滤的完整历史结果，随后再应用查询筛选以保证 K 校准准确）。
	if bc, isBuiltin := s.cycles.(builtinCycleCalculator); isBuiltin {
		now := s.now().UnixMilli()
		if cached, gen, hit := s.cycleCache.Get("pool", poolID, tzOffset, now); hit {
			writeJSON(w, http.StatusOK, filterCyclesResult(cached, from, to, qgID, qPool))
			return
		} else {
			cat, overrides, err := s.pricingCatalog(ctx)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "读取价格表失败")
				return
			}
			in, err := s.poolRead.LoadCycleInput(ctx, poolID, 0, 0, "", "", now, catalogPricer{cat: cat}, overrides)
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
			writeJSON(w, http.StatusOK, filterCyclesResult(full, from, to, qgID, qPool))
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
		from, to, qgID, qPool,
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

// --- 拼车池管理接口（仅所有者） ---

func (s *Server) handlePoolAdminRename(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	ownerID, ok := s.authPoolOwner(w, r, poolID)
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
	if !valid || name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "池名称必填且不得超过 64 个字符")
		return
	}
	if _, err := s.db.ExecContext(r.Context(), `UPDATE pools SET name = ? WHERE id = ?`, name, poolID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新池名称失败")
		return
	}
	s.sse.Publish(SSEEvent{Scope: "pool", ID: poolID, Reason: "pool", TS: s.now().UnixMilli()})
	info, err := s.poolRead.PoolInfo(r.Context(), poolID, ownerID)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"id": poolID, "name": name})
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
		writeError(w, http.StatusConflict, "conflict", "拼车池所有者不能移出自己，如需解散请销毁拼车池")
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

func (s *Server) handlePoolAdminMergeQuotaGroup(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolOwner(w, r, poolID); !ok {
		return
	}
	var req struct {
		Name        string   `json:"name"`
		AccountKeys []string `json:"account_keys"`
		EffectiveAt int64    `json:"effective_at"` // 默认 0：对全部历史生效
	}
	if err := decodeJSON(r, &req, 32<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	name, valid := cleanText(req.Name, maxTextRunes)
	if !valid || name == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "额度组名称必填且不得超过 64 个字符")
		return
	}
	if req.EffectiveAt < 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "effective_at 无效")
		return
	}

	// 去重并校验至少 2 个账号。
	uniqKeys := make([]string, 0, len(req.AccountKeys))
	seen := map[string]bool{}
	for _, k := range req.AccountKeys {
		k = strings.TrimSpace(k)
		if k != "" && !seen[k] {
			seen[k] = true
			uniqKeys = append(uniqKeys, k)
		}
	}
	if len(uniqKeys) < 2 {
		writeError(w, http.StatusBadRequest, "bad_request", "合并额度组至少需要 2 个不同的账号")
		return
	}

	ctx := r.Context()
	// 严格经由 poolRead.Accounts 校验：只允许合并已在该池共享过的、同提供方的登录账号。
	poolAccounts, err := s.poolRead.Accounts(ctx, poolID, 0, 0, nil, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询池账号失败")
		return
	}
	accByKey := make(map[string]poolread.PoolAccount, len(poolAccounts))
	for _, a := range poolAccounts {
		accByKey[a.AccountKey] = a
	}

	var provider string
	for _, k := range uniqKeys {
		a, exists := accByKey[k]
		if !exists {
			writeError(w, http.StatusBadRequest, "bad_request", "只能合并已共享到本池的账号")
			return
		}
		if model.AccountKind(a.Kind) != model.AccountLogin {
			writeError(w, http.StatusConflict, "conflict", "只允许合并登录账号，API 账号不能合并")
			return
		}
		if provider == "" {
			provider = a.Provider
		} else if a.Provider != provider {
			writeError(w, http.StatusConflict, "conflict", "只允许合并同一提供方的账号")
			return
		}
	}

	now := s.now().UnixMilli()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "开启事务失败")
		return
	}
	defer tx.Rollback()

	// 查找同池同提供方已有额度组：若某已有组的全部当前活跃成员都包含在本次合并集合中
	// （例如往已有额度组追加新账号，或合并两个已有组），则直接复用原组并更新名称，避免新建同名组与遗留空壳。
	type existingGroup struct {
		id         string
		name       string
		activeKeys map[string]bool
	}
	var existing []*existingGroup
	existingByID := map[string]*existingGroup{}
	egRows, err := tx.QueryContext(ctx, `
		SELECT id, name
		FROM quota_groups
		WHERE pool_id = ? AND provider = ?
		ORDER BY created_at ASC, id ASC
	`, poolID, provider)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询已有额度组失败")
		return
	}
	for egRows.Next() {
		var g existingGroup
		if err := egRows.Scan(&g.id, &g.name); err != nil {
			egRows.Close()
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描已有额度组失败")
			return
		}
		g.activeKeys = map[string]bool{}
		existing = append(existing, &g)
		existingByID[g.id] = &g
	}
	egRows.Close()
	if err := egRows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取已有额度组失败")
		return
	}

	if len(existing) > 0 {
		mRows, err := tx.QueryContext(ctx, `
			SELECT qga.group_id, qga.account_key
			FROM quota_group_accounts qga
			JOIN quota_groups qg ON qg.id = qga.group_id
			WHERE qg.pool_id = ? AND qg.provider = ? AND qga.valid_to IS NULL
		`, poolID, provider)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "查询已有额度组成员失败")
			return
		}
		for mRows.Next() {
			var gID, accKey string
			if err := mRows.Scan(&gID, &accKey); err != nil {
				mRows.Close()
				writeError(w, http.StatusInternalServerError, "internal_error", "扫描已有额度组成员失败")
				return
			}
			if g := existingByID[gID]; g != nil {
				g.activeKeys[accKey] = true
			}
		}
		mRows.Close()
		if err := mRows.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "读取已有额度组成员失败")
			return
		}
	}

	var reuse *existingGroup
	for _, g := range existing {
		if len(g.activeKeys) == 0 {
			continue
		}
		allIncluded := true
		for k := range g.activeKeys {
			if !seen[k] {
				allIncluded = false
				break
			}
		}
		if !allIncluded {
			continue
		}
		if reuse == nil || (g.name == name && reuse.name != name) {
			reuse = g
		}
	}

	var gid string
	if reuse != nil {
		gid = reuse.id
		if reuse.name != name {
			if _, err := tx.ExecContext(ctx, `UPDATE quota_groups SET name = ? WHERE id = ?`, name, gid); err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "更新额度组名称失败")
				return
			}
		}
	} else {
		gid, err = generateID("qg")
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "生成额度组 ID 失败")
			return
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO quota_groups (id, pool_id, provider, name, created_at)
			VALUES (?, ?, ?, ?, ?)
		`, gid, poolID, provider, name, now); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "创建额度组失败")
			return
		}
	}

	for _, k := range uniqKeys {
		// 复用原组且 effective_at > 0 时，已在原组活跃的成员保持既有归属不变，只追加新成员。
		if reuse != nil && req.EffectiveAt > 0 && reuse.activeKeys[k] {
			continue
		}
		// 结束该账号在同池其他额度组中仍进行中的归属。
		if req.EffectiveAt == 0 {
			_, err = tx.ExecContext(ctx, `
				DELETE FROM quota_group_accounts
				WHERE account_key = ?
					AND group_id IN (SELECT id FROM quota_groups WHERE pool_id = ?)
			`, k, poolID)
		} else {
			_, err = tx.ExecContext(ctx, `
				UPDATE quota_group_accounts
				SET valid_to = ?
				WHERE account_key = ? AND valid_to IS NULL
					AND group_id IN (SELECT id FROM quota_groups WHERE pool_id = ?)
			`, req.EffectiveAt, k, poolID)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "更新旧额度组归属失败")
			return
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO quota_group_accounts (group_id, account_key, valid_from, valid_to)
			VALUES (?, ?, ?, NULL)
		`, gid, k, req.EffectiveAt); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "写入额度组成员失败")
			return
		}
	}

	// 自动清理没有任何成员记录（含历史）的空壳额度组。
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM quota_groups
		WHERE pool_id = ?
			AND NOT EXISTS (
				SELECT 1 FROM quota_group_accounts qga WHERE qga.group_id = quota_groups.id
			)
	`, poolID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "清理空额度组失败")
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}

	if _, err := s.resolvePendingGroupShares(ctx, poolID, gid, now); err != nil {
		// 合并已提交；前移失败不阻塞主流程，但仍失效缓存并刷新。
		_ = err
	}

	s.cycleCache.Invalidate("pool", poolID)
	s.sse.Publish(SSEEvent{Scope: "pool", ID: poolID, Reason: "quota_group", TS: now})
	groups, err := s.poolRead.QuotaGroups(ctx, poolID)
	if err == nil {
		for _, g := range groups {
			if g.ID == gid {
				writeJSON(w, http.StatusCreated, g)
				return
			}
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": gid, "provider": provider, "name": name})
}

func (s *Server) handlePoolAdminSplitQuotaGroup(w http.ResponseWriter, r *http.Request) {
	poolID := r.PathValue("id")
	if _, ok := s.authPoolOwner(w, r, poolID); !ok {
		return
	}
	groupID := r.PathValue("group_id")
	var req struct {
		AccountKey  string `json:"account_key"`
		EffectiveAt *int64 `json:"effective_at"`
	}
	if err := decodeJSON(r, &req, 16<<10); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	accKey := strings.TrimSpace(req.AccountKey)
	if accKey == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "缺少 account_key")
		return
	}
	now := s.now().UnixMilli()
	effAt := now
	if req.EffectiveAt != nil {
		if *req.EffectiveAt < 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "effective_at 无效")
			return
		}
		effAt = *req.EffectiveAt
	}

	ctx := r.Context()
	res, err := s.db.ExecContext(ctx, `
		UPDATE quota_group_accounts
		SET valid_to = ?
		WHERE group_id = ? AND account_key = ? AND valid_to IS NULL
			AND EXISTS (SELECT 1 FROM quota_groups qg WHERE qg.id = quota_group_accounts.group_id AND qg.pool_id = ?)
	`, effAt, groupID, accKey, poolID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "拆分额度组失败")
		return
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		writeError(w, http.StatusNotFound, "not_found", "该账号不在指定额度组的当前成员中")
		return
	}

	s.cycleCache.Invalidate("pool", poolID)
	s.sse.Publish(SSEEvent{Scope: "pool", ID: poolID, Reason: "quota_group", TS: now})
	groups, err := s.poolRead.QuotaGroups(ctx, poolID)
	if err == nil {
		for _, g := range groups {
			if g.ID == groupID {
				writeJSON(w, http.StatusOK, g)
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": groupID})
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
