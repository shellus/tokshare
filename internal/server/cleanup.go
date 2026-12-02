package server

import (
	"context"
	"time"
)

const unusedRetentionMs = 7 * 24 * 3600 * 1000

// CleanupResult 记录一次清理任务的删除计数。
type CleanupResult struct {
	DeletedUsers    int64
	DeletedPools    int64
	DeletedSessions int64
}

// RunCleanup 删除 7 天未上报的个人空间、7 天无成员且无共享数据的拼车池，以及过期会话。
func (s *Server) RunCleanup(ctx context.Context) (CleanupResult, error) {
	now := s.now().UnixMilli()
	cutoff := now - unusedRetentionMs

	var res CleanupResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	// 1. 清理过期会话。
	rSess, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now)
	if err != nil {
		return res, err
	}
	res.DeletedSessions, _ = rSess.RowsAffected()

	// 2. 删除从未上报且创建时间超过 7 天的个人空间（已有主机、事件、观测数据或仍拥有拼车池的绝不自动删除）。
	rUsers, err := tx.ExecContext(ctx, `
		DELETE FROM users
		WHERE created_at <= ?
			AND NOT EXISTS (SELECT 1 FROM hosts h WHERE h.user_id = users.id)
			AND NOT EXISTS (SELECT 1 FROM events e WHERE e.user_id = users.id)
			AND NOT EXISTS (SELECT 1 FROM quota_observations o WHERE o.user_id = users.id)
			AND NOT EXISTS (SELECT 1 FROM pools p WHERE p.owner_user_id = users.id)
	`, cutoff)
	if err != nil {
		return res, err
	}
	res.DeletedUsers, _ = rUsers.RowsAffected()

	// 3. 删除无活跃成员、无共享数据且创建超过 7 天的拼车池。
	rPools, err := tx.ExecContext(ctx, `
		DELETE FROM pools
		WHERE created_at <= ?
			AND NOT EXISTS (SELECT 1 FROM pool_members pm WHERE pm.pool_id = pools.id AND pm.left_at IS NULL)
			AND NOT EXISTS (SELECT 1 FROM shares s WHERE s.pool_id = pools.id)
			AND COALESCE((SELECT MAX(pm2.left_at) FROM pool_members pm2 WHERE pm2.pool_id = pools.id), pools.created_at) <= ?
	`, cutoff, cutoff)
	if err != nil {
		return res, err
	}
	res.DeletedPools, _ = rPools.RowsAffected()

	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

// StartCleanupLoop 启动后台定时清理任务，ctx 取消时退出。
func (s *Server) StartCleanupLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Hour
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = s.RunCleanup(ctx)
			}
		}
	}()
}
