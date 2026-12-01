package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

const (
	dayMs              = 24 * 3600 * 1000
	weekMs             = 7 * dayMs
	shareAdvanceWindow = 24 * 3600 * 1000
)

func readIngestBody(r *http.Request) ([]byte, int, string, string) {
	// 压缩前长度限制：严格不超过 protocol.MaxBodyBytes (1 MiB)。
	raw, err := io.ReadAll(io.LimitReader(r.Body, protocol.MaxBodyBytes+1))
	if err != nil {
		return nil, http.StatusBadRequest, "bad_request", "读取请求体失败"
	}
	if len(raw) > protocol.MaxBodyBytes {
		return nil, http.StatusRequestEntityTooLarge, "payload_too_large", "请求体超过 1 MiB 上限"
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, http.StatusBadRequest, "bad_request", "gzip 解压失败"
		}
		defer gz.Close()
		uncompressed, err := io.ReadAll(io.LimitReader(gz, protocol.MaxBodyBytes+1))
		if err != nil {
			return nil, http.StatusBadRequest, "bad_request", "gzip 解压读取失败"
		}
		if len(uncompressed) > protocol.MaxBodyBytes {
			return nil, http.StatusRequestEntityTooLarge, "payload_too_large", "解压后请求体超过 1 MiB 上限"
		}
		return uncompressed, 0, "", ""
	}
	return raw, 0, "", ""
}

func (s *Server) latestVersions() map[string]string {
	if s.latestVer != nil {
		return s.latestVer.LatestVersions()
	}
	// 可选回退：如果 download_dir 下存在 latest.json（map[string]string），读取返回。
	dl := s.cfgMgr.Current().DownloadDir
	if dl == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(dl, "latest.json"))
	if err != nil {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil || len(m) == 0 {
		return nil
	}
	return m
}

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r, false) {
		return
	}
	userID, ok := s.authUserByBearer(w, r)
	if !ok {
		return
	}

	body, status, errCode, errMsg := readIngestBody(r)
	if status != 0 {
		writeError(w, status, errCode, errMsg)
		return
	}
	var req protocol.IngestRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	if req.Protocol < minSupportedProtocol {
		writeError(w, http.StatusUpgradeRequired, "upgrade_required", "上报协议版本过旧，请升级客户端")
		return
	}
	if req.Protocol > protocol.Version {
		writeError(w, http.StatusBadRequest, "unsupported_protocol", "不支持的协议版本")
		return
	}
	if len(req.Events)+len(req.Observations) > protocol.MaxItems {
		writeError(w, http.StatusBadRequest, "too_many_items", "单次上报超过 2000 条上限")
		return
	}
	hostID := strings.TrimSpace(req.Heartbeat.HostID)
	if hostID == "" || len(hostID) > maxTextRunes {
		writeError(w, http.StatusBadRequest, "bad_request", "heartbeat.host_id 无效")
		return
	}

	ctx := r.Context()
	now := s.now().UnixMilli()
	utcDay := time.UnixMilli(now).UTC().Format("2006-01-02")

	var hostClockOffset int64
	if req.SentAt > 0 {
		hostClockOffset = req.SentAt - now
	}
	hostname := truncateRunes(req.Heartbeat.Hostname, maxTextRunes)
	parseErrBytes, _ := json.Marshal(req.Heartbeat.ParseErrors)
	if len(req.Heartbeat.ParseErrors) == 0 {
		parseErrBytes = []byte("{}")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "开启事务失败")
		return
	}
	defer tx.Rollback()

	// 1. Upsert 主机记录，并获取新主机补录配额余额。
	var backfillRem int64
	err = tx.QueryRowContext(ctx, `
		SELECT backfill_quota_remaining FROM hosts WHERE user_id = ? AND host_id = ?
	`, userID, hostID).Scan(&backfillRem)
	backfillingInt := 0
	if req.Heartbeat.Backfilling {
		backfillingInt = 1
	}
	if errors.Is(err, sql.ErrNoRows) {
		backfillRem = s.backfillQuota
		_, err = tx.ExecContext(ctx, `
			INSERT INTO hosts (
				user_id, host_id, hostname, os, arch, agent_version, channel,
				first_seen, last_heartbeat, last_event_at, clock_offset,
				rejected_count, corrected_count, update_status, parse_errors_json,
				pending, backfilling, backfill_quota_remaining
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, 0, 0, ?, ?, ?, ?, ?)
		`, userID, hostID, hostname, truncateRunes(req.Heartbeat.OS, 32), truncateRunes(req.Heartbeat.Arch, 32),
			truncateRunes(req.Heartbeat.AgentVersion, 32), truncateRunes(req.Heartbeat.Channel, 16),
			now, now, hostClockOffset,
			truncateRunes(req.Heartbeat.UpdateStatus, 128), string(parseErrBytes),
			req.Heartbeat.Pending, backfillingInt, backfillRem)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "写入主机记录失败")
			return
		}
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询主机记录失败")
		return
	} else {
		_, err = tx.ExecContext(ctx, `
			UPDATE hosts SET
				hostname = ?, os = ?, arch = ?, agent_version = ?, channel = ?,
				last_heartbeat = ?, clock_offset = ?, update_status = ?,
				parse_errors_json = ?, pending = ?, backfilling = ?
			WHERE user_id = ? AND host_id = ?
		`, hostname, truncateRunes(req.Heartbeat.OS, 32), truncateRunes(req.Heartbeat.Arch, 32),
			truncateRunes(req.Heartbeat.AgentVersion, 32), truncateRunes(req.Heartbeat.Channel, 16),
			now, hostClockOffset, truncateRunes(req.Heartbeat.UpdateStatus, 128),
			string(parseErrBytes), req.Heartbeat.Pending, backfillingInt,
			userID, hostID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "更新主机记录失败")
			return
		}
	}

	// 2. 校验当日事件配额（仅对携带事件的批次限制；纯心跳与配额观测始终放行）。
	var dailyUsed int64
	if err := tx.QueryRowContext(ctx, `
		SELECT count FROM daily_ingest_counters WHERE user_id = ? AND day = ?
	`, userID, utcDay).Scan(&dailyUsed); err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询配额失败")
		return
	}
	if len(req.Events) > 0 && dailyUsed >= s.dailyQuota && backfillRem <= 0 {
		// 心跳仍提交，事件拒绝并返回 429。
		_ = tx.Commit()
		writeError(w, http.StatusTooManyRequests, "daily_quota_exceeded", "已达单空间每日事件上限，请次日继续上报")
		return
	}

	// 3. Upsert 本批引用的账号，并装载该用户已有账号映射。
	accountIDs := map[string]int64{}
	accRows, err := tx.QueryContext(ctx, `SELECT id, account_key FROM accounts WHERE user_id = ?`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询账号失败")
		return
	}
	for accRows.Next() {
		var id int64
		var key string
		if err := accRows.Scan(&id, &key); err != nil {
			accRows.Close()
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描账号失败")
			return
		}
		accountIDs[key] = id
	}
	accRows.Close()

	for _, acc := range req.Accounts {
		key := strings.TrimSpace(acc.Key)
		if key == "" || len(key) > 256 || !isValidProvider(acc.Provider) || !isValidAccountKind(acc.Kind) {
			continue
		}
		label := truncateRunes(acc.Label, 256)
		if label == "" {
			label = key
		}
		planTier := truncateRunes(acc.PlanTier, 64)
		if existingID, exists := accountIDs[key]; exists {
			_, err = tx.ExecContext(ctx, `
				UPDATE accounts
				SET label = CASE WHEN ? != '' THEN ? ELSE label END,
					plan_tier = CASE WHEN ? != '' THEN ? ELSE plan_tier END,
					last_seen = ?
				WHERE id = ?
			`, label, label, planTier, planTier, now, existingID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "更新账号失败")
				return
			}
		} else {
			res, err := tx.ExecContext(ctx, `
				INSERT INTO accounts (user_id, account_key, provider, kind, label, plan_tier, first_seen, last_seen)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			`, userID, key, string(acc.Provider), string(acc.Kind), label, planTier, now, now)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "写入账号失败")
				return
			}
			id, _ := res.LastInsertId()
			accountIDs[key] = id
		}
	}

	// 预加载该主机已有的未知用量手动指定规则，供新入库的 unknown 事件自动应用。
	type assignRule struct {
		client    string
		validFrom int64
		validTo   int64
		accountID int64
	}
	var hostAssignments []assignRule
	if len(req.Events) > 0 {
		arRows, err := tx.QueryContext(ctx, `
			SELECT client, valid_from, valid_to, account_id
			FROM account_assignments
			WHERE user_id = ? AND host_id = ?
			ORDER BY id DESC
		`, userID, hostID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "读取归属规则失败")
			return
		}
		for arRows.Next() {
			var ar assignRule
			if err := arRows.Scan(&ar.client, &ar.validFrom, &ar.validTo, &ar.accountID); err != nil {
				arRows.Close()
				writeError(w, http.StatusInternalServerError, "internal_error", "扫描归属规则失败")
				return
			}
			hostAssignments = append(hostAssignments, ar)
		}
		arRows.Close()
	}

	findManualAssignment := func(client string, effTS int64) (int64, bool) {
		for _, ar := range hostAssignments {
			if ar.client == client && effTS >= ar.validFrom && effTS < ar.validTo {
				return ar.accountID, true
			}
		}
		return 0, false
	}

	var (
		accepted       int
		rejected       []protocol.Reject
		newEventsCount int64
		rejectedCount  int64
		correctedCount int64
		maxEventTS     int64
		affectedPools  = map[string]bool{}
		// 记录触发共享命中的 (accountID, ts)，事务提交后用于精准推送 SSE。
		poolChecks []struct {
			accountID int64
			ts        int64
		}
		quotaExceeded bool
	)

	// 4. 逐条处理事件。
	for i, ev := range req.Events {
		reason := validateEvent(ev, accountIDs)
		if reason != "" {
			rejected = append(rejected, protocol.Reject{Kind: "event", Index: i, Reason: reason})
			rejectedCount++
			continue
		}

		effTS := effectiveTS(ev.TS, ev.ClockOffset)
		var accID sql.NullInt64
		conf := ev.Confidence
		if ev.AccountRef != "" {
			accID = sql.NullInt64{Int64: accountIDs[ev.AccountRef], Valid: true}
		} else if conf == model.ConfidenceUnknown {
			if mid, ok := findManualAssignment(string(ev.Client), effTS); ok {
				accID = sql.NullInt64{Int64: mid, Valid: true}
				conf = model.ConfidenceManual
			}
		}

		// 检查是否已存在同 event_id。
		var (
			exID       int64
			exPV       int
			exDel      int
			exAccID    sql.NullInt64
			exConf     string
			exEffTS    int64
			exTok      model.Tokens
			exModel    string
			exTS       int64
			exClockOff int64
		)
		err := tx.QueryRowContext(ctx, `
			SELECT id, parser_version, deleted, account_id, account_confidence, effective_ts,
				input_tokens, cache_read_tokens, cache_write_5m_tokens,
				cache_write_1h_tokens, output_tokens, reasoning_tokens,
				model, ts, clock_offset
			FROM events
			WHERE user_id = ? AND event_id = ?
		`, userID, ev.EventID).Scan(
			&exID, &exPV, &exDel, &exAccID, &exConf, &exEffTS,
			&exTok.Input, &exTok.CacheRead, &exTok.CacheWrite5m,
			&exTok.CacheWrite1h, &exTok.Output, &exTok.Reasoning,
			&exModel, &exTS, &exClockOff,
		)

		delInt := 0
		if ev.Deleted {
			delInt = 1
		}
		modelInfInt := 0
		if ev.ModelInferred {
			modelInfInt = 1
		}

		if errors.Is(err, sql.ErrNoRows) {
			// 新事件需消耗每日配额或新主机补录配额。
			if dailyUsed+newEventsCount >= s.dailyQuota {
				if backfillRem <= 0 {
					quotaExceeded = true
					break
				}
				backfillRem--
			}
			_, err = tx.ExecContext(ctx, `
				INSERT INTO events (
					user_id, host_id, event_id, ts, clock_offset, effective_ts, received_at,
					client, client_version, parser_version, deleted,
					account_id, account_confidence, model, model_inferred, session,
					input_tokens, cache_read_tokens, cache_write_5m_tokens,
					cache_write_1h_tokens, output_tokens, reasoning_tokens
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, userID, hostID, ev.EventID, ev.TS, ev.ClockOffset, effTS, now,
				string(ev.Client), truncateRunes(ev.ClientVersion, 32), ev.ParserVersion, delInt,
				accID, string(conf), truncateRunes(ev.Model, 128), modelInfInt, truncateRunes(ev.Session, 64),
				ev.Input, ev.CacheRead, ev.CacheWrite5m, ev.CacheWrite1h, ev.Output, ev.Reasoning)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "写入事件失败")
				return
			}
			newEventsCount++
			accepted++
			if !ev.Deleted && effTS > maxEventTS {
				maxEventTS = effTS
			}
			if accID.Valid && !ev.Deleted {
				poolChecks = append(poolChecks, struct {
					accountID int64
					ts        int64
				}{accID.Int64, effTS})
			}
			continue
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "查询既有事件失败")
			return
		}

		// 既有事件处理：
		if ev.ParserVersion < exPV {
			// 旧解析版本直接忽略，但算作 accepted，防止客户端反复重发。
			accepted++
			continue
		}

		if ev.ParserVersion > exPV {
			// 更高解析版本：整条覆盖；若入参归属更低但原事件已有更高可信度，保留更高可信度；
			// 若入参归属非 unknown 且不低于原归属，则更新。
			finalAccID := accID
			finalConf := conf
			if finalConf.Rank() < model.Confidence(exConf).Rank() && exAccID.Valid {
				finalAccID = exAccID
				finalConf = model.Confidence(exConf)
			}
			changed := exDel != delInt || exTok != ev.Tokens || exModel != ev.Model || exTS != ev.TS || exClockOff != ev.ClockOffset
			_, err = tx.ExecContext(ctx, `
				UPDATE events SET
					ts = ?, clock_offset = ?, effective_ts = ?, received_at = ?,
					client = ?, client_version = ?, parser_version = ?, deleted = ?,
					account_id = ?, account_confidence = ?, model = ?, model_inferred = ?, session = ?,
					input_tokens = ?, cache_read_tokens = ?, cache_write_5m_tokens = ?,
					cache_write_1h_tokens = ?, output_tokens = ?, reasoning_tokens = ?
				WHERE id = ?
			`, ev.TS, ev.ClockOffset, effTS, now,
				string(ev.Client), truncateRunes(ev.ClientVersion, 32), ev.ParserVersion, delInt,
				finalAccID, string(finalConf), truncateRunes(ev.Model, 128), modelInfInt, truncateRunes(ev.Session, 64),
				ev.Input, ev.CacheRead, ev.CacheWrite5m, ev.CacheWrite1h, ev.Output, ev.Reasoning,
				exID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "覆盖事件失败")
				return
			}
			if changed {
				correctedCount++
			}
			accepted++
			if !ev.Deleted && effTS > maxEventTS {
				maxEventTS = effTS
			}
			if exAccID.Valid {
				poolChecks = append(poolChecks, struct {
					accountID int64
					ts        int64
				}{exAccID.Int64, exEffTS})
			}
			if finalAccID.Valid {
				poolChecks = append(poolChecks, struct {
					accountID int64
					ts        int64
				}{finalAccID.Int64, effTS})
			}
			continue
		}

		// 同解析版本：按 model.Tokens.Max 整条取舍，deleted 只增不减，归属只按 unknown < manual < inferred < exact 提升。
		mergedTok := exTok.Max(ev.Tokens)
		finalDel := exDel
		delChanged := false
		if ev.Deleted && exDel == 0 {
			finalDel = 1
			delChanged = true
		}
		finalAccID := exAccID
		finalConf := model.Confidence(exConf)
		accPromoted := false
		if accID.Valid && conf.Rank() > finalConf.Rank() {
			finalAccID = accID
			finalConf = conf
			accPromoted = true
		}

		if mergedTok != exTok || delChanged || accPromoted {
			_, err = tx.ExecContext(ctx, `
				UPDATE events SET
					deleted = ?, account_id = ?, account_confidence = ?,
					input_tokens = ?, cache_read_tokens = ?, cache_write_5m_tokens = ?,
					cache_write_1h_tokens = ?, output_tokens = ?, reasoning_tokens = ?,
					received_at = ?
				WHERE id = ?
			`, finalDel, finalAccID, string(finalConf),
				mergedTok.Input, mergedTok.CacheRead, mergedTok.CacheWrite5m,
				mergedTok.CacheWrite1h, mergedTok.Output, mergedTok.Reasoning,
				now, exID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "合并事件失败")
				return
			}
			if delChanged {
				correctedCount++
			}
			if exAccID.Valid {
				poolChecks = append(poolChecks, struct {
					accountID int64
					ts        int64
				}{exAccID.Int64, exEffTS})
			}
			if finalAccID.Valid {
				poolChecks = append(poolChecks, struct {
					accountID int64
					ts        int64
				}{finalAccID.Int64, exEffTS})
			}
		}
		accepted++
	}

	if quotaExceeded {
		_ = tx.Rollback()
		writeError(w, http.StatusTooManyRequests, "daily_quota_exceeded", "已达单空间每日事件上限，请次日继续上报")
		return
	}

	// 5. 逐条处理配额观测，并在 24 小时窗口内前移尚待确定的 7d 共享起点。
	for i, ob := range req.Observations {
		reason := validateObservation(ob, accountIDs)
		if reason != "" {
			rejected = append(rejected, protocol.Reject{Kind: "observation", Index: i, Reason: reason})
			rejectedCount++
			continue
		}
		accID := accountIDs[ob.AccountRef]
		effObsAt := effectiveTS(ob.ObservedAt, ob.ClockOffset)
		disabledInt := 0
		if ob.Disabled {
			disabledInt = 1
		}
		res, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO quota_observations (
				user_id, host_id, account_id, quota_pool,
				used_fraction, reset_at, window_minutes,
				observed_at, clock_offset, effective_observed_at,
				client, disabled, plan_tier, received_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, userID, hostID, accID, truncateRunes(ob.QuotaPool, 128),
			ob.UsedFraction, ob.ResetAt, ob.WindowMin,
			ob.ObservedAt, ob.ClockOffset, effObsAt,
			string(ob.Client), disabledInt, truncateRunes(ob.PlanTier, 64), now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "写入配额观测失败")
			return
		}
		accepted++
		if rowsAff, _ := res.RowsAffected(); rowsAff > 0 {
			if ob.PlanTier != "" {
				_, _ = tx.ExecContext(ctx, `UPDATE accounts SET plan_tier = ? WHERE id = ?`, truncateRunes(ob.PlanTier, 64), accID)
			}
			// 检查是否触发 24 小时内 7d 共享起点前移。
			if !ob.Disabled && ob.ResetAt > effObsAt {
				if winMs, is7d := detect7dWindowMs(ob.WindowMin, ob.QuotaPool); is7d {
					cycleStart := ob.ResetAt - winMs
					advPools, err := advancePendingSharesTx(ctx, tx, userID, accID, cycleStart, ob.ResetAt, now)
					if err != nil {
						writeError(w, http.StatusInternalServerError, "internal_error", "前移共享起点失败")
						return
					}
					for _, pid := range advPools {
						affectedPools[pid] = true
					}
				}
			}
			poolChecks = append(poolChecks, struct {
				accountID int64
				ts        int64
			}{accID, effObsAt})
		}
	}

	// 6. 更新主机计数与配额。
	if newEventsCount > 0 {
		// 先扣当日配额（最多扣到 dailyQuota），超出部分已在循环中扣除 backfillRem。
		addDaily := newEventsCount
		if dailyUsed+addDaily > s.dailyQuota {
			addDaily = s.dailyQuota - dailyUsed
			if addDaily < 0 {
				addDaily = 0
			}
		}
		if addDaily > 0 {
			_, err = tx.ExecContext(ctx, `
				INSERT INTO daily_ingest_counters (user_id, day, count) VALUES (?, ?, ?)
				ON CONFLICT(user_id, day) DO UPDATE SET count = count + excluded.count
			`, userID, utcDay, addDaily)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "更新每日计数失败")
				return
			}
		}
	}
	_, err = tx.ExecContext(ctx, `
		UPDATE hosts SET
			last_event_at = CASE WHEN ? > last_event_at THEN ? ELSE last_event_at END,
			rejected_count = rejected_count + ?,
			corrected_count = corrected_count + ?,
			backfill_quota_remaining = ?
		WHERE user_id = ? AND host_id = ?
	`, maxEventTS, maxEventTS, rejectedCount, correctedCount, backfillRem, userID, hostID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新主机统计失败")
		return
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}

	// 7. 推送 SSE：本人始终收到变更通知；拼车池严格经由 PoolReader 检查确实命中 shares 才推送。
	if accepted > 0 || rejectedCount > 0 {
		s.sse.Publish(SSEEvent{Scope: "user", ID: userID, Reason: "ingest", TS: now})
	}
	for _, pc := range poolChecks {
		pids, err := s.poolRead.AffectedPoolsForTimestamp(ctx, userID, pc.accountID, pc.ts)
		if err == nil {
			for _, pid := range pids {
				affectedPools[pid] = true
			}
		}
	}
	for pid := range affectedPools {
		s.sse.Publish(SSEEvent{Scope: "pool", ID: pid, Reason: "ingest", TS: now})
	}

	writeJSON(w, http.StatusOK, protocol.IngestResponse{
		ServerTime:    now,
		LatestVersion: s.latestVersions(),
		Accepted:      accepted,
		Rejected:      rejected,
	})
}

func validateEvent(ev model.Event, accounts map[string]int64) string {
	if strings.TrimSpace(ev.EventID) == "" || len(ev.EventID) > 256 {
		return "invalid event_id"
	}
	if ev.TS <= 0 {
		return "invalid ts"
	}
	if !isValidClient(ev.Client) {
		return "invalid client"
	}
	if ev.ParserVersion < 1 {
		return "invalid parser_version"
	}
	if !isValidConfidence(ev.Confidence) {
		return "invalid account_confidence"
	}
	if ev.AccountRef == "" {
		if ev.Confidence != model.ConfidenceUnknown {
			return "missing account_ref for non-unknown confidence"
		}
	} else {
		if _, ok := accounts[ev.AccountRef]; !ok {
			return "unknown account_ref"
		}
	}
	if !ev.Deleted {
		if strings.TrimSpace(ev.Model) == "" {
			return "missing model"
		}
		if ev.Input < 0 || ev.CacheRead < 0 || ev.CacheWrite5m < 0 || ev.CacheWrite1h < 0 || ev.Output < 0 || ev.Reasoning < 0 {
			return "negative token count"
		}
	}
	return ""
}

func validateObservation(ob model.Observation, accounts map[string]int64) string {
	if ob.AccountRef == "" {
		return "missing account_ref"
	}
	if _, ok := accounts[ob.AccountRef]; !ok {
		return "unknown account_ref"
	}
	if strings.TrimSpace(ob.QuotaPool) == "" {
		return "missing quota_pool"
	}
	if !isValidClient(ob.Client) {
		return "invalid client"
	}
	if ob.ObservedAt <= 0 {
		return "invalid observed_at"
	}
	if ob.ResetAt < 0 {
		return "invalid reset_at"
	}
	if ob.UsedFraction < 0 || ob.UsedFraction > 1 {
		return "used_fraction out of range"
	}
	return ""
}

// detect7dWindowMs 按 cycles.md 规则识别 7d 窗口长度（优先 window_minutes，其次池名）。
func detect7dWindowMs(windowMin int, quotaPool string) (int64, bool) {
	if windowMin > 0 {
		if windowMin >= 6*24*60 && windowMin <= 8*24*60 {
			return int64(windowMin) * 60 * 1000, true
		}
		return 0, false
	}
	low := strings.ToLower(quotaPool)
	if strings.Contains(low, "7d") || strings.Contains(low, "weekly") || strings.Contains(low, "seven_day") || strings.Contains(low, "7_day") || strings.Contains(low, "week") {
		return weekMs, true
	}
	return 0, false
}

// advancePendingSharesTx 在 24 小时内收到包含共享时刻的 7d 周期观测时，将待定共享的 valid_from 前移到周期起点。
func advancePendingSharesTx(ctx context.Context, tx *sql.Tx, userID string, accountID, cycleStart, resetAt, now int64) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, pool_id, created_at, valid_from
		FROM shares
		WHERE user_id = ? AND account_id = ? AND start_resolved = 0
	`, userID, accountID)
	if err != nil {
		return nil, err
	}
	type pendingShare struct {
		id        int64
		poolID    string
		createdAt int64
		validFrom int64
	}
	var list []pendingShare
	for rows.Next() {
		var ps pendingShare
		if err := rows.Scan(&ps.id, &ps.poolID, &ps.createdAt, &ps.validFrom); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, ps)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var affected []string
	for _, ps := range list {
		// 仅在共享后 24 小时内前移；超过 24 小时后不再前移并固定起点。
		if now > ps.createdAt+shareAdvanceWindow {
			_, _ = tx.ExecContext(ctx, `UPDATE shares SET start_resolved = 1 WHERE id = ?`, ps.id)
			continue
		}
		// 7d 周期必须包含共享时刻：cycleStart <= createdAt < resetAt。
		if cycleStart <= ps.createdAt && ps.createdAt < resetAt {
			newFrom := ps.validFrom
			if cycleStart < newFrom {
				newFrom = cycleStart
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE shares SET valid_from = ?, start_resolved = 1 WHERE id = ?
			`, newFrom, ps.id); err != nil {
				return nil, err
			}
			affected = append(affected, ps.poolID)
		}
	}
	return affected, nil
}

// handleReconcile 按主机、客户端与原始 TS 的 UTC 自然日对账，返回服务端与客户端不一致的日期。
func (s *Server) handleReconcile(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r, false) {
		return
	}
	userID, ok := s.authUserByBearer(w, r)
	if !ok {
		return
	}
	var req protocol.ReconcileRequest
	if err := decodeJSON(r, &req, 2<<20); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "JSON 格式无效")
		return
	}
	if req.Protocol < minSupportedProtocol {
		writeError(w, http.StatusUpgradeRequired, "upgrade_required", "上报协议版本过旧，请升级客户端")
		return
	}
	if req.Protocol > protocol.Version {
		writeError(w, http.StatusBadRequest, "unsupported_protocol", "不支持的协议版本")
		return
	}
	hostID := strings.TrimSpace(req.HostID)
	if hostID == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "缺少 host_id")
		return
	}

	type dcKey struct {
		day    string
		client model.Client
	}
	type tot struct {
		count  int64
		tokens int64
	}
	clientTotals := make(map[dcKey]tot, len(req.Days))
	for _, d := range req.Days {
		k := dcKey{day: d.Day, client: d.Client}
		clientTotals[k] = tot{count: d.Count, tokens: d.Tokens}
	}

	rows, err := s.db.QueryContext(r.Context(), `
		SELECT strftime('%Y-%m-%d', ts / 1000, 'unixepoch') AS day,
			client,
			COUNT(*) AS cnt,
			SUM(input_tokens + cache_read_tokens + cache_write_5m_tokens + cache_write_1h_tokens + output_tokens) AS toks
		FROM events
		WHERE user_id = ? AND host_id = ? AND deleted = 0
		GROUP BY day, client
	`, userID, hostID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "对账查询失败")
		return
	}
	defer rows.Close()

	serverTotals := make(map[dcKey]tot)
	for rows.Next() {
		var day, client string
		var cnt, toks int64
		if err := rows.Scan(&day, &client, &cnt, &toks); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描对账结果失败")
			return
		}
		serverTotals[dcKey{day: day, client: model.Client(client)}] = tot{count: cnt, tokens: toks}
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "读取对账结果失败")
		return
	}

	mismatched := make([]protocol.DayClient, 0)
	seen := map[dcKey]bool{}
	for k, ct := range clientTotals {
		seen[k] = true
		st, exists := serverTotals[k]
		if !exists || st.count != ct.count || st.tokens != ct.tokens {
			mismatched = append(mismatched, protocol.DayClient{Day: k.day, Client: k.client})
		}
	}
	for k := range serverTotals {
		if !seen[k] {
			mismatched = append(mismatched, protocol.DayClient{Day: k.day, Client: k.client})
		}
	}
	sort.Slice(mismatched, func(i, j int) bool {
		if mismatched[i].Day != mismatched[j].Day {
			return mismatched[i].Day < mismatched[j].Day
		}
		return mismatched[i].Client < mismatched[j].Client
	})

	writeJSON(w, http.StatusOK, protocol.ReconcileResponse{
		ServerTime: s.now().UnixMilli(),
		Mismatched: mismatched,
	})
}
