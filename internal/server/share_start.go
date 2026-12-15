package server

import (
	"context"
	"database/sql"

	"tokshare/internal/server/poolread"
)

// findGroupAccountKeysAtTx 返回 accountKey 在 poolID 中于时刻 at 所属额度组的全部账号键
// （始终包含 accountKey 本身，从而同时覆盖多人共享同一账号与自定义合并额度组两种情形）。
func findGroupAccountKeysAtTx(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, poolID, accountKey string, at int64) ([]string, error) {
	seen := map[string]bool{accountKey: true}
	keys := []string{accountKey}

	rows, err := q.QueryContext(ctx, `
		SELECT DISTINCT qga2.account_key
		FROM quota_group_accounts qga1
		JOIN quota_groups qg ON qg.id = qga1.group_id
		JOIN quota_group_accounts qga2 ON qga2.group_id = qga1.group_id
		WHERE qg.pool_id = ?
			AND qga1.account_key = ?
			AND qga1.valid_from <= ?
			AND (qga1.valid_to IS NULL OR ? < qga1.valid_to)
			AND qga2.valid_from <= ?
			AND (qga2.valid_to IS NULL OR ? < qga2.valid_to)
	`, poolID, accountKey, at, at, at, at)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		if k != "" && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys, rows.Err()
}

// earliest7dStartFromObservations 从经 shares 过滤的观测中提取包含 refTS 的最早 7d 周期起点。
func earliest7dStartFromObservations(obs []poolread.PoolObservation, refTS int64) (int64, bool) {
	var earliest int64
	found := false
	for _, o := range obs {
		if o.Disabled || o.UsedFraction <= 0 || o.ResetAt <= o.EffectiveObservedAt {
			continue
		}
		winMs, is7d := is7dWindow(o.WindowMinutes, o.QuotaPool)
		if !is7d {
			continue
		}
		start := o.ResetAt - winMs
		if start <= refTS && refTS < o.ResetAt {
			if !found || start < earliest {
				earliest = start
				found = true
			}
		}
	}
	return earliest, found
}

// findGroup7dStart 查找 accountKey 在 poolID 中同额度组（经 shares 过滤）包含 refTS 的最早 7d 周期起点。
func (s *Server) findGroup7dStart(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, poolID, accountKey string, refTS int64) (int64, bool, error) {
	keys, err := findGroupAccountKeysAtTx(ctx, q, poolID, accountKey, refTS)
	if err != nil {
		return 0, false, err
	}
	obs, err := s.poolRead.SharedObservationsForAccounts(ctx, poolID, keys, refTS)
	if err != nil {
		return 0, false, err
	}
	earliest, found := earliest7dStartFromObservations(obs, refTS)
	return earliest, found, nil
}

// resolvePendingGroupShares 在额度组合并/追加账号后，为 24 小时内新建且尚待确定起点的同组登录账号共享前移 valid_from。
// 所有跨用户观测均经 s.poolRead（shares 过滤入口）读取，绝不泄漏未共享观测。
func (s *Server) resolvePendingGroupShares(ctx context.Context, poolID, groupID string, now int64) (bool, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT s.id, s.created_at, s.valid_from, a.account_key
		FROM shares s
		JOIN accounts a ON a.id = s.account_id
		JOIN quota_group_accounts qga ON qga.account_key = a.account_key AND qga.group_id = ?
		WHERE s.pool_id = ?
			AND s.start_resolved = 0
			AND a.kind = 'login'
			AND qga.valid_from <= s.created_at
			AND (qga.valid_to IS NULL OR s.created_at < qga.valid_to)
	`, groupID, poolID)
	if err != nil {
		return false, err
	}
	type pending struct {
		id        int64
		createdAt int64
		validFrom int64
		accKey    string
	}
	var list []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.createdAt, &p.validFrom, &p.accKey); err != nil {
			rows.Close()
			return false, err
		}
		list = append(list, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	if len(list) == 0 {
		return false, nil
	}

	changed := false
	for _, ps := range list {
		if now > ps.createdAt+shareAdvanceWindow {
			_, _ = s.db.ExecContext(ctx, `UPDATE shares SET start_resolved = 1 WHERE id = ? AND start_resolved = 0`, ps.id)
			continue
		}
		earliest, found, err := s.findGroup7dStart(ctx, s.db, poolID, ps.accKey, ps.createdAt)
		if err != nil {
			return changed, err
		}
		if !found {
			continue
		}
		newFrom := ps.validFrom
		if earliest < newFrom {
			newFrom = earliest
		}
		res, err := s.db.ExecContext(ctx, `
			UPDATE shares SET valid_from = ?, start_resolved = 1
			WHERE id = ? AND start_resolved = 0
		`, newFrom, ps.id)
		if err != nil {
			return changed, err
		}
		if aff, _ := res.RowsAffected(); aff > 0 {
			changed = true
		}
	}
	return changed, nil
}
