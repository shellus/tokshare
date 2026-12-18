package cycles

import (
	"math"
	"sort"

	"tokshare/internal/model"
	"tokshare/internal/pricing"
)

// Compute 是周期、份额、K 校准、缺口、可疑区间、覆盖完整性与自然窗口的唯一纯函数入口。
func Compute(in Input) Result {
	mode := in.Mode
	if mode == "" {
		mode = ModePool
	}
	catalog := in.Pricing
	if catalog == nil {
		catalog = pricing.Default()
	}
	rules := in.PoolRules
	if rules == nil {
		rules = DefaultPoolRules()
	}

	nickByUser := make(map[string]string, len(in.Members))
	for _, m := range in.Members {
		nickByUser[m.UserID] = m.Nickname
	}
	hostByID := make(map[string]Host, len(in.Hosts))
	for _, h := range in.Hosts {
		hostByID[h.HostID] = h
	}
	poolKeyID := in.PoolID
	if poolKeyID == "" {
		poolKeyID = "pool"
	}

	// 1. 归并观测 -> 拼车池模式按 (拼车池, 额度池)，个人模式按 (账号, 额度池)。
	merged := mergeObservations(in.Observations, mode, poolKeyID)

	runtimesByKey := make(map[poolKey][]*cycleRuntime, len(merged))
	poolsByGroup := make(map[string][]string)
	for key, wcs := range merged {
		poolsByGroup[key.groupID] = append(poolsByGroup[key.groupID], key.quotaPool)
		rts := make([]*cycleRuntime, 0, len(wcs))
		for _, wc := range wcs {
			var gProv model.Provider
			if mode != ModePersonal {
				gProv = in.PoolProvider
			} else if p := in.AccountProviders[wc.groupID]; p != "" {
				gProv = model.Provider(p)
			}
			if gProv == "" && len(wc.obs) > 0 {
				gProv = inferProviderFromAccountKey(wc.obs[0].AccountRef)
			}

			status := StatusActive
			switch {
			case wc.earlyReset:
				status = StatusEarlyReset
			case wc.conflict:
				status = StatusConflict
			case wc.endsAt <= in.Now:
				status = StatusEnded
			}

			out := Cycle{
				ID:                   makeCycleID(wc),
				Provider:             gProv,
				QuotaPool:            wc.quotaPool,
				PlanTier:             wc.planTier,
				WindowMinutes:        wc.windowMin,
				UnknownWindow:        wc.unknownWindow,
				StartsAt:             wc.startsAt,
				EndsAt:               wc.endsAt,
				ResetAt:              wc.resetAt,
				Status:               status,
				EarlyReset:           wc.earlyReset,
				EarlyResetAt:         wc.earlyResetAt,
				Conflict:             wc.conflict,
				ConflictObservations: wc.conflictObs,
				UsedFraction:         clamp01(wc.usedFraction),
				UsedPercent:          clamp01(wc.usedFraction) * 100.0,
				DropTimes:            wc.drops,
				ExhaustedAt:          wc.exhaustedAt,
				ObservationCount:     len(wc.obs),
				LastObservedAt:       wc.lastObservedAt,
				KStatus:              KStatusUnavailable,
			}
			if mode == ModePersonal {
				out.AccountKey = wc.groupID
				if lbl := in.AccountLabels[wc.groupID]; lbl != "" {
					out.AccountLabel = lbl
				} else {
					out.AccountLabel = wc.groupID
				}
			}
			if wc.unknownWindow {
				out.UnknownWindowLabel = UnknownWindowLabel
			}
			if wc.conflict {
				out.ConflictHint = "拼车池内不同主机或账号持续超过 30 分钟给出不一致的重置时间，请检查共享账号是否共用同一份额度。"
			}

			rts = append(rts, &cycleRuntime{
				wc:                  wc,
				out:                 out,
				appliedWeights:      make(map[string]float64),
				memberUsage:         make(map[string]*usageBucket),
				postExhaustionUsers: make(map[string]*usageBucket),
				unpricedModels:      make(map[string]*modelBucket),
				unmatchedModels:     make(map[string]*modelBucket),
				eventHostIDs:        make(map[string]bool),
			})
		}
		runtimesByKey[key] = rts
	}
	for gid := range poolsByGroup {
		sort.Strings(poolsByGroup[gid])
	}

	// 2. 校正并计价事件，按规则 7 归入周期（含额度耗尽后分离、未匹配模型汇总）。
	events := normalizeEvents(in, catalog, hostByID, mode, poolKeyID)
	globalUnmatched := make(map[string]*modelBucket)
	eventGroups := make(map[string]bool)
	type matchCacheKey struct {
		provider model.Provider
		client   model.Client
		model    string
		pool     string
	}
	matchCache := make(map[matchCacheKey]bool, 64)

	for _, ev := range events {
		eventGroups[ev.groupID] = true
		pools := poolsByGroup[ev.groupID]
		if len(pools) == 0 {
			continue
		}

		matchedAnyPool := false
		for _, qp := range pools {
			mk := matchCacheKey{provider: ev.provider, client: ev.Client, model: ev.Model, pool: qp}
			matched, cached := matchCache[mk]
			if !cached {
				matched = MatchModelToPool(rules, ev.provider, ev.Client, ev.Model, qp)
				matchCache[mk] = matched
			}
			if !matched {
				continue
			}
			matchedAnyPool = true

			// 规则 7：同组同池的周期时间有重叠时，一个事件只计入起点较晚的周期。
			var chosen *cycleRuntime
			for _, rt := range runtimesByKey[poolKey{groupID: ev.groupID, quotaPool: qp}] {
				if rt.wc.unknownWindow {
					continue
				}
				if ev.evTS < rt.wc.startsAt || ev.evTS >= rt.wc.endsAt {
					continue
				}
				if chosen == nil ||
					rt.wc.startsAt > chosen.wc.startsAt ||
					(rt.wc.startsAt == chosen.wc.startsAt && rt.wc.endsAt > chosen.wc.endsAt) ||
					(rt.wc.startsAt == chosen.wc.startsAt && rt.wc.endsAt == chosen.wc.endsAt && rt.wc.seq > chosen.wc.seq) {
					chosen = rt
				}
			}
			if chosen == nil {
				continue
			}

			chosen.allEventTS = append(chosen.allEventTS, ev.evTS)
			if ev.HostID != "" {
				chosen.eventHostIDs[ev.HostID] = true
			}

			// 额度耗尽后用量：used 达到 99.5% 到恢复或重置之间的事件单列，不计入份额。
			if chosen.wc.isExhaustedAt(ev.evTS) {
				chosen.postTokens = addTokens(chosen.postTokens, ev.Tokens)
				chosen.postUSD += ev.price.USD
				chosen.postCount++
				addToUsageBucket(chosen.postExhaustionUsers, ev.userID, ev.AccountRef, ev.Tokens, ev.price.USD, ev.price.USD, ev.price.Priced)
				continue
			}

			var priceScope pricing.Scope
			if ev.price.Entry != nil {
				priceScope = ev.price.Entry.Scope
			}
			quotaWeight, weighted := pricing.LookupQuotaWeight(qp, ev.Model, ev.evTS, priceScope)
			evQuotaUSD := ev.price.USD * quotaWeight

			chosen.out.Tokens = addTokens(chosen.out.Tokens, ev.Tokens)
			chosen.out.ReportedUSD += ev.price.USD
			chosen.quotaUSD += evQuotaUSD
			chosen.out.EventCount++
			if weighted && ev.price.Priced && ev.price.USD > 0 {
				chosen.quotaWeighted = true
				normModel := ev.price.NormalizedModel
				if normModel == "" {
					normModel = pricing.NormalizeModel(ev.Model)
				}
				chosen.appliedWeights[normModel] = quotaWeight
			}
			if ev.price.BeforeEarliest {
				chosen.out.BeforeEarliestPrice = true
			}
			addToUsageBucket(chosen.memberUsage, ev.userID, ev.AccountRef, ev.Tokens, ev.price.USD, evQuotaUSD, ev.price.Priced)
			if !ev.price.Priced {
				addToModelBucket(chosen.unpricedModels, ev.groupID, ev.Model, ev.price.NormalizedModel, ev.Tokens, 0)
			}
		}

		// 未匹配任何额度池的模型在周期页与结果中列出，不静默丢弃。
		if !matchedAnyPool {
			addToModelBucket(globalUnmatched, ev.groupID, ev.Model, ev.price.NormalizedModel, ev.Tokens, ev.price.USD)
			for _, qp := range pools {
				for _, rt := range runtimesByKey[poolKey{groupID: ev.groupID, quotaPool: qp}] {
					if !rt.wc.unknownWindow && ev.evTS >= rt.wc.startsAt && ev.evTS < rt.wc.endsAt {
						addToModelBucket(rt.unmatchedModels, ev.groupID, ev.Model, ev.price.NormalizedModel, ev.Tokens, ev.price.USD)
					}
				}
			}
		}
	}

	// 3. 覆盖完整性、可疑区间、K 校准（按 plan_tier 切段）与份额/缺口计算。
	keys := make([]poolKey, 0, len(runtimesByKey))
	for k := range runtimesByKey {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].groupID != keys[j].groupID {
			return keys[i].groupID < keys[j].groupID
		}
		return keys[i].quotaPool < keys[j].quotaPool
	})

	var allCycles []Cycle
	var calibrations []KCalibration

	isPersonal := mode == ModePersonal
	for _, key := range keys {
		rts := runtimesByKey[key]

		for _, rt := range rts {
			relHosts := relevantHostsForCycle(rt, in)
			complete, reasons := evaluateCompleteness(rt, in, mode, relHosts)
			rt.out.Complete = complete
			rt.out.IncompleteReasons = reasons
			rt.out.UnpricedModels = finalizeModelBuckets(rt.unpricedModels, isPersonal)
			rt.out.UnmatchedModels = finalizeModelBuckets(rt.unmatchedModels, isPersonal)
			if rt.postCount > 0 {
				rt.out.PostExhaustion = &PostExhaustionUsage{
					Intervals:  rt.wc.exhausted,
					From:       rt.wc.exhausted[0].From,
					To:         rt.wc.exhausted[len(rt.wc.exhausted)-1].To,
					Tokens:     rt.postTokens,
					USD:        rt.postUSD,
					EventCount: rt.postCount,
					Members:    finalizeMemberUsage(rt.postExhaustionUsers, nickByUser, rt.postUSD, false, false),
				}
			}
			if rt.quotaWeighted {
				rt.out.QuotaWeighted = true
				rt.out.QuotaUSD = rt.quotaUSD
				rt.out.AppliedWeights = finalizeAppliedWeights(rt.appliedWeights)
			}
			if mode == ModePool {
				rt.out.SuspiciousIntervals = detectSuspiciousIntervals(rt, relHosts, nickByUser)
			}
		}

		// 按套餐档位（plan_tier）分段校准 K；档位变化则重新积累。
		type tierEpoch struct {
			tier   string
			cycles []*cycleRuntime
		}
		var epochs []tierEpoch
		curTier := ""
		for _, rt := range rts {
			obsTier := rt.wc.planTier
			if len(epochs) == 0 {
				curTier = obsTier
				epochs = append(epochs, tierEpoch{tier: curTier})
			} else if obsTier != "" && curTier != "" && obsTier != curTier {
				curTier = obsTier
				epochs = append(epochs, tierEpoch{tier: curTier})
			} else if obsTier != "" && curTier == "" {
				curTier = obsTier
				epochs[len(epochs)-1].tier = curTier
			}
			rt.effectiveTier = curTier
			if rt.out.PlanTier == "" {
				rt.out.PlanTier = curTier
			}
			epochs[len(epochs)-1].cycles = append(epochs[len(epochs)-1].cycles, rt)
		}

		var latestCal *KCalibration
		for _, ep := range epochs {
			var samples []float64
			for _, rt := range ep.cycles {
				isEnded := rt.wc.endsAt <= in.Now || rt.wc.earlyReset
				if !rt.wc.unknownWindow && isEnded && len(rt.wc.drops) == 0 && rt.out.Complete && rt.wc.usedFraction >= KMinUsedFraction-1e-9 {
					usedPct := rt.wc.usedFraction * 100.0
					if usedPct > 0 {
						samples = append(samples, rt.quotaUSD/usedPct)
					}
				}
			}
			totalSamples := len(samples)
			windowSamples := samples
			if len(windowSamples) > KMaxSamples {
				windowSamples = windowSamples[len(windowSamples)-KMaxSamples:]
			}

			kStatus := KStatusInsufficientSamples
			var kVal float64
			if len(windowSamples) >= KMinSamples {
				kStatus = KStatusCalibrated
				kVal = percentile(windowSamples, KPercentile)
			}

			if mode == ModePool {
				cal := KCalibration{
					QuotaPool:   key.quotaPool,
					PlanTier:    ep.tier,
					Status:      kStatus,
					K:           kVal,
					SampleCount: totalSamples,
					WindowSize:  len(windowSamples),
				}
				latestCal = &cal
			}

			for _, rt := range ep.cycles {
				if mode == ModePersonal || rt.wc.unknownWindow {
					rt.out.KStatus = KStatusUnavailable
					rt.out.Members = finalizeMemberUsage(rt.memberUsage, nickByUser, 0, false, rt.quotaWeighted)
					continue
				}

				rt.out.KStatus = kStatus
				rt.out.KSampleCount = totalSamples
				if kStatus == KStatusCalibrated {
					rt.out.K = kVal
					expected := rt.out.UsedPercent * kVal
					rt.out.ExpectedUSD = expected
					rawGap := math.Max(0, expected-rt.quotaUSD)
					rt.out.RawGapUSD = rawGap
					// cycles.md：G 小于应有用量的 10% 时视为噪声，显示为 0。
					if expected > 0 && rawGap < GapNoiseRatio*expected-1e-12 {
						rt.out.GapUSD = 0
						if rawGap > 0 {
							rt.out.GapNoiseSuppressed = true
						}
					} else {
						rt.out.GapUSD = rawGap
					}
				} else {
					rt.out.GapUSD = 0
				}

				denom := rt.quotaUSD + rt.out.GapUSD
				rt.out.Members = finalizeMemberUsage(rt.memberUsage, nickByUser, denom, true, rt.quotaWeighted)
				if denom > 0 {
					rt.out.GapShare = rt.out.GapUSD / denom
				}
			}
		}

		if latestCal != nil {
			calibrations = append(calibrations, *latestCal)
		}
		for _, rt := range rts {
			manualTier, manualSrc := resolveManualTierForCycle(rt, in, mode)
			tid, tlabel, tsrc, qv := computeQuotaValueWithSource(
				rt.out.Provider,
				rt.out.QuotaPool,
				manualTier,
				manualSrc,
				rt.out.PlanTier,
				rt.out.UsedFraction,
				rt.quotaUSD,
			)
			rt.out.QuotaTier = tid
			rt.out.QuotaTierLabel = tlabel
			rt.out.QuotaTierSource = tsrc
			rt.out.QuotaValue = qv
			allCycles = append(allCycles, rt.out)
		}
	}

	// 周期列表按开始时间倒序（最新在前），方便接口直接展示。
	sort.SliceStable(allCycles, func(i, j int) bool {
		if allCycles[i].StartsAt != allCycles[j].StartsAt {
			return allCycles[i].StartsAt > allCycles[j].StartsAt
		}
		if allCycles[i].EndsAt != allCycles[j].EndsAt {
			return allCycles[i].EndsAt > allCycles[j].EndsAt
		}
		return allCycles[i].ID < allCycles[j].ID
	})

	// 4. 对没有任何观测/周期的账号（个人模式）或整个拼车池无任何观测时提供自然窗口。
	var naturalWindows []NaturalWindow
	if isPersonal {
		noObsGroups := make([]string, 0)
		for gid := range eventGroups {
			if len(poolsByGroup[gid]) == 0 {
				noObsGroups = append(noObsGroups, gid)
			}
		}
		sort.Strings(noObsGroups)
		for _, gid := range noObsGroups {
			lbl := in.AccountLabels[gid]
			if lbl == "" {
				lbl = gid
			}
			naturalWindows = append(naturalWindows, buildNaturalWindows(in, events, nickByUser, gid, lbl)...)
		}
	}
	if len(allCycles) == 0 && len(naturalWindows) == 0 {
		naturalWindows = buildNaturalWindows(in, events, nickByUser, "", "")
	}

	var caveats []string
	if mode == ModePool {
		caveats = []string{FixedUnderreportCaveat}
	}

	return Result{
		GeneratedAt:     in.Now,
		Cycles:          allCycles,
		NaturalWindows:  naturalWindows,
		UnmatchedModels: finalizeModelBuckets(globalUnmatched, isPersonal),
		Calibrations:    calibrations,
		Caveats:         caveats,
	}
}

// ComputeNaturalWindows 按需计算自然窗口（今天、近 5 小时、近 7 天）；个人模式可指定 accountKey 筛选。
func ComputeNaturalWindows(in Input, accountKey string) []NaturalWindow {
	mode := in.Mode
	if mode == "" {
		mode = ModePool
	}
	poolKeyID := in.PoolID
	if poolKeyID == "" {
		poolKeyID = "pool"
	}
	catalog := in.Pricing
	if catalog == nil {
		catalog = pricing.Default()
	}
	nickByUser := make(map[string]string, len(in.Members))
	for _, m := range in.Members {
		nickByUser[m.UserID] = m.Nickname
	}
	hostByID := make(map[string]Host, len(in.Hosts))
	for _, h := range in.Hosts {
		hostByID[h.HostID] = h
	}
	events := normalizeEvents(in, catalog, hostByID, mode, poolKeyID)
	lbl := ""
	if mode == ModePersonal && accountKey != "" {
		lbl = in.AccountLabels[accountKey]
		if lbl == "" {
			lbl = accountKey
		}
	} else {
		accountKey = ""
	}
	return buildNaturalWindows(in, events, nickByUser, accountKey, lbl)
}
