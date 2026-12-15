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
	seq              int
	groupID          string
	quotaPool        string
	resetAt          int64
	windowMin        int
	windowDur        time.Duration
	unknownWindow    bool
	earlyResetOrigin bool
	startsAt         int64
	earlyReset       bool
	earlyResetAt     int64
	endsAt           int64
	usedFraction     float64
	lastObservedAt   int64
	exhaustedAt      int64
	planTier         string
	planTierAt       int64
	obs              []normObs
	accPeak          map[string]float64
	accHighTS        map[string]int64
	pendingDrops     map[string]*pendingDrop
	caughtUpAccounts map[string]bool
	predecessor      *workCycle
	successor        *workCycle
	conflict         bool
	conflictObs      []ConflictObservation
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
	if c.earlyResetOrigin {
		return
	}
	if c.unknownWindow {
		c.startsAt = 0
		return
	}
	c.startsAt = c.resetAt - c.windowDur.Milliseconds()
}

func (c *workCycle) addObs(o normObs, updateReset bool) {
	c.obs = append(c.obs, o)
	if o.UsedFraction > c.usedFraction {
		c.usedFraction = o.UsedFraction
	}
	if o.UsedFraction > c.accPeak[o.AccountRef] {
		c.accPeak[o.AccountRef] = o.UsedFraction
	}
	if o.UsedFraction >= c.accPeak[o.AccountRef]-EarlyResetDropThreshold-1e-9 && o.obsTS > c.accHighTS[o.AccountRef] {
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
	if updateReset && o.obsTS >= c.lastObservedAt {
		c.lastObservedAt = o.obsTS
		c.resetAt = o.ResetAt
	} else if o.obsTS > c.lastObservedAt {
		c.lastObservedAt = o.obsTS
	}
	c.applyWindow(o.WindowMin)
}

func (c *workCycle) rebuildStatsFromObs() {
	sort.SliceStable(c.obs, func(i, j int) bool {
		return c.obs[i].obsTS < c.obs[j].obsTS
	})
	c.usedFraction = 0
	c.lastObservedAt = 0
	c.exhaustedAt = 0
	c.planTier = ""
	c.planTierAt = 0
	c.accPeak = make(map[string]float64)
	c.accHighTS = make(map[string]int64)
	for _, o := range c.obs {
		if o.UsedFraction > c.usedFraction {
			c.usedFraction = o.UsedFraction
		}
		if o.UsedFraction > c.accPeak[o.AccountRef] {
			c.accPeak[o.AccountRef] = o.UsedFraction
		}
		if o.UsedFraction >= c.accPeak[o.AccountRef]-EarlyResetDropThreshold-1e-9 && o.obsTS > c.accHighTS[o.AccountRef] {
			c.accHighTS[o.AccountRef] = o.obsTS
		}
		if o.UsedFraction >= ExhaustedThreshold-1e-9 && (c.exhaustedAt == 0 || o.obsTS < c.exhaustedAt) {
			c.exhaustedAt = o.obsTS
		}
		if o.PlanTier != "" && (c.planTier == "" || o.obsTS >= c.planTierAt) {
			c.planTier = o.PlanTier
			c.planTierAt = o.obsTS
		}
		if o.obsTS >= c.lastObservedAt {
			c.lastObservedAt = o.obsTS
			c.resetAt = o.ResetAt
		}
	}
	c.recomputeBounds()
}

func newWorkCycle(seq int, o normObs) *workCycle {
	c := &workCycle{
		seq:              seq,
		groupID:          o.groupID,
		quotaPool:        o.QuotaPool,
		resetAt:          o.ResetAt,
		accPeak:          make(map[string]float64),
		accHighTS:        make(map[string]int64),
		pendingDrops:     make(map[string]*pendingDrop),
		caughtUpAccounts: make(map[string]bool),
	}
	c.addObs(o, true)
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

		// 规则 3：在链头（未因提前重置而关闭的周期）中找 reset_at 在容差内的最近周期。
		var head *workCycle
		bestDiff := int64(math.MaxInt64)
		for _, c := range cycles {
			if c.successor != nil {
				continue
			}
			tol := c.toleranceMs()
			if obsTol > tol {
				tol = obsTol
			}
			diff := absInt64(o.ResetAt - c.resetAt)
			if diff <= tol && (head == nil || diff < bestDiff || (diff == bestDiff && c.lastObservedAt > head.lastObservedAt)) {
				head = c
				bestDiff = diff
			}
		}

		if head == nil {
			// 规则 2：used == 0 时不创建周期（部分工具在未使用时给出滑动 reset_at）。
			if o.UsedFraction <= 0 {
				continue
			}
			cycles = append(cycles, newWorkCycle(nextSeq, o))
			nextSeq++
			continue
		}

		// 若该链发生过提前重置，按规则 5 路由迟到或尚未观测到下降的账号回旧周期。
		target := routeAcrossEarlyReset(head, o)
		if target.earlyReset {
			// 已因提前重置关闭的旧周期：吸收延迟观测，只更新最大值，不改关闭时间。
			target.addObs(o, false)
			continue
		}

		// 规则 5：同一账号在同一周期内 used 下降超过 5 个百分点（不跨账号比较），
		// 须持续低位至少 EarlyResetConfirmDurationMs（5 分钟）且期间无高位回弹才确认提前重置。
		prevPeak, seenAcc := target.accPeak[o.AccountRef]
		if pd := target.pendingDrops[o.AccountRef]; pd != nil {
			if o.UsedFraction < pd.peakBeforeDrop-EarlyResetDropThreshold-1e-9 {
				if o.obsTS-pd.obsList[0].obsTS >= EarlyResetConfirmDurationMs {
					// 持续低位满确认窗口：确认提前重置，从首次下降时刻关闭旧周期并开新周期。
					next := splitEarlyReset(target, pd, o, nextSeq)
					nextSeq++
					cycles = append(cycles, next)
					continue
				}
				// 仍在确认窗口内：暂存低位观测，等待持续确认或高位回弹取消。
				pd.obsList = append(pd.obsList, o)
				continue
			}
			// 确认窗口内回到高位（孤立下降或陈旧终端交替上报）：取消待确认。
			delete(target.pendingDrops, o.AccountRef)
			target.addObs(o, true)
			continue
		}

		if seenAcc && prevPeak-o.UsedFraction > EarlyResetDropThreshold+1e-9 {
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

		target.addObs(o, true)
	}

	return cycles
}

// routeAcrossEarlyReset 处理提前重置后的多账号延迟观测：
// 若观测早于新周期起点，或该账号尚未观测到下降且数值仍接近旧周期高位，归入旧周期。
func routeAcrossEarlyReset(head *workCycle, o normObs) *workCycle {
	cur := head
	for cur.earlyResetOrigin && cur.predecessor != nil {
		prev := cur.predecessor
		// 迟到观测，时间戳早于提前重置时刻 -> 归旧周期。
		if o.obsTS < cur.startsAt {
			cur = prev
			continue
		}
		// 该账号已经在新周期上观测过低位 -> 归新周期。
		if cur.caughtUpAccounts[o.AccountRef] {
			return cur
		}
		ref := prev.usedFraction
		if accPrev, ok := prev.accPeak[o.AccountRef]; ok && accPrev > 0 {
			ref = accPrev
		}
		// 若该账号已观测到低于旧周期参考值 >5pp，或数值已超过旧周期峰值，说明已切到新周期。
		if o.UsedFraction < ref-EarlyResetDropThreshold-1e-9 || o.UsedFraction > prev.usedFraction+1e-9 {
			cur.caughtUpAccounts[o.AccountRef] = true
			return cur
		}
		// 尚未观测到下降的延迟账号 -> 归旧周期。
		cur = prev
	}
	return cur
}

func splitEarlyReset(old *workCycle, pd *pendingDrop, confirm normObs, nextSeq int) *workCycle {
	splitAt := pd.obsList[0].obsTS
	old.earlyReset = true
	old.earlyResetAt = splitAt
	old.endsAt = splitAt

	next := &workCycle{
		seq:              nextSeq,
		groupID:          old.groupID,
		quotaPool:        old.quotaPool,
		resetAt:          confirm.ResetAt,
		windowMin:        old.windowMin,
		windowDur:        old.windowDur,
		unknownWindow:    old.unknownWindow,
		earlyResetOrigin: true,
		startsAt:         splitAt,
		endsAt:           confirm.ResetAt,
		accPeak:          make(map[string]float64),
		accHighTS:        make(map[string]int64),
		pendingDrops:     make(map[string]*pendingDrop),
		caughtUpAccounts: map[string]bool{confirm.AccountRef: true},
		predecessor:      old,
	}
	old.successor = next

	// 将 splitAt 之后已在 old 中且处于低位的其他账号观测迁入新周期，延迟高位观测留在旧周期。
	var keptOld []normObs
	var movedToNext []normObs
	for _, existing := range old.obs {
		if existing.obsTS >= splitAt &&
			(existing.AccountRef == confirm.AccountRef || existing.UsedFraction < pd.peakBeforeDrop-EarlyResetDropThreshold-1e-9) {
			movedToNext = append(movedToNext, existing)
			next.caughtUpAccounts[existing.AccountRef] = true
		} else {
			keptOld = append(keptOld, existing)
		}
	}
	old.obs = keptOld

	// 同理迁移其他账号在 splitAt 之后暂存的 pendingDrop。
	for acc, otherPD := range old.pendingDrops {
		if acc == confirm.AccountRef {
			continue
		}
		for _, po := range otherPD.obsList {
			if po.obsTS >= splitAt && po.UsedFraction < pd.peakBeforeDrop-EarlyResetDropThreshold-1e-9 {
				movedToNext = append(movedToNext, po)
				next.caughtUpAccounts[acc] = true
			}
		}
	}
	old.pendingDrops = make(map[string]*pendingDrop)
	old.rebuildStatsFromObs()

	movedToNext = append(movedToNext, pd.obsList...)
	movedToNext = append(movedToNext, confirm)
	sort.SliceStable(movedToNext, func(i, j int) bool {
		return movedToNext[i].obsTS < movedToNext[j].obsTS
	})
	for _, mo := range movedToNext {
		next.addObs(mo, true)
	}
	return next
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

	isSameChain := func(a, b *workCycle) bool {
		for p := a; p != nil; p = p.predecessor {
			if p == b {
				return true
			}
		}
		for p := b; p != nil; p = p.predecessor {
			if p == a {
				return true
			}
		}
		return false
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
			if !spans[j].valid || isSameChain(cycles[i], cycles[j]) {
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
