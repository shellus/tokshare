package cycles

import (
	"tokshare/internal/model"
	"tokshare/internal/pricing"
)

// resolveManualTierForCycle 返回周期的显式配置档位及来源：
// - 拼车池模式：取池管理员在拼车池上设置的 PoolQuotaTier（来源 "pool"）；
// - 个人模式：取账号对应的 AccountTiers[account_key]（正在共享时由服务端传入池档位，来源 "pool"，未共享时为手动档位，来源 "manual"）。
func resolveManualTierForCycle(rt *cycleRuntime, in Input, mode Mode) (string, string) {
	prov := rt.out.Provider
	isValid := func(tierID string) bool {
		return tierID != "" && pricing.ValidQuotaTierForProvider(prov, tierID)
	}
	if mode != ModePersonal {
		if isValid(in.PoolQuotaTier) {
			return in.PoolQuotaTier, "pool"
		}
		return "", ""
	}
	if t := in.AccountTiers[rt.wc.groupID]; isValid(t) {
		src := in.AccountTierSources[rt.wc.groupID]
		if src == "" {
			src = "manual"
		}
		return t, src
	}
	return "", ""
}

// ComputeQuotaValue 按周期提供方、额度池、显式档位/观测档位、官方已用比例与 tokshare 计费成本计算参考美元与统计覆盖率。
func ComputeQuotaValue(provider model.Provider, quotaPool, manualTier, observedPlanTier string, usedFraction, reportedUSD float64) (tierID, tierLabel, tierSource string, qv *QuotaValue) {
	return computeQuotaValueWithSource(provider, quotaPool, manualTier, "", observedPlanTier, usedFraction, reportedUSD)
}

func computeQuotaValueWithSource(provider model.Provider, quotaPool, manualTier, manualSource, observedPlanTier string, usedFraction, reportedUSD float64) (tierID, tierLabel, tierSource string, qv *QuotaValue) {
	tierID, tierSource = pricing.ResolveQuotaTier(provider, manualTier, observedPlanTier)
	if tierID == "" {
		return "", "", "", nil
	}
	if tierSource == "manual" && manualSource != "" {
		tierSource = manualSource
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
