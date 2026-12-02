package server

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"tokshare/internal/cycles"
	"tokshare/internal/model"
	"tokshare/internal/pricing"
	"tokshare/internal/server/poolread"
)

// is7dWindow 复用 cycles.ParseWindowDuration 判断是否为 7d 窗口，避免重复解析逻辑。
func is7dWindow(windowMin int, quotaPool string) (int64, bool) {
	dur, ok := cycles.ParseWindowDuration(windowMin, quotaPool)
	if !ok {
		return 0, false
	}
	if dur >= 6*24*time.Hour && dur <= 8*24*time.Hour {
		return dur.Milliseconds(), true
	}
	return 0, false
}

// priceRulesToEntries 将数据库 prices 表中的站点覆盖规则转为 pricing.Entry。
func priceRulesToEntries(rules []PriceRule) []pricing.Entry {
	if len(rules) == 0 {
		return nil
	}
	entries := make([]pricing.Entry, 0, len(rules))
	for _, r := range rules {
		scope := pricing.Scope(r.Scope)
		if scope == "" {
			scope = pricing.ScopeSite
		}
		e := pricing.Entry{
			Model:         r.ModelPattern,
			Provider:      model.Provider(r.Provider),
			Scope:         scope,
			EffectiveFrom: r.EffectiveFrom,
			Rates: pricing.Rates{
				Input:        r.InputPerMTok,
				CacheRead:    r.CacheReadPerMTok,
				CacheWrite5m: r.CacheWrite5mPerMTok,
				CacheWrite1h: r.CacheWrite1hPerMTok,
				Output:       r.OutputPerMTok,
			},
			SourceURL: r.SourceURL,
			Note:      r.Note,
		}
		if r.LongContextThreshold > 0 {
			e.LongContext = &pricing.LongContextTier{
				ThresholdTokens: r.LongContextThreshold,
				Rates: pricing.Rates{
					Input:        r.LongInputPerMTok,
					CacheRead:    r.LongCacheReadPerMTok,
					CacheWrite5m: r.LongCacheW5mPerMTok,
					CacheWrite1h: r.LongCacheW1hPerMTok,
					Output:       r.LongOutputPerMTok,
				},
			}
		}
		entries = append(entries, e)
	}
	return entries
}

// catalogPricer 基于已编译的 *pricing.Catalog 实现 poolread.Pricer，并做单请求级模型查价记忆化。
type catalogPricer struct {
	cat *pricing.Catalog
}

func (p catalogPricer) PriceEvent(modelName string, ts int64, tokens model.Tokens, _ []PriceRule) PriceResult {
	if p.cat == nil {
		return PriceResult{}
	}
	res := p.cat.Calculate(modelName, ts, tokens)
	return PriceResult{
		CostUSD:          res.USD,
		Priced:           res.Priced,
		FallbackEarliest: res.BeforeEarliest,
	}
}

func (s *Server) pricingCatalog(ctx context.Context) (*pricing.Catalog, []PriceRule, error) {
	s.priceMu.RLock()
	if s.cachedCatalog != nil {
		cat := s.cachedCatalog
		ovr := s.cachedOverrides
		s.priceMu.RUnlock()
		return cat, ovr, nil
	}
	s.priceMu.RUnlock()

	overrides, err := s.loadSitePrices(ctx)
	if err != nil {
		return nil, nil, err
	}
	cat := pricing.New(priceRulesToEntries(overrides))

	s.priceMu.Lock()
	s.cachedCatalog = cat
	s.cachedOverrides = overrides
	s.priceMu.Unlock()
	return cat, overrides, nil
}

func (s *Server) invalidatePrices() {
	s.priceMu.Lock()
	s.cachedCatalog = nil
	s.cachedOverrides = nil
	s.priceMu.Unlock()
	if s.cycleCache != nil {
		s.cycleCache.InvalidateAll()
	}
}

func (s *Server) activePricer(ctx context.Context) (Pricer, []PriceRule, error) {
	cat, overrides, err := s.pricingCatalog(ctx)
	if err != nil {
		return nil, nil, err
	}
	if s.pricer != nil {
		return s.pricer, overrides, nil
	}
	return catalogPricer{cat: cat}, overrides, nil
}

// builtinCycleCalculator 使用 internal/cycles 纯函数包实现 CycleCalculator。
type builtinCycleCalculator struct {
	srv *Server
}

func (c builtinCycleCalculator) ComputePoolCycles(ctx context.Context, in CycleInput) (any, error) {
	cat, _, err := c.srv.pricingCatalog(ctx)
	if err != nil {
		return nil, err
	}
	now := c.srv.now().UnixMilli()
	return c.computePoolCyclesWithCatalog(in, cat, now, 0), nil
}

func (c builtinCycleCalculator) computePoolCyclesWithCatalog(in CycleInput, cat *pricing.Catalog, now int64, tzOffsetMin int) cycles.Result {
	members := make([]cycles.Member, 0, len(in.Members)+len(in.IncompleteMarkers))
	for _, m := range in.Members {
		var leftAt int64
		if m.LeftAt != nil {
			leftAt = *m.LeftAt
		}
		members = append(members, cycles.Member{
			UserID:   m.UserID,
			Nickname: m.Nickname,
			JoinedAt: m.JoinedAt,
			LeftAt:   leftAt,
		})
	}
	// 成员销毁空间标记转为 DestroyedAt，使受影响历史周期准确标为 member_destroyed。
	for _, mk := range in.IncompleteMarkers {
		if mk.Reason == "member_destroyed" {
			members = append(members, cycles.Member{
				UserID:      fmt.Sprintf("destroyed:%d", mk.ID),
				JoinedAt:    mk.MinTS,
				LeftAt:      mk.MaxTS,
				DestroyedAt: mk.RecordedAt,
			})
		}
	}

	// Hosts 严格来自 poolread.Hosts（只含产生过共享用量的主机），并传入 FirstSeen/Pending/Backfilling。
	// RejectedCount 置 0，精确使用带时间戳的 RejectedEvents 判定受影响周期。
	hosts := make([]cycles.Host, 0, len(in.Hosts))
	for _, h := range in.Hosts {
		hosts = append(hosts, cycles.Host{
			HostID:        h.HostID,
			UserID:        h.UserID,
			Hostname:      h.Hostname,
			OS:            h.OS,
			AgentVersion:  h.AgentVersion,
			FirstSeen:     h.FirstSeen,
			LastHeartbeat: h.LastHeartbeat,
			LastEventAt:   h.LastSharedEventAt,
			ClockOffset:   h.ClockOffset,
			RejectedCount: 0,
			Pending:       h.Pending,
			Backfilling:   h.Backfilling,
		})
	}

	shares := make([]cycles.Share, 0, len(in.Shares))
	for _, sh := range in.Shares {
		var vt int64
		if sh.ValidTo != nil {
			vt = *sh.ValidTo
		}
		shares = append(shares, cycles.Share{
			UserID:     sh.UserID,
			AccountKey: sh.AccountKey,
			ValidFrom:  sh.ValidFrom,
			ValidTo:    vt,
		})
	}

	qGroups := make([]cycles.QuotaGroup, 0, len(in.QuotaGroups))
	gAssigns := make([]cycles.GroupAssignment, 0)
	for _, g := range in.QuotaGroups {
		if g.IsDefault {
			// 默认单账号额度组由 cycles.ResolveQuotaGroup 自动以 accountKey 作为组 ID。
			if len(g.Accounts) == 1 {
				qGroups = append(qGroups, cycles.QuotaGroup{
					ID:       g.Accounts[0].AccountKey,
					Provider: model.Provider(g.Provider),
					Name:     g.Name,
				})
			}
			continue
		}
		qGroups = append(qGroups, cycles.QuotaGroup{
			ID:       g.ID,
			Provider: model.Provider(g.Provider),
			Name:     g.Name,
		})
		for _, a := range g.Accounts {
			var vt int64
			if a.ValidTo != nil {
				vt = *a.ValidTo
			}
			gAssigns = append(gAssigns, cycles.GroupAssignment{
				GroupID:    g.ID,
				AccountKey: a.AccountKey,
				ValidFrom:  a.ValidFrom,
				ValidTo:    vt,
			})
		}
	}

	events := make([]cycles.SharedEvent, 0, len(in.Events))
	for _, ev := range in.Events {
		events = append(events, cycles.SharedEvent{
			Event: model.Event{
				EventID:       ev.EventID,
				TS:            ev.TS,
				Client:        ev.Client,
				ClientVersion: ev.ClientVersion,
				ParserVersion: ev.ParserVersion,
				ClockOffset:   ev.ClockOffset,
				AccountRef:    ev.AccountKey,
				Confidence:    model.Confidence(ev.Confidence),
				Model:         ev.Model,
				ModelInferred: ev.ModelInferred,
				Session:       ev.Session,
				Tokens:        ev.Tokens,
			},
			UserID: ev.UserID,
			HostID: ev.HostID,
		})
	}

	obs := make([]cycles.SharedObservation, 0, len(in.Observations))
	for _, ob := range in.Observations {
		obs = append(obs, cycles.SharedObservation{
			Observation: model.Observation{
				AccountRef:   ob.AccountKey,
				QuotaPool:    ob.QuotaPool,
				UsedFraction: ob.UsedFraction,
				ResetAt:      ob.ResetAt,
				WindowMin:    ob.WindowMinutes,
				ObservedAt:   ob.ObservedAt,
				ClockOffset:  ob.ClockOffset,
				Client:       ob.Client,
				Disabled:     ob.Disabled,
				PlanTier:     ob.PlanTier,
			},
			UserID: ob.UserID,
			HostID: ob.HostID,
		})
	}

	rejEvents := make([]cycles.RejectedEvent, 0, len(in.RejectedEvents))
	for _, rej := range in.RejectedEvents {
		rejEvents = append(rejEvents, cycles.RejectedEvent{
			HostID:     rej.HostID,
			UserID:     rej.UserID,
			AccountKey: rej.AccountKey,
			At:         rej.At,
		})
	}

	return cycles.Compute(cycles.Input{
		Now:              now,
		TodayStart:       todayStartForTZ(now, tzOffsetMin),
		Mode:             cycles.ModePool,
		Pricing:          cat,
		Members:          members,
		Hosts:            hosts,
		Shares:           shares,
		QuotaGroups:      qGroups,
		GroupAssignments: gAssigns,
		AccountTiers:     in.AccountTiers,
		Events:           events,
		Observations:     obs,
		RejectedEvents:   rejEvents,
	})
}

func (c builtinCycleCalculator) ComputePersonalCycles(ctx context.Context, in PersonalCycleInput) (any, error) {
	cat, _, err := c.srv.pricingCatalog(ctx)
	if err != nil {
		return nil, err
	}
	now := c.srv.now().UnixMilli()
	return c.computePersonalCyclesWithCatalog(in, cat, now, 0), nil
}

func (c builtinCycleCalculator) computePersonalCyclesWithCatalog(in PersonalCycleInput, cat *pricing.Catalog, now int64, tzOffsetMin int) cycles.Result {
	hosts := make([]cycles.Host, 0, len(in.Hosts))
	for _, h := range in.Hosts {
		hosts = append(hosts, cycles.Host{
			HostID:        h.HostID,
			UserID:        in.UserID,
			Hostname:      h.Hostname,
			OS:            h.OS,
			AgentVersion:  h.AgentVersion,
			FirstSeen:     h.FirstSeen,
			LastHeartbeat: h.LastHeartbeat,
			LastEventAt:   h.LastEventAt,
			ClockOffset:   h.ClockOffset,
			RejectedCount: 0,
			Pending:       h.Pending,
			Backfilling:   h.Backfilling,
		})
	}

	qGroups := make([]cycles.QuotaGroup, 0, len(in.Accounts))
	accountTiers := make(map[string]string)
	for _, a := range in.Accounts {
		qGroups = append(qGroups, cycles.QuotaGroup{
			ID:       a.Key,
			Provider: model.Provider(a.Provider),
			Name:     a.Label,
		})
		if a.QuotaTier != "" {
			accountTiers[a.Key] = a.QuotaTier
		}
	}

	events := make([]cycles.SharedEvent, 0, len(in.Events))
	for _, ev := range in.Events {
		events = append(events, cycles.SharedEvent{
			Event: model.Event{
				EventID:       ev.EventID,
				TS:            ev.TS,
				Client:        ev.Client,
				ClientVersion: ev.ClientVersion,
				ParserVersion: ev.ParserVersion,
				ClockOffset:   ev.ClockOffset,
				AccountRef:    ev.AccountKey,
				Confidence:    model.Confidence(ev.Confidence),
				Model:         ev.Model,
				ModelInferred: ev.ModelInferred,
				Session:       ev.Session,
				Tokens:        ev.Tokens,
			},
			UserID: in.UserID,
			HostID: ev.HostID,
		})
	}

	obs := make([]cycles.SharedObservation, 0, len(in.Observations))
	for _, ob := range in.Observations {
		obs = append(obs, cycles.SharedObservation{
			Observation: model.Observation{
				AccountRef:   ob.AccountKey,
				QuotaPool:    ob.QuotaPool,
				UsedFraction: ob.UsedFraction,
				ResetAt:      ob.ResetAt,
				WindowMin:    ob.WindowMinutes,
				ObservedAt:   ob.ObservedAt,
				ClockOffset:  ob.ClockOffset,
				Client:       ob.Client,
				Disabled:     ob.Disabled,
				PlanTier:     ob.PlanTier,
			},
			UserID: in.UserID,
			HostID: ob.HostID,
		})
	}

	rejEvents := make([]cycles.RejectedEvent, 0, len(in.RejectedEvents))
	for _, rej := range in.RejectedEvents {
		rejEvents = append(rejEvents, cycles.RejectedEvent{
			HostID:     rej.HostID,
			UserID:     in.UserID,
			AccountKey: rej.AccountKey,
			At:         rej.At,
		})
	}

	return cycles.Compute(cycles.Input{
		Now:            now,
		TodayStart:     todayStartForTZ(now, tzOffsetMin),
		Mode:           cycles.ModePersonal,
		Pricing:        cat,
		Members:        []cycles.Member{{UserID: in.UserID, Nickname: in.UserName}},
		Hosts:          hosts,
		QuotaGroups:    qGroups,
		AccountTiers:   accountTiers,
		Events:         events,
		Observations:   obs,
		RejectedEvents: rejEvents,
	})
}

func todayStartForTZ(nowMs int64, tzOffsetMin int) int64 {
	return poolread.BucketStart(nowMs, "day", tzOffsetMin)
}

// filterCyclesResult 在完整历史 K 校准计算后按接口参数筛选输出，不截断历史样本。
func filterCyclesResult(res cycles.Result, from, to int64, groupID, quotaPool string) cycles.Result {
	if from <= 0 && to <= 0 && groupID == "" && quotaPool == "" {
		return res
	}
	normGroup := strings.TrimPrefix(groupID, "default:")

	out := cycles.Result{
		GeneratedAt:     res.GeneratedAt,
		Cycles:          make([]cycles.Cycle, 0, len(res.Cycles)),
		UnmatchedModels: res.UnmatchedModels,
		Calibrations:    make([]cycles.KCalibration, 0, len(res.Calibrations)),
		Caveats:         res.Caveats,
	}
	for _, c := range res.Cycles {
		if normGroup != "" && c.QuotaGroupID != normGroup && c.QuotaGroupID != groupID {
			continue
		}
		if quotaPool != "" && c.QuotaPool != quotaPool {
			continue
		}
		if from > 0 && c.EndsAt <= from {
			continue
		}
		if to > 0 && c.StartsAt >= to {
			continue
		}
		out.Cycles = append(out.Cycles, c)
	}
	for _, nw := range res.NaturalWindows {
		if normGroup != "" && nw.QuotaGroupID != "" && nw.QuotaGroupID != normGroup && nw.QuotaGroupID != groupID {
			continue
		}
		if from > 0 && nw.EndsAt <= from {
			continue
		}
		if to > 0 && nw.StartsAt >= to {
			continue
		}
		out.NaturalWindows = append(out.NaturalWindows, nw)
	}
	for _, cal := range res.Calibrations {
		if normGroup != "" && cal.QuotaGroupID != normGroup && cal.QuotaGroupID != groupID {
			continue
		}
		if quotaPool != "" && cal.QuotaPool != quotaPool {
			continue
		}
		out.Calibrations = append(out.Calibrations, cal)
	}
	return out
}

const defaultCycleCacheTTL = 30 * time.Second

// cycleCache 按 (scope, spaceID) 缓存周期计算结果，具备：
//  1. 数据变更时通过代数递增原子失效；
//  2. 短 TTL 上限（默认 30s）+ 最近状态变化边界（活跃周期结束、主机离线 10m 阈值）提前到期，
//     确保无新数据时状态仍随时间推移按时更新。
//
// 缓存键严格隔离 pool:<pool_id> 与 user:<user_id>，且池缓存只写入经 poolread 过滤的结果。
type cycleCache struct {
	ttlMs   int64
	mu      sync.RWMutex
	global  uint64
	gens    map[string]uint64
	entries map[cycleCacheKey]cycleCacheEntry
}

type cycleCacheKey struct {
	spaceKey string
	tzOffset int
}

type cycleCacheEntry struct {
	gen       uint64
	expiresAt int64
	result    cycles.Result
}

func newCycleCache(ttl time.Duration) *cycleCache {
	if ttl <= 0 {
		ttl = defaultCycleCacheTTL
	}
	return &cycleCache{
		ttlMs:   ttl.Milliseconds(),
		gens:    make(map[string]uint64),
		entries: make(map[cycleCacheKey]cycleCacheEntry),
	}
}

func spaceCacheKey(scope, id string) string {
	return scope + ":" + id
}

func (c *cycleCache) currentGenLocked(spaceKey string) uint64 {
	return c.global + c.gens[spaceKey]
}

// ComputeExpiry 结合短 TTL 上限与最近状态跃迁时刻（周期结束、主机离线阈值）计算缓存到期时间。
func (c *cycleCache) ComputeExpiry(nowMs int64, res cycles.Result, hostHeartbeats []int64) int64 {
	exp := nowMs + c.ttlMs
	for _, cyc := range res.Cycles {
		if cyc.Status == cycles.StatusActive && cyc.EndsAt > nowMs && cyc.EndsAt < exp {
			exp = cyc.EndsAt
		}
	}
	for _, hb := range hostHeartbeats {
		if hb <= 0 {
			continue
		}
		offlineAt := hb + cycles.DelayedThresholdMs + 1
		if offlineAt > nowMs && offlineAt < exp {
			exp = offlineAt
		}
	}
	return exp
}

// Get 返回未过期且版本匹配的缓存结果及当前空间版本号；未命中返回 (zero, gen, false)。
func (c *cycleCache) Get(scope, id string, tzOffset int, nowMs int64) (cycles.Result, uint64, bool) {
	sk := spaceCacheKey(scope, id)
	c.mu.RLock()
	defer c.mu.RUnlock()
	gen := c.currentGenLocked(sk)
	e, ok := c.entries[cycleCacheKey{spaceKey: sk, tzOffset: tzOffset}]
	if ok && e.gen == gen && nowMs < e.expiresAt {
		return e.result, gen, true
	}
	return cycles.Result{}, gen, false
}

// Set 仅当计算期间未发生失效（gen 仍匹配当前版本）且未即时过期时写入缓存。
func (c *cycleCache) Set(scope, id string, tzOffset int, gen uint64, expiresAt int64, res cycles.Result) {
	sk := spaceCacheKey(scope, id)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.currentGenLocked(sk) != gen {
		return
	}
	c.entries[cycleCacheKey{spaceKey: sk, tzOffset: tzOffset}] = cycleCacheEntry{
		gen:       gen,
		expiresAt: expiresAt,
		result:    res,
	}
}

// Invalidate 使单个个人空间或拼车池的周期缓存立即失效。
func (c *cycleCache) Invalidate(scope, id string) {
	sk := spaceCacheKey(scope, id)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gens[sk]++
	for k := range c.entries {
		if k.spaceKey == sk {
			delete(c.entries, k)
		}
	}
}

// InvalidateAll 使全站所有空间的周期缓存失效（例如站点价格表变更）。
func (c *cycleCache) InvalidateAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.global++
	c.entries = make(map[cycleCacheKey]cycleCacheEntry)
}
