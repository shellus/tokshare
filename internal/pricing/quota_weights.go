package pricing

import (
	"path"
	"strings"
	"time"
)

const (
	sourceGoogleForumArgon3x = "https://discuss.ai.google.dev/t/gemini-4-argon-draws-antigravity-quota-at-3x-gemini-3-8-flash-per-published-dollar-clean-a-b-same-bucket/196351"
	sourceRedditCarbon3x     = "https://www.reddit.com/r/google_antigravity/comments/1xt8owo/measured_gemini_4_carbon_shipped_with_the_exact/"
)

// QuotaWeightRule 定义特定额度池下模型相对内置官方 API 列表价的额度扣减倍率。
// 仅用于周期份额、K 校准、未上报缺口 G 与统计覆盖率，不改变 API 列表价消费展示。
type QuotaWeightRule struct {
	QuotaPoolPattern string  `json:"quota_pool_pattern"` // 支持通配（大小写不敏感），如 "*gemini*"
	Model            string  `json:"model"`              // 归一后的官方模型 ID
	EffectiveFrom    int64   `json:"effective_from"`     // 生效时间（UTC 毫秒），与对应列表价时段匹配
	Weight           float64 `json:"weight"`             // 相对列表价的额度倍率（> 0）
	Note             string  `json:"note,omitempty"`
	SourceURL        string  `json:"source_url,omitempty"`
}

// builtinQuotaWeights 是全仓唯一的模型额度权重定义。
// 与 builtinEntries 中 2026-12-01 标准列表价时段匹配；更早推广价时段无独立实测，按 1× 处理。
var builtinQuotaWeights = []QuotaWeightRule{
	{
		QuotaPoolPattern: "*gemini*",
		Model:            "gemini-4-carbon",
		EffectiveFrom:    EffectiveDate(2026, time.December, 1),
		Weight:           3.0,
		Note:             "2026-12-01 标准列表价时段起按 3× 计入 Gemini 池额度（线上实测与社区 A/B 一致）；更早推广价时段无独立实测，按 1× 处理",
		SourceURL:        sourceRedditCarbon3x,
	},
	{
		QuotaPoolPattern: "*gemini*",
		Model:            "gemini-4-argon",
		EffectiveFrom:    EffectiveDate(2026, time.December, 1),
		Weight:           3.0,
		Note:             "2026-12-01 标准列表价时段起按 3× 计入 Gemini 池额度（来自社区受控 A/B 实测，未经线上数据独立验证）；更早推广价时段按 1× 处理",
		SourceURL:        sourceGoogleForumArgon3x,
	},
}

// BuiltinQuotaWeights 返回内置模型额度权重规则的拷贝。
func BuiltinQuotaWeights() []QuotaWeightRule {
	out := make([]QuotaWeightRule, len(builtinQuotaWeights))
	copy(out, builtinQuotaWeights)
	return out
}

// LookupQuotaWeight 返回指定 (quotaPool, rawModel, at, priceScope) 生效的额度扣减倍率。
//
// 规则：
//   - 仅当事件按内置官方列表价（ScopeBuiltin）计价时应用内置倍率；站点/池自定义价格覆盖时返回 (1.0, false)，
//     避免在管理员自定义单价上叠加内置倍率导致隐式失真。
//   - 早于规则 EffectiveFrom 时返回 (1.0, false)。
//   - 命中多条已生效规则时取 EffectiveFrom 最新的一条。
func LookupQuotaWeight(quotaPool, rawModel string, at int64, priceScope Scope) (weight float64, applied bool) {
	if priceScope != ScopeBuiltin {
		return 1.0, false
	}
	pool := strings.ToLower(strings.TrimSpace(quotaPool))
	norm := NormalizeModel(rawModel)
	if pool == "" || norm == "" {
		return 1.0, false
	}

	var best *QuotaWeightRule
	for i := range builtinQuotaWeights {
		r := &builtinQuotaWeights[i]
		if r.Weight <= 0 || at < r.EffectiveFrom {
			continue
		}
		if r.Model != norm {
			continue
		}
		if ok, err := path.Match(strings.ToLower(strings.TrimSpace(r.QuotaPoolPattern)), pool); err != nil || !ok {
			continue
		}
		if best == nil || r.EffectiveFrom >= best.EffectiveFrom {
			best = r
		}
	}
	if best == nil {
		return 1.0, false
	}
	return best.Weight, best.Weight != 1.0
}
