package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
	"tokshare/internal/server/poolread"
)

const (
	dayMs              = 24 * 3600 * 1000
	weekMs             = 7 * dayMs
	shareAdvanceWindow = 24 * 3600 * 1000
)

func readOptionalGzipBody(r *http.Request, maxBytes int64) ([]byte, int, string, string) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		return nil, http.StatusBadRequest, "bad_request", "读取请求体失败"
	}
	if int64(len(raw)) > maxBytes {
		return nil, http.StatusRequestEntityTooLarge, "payload_too_large", "请求体超过上限"
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Content-Encoding")), "gzip") {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, http.StatusBadRequest, "bad_request", "gzip 解压失败"
		}
		defer gz.Close()
		uncompressed, err := io.ReadAll(io.LimitReader(gz, maxBytes+1))
		if err != nil {
			return nil, http.StatusBadRequest, "bad_request", "gzip 解压读取失败"
		}
		if int64(len(uncompressed)) > maxBytes {
			return nil, http.StatusRequestEntityTooLarge, "payload_too_large", "解压后请求体超过上限"
		}
		return uncompressed, 0, "", ""
	}
	return raw, 0, "", ""
}

func (s *Server) latestVersions() map[string]string {
	if s.latestVer != nil {
		return s.latestVer.LatestVersions()
	}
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

	body, status, errCode, errMsg := readOptionalGzipBody(r, protocol.MaxBodyBytes)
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

	// 1. 心跳始终落库（即使事件配额触顶，主机在线状态与心跳时间仍持续更新）。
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

	// 1b. 诊断快照（可选）：仅本人与站点管理员可读，超限丢弃而不拒绝心跳。
	if req.Heartbeat.Diagnostics != nil {
		if raw, err := json.Marshal(req.Heartbeat.Diagnostics); err == nil && len(raw) <= protocol.MaxDiagnosticsBytes {
			if _, err := tx.ExecContext(ctx, `
				UPDATE hosts SET diagnostics_json = ?, diagnostics_at = ? WHERE user_id = ? AND host_id = ?
			`, string(raw), now, userID, hostID); err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "写入诊断快照失败")
				return
			}
		}
	}

	// 2. 读取当日已用事件配额（配额临界时心跳、观测和配额内事件照常入库）。
	var dailyUsed int64
	if err := tx.QueryRowContext(ctx, `
		SELECT count FROM daily_ingest_counters WHERE user_id = ? AND day = ?
	`, userID, utcDay).Scan(&dailyUsed); err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询配额失败")
		return
	}

	// 3. Upsert 本批引用的账号，并装载该用户已有账号映射（含 provider/kind 用于归属校验）。
	accountIDs := map[string]int64{}
	accountInfo := map[string]ingestedAccount{}
	accRows, err := tx.QueryContext(ctx, `SELECT id, account_key, provider, kind FROM accounts WHERE user_id = ?`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询账号失败")
		return
	}
	for accRows.Next() {
		var id int64
		var key, prov, kind string
		if err := accRows.Scan(&id, &key, &prov, &kind); err != nil {
			accRows.Close()
			writeError(w, http.StatusInternalServerError, "internal_error", "扫描账号失败")
			return
		}
		accountIDs[key] = id
		accountInfo[key] = ingestedAccount{id: id, provider: model.Provider(prov), kind: model.AccountKind(kind)}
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
			accountInfo[key] = ingestedAccount{id: id, provider: acc.Provider, kind: acc.Kind}
		}
	}

	// 预加载该主机已有的有效未知用量手动指定规则（过滤掉存量厂商/类型不匹配的失效规则），供新入库的 unknown 事件自动应用。
	type assignRule struct {
		client    string
		validFrom int64
		validTo   int64
		accountID int64
	}
	var hostAssignments []assignRule
	if len(req.Events) > 0 {
		arRows, err := tx.QueryContext(ctx, `
			SELECT aa.client, aa.valid_from, aa.valid_to, aa.account_id
			FROM account_assignments aa
			JOIN accounts a ON a.id = aa.account_id
			WHERE aa.user_id = ? AND aa.host_id = ?
				AND `+poolread.ClientAccountMatchSQL("aa.client", "a.provider", "a.kind")+`
			ORDER BY aa.id DESC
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
		accepted              int
		rejected              []protocol.Reject
		newEventsCount        int64
		permanentRejected     int
		rejectedEventsTouched bool
		correctedCount        int64
		maxEventTS            int64
		affectedPools         = map[string]bool{}
		poolChecks            []struct {
			accountID int64
			ts        int64
		}
		quotaExceeded bool
	)

	clearRejectedEvent := func(eventID string) error {
		if eventID == "" {
			return nil
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM rejected_events WHERE user_id = ? AND event_id = ?`, userID, eventID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			rejectedEventsTouched = true
		}
		return nil
	}

	// 4. 逐条处理事件：合法且在配额内的新事件与所有既有事件更新照常落库；
	//    永久被拒事件记入带时间戳的 rejected_events；配额超出事件以 Retryable=true 返回且绝不记入 rejected_events。
	for i, ev := range req.Events {
		reason := validateEvent(ev, accountInfo)
		if reason != "" {
			rejected = append(rejected, protocol.Reject{Kind: "event", Index: i, Reason: reason})
			permanentRejected++
			rejEvID := strings.TrimSpace(ev.EventID)
			if rejEvID == "" || len(rejEvID) > 256 {
				rejEvID = fmt.Sprintf("__invalid_%d_%d", now, i)
			}
			rejTS := now
			if ev.TS > 0 {
				rejTS = effectiveTS(ev.TS, ev.ClockOffset)
			}
			var rejAccID sql.NullInt64
			rejAccKey := ""
			if id, ok := accountIDs[ev.AccountRef]; ok {
				rejAccID = sql.NullInt64{Int64: id, Valid: true}
				rejAccKey = ev.AccountRef
			}
			_, err := tx.ExecContext(ctx, `
				INSERT INTO rejected_events (user_id, host_id, event_id, account_id, account_key, event_ts, reason, rejected_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(user_id, host_id, event_id) DO UPDATE SET
					account_id = excluded.account_id,
					account_key = excluded.account_key,
					event_ts = excluded.event_ts,
					reason = excluded.reason,
					rejected_at = excluded.rejected_at
			`, userID, hostID, rejEvID, rejAccID, rejAccKey, rejTS, reason, now)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "记录被拒事件失败")
				return
			}
			rejectedEventsTouched = true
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

		var (
			exID       int64
			exHostID   string
			exClient   string
			exPV       int
			exDel      int
			exAccID    sql.NullInt64
			exConf     string
			exProvider string
			exKind     string
			exEffTS    int64
			exTok      model.Tokens
			exModel    string
			exTS       int64
			exClockOff int64
		)
		err := tx.QueryRowContext(ctx, `
			SELECT e.id, e.host_id, e.client, e.parser_version, e.deleted,
				e.account_id, e.account_confidence,
				COALESCE(a.provider, ''), COALESCE(a.kind, ''),
				e.effective_ts,
				e.input_tokens, e.cache_read_tokens, e.cache_write_5m_tokens,
				e.cache_write_1h_tokens, e.output_tokens, e.reasoning_tokens,
				e.model, e.ts, e.clock_offset
			FROM events e
			LEFT JOIN accounts a ON a.id = e.account_id
			WHERE e.user_id = ? AND e.event_id = ?
		`, userID, ev.EventID).Scan(
			&exID, &exHostID, &exClient, &exPV, &exDel,
			&exAccID, &exConf,
			&exProvider, &exKind,
			&exEffTS,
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
			// 新事件按配额接收：配额内的落库；超出的逐条以 Retryable=true 返回（绝不记入 rejected_events）。
			if dailyUsed+newEventsCount >= s.dailyQuota {
				if backfillRem <= 0 {
					quotaExceeded = true
					rejected = append(rejected, protocol.Reject{
						Kind:      "event",
						Index:     i,
						Reason:    "daily_quota_exceeded",
						Retryable: true,
					})
					continue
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
			if err := clearRejectedEvent(ev.EventID); err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "清理被拒事件失败")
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

		// 既有事件被再次合法提交时清除历史被拒记录。
		if err := clearRejectedEvent(ev.EventID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "清理被拒事件失败")
			return
		}

		hostChanged := exHostID != hostID

		if ev.ParserVersion < exPV {
			// 旧解析版本忽略解析值变化；若重装后 host_id 变化则仅迁移归属主机以收敛对账。
			if hostChanged {
				if _, err := tx.ExecContext(ctx, `UPDATE events SET host_id = ? WHERE id = ?`, hostID, exID); err != nil {
					writeError(w, http.StatusInternalServerError, "internal_error", "迁移事件主机失败")
					return
				}
				if exDel == 0 && exEffTS > maxEventTS {
					maxEventTS = exEffTS
				}
				if exAccID.Valid {
					poolChecks = append(poolChecks, struct {
						accountID int64
						ts        int64
					}{exAccID.Int64, exEffTS})
				}
			}
			accepted++
			continue
		}

		effExAccID := exAccID
		effExConf := model.Confidence(exConf)
		if !poolread.IsValidEventAttribution(model.Client(exClient), exAccID.Valid, effExConf, model.Provider(exProvider), model.AccountKind(exKind)) {
			effExAccID = sql.NullInt64{}
			effExConf = model.ConfidenceUnknown
		}

		if ev.ParserVersion > exPV {
			finalAccID := accID
			finalConf := conf
			if finalConf.Rank() < effExConf.Rank() && effExAccID.Valid {
				finalAccID = effExAccID
				finalConf = effExConf
			}
			changed := exDel != delInt || exTok != ev.Tokens || exModel != ev.Model || exTS != ev.TS || exClockOff != ev.ClockOffset
			_, err = tx.ExecContext(ctx, `
				UPDATE events SET
					host_id = ?, ts = ?, clock_offset = ?, effective_ts = ?, received_at = ?,
					client = ?, client_version = ?, parser_version = ?, deleted = ?,
					account_id = ?, account_confidence = ?, model = ?, model_inferred = ?, session = ?,
					input_tokens = ?, cache_read_tokens = ?, cache_write_5m_tokens = ?,
					cache_write_1h_tokens = ?, output_tokens = ?, reasoning_tokens = ?
				WHERE id = ?
			`, hostID, ev.TS, ev.ClockOffset, effTS, now,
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

		// 同解析版本：整条取舍（Total 较大者优先，与到达顺序无关），deleted 只增不减，归属只提升，重装后 host_id 变化时迁移归属主机。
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
		if accID.Valid && conf.Rank() > effExConf.Rank() {
			finalAccID = accID
			finalConf = conf
			accPromoted = true
		}

		if mergedTok != exTok || delChanged || accPromoted || hostChanged {
			_, err = tx.ExecContext(ctx, `
				UPDATE events SET
					host_id = ?, deleted = ?, account_id = ?, account_confidence = ?,
					input_tokens = ?, cache_read_tokens = ?, cache_write_5m_tokens = ?,
					cache_write_1h_tokens = ?, output_tokens = ?, reasoning_tokens = ?,
					received_at = ?
				WHERE id = ?
			`, hostID, finalDel, finalAccID, string(finalConf),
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
			if hostChanged && finalDel == 0 && exEffTS > maxEventTS {
				maxEventTS = exEffTS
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

	// 5. 配额观测始终处理并落库；非法观测仅在 rejected 返回，不计入 hosts.rejected_count。
	//    仅对 used_fraction > 0 的有效 7d 观测触发 24 小时内起点前移（排除滑动 reset）。
	for i, ob := range req.Observations {
		reason := validateObservation(ob, accountIDs)
		if reason != "" {
			rejected = append(rejected, protocol.Reject{Kind: "observation", Index: i, Reason: reason})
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
			if !ob.Disabled && ob.UsedFraction > 0 && ob.ResetAt > effObsAt {
				if winMs, is7d := is7dWindow(ob.WindowMin, ob.QuotaPool); is7d {
					cycleStart := ob.ResetAt - winMs
					advPools, err := advancePendingSharesTx(ctx, tx, userID, accID, ob.AccountRef, effObsAt, cycleStart, ob.ResetAt, now)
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

	// 6. 更新每日计数与主机统计并提交事务（即便 quotaExceeded 也提交心跳、观测与配额内的事件）。
	if newEventsCount > 0 {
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
			corrected_count = corrected_count + ?,
			backfill_quota_remaining = ?
		WHERE user_id = ? AND host_id = ?
	`, maxEventTS, maxEventTS, correctedCount, backfillRem, userID, hostID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "更新主机统计失败")
		return
	}
	if rejectedEventsTouched {
		// hosts.rejected_count 严格同步为该主机当前未解决的永久被拒事件数（不含 retryable 与被拒观测）。
		_, err = tx.ExecContext(ctx, `
			UPDATE hosts SET
				rejected_count = (SELECT COUNT(*) FROM rejected_events re WHERE re.user_id = hosts.user_id AND re.host_id = hosts.host_id)
			WHERE user_id = ?
		`, userID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "同步主机被拒计数失败")
			return
		}
	}

	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "提交事务失败")
		return
	}

	// 7. 失效周期缓存并推送 SSE：
	//    - 本人空间缓存始终失效；有接受/永久被拒变更时推送本人 SSE。
	//    - 拼车池 SSE 严格只推给命中 shares 的池；缓存额外失效该主机贡献过共享用量的池（更新心跳/离线/被拒状态）。
	s.cycleCache.Invalidate("user", userID)
	if accepted > 0 || permanentRejected > 0 {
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
		s.cycleCache.Invalidate("pool", pid)
		s.sse.Publish(SSEEvent{Scope: "pool", ID: pid, Reason: "ingest", TS: now})
	}
	if hostPools, err := s.poolRead.AffectedPoolsForHost(ctx, userID, hostID); err == nil {
		for _, pid := range hostPools {
			s.cycleCache.Invalidate("pool", pid)
		}
	}

	if quotaExceeded {
		// 返回 HTTP 200 + 逐条 Retryable=true + Retry-After：客户端确认配额内条目、暂缓超额事件并保持心跳与观测。
		w.Header().Set("Retry-After", strconv.Itoa(secondsUntilNextUTCDay(now)))
	}

	writeJSON(w, http.StatusOK, protocol.IngestResponse{
		ServerTime:    now,
		BootID:        s.bootID,
		LatestVersion: s.latestVersions(),
		Accepted:      accepted,
		Rejected:      rejected,
	})
}

func secondsUntilNextUTCDay(nowMs int64) int {
	t := time.UnixMilli(nowMs).UTC()
	nextDay := time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
	secs := int(nextDay.Sub(t).Seconds())
	if secs < 60 {
		return 60
	}
	return secs
}

type ingestedAccount struct {
	id       int64
	provider model.Provider
	kind     model.AccountKind
}

func validateEvent(ev model.Event, accounts map[string]ingestedAccount) string {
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
		acc, ok := accounts[ev.AccountRef]
		if !ok {
			return "unknown account_ref"
		}
		if ev.Confidence == model.ConfidenceManual && !ev.Client.AcceptsAccount(acc.provider, acc.kind) {
			return "account provider mismatch"
		}
	}
	if !ev.Deleted {
		// 空模型名（整会话无模型记录）合法接受，按未定价、未匹配模型处理，网页展示为“未知模型”。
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

// advancePendingSharesTx 在 24 小时内收到包含共享时刻的有效 7d 周期观测时，将待定共享的 valid_from 前移到周期起点；
// 若该观测已共享至某拼车池，同时为同池同额度组（含多人共享同一 account_key 与自定义合并额度组）内尚待确定起点的共享前移。
func advancePendingSharesTx(ctx context.Context, tx *sql.Tx, userID string, accountID int64, accountKey string, effObsAt, cycleStart, resetAt, now int64) ([]string, error) {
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

	affectedSet := map[string]bool{}
	var affected []string
	markAffected := func(pid string) {
		if !affectedSet[pid] {
			affectedSet[pid] = true
			affected = append(affected, pid)
		}
	}

	for _, ps := range list {
		if now > ps.createdAt+shareAdvanceWindow {
			_, _ = tx.ExecContext(ctx, `UPDATE shares SET start_resolved = 1 WHERE id = ?`, ps.id)
			continue
		}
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
			markAffected(ps.poolID)
		}
	}

	// 若该 7d 观测本身已共享至拼车池（包含刚被上一步前移覆盖的池），继续前移同池同额度组内其他待定共享。
	pRows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT pool_id
		FROM shares
		WHERE user_id = ? AND account_id = ?
			AND ? >= valid_from
			AND (valid_to IS NULL OR ? < valid_to)
	`, userID, accountID, effObsAt, effObsAt)
	if err != nil {
		return nil, err
	}
	var sharedPools []string
	for pRows.Next() {
		var pid string
		if err := pRows.Scan(&pid); err != nil {
			pRows.Close()
			return nil, err
		}
		sharedPools = append(sharedPools, pid)
	}
	pRows.Close()
	if err := pRows.Err(); err != nil {
		return nil, err
	}

	for _, pid := range sharedPools {
		peerRows, err := tx.QueryContext(ctx, `
			SELECT DISTINCT s.id, s.created_at, s.valid_from
			FROM shares s
			JOIN accounts a ON a.id = s.account_id
			WHERE s.pool_id = ?
				AND s.start_resolved = 0
				AND a.kind = 'login'
				AND (
					a.account_key = ?
					OR EXISTS (
						SELECT 1
						FROM quota_group_accounts qga1
						JOIN quota_groups qg ON qg.id = qga1.group_id
						JOIN quota_group_accounts qga2 ON qga2.group_id = qga1.group_id
						WHERE qg.pool_id = s.pool_id
							AND qga1.account_key = ?
							AND qga1.valid_from <= ?
							AND (qga1.valid_to IS NULL OR ? < qga1.valid_to)
							AND qga2.account_key = a.account_key
							AND qga2.valid_from <= s.created_at
							AND (qga2.valid_to IS NULL OR s.created_at < qga2.valid_to)
					)
				)
		`, pid, accountKey, accountKey, effObsAt, effObsAt)
		if err != nil {
			return nil, err
		}
		var peers []pendingShare
		for peerRows.Next() {
			var ps pendingShare
			ps.poolID = pid
			if err := peerRows.Scan(&ps.id, &ps.createdAt, &ps.validFrom); err != nil {
				peerRows.Close()
				return nil, err
			}
			peers = append(peers, ps)
		}
		peerRows.Close()
		if err := peerRows.Err(); err != nil {
			return nil, err
		}

		for _, ps := range peers {
			if now > ps.createdAt+shareAdvanceWindow {
				_, _ = tx.ExecContext(ctx, `UPDATE shares SET start_resolved = 1 WHERE id = ?`, ps.id)
				continue
			}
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
				markAffected(pid)
			}
		}
	}

	return affected, nil
}

// handleReconcile 按主机、客户端与原始 TS 的 UTC 自然日对账，支持 gzip 请求体，读走 WAL 只读连接池。
func (s *Server) handleReconcile(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r, false) {
		return
	}
	userID, ok := s.authUserByBearer(w, r)
	if !ok {
		return
	}
	body, status, errCode, errMsg := readOptionalGzipBody(r, 2<<20)
	if status != 0 {
		writeError(w, status, errCode, errMsg)
		return
	}
	var req protocol.ReconcileRequest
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

	rows, err := s.readDB.QueryContext(r.Context(), `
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
