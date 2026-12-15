package server

import (
	"context"

	"tokshare/internal/server/poolread"
)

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

// findPool7dStart 查找 poolID 中（经 shares 过滤）包含 refTS 的最早 7d 周期起点。
func (s *Server) findPool7dStart(ctx context.Context, poolID string, refTS int64) (int64, bool, error) {
	obs, err := s.poolRead.SharedObservationsForPool(ctx, poolID, refTS)
	if err != nil {
		return 0, false, err
	}
	earliest, found := earliest7dStartFromObservations(obs, refTS)
	return earliest, found, nil
}
