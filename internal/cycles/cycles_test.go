package cycles

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/pricing"
)

func almostEqual(a, b, eps float64) bool {
	return math.Abs(a-b) <= eps
}

func ms(t time.Time) int64 { return t.UnixMilli() }

// syntheticPricing 提供 $1 / 1M input tokens 的合成价格表，便于精确构造指定美元数的事件（1M input = $1）。
func syntheticPricing() *pricing.Catalog {
	return pricing.NewCustom([]pricing.Entry{
		{
			Model:         "test-gemini",
			Provider:      model.ProviderGoogle,
			Scope:         pricing.ScopeBuiltin,
			EffectiveFrom: pricing.EffectiveDate(2025, time.January, 1),
			Rates:         pricing.Rates{Input: 1.0, CacheRead: 0.1, CacheWrite5m: 1.25, CacheWrite1h: 2.0, Output: 5.0},
		},
		{
			Model:         "test-claude",
			Provider:      model.ProviderAnthropic,
			Scope:         pricing.ScopeBuiltin,
			EffectiveFrom: pricing.EffectiveDate(2025, time.January, 1),
			Rates:         pricing.Rates{Input: 1.0, CacheRead: 0.1, CacheWrite5m: 1.25, CacheWrite1h: 2.0, Output: 5.0},
		},
		{
			Model:         "test-gpt",
			Provider:      model.ProviderOpenAI,
			Scope:         pricing.ScopeBuiltin,
			EffectiveFrom: pricing.EffectiveDate(2025, time.January, 1),
			Rates:         pricing.Rates{Input: 1.0, CacheRead: 0.1, CacheWrite5m: 1.0, CacheWrite1h: 1.0, Output: 5.0},
		},
	})
}

func syntheticRules() []PoolRule {
	return []PoolRule{
		{ModelPattern: "test-gemini*", PoolPattern: "*gemini*"},
		{ModelPattern: "test-claude*", PoolPattern: "*claude*"},
		{ModelPattern: "test-gpt*", PoolPattern: "*gpt*"},
		{ModelPattern: "test-gpt*", PoolPattern: "primary"},
		{ModelPattern: "test-gpt*", PoolPattern: "secondary"},
	}
}

func usdEvent(id string, at int64, userID, hostID, accKey, modelName string, usd float64) SharedEvent {
	return SharedEvent{
		Event: model.Event{
			EventID:       id,
			TS:            at,
			Client:        model.ClientAntigravityCLI,
			ParserVersion: 1,
			AccountRef:    accKey,
			Confidence:    model.ConfidenceExact,
			Model:         modelName,
			Tokens:        model.Tokens{Input: int64(math.Round(usd * 1_000_000))},
		},
		UserID: userID,
		HostID: hostID,
	}
}

func sumMemberShares(c Cycle) float64 {
	total := c.GapShare
	for _, m := range c.Members {
		total += m.Share
	}
	return total
}

func findCycleByReset(cycles []Cycle, resetAt int64) *Cycle {
	for i := range cycles {
		if cycles[i].ResetAt == resetAt {
			return &cycles[i]
		}
	}
	return nil
}

// -----------------------------------------------------------------------------
// 规则 1：主机时钟校正与非法观测丢弃
// -----------------------------------------------------------------------------
func TestRule1_ClockOffsetAndInvalidObservationFiltering(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	resetAt := ms(base.Add(5 * time.Hour))
	now := ms(base.Add(1 * time.Hour))

	// 1. 超过 2 分钟才校正，不超过 2 分钟不校正。
	if got := CorrectedTime(ms(base), int64((1 * time.Minute).Milliseconds())); got != ms(base) {
		t.Errorf("1m 偏差不应校正，got %d want %d", got, ms(base))
	}
	if got := CorrectedTime(ms(base.Add(5*time.Minute)), int64((5 * time.Minute).Milliseconds())); got != ms(base) {
		t.Errorf("5m 偏差应校正为 base，got %d want %d", got, ms(base))
	}

	in := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		Members:   []Member{{UserID: "u1", Nickname: "Alice"}},
		Hosts:     []Host{{HostID: "h1", UserID: "u1", Hostname: "host-1", LastHeartbeat: now}},
		Observations: []SharedObservation{
			// 非法：disabled
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.9, ResetAt: resetAt, ObservedAt: ms(base.Add(10 * time.Minute)), Disabled: true}, UserID: "u1", HostID: "h1"},
			// 非法：used < 0
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: -0.1, ResetAt: resetAt, ObservedAt: ms(base.Add(11 * time.Minute))}, UserID: "u1", HostID: "h1"},
			// 非法：used > 1
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 1.05, ResetAt: resetAt, ObservedAt: ms(base.Add(12 * time.Minute))}, UserID: "u1", HostID: "h1"},
			// 非法：NaN
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: math.NaN(), ResetAt: resetAt, ObservedAt: ms(base.Add(13 * time.Minute))}, UserID: "u1", HostID: "h1"},
			// 非法：reset_at <= 校正后观测时间
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.8, ResetAt: resetAt, ObservedAt: resetAt}, UserID: "u1", HostID: "h1"},
			// 合法：主机时钟快了 10 分钟（ObservedAt 看似晚于 resetAt，但校正后早于 resetAt！）
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.35, ResetAt: resetAt, ObservedAt: ms(base.Add(5*time.Hour + 5*time.Minute)), ClockOffset: (10 * time.Minute).Milliseconds()}, UserID: "u1", HostID: "h1"},
		},
	}

	res := Compute(in)
	if len(res.Cycles) != 1 {
		t.Fatalf("应只有 1 条合法观测创建 1 个周期，got %d", len(res.Cycles))
	}
	c := res.Cycles[0]
	if !almostEqual(c.UsedFraction, 0.35, 1e-9) {
		t.Errorf("UsedFraction = %.4f, want 0.35", c.UsedFraction)
	}
	if c.LastObservedAt != ms(base.Add(4*time.Hour+55*time.Minute)) {
		t.Errorf("LastObservedAt 未按 ClockOffset 校正，got %d", c.LastObservedAt)
	}
}

// -----------------------------------------------------------------------------
// 规则 2：used == 0 不创建周期（滑动 reset_at）
// -----------------------------------------------------------------------------
func TestRule2_ZeroUsedSlidingResetDoesNotCreateCycle(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	now := ms(base.Add(2 * time.Hour))

	in := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		Observations: []SharedObservation{
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0, ResetAt: ms(base.Add(5 * time.Hour)), ObservedAt: ms(base)}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0, ResetAt: ms(base.Add(5*time.Hour + 30*time.Minute)), ObservedAt: ms(base.Add(30 * time.Minute))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0, ResetAt: ms(base.Add(6 * time.Hour)), ObservedAt: ms(base.Add(60 * time.Minute))}, UserID: "u1", HostID: "h1"},
		},
	}

	res := Compute(in)
	if len(res.Cycles) != 0 {
		t.Fatalf("used=0 滑动 reset_at 不应创建周期，got %d", len(res.Cycles))
	}
	if len(res.NaturalWindows) != 3 {
		t.Fatalf("无周期时应提供 3 个自然窗口，got %d", len(res.NaturalWindows))
	}
}

// -----------------------------------------------------------------------------
// 规则 3 & 4：容差归并（5h=5m / 7d=30m）、reset_at 取最新、used 取最大、迟到旧观测归旧周期
// -----------------------------------------------------------------------------
func TestRule3And4_ToleranceLatestResetMaxUsedAndLateObservation(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	c1Reset := ms(base.Add(5 * time.Hour))
	c2Reset := ms(base.Add(10 * time.Hour))
	now := ms(base.Add(8 * time.Hour))

	in := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		Observations: []SharedObservation{
			// 周期 1：两条在 5m 容差内，最新 reset_at = c1Reset + 4m；used 取最大值 0.45
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.45, ResetAt: c1Reset, ObservedAt: ms(base.Add(1 * time.Hour))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.42, ResetAt: c1Reset + (4 * time.Minute).Milliseconds(), ObservedAt: ms(base.Add(2 * time.Hour))}, UserID: "u1", HostID: "h2"},
			// 周期 2：超出 5m 容差，新建周期
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.15, ResetAt: c2Reset, ObservedAt: ms(base.Add(6 * time.Hour))}, UserID: "u1", HostID: "h1"},
			// 迟到的旧周期观测（补报晚到，但 observed_at 在旧周期内且 reset_at 在旧周期容差内）
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.60, ResetAt: c1Reset + (3 * time.Minute).Milliseconds(), ObservedAt: ms(base.Add(3 * time.Hour))}, UserID: "u2", HostID: "h3"},
			// 7d 池：两条相差 25 分钟 <= 30m 容差 -> 归入同一周期
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-weekly", UsedFraction: 0.20, ResetAt: ms(base.Add(7 * 24 * time.Hour)), ObservedAt: ms(base.Add(1 * time.Hour))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-weekly", UsedFraction: 0.25, ResetAt: ms(base.Add(7*24*time.Hour + 25*time.Minute)), ObservedAt: ms(base.Add(2 * time.Hour))}, UserID: "u1", HostID: "h2"},
		},
	}

	res := Compute(in)
	var c5h, c7d []Cycle
	for _, c := range res.Cycles {
		if c.QuotaPool == "gemini-5h" {
			c5h = append(c5h, c)
		} else if c.QuotaPool == "gemini-weekly" {
			c7d = append(c7d, c)
		}
	}
	if len(c5h) != 2 {
		t.Fatalf("5h 池应有 2 个周期，got %d", len(c5h))
	}
	if len(c7d) != 1 {
		t.Fatalf("7d 池 25m 差值应归并成 1 个周期，got %d", len(c7d))
	}

	// 最新周期（周期 2）不受迟到旧观测影响
	cur := findCycleByReset(c5h, c2Reset)
	if cur == nil || !almostEqual(cur.UsedFraction, 0.15, 1e-9) {
		t.Fatalf("当前周期不应受迟到旧观测影响，got %+v", cur)
	}
	// 旧周期（周期 1）吸收迟到观测：reset_at 取观测时间最新（3h 时的 c1Reset+3m），used 取最大值 0.60
	old := findCycleByReset(c5h, c1Reset+(3*time.Minute).Milliseconds())
	if old == nil {
		t.Fatalf("旧周期 reset_at 应取最新观测时间的值，got %+v", c5h)
	}
	if !almostEqual(old.UsedFraction, 0.60, 1e-9) {
		t.Errorf("旧周期 used 应为 0.60，got %.4f", old.UsedFraction)
	}
	if old.ObservationCount != 3 {
		t.Errorf("旧周期观测数应为 3，got %d", old.ObservationCount)
	}
}

// -----------------------------------------------------------------------------
// 规则 5 + 完成标准：提前重置、孤立单次下降忽略、组内账号延迟更新不拉低 used 且不误判提前重置
// -----------------------------------------------------------------------------
func TestRule5_DelayedAccountDoesNotLowerUsedOrTriggerEarlyReset(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	resetAt := ms(base.Add(5 * time.Hour))
	now := ms(base.Add(2 * time.Hour))

	in := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		QuotaGroups: []QuotaGroup{
			{ID: "fam", Provider: model.ProviderGoogle, Name: "家庭组"},
		},
		GroupAssignments: []GroupAssignment{
			{GroupID: "fam", AccountKey: "accA", ValidFrom: 0},
			{GroupID: "fam", AccountKey: "accB", ValidFrom: 0},
		},
		Observations: []SharedObservation{
			// 账号 A 观测到 60%
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.60, ResetAt: resetAt, ObservedAt: ms(base.Add(10 * time.Minute))}, UserID: "u1", HostID: "h1"},
			// 账号 B 延迟更新，连续多次报告 20%（跨账号相差 40pp，但不能拉低 used，也不能误判提前重置！）
			{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.20, ResetAt: resetAt, ObservedAt: ms(base.Add(15 * time.Minute))}, UserID: "u2", HostID: "h2"},
			{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.22, ResetAt: resetAt, ObservedAt: ms(base.Add(20 * time.Minute))}, UserID: "u2", HostID: "h2"},
			// 账号 A 孤立单次下降到 10%，随后恢复到 65%（单次毛刺应忽略）
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.10, ResetAt: resetAt, ObservedAt: ms(base.Add(25 * time.Minute))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.65, ResetAt: resetAt, ObservedAt: ms(base.Add(30 * time.Minute))}, UserID: "u1", HostID: "h1"},
		},
	}

	res := Compute(in)
	if len(res.Cycles) != 1 {
		t.Fatalf("跨账号延迟和孤立单次下降不应拆出新周期，got %d", len(res.Cycles))
	}
	c := res.Cycles[0]
	if c.EarlyReset || c.Status == StatusEarlyReset {
		t.Errorf("不应误判为提前重置，got %+v", c)
	}
	if !almostEqual(c.UsedFraction, 0.65, 1e-9) {
		t.Errorf("UsedFraction 应取最大值 0.65，got %.4f", c.UsedFraction)
	}
}

func TestRule5_ConfirmedEarlyResetAndDelayedAccountRouting(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	resetAt := ms(base.Add(5 * time.Hour))
	splitTime := ms(base.Add(60 * time.Minute))
	now := ms(base.Add(2 * time.Hour))

	in := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		QuotaGroups: []QuotaGroup{
			{ID: "fam", Provider: model.ProviderGoogle, Name: "家庭组"},
		},
		GroupAssignments: []GroupAssignment{
			{GroupID: "fam", AccountKey: "accA", ValidFrom: 0},
			{GroupID: "fam", AccountKey: "accB", ValidFrom: 0},
		},
		Observations: []SharedObservation{
			// 提前重置前
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.60, ResetAt: resetAt, ObservedAt: ms(base.Add(20 * time.Minute))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.58, ResetAt: resetAt, ObservedAt: ms(base.Add(25 * time.Minute))}, UserID: "u2", HostID: "h2"},
			// 账号 A 在 11:00 观测到下降至 10%，并在 11:05 确认仍处于低位 12% -> 确认提前重置
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.10, ResetAt: resetAt, ObservedAt: splitTime}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.12, ResetAt: resetAt, ObservedAt: ms(base.Add(65 * time.Minute))}, UserID: "u1", HostID: "h1"},
			// 账号 B 在 11:08 仍未收到刷新，报 0.58 -> 应归入旧周期，不拉高新周期的 used！
			{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.58, ResetAt: resetAt, ObservedAt: ms(base.Add(68 * time.Minute))}, UserID: "u2", HostID: "h2"},
			// 账号 B 在 11:15 终于观测到低位 0.18 -> 切换到新周期
			{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.18, ResetAt: resetAt, ObservedAt: ms(base.Add(75 * time.Minute))}, UserID: "u2", HostID: "h2"},
		},
	}

	res := Compute(in)
	if len(res.Cycles) != 2 {
		t.Fatalf("确认提前重置应拆为 2 个周期，got %d", len(res.Cycles))
	}
	// Cycles 按 StartsAt 倒序：索引 0 为新周期，索引 1 为旧周期
	newC, oldC := res.Cycles[0], res.Cycles[1]
	if !oldC.EarlyReset || oldC.Status != StatusEarlyReset || oldC.EndsAt != splitTime {
		t.Errorf("旧周期应标记 early_reset 并在 splitTime 关闭，got %+v", oldC)
	}
	if !almostEqual(oldC.UsedFraction, 0.60, 1e-9) {
		t.Errorf("旧周期 used 应为 0.60，got %.4f", oldC.UsedFraction)
	}
	if newC.StartsAt != splitTime || newC.EndsAt != resetAt || newC.EarlyReset {
		t.Errorf("新周期起点应为 splitTime，终点为 resetAt，got %+v", newC)
	}
	if !almostEqual(newC.UsedFraction, 0.18, 1e-9) {
		t.Errorf("新周期 used 应为 0.18（未被延迟账号的 0.58 污染），got %.4f", newC.UsedFraction)
	}
}

func TestRule5_AlternatingStaleAndFreshDoesNotTriggerEarlyReset(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	resetAt := ms(base.Add(7 * 24 * time.Hour))
	now := ms(base.Add(2 * time.Hour))

	// 合成数据：同一主机同账号多终端/多客户端交替上报（含同秒内 25.2% 与 15.7% 交替、
	// 以及短时连续多条陈旧低位 46.8% 与 76.1% 交替），均不应误切周期。
	obs := []SharedObservation{
		{Observation: model.Observation{AccountRef: "acc-multi", QuotaPool: "gemini-weekly", UsedFraction: 0.252, ResetAt: resetAt, ObservedAt: ms(base.Add(10 * time.Minute))}, UserID: "u1", HostID: "h1"},
		// 同一毫秒/同秒交替上报
		{Observation: model.Observation{AccountRef: "acc-multi", QuotaPool: "gemini-weekly", UsedFraction: 0.157, ResetAt: resetAt, ObservedAt: ms(base.Add(10*time.Minute + time.Second))}, UserID: "u1", HostID: "h1"},
		{Observation: model.Observation{AccountRef: "acc-multi", QuotaPool: "gemini-weekly", UsedFraction: 0.252, ResetAt: resetAt, ObservedAt: ms(base.Add(10*time.Minute + time.Second))}, UserID: "u1", HostID: "h1"},
		// 短时连续 3 条低位（跨越 2 分钟 < 5 分钟确认窗口），随后恢复高位
		{Observation: model.Observation{AccountRef: "acc-multi", QuotaPool: "gemini-weekly", UsedFraction: 0.157, ResetAt: resetAt, ObservedAt: ms(base.Add(20 * time.Minute))}, UserID: "u1", HostID: "h1"},
		{Observation: model.Observation{AccountRef: "acc-multi", QuotaPool: "gemini-weekly", UsedFraction: 0.157, ResetAt: resetAt, ObservedAt: ms(base.Add(20*time.Minute + 500*time.Millisecond))}, UserID: "u1", HostID: "h1"},
		{Observation: model.Observation{AccountRef: "acc-multi", QuotaPool: "gemini-weekly", UsedFraction: 0.157, ResetAt: resetAt, ObservedAt: ms(base.Add(22 * time.Minute))}, UserID: "u1", HostID: "h1"},
		{Observation: model.Observation{AccountRef: "acc-multi", QuotaPool: "gemini-weekly", UsedFraction: 0.280, ResetAt: resetAt, ObservedAt: ms(base.Add(23 * time.Minute))}, UserID: "u1", HostID: "h1"},
		// 再次出现高值 76.1% 与短时突发低值 46.8%（跨 30 秒），再回到 76.1%
		{Observation: model.Observation{AccountRef: "acc-multi", QuotaPool: "gemini-weekly", UsedFraction: 0.761, ResetAt: resetAt, ObservedAt: ms(base.Add(30 * time.Minute))}, UserID: "u1", HostID: "h1"},
		{Observation: model.Observation{AccountRef: "acc-multi", QuotaPool: "gemini-weekly", UsedFraction: 0.468, ResetAt: resetAt, ObservedAt: ms(base.Add(30*time.Minute + 5*time.Second))}, UserID: "u1", HostID: "h1"},
		{Observation: model.Observation{AccountRef: "acc-multi", QuotaPool: "gemini-weekly", UsedFraction: 0.468, ResetAt: resetAt, ObservedAt: ms(base.Add(30*time.Minute + 6*time.Second))}, UserID: "u1", HostID: "h1"},
		{Observation: model.Observation{AccountRef: "acc-multi", QuotaPool: "gemini-weekly", UsedFraction: 0.761, ResetAt: resetAt, ObservedAt: ms(base.Add(30*time.Minute + 20*time.Second))}, UserID: "u1", HostID: "h1"},
	}

	in := Input{
		Now:          now,
		Pricing:      syntheticPricing(),
		PoolRules:    syntheticRules(),
		Members:      []Member{{UserID: "u1", Nickname: "Alice"}, {UserID: "u2", Nickname: "Bob"}},
		Hosts:        []Host{{HostID: "h1", UserID: "u1", LastHeartbeat: now}, {HostID: "h2", UserID: "u2", LastHeartbeat: now}},
		Observations: obs,
		Events: []SharedEvent{
			usdEvent("e1", ms(base.Add(15*time.Minute)), "u1", "h1", "acc-multi", "test-gemini", 6.0),
			usdEvent("e2", ms(base.Add(35*time.Minute)), "u2", "h2", "acc-multi", "test-gemini", 4.0),
		},
	}

	res := Compute(in)
	if len(res.Cycles) != 1 {
		t.Fatalf("交替陈旧上报不应误切周期，got %d cycles: %+v", len(res.Cycles), res.Cycles)
	}
	c := res.Cycles[0]
	if c.EarlyReset || c.Status != StatusActive {
		t.Errorf("周期应保持 active 且不标 early_reset，got status=%s early=%v", c.Status, c.EarlyReset)
	}
	if !almostEqual(c.UsedFraction, 0.761, 1e-9) {
		t.Errorf("UsedFraction 应保持最高值 0.761，got %.4f", c.UsedFraction)
	}
	if !almostEqual(c.ReportedUSD, 10.0, 1e-9) {
		t.Errorf("两笔事件应全部汇总在同一周期（10.0），got %.4f", c.ReportedUSD)
	}
}

func TestRule5_ResetAtJumpClosesOldCycleAsEarlyReset(t *testing.T) {
	// 7d 周周期 [Dec 1 06:00, Dec 8 06:00) 在 Dec 5 22:00 官方提前重置，
	// 新周期为 [Dec 5 22:00, Dec 12 22:00)。在 now = Dec 6 12:00 时：
	// 旧周期应在 Dec 5 22:00 关闭并标 early_reset，仅新周期为 active。
	oldStart := time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
	oldReset := oldStart.Add(7 * 24 * time.Hour)
	newStart := time.Date(2026, 12, 5, 22, 0, 0, 0, time.UTC)
	newReset := newStart.Add(7 * 24 * time.Hour)
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	in := Input{
		Now:       ms(now),
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		Members:   []Member{{UserID: "u1", Nickname: "Alice"}},
		Hosts:     []Host{{HostID: "h1", UserID: "u1", LastHeartbeat: ms(now)}},
		Observations: []SharedObservation{
			{Observation: model.Observation{AccountRef: "acc-wk", QuotaPool: "gemini-weekly", UsedFraction: 0.73, ResetAt: ms(oldReset), ObservedAt: ms(newStart.Add(-10 * time.Minute))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "acc-wk", QuotaPool: "gemini-weekly", UsedFraction: 0.02, ResetAt: ms(newReset), ObservedAt: ms(newStart.Add(5 * time.Minute))}, UserID: "u1", HostID: "h1"},
		},
		Events: []SharedEvent{
			usdEvent("e-old", ms(newStart.Add(-1*time.Hour)), "u1", "h1", "acc-wk", "test-gemini", 20.0),
			usdEvent("e-new", ms(newStart.Add(1*time.Hour)), "u1", "h1", "acc-wk", "test-gemini", 5.0),
		},
	}

	res := Compute(in)
	if len(res.Cycles) != 2 {
		t.Fatalf("应有 2 个周周期，got %d", len(res.Cycles))
	}
	newC, oldC := res.Cycles[0], res.Cycles[1]
	if newC.Status != StatusActive || newC.EarlyReset || newC.StartsAt != ms(newStart) || newC.EndsAt != ms(newReset) {
		t.Errorf("新周期应为 active [%d, %d)，got %+v", ms(newStart), ms(newReset), newC)
	}
	if oldC.Status != StatusEarlyReset || !oldC.EarlyReset || oldC.EarlyResetAt != ms(newStart) || oldC.EndsAt != ms(newStart) {
		t.Errorf("旧周期应在新起点 %d 关闭并标 early_reset，got status=%s early=%v endsAt=%d", ms(newStart), oldC.Status, oldC.EarlyReset, oldC.EndsAt)
	}
	if !almostEqual(oldC.ReportedUSD, 20.0, 1e-9) || !almostEqual(newC.ReportedUSD, 5.0, 1e-9) {
		t.Errorf("事件金额归属异常: old=%.2f new=%.2f", oldC.ReportedUSD, newC.ReportedUSD)
	}
}

func TestRule5_ChainedResetAtJumpsCloseEachPredecessor(t *testing.T) {
	c1Start := time.Date(2026, 12, 2, 1, 0, 0, 0, time.UTC)
	c2Start := time.Date(2026, 12, 5, 23, 0, 0, 0, time.UTC)
	c3Start := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	in := Input{
		Now:       ms(now),
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		Observations: []SharedObservation{
			{Observation: model.Observation{AccountRef: "acc-chain", QuotaPool: "gemini-weekly", UsedFraction: 0.54, ResetAt: ms(c1Start.Add(7 * 24 * time.Hour)), ObservedAt: ms(c1Start.Add(24 * time.Hour))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "acc-chain", QuotaPool: "gemini-weekly", UsedFraction: 0.31, ResetAt: ms(c2Start.Add(7 * 24 * time.Hour)), ObservedAt: ms(c2Start.Add(2 * time.Hour))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "acc-chain", QuotaPool: "gemini-weekly", UsedFraction: 0.15, ResetAt: ms(c3Start.Add(7 * 24 * time.Hour)), ObservedAt: ms(c3Start.Add(2 * time.Hour))}, UserID: "u1", HostID: "h1"},
		},
	}

	res := Compute(in)
	if len(res.Cycles) != 3 {
		t.Fatalf("应有 3 个周期，got %d", len(res.Cycles))
	}
	c3, c2, c1 := res.Cycles[0], res.Cycles[1], res.Cycles[2]
	if c3.Status != StatusActive || c3.EarlyReset {
		t.Errorf("最新周期 c3 应为 active，got %+v", c3)
	}
	if c2.Status != StatusEarlyReset || !c2.EarlyReset || c2.EndsAt != ms(c3Start) {
		t.Errorf("c2 应在 c3 起点关闭并标 early_reset，got %+v", c2)
	}
	if c1.Status != StatusEarlyReset || !c1.EarlyReset || c1.EndsAt != ms(c2Start) {
		t.Errorf("c1 应在 c2 起点关闭并标 early_reset，got %+v", c1)
	}
}

func TestRule5_ConflictCyclesNotClosedAsEarlyReset(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	now := ms(base.Add(2 * time.Hour))
	resetA := ms(base.Add(5 * time.Hour))
	resetB := ms(base.Add(6 * time.Hour))

	in := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		QuotaGroups: []QuotaGroup{
			{ID: "bad-grp", Provider: model.ProviderGoogle, Name: "误合并组"},
		},
		GroupAssignments: []GroupAssignment{
			{GroupID: "bad-grp", AccountKey: "accA", ValidFrom: 0},
			{GroupID: "bad-grp", AccountKey: "accB", ValidFrom: 0},
		},
		Observations: []SharedObservation{
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.20, ResetAt: resetA, ObservedAt: ms(base)}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.30, ResetAt: resetB, ObservedAt: ms(base.Add(2 * time.Minute))}, UserID: "u2", HostID: "h2"},
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.25, ResetAt: resetA, ObservedAt: ms(base.Add(37 * time.Minute))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.35, ResetAt: resetB, ObservedAt: ms(base.Add(38 * time.Minute))}, UserID: "u2", HostID: "h2"},
		},
	}

	res := Compute(in)
	if len(res.Cycles) != 2 {
		t.Fatalf("应保留 2 个冲突周期，got %d", len(res.Cycles))
	}
	for _, c := range res.Cycles {
		if c.Status != StatusConflict || !c.Conflict || c.EarlyReset {
			t.Errorf("冲突周期不应被误关为 early_reset，got status=%s conflict=%v early=%v", c.Status, c.Conflict, c.EarlyReset)
		}
	}
}

// -----------------------------------------------------------------------------
// 规则 6：不同主机/账号持续 30 分钟以上给出超出容差的 reset_at -> conflict
// -----------------------------------------------------------------------------
func TestRule6_ConflictDetection(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	now := ms(base.Add(2 * time.Hour))
	resetA := ms(base.Add(5 * time.Hour))
	resetB := ms(base.Add(6 * time.Hour)) // 相差 60m > 5m 容差

	// 情况 1：持续 35 分钟 -> 标记 conflict
	inConflict := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		QuotaGroups: []QuotaGroup{
			{ID: "bad-merge", Provider: model.ProviderGoogle, Name: "误合并组"},
		},
		GroupAssignments: []GroupAssignment{
			{GroupID: "bad-merge", AccountKey: "accA", ValidFrom: 0},
			{GroupID: "bad-merge", AccountKey: "accB", ValidFrom: 0},
		},
		Observations: []SharedObservation{
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.20, ResetAt: resetA, ObservedAt: ms(base)}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.30, ResetAt: resetB, ObservedAt: ms(base.Add(2 * time.Minute))}, UserID: "u2", HostID: "h2"},
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.25, ResetAt: resetA, ObservedAt: ms(base.Add(37 * time.Minute))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.35, ResetAt: resetB, ObservedAt: ms(base.Add(38 * time.Minute))}, UserID: "u2", HostID: "h2"},
		},
	}
	res := Compute(inConflict)
	if len(res.Cycles) != 2 {
		t.Fatalf("应保留各自周期，got %d", len(res.Cycles))
	}
	for _, c := range res.Cycles {
		if !c.Conflict || c.Status != StatusConflict {
			t.Errorf("持续 >= 30m 冲突应标 conflict，got %+v", c)
		}
		if len(c.ConflictObservations) != 2 {
			t.Errorf("应展示双方观测，got %+v", c.ConflictObservations)
		}
		if c.Complete {
			t.Errorf("冲突周期不应计为完整参与 K 校准")
		}
	}

	// 情况 2：仅持续 20 分钟（< 30 分钟） -> 不标 conflict
	inShort := inConflict
	inShort.Observations = []SharedObservation{
		{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.20, ResetAt: resetA, ObservedAt: ms(base)}, UserID: "u1", HostID: "h1"},
		{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.30, ResetAt: resetB, ObservedAt: ms(base.Add(2 * time.Minute))}, UserID: "u2", HostID: "h2"},
		{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.25, ResetAt: resetA, ObservedAt: ms(base.Add(20 * time.Minute))}, UserID: "u1", HostID: "h1"},
		{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.35, ResetAt: resetB, ObservedAt: ms(base.Add(21 * time.Minute))}, UserID: "u2", HostID: "h2"},
	}
	resShort := Compute(inShort)
	for _, c := range resShort.Cycles {
		if c.Conflict {
			t.Errorf("持续不足 30m 不应标 conflict，got %+v", c)
		}
	}
}

// -----------------------------------------------------------------------------
// 规则 7：同组同池周期时间重叠时，事件只计入起点较晚的周期
// -----------------------------------------------------------------------------
func TestRule7_OverlappingCyclesAssignEventToLaterStart(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	// C1: [10:00, 15:00), C2: [11:00, 16:00)，重叠区间 [11:00, 15:00)
	c1Reset := ms(base.Add(5 * time.Hour))
	c2Reset := ms(base.Add(6 * time.Hour))
	now := ms(base.Add(4 * time.Hour))

	in := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		Members:   []Member{{UserID: "u1", Nickname: "Alice"}},
		Hosts:     []Host{{HostID: "h1", UserID: "u1", LastHeartbeat: now}},
		Observations: []SharedObservation{
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.30, ResetAt: c1Reset, ObservedAt: ms(base.Add(30 * time.Minute))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.20, ResetAt: c2Reset, ObservedAt: ms(base.Add(90 * time.Minute))}, UserID: "u1", HostID: "h1"},
		},
		Events: []SharedEvent{
			// 10:30 仅落入 C1
			usdEvent("e1", ms(base.Add(30*time.Minute)), "u1", "h1", "acc1", "test-gemini", 4.0),
			// 12:00 落入重叠区间 [11:00, 15:00) -> 只计入起点较晚的 C2
			usdEvent("e2", ms(base.Add(2*time.Hour)), "u1", "h1", "acc1", "test-gemini", 10.0),
		},
	}

	res := Compute(in)
	c1 := findCycleByReset(res.Cycles, c1Reset)
	c2 := findCycleByReset(res.Cycles, c2Reset)
	if c1 == nil || c2 == nil {
		t.Fatalf("应生成 C1 与 C2，got %+v", res.Cycles)
	}
	if !almostEqual(c1.ReportedUSD, 4.0, 1e-9) {
		t.Errorf("C1 应只含 4.0 美元，got %.4f", c1.ReportedUSD)
	}
	if !almostEqual(c2.ReportedUSD, 10.0, 1e-9) {
		t.Errorf("C2 应含重叠事件 10.0 美元，got %.4f", c2.ReportedUSD)
	}
}

// -----------------------------------------------------------------------------
// 文档 62% 示例：K = 0.5758 $/%, 已用 62%, 甲 18.2 / 乙 9.6 / 丙 1.1 -> G≈6.8, 份额 51%/27%/3%/19%, 合计 100%
// -----------------------------------------------------------------------------
func TestDocExample62Percent(t *testing.T) {
	base := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	// 用 5 个已结束且覆盖完整的历史周期把 K 校准为 0.5758 美元/%
	// 每个历史周期：used = 50%，ReportedUSD = 50 * 0.5758 = 28.79 美元
	var obs []SharedObservation
	var evs []SharedEvent
	for i := 0; i < 5; i++ {
		cStart := base.Add(time.Duration(i*10) * time.Hour)
		cReset := cStart.Add(5 * time.Hour)
		obs = append(obs, SharedObservation{
			Observation: model.Observation{
				AccountRef:   "acc-shared",
				QuotaPool:    "gemini-5h",
				UsedFraction: 0.50,
				ResetAt:      ms(cReset),
				ObservedAt:   ms(cStart.Add(4 * time.Hour)),
			},
			UserID: "u1", HostID: "h1",
		})
		evs = append(evs, usdEvent(
			"hist-"+string(rune('a'+i)),
			ms(cStart.Add(2*time.Hour)),
			"u1", "h1", "acc-shared", "test-gemini", 28.79,
		))
	}

	// 当前周期（第 6 个周期）：官方已用 62%
	curStart := base.Add(60 * time.Hour)
	curReset := curStart.Add(5 * time.Hour)
	now := ms(curStart.Add(3 * time.Hour))
	obs = append(obs, SharedObservation{
		Observation: model.Observation{
			AccountRef:   "acc-shared",
			QuotaPool:    "gemini-5h",
			UsedFraction: 0.62,
			ResetAt:      ms(curReset),
			ObservedAt:   ms(curStart.Add(2*time.Hour + 50*time.Minute)),
		},
		UserID: "u1", HostID: "h1",
	})
	evs = append(evs,
		usdEvent("cur-1", ms(curStart.Add(30*time.Minute)), "u1", "h1", "acc-shared", "test-gemini", 18.2),
		usdEvent("cur-2", ms(curStart.Add(60*time.Minute)), "u2", "h2", "acc-shared", "test-gemini", 9.6),
		usdEvent("cur-3", ms(curStart.Add(90*time.Minute)), "u3", "h3", "acc-shared", "test-gemini", 1.1),
	)

	in := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		Members: []Member{
			{UserID: "u1", Nickname: "甲", JoinedAt: ms(base.Add(-24 * time.Hour))},
			{UserID: "u2", Nickname: "乙", JoinedAt: ms(base.Add(-24 * time.Hour))},
			{UserID: "u3", Nickname: "丙", JoinedAt: ms(base.Add(-24 * time.Hour))},
		},
		Hosts: []Host{
			{HostID: "h1", UserID: "u1", Hostname: "m1", LastHeartbeat: now},
			{HostID: "h2", UserID: "u2", Hostname: "m2", LastHeartbeat: now},
			{HostID: "h3", UserID: "u3", Hostname: "m3", LastHeartbeat: now},
		},
		Shares: []Share{
			{UserID: "u1", AccountKey: "acc-shared", ValidFrom: ms(base.Add(-24 * time.Hour))},
			{UserID: "u2", AccountKey: "acc-shared", ValidFrom: ms(base.Add(-24 * time.Hour))},
			{UserID: "u3", AccountKey: "acc-shared", ValidFrom: ms(base.Add(-24 * time.Hour))},
		},
		Observations: obs,
		Events:       evs,
	}

	res := Compute(in)
	cur := findCycleByReset(res.Cycles, ms(curReset))
	if cur == nil {
		t.Fatal("未找到当前周期")
	}
	if cur.KStatus != KStatusCalibrated {
		t.Fatalf("KStatus = %s, want calibrated", cur.KStatus)
	}
	if !almostEqual(cur.K, 0.5758, 1e-6) {
		t.Errorf("K = %.6f, want 0.5758", cur.K)
	}
	if !almostEqual(cur.ExpectedUSD, 35.6996, 1e-4) {
		t.Errorf("ExpectedUSD = %.4f, want ~35.6996", cur.ExpectedUSD)
	}
	if !almostEqual(cur.ReportedUSD, 28.9, 1e-6) {
		t.Errorf("ReportedUSD = %.4f, want 28.9", cur.ReportedUSD)
	}
	if !almostEqual(cur.GapUSD, 6.7996, 1e-4) {
		t.Errorf("GapUSD = %.4f, want ~6.7996", cur.GapUSD)
	}

	// 四舍五入百分比与文档示例 51%、27%、3%、未上报 19% 一致
	gotPct := make(map[string]int)
	for _, m := range cur.Members {
		gotPct[m.Nickname] = int(math.Round(m.Share * 100))
	}
	if gotPct["甲"] != 51 || gotPct["乙"] != 27 || gotPct["丙"] != 3 || int(math.Round(cur.GapShare*100)) != 19 {
		t.Errorf("份额百分比不符文档示例：got %v gap=%d%%, want 甲=51 乙=27 丙=3 gap=19", gotPct, int(math.Round(cur.GapShare*100)))
	}
	if !almostEqual(sumMemberShares(*cur), 1.0, 1e-9) {
		t.Errorf("份额与缺口合计应为 100%%，got %.9f", sumMemberShares(*cur))
	}
}

// -----------------------------------------------------------------------------
// 四种拼车形态（共登 / 家庭组各用各 / 混合 / 一人多账号），份额与缺口合计为 100%
// -----------------------------------------------------------------------------
func TestFourCarpoolTopologies(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// 公共构造器：先造 5 个完整历史周期使 K = 1.0 $/%(即 100% = $100)
	makeHistory := func(accKey, userID, hostID string) ([]SharedObservation, []SharedEvent) {
		var obs []SharedObservation
		var evs []SharedEvent
		for i := 0; i < 5; i++ {
			s := base.Add(time.Duration(i*10) * time.Hour)
			r := s.Add(5 * time.Hour)
			obs = append(obs, SharedObservation{
				Observation: model.Observation{AccountRef: accKey, QuotaPool: "gemini-5h", UsedFraction: 0.40, ResetAt: ms(r), ObservedAt: ms(s.Add(4 * time.Hour))},
				UserID:      userID, HostID: hostID,
			})
			evs = append(evs, usdEvent("h-"+accKey+"-"+string(rune('0'+i)), ms(s.Add(2*time.Hour)), userID, hostID, accKey, "test-gemini", 40.0))
		}
		return obs, evs
	}

	curStart := base.Add(60 * time.Hour)
	curReset := curStart.Add(5 * time.Hour)
	now := ms(curStart.Add(3 * time.Hour))
	joinedBefore := ms(base.Add(-24 * time.Hour))

	// 形态 1：共登一个账号（1 账号、1 额度组、2 成员经各自机器上报）
	t.Run("shared_single_account", func(t *testing.T) {
		obs, evs := makeHistory("acc-1", "u1", "h1")
		obs = append(obs, SharedObservation{
			Observation: model.Observation{AccountRef: "acc-1", QuotaPool: "gemini-5h", UsedFraction: 0.50, ResetAt: ms(curReset), ObservedAt: ms(curStart.Add(2 * time.Hour))},
			UserID:      "u1", HostID: "h1",
		})
		evs = append(evs,
			usdEvent("e1", ms(curStart.Add(30*time.Minute)), "u1", "h1", "acc-1", "test-gemini", 20.0),
			usdEvent("e2", ms(curStart.Add(40*time.Minute)), "u2", "h2", "acc-1", "test-gemini", 15.0),
		)
		res := Compute(Input{
			Now: now, Pricing: syntheticPricing(), PoolRules: syntheticRules(),
			Members:      []Member{{UserID: "u1", Nickname: "甲", JoinedAt: joinedBefore}, {UserID: "u2", Nickname: "乙", JoinedAt: joinedBefore}},
			Hosts:        []Host{{HostID: "h1", UserID: "u1", LastHeartbeat: now}, {HostID: "h2", UserID: "u2", LastHeartbeat: now}},
			Shares:       []Share{{UserID: "u1", AccountKey: "acc-1", ValidFrom: joinedBefore}, {UserID: "u2", AccountKey: "acc-1", ValidFrom: joinedBefore}},
			Observations: obs, Events: evs,
		})
		c := findCycleByReset(res.Cycles, ms(curReset))
		if c == nil || len(c.Members) != 2 {
			t.Fatalf("形态 1 应有 2 位成员，got %+v", c)
		}
		if !almostEqual(c.GapUSD, 15.0, 1e-6) || !almostEqual(sumMemberShares(*c), 1.0, 1e-9) {
			t.Errorf("形态 1 缺口与份额不符：gap=%.4f sum=%.6f", c.GapUSD, sumMemberShares(*c))
		}
	})

	// 形态 2：家庭组，各用各的账号（2 账号合并为 1 额度组、2 成员）
	t.Run("family_group_separate_accounts", func(t *testing.T) {
		obs, evs := makeHistory("acc-a", "u1", "h1")
		obs = append(obs, SharedObservation{
			Observation: model.Observation{AccountRef: "acc-b", QuotaPool: "gemini-5h", UsedFraction: 0.60, ResetAt: ms(curReset), ObservedAt: ms(curStart.Add(2 * time.Hour))},
			UserID:      "u2", HostID: "h2",
		})
		evs = append(evs,
			usdEvent("e1", ms(curStart.Add(30*time.Minute)), "u1", "h1", "acc-a", "test-gemini", 30.0),
			usdEvent("e2", ms(curStart.Add(40*time.Minute)), "u2", "h2", "acc-b", "test-gemini", 20.0),
		)
		res := Compute(Input{
			Now: now, Pricing: syntheticPricing(), PoolRules: syntheticRules(),
			Members:          []Member{{UserID: "u1", Nickname: "甲", JoinedAt: joinedBefore}, {UserID: "u2", Nickname: "乙", JoinedAt: joinedBefore}},
			Hosts:            []Host{{HostID: "h1", UserID: "u1", LastHeartbeat: now}, {HostID: "h2", UserID: "u2", LastHeartbeat: now}},
			Shares:           []Share{{UserID: "u1", AccountKey: "acc-a", ValidFrom: joinedBefore}, {UserID: "u2", AccountKey: "acc-b", ValidFrom: joinedBefore}},
			QuotaGroups:      []QuotaGroup{{ID: "fam-1", Provider: model.ProviderGoogle, Name: "家庭组"}},
			GroupAssignments: []GroupAssignment{{GroupID: "fam-1", AccountKey: "acc-a"}, {GroupID: "fam-1", AccountKey: "acc-b"}},
			Observations:     obs, Events: evs,
		})
		c := findCycleByReset(res.Cycles, ms(curReset))
		if c == nil || c.QuotaGroupID != "fam-1" || len(c.Members) != 2 {
			t.Fatalf("形态 2 应归入同一家庭组周期且有 2 位成员，got %+v", c)
		}
		if !almostEqual(c.GapUSD, 10.0, 1e-6) || !almostEqual(sumMemberShares(*c), 1.0, 1e-9) {
			t.Errorf("形态 2 缺口与份额不符：gap=%.4f sum=%.6f", c.GapUSD, sumMemberShares(*c))
		}
	})

	// 形态 3：混合拼车（甲用 acc-a、乙用 acc-b、丙丁共登 acc-c，3 账号合并为 1 额度组，4 人各有份额）
	t.Run("hybrid_family_plus_shared_account", func(t *testing.T) {
		obs, evs := makeHistory("acc-a", "u1", "h1")
		obs = append(obs,
			SharedObservation{Observation: model.Observation{AccountRef: "acc-a", QuotaPool: "gemini-5h", UsedFraction: 0.80, ResetAt: ms(curReset), ObservedAt: ms(curStart.Add(2 * time.Hour))}, UserID: "u1", HostID: "h1"},
			SharedObservation{Observation: model.Observation{AccountRef: "acc-c", QuotaPool: "gemini-5h", UsedFraction: 0.72, ResetAt: ms(curReset), ObservedAt: ms(curStart.Add(2*time.Hour + 5*time.Minute))}, UserID: "u3", HostID: "h3"},
		)
		evs = append(evs,
			usdEvent("e1", ms(curStart.Add(20*time.Minute)), "u1", "h1", "acc-a", "test-gemini", 24.0),
			usdEvent("e2", ms(curStart.Add(30*time.Minute)), "u2", "h2", "acc-b", "test-gemini", 16.0),
			usdEvent("e3", ms(curStart.Add(40*time.Minute)), "u3", "h3", "acc-c", "test-gemini", 12.0),
			usdEvent("e4", ms(curStart.Add(50*time.Minute)), "u4", "h4", "acc-c", "test-gemini", 8.0),
		)
		res := Compute(Input{
			Now: now, Pricing: syntheticPricing(), PoolRules: syntheticRules(),
			Members: []Member{
				{UserID: "u1", Nickname: "甲", JoinedAt: joinedBefore},
				{UserID: "u2", Nickname: "乙", JoinedAt: joinedBefore},
				{UserID: "u3", Nickname: "丙", JoinedAt: joinedBefore},
				{UserID: "u4", Nickname: "丁", JoinedAt: joinedBefore},
			},
			Hosts: []Host{
				{HostID: "h1", UserID: "u1", LastHeartbeat: now},
				{HostID: "h2", UserID: "u2", LastHeartbeat: now},
				{HostID: "h3", UserID: "u3", LastHeartbeat: now},
				{HostID: "h4", UserID: "u4", LastHeartbeat: now},
			},
			Shares: []Share{
				{UserID: "u1", AccountKey: "acc-a", ValidFrom: joinedBefore},
				{UserID: "u2", AccountKey: "acc-b", ValidFrom: joinedBefore},
				{UserID: "u3", AccountKey: "acc-c", ValidFrom: joinedBefore},
				{UserID: "u4", AccountKey: "acc-c", ValidFrom: joinedBefore},
			},
			QuotaGroups: []QuotaGroup{{ID: "hybrid", Provider: model.ProviderGoogle, Name: "混合家庭组"}},
			GroupAssignments: []GroupAssignment{
				{GroupID: "hybrid", AccountKey: "acc-a"},
				{GroupID: "hybrid", AccountKey: "acc-b"},
				{GroupID: "hybrid", AccountKey: "acc-c"},
			},
			Observations: obs, Events: evs,
		})
		c := findCycleByReset(res.Cycles, ms(curReset))
		if c == nil || len(c.Members) != 4 {
			t.Fatalf("混合拼车应归为一个周期且 4 人各有份额，got %+v", c)
		}
		// 应有用量 $80，已报 24+16+12+8=$60，缺口 $20（25%），四人依次 30%/20%/15%/10%，合计 100%
		if !almostEqual(c.GapUSD, 20.0, 1e-6) || !almostEqual(c.GapShare, 0.25, 1e-6) {
			t.Errorf("混合拼车缺口应为 $20 / 25%%，got $%.4f / %.4f", c.GapUSD, c.GapShare)
		}
		if !almostEqual(sumMemberShares(*c), 1.0, 1e-9) {
			t.Errorf("混合拼车份额与缺口合计应为 100%%，got %.9f", sumMemberShares(*c))
		}
	})

	// 形态 4：一人多账号（同额度组内合并为一人，且可展开看各账号明细）
	t.Run("one_member_multiple_accounts", func(t *testing.T) {
		obs, evs := makeHistory("acc-1", "u1", "h1")
		obs = append(obs, SharedObservation{
			Observation: model.Observation{AccountRef: "acc-2", QuotaPool: "gemini-5h", UsedFraction: 0.50, ResetAt: ms(curReset), ObservedAt: ms(curStart.Add(2 * time.Hour))},
			UserID:      "u1", HostID: "h1",
		})
		evs = append(evs,
			usdEvent("e1", ms(curStart.Add(20*time.Minute)), "u1", "h1", "acc-1", "test-gemini", 18.0),
			usdEvent("e2", ms(curStart.Add(30*time.Minute)), "u1", "h1", "acc-2", "test-gemini", 12.0),
		)
		res := Compute(Input{
			Now: now, Pricing: syntheticPricing(), PoolRules: syntheticRules(),
			Members:          []Member{{UserID: "u1", Nickname: "甲", JoinedAt: joinedBefore}},
			Hosts:            []Host{{HostID: "h1", UserID: "u1", LastHeartbeat: now}},
			Shares:           []Share{{UserID: "u1", AccountKey: "acc-1", ValidFrom: joinedBefore}, {UserID: "u1", AccountKey: "acc-2", ValidFrom: joinedBefore}},
			QuotaGroups:      []QuotaGroup{{ID: "multi", Provider: model.ProviderGoogle, Name: "一人多号"}},
			GroupAssignments: []GroupAssignment{{GroupID: "multi", AccountKey: "acc-1"}, {GroupID: "multi", AccountKey: "acc-2"}},
			Observations:     obs, Events: evs,
		})
		c := findCycleByReset(res.Cycles, ms(curReset))
		if c == nil || len(c.Members) != 1 {
			t.Fatalf("一人多账号在同额度组内应合并为 1 位成员，got %+v", c)
		}
		if !almostEqual(c.Members[0].USD, 30.0, 1e-6) || len(c.Members[0].Accounts) != 2 {
			t.Errorf("成员合并金额应为 $30 且可展开 2 个账号，got %+v", c.Members[0])
		}
		if !almostEqual(c.Members[0].Share, 0.60, 1e-6) || !almostEqual(c.GapShare, 0.40, 1e-6) || !almostEqual(sumMemberShares(*c), 1.0, 1e-9) {
			t.Errorf("份额与缺口应为 60%%+40%%=100%%，got share=%.4f gap=%.4f", c.Members[0].Share, c.GapShare)
		}
	})
}

// -----------------------------------------------------------------------------
// 覆盖完整性：测试 cycles.md 列出的全部情况 + 销毁个人空间 + 补报恢复完整
// -----------------------------------------------------------------------------
func TestCoverageCompletenessAllCases(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	cStart := ms(base)
	cEnd := ms(base.Add(5 * time.Hour))
	mid := ms(base.Add(2 * time.Hour))
	now := ms(base.Add(6 * time.Hour)) // 周期已结束

	baseInput := func() Input {
		return Input{
			Now:       now,
			Pricing:   syntheticPricing(),
			PoolRules: syntheticRules(),
			Members:   []Member{{UserID: "u1", Nickname: "甲", JoinedAt: ms(base.Add(-24 * time.Hour))}},
			Hosts:     []Host{{HostID: "h1", UserID: "u1", Hostname: "m1", FirstSeen: ms(base.Add(-24 * time.Hour)), LastHeartbeat: now}},
			Shares:    []Share{{UserID: "u1", AccountKey: "acc1", ValidFrom: ms(base.Add(-24 * time.Hour))}},
			Observations: []SharedObservation{
				{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.40, ResetAt: cEnd, ObservedAt: mid}, UserID: "u1", HostID: "h1"},
			},
			Events: []SharedEvent{
				usdEvent("e1", mid, "u1", "h1", "acc1", "test-gemini", 10.0),
			},
		}
	}

	hasReason := func(c Cycle, want IncompleteReason) bool {
		for _, r := range c.IncompleteReasons {
			if r == want {
				return true
			}
		}
		return false
	}

	// 基线应完全完整
	if res := Compute(baseInput()); len(res.Cycles) != 1 || !res.Cycles[0].Complete {
		t.Fatalf("基线周期应覆盖完整，got %+v", res.Cycles)
	}

	// 1. 周期开始后才有成员加入
	t.Run("member_joined", func(t *testing.T) {
		in := baseInput()
		in.Members = append(in.Members, Member{UserID: "u2", Nickname: "乙", JoinedAt: mid})
		c := Compute(in).Cycles[0]
		if c.Complete || !hasReason(c, IncompleteMemberJoined) {
			t.Errorf("预期 member_joined，got complete=%v reasons=%v", c.Complete, c.IncompleteReasons)
		}
	})

	// 2. 周期开始后才开始共享
	t.Run("share_started", func(t *testing.T) {
		in := baseInput()
		in.Shares = []Share{{UserID: "u1", AccountKey: "acc1", ValidFrom: mid}}
		c := Compute(in).Cycles[0]
		if c.Complete || !hasReason(c, IncompleteShareStarted) {
			t.Errorf("预期 share_started，got complete=%v reasons=%v", c.Complete, c.IncompleteReasons)
		}
	})

	// 3. 周期内停止共享
	t.Run("share_stopped", func(t *testing.T) {
		in := baseInput()
		in.Shares = []Share{{UserID: "u1", AccountKey: "acc1", ValidFrom: ms(base.Add(-24 * time.Hour)), ValidTo: mid}}
		c := Compute(in).Cycles[0]
		if c.Complete || !hasReason(c, IncompleteShareStopped) {
			t.Errorf("预期 share_stopped，got complete=%v reasons=%v", c.Complete, c.IncompleteReasons)
		}
	})

	// 4. 周期内额度组归属变化（拆分或合并生效点落在周期内）
	t.Run("quota_group_changed", func(t *testing.T) {
		in := baseInput()
		in.GroupAssignments = []GroupAssignment{
			{GroupID: "g1", AccountKey: "acc1", ValidFrom: 0, ValidTo: mid},
		}
		c := Compute(in).Cycles[0]
		if c.Complete || !hasReason(c, IncompleteQuotaGroupChanged) {
			t.Errorf("预期 quota_group_changed，got complete=%v reasons=%v", c.Complete, c.IncompleteReasons)
		}
	})

	// 5a. 周期内有主机的事件被拒（带时间戳）
	t.Run("rejected_events_timestamped", func(t *testing.T) {
		in := baseInput()
		in.RejectedEvents = []RejectedEvent{{HostID: "h1", UserID: "u1", AccountKey: "acc1", At: mid}}
		c := Compute(in).Cycles[0]
		if c.Complete || !hasReason(c, IncompleteRejectedEvents) {
			t.Errorf("预期 rejected_events，got complete=%v reasons=%v", c.Complete, c.IncompleteReasons)
		}
	})

	// 5b. 周期内有主机的事件被拒（仅传 hosts.rejected_count 回退）
	t.Run("rejected_events_count_fallback", func(t *testing.T) {
		in := baseInput()
		in.Hosts[0].RejectedCount = 3
		c := Compute(in).Cycles[0]
		if c.Complete || !hasReason(c, IncompleteRejectedEvents) {
			t.Errorf("预期 rejected_events(fallback)，got complete=%v reasons=%v", c.Complete, c.IncompleteReasons)
		}
	})

	// 6. 存在未定价模型用量
	t.Run("unpriced_model", func(t *testing.T) {
		in := baseInput()
		in.PoolRules = append(in.PoolRules, PoolRule{ModelPattern: "unpriced-*", PoolPattern: "*gemini*"})
		in.Events = append(in.Events, usdEvent("e-unpriced", mid+1000, "u1", "h1", "acc1", "unpriced-xyz", 1.0))
		c := Compute(in).Cycles[0]
		if c.Complete || !hasReason(c, IncompleteUnpricedModel) || len(c.UnpricedModels) != 1 {
			t.Errorf("预期 unpriced_model，got complete=%v reasons=%v unpriced=%+v", c.Complete, c.IncompleteReasons, c.UnpricedModels)
		}
	})

	// 7. 客户端离线后尚未补报，以及恢复上线补报后重新完整
	t.Run("host_offline_and_backfill_recovery", func(t *testing.T) {
		in := baseInput()
		in.Hosts[0].LastHeartbeat = ms(base.Add(3 * time.Hour)) // 在周期结束前离线且未恢复
		c := Compute(in).Cycles[0]
		if c.Complete || !hasReason(c, IncompleteHostOffline) {
			t.Errorf("预期 host_offline_unbackfilled，got complete=%v reasons=%v", c.Complete, c.IncompleteReasons)
		}
		// 恢复上线并完成补报后重算，周期重新变完整
		in.Hosts[0].LastHeartbeat = now
		in.Hosts[0].Backfilling = false
		in.Hosts[0].Pending = 0
		cRecovered := Compute(in).Cycles[0]
		if !cRecovered.Complete {
			t.Errorf("补报恢复后周期应重新完整，got reasons=%v", cRecovered.IncompleteReasons)
		}
	})

	// 8. 销毁个人空间导致相关周期不完整；若在周期开始前已退出，则销毁不影响该周期
	t.Run("member_destroyed", func(t *testing.T) {
		in := baseInput()
		in.Members[0].DestroyedAt = cEnd + 1000 // 周期结束后销毁，但该周期历史数据已被移除
		c := Compute(in).Cycles[0]
		if c.Complete || !hasReason(c, IncompleteMemberDestroyed) {
			t.Errorf("预期 member_destroyed，got complete=%v reasons=%v", c.Complete, c.IncompleteReasons)
		}

		inLeftBefore := baseInput()
		inLeftBefore.Members = append(inLeftBefore.Members, Member{
			UserID: "u-old", Nickname: "已退成员",
			JoinedAt:    ms(base.Add(-48 * time.Hour)),
			LeftAt:      cStart - 1000,
			DestroyedAt: cEnd + 1000,
		})
		c2 := Compute(inLeftBefore).Cycles[0]
		if !c2.Complete {
			t.Errorf("周期开始前已退出的成员后续销毁不应影响本周期，got reasons=%v", c2.IncompleteReasons)
		}
	})

	_ = cStart
}

// -----------------------------------------------------------------------------
// K 校准：样本不足(<5)、20 样本滑动窗口 P75、噪声抑制(<10%)、额度组成员变动不清空样本、plan_tier 变化重新积累
// -----------------------------------------------------------------------------
func TestKCalibrationWindowNoiseAndPlanTierReset(t *testing.T) {
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)

	// 1. 样本不足（4 个已结束周期）-> KStatus=insufficient_samples, G=0, 份额只按已上报合计 100%
	t.Run("insufficient_samples", func(t *testing.T) {
		var obs []SharedObservation
		var evs []SharedEvent
		for i := 0; i < 4; i++ {
			s := base.Add(time.Duration(i*10) * time.Hour)
			r := s.Add(5 * time.Hour)
			obs = append(obs, SharedObservation{
				Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.50, ResetAt: ms(r), ObservedAt: ms(s.Add(4 * time.Hour))},
				UserID:      "u1", HostID: "h1",
			})
			evs = append(evs, usdEvent("e"+string(rune('a'+i)), ms(s.Add(2*time.Hour)), "u1", "h1", "acc1", "test-gemini", 25.0))
		}
		curStart := base.Add(50 * time.Hour)
		curReset := curStart.Add(5 * time.Hour)
		now := ms(curStart.Add(2 * time.Hour))
		obs = append(obs, SharedObservation{
			Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.80, ResetAt: ms(curReset), ObservedAt: ms(curStart.Add(1 * time.Hour))},
			UserID:      "u1", HostID: "h1",
		})
		evs = append(evs,
			usdEvent("c1", ms(curStart.Add(20*time.Minute)), "u1", "h1", "acc1", "test-gemini", 6.0),
			usdEvent("c2", ms(curStart.Add(30*time.Minute)), "u2", "h2", "acc1", "test-gemini", 4.0),
		)
		res := Compute(Input{
			Now: now, Pricing: syntheticPricing(), PoolRules: syntheticRules(),
			Members:      []Member{{UserID: "u1", Nickname: "甲"}, {UserID: "u2", Nickname: "乙"}},
			Hosts:        []Host{{HostID: "h1", UserID: "u1", LastHeartbeat: now}, {HostID: "h2", UserID: "u2", LastHeartbeat: now}},
			Observations: obs, Events: evs,
		})
		c := findCycleByReset(res.Cycles, ms(curReset))
		if c.KStatus != KStatusInsufficientSamples || c.GapUSD != 0 || c.GapShare != 0 {
			t.Fatalf("样本不足 5 个不应计算 G，got %+v", c)
		}
		if !almostEqual(c.Members[0].Share, 0.60, 1e-6) || !almostEqual(c.Members[1].Share, 0.40, 1e-6) || !almostEqual(sumMemberShares(*c), 1.0, 1e-9) {
			t.Errorf("样本不足时份额应按已上报计算且合计 100%%，got %+v", c.Members)
		}
	})

	// 2. 超过 20 样本只取最近 20 个的 P75 + 噪声抑制(<10% 应有用量显示 0)
	t.Run("last_20_p75_and_noise_suppression", func(t *testing.T) {
		var obs []SharedObservation
		var evs []SharedEvent
		// 前 5 个旧样本是极大的 100 $/%, 随后 20 个样本是 1..20 $/% -> 应只取最近 20 个，P75 = 15.25
		for i := 0; i < 25; i++ {
			s := base.Add(time.Duration(i*10) * time.Hour)
			r := s.Add(5 * time.Hour)
			kSample := 100.0
			if i >= 5 {
				kSample = float64(i - 4) // 1.0 .. 20.0
			}
			obs = append(obs, SharedObservation{
				Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.20, ResetAt: ms(r), ObservedAt: ms(s.Add(4 * time.Hour))},
				UserID:      "u1", HostID: "h1",
			})
			evs = append(evs, usdEvent("k"+string(rune('a'+i)), ms(s.Add(2*time.Hour)), "u1", "h1", "acc1", "test-gemini", 20.0*kSample))
		}
		// 再加一个 used=5% (<10%) 的周期，不应进入样本
		smallS := base.Add(255 * time.Hour)
		smallR := smallS.Add(5 * time.Hour)
		obs = append(obs, SharedObservation{
			Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.05, ResetAt: ms(smallR), ObservedAt: ms(smallS.Add(4 * time.Hour))},
			UserID:      "u1", HostID: "h1",
		})
		evs = append(evs, usdEvent("small", ms(smallS.Add(2*time.Hour)), "u1", "h1", "acc1", "test-gemini", 9999.0))

		// 当前周期：used = 10%, expected = 10 * 15.25 = 152.5, 已上报 145 -> rawGap = 7.5 < 15.25 (10%) -> 噪声归零！
		curS := base.Add(270 * time.Hour)
		curR := curS.Add(5 * time.Hour)
		now := ms(curS.Add(3 * time.Hour))
		obs = append(obs, SharedObservation{
			Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.10, ResetAt: ms(curR), ObservedAt: ms(curS.Add(2 * time.Hour))},
			UserID:      "u1", HostID: "h1",
		})
		evs = append(evs, usdEvent("cur", ms(curS.Add(1*time.Hour)), "u1", "h1", "acc1", "test-gemini", 145.0))

		res := Compute(Input{
			Now: now, Pricing: syntheticPricing(), PoolRules: syntheticRules(),
			Members:      []Member{{UserID: "u1", Nickname: "甲"}},
			Hosts:        []Host{{HostID: "h1", UserID: "u1", LastHeartbeat: now}},
			Observations: obs, Events: evs,
		})
		c := findCycleByReset(res.Cycles, ms(curR))
		if !almostEqual(c.K, 15.25, 1e-6) {
			t.Errorf("最近 20 个样本 [1..20] 的 P75 应为 15.25，got %.6f", c.K)
		}
		if !c.GapNoiseSuppressed || c.GapUSD != 0 || c.GapShare != 0 {
			t.Errorf("G < 10%% 应有用量时应抑制为 0，got gap=%.4f suppressed=%v", c.GapUSD, c.GapNoiseSuppressed)
		}
		if !almostEqual(sumMemberShares(*c), 1.0, 1e-9) {
			t.Errorf("份额合计应为 100%%，got %.6f", sumMemberShares(*c))
		}
	})

	// 3. 额度组成员账号变化不清空样本；plan_tier 变化重新积累
	t.Run("group_member_change_keeps_samples_plan_tier_resets", func(t *testing.T) {
		var obs []SharedObservation
		var evs []SharedEvent
		// 5 个 pro 周期（accA 单独在组 g1）
		for i := 0; i < 5; i++ {
			s := base.Add(time.Duration(i*10) * time.Hour)
			r := s.Add(5 * time.Hour)
			obs = append(obs, SharedObservation{
				Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.50, ResetAt: ms(r), ObservedAt: ms(s.Add(4 * time.Hour)), PlanTier: "pro"},
				UserID:      "u1", HostID: "h1",
			})
			evs = append(evs, usdEvent("p"+string(rune('a'+i)), ms(s.Add(2*time.Hour)), "u1", "h1", "accA", "test-gemini", 50.0))
		}
		// 第 6 个周期仍在 pro 档，此时 accB 加入 g1（在周期 6 起点之前加入），样本不清空 -> K=1.0 仍有效
		c6S := base.Add(60 * time.Hour)
		c6R := c6S.Add(5 * time.Hour)
		obs = append(obs, SharedObservation{
			Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.50, ResetAt: ms(c6R), ObservedAt: ms(c6S.Add(4 * time.Hour)), PlanTier: "pro"},
			UserID:      "u2", HostID: "h2",
		})
		evs = append(evs, usdEvent("p6", ms(c6S.Add(2*time.Hour)), "u2", "h2", "accB", "test-gemini", 50.0))

		// 第 7 个周期升级为 ultra 档 -> 样本重新积累，只有 0/1 个样本，应为 insufficient_samples
		c7S := base.Add(70 * time.Hour)
		c7R := c7S.Add(5 * time.Hour)
		now := ms(c7S.Add(3 * time.Hour))
		obs = append(obs, SharedObservation{
			Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.50, ResetAt: ms(c7R), ObservedAt: ms(c7S.Add(2 * time.Hour)), PlanTier: "ultra"},
			UserID:      "u1", HostID: "h1",
		})
		evs = append(evs, usdEvent("u7", ms(c7S.Add(1*time.Hour)), "u1", "h1", "accA", "test-gemini", 80.0))

		res := Compute(Input{
			Now: now, Pricing: syntheticPricing(), PoolRules: syntheticRules(),
			Members:     []Member{{UserID: "u1", Nickname: "甲"}, {UserID: "u2", Nickname: "乙"}},
			Hosts:       []Host{{HostID: "h1", UserID: "u1", LastHeartbeat: now}, {HostID: "h2", UserID: "u2", LastHeartbeat: now}},
			QuotaGroups: []QuotaGroup{{ID: "g1", Name: "组1"}},
			GroupAssignments: []GroupAssignment{
				{GroupID: "g1", AccountKey: "accA", ValidFrom: 0},
				{GroupID: "g1", AccountKey: "accB", ValidFrom: ms(base.Add(55 * time.Hour))},
			},
			Observations: obs, Events: evs,
		})

		c6 := findCycleByReset(res.Cycles, ms(c6R))
		c7 := findCycleByReset(res.Cycles, ms(c7R))
		if c6.KStatus != KStatusCalibrated || !almostEqual(c6.K, 1.0, 1e-6) {
			t.Errorf("组内新增账号不应清空 K 样本，got %+v", c6)
		}
		if c7.KStatus != KStatusInsufficientSamples {
			t.Errorf("plan_tier 变为 ultra 后应重新积累样本，got %+v", c7)
		}
	})
}

// -----------------------------------------------------------------------------
// 额度组带有效期拆分重算
// -----------------------------------------------------------------------------
func TestQuotaGroupValiditySplitRecompute(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	splitAt := ms(base.Add(10 * time.Hour))
	now := ms(base.Add(14 * time.Hour))

	c1Reset := ms(base.Add(5 * time.Hour))
	c2Reset := ms(base.Add(15 * time.Hour))

	in := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		Members:   []Member{{UserID: "u1", Nickname: "甲"}, {UserID: "u2", Nickname: "乙"}},
		Hosts:     []Host{{HostID: "h1", UserID: "u1", LastHeartbeat: now}, {HostID: "h2", UserID: "u2", LastHeartbeat: now}},
		QuotaGroups: []QuotaGroup{
			{ID: "g-fam", Name: "家庭组"},
		},
		GroupAssignments: []GroupAssignment{
			{GroupID: "g-fam", AccountKey: "accA", ValidFrom: 0},
			// accB 在 splitAt 之前属于 g-fam，之后拆出（回归独立组 accB）
			{GroupID: "g-fam", AccountKey: "accB", ValidFrom: 0, ValidTo: splitAt},
		},
		Observations: []SharedObservation{
			// 拆分前：accA 与 accB 同属 g-fam
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.40, ResetAt: c1Reset, ObservedAt: ms(base.Add(2 * time.Hour))}, UserID: "u1", HostID: "h1"},
			// 拆分后：accA 在 g-fam，accB 自成独立组 accB
			{Observation: model.Observation{AccountRef: "accA", QuotaPool: "gemini-5h", UsedFraction: 0.30, ResetAt: c2Reset, ObservedAt: ms(base.Add(12 * time.Hour))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "accB", QuotaPool: "gemini-5h", UsedFraction: 0.25, ResetAt: c2Reset, ObservedAt: ms(base.Add(12 * time.Hour))}, UserID: "u2", HostID: "h2"},
		},
		Events: []SharedEvent{
			// 拆分前 accB 的用量计入 g-fam 周期 1
			usdEvent("e1", ms(base.Add(2*time.Hour)), "u2", "h2", "accB", "test-gemini", 12.0),
			// 拆分后 accB 的用量计入 accB 独立周期
			usdEvent("e2", ms(base.Add(12*time.Hour)), "u2", "h2", "accB", "test-gemini", 9.0),
			usdEvent("e3", ms(base.Add(12*time.Hour)), "u1", "h1", "accA", "test-gemini", 6.0),
		},
	}

	res := Compute(in)
	if len(res.Cycles) != 3 {
		t.Fatalf("应有 3 个周期（拆分前 g-fam、拆分后 g-fam、拆分后 accB），got %d", len(res.Cycles))
	}
	var gotBefore, gotAfterFam, gotAfterB *Cycle
	for i := range res.Cycles {
		c := &res.Cycles[i]
		switch {
		case c.QuotaGroupID == "g-fam" && c.ResetAt == c1Reset:
			gotBefore = c
		case c.QuotaGroupID == "g-fam" && c.ResetAt == c2Reset:
			gotAfterFam = c
		case c.QuotaGroupID == "accB" && c.ResetAt == c2Reset:
			gotAfterB = c
		}
	}
	if gotBefore == nil || !almostEqual(gotBefore.ReportedUSD, 12.0, 1e-6) {
		t.Errorf("拆分前 g-fam 应包含 accB 的 $12，got %+v", gotBefore)
	}
	if gotAfterFam == nil || !almostEqual(gotAfterFam.ReportedUSD, 6.0, 1e-6) {
		t.Errorf("拆分后 g-fam 应只含 accA 的 $6，got %+v", gotAfterFam)
	}
	if gotAfterB == nil || !almostEqual(gotAfterB.ReportedUSD, 9.0, 1e-6) {
		t.Errorf("拆分后 accB 独立组应含 $9，got %+v", gotAfterB)
	}
}

// -----------------------------------------------------------------------------
// 可疑区间：>=2pp 上升且 [-15m, +2m] 无事件 -> 标出及离线主机；补报后撤销
// -----------------------------------------------------------------------------
func TestSuspiciousIntervalsAndBackfillClear(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	resetAt := ms(base.Add(5 * time.Hour))
	now := ms(base.Add(3 * time.Hour))

	in := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		Members:   []Member{{UserID: "u1", Nickname: "甲"}, {UserID: "u2", Nickname: "乙"}},
		Hosts: []Host{
			{HostID: "h1", UserID: "u1", Hostname: "online-pc", FirstSeen: ms(base), LastHeartbeat: now},
			{HostID: "h2", UserID: "u2", Hostname: "offline-pc", FirstSeen: ms(base), LastHeartbeat: ms(base.Add(30 * time.Minute))},
		},
		Shares: []Share{
			{UserID: "u1", AccountKey: "acc1", ValidFrom: ms(base)},
			{UserID: "u2", AccountKey: "acc1", ValidFrom: ms(base)},
		},
		Observations: []SharedObservation{
			// 10:10 -> 10:20 (+10pp)，在 10:00（向前放宽 15m 内！）有事件 -> 不算可疑
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.10, ResetAt: resetAt, ObservedAt: ms(base.Add(10 * time.Minute))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.20, ResetAt: resetAt, ObservedAt: ms(base.Add(20 * time.Minute))}, UserID: "u1", HostID: "h1"},
			// 11:00 -> 11:30 (+5pp)，期间插入一个延迟低观测 0.15（被最大值序列忽略），且 [10:45, 11:32] 无任何事件 -> 可疑区间！
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.20, ResetAt: resetAt, ObservedAt: ms(base.Add(60 * time.Minute))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.15, ResetAt: resetAt, ObservedAt: ms(base.Add(75 * time.Minute))}, UserID: "u2", HostID: "h2"},
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.25, ResetAt: resetAt, ObservedAt: ms(base.Add(90 * time.Minute))}, UserID: "u1", HostID: "h1"},
		},
		Events: []SharedEvent{
			// 10:00 事件落在 [10:10-15m, 10:20+2m] 内
			usdEvent("e1", ms(base), "u1", "h1", "acc1", "test-gemini", 5.0),
		},
	}

	res := Compute(in)
	c := res.Cycles[0]
	if len(c.SuspiciousIntervals) != 1 {
		t.Fatalf("应检出 1 个可疑区间，got %+v", c.SuspiciousIntervals)
	}
	si := c.SuspiciousIntervals[0]
	if si.From != ms(base.Add(60*time.Minute)) || si.To != ms(base.Add(90*time.Minute)) {
		t.Errorf("可疑区间起止不符：got [%d, %d]", si.From, si.To)
	}
	if !almostEqual(si.DeltaUsed, 0.05, 1e-9) {
		t.Errorf("DeltaUsed = %.4f, want 0.05", si.DeltaUsed)
	}
	if len(si.OfflineHosts) != 1 || si.OfflineHosts[0].HostID != "h2" {
		t.Errorf("应列出当时离线的主机 h2，got %+v", si.OfflineHosts)
	}

	// 补报到达后重算，可疑区间撤销
	in.Events = append(in.Events, usdEvent("e-backfill", ms(base.Add(80*time.Minute)), "u2", "h2", "acc1", "test-gemini", 3.0))
	resAfter := Compute(in)
	if len(resAfter.Cycles[0].SuspiciousIntervals) != 0 {
		t.Errorf("补报后可疑区间应撤销，got %+v", resAfter.Cycles[0].SuspiciousIntervals)
	}
}

// -----------------------------------------------------------------------------
// 额度耗尽后用量 (>=99.5%)、未知窗口、未匹配模型、Codex window_minutes、自然窗口、个人空间模式
// -----------------------------------------------------------------------------
func TestPostExhaustionUnknownWindowUnmatchedAndNaturalWindows(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	resetAt := ms(base.Add(5 * time.Hour))
	exhaustAt := ms(base.Add(2 * time.Hour))
	now := ms(base.Add(3 * time.Hour))

	in := Input{
		Now:       now,
		Pricing:   syntheticPricing(),
		PoolRules: syntheticRules(),
		Members:   []Member{{UserID: "u1", Nickname: "甲"}, {UserID: "u2", Nickname: "乙"}},
		Hosts:     []Host{{HostID: "h1", UserID: "u1", LastHeartbeat: now}, {HostID: "h2", UserID: "u2", LastHeartbeat: now}},
		Observations: []SharedObservation{
			// 正常 5h 池，在 exhaustAt 达到 99.5%
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.60, ResetAt: resetAt, ObservedAt: ms(base.Add(1 * time.Hour))}, UserID: "u1", HostID: "h1"},
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "gemini-5h", UsedFraction: 0.995, ResetAt: resetAt, ObservedAt: exhaustAt}, UserID: "u1", HostID: "h1"},
			// 未知窗口池（既无 window_minutes，池名也无 5h/weekly）
			{Observation: model.Observation{AccountRef: "acc1", QuotaPool: "mystery-pool", UsedFraction: 0.30, ResetAt: resetAt, ObservedAt: ms(base.Add(1 * time.Hour))}, UserID: "u1", HostID: "h1"},
			// Codex 带 window_minutes=300（不透明池名也能识别 5h）
			{Observation: model.Observation{AccountRef: "acc-codex", QuotaPool: "primary", UsedFraction: 0.40, ResetAt: resetAt, WindowMin: 300, ObservedAt: ms(base.Add(1 * time.Hour))}, UserID: "u1", HostID: "h1"},
		},
		Events: []SharedEvent{
			// 耗尽前事件 -> 计入份额
			usdEvent("pre", ms(base.Add(30*time.Minute)), "u1", "h1", "acc1", "test-gemini", 20.0),
			// 耗尽后事件 -> 单列为 PostExhaustion，不计入份额
			usdEvent("post", ms(base.Add(2*time.Hour+10*time.Minute)), "u2", "h2", "acc1", "test-gemini", 15.0),
			// 未匹配任何池的模型 -> 在周期页与结果列出，不静默丢弃
			usdEvent("unmatched", ms(base.Add(40*time.Minute)), "u1", "h1", "acc1", "alien-model-v1", 5.0),
			// Codex 事件
			usdEvent("codex-ev", ms(base.Add(45*time.Minute)), "u1", "h1", "acc-codex", "test-gpt", 8.0),
			// 无观测账号（如 API 账号）-> 提供自然窗口
			usdEvent("api-ev", ms(base.Add(2*time.Hour)), "u2", "h2", "api|https://api.example.com|sk-a-12345678", "test-claude", 7.0),
		},
	}

	res := Compute(in)

	// 1. 额度耗尽后用量分离
	var gemCycle, unkCycle, codexCycle *Cycle
	for i := range res.Cycles {
		switch res.Cycles[i].QuotaPool {
		case "gemini-5h":
			gemCycle = &res.Cycles[i]
		case "mystery-pool":
			unkCycle = &res.Cycles[i]
		case "primary":
			codexCycle = &res.Cycles[i]
		}
	}
	if gemCycle == nil {
		t.Fatal("未找到 gemini-5h 周期")
	}
	if !almostEqual(gemCycle.ReportedUSD, 20.0, 1e-6) {
		t.Errorf("耗尽前 ReportedUSD 应为 $20，got %.4f", gemCycle.ReportedUSD)
	}
	if gemCycle.PostExhaustion == nil || !almostEqual(gemCycle.PostExhaustion.USD, 15.0, 1e-6) || gemCycle.PostExhaustion.EventCount != 1 {
		t.Errorf("耗尽后用量应单列 $15，got %+v", gemCycle.PostExhaustion)
	}
	if len(gemCycle.Members) != 1 || gemCycle.Members[0].UserID != "u1" {
		t.Errorf("耗尽后事件不应计入成员份额，got %+v", gemCycle.Members)
	}

	// 2. 未知窗口
	if unkCycle == nil || !unkCycle.UnknownWindow || unkCycle.UnknownWindowLabel != UnknownWindowLabel || unkCycle.KStatus != KStatusUnavailable {
		t.Errorf("未知窗口处理有误，got %+v", unkCycle)
	}

	// 3. Codex window_minutes 优先
	if codexCycle == nil || codexCycle.UnknownWindow || codexCycle.WindowMinutes != 300 || !almostEqual(codexCycle.ReportedUSD, 8.0, 1e-6) {
		t.Errorf("Codex window_minutes 解析或事件归属有误，got %+v", codexCycle)
	}

	// 4. 未匹配模型不静默丢弃
	if len(res.UnmatchedModels) != 1 || res.UnmatchedModels[0].Model != "alien-model-v1" {
		t.Errorf("全局未匹配模型列表应包含 alien-model-v1，got %+v", res.UnmatchedModels)
	}
	if len(gemCycle.UnmatchedModels) != 1 || gemCycle.UnmatchedModels[0].Model != "alien-model-v1" {
		t.Errorf("周期未匹配模型列表应包含 alien-model-v1，got %+v", gemCycle.UnmatchedModels)
	}

	// 5. 无观测的 API 账号自动提供 3 个非官方自然窗口
	if len(res.NaturalWindows) != 3 {
		t.Fatalf("无观测账号应提供 3 个自然窗口，got %d", len(res.NaturalWindows))
	}
	for _, nw := range res.NaturalWindows {
		if !nw.Unofficial || nw.UnofficialLabel != UnofficialLabel {
			t.Errorf("自然窗口必须标注非官方周期，got %+v", nw)
		}
		if !almostEqual(nw.ReportedUSD, 7.0, 1e-6) {
			t.Errorf("自然窗口 %s 应含 $7，got %.4f", nw.Kind, nw.ReportedUSD)
		}
	}

	// 6. 个人空间模式不算份额与缺口
	personalIn := in
	personalIn.Mode = ModePersonal
	pRes := Compute(personalIn)
	for _, c := range pRes.Cycles {
		if c.KStatus != KStatusUnavailable || c.GapUSD != 0 || c.GapShare != 0 || len(c.SuspiciousIntervals) != 0 {
			t.Errorf("个人空间模式不应计算 K/G/可疑区间，got %+v", c)
		}
		for _, m := range c.Members {
			if m.Share != 0 {
				t.Errorf("个人空间模式不应计算成员份额，got %+v", m)
			}
		}
	}

	// 7. JSON 序列化与幂等性校验 + 独立自然窗口入口
	b1, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("Result JSON 序列化失败: %v", err)
	}
	b2, err := json.Marshal(Compute(in))
	if err != nil {
		t.Fatalf("二次 Compute JSON 序列化失败: %v", err)
	}
	if string(b1) != string(b2) {
		t.Error("纯函数重复调用结果不一致")
	}

	poolNW := ComputeNaturalWindows(in, "")
	if len(poolNW) != 3 || poolNW[0].Kind != "today" || poolNW[1].Kind != "last_5h" || poolNW[2].Kind != "last_7d" {
		t.Errorf("ComputeNaturalWindows 返回异常，got %+v", poolNW)
	}
}

// -----------------------------------------------------------------------------
// 默认池映射规则与多池（5h + weekly 同时命中）测试
// -----------------------------------------------------------------------------
func TestDefaultPoolRulesAndMultiPoolMapping(t *testing.T) {
	rules := DefaultPoolRules()
	cases := []struct {
		client model.Client
		model  string
		pool   string
		want   bool
	}{
		{model.ClientAntigravityCLI, "Gemini 4 Neon (High)", "gemini-5h", true},
		{model.ClientAntigravityCLI, "Gemini 4 Neon (High)", "gemini-weekly", true},
		{model.ClientAntigravityCLI, "Gemini 4 Neon (High)", "3p-5h", false},
		{model.ClientAntigravityCLI, "Gemini 4 Neon (High)", "3p-weekly", false},
		{model.ClientAntigravityCLI, "Gemini 4 Neon (High)", "claude-5h", false},
		{model.ClientAntigravityCLI, "Claude Opus 5.5 (Thinking)", "3p-5h", true},
		{model.ClientAntigravityCLI, "Claude Opus 5.5 (Thinking)", "3p-weekly", true},
		{model.ClientAntigravityApp, "claude-sonnet-5-5", "3p-5h", true},
		{model.ClientAntigravityCLI, "gpt-6.2-sol", "3p-5h", true},
		{model.ClientAntigravityCLI, "gpt-6.2-sol", "3p-weekly", true},
		{model.ClientAntigravityCLI, "", "3p-5h", false},
		{model.ClientAntigravityCLI, "Claude Opus 5.5 (Thinking)", "claude-5h", true},
		{model.ClientAntigravityCLI, "Claude Opus 5.5 (Thinking)", "claude-gpt-weekly", true},
		{model.ClientAntigravityCLI, "Claude Opus 5.5 (Thinking)", "gemini-5h", false},
		{model.ClientClaudeCode, "claude-opus-4-6", "five_hour", true},
		{model.ClientClaudeCode, "claude-opus-4-6", "seven_day", true},
		{model.ClientClaudeCode, "claude-opus-5-5", "3p-5h", false},
		{model.ClientClaudeCode, "claude-opus-5-5", "3p-weekly", false},
		{model.ClientClaudeCode, "claude-fable-5-2", "five_hour", true},
		{model.ClientClaudeCode, "claude-fable-5-2", "3p-5h", false},
		{model.ClientClaudeCode, "claude-sonnet-5-5", "opus-seven_day", false},
		{model.ClientClaudeCode, "claude-opus-5-5", "opus-seven_day", true},
		{model.ClientCodex, "gpt-5.3-codex", "codex:primary", true},
		{model.ClientCodex, "gpt-6.2-sol", "codex-5h", true},
		{model.ClientCodex, "gpt-6.2-sol", "codex-weekly", true},
		{model.ClientCodex, "gpt-6.2-sol", "3p-5h", false},
		{model.ClientCodex, "gpt-6.2-sol", "3p-weekly", false},
		{model.ClientCodex, "gpt-6.2-sol", "gemini-5h", false},
		{model.ClientCodex, "o4-mini-2025-04-16", "secondary", true},
		{model.ClientCodex, "o4-mini-2025-04-16", "3p-5h", false},
		{model.ClientAntigravityCLI, "unknown-vendor-model", "gemini-5h", false},
		{model.ClientAntigravityCLI, "unknown-vendor-model", "3p-5h", true},
	}
	for _, tc := range cases {
		if got := MatchModelToPool(rules, "", tc.client, tc.model, tc.pool); got != tc.want {
			t.Errorf("MatchModelToPool(%q, %q, %q) = %v, want %v", tc.client, tc.model, tc.pool, got, tc.want)
		}
	}
}

func TestHostOnlineStatus(t *testing.T) {
	now := int64(1_000_000_000)
	if HostOnlineStatus(0, now) != HostOffline {
		t.Error("LastHeartbeat=0 应为 offline")
	}
	if HostOnlineStatus(now-2*60*1000, now) != HostOnline {
		t.Error("2 分钟前应为 online")
	}
	if HostOnlineStatus(now-5*60*1000, now) != HostDelayed {
		t.Error("5 分钟前应为 delayed")
	}
	if HostOnlineStatus(now-11*60*1000, now) != HostOffline {
		t.Error("11 分钟前应为 offline")
	}
}

func TestRetiredHostDoesNotMarkCycleIncomplete(t *testing.T) {
	acc := model.LoginAccount(model.ProviderAnthropic, "alice@example.invalid", "org-1").Key
	cycleStart := int64(1_764_000_000_000)
	cycleEnd := cycleStart + 5*3600*1000
	now := cycleEnd + 60*1000

	baseIn := func(retiredHB int64) Input {
		return Input{
			Now:  now,
			Mode: ModePool,
			Members: []Member{
				{UserID: "u1", Nickname: "Alice", JoinedAt: cycleStart - 30*24*3600*1000},
			},
			Hosts: []Host{
				{HostID: "h-active", UserID: "u1", Hostname: "active-pc", FirstSeen: cycleStart - 20*24*3600*1000, LastHeartbeat: now, LastEventAt: cycleStart + 1000},
				{HostID: "h-old", UserID: "u1", Hostname: "retired-pc", FirstSeen: cycleStart - 30*24*3600*1000, LastHeartbeat: retiredHB, Pending: 5, Backfilling: true},
			},
			Shares: []Share{
				{UserID: "u1", AccountKey: acc, ValidFrom: cycleStart - 20*24*3600*1000},
			},
			Observations: []SharedObservation{{
				Observation: model.Observation{
					AccountRef: acc, QuotaPool: "five_hour", UsedFraction: 0.30,
					ResetAt: cycleEnd, WindowMin: 300, ObservedAt: cycleStart + 3600*1000, Client: model.ClientClaudeCode,
				},
				UserID: "u1", HostID: "h-active",
			}},
			Events: []SharedEvent{{
				Event: model.Event{
					EventID: "e1", TS: cycleStart + 1000, Client: model.ClientClaudeCode,
					ParserVersion: 1, AccountRef: acc, Confidence: model.ConfidenceExact,
					Model: "claude-sonnet-4-5", Tokens: model.Tokens{Input: 100_000, Output: 50_000},
				},
				UserID: "u1", HostID: "h-active",
			}},
		}
	}

	// 最后心跳早于周期起点 8 天：属于长期退役主机，不标为 host_offline_unbackfilled。
	resRetired := Compute(baseIn(cycleStart - 8*24*3600*1000))
	if len(resRetired.Cycles) != 1 || !resRetired.Cycles[0].Complete {
		t.Fatalf("长期退役主机不应使周期不完整，got %+v", resRetired.Cycles)
	}

	// 最后心跳早于周期起点 6 天：仍在 7 天内，仍标为 host_offline_unbackfilled。
	resRecentOffline := Compute(baseIn(cycleStart - 6*24*3600*1000))
	if len(resRecentOffline.Cycles) != 1 || resRecentOffline.Cycles[0].Complete {
		t.Fatalf("7 天内离线主机应标为不完整，got %+v", resRecentOffline.Cycles)
	}
	foundOffline := false
	for _, r := range resRecentOffline.Cycles[0].IncompleteReasons {
		if r == IncompleteHostOffline {
			foundOffline = true
		}
	}
	if !foundOffline {
		t.Fatalf("期望包含 host_offline_unbackfilled，got %+v", resRecentOffline.Cycles[0].IncompleteReasons)
	}
}
