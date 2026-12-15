package cycles

import (
	"sort"

	"tokshare/internal/model"
	"tokshare/internal/pricing"
)

// resolveManualTierForCycle 按周期关联的账号查找手动配置的参考档位 ID。
// 合并额度组只认目前仍在组内（valid_to == 0）的账号，避免已拆出并改订其他套餐的账号污染旧组周期；
// 默认单账号组优先级：周期观测中出现过的账号（按最近观测倒序）> 默认单账号组 ID。
func resolveManualTierForCycle(rt *cycleRuntime, in Input) string {
	if len(in.AccountTiers) == 0 {
		return ""
	}
	prov := rt.out.Provider
	isValid := func(tierID string) bool {
		return tierID != "" && pricing.ValidQuotaTierForProvider(prov, tierID)
	}

	isCustomGroup := false
	activeInGroup := make(map[string]bool)
	overlapActiveSet := make(map[string]bool)
	for _, a := range in.GroupAssignments {
		if a.GroupID != rt.wc.groupID || a.AccountKey == "" {
			continue
		}
		isCustomGroup = true
		if a.ValidTo != 0 {
			continue
		}
		activeInGroup[a.AccountKey] = true
		if rt.wc.unknownWindow || a.ValidFrom == 0 || a.ValidFrom < rt.wc.endsAt {
			overlapActiveSet[a.AccountKey] = true
		}
	}

	// 1. 观测中出现过的账号，按最近观测时间降序（同时间按 account_key 升序）。
	//    若为合并额度组，只采信目前仍在组内的账号。
	if len(rt.wc.obs) > 0 {
		latestByAcc := make(map[string]int64, len(rt.wc.obs))
		for _, o := range rt.wc.obs {
			if o.AccountRef == "" {
				continue
			}
			if isCustomGroup && !activeInGroup[o.AccountRef] {
				continue
			}
			if prev, ok := latestByAcc[o.AccountRef]; !ok || o.obsTS > prev {
				latestByAcc[o.AccountRef] = o.obsTS
			}
		}
		accs := make([]string, 0, len(latestByAcc))
		for acc := range latestByAcc {
			accs = append(accs, acc)
		}
		sort.Slice(accs, func(i, j int) bool {
			if latestByAcc[accs[i]] != latestByAcc[accs[j]] {
				return latestByAcc[accs[i]] > latestByAcc[accs[j]]
			}
			return accs[i] < accs[j]
		})
		for _, acc := range accs {
			if t := in.AccountTiers[acc]; isValid(t) {
				return t
			}
		}
	}

	// 2. 合并额度组当前仍在组内的账号（优先与本周期重叠者，其次组内其他活跃成员；按 account_key 升序）。
	if isCustomGroup {
		overlapAccs := make([]string, 0, len(overlapActiveSet))
		otherAccs := make([]string, 0, len(activeInGroup))
		for acc := range activeInGroup {
			if overlapActiveSet[acc] {
				overlapAccs = append(overlapAccs, acc)
			} else {
				otherAccs = append(otherAccs, acc)
			}
		}
		sort.Strings(overlapAccs)
		for _, acc := range overlapAccs {
			if t := in.AccountTiers[acc]; isValid(t) {
				return t
			}
		}
		sort.Strings(otherAccs)
		for _, acc := range otherAccs {
			if t := in.AccountTiers[acc]; isValid(t) {
				return t
			}
		}
		return ""
	}

	// 3. 默认单账号额度组直接以 account_key 作为 groupID。
	if t := in.AccountTiers[rt.wc.groupID]; isValid(t) {
		return t
	}
	return ""
}

// ComputeQuotaValue 按周期提供方、额度池、手动/观测档位、官方已用比例与 tokshare 计费成本计算参考美元与统计覆盖率。
func ComputeQuotaValue(provider model.Provider, quotaPool, manualTier, observedPlanTier string, usedFraction, reportedUSD float64) (tierID, tierLabel, tierSource string, qv *QuotaValue) {
	tierID, tierSource = pricing.ResolveQuotaTier(provider, manualTier, observedPlanTier)
	if tierID == "" {
		return "", "", "", nil
	}
	if spec, ok := pricing.LookupQuotaTier(tierID); ok {
		tierLabel = spec.Label
	}
	ref, ok := pricing.LookupQuotaRef(tierID, quotaPool)
	if !ok || ref.ValueUSD <= 0 {
		return tierID, tierLabel, tierSource, nil
	}

	used := clamp01(usedFraction)
	totalUSD := ref.ValueUSD
	usedUSD := used * totalUSD

	val := &QuotaValue{
		TierID:      tierID,
		TierLabel:   tierLabel,
		TierSource:  tierSource,
		TotalUSD:    totalUSD,
		UsedUSD:     usedUSD,
		RangeMinUSD: ref.RangeMinUSD,
		RangeMaxUSD: ref.RangeMaxUSD,
		AsOf:        ref.AsOf,
		Note:        ref.Note,
		Sources:     ref.Sources,
	}

	// 已用百分比太小（< 3%）时不显示统计覆盖率，避免小基数放大噪声与“电表倒转”抖动。
	if used < CoverageMinUsedFraction-1e-9 || usedUSD <= 0 {
		val.CoverageShown = false
		val.CoverageStatus = CoverageStatusUsedTooSmall
		return tierID, tierLabel, tierSource, val
	}

	ratio := reportedUSD / usedUSD
	pct := ratio * 100.0
	val.CoverageShown = true
	val.CoverageRatio = &ratio
	val.CoveragePercent = &pct

	switch {
	case ratio > 1.0+1e-9:
		val.CoverageStatus = CoverageStatusOver100
	case ratio < CoverageLowThreshold-1e-9:
		val.CoverageStatus = CoverageStatusLow
	default:
		val.CoverageStatus = CoverageStatusNormal
	}
	return tierID, tierLabel, tierSource, val
}
