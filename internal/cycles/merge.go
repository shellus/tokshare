package cycles

import (
	"fmt"
	"math"
	"sort"
	"time"
)

type poolKey struct {
	groupID   string
	quotaPool string
}

type normObs struct {
	SharedObservation
	obsTS   int64 // 主机时钟校正后的观测时间
	groupID string
}

type pendingDrop struct {
	obsList        []normObs
	peakBeforeDrop float64
}

type workCycle struct {
	seq            int
	groupID        string
	quotaPool      string
	resetAt        int64
	windowMin      int
	windowDur      time.Duration
	unknownWindow  bool
	startsAt       int64
	earlyReset     bool
	earlyResetAt   int64
	endsAt         int64
	usedFraction   float64
	lastObservedAt int64
	exhaustedAt    int64
	planTier       string
	planTierAt     int64
	obs            []normObs
	accPeak        map[string]float64
	accHighTS      map[string]int64
	pendingDrops   map[string]*pendingDrop
	drops          []int64
	exhausted      []ExhaustionInterval
	delayed        map[string]float64
	previousPeak   float64
	conflict       bool
	conflictObs    []ConflictObservation
}

func (c *workCycle) toleranceMs() int64 {
	return resetToleranceMs(c.windowDur)
}

func (c *workCycle) applyWindow(windowMin int) {
	if windowMin > 0 && c.windowMin == 0 {
		c.windowMin = windowMin
	}
	dur, ok := ParseWindowDuration(c.windowMin, c.quotaPool)
	if ok {
		c.windowDur = dur
		c.unknownWindow = false
		if c.windowMin == 0 {
			c.windowMin = int(dur / time.Minute)
		}
	} else {
		c.windowDur = 0
		c.unknownWindow = true
	}
	c.recomputeBounds()
}

func (c *workCycle) recomputeBounds() {
	if c.earlyReset {
		c.endsAt = c.earlyResetAt
	} else {
		c.endsAt = c.resetAt
	}
	if c.unknownWindow {
		c.startsAt = 0
		return
	}
	c.startsAt = c.resetAt - c.windowDur.Milliseconds()
}

func (c *workCycle) addObs(o normObs) {
	c.obs = append(c.obs, o)
	if o.UsedFraction > c.usedFraction {
		c.usedFraction = o.UsedFraction
	}
	if o.UsedFraction > c.accPeak[o.AccountRef] {
		c.accPeak[o.AccountRef] = o.UsedFraction
	}
	if o.UsedFraction >= c.accPeak[o.AccountRef]-DropThreshold-1e-9 && o.obsTS > c.accHighTS[o.AccountRef] {
		c.accHighTS[o.AccountRef] = o.obsTS
	}
	if o.UsedFraction >= ExhaustedThreshold-1e-9 {
		if c.exhaustedAt == 0 || o.obsTS < c.exhaustedAt {
			c.exhaustedAt = o.obsTS
		}
	}
	if o.PlanTier != "" && (c.planTier == "" || o.obsTS >= c.planTierAt) {
		c.planTier = o.PlanTier
		c.planTierAt = o.obsTS
	}
	if o.obsTS >= c.lastObservedAt {
		c.lastObservedAt = o.obsTS
		c.resetAt = o.ResetAt
	}
	c.applyWindow(o.WindowMin)
}

func newWorkCycle(seq int, o normObs) *workCycle {
	c := &workCycle{
		seq:          seq,
		groupID:      o.groupID,
		quotaPool:    o.QuotaPool,
		resetAt:      o.ResetAt,
		accPeak:      make(map[string]float64),
		accHighTS:    make(map[string]int64),
		pendingDrops: make(map[string]*pendingDrop),
	}
	c.addObs(o)
	return c
}

// mergeObservations 按 cycles.md 规则 1-6 将合法观测归并为周期列表：
// 拼车池模式按 (拼车池, 额度池) 归并，个人模式按 (账号, 额度池) 归并。
func mergeObservations(raw []SharedObservation, mode Mode, poolKeyID string) map[poolKey][]*workCycle {
	buckets := make(map[poolKey][]normObs)
	for _, o := range raw {
		if o.Disabled || o.AccountRef == "" || o.QuotaPool == "" {
			continue
		}
		if math.IsNaN(o.UsedFraction) || math.IsInf(o.UsedFraction, 0) || o.UsedFraction < 0 || o.UsedFraction > 1 {
			continue
		}
		obsTS := CorrectedTime(o.ObservedAt, o.ClockOffset)
		// 规则 1：丢弃 reset_at 不晚于观测时间的观测。
		if o.ResetAt <= obsTS {
			continue
		}
		groupID := o.AccountRef
		if mode != ModePersonal {
			groupID = poolKeyID
		}
		key := poolKey{groupID: groupID, quotaPool: o.QuotaPool}
		buckets[key] = append(buckets[key], normObs{
			SharedObservation: o,
			obsTS:             obsTS,
			groupID:           groupID,
		})
	}

	result := make(map[poolKey][]*workCycle, len(buckets))
	for key, list := range buckets {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].obsTS != list[j].obsTS {
				return list[i].obsTS < list[j].obsTS
			}
			if list[i].ResetAt != list[j].ResetAt {
				return list[i].ResetAt < list[j].ResetAt
			}
			if list[i].AccountRef != list[j].AccountRef {
				return list[i].AccountRef < list[j].AccountRef
			}
			if list[i].HostID != list[j].HostID {
				return list[i].HostID < list[j].HostID
			}
			// 同一时间戳优先处理较高 used，避免多终端同秒交替上报时低位排在高位前面。
			return list[i].UsedFraction > list[j].UsedFraction
		})

		cycles := mergeBucketObservations(list)
		detectConflicts(cycles)

		// 按起点升序（未知窗口按 resetAt 升序）排列，便于后续提前重置关闭、重叠分配与 K 校准。
		sort.SliceStable(cycles, func(i, j int) bool {
			ai, aj := cycles[i].startsAt, cycles[j].startsAt
			if cycles[i].unknownWindow {
				ai = cycles[i].resetAt
			}
			if cycles[j].unknownWindow {
				aj = cycles[j].resetAt
			}
			if ai != aj {
				return ai < aj
			}
			if cycles[i].endsAt != cycles[j].endsAt {
				return cycles[i].endsAt < cycles[j].endsAt
			}
			return cycles[i].seq < cycles[j].seq
		})
		closeOverlappingEarlyResets(cycles)
		for _, c := range cycles {
			if c.exhaustedAt > 0 && c.exhaustedAt < c.endsAt {
				c.exhausted = append(c.exhausted, ExhaustionInterval{From: c.exhaustedAt, To: c.endsAt})
			}
		}
		result[key] = cycles
	}
	return result
}

func mergeBucketObservations(list []normObs) []*workCycle {
	var cycles []*workCycle
	nextSeq := 1

	for _, o := range list {
		obsDur, _ := ParseWindowDuration(o.WindowMin, o.QuotaPool)
		obsTol := resetToleranceMs(obsDur)

		// 规则 3：找 reset_at 在容差内的最近周期。
		var target *workCycle
		bestDiff := int64(math.MaxInt64)
		for _, c := range cycles {
			tol := c.toleranceMs()
			if obsTol > tol {
				tol = obsTol
			}
			diff := absInt64(o.ResetAt - c.resetAt)
			if diff <= tol && (target == nil || diff < bestDiff || (diff == bestDiff && c.lastObservedAt > target.lastObservedAt)) {
				target = c
				bestDiff = diff
			}
		}

		if target == nil {
			// 规则 2：used == 0 时不创建周期（部分工具在未使用时给出滑动 reset_at）。
			if o.UsedFraction <= 0 {
				continue
			}
			cycles = append(cycles, newWorkCycle(nextSeq, o))
			nextSeq++
			continue
		}

		// 回落前仍在上报旧高位的账号，等它跟上低位或超过原峰值再采纳。
		if peak, ok := target.delayed[o.AccountRef]; ok {
			if o.UsedFraction > target.usedFraction+1e-9 && o.UsedFraction >= peak-DropThreshold-1e-9 && o.UsedFraction <= target.previousPeak+1e-9 {
				continue
			}
			delete(target.delayed, o.AccountRef)
		}
		prevPeak, seenAcc := target.accPeak[o.AccountRef]
		if pd := target.pendingDrops[o.AccountRef]; pd != nil {
			if o.UsedFraction < pd.peakBeforeDrop-DropThreshold-1e-9 {
				if o.obsTS-pd.obsList[0].obsTS >= DropConfirmDurationMs {
					target.confirmDrop(pd, o)
					continue
				}
				// 仍在确认窗口内：暂存低位观测，等待持续确认或高位回弹取消。
				pd.obsList = append(pd.obsList, o)
				continue
			}
			// 确认窗口内回到高位（孤立下降或陈旧终端交替上报）：取消待确认。
			delete(target.pendingDrops, o.AccountRef)
			target.addObs(o)
			continue
		}

		if seenAcc && prevPeak-o.UsedFraction > DropThreshold+1e-9 {
			// 与高位观测同一时刻（或更早）到达的陈旧低位观测直接忽略，不开 pendingDrop。
			if o.obsTS <= target.accHighTS[o.AccountRef] {
				continue
			}
			// 首次观测到同账号下降超过 5 个百分点，暂存待持续低位确认。
			target.pendingDrops[o.AccountRef] = &pendingDrop{
				obsList:        []normObs{o},
				peakBeforeDrop: prevPeak,
			}
			continue
		}

		target.addObs(o)
	}

	return cycles
}

// confirmDrop 只重建回落后的额度读数，保留原周期及此前的耗尽区间。
func (c *workCycle) confirmDrop(pd *pendingDrop, confirm normObs) {
	at := pd.obsList[0].obsTS
	c.drops = append(c.drops, at)
	if c.exhaustedAt > 0 && c.exhaustedAt < at {
		c.exhausted = append(c.exhausted, ExhaustionInterval{From: c.exhaustedAt, To: at})
	}
	c.delayed, c.previousPeak = c.accPeak, c.usedFraction
	c.accPeak = make(map[string]float64)
	c.accHighTS = make(map[string]int64)
	c.exhaustedAt, c.usedFraction = 0, 0
	// 确认窗口中其他账号也可能已上报新读数。只重放低位，剔除延迟高位。
	i := sort.Search(len(c.obs), func(i int) bool { return c.obs[i].obsTS >= at })
	var recent []normObs
	collect := func(list []normObs) {
		for _, o := range list {
			if o.obsTS >= at && o.UsedFraction < pd.peakBeforeDrop-DropThreshold-1e-9 {
				recent = append(recent, o)
			}
		}
	}
	collect(c.obs[i:])
	c.obs = c.obs[:i]
	for _, pending := range c.pendingDrops {
		collect(pending.obsList)
	}
	clear(c.pendingDrops)
	recent = append(recent, confirm)
	sort.SliceStable(recent, func(i, j int) bool { return recent[i].obsTS < recent[j].obsTS })
	for _, o := range recent {
		delete(c.delayed, o.AccountRef)
		c.addObs(o)
	}
}

func (c *workCycle) isExhaustedAt(ts int64) bool {
	for _, span := range c.exhausted {
		if ts >= span.From && ts < span.To {
			return true
		}
	}
	return false
}

// closeOverlappingEarlyResets 按规则 5 在 reset_at 跳转产生新周期时关闭被截断的旧周期：
// 若同组同池的非冲突、已知窗口新周期起点落在旧周期 [startsAt, endsAt) 内，
// 则旧周期在该新起点关闭并标记 early_reset，避免页面同时出现多个进行中的周期。
func closeOverlappingEarlyResets(cycles []*workCycle) {
	for i := 0; i < len(cycles); i++ {
		prev := cycles[i]
		if prev.conflict || prev.unknownWindow {
			continue
		}
		for j := i + 1; j < len(cycles); j++ {
			next := cycles[j]
			if next.conflict || next.unknownWindow {
				continue
			}
			if next.startsAt <= prev.startsAt {
				continue
			}
			if next.startsAt < prev.endsAt {
				prev.earlyReset = true
				prev.earlyResetAt = next.startsAt
				prev.endsAt = next.startsAt
			}
			break
		}
	}
}

// detectConflicts 按规则 6 标记持续 30 分钟以上由不同主机或账号给出超出容差 reset_at 的周期。
func detectConflicts(cycles []*workCycle) {
	if len(cycles) < 2 {
		return
	}
	type spanInfo struct {
		valid bool
		minTS int64
		maxTS int64
	}
	spans := make([]spanInfo, len(cycles))
	for i, c := range cycles {
		var sp spanInfo
		for _, o := range c.obs {
			if o.UsedFraction <= 0 {
				continue
			}
			if !sp.valid {
				sp = spanInfo{valid: true, minTS: o.obsTS, maxTS: o.obsTS}
			} else {
				if o.obsTS < sp.minTS {
					sp.minTS = o.obsTS
				}
				if o.obsTS > sp.maxTS {
					sp.maxTS = o.obsTS
				}
			}
		}
		spans[i] = sp
	}

	hasDistinctSources := func(a, b *workCycle) bool {
		for _, o1 := range a.obs {
			if o1.UsedFraction <= 0 {
				continue
			}
			for _, o2 := range b.obs {
				if o2.UsedFraction <= 0 {
					continue
				}
				if o1.HostID != o2.HostID || o1.AccountRef != o2.AccountRef {
					return true
				}
			}
		}
		return false
	}

	conflictPeers := make(map[int]map[int]bool)
	for i := 0; i < len(cycles); i++ {
		if !spans[i].valid {
			continue
		}
		for j := i + 1; j < len(cycles); j++ {
			if !spans[j].valid {
				continue
			}
			tol := cycles[i].toleranceMs()
			if t2 := cycles[j].toleranceMs(); t2 > tol {
				tol = t2
			}
			if absInt64(cycles[i].resetAt-cycles[j].resetAt) <= tol {
				continue
			}
			overlapStart := max(spans[i].minTS, spans[j].minTS)
			overlapEnd := min(spans[i].maxTS, spans[j].maxTS)
			if overlapEnd-overlapStart < ConflictMinDurationMs {
				continue
			}
			if !hasDistinctSources(cycles[i], cycles[j]) {
				continue
			}
			cycles[i].conflict = true
			cycles[j].conflict = true
			if conflictPeers[i] == nil {
				conflictPeers[i] = make(map[int]bool)
			}
			if conflictPeers[j] == nil {
				conflictPeers[j] = make(map[int]bool)
			}
			conflictPeers[i][j] = true
			conflictPeers[j][i] = true
		}
	}

	// 为每个冲突周期收集本周期及冲突对端各 (账号, 主机) 的最新观测供页面展示。
	type srcKey struct {
		acc  string
		host string
	}
	for idx, peers := range conflictPeers {
		latest := make(map[srcKey]ConflictObservation)
		collect := func(c *workCycle) {
			for _, o := range c.obs {
				if o.UsedFraction <= 0 {
					continue
				}
				k := srcKey{acc: o.AccountRef, host: o.HostID}
				prev, ok := latest[k]
				if !ok || o.obsTS >= prev.ObservedAt {
					latest[k] = ConflictObservation{
						AccountKey:   o.AccountRef,
						HostID:       o.HostID,
						UserID:       o.UserID,
						ResetAt:      o.ResetAt,
						UsedFraction: o.UsedFraction,
						ObservedAt:   o.obsTS,
					}
				}
			}
		}
		collect(cycles[idx])
		for pIdx := range peers {
			collect(cycles[pIdx])
		}
		obsList := make([]ConflictObservation, 0, len(latest))
		for _, v := range latest {
			obsList = append(obsList, v)
		}
		sort.SliceStable(obsList, func(i, j int) bool {
			if obsList[i].ResetAt != obsList[j].ResetAt {
				return obsList[i].ResetAt < obsList[j].ResetAt
			}
			if obsList[i].AccountKey != obsList[j].AccountKey {
				return obsList[i].AccountKey < obsList[j].AccountKey
			}
			return obsList[i].HostID < obsList[j].HostID
		})
		cycles[idx].conflictObs = obsList
	}
}

func makeCycleID(c *workCycle) string {
	return fmt.Sprintf("%s|%s|%d|%d", c.groupID, c.quotaPool, c.startsAt, c.endsAt)
}
