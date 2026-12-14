package cycles

import (
	"math"
	"sort"
	"strings"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/pricing"
)

type normEvent struct {
	SharedEvent
	evTS     int64
	userID   string
	groupID  string
	provider model.Provider
	price    pricing.Result
}

type usageBucket struct {
	tokens        model.Tokens
	usd           float64
	quotaUSD      float64
	eventCount    int64
	unpricedCount int64
	accounts      map[string]*AccountUsage
}

type modelBucket struct {
	modelName  string
	normModel  string
	groupID    string
	tokens     model.Tokens
	usd        float64
	eventCount int64
}

type cycleRuntime struct {
	wc                  *workCycle
	out                 Cycle
	quotaUSD            float64
	quotaWeighted       bool
	appliedWeights      map[string]float64
	allEventTS          []int64
	memberUsage         map[string]*usageBucket
	postExhaustionUsers map[string]*usageBucket
	postTokens          model.Tokens
	postUSD             float64
	postCount           int64
	unpricedModels      map[string]*modelBucket
	unmatchedModels     map[string]*modelBucket
	eventHostIDs        map[string]bool
	effectiveTier       string
}

func inferProviderFromAccountKey(accountKey string) model.Provider {
	parts := strings.Split(accountKey, "|")
	if len(parts) >= 2 && parts[0] == "login" {
		switch model.Provider(parts[1]) {
		case model.ProviderGoogle, model.ProviderOpenAI, model.ProviderAnthropic:
			return model.Provider(parts[1])
		}
	}
	return ""
}

func normalizeEvents(in Input, catalog *pricing.Catalog, hostByID map[string]Host, groupMeta map[string]QuotaGroup) []normEvent {
	out := make([]normEvent, 0, len(in.Events))
	for _, ev := range in.Events {
		if ev.Deleted || ev.AccountRef == "" {
			continue
		}
		evTS := CorrectedTime(ev.TS, ev.ClockOffset)
		userID := ev.UserID
		// 规则：用量归属只由主机所属个人空间决定，不得用账号推断成员。
		if h, ok := hostByID[ev.HostID]; ok && h.UserID != "" {
			userID = h.UserID
		}
		groupID := ResolveQuotaGroup(ev.AccountRef, evTS, in.GroupAssignments)
		pr := catalog.Calculate(ev.Model, evTS, ev.Tokens)

		var prov model.Provider
		if pr.Entry != nil && pr.Entry.Provider != "" {
			prov = pr.Entry.Provider
		} else if gm, ok := groupMeta[groupID]; ok && gm.Provider != "" {
			prov = gm.Provider
		} else {
			prov = inferProviderFromAccountKey(ev.AccountRef)
		}

		out = append(out, normEvent{
			SharedEvent: ev,
			evTS:        evTS,
			userID:      userID,
			groupID:     groupID,
			provider:    prov,
			price:       pr,
		})
	}
	return out
}

func addToUsageBucket(m map[string]*usageBucket, userID, accountKey string, tokens model.Tokens, listUSD, quotaUSD float64, priced bool) {
	b := m[userID]
	if b == nil {
		b = &usageBucket{accounts: make(map[string]*AccountUsage)}
		m[userID] = b
	}
	b.tokens = addTokens(b.tokens, tokens)
	b.usd += listUSD
	b.quotaUSD += quotaUSD
	b.eventCount++
	if !priced {
		b.unpricedCount++
	}
	acc := b.accounts[accountKey]
	if acc == nil {
		acc = &AccountUsage{AccountKey: accountKey}
		b.accounts[accountKey] = acc
	}
	acc.Tokens = addTokens(acc.Tokens, tokens)
	acc.USD += listUSD
	acc.QuotaUSD += quotaUSD
	acc.EventCount++
	if !priced {
		acc.UnpricedCount++
	}
}

func addToModelBucket(m map[string]*modelBucket, groupID, rawModel, normModel string, tokens model.Tokens, usd float64) {
	key := groupID + "|" + rawModel
	b := m[key]
	if b == nil {
		b = &modelBucket{modelName: rawModel, normModel: normModel, groupID: groupID}
		m[key] = b
	}
	b.tokens = addTokens(b.tokens, tokens)
	b.usd += usd
	b.eventCount++
}

func finalizeModelBuckets(m map[string]*modelBucket) []ModelUsage {
	if len(m) == 0 {
		return nil
	}
	out := make([]ModelUsage, 0, len(m))
	for _, b := range m {
		out = append(out, ModelUsage{
			Model:           b.modelName,
			NormalizedModel: b.normModel,
			QuotaGroupID:    b.groupID,
			Tokens:          b.tokens,
			USD:             b.usd,
			EventCount:      b.eventCount,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].USD != out[j].USD {
			return out[i].USD > out[j].USD
		}
		if out[i].Tokens.Total() != out[j].Tokens.Total() {
			return out[i].Tokens.Total() > out[j].Tokens.Total()
		}
		if out[i].QuotaGroupID != out[j].QuotaGroupID {
			return out[i].QuotaGroupID < out[j].QuotaGroupID
		}
		return out[i].Model < out[j].Model
	})
	return out
}

func finalizeAppliedWeights(m map[string]float64) []AppliedQuotaWeight {
	if len(m) == 0 {
		return nil
	}
	out := make([]AppliedQuotaWeight, 0, len(m))
	for modelName, w := range m {
		out = append(out, AppliedQuotaWeight{Model: modelName, Weight: w})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Model < out[j].Model
	})
	return out
}

func finalizeMemberUsage(m map[string]*usageBucket, nickByUser map[string]string, denom float64, computeShare, includeQuotaUSD bool) []MemberUsage {
	if len(m) == 0 {
		return nil
	}
	out := make([]MemberUsage, 0, len(m))
	for userID, b := range m {
		accs := make([]AccountUsage, 0, len(b.accounts))
		for _, a := range b.accounts {
			cp := *a
			if !includeQuotaUSD {
				cp.QuotaUSD = 0
			}
			accs = append(accs, cp)
		}
		sort.SliceStable(accs, func(i, j int) bool {
			ai, aj := accs[i].USD, accs[j].USD
			if includeQuotaUSD {
				ai, aj = accs[i].QuotaUSD, accs[j].QuotaUSD
			}
			if ai != aj {
				return ai > aj
			}
			if accs[i].USD != accs[j].USD {
				return accs[i].USD > accs[j].USD
			}
			if accs[i].Tokens.Total() != accs[j].Tokens.Total() {
				return accs[i].Tokens.Total() > accs[j].Tokens.Total()
			}
			return accs[i].AccountKey < accs[j].AccountKey
		})
		share := 0.0
		if computeShare && denom > 0 {
			share = b.quotaUSD / denom
		}
		nick := nickByUser[userID]
		if nick == "" {
			nick = userID
		}
		var quotaUSD float64
		if includeQuotaUSD {
			quotaUSD = b.quotaUSD
		}
		out = append(out, MemberUsage{
			UserID:        userID,
			Nickname:      nick,
			Tokens:        b.tokens,
			USD:           b.usd,
			QuotaUSD:      quotaUSD,
			Share:         share,
			EventCount:    b.eventCount,
			UnpricedCount: b.unpricedCount,
			Accounts:      accs,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		ui, uj := out[i].USD, out[j].USD
		if includeQuotaUSD {
			ui, uj = out[i].QuotaUSD, out[j].QuotaUSD
		}
		if ui != uj {
			return ui > uj
		}
		if out[i].USD != out[j].USD {
			return out[i].USD > out[j].USD
		}
		if out[i].Tokens.Total() != out[j].Tokens.Total() {
			return out[i].Tokens.Total() > out[j].Tokens.Total()
		}
		return out[i].UserID < out[j].UserID
	})
	return out
}

// shareOverlapsGroup 判断共享段 s 是否在 [start, end) 内（或共享起止时刻）涉及目标额度组。
func shareOverlapsGroup(s Share, groupID string, start, end int64, assignments []GroupAssignment) bool {
	sEnd := s.ValidTo
	if sEnd == 0 {
		sEnd = math.MaxInt64
	}
	if s.ValidFrom >= end || sEnd <= start {
		return false
	}
	checkPoints := []int64{max(start, s.ValidFrom)}
	if s.ValidFrom >= start && s.ValidFrom < end {
		checkPoints = append(checkPoints, s.ValidFrom)
	}
	if s.ValidTo > start && s.ValidTo < end {
		checkPoints = append(checkPoints, s.ValidTo-1)
	}
	for _, a := range assignments {
		if a.AccountKey == s.AccountKey {
			if a.ValidFrom > start && a.ValidFrom < end {
				checkPoints = append(checkPoints, a.ValidFrom)
			}
			if a.ValidTo > start && a.ValidTo < end {
				checkPoints = append(checkPoints, a.ValidTo-1)
			}
		}
	}
	for _, pt := range checkPoints {
		if ResolveQuotaGroup(s.AccountKey, pt, assignments) == groupID {
			return true
		}
	}
	return false
}

// accountBelongsToGroupInRange 判断账号在 [start, end) 任意时刻是否属于 groupID。
func accountBelongsToGroupInRange(accountKey, groupID string, start, end int64, assignments []GroupAssignment) bool {
	if ResolveQuotaGroup(accountKey, start, assignments) == groupID {
		return true
	}
	if end > start && ResolveQuotaGroup(accountKey, end-1, assignments) == groupID {
		return true
	}
	for _, a := range assignments {
		if a.AccountKey != accountKey {
			continue
		}
		if a.ValidFrom >= start && a.ValidFrom < end && ResolveQuotaGroup(accountKey, a.ValidFrom, assignments) == groupID {
			return true
		}
		if a.ValidTo > start && a.ValidTo < end && ResolveQuotaGroup(accountKey, a.ValidTo-1, assignments) == groupID {
			return true
		}
	}
	return false
}

func relevantHostsForCycle(rt *cycleRuntime, in Input) []Host {
	if len(in.Hosts) == 0 {
		return nil
	}
	if len(in.Shares) == 0 {
		return in.Hosts
	}
	relevantUsers := make(map[string]bool)
	for _, s := range in.Shares {
		if shareOverlapsGroup(s, rt.wc.groupID, rt.wc.startsAt, rt.wc.endsAt, in.GroupAssignments) {
			relevantUsers[s.UserID] = true
		}
	}
	obsHosts := make(map[string]bool, len(rt.eventHostIDs))
	for hid := range rt.eventHostIDs {
		obsHosts[hid] = true
	}
	for _, o := range rt.wc.obs {
		if o.HostID != "" {
			obsHosts[o.HostID] = true
		}
		if o.UserID != "" {
			relevantUsers[o.UserID] = true
		}
	}
	out := make([]Host, 0, len(in.Hosts))
	for _, h := range in.Hosts {
		if relevantUsers[h.UserID] || obsHosts[h.HostID] {
			out = append(out, h)
		}
	}
	return out
}

func evaluateCompleteness(rt *cycleRuntime, in Input, relHosts []Host) (bool, []IncompleteReason) {
	c := rt.wc
	if c.unknownWindow {
		return false, nil
	}

	var reasons []IncompleteReason
	seen := make(map[IncompleteReason]bool)
	add := func(r IncompleteReason) {
		if !seen[r] {
			seen[r] = true
			reasons = append(reasons, r)
		}
	}

	// 1. 周期开始后才有成员加入；以及销毁个人空间导致数据被移除。
	for _, m := range in.Members {
		if m.JoinedAt > c.startsAt && m.JoinedAt < c.endsAt {
			add(IncompleteMemberJoined)
		}
		if m.DestroyedAt > 0 && c.startsAt < m.DestroyedAt &&
			(m.JoinedAt == 0 || m.JoinedAt < c.endsAt) &&
			(m.LeftAt == 0 || m.LeftAt > c.startsAt) {
			add(IncompleteMemberDestroyed)
		}
	}

	// 2. 周期开始后才开始共享 / 周期内停止共享。
	for _, s := range in.Shares {
		if !shareOverlapsGroup(s, c.groupID, c.startsAt, c.endsAt, in.GroupAssignments) {
			continue
		}
		if s.ValidFrom > c.startsAt && s.ValidFrom < c.endsAt {
			add(IncompleteShareStarted)
		}
		if s.ValidTo > 0 && s.ValidTo > c.startsAt && s.ValidTo < c.endsAt {
			add(IncompleteShareStopped)
		}
	}

	// 3. 周期内额度组归属变化。
	for _, a := range in.GroupAssignments {
		boundaryInCycle := (a.ValidFrom > c.startsAt && a.ValidFrom < c.endsAt) ||
			(a.ValidTo > 0 && a.ValidTo > c.startsAt && a.ValidTo < c.endsAt)
		if !boundaryInCycle {
			continue
		}
		if a.GroupID == c.groupID || a.AccountKey == c.groupID ||
			accountBelongsToGroupInRange(a.AccountKey, c.groupID, c.startsAt, c.endsAt, in.GroupAssignments) {
			add(IncompleteQuotaGroupChanged)
		}
	}

	// 4. 周期内有主机的事件被拒。
	relHostSet := make(map[string]bool, len(relHosts))
	for _, h := range relHosts {
		relHostSet[h.HostID] = true
	}
	hostHasTimestampedReject := make(map[string]bool)
	for _, rej := range in.RejectedEvents {
		hostHasTimestampedReject[rej.HostID] = true
		if rej.At < c.startsAt || rej.At >= c.endsAt {
			continue
		}
		if relHostSet[rej.HostID] || (rej.AccountKey != "" && ResolveQuotaGroup(rej.AccountKey, rej.At, in.GroupAssignments) == c.groupID) {
			add(IncompleteRejectedEvents)
		}
	}
	for _, h := range relHosts {
		if h.RejectedCount > 0 && !hostHasTimestampedReject[h.HostID] {
			if (h.FirstSeen == 0 || h.FirstSeen < c.endsAt) && (h.LastHeartbeat == 0 || h.LastHeartbeat >= c.startsAt) {
				add(IncompleteRejectedEvents)
			}
		}
	}

	// 5. 存在未定价模型用量。
	if len(rt.unpricedModels) > 0 {
		add(IncompleteUnpricedModel)
	}

	// 6. 客户端离线后尚未补报（最后心跳早于周期起点 7 天以上的长期退役主机不计入）。
	for _, h := range relHosts {
		if h.FirstSeen > 0 && h.FirstSeen >= c.endsAt {
			continue
		}
		if h.LastHeartbeat > 0 && c.startsAt-h.LastHeartbeat > RetiredHostThresholdMs {
			continue
		}
		offlineBeforeEnd := (h.LastHeartbeat == 0 || in.Now-h.LastHeartbeat > DelayedThresholdMs) && h.LastHeartbeat < c.endsAt
		pendingUnbackfilled := h.Backfilling || (h.Pending > 0 && (h.LastEventAt == 0 || h.LastEventAt < c.endsAt))
		if offlineBeforeEnd || pendingUnbackfilled {
			add(IncompleteHostOffline)
		}
	}

	// 7. 冲突周期不参与 K 校准。
	if c.conflict {
		add(IncompleteConflict)
	}

	return len(reasons) == 0, reasons
}

// detectSuspiciousIntervals 按 cycles.md 在 running-max 序列上检测“无人上报的消耗”。
func detectSuspiciousIntervals(rt *cycleRuntime, relHosts []Host, nickByUser map[string]string) []SuspiciousInterval {
	c := rt.wc
	if c.unknownWindow || len(c.obs) < 2 {
		return nil
	}

	type maxPt struct {
		ts   int64
		used float64
	}
	var pts []maxPt
	curMax := -1.0
	for _, o := range c.obs {
		if o.UsedFraction < curMax-1e-12 {
			continue
		}
		if o.UsedFraction > curMax+1e-12 {
			curMax = o.UsedFraction
			pts = append(pts, maxPt{ts: o.obsTS, used: o.UsedFraction})
		} else if len(pts) > 0 {
			pts = append(pts, maxPt{ts: o.obsTS, used: curMax})
		}
	}
	if len(pts) < 2 {
		return nil
	}

	var out []SuspiciousInterval
	for i := 1; i < len(pts); i++ {
		prev, curr := pts[i-1], pts[i]
		delta := curr.used - prev.used
		if delta < SuspiciousMinDelta-1e-9 {
			continue
		}
		winFrom := prev.ts - SuspiciousPadBeforeMs
		winTo := curr.ts + SuspiciousPadAfterMs

		hasEvent := false
		for _, ts := range rt.allEventTS {
			if ts >= winFrom && ts <= winTo {
				hasEvent = true
				break
			}
		}
		if hasEvent {
			continue
		}

		var offline []OfflineHostSummary
		for _, h := range relHosts {
			if h.FirstSeen > 0 && h.FirstSeen > curr.ts {
				continue
			}
			if h.LastHeartbeat == 0 || curr.ts-h.LastHeartbeat > DelayedThresholdMs {
				offline = append(offline, OfflineHostSummary{
					HostID:        h.HostID,
					Hostname:      h.Hostname,
					UserID:        h.UserID,
					Nickname:      nickByUser[h.UserID],
					LastHeartbeat: h.LastHeartbeat,
				})
			}
		}
		sort.SliceStable(offline, func(a, b int) bool {
			return offline[a].HostID < offline[b].HostID
		})

		out = append(out, SuspiciousInterval{
			From:         prev.ts,
			To:           curr.ts,
			WindowFrom:   winFrom,
			WindowTo:     winTo,
			FromUsed:     prev.used,
			ToUsed:       curr.used,
			DeltaUsed:    delta,
			OfflineHosts: offline,
		})
	}
	return out
}

// percentile 使用 R-7 线性插值计算百分位数（0 <= p <= 1）。
func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	cp := make([]float64, len(values))
	copy(cp, values)
	sort.Float64s(cp)
	if len(cp) == 1 {
		return cp[0]
	}
	pos := p * float64(len(cp)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return cp[lo]
	}
	frac := pos - float64(lo)
	return cp[lo]*(1-frac) + cp[hi]*frac
}

func buildNaturalWindows(in Input, events []normEvent, nickByUser map[string]string, groupID, groupName string) []NaturalWindow {
	todayStart := in.TodayStart
	if todayStart <= 0 {
		t := time.UnixMilli(in.Now).UTC()
		todayStart = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).UnixMilli()
	}
	specs := []struct {
		kind  string
		label string
		start int64
		end   int64
	}{
		{"today", "今天", todayStart, in.Now},
		{"last_5h", "近 5 小时", in.Now - (5 * time.Hour).Milliseconds(), in.Now},
		{"last_7d", "近 7 天", in.Now - (7 * 24 * time.Hour).Milliseconds(), in.Now},
	}

	computeShare := in.Mode != ModePersonal
	out := make([]NaturalWindow, 0, len(specs))
	for _, sp := range specs {
		members := make(map[string]*usageBucket)
		unpriced := make(map[string]*modelBucket)
		var totalTokens model.Tokens
		var totalUSD float64
		var count int64

		for _, ev := range events {
			if groupID != "" && ev.groupID != groupID {
				continue
			}
			if ev.evTS < sp.start || ev.evTS >= sp.end {
				continue
			}
			totalTokens = addTokens(totalTokens, ev.Tokens)
			totalUSD += ev.price.USD
			count++
			addToUsageBucket(members, ev.userID, ev.AccountRef, ev.Tokens, ev.price.USD, ev.price.USD, ev.price.Priced)
			if !ev.price.Priced {
				addToModelBucket(unpriced, ev.groupID, ev.Model, ev.price.NormalizedModel, ev.Tokens, 0)
			}
		}

		out = append(out, NaturalWindow{
			Kind:            sp.kind,
			Label:           sp.label,
			Unofficial:      true,
			UnofficialLabel: UnofficialLabel,
			QuotaGroupID:    groupID,
			QuotaGroupName:  groupName,
			StartsAt:        sp.start,
			EndsAt:          sp.end,
			ReportedUSD:     totalUSD,
			Tokens:          totalTokens,
			EventCount:      count,
			Members:         finalizeMemberUsage(members, nickByUser, totalUSD, computeShare, false),
			UnpricedModels:  finalizeModelBuckets(unpriced),
		})
	}
	return out
}
