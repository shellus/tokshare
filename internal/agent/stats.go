package agent

import (
	"context"
	"database/sql"
	"errors"

	"tokshare/internal/attribution"
	"tokshare/internal/config"
	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

// ClientStats 是单个客户端在本地库中的统计汇总。
type ClientStats struct {
	Client       model.Client               `json:"client"`
	Events       int64                      `json:"events"`
	Deleted      int64                      `json:"deleted"`
	Corrected    int64                      `json:"corrected"`
	Tokens       model.Tokens               `json:"tokens"`
	TotalTokens  int64                      `json:"total_tokens"`
	ParseErrors  int64                      `json:"parse_errors"`
	LastEventAt  int64                      `json:"last_event_at"`
	Distribution map[model.Confidence]int64 `json:"attribution_distribution"`
}

// AccountStats 是本地库中某个账号的汇总。
type AccountStats struct {
	Account     model.Account `json:"account"`
	Events      int64         `json:"events"`
	TotalTokens int64         `json:"total_tokens"`
}

// TargetStatus 是某个配置目标的上报与对账状态。
type TargetStatus struct {
	TargetID            string `json:"target_id"`
	Server              string `json:"server"`
	Pending             int64  `json:"pending"`
	Acked               int64  `json:"acked"`
	Rejected            int64  `json:"rejected"`
	Backfilling         bool   `json:"backfilling"`
	LastSuccessAt       int64  `json:"last_success_at"`
	LastReconcileAt     int64  `json:"last_reconcile_at"`
	LastError           string `json:"last_error,omitempty"`
	LastErrorAt         int64  `json:"last_error_at,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
	NextRetryAt         int64  `json:"next_retry_at,omitempty"`
	ClockOffsetMS       int64  `json:"clock_offset_ms"`
	LatestVersion       string `json:"latest_version,omitempty"`
}

// LocalReport 汇总本地状态库的健康、客户端、账号、额度探针与各目标状态，供 status 与 doctor 展示。
type LocalReport struct {
	QuickCheck    string            `json:"quick_check"`
	InstalledAt   int64             `json:"installed_at"`
	ClockOffsetMS int64             `json:"clock_offset_ms"`
	TotalEvents   int64             `json:"total_events"`
	TotalTokens   int64             `json:"total_tokens"`
	TotalObs      int64             `json:"total_observations"`
	QuotaProbe    *QuotaProbeStatus `json:"quota_probe,omitempty"`
	Clients       []ClientStats     `json:"clients"`
	Accounts      []AccountStats    `json:"accounts"`
	Targets       []TargetStatus    `json:"targets"`
}

// LocalReport 从本地库汇总 status / doctor 所需的全部指标（只读查询）。
func (s *Store) LocalReport(ctx context.Context, targets []config.Target) (*LocalReport, error) {
	rep := &LocalReport{}

	if qc, err := s.QuickCheck(ctx); err == nil {
		rep.QuickCheck = qc
	} else {
		rep.QuickCheck = err.Error()
	}
	rep.InstalledAt, _, _ = s.GetMetaInt64(ctx, "installed_at")
	rep.ClockOffsetMS, _, _ = s.GetMetaInt64(ctx, "clock_offset_ms")
	if qp, err := s.GetQuotaProbeStatus(ctx); err == nil && qp.LastAttemptAt > 0 {
		rep.QuotaProbe = &qp
	}

	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM observations`).Scan(&rep.TotalObs)

	// 1. 解析失败计数。
	parseErrs, err := s.ParseErrorsMap(ctx)
	if err != nil {
		return nil, err
	}

	// 2. 各客户端事件、token 与归属分布。
	byClient := make(map[model.Client]*ClientStats, len(model.Clients))
	for _, c := range model.Clients {
		byClient[c] = &ClientStats{
			Client:      c,
			ParseErrors: parseErrs[string(c)],
			Distribution: map[model.Confidence]int64{
				model.ConfidenceExact:    0,
				model.ConfidenceInferred: 0,
				model.ConfidenceManual:   0,
				model.ConfidenceUnknown:  0,
			},
		}
	}

	rows, err := s.db.QueryContext(ctx, `
SELECT client,
       SUM(CASE WHEN deleted = 0 THEN 1 ELSE 0 END),
       SUM(CASE WHEN deleted = 1 THEN 1 ELSE 0 END),
       SUM(CASE WHEN corrected = 1 THEN 1 ELSE 0 END),
       COALESCE(SUM(CASE WHEN deleted = 0 THEN input ELSE 0 END), 0),
       COALESCE(SUM(CASE WHEN deleted = 0 THEN cache_read ELSE 0 END), 0),
       COALESCE(SUM(CASE WHEN deleted = 0 THEN cache_write_5m ELSE 0 END), 0),
       COALESCE(SUM(CASE WHEN deleted = 0 THEN cache_write_1h ELSE 0 END), 0),
       COALESCE(SUM(CASE WHEN deleted = 0 THEN output ELSE 0 END), 0),
       COALESCE(SUM(CASE WHEN deleted = 0 THEN reasoning ELSE 0 END), 0),
       COALESCE(MAX(CASE WHEN deleted = 0 THEN ts ELSE 0 END), 0)
FROM events
GROUP BY client`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var cStr string
		var cs ClientStats
		if err := rows.Scan(
			&cStr, &cs.Events, &cs.Deleted, &cs.Corrected,
			&cs.Tokens.Input, &cs.Tokens.CacheRead, &cs.Tokens.CacheWrite5m, &cs.Tokens.CacheWrite1h,
			&cs.Tokens.Output, &cs.Tokens.Reasoning, &cs.LastEventAt,
		); err != nil {
			rows.Close()
			return nil, err
		}
		c := model.Client(cStr)
		dst, ok := byClient[c]
		if !ok {
			dst = &ClientStats{
				Client:      c,
				ParseErrors: parseErrs[cStr],
				Distribution: map[model.Confidence]int64{
					model.ConfidenceExact:    0,
					model.ConfidenceInferred: 0,
					model.ConfidenceManual:   0,
					model.ConfidenceUnknown:  0,
				},
			}
			byClient[c] = dst
		}
		dst.Events = cs.Events
		dst.Deleted = cs.Deleted
		dst.Corrected = cs.Corrected
		dst.Tokens = cs.Tokens
		dst.TotalTokens = cs.Tokens.Total()
		dst.LastEventAt = cs.LastEventAt
		rep.TotalEvents += cs.Events
		rep.TotalTokens += dst.TotalTokens
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 账号归属可信度分布（仅统计未删除事件）。
	drows, err := s.db.QueryContext(ctx, `
SELECT client, confidence, COUNT(*) FROM events WHERE deleted = 0 GROUP BY client, confidence`)
	if err != nil {
		return nil, err
	}
	for drows.Next() {
		var cStr, confStr string
		var cnt int64
		if err := drows.Scan(&cStr, &confStr, &cnt); err != nil {
			drows.Close()
			return nil, err
		}
		c := model.Client(cStr)
		if dst, ok := byClient[c]; ok {
			dst.Distribution[model.Confidence(confStr)] = cnt
		}
	}
	drows.Close()
	if err := drows.Err(); err != nil {
		return nil, err
	}

	// 按固定客户端顺序输出。
	seenClient := make(map[model.Client]bool, len(model.Clients))
	for _, c := range model.Clients {
		rep.Clients = append(rep.Clients, *byClient[c])
		seenClient[c] = true
	}
	for c, cs := range byClient {
		if !seenClient[c] {
			rep.Clients = append(rep.Clients, *cs)
		}
	}

	// 3. 账号汇总。
	arows, err := s.db.QueryContext(ctx, `
SELECT a.key, a.provider, a.kind, a.label, a.plan_tier,
       COUNT(e.event_id),
       COALESCE(SUM(e.input + e.cache_read + e.cache_write_5m + e.cache_write_1h + e.output), 0)
FROM accounts a
LEFT JOIN events e ON e.account_ref = a.key AND e.deleted = 0
GROUP BY a.key
ORDER BY a.provider ASC, a.label ASC`)
	if err != nil {
		return nil, err
	}
	for arows.Next() {
		var as AccountStats
		var p, k string
		if err := arows.Scan(&as.Account.Key, &p, &k, &as.Account.Label, &as.Account.PlanTier, &as.Events, &as.TotalTokens); err != nil {
			arows.Close()
			return nil, err
		}
		as.Account.Provider = model.Provider(p)
		as.Account.Kind = model.AccountKind(k)
		rep.Accounts = append(rep.Accounts, as)
	}
	arows.Close()
	if err := arows.Err(); err != nil {
		return nil, err
	}

	// 4. 各目标状态。
	for _, t := range targets {
		tid := TargetID(t.Server, t.Key)
		ts := TargetStatus{
			TargetID: tid,
			Server:   t.Server,
		}
		var bf int
		err := s.db.QueryRowContext(ctx, `
SELECT last_success_at, last_error, last_error_at, consecutive_failures,
       next_retry_at, last_reconcile_at, backfilling, rejected_count,
       clock_offset_ms, latest_version
FROM target_state WHERE target_id = ?`, tid).Scan(
			&ts.LastSuccessAt, &ts.LastError, &ts.LastErrorAt, &ts.ConsecutiveFailures,
			&ts.NextRetryAt, &ts.LastReconcileAt, &bf, &ts.Rejected,
			&ts.ClockOffsetMS, &ts.LatestVersion,
		)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		ts.Backfilling = bf != 0

		pending, _, err := s.PendingCountForTarget(ctx, tid)
		if err != nil {
			return nil, err
		}
		ts.Pending = pending

		_ = s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM target_event_acks WHERE target_id = ? AND rejected = 0`, tid).Scan(&ts.Acked)

		rep.Targets = append(rep.Targets, ts)
	}

	return rep, nil
}

// DiagClients 汇总各客户端的诊断摘要：累计事件、最近事件、解析失败、
// since 之后的事件数与其中未归属条数，以及账号时间线上最近一次记录的账号标签。
func (s *Store) DiagClients(ctx context.Context, since int64) ([]protocol.ClientDiag, error) {
	parseErrs, err := s.ParseErrorsMap(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.ClientDiag, 0, len(model.Clients))
	for _, c := range model.Clients {
		d := protocol.ClientDiag{Client: c, ParseErrors: parseErrs[string(c)]}
		if err := s.db.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(MAX(ts), 0),
       COALESCE(SUM(CASE WHEN ts >= ? THEN 1 ELSE 0 END), 0),
       COALESCE(SUM(CASE WHEN ts >= ? AND confidence = ? THEN 1 ELSE 0 END), 0)
FROM events WHERE deleted = 0 AND client = ?`,
			since, since, string(model.ConfidenceUnknown), string(c),
		).Scan(&d.Events, &d.LastEventAt, &d.Recent, &d.RecentUnknown); err != nil {
			return nil, err
		}
		var label sql.NullString
		err := s.db.QueryRowContext(ctx, `
SELECT a.label FROM account_timeline t LEFT JOIN accounts a ON a.key = t.account_key
WHERE t.client = ? AND t.source != ? ORDER BY t.at DESC, t.id DESC LIMIT 1`,
			string(c), string(attribution.SourceGap)).Scan(&label)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		d.CurrentAccount = label.String
		out = append(out, d)
	}
	return out, nil
}
