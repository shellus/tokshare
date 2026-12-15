package poolread

import (
	"context"
	"database/sql"
	"sort"
	"strings"

	"tokshare/internal/model"
	"tokshare/internal/pricing"
)

// Reader 是拼车池读取数据的唯一入口；db 为私有字段，外部无法绕过 shares 过滤。
type Reader struct {
	db *sql.DB
}

// New 创建拼车池只读入口。
func New(db *sql.DB) *Reader {
	return &Reader{db: db}
}

// shareEventFilterSQL 保证只读取落入该池有效共享段内且归属有效的未删除事件，且多段命中只计一次。
// 依赖调用方已通过 JOIN accounts a ON a.id = e.account_id 绑定账号元数据；
// 厂商或类型不匹配的存量 manual 事件视为无效（按 unknown 处理，绝不进入拼车池）。
var shareEventFilterSQL = `
	e.deleted = 0
	AND ` + ValidEventAttributionSQL("e", "a") + `
	AND EXISTS (
		SELECT 1 FROM shares s
		WHERE s.pool_id = ?
			AND s.user_id = e.user_id
			AND s.account_id = e.account_id
			AND e.effective_ts >= s.valid_from
			AND (s.valid_to IS NULL OR e.effective_ts < s.valid_to)
	)
`

const shareObsFilterSQL = `
	EXISTS (
		SELECT 1 FROM shares s
		WHERE s.pool_id = ?
			AND s.user_id = o.user_id
			AND s.account_id = o.account_id
			AND o.effective_observed_at >= s.valid_from
			AND (s.valid_to IS NULL OR o.effective_observed_at < s.valid_to)
	)
`

// PoolInfo 返回拼车池基本信息、邀请信息、所有者标识与成员销毁导致的不完整周期标记。
func (r *Reader) PoolInfo(ctx context.Context, poolID, viewerUserID string) (*PoolInfo, error) {
	var info PoolInfo
	var ownerID sql.NullString
	var keyPlain string
	err := r.db.QueryRowContext(ctx, `
		SELECT p.id, p.name, p.owner_user_id, p.key_plain, p.created_at,
			(SELECT COUNT(*) FROM pool_members pm WHERE pm.pool_id = p.id AND pm.left_at IS NULL),
			(SELECT COUNT(*) FROM shares s WHERE s.pool_id = p.id AND s.valid_to IS NULL)
		FROM pools p
		WHERE p.id = ? AND p.disabled_at IS NULL
	`, poolID).Scan(&info.ID, &info.Name, &ownerID, &keyPlain, &info.CreatedAt, &info.MemberCount, &info.ActiveShareCount)
	if err != nil {
		return nil, err
	}
	if ownerID.Valid {
		v := ownerID.String
		info.OwnerUserID = &v
		info.IsOwner = viewerUserID != "" && v == viewerUserID
	}
	if keyPlain != "" {
		info.Key = keyPlain
		info.KeyFormatted = model.FormatKey(keyPlain)
		info.InvitePath = "/join/" + info.KeyFormatted
	}
	markers, err := r.incompleteMarkers(ctx, poolID)
	if err != nil {
		return nil, err
	}
	info.IncompleteMarkers = markers
	info.HasIncompleteMarkers = len(markers) > 0
	return &info, nil
}

func (r *Reader) incompleteMarkers(ctx context.Context, poolID string) ([]IncompleteMarker, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, reason, min_ts, max_ts, recorded_at
		FROM pool_incomplete_markers
		WHERE pool_id = ?
		ORDER BY recorded_at DESC, id DESC
	`, poolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]IncompleteMarker, 0)
	for rows.Next() {
		var m IncompleteMarker
		if err := rows.Scan(&m.ID, &m.Reason, &m.MinTS, &m.MaxTS, &m.RecordedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func buildEventWhere(poolID string, f PoolFilter) (string, []any) {
	conds := []string{shareEventFilterSQL}
	args := []any{poolID}
	if f.From > 0 {
		conds = append(conds, "e.effective_ts >= ?")
		args = append(args, f.From)
	}
	if f.To > 0 {
		conds = append(conds, "e.effective_ts < ?")
		args = append(args, f.To)
	}
	if f.MemberID != "" {
		conds = append(conds, "e.user_id = ?")
		args = append(args, f.MemberID)
	}
	if f.HostID != "" {
		conds = append(conds, "e.host_id = ?")
		args = append(args, f.HostID)
	}
	if f.Client != "" {
		conds = append(conds, "e.client = ?")
		args = append(args, f.Client)
	}
	if f.AccountKey != "" {
		conds = append(conds, "a.account_key = ?")
		args = append(args, f.AccountKey)
	}
	if f.Model != "" {
		conds = append(conds, "e.model = ?")
		args = append(args, f.Model)
	}
	if f.QuotaGroupID != "" {
		if strings.HasPrefix(f.QuotaGroupID, "default:") {
			accKey := strings.TrimPrefix(f.QuotaGroupID, "default:")
			conds = append(conds, `a.account_key = ? AND NOT EXISTS (
				SELECT 1 FROM quota_group_accounts qga
				JOIN quota_groups qg ON qg.id = qga.group_id
				WHERE qg.pool_id = ?
					AND qga.account_key = a.account_key
					AND e.effective_ts >= qga.valid_from
					AND (qga.valid_to IS NULL OR e.effective_ts < qga.valid_to)
			)`)
			args = append(args, accKey, poolID)
		} else {
			conds = append(conds, `EXISTS (
				SELECT 1 FROM quota_group_accounts qga
				JOIN quota_groups qg ON qg.id = qga.group_id
				WHERE qg.pool_id = ?
					AND qg.id = ?
					AND qga.account_key = a.account_key
					AND e.effective_ts >= qga.valid_from
					AND (qga.valid_to IS NULL OR e.effective_ts < qga.valid_to)
			)`)
			args = append(args, poolID, f.QuotaGroupID)
		}
	}
	return strings.Join(conds, " AND "), args
}

func sortedStringKeys(set map[string]bool) []string {
	if len(set) == 0 {
		return make([]string, 0)
	}
	out := make([]string, 0, len(set))
	for k := range set {
		if k != "" {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// loadSharedAccountMeta 严格经 shares 过滤，按 account_key 汇总本池共享过的客户端与官方额度池。
func (r *Reader) loadSharedAccountMeta(ctx context.Context, poolID string) (map[string]map[string]bool, map[string]map[string]bool, error) {
	clientsByKey := map[string]map[string]bool{}
	poolsByKey := map[string]map[string]bool{}

	evRows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT a.account_key, e.client
		FROM events e
		JOIN accounts a ON a.id = e.account_id
		WHERE `+shareEventFilterSQL, poolID)
	if err != nil {
		return nil, nil, err
	}
	defer evRows.Close()
	for evRows.Next() {
		var accKey, client string
		if err := evRows.Scan(&accKey, &client); err != nil {
			return nil, nil, err
		}
		if client == "" {
			continue
		}
		if clientsByKey[accKey] == nil {
			clientsByKey[accKey] = map[string]bool{}
		}
		clientsByKey[accKey][client] = true
	}
	if err := evRows.Err(); err != nil {
		return nil, nil, err
	}

	obsRows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT a.account_key, o.client, o.quota_pool, o.disabled
		FROM quota_observations o
		JOIN accounts a ON a.id = o.account_id
		WHERE `+shareObsFilterSQL, poolID)
	if err != nil {
		return nil, nil, err
	}
	defer obsRows.Close()
	for obsRows.Next() {
		var accKey, client, qpool string
		var disabled int
		if err := obsRows.Scan(&accKey, &client, &qpool, &disabled); err != nil {
			return nil, nil, err
		}
		if client != "" {
			if clientsByKey[accKey] == nil {
				clientsByKey[accKey] = map[string]bool{}
			}
			clientsByKey[accKey][client] = true
		}
		if disabled == 0 && qpool != "" {
			if poolsByKey[accKey] == nil {
				poolsByKey[accKey] = map[string]bool{}
			}
			poolsByKey[accKey][qpool] = true
		}
	}
	if err := obsRows.Err(); err != nil {
		return nil, nil, err
	}
	return clientsByKey, poolsByKey, nil
}

func priceOf(pricer Pricer, modelName string, ts int64, tok model.Tokens, prices []PriceRule) PriceResult {
	if pricer == nil {
		return PriceResult{}
	}
	return pricer.PriceEvent(modelName, ts, tok, prices)
}

// Overview 返回经 shares 过滤的拼车池聚合总览。
func (r *Reader) Overview(ctx context.Context, poolID string, f PoolFilter, pricer Pricer, prices []PriceRule) (*PoolOverview, error) {
	where, whereArgs := buildEventWhere(poolID, f)
	args := make([]any, 0, len(whereArgs)+1)
	args = append(args, poolID)
	args = append(args, whereArgs...)

	rows, err := r.db.QueryContext(ctx, `
		SELECT e.effective_ts, e.user_id, COALESCE(pm.nickname, ''),
			e.host_id, COALESCE(h.hostname, ''),
			e.client, a.account_key, a.label, a.provider, a.kind,
			e.model,
			e.input_tokens, e.cache_read_tokens, e.cache_write_5m_tokens,
			e.cache_write_1h_tokens, e.output_tokens, e.reasoning_tokens
		FROM events e
		JOIN accounts a ON a.id = e.account_id
		LEFT JOIN pool_members pm ON pm.pool_id = ? AND pm.user_id = e.user_id
		LEFT JOIN hosts h ON h.user_id = e.user_id AND h.host_id = e.host_id
		WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	bucket := ResolveBucket(f.Bucket, f.From, f.To)
	ov := &PoolOverview{
		Bucket:    bucket,
		Series:    make([]TimeSeriesPoint, 0),
		ByMember:  make([]MemberBreakdown, 0),
		ByHost:    make([]PoolHostBreakdown, 0),
		ByClient:  make([]ClientBreakdown, 0),
		ByAccount: make([]PoolAccountBreakdown, 0),
		ByModel:   make([]ModelBreakdown, 0),
	}

	seriesMap := map[int64]*TimeSeriesPoint{}
	memberMap := map[string]*MemberBreakdown{}
	type hostKey struct{ userID, hostID string }
	hostMap := map[hostKey]*PoolHostBreakdown{}
	clientMap := map[string]*ClientBreakdown{}
	accountMap := map[string]*PoolAccountBreakdown{}
	accountClients := map[string]map[string]bool{}
	modelMap := map[string]*ModelBreakdown{}

	for rows.Next() {
		var effTS int64
		var userID, nickname, hostID, hostname, client, accKey, accLabel, provider, kind, modelName string
		var tok model.Tokens
		if err := rows.Scan(
			&effTS, &userID, &nickname,
			&hostID, &hostname,
			&client, &accKey, &accLabel, &provider, &kind,
			&modelName,
			&tok.Input, &tok.CacheRead, &tok.CacheWrite5m,
			&tok.CacheWrite1h, &tok.Output, &tok.Reasoning,
		); err != nil {
			return nil, err
		}
		pr := priceOf(pricer, modelName, effTS, tok, prices)
		ov.Summary.Add(tok, pr)

		bts := BucketStart(effTS, bucket, f.TZOffsetMin)
		sp, ok := seriesMap[bts]
		if !ok {
			sp = &TimeSeriesPoint{TS: bts}
			seriesMap[bts] = sp
		}
		sp.Add(tok, pr)

		mb, ok := memberMap[userID]
		if !ok {
			mb = &MemberBreakdown{UserID: userID, Nickname: nickname}
			memberMap[userID] = mb
		}
		mb.Usage.Add(tok, pr)

		hk := hostKey{userID: userID, hostID: hostID}
		hb, ok := hostMap[hk]
		if !ok {
			hb = &PoolHostBreakdown{UserID: userID, Nickname: nickname, HostID: hostID, Hostname: hostname}
			hostMap[hk] = hb
		}
		hb.Usage.Add(tok, pr)

		cb, ok := clientMap[client]
		if !ok {
			cb = &ClientBreakdown{Client: client}
			clientMap[client] = cb
		}
		cb.Usage.Add(tok, pr)

		ab, ok := accountMap[accKey]
		if !ok {
			ab = &PoolAccountBreakdown{AccountKey: accKey, Label: accLabel, Provider: provider, Kind: kind}
			accountMap[accKey] = ab
			accountClients[accKey] = map[string]bool{}
		}
		if client != "" {
			accountClients[accKey][client] = true
		}
		ab.Usage.Add(tok, pr)

		modb, ok := modelMap[modelName]
		if !ok {
			modb = &ModelBreakdown{Model: modelName}
			modelMap[modelName] = modb
		}
		modb.Usage.Add(tok, pr)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for _, v := range seriesMap {
		ov.Series = append(ov.Series, *v)
	}
	sort.Slice(ov.Series, func(i, j int) bool { return ov.Series[i].TS < ov.Series[j].TS })

	for _, v := range memberMap {
		ov.ByMember = append(ov.ByMember, *v)
	}
	sort.Slice(ov.ByMember, func(i, j int) bool {
		if ov.ByMember[i].Usage.TotalTokens != ov.ByMember[j].Usage.TotalTokens {
			return ov.ByMember[i].Usage.TotalTokens > ov.ByMember[j].Usage.TotalTokens
		}
		return ov.ByMember[i].Nickname < ov.ByMember[j].Nickname
	})

	for _, v := range hostMap {
		ov.ByHost = append(ov.ByHost, *v)
	}
	sort.Slice(ov.ByHost, func(i, j int) bool {
		if ov.ByHost[i].Usage.TotalTokens != ov.ByHost[j].Usage.TotalTokens {
			return ov.ByHost[i].Usage.TotalTokens > ov.ByHost[j].Usage.TotalTokens
		}
		return ov.ByHost[i].HostID < ov.ByHost[j].HostID
	})

	for _, v := range clientMap {
		ov.ByClient = append(ov.ByClient, *v)
	}
	sort.Slice(ov.ByClient, func(i, j int) bool {
		if ov.ByClient[i].Usage.TotalTokens != ov.ByClient[j].Usage.TotalTokens {
			return ov.ByClient[i].Usage.TotalTokens > ov.ByClient[j].Usage.TotalTokens
		}
		return ov.ByClient[i].Client < ov.ByClient[j].Client
	})

	for k, v := range accountMap {
		v.Clients = sortedStringKeys(accountClients[k])
		ov.ByAccount = append(ov.ByAccount, *v)
	}
	sort.Slice(ov.ByAccount, func(i, j int) bool {
		if ov.ByAccount[i].Usage.TotalTokens != ov.ByAccount[j].Usage.TotalTokens {
			return ov.ByAccount[i].Usage.TotalTokens > ov.ByAccount[j].Usage.TotalTokens
		}
		return ov.ByAccount[i].AccountKey < ov.ByAccount[j].AccountKey
	})

	for _, v := range modelMap {
		ov.ByModel = append(ov.ByModel, *v)
	}
	sort.Slice(ov.ByModel, func(i, j int) bool {
		if ov.ByModel[i].Usage.TotalTokens != ov.ByModel[j].Usage.TotalTokens {
			return ov.ByModel[i].Usage.TotalTokens > ov.ByModel[j].Usage.TotalTokens
		}
		return ov.ByModel[i].Model < ov.ByModel[j].Model
	})

	return ov, nil
}

// Events 分页返回经 shares 过滤的拼车池事件明细。
func (r *Reader) Events(ctx context.Context, poolID string, f PoolFilter, pricer Pricer, prices []PriceRule) (*PoolEventsPage, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	where, whereArgs := buildEventWhere(poolID, f)
	var total int64
	if err := r.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM events e
		JOIN accounts a ON a.id = e.account_id
		WHERE `+where, whereArgs...).Scan(&total); err != nil {
		return nil, err
	}

	args := make([]any, 0, len(whereArgs)+3)
	args = append(args, poolID)
	args = append(args, whereArgs...)
	args = append(args, limit, offset)

	rows, err := r.db.QueryContext(ctx, `
		SELECT e.event_id, e.ts, e.effective_ts, e.clock_offset,
			e.user_id, COALESCE(pm.nickname, ''),
			e.host_id, COALESCE(h.hostname, ''),
			e.client, e.client_version, e.parser_version,
			a.account_key, a.label, a.provider, a.kind, e.account_confidence,
			e.model, e.model_inferred, e.session,
			e.input_tokens, e.cache_read_tokens, e.cache_write_5m_tokens,
			e.cache_write_1h_tokens, e.output_tokens, e.reasoning_tokens
		FROM events e
		JOIN accounts a ON a.id = e.account_id
		LEFT JOIN pool_members pm ON pm.pool_id = ? AND pm.user_id = e.user_id
		LEFT JOIN hosts h ON h.user_id = e.user_id AND h.host_id = e.host_id
		WHERE `+where+`
		ORDER BY e.effective_ts DESC, e.id DESC
		LIMIT ? OFFSET ?
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]PoolEvent, 0)
	for rows.Next() {
		var ev PoolEvent
		var modelInferred int
		if err := rows.Scan(
			&ev.EventID, &ev.TS, &ev.EffectiveTS, &ev.ClockOffset,
			&ev.UserID, &ev.Nickname,
			&ev.HostID, &ev.Hostname,
			&ev.Client, &ev.ClientVersion, &ev.ParserVersion,
			&ev.AccountKey, &ev.AccountLabel, &ev.Provider, &ev.Kind, &ev.Confidence,
			&ev.Model, &modelInferred, &ev.Session,
			&ev.Input, &ev.CacheRead, &ev.CacheWrite5m,
			&ev.CacheWrite1h, &ev.Output, &ev.Reasoning,
		); err != nil {
			return nil, err
		}
		ev.ModelInferred = modelInferred != 0
		ev.TotalTokens = ev.Tokens.Total()
		pr := priceOf(pricer, ev.Model, ev.EffectiveTS, ev.Tokens, prices)
		ev.Priced = pr.Priced
		if pr.Priced {
			v := pr.CostUSD
			ev.CostUSD = &v
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &PoolEventsPage{
		Total:  total,
		Limit:  limit,
		Offset: offset,
		Events: events,
	}, nil
}

// Members 返回池成员列表及其经 shares 过滤的用量汇总。
func (r *Reader) Members(ctx context.Context, poolID string, from, to int64, pricer Pricer, prices []PriceRule) ([]PoolMember, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT pm.user_id, pm.nickname, pm.joined_at, pm.left_at,
			(SELECT COUNT(*) FROM shares s WHERE s.pool_id = pm.pool_id AND s.user_id = pm.user_id AND s.valid_to IS NULL)
		FROM pool_members pm
		WHERE pm.pool_id = ?
		ORDER BY pm.left_at IS NOT NULL ASC, pm.joined_at ASC
	`, poolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	members := make([]PoolMember, 0)
	idxByUser := map[string]int{}
	for rows.Next() {
		var m PoolMember
		var leftAt sql.NullInt64
		if err := rows.Scan(&m.UserID, &m.Nickname, &m.JoinedAt, &leftAt, &m.ActiveShareCount); err != nil {
			return nil, err
		}
		if leftAt.Valid {
			v := leftAt.Int64
			m.LeftAt = &v
		} else {
			m.Active = true
		}
		idxByUser[m.UserID] = len(members)
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 经 shares 过滤汇总各成员用量与最后共享事件时间。
	where, whereArgs := buildEventWhere(poolID, PoolFilter{From: from, To: to})
	evRows, err := r.db.QueryContext(ctx, `
		SELECT e.user_id, e.effective_ts, e.model,
			e.input_tokens, e.cache_read_tokens, e.cache_write_5m_tokens,
			e.cache_write_1h_tokens, e.output_tokens, e.reasoning_tokens
		FROM events e
		JOIN accounts a ON a.id = e.account_id
		WHERE `+where, whereArgs...)
	if err != nil {
		return nil, err
	}
	defer evRows.Close()
	for evRows.Next() {
		var userID, modelName string
		var effTS int64
		var tok model.Tokens
		if err := evRows.Scan(&userID, &effTS, &modelName,
			&tok.Input, &tok.CacheRead, &tok.CacheWrite5m,
			&tok.CacheWrite1h, &tok.Output, &tok.Reasoning); err != nil {
			return nil, err
		}
		idx, ok := idxByUser[userID]
		if !ok {
			continue
		}
		pr := priceOf(pricer, modelName, effTS, tok, prices)
		members[idx].Usage.Add(tok, pr)
		if effTS > members[idx].LastSharedEventAt {
			members[idx].LastSharedEventAt = effTS
		}
	}
	return members, evRows.Err()
}

// Hosts 仅返回在该拼车池中产生过至少一条未删除共享事件的主机。
// last_shared_event_at 仅来自本池共享事件，不暴露未共享活动。
func (r *Reader) Hosts(ctx context.Context, poolID string, now int64) ([]PoolHost, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT h.user_id, COALESCE(pm.nickname, ''), h.host_id, h.hostname, h.os, h.arch,
			h.agent_version, h.channel, h.update_status,
			h.first_seen, h.last_heartbeat, h.clock_offset,
			h.pending, h.backfilling,
			MAX(e.effective_ts) AS last_shared_event_at
		FROM events e
		JOIN accounts a ON a.id = e.account_id
		JOIN hosts h ON h.user_id = e.user_id AND h.host_id = e.host_id
		LEFT JOIN pool_members pm ON pm.pool_id = ? AND pm.user_id = e.user_id
		WHERE `+shareEventFilterSQL+`
		GROUP BY h.user_id, h.host_id
		ORDER BY last_shared_event_at DESC, h.host_id ASC
	`, poolID, poolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	hosts := make([]PoolHost, 0)
	hostIDCount := map[string]int{}
	for rows.Next() {
		var h PoolHost
		var bf int
		if err := rows.Scan(
			&h.UserID, &h.Nickname, &h.HostID, &h.Hostname, &h.OS, &h.Arch,
			&h.AgentVersion, &h.Channel, &h.UpdateStatus,
			&h.FirstSeen, &h.LastHeartbeat, &h.ClockOffset,
			&h.Pending, &bf,
			&h.LastSharedEventAt,
		); err != nil {
			return nil, err
		}
		h.Backfilling = bf != 0
		h.OnlineStatus = OnlineStatus(h.LastHeartbeat, now)
		h.ClockSkewWarning = ClockSkewWarning(h.ClockOffset)
		hostIDCount[h.HostID]++
		hosts = append(hosts, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range hosts {
		if hostIDCount[hosts[i].HostID] > 1 {
			hosts[i].DuplicateHost = true
		}
	}
	return hosts, nil
}

// Shares 返回拼车池公开的共享起止记录（只包含该池的 shares）。
func (r *Reader) Shares(ctx context.Context, poolID string) ([]PoolShare, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT s.id, s.user_id, COALESCE(pm.nickname, ''),
			a.account_key, a.label, a.provider, a.kind,
			s.created_at, s.valid_from, s.valid_to, s.start_resolved
		FROM shares s
		JOIN accounts a ON a.id = s.account_id
		LEFT JOIN pool_members pm ON pm.pool_id = s.pool_id AND pm.user_id = s.user_id
		WHERE s.pool_id = ?
		ORDER BY s.created_at DESC, s.id DESC
	`, poolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]PoolShare, 0)
	for rows.Next() {
		var ps PoolShare
		var validTo sql.NullInt64
		var resolved int
		if err := rows.Scan(
			&ps.ID, &ps.UserID, &ps.Nickname,
			&ps.AccountKey, &ps.AccountLabel, &ps.Provider, &ps.Kind,
			&ps.CreatedAt, &ps.ValidFrom, &validTo, &resolved,
		); err != nil {
			return nil, err
		}
		if validTo.Valid {
			v := validTo.Int64
			ps.ValidTo = &v
		} else {
			ps.Active = true
		}
		ps.StartResolved = resolved != 0
		ps.Clients = make([]string, 0)
		ps.QuotaPools = make([]string, 0)
		out = append(out, ps)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > 0 {
		clientsByKey, poolsByKey, err := r.loadSharedAccountMeta(ctx, poolID)
		if err != nil {
			return nil, err
		}
		for i := range out {
			out[i].Clients = sortedStringKeys(clientsByKey[out[i].AccountKey])
			out[i].QuotaPools = sortedStringKeys(poolsByKey[out[i].AccountKey])
		}
	}
	return out, nil
}

// Accounts 返回池中已共享过的账号（按 account_key 归并）及其共享用量。
func (r *Reader) Accounts(ctx context.Context, poolID string, from, to int64, pricer Pricer, prices []PriceRule) ([]PoolAccount, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT a.account_key, a.provider, a.kind, a.label, a.plan_tier, a.quota_tier,
			s.user_id, COALESCE(pm.nickname, ''), s.valid_to IS NULL AS is_active
		FROM shares s
		JOIN accounts a ON a.id = s.account_id
		LEFT JOIN pool_members pm ON pm.pool_id = s.pool_id AND pm.user_id = s.user_id
		WHERE s.pool_id = ?
		ORDER BY a.account_key ASC, s.id ASC
	`, poolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	accMap := map[string]*PoolAccount{}
	sharerSeen := map[string]map[string]bool{}
	hasActiveQuotaTier := map[string]bool{}
	for rows.Next() {
		var key, provider, kind, label, planTier, quotaTier, userID, nickname string
		var active int
		if err := rows.Scan(&key, &provider, &kind, &label, &planTier, &quotaTier, &userID, &nickname, &active); err != nil {
			return nil, err
		}
		pa, ok := accMap[key]
		if !ok {
			pa = &PoolAccount{
				AccountKey:     key,
				Provider:       provider,
				Kind:           kind,
				Label:          label,
				PlanTier:       planTier,
				QuotaTier:      quotaTier,
				Clients:        make([]string, 0),
				QuotaPools:     make([]string, 0),
				QuotaGroupID:   "default:" + key,
				QuotaGroupName: label,
				ActiveSharers:  make([]SharerRef, 0),
			}
			accMap[key] = pa
			sharerSeen[key] = map[string]bool{}
			if active != 0 && quotaTier != "" {
				hasActiveQuotaTier[key] = true
			}
		} else {
			if pa.PlanTier == "" && planTier != "" {
				pa.PlanTier = planTier
			}
			if quotaTier != "" {
				if active != 0 && !hasActiveQuotaTier[key] {
					pa.QuotaTier = quotaTier
					hasActiveQuotaTier[key] = true
				} else if pa.QuotaTier == "" {
					pa.QuotaTier = quotaTier
				}
			}
		}
		if active != 0 && !sharerSeen[key][userID] {
			sharerSeen[key][userID] = true
			pa.ActiveSharers = append(pa.ActiveSharers, SharerRef{UserID: userID, Nickname: nickname})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, pa := range accMap {
		eff, src := pricing.ResolveQuotaTier(model.Provider(pa.Provider), pa.QuotaTier, pa.PlanTier)
		pa.EffectiveQuotaTier = eff
		pa.QuotaTierSource = src
	}

	// 关联当前有效的手动合并额度组。
	qgRows, err := r.db.QueryContext(ctx, `
		SELECT qg.id, qg.name, qga.account_key
		FROM quota_groups qg
		JOIN quota_group_accounts qga ON qga.group_id = qg.id
		WHERE qg.pool_id = ? AND qga.valid_to IS NULL
	`, poolID)
	if err != nil {
		return nil, err
	}
	defer qgRows.Close()
	for qgRows.Next() {
		var qgID, qgName, accKey string
		if err := qgRows.Scan(&qgID, &qgName, &accKey); err != nil {
			return nil, err
		}
		if pa, ok := accMap[accKey]; ok {
			pa.QuotaGroupID = qgID
			pa.QuotaGroupName = qgName
		}
	}
	if err := qgRows.Err(); err != nil {
		return nil, err
	}

	// 经 shares 过滤累加账号用量、客户端与最近使用时间。
	where, whereArgs := buildEventWhere(poolID, PoolFilter{From: from, To: to})
	evRows, err := r.db.QueryContext(ctx, `
		SELECT a.account_key, e.client, e.effective_ts, e.model,
			e.input_tokens, e.cache_read_tokens, e.cache_write_5m_tokens,
			e.cache_write_1h_tokens, e.output_tokens, e.reasoning_tokens
		FROM events e
		JOIN accounts a ON a.id = e.account_id
		WHERE `+where, whereArgs...)
	if err != nil {
		return nil, err
	}
	defer evRows.Close()
	clientsByKey := map[string]map[string]bool{}
	for evRows.Next() {
		var accKey, client, modelName string
		var effTS int64
		var tok model.Tokens
		if err := evRows.Scan(&accKey, &client, &effTS, &modelName,
			&tok.Input, &tok.CacheRead, &tok.CacheWrite5m,
			&tok.CacheWrite1h, &tok.Output, &tok.Reasoning); err != nil {
			return nil, err
		}
		if pa, ok := accMap[accKey]; ok {
			pa.Usage.Add(tok, priceOf(pricer, modelName, effTS, tok, prices))
			if effTS > pa.LastUsedAt {
				pa.LastUsedAt = effTS
			}
			if client != "" {
				if clientsByKey[accKey] == nil {
					clientsByKey[accKey] = map[string]bool{}
				}
				clientsByKey[accKey][client] = true
			}
		}
	}
	if err := evRows.Err(); err != nil {
		return nil, err
	}

	// 经 shares 过滤补充共享观测中的客户端与官方额度池（若存在 from/to 区间筛选，客户端和额度池仍反映本池共享账号元数据）。
	if len(accMap) > 0 {
		obsClients, obsPools, err := r.loadSharedAccountMeta(ctx, poolID)
		if err != nil {
			return nil, err
		}
		for k, pa := range accMap {
			mergedClients := clientsByKey[k]
			if mergedClients == nil {
				mergedClients = map[string]bool{}
			}
			for c := range obsClients[k] {
				mergedClients[c] = true
			}
			pa.Clients = sortedStringKeys(mergedClients)
			pa.QuotaPools = sortedStringKeys(obsPools[k])
		}
	}

	out := make([]PoolAccount, 0, len(accMap))
	for _, pa := range accMap {
		out = append(out, *pa)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Usage.TotalTokens != out[j].Usage.TotalTokens {
			return out[i].Usage.TotalTokens > out[j].Usage.TotalTokens
		}
		return out[i].AccountKey < out[j].AccountKey
	})
	return out, nil
}

// QuotaGroups 返回池内的全部额度组（手动合并组 + 未合并账号的默认单账号组）。
func (r *Reader) QuotaGroups(ctx context.Context, poolID string) ([]QuotaGroup, error) {
	// 先取出池内已共享过的账号元数据（严格来自 shares）。
	accMeta := map[string]struct {
		provider string
		kind     string
		label    string
	}{}
	sRows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT a.account_key, a.provider, a.kind, a.label
		FROM shares s
		JOIN accounts a ON a.id = s.account_id
		WHERE s.pool_id = ?
	`, poolID)
	if err != nil {
		return nil, err
	}
	defer sRows.Close()
	for sRows.Next() {
		var key, prov, kind, label string
		if err := sRows.Scan(&key, &prov, &kind, &label); err != nil {
			return nil, err
		}
		accMeta[key] = struct{ provider, kind, label string }{prov, kind, label}
	}
	if err := sRows.Err(); err != nil {
		return nil, err
	}

	groups := make([]QuotaGroup, 0)
	groupMap := map[string]*QuotaGroup{}
	qgRows, err := r.db.QueryContext(ctx, `
		SELECT id, provider, name
		FROM quota_groups
		WHERE pool_id = ?
		ORDER BY created_at ASC, id ASC
	`, poolID)
	if err != nil {
		return nil, err
	}
	defer qgRows.Close()
	for qgRows.Next() {
		var g QuotaGroup
		if err := qgRows.Scan(&g.ID, &g.Provider, &g.Name); err != nil {
			return nil, err
		}
		g.Accounts = make([]QuotaGroupAccount, 0)
		groups = append(groups, g)
		groupMap[g.ID] = &groups[len(groups)-1]
	}
	if err := qgRows.Err(); err != nil {
		return nil, err
	}

	activeInCustom := map[string]bool{}
	qgaRows, err := r.db.QueryContext(ctx, `
		SELECT qga.group_id, qga.account_key, qga.valid_from, qga.valid_to
		FROM quota_group_accounts qga
		JOIN quota_groups qg ON qg.id = qga.group_id
		WHERE qg.pool_id = ?
		ORDER BY qga.id ASC
	`, poolID)
	if err != nil {
		return nil, err
	}
	defer qgaRows.Close()
	for qgaRows.Next() {
		var gid, accKey string
		var vf int64
		var vt sql.NullInt64
		if err := qgaRows.Scan(&gid, &accKey, &vf, &vt); err != nil {
			return nil, err
		}
		g := groupMap[gid]
		if g == nil {
			continue
		}
		qga := QuotaGroupAccount{
			AccountKey: accKey,
			Label:      accMeta[accKey].label,
			Provider:   accMeta[accKey].provider,
			Kind:       accMeta[accKey].kind,
			ValidFrom:  vf,
		}
		if vt.Valid {
			v := vt.Int64
			qga.ValidTo = &v
		} else {
			activeInCustom[accKey] = true
		}
		g.Accounts = append(g.Accounts, qga)
	}
	if err := qgaRows.Err(); err != nil {
		return nil, err
	}

	// 为未归入任何活跃合并组的已共享账号补充默认单账号额度组。
	keys := make([]string, 0, len(accMeta))
	for k := range accMeta {
		if !activeInCustom[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		m := accMeta[k]
		groups = append(groups, QuotaGroup{
			ID:        "default:" + k,
			Provider:  m.provider,
			Name:      m.label,
			IsDefault: true,
			Accounts: []QuotaGroupAccount{{
				AccountKey: k,
				Label:      m.label,
				Provider:   m.provider,
				Kind:       m.kind,
				ValidFrom:  0,
			}},
		})
	}
	return groups, nil
}

// SharedObservations 返回经 shares 过滤的拼车池配额观测（供 cycles 模块使用）。
func (r *Reader) SharedObservations(ctx context.Context, poolID string, from, to int64) ([]PoolObservation, error) {
	conds := []string{shareObsFilterSQL}
	args := []any{poolID}
	if from > 0 {
		conds = append(conds, "o.effective_observed_at >= ?")
		args = append(args, from)
	}
	if to > 0 {
		conds = append(conds, "o.effective_observed_at < ?")
		args = append(args, to)
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT o.id, o.user_id, o.host_id, a.account_key,
			o.quota_pool, o.used_fraction, o.reset_at, o.window_minutes,
			o.observed_at, o.clock_offset, o.effective_observed_at,
			o.client, o.disabled, o.plan_tier
		FROM quota_observations o
		JOIN accounts a ON a.id = o.account_id
		WHERE `+strings.Join(conds, " AND ")+`
		ORDER BY o.effective_observed_at ASC, o.id ASC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]PoolObservation, 0)
	for rows.Next() {
		var ob PoolObservation
		var disabled int
		if err := rows.Scan(
			&ob.ID, &ob.UserID, &ob.HostID, &ob.AccountKey,
			&ob.QuotaPool, &ob.UsedFraction, &ob.ResetAt, &ob.WindowMinutes,
			&ob.ObservedAt, &ob.ClockOffset, &ob.EffectiveObservedAt,
			&ob.Client, &disabled, &ob.PlanTier,
		); err != nil {
			return nil, err
		}
		ob.Disabled = disabled != 0
		out = append(out, ob)
	}
	return out, rows.Err()
}

// SharedObservationsForAccounts 返回经 shares 过滤、指定 account_key 且 reset_at > minResetAt 的有效观测，
// 供登录账号在缺乏自身 7d 观测时复用同额度组的 7d 周期起点。
func (r *Reader) SharedObservationsForAccounts(ctx context.Context, poolID string, accountKeys []string, minResetAt int64) ([]PoolObservation, error) {
	if len(accountKeys) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(accountKeys))
	args := make([]any, 0, len(accountKeys)+2)
	args = append(args, poolID, minResetAt)
	for i, k := range accountKeys {
		placeholders[i] = "?"
		args = append(args, k)
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT o.id, o.user_id, o.host_id, a.account_key,
			o.quota_pool, o.used_fraction, o.reset_at, o.window_minutes,
			o.observed_at, o.clock_offset, o.effective_observed_at,
			o.client, o.disabled, o.plan_tier
		FROM quota_observations o
		JOIN accounts a ON a.id = o.account_id
		WHERE `+shareObsFilterSQL+`
			AND o.disabled = 0
			AND o.used_fraction > 0
			AND o.reset_at > ?
			AND a.account_key IN (`+strings.Join(placeholders, ",")+`)
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]PoolObservation, 0)
	for rows.Next() {
		var ob PoolObservation
		var disabled int
		if err := rows.Scan(
			&ob.ID, &ob.UserID, &ob.HostID, &ob.AccountKey,
			&ob.QuotaPool, &ob.UsedFraction, &ob.ResetAt, &ob.WindowMinutes,
			&ob.ObservedAt, &ob.ClockOffset, &ob.EffectiveObservedAt,
			&ob.Client, &disabled, &ob.PlanTier,
		); err != nil {
			return nil, err
		}
		ob.Disabled = disabled != 0
		out = append(out, ob)
	}
	return out, rows.Err()
}

// RejectedEvents 返回经 shares 严格过滤的池级被拒事件（供 cycles 精确判定受影响周期）。
// 归属已知账号的被拒事件必须命中该账号在该池的有效共享段；无已知账号归属的被拒事件
// 仅在主机已为该池贡献过共享用量且该用户在该时刻存在有效共享段时返回，且绝不暴露未共享 account_key。
func (r *Reader) RejectedEvents(ctx context.Context, poolID string, from, to int64) ([]RejectedEvent, error) {
	conds := []string{`(
		(re.account_id IS NOT NULL AND EXISTS (
			SELECT 1 FROM shares s
			WHERE s.pool_id = ?
				AND s.user_id = re.user_id
				AND s.account_id = re.account_id
				AND re.event_ts >= s.valid_from
				AND (s.valid_to IS NULL OR re.event_ts < s.valid_to)
		))
		OR
		(re.account_id IS NULL
			AND EXISTS (
				SELECT 1 FROM events e
				JOIN accounts a2 ON a2.id = e.account_id
				WHERE e.user_id = re.user_id
					AND e.host_id = re.host_id
					AND e.deleted = 0
					AND ` + ValidEventAttributionSQL("e", "a2") + `
					AND EXISTS (
						SELECT 1 FROM shares s2
						WHERE s2.pool_id = ?
							AND s2.user_id = e.user_id
							AND s2.account_id = e.account_id
							AND e.effective_ts >= s2.valid_from
							AND (s2.valid_to IS NULL OR e.effective_ts < s2.valid_to)
					)
			)
			AND EXISTS (
				SELECT 1 FROM shares s3
				WHERE s3.pool_id = ?
					AND s3.user_id = re.user_id
					AND re.event_ts >= s3.valid_from
					AND (s3.valid_to IS NULL OR re.event_ts < s3.valid_to)
			)
		)
	)`}
	args := []any{poolID, poolID, poolID}
	if from > 0 {
		conds = append(conds, "re.event_ts >= ?")
		args = append(args, from)
	}
	if to > 0 {
		conds = append(conds, "re.event_ts < ?")
		args = append(args, to)
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT re.host_id, re.user_id,
			CASE WHEN re.account_id IS NOT NULL THEN COALESCE(a.account_key, '') ELSE '' END AS account_key,
			re.event_ts
		FROM rejected_events re
		LEFT JOIN accounts a ON a.id = re.account_id
		WHERE `+strings.Join(conds, " AND ")+`
		ORDER BY re.event_ts ASC, re.id ASC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]RejectedEvent, 0)
	for rows.Next() {
		var rej RejectedEvent
		if err := rows.Scan(&rej.HostID, &rej.UserID, &rej.AccountKey, &rej.At); err != nil {
			return nil, err
		}
		out = append(out, rej)
	}
	return out, rows.Err()
}

func (r *Reader) membersMeta(ctx context.Context, poolID string) ([]PoolMember, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT pm.user_id, pm.nickname, pm.joined_at, pm.left_at
		FROM pool_members pm
		WHERE pm.pool_id = ?
		ORDER BY pm.left_at IS NOT NULL ASC, pm.joined_at ASC
	`, poolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	members := make([]PoolMember, 0)
	for rows.Next() {
		var m PoolMember
		var leftAt sql.NullInt64
		if err := rows.Scan(&m.UserID, &m.Nickname, &m.JoinedAt, &leftAt); err != nil {
			return nil, err
		}
		if leftAt.Valid {
			v := leftAt.Int64
			m.LeftAt = &v
		} else {
			m.Active = true
		}
		members = append(members, m)
	}
	return members, rows.Err()
}

// LoadCycleInput 经由本只读入口一次性装载周期与份额计算所需的全部已过滤数据。
// 为保证 10 万事件下的查询性能，只扫描一次 events 表，并直接由此次扫描结果推导产生过共享用量的主机。
func (r *Reader) LoadCycleInput(ctx context.Context, poolID string, from, to int64, quotaGroupID, quotaPool string, now int64, pricer Pricer, prices []PriceRule) (*CycleInput, error) {
	members, err := r.membersMeta(ctx, poolID)
	if err != nil {
		return nil, err
	}
	nickByUser := make(map[string]string, len(members))
	for _, m := range members {
		nickByUser[m.UserID] = m.Nickname
	}
	shares, err := r.Shares(ctx, poolID)
	if err != nil {
		return nil, err
	}
	groups, err := r.QuotaGroups(ctx, poolID)
	if err != nil {
		return nil, err
	}
	obs, err := r.SharedObservations(ctx, poolID, from, to)
	if err != nil {
		return nil, err
	}
	rejected, err := r.RejectedEvents(ctx, poolID, from, to)
	if err != nil {
		return nil, err
	}
	markers, err := r.incompleteMarkers(ctx, poolID)
	if err != nil {
		return nil, err
	}

	// 严格经 shares 过滤读取池内已共享账号的手动套餐档位（活跃共享优先）。
	accountTiers := make(map[string]string)
	tRows, err := r.db.QueryContext(ctx, `
		SELECT a.account_key, a.quota_tier
		FROM shares s
		JOIN accounts a ON a.id = s.account_id
		WHERE s.pool_id = ? AND a.quota_tier != ''
		ORDER BY a.account_key ASC, (s.valid_to IS NULL) DESC, s.id DESC
	`, poolID)
	if err != nil {
		return nil, err
	}
	for tRows.Next() {
		var accKey, qTier string
		if err := tRows.Scan(&accKey, &qTier); err != nil {
			tRows.Close()
			return nil, err
		}
		if _, exists := accountTiers[accKey]; !exists {
			accountTiers[accKey] = qTier
		}
	}
	if err := tRows.Err(); err != nil {
		tRows.Close()
		return nil, err
	}
	tRows.Close()

	where, whereArgs := buildEventWhere(poolID, PoolFilter{From: from, To: to, QuotaGroupID: quotaGroupID})
	rows, err := r.db.QueryContext(ctx, `
		SELECT e.event_id, e.ts, e.effective_ts, e.clock_offset,
			e.user_id, e.host_id,
			e.client, e.client_version, e.parser_version,
			a.account_key, e.account_confidence,
			e.model, e.model_inferred, e.session,
			e.input_tokens, e.cache_read_tokens, e.cache_write_5m_tokens,
			e.cache_write_1h_tokens, e.output_tokens, e.reasoning_tokens
		FROM events e
		JOIN accounts a ON a.id = e.account_id
		WHERE `+where+`
		ORDER BY e.effective_ts ASC, e.id ASC
	`, whereArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type uhKey struct{ userID, hostID string }
	hostLastShared := make(map[uhKey]int64)
	events := make([]PoolEvent, 0)
	for rows.Next() {
		var ev PoolEvent
		var modelInferred int
		if err := rows.Scan(
			&ev.EventID, &ev.TS, &ev.EffectiveTS, &ev.ClockOffset,
			&ev.UserID, &ev.HostID,
			&ev.Client, &ev.ClientVersion, &ev.ParserVersion,
			&ev.AccountKey, &ev.Confidence,
			&ev.Model, &modelInferred, &ev.Session,
			&ev.Input, &ev.CacheRead, &ev.CacheWrite5m,
			&ev.CacheWrite1h, &ev.Output, &ev.Reasoning,
		); err != nil {
			return nil, err
		}
		ev.ModelInferred = modelInferred != 0
		ev.TotalTokens = ev.Tokens.Total()
		events = append(events, ev)

		k := uhKey{userID: ev.UserID, hostID: ev.HostID}
		if prev, ok := hostLastShared[k]; !ok || ev.EffectiveTS > prev {
			hostLastShared[k] = ev.EffectiveTS
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 只按主键读取在本次 shares 过滤扫描中实际贡献过共享事件的主机元数据（零泄漏且免二次扫 events）。
	hosts := make([]PoolHost, 0, len(hostLastShared))
	hostIDCount := make(map[string]int, len(hostLastShared))
	for k, lastShared := range hostLastShared {
		var h PoolHost
		var bf int
		err := r.db.QueryRowContext(ctx, `
			SELECT hostname, os, arch, agent_version, channel, update_status,
				first_seen, last_heartbeat, clock_offset, pending, backfilling
			FROM hosts
			WHERE user_id = ? AND host_id = ?
		`, k.userID, k.hostID).Scan(
			&h.Hostname, &h.OS, &h.Arch, &h.AgentVersion, &h.Channel, &h.UpdateStatus,
			&h.FirstSeen, &h.LastHeartbeat, &h.ClockOffset, &h.Pending, &bf,
		)
		if err != nil {
			continue
		}
		h.UserID = k.userID
		h.Nickname = nickByUser[k.userID]
		h.HostID = k.hostID
		h.LastSharedEventAt = lastShared
		h.Backfilling = bf != 0
		h.OnlineStatus = OnlineStatus(h.LastHeartbeat, now)
		h.ClockSkewWarning = ClockSkewWarning(h.ClockOffset)
		hostIDCount[h.HostID]++
		hosts = append(hosts, h)
	}
	for i := range hosts {
		if hostIDCount[hosts[i].HostID] > 1 {
			hosts[i].DuplicateHost = true
		}
	}
	sort.Slice(hosts, func(i, j int) bool {
		if hosts[i].LastSharedEventAt != hosts[j].LastSharedEventAt {
			return hosts[i].LastSharedEventAt > hosts[j].LastSharedEventAt
		}
		return hosts[i].HostID < hosts[j].HostID
	})

	return &CycleInput{
		PoolID:            poolID,
		Members:           members,
		Hosts:             hosts,
		AccountTiers:      accountTiers,
		Shares:            shares,
		QuotaGroups:       groups,
		Events:            events,
		Observations:      obs,
		RejectedEvents:    rejected,
		IncompleteMarkers: markers,
		Prices:            prices,
		From:              from,
		To:                to,
		QuotaGroupID:      quotaGroupID,
		QuotaPool:         quotaPool,
	}, nil
}

// AffectedPoolsForHost 返回某主机已贡献过共享事件的全部拼车池 ID（仅用于周期缓存失效，不触发 SSE）。
func (r *Reader) AffectedPoolsForHost(ctx context.Context, userID, hostID string) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT s.pool_id
		FROM shares s
		JOIN pools p ON p.id = s.pool_id
		WHERE s.user_id = ?
			AND p.disabled_at IS NULL
			AND EXISTS (
				SELECT 1 FROM events e
				JOIN accounts a ON a.id = e.account_id
				WHERE e.user_id = s.user_id
					AND e.host_id = ?
					AND e.account_id = s.account_id
					AND e.deleted = 0
					AND `+ValidEventAttributionSQL("e", "a")+`
					AND e.effective_ts >= s.valid_from
					AND (s.valid_to IS NULL OR e.effective_ts < s.valid_to)
			)
	`, userID, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		out = append(out, pid)
	}
	return out, rows.Err()
}

// AffectedPoolsForTimestamp 返回某个人账号在给定时间点命中的全部拼车池 ID，
// 供 SSE 严格按共享隔离决定是否推送。
func (r *Reader) AffectedPoolsForTimestamp(ctx context.Context, userID string, accountID int64, ts int64) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT s.pool_id
		FROM shares s
		JOIN pools p ON p.id = s.pool_id
		WHERE s.user_id = ?
			AND s.account_id = ?
			AND p.disabled_at IS NULL
			AND ? >= s.valid_from
			AND (s.valid_to IS NULL OR ? < s.valid_to)
	`, userID, accountID, ts, ts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		out = append(out, pid)
	}
	return out, rows.Err()
}

// AffectedPoolsForRange 返回与时间段 [fromTS, toTS) 存在交集的共享拼车池 ID。
func (r *Reader) AffectedPoolsForRange(ctx context.Context, userID string, accountID int64, fromTS, toTS int64) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT s.pool_id
		FROM shares s
		JOIN pools p ON p.id = s.pool_id
		WHERE s.user_id = ?
			AND s.account_id = ?
			AND p.disabled_at IS NULL
			AND s.valid_from < ?
			AND (s.valid_to IS NULL OR s.valid_to > ?)
	`, userID, accountID, toTS, fromTS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		out = append(out, pid)
	}
	return out, rows.Err()
}

// AffectedPoolsForAccount 返回某个人账号存在共享记录的全部未停用拼车池 ID（严格经 shares 过滤）。
func (r *Reader) AffectedPoolsForAccount(ctx context.Context, userID string, accountID int64) ([]string, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT DISTINCT s.pool_id
		FROM shares s
		JOIN pools p ON p.id = s.pool_id
		WHERE s.user_id = ?
			AND s.account_id = ?
			AND p.disabled_at IS NULL
	`, userID, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var pid string
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		out = append(out, pid)
	}
	return out, rows.Err()
}
