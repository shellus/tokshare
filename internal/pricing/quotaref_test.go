package pricing

import (
	"testing"

	"tokshare/internal/model"
)

func TestQuotaRefCatalogAndLookup(t *testing.T) {
	cat := DefaultQuotaRefs()
	if cat.UpdatedAt == "" {
		t.Fatalf("expected non-empty UpdatedAt")
	}
	// 3 Antigravity + 5 Claude + 6 Codex = 14 tiers
	if len(cat.Tiers) != 14 {
		t.Fatalf("expected 14 tiers, got %d", len(cat.Tiers))
	}
	// 12 Antigravity + 9 Claude (Ultra 无 5h) + 8 Codex (Pro 100/200/500 & Business Premium 无 5h) = 29 entries
	if len(cat.Entries) != 29 {
		t.Fatalf("expected 29 quota ref entries, got %d", len(cat.Entries))
	}

	// 验证所有条目均有合法数值、日期、来源链接
	for _, e := range cat.Entries {
		if e.ValueUSD <= 0 {
			t.Errorf("entry %s/%s must have positive value_usd", e.TierID, e.QuotaPool)
		}
		if e.AsOf == "" {
			t.Errorf("entry %s/%s must have as_of date", e.TierID, e.QuotaPool)
		}
		if len(e.Sources) == 0 {
			t.Errorf("entry %s/%s must have at least one source", e.TierID, e.QuotaPool)
		}
		for _, s := range e.Sources {
			if s.Label == "" || s.URL == "" {
				t.Errorf("entry %s/%s has incomplete source %+v", e.TierID, e.QuotaPool, s)
			}
		}
	}

	// 核对三家关键数值与区间
	cases := []struct {
		tier, pool string
		wantUSD    float64
		wantMin    float64
		wantMax    float64
	}{
		// Antigravity
		{"antigravity-pro", "gemini-5h", 30, 0, 0},
		{"antigravity-pro", "gemini-weekly", 120, 105, 120},
		{"antigravity-pro", "3p-5h", 5, 5, 7.5},
		{"antigravity-pro", "3p-weekly", 10, 10, 15},
		{"antigravity-ultra-5x", "gemini-5h", 150, 0, 0},
		{"antigravity-ultra-5x", "gemini-weekly", 600, 450, 600},
		{"antigravity-ultra-5x", "3p-5h", 12.5, 10, 12.5},
		{"antigravity-ultra-5x", "3p-weekly", 25, 20, 25},
		{"antigravity-ultra-20x", "gemini-5h", 600, 400, 600},
		{"antigravity-ultra-20x", "gemini-weekly", 2400, 1600, 2200},
		{"antigravity-ultra-20x", "3p-5h", 25, 20, 25},
		{"antigravity-ultra-20x", "3p-weekly", 50, 40, 50},
		// Claude
		{"claude-pro", "five_hour", 30, 16, 37},
		{"claude-pro", "seven_day", 250, 190, 290},
		{"claude-max", "five_hour", 160, 100, 180},
		{"claude-max", "seven_day", 1300, 1000, 1400},
		{"claude-ultra", "seven_day", 2500, 2000, 2900},
		{"claude-team-standard", "five_hour", 38, 0, 0},
		{"claude-team-standard", "seven_day", 310, 250, 360},
		{"claude-team-premium", "five_hour", 160, 0, 0},
		{"claude-team-premium", "seven_day", 1300, 1100, 1600},
		// Codex
		{"codex-plus", "codex-5h", 8, 7.5, 9},
		{"codex-plus", "codex-weekly", 50, 45, 60},
		{"codex-business-standard", "codex-5h", 8, 7.5, 9},
		{"codex-business-standard", "codex-weekly", 50, 45, 60},
		{"codex-pro-100", "codex-weekly", 480, 430, 550},
		{"codex-business-premium", "codex-weekly", 480, 430, 550},
		{"codex-pro-200", "codex-weekly", 960, 860, 1100},
		{"codex-pro-500", "codex-weekly", 2400, 2150, 2600},
	}
	for _, tc := range cases {
		got, ok := LookupQuotaRef(tc.tier, tc.pool)
		if !ok {
			t.Fatalf("LookupQuotaRef(%q, %q) not found", tc.tier, tc.pool)
		}
		if got.ValueUSD != tc.wantUSD || got.RangeMinUSD != tc.wantMin || got.RangeMaxUSD != tc.wantMax {
			t.Errorf("LookupQuotaRef(%q, %q) = (%.2f, %.2f..%.2f), want (%.2f, %.2f..%.2f)",
				tc.tier, tc.pool, got.ValueUSD, got.RangeMinUSD, got.RangeMaxUSD, tc.wantUSD, tc.wantMin, tc.wantMax)
		}
	}

	// 无 5h 限的档位不得填 5h 条目
	no5hCases := [][2]string{
		{"claude-ultra", "five_hour"},
		{"codex-pro-100", "codex-5h"},
		{"codex-business-premium", "codex-5h"},
		{"codex-pro-200", "codex-5h"},
		{"codex-pro-500", "codex-5h"},
		// Fable 子池不单独成池
		{"claude-max", "seven_day_fable"},
		{"claude-ultra", "seven_day_fable"},
		// 跨池不匹配
		{"antigravity-ultra-20x", "five_hour"},
		{"", "gemini-weekly"},
	}
	for _, tc := range no5hCases {
		if _, ok := LookupQuotaRef(tc[0], tc[1]); ok {
			t.Errorf("LookupQuotaRef(%q, %q) should not exist", tc[0], tc[1])
		}
	}
}

func TestInferAndResolveQuotaTier(t *testing.T) {
	inferCases := []struct {
		provider model.Provider
		observed string
		wantTier string
		wantOK   bool
	}{
		// Google / Antigravity
		{model.ProviderGoogle, "Pro", "", false}, // 裸 Pro 无法区分真实 Pro 与 Ultra 家庭组成员/App 上报
		{model.ProviderGoogle, "pro", "", false},
		{model.ProviderGoogle, "Google AI Pro", "antigravity-pro", true},
		{model.ProviderGoogle, "google-ai-pro", "antigravity-pro", true},
		{model.ProviderGoogle, "Google AI Ultra 5x", "antigravity-ultra-5x", true},
		{model.ProviderGoogle, "Google AI Ultra 20x", "antigravity-ultra-20x", true},
		{model.ProviderGoogle, "Google AI Ultra", "", false}, // 无法区分 5x / 20x
		{model.ProviderGoogle, "Ultra", "", false},
		{model.ProviderGoogle, "free", "", false},

		// Anthropic / Claude（含曾用名 max_5x -> Max、max_20x -> Ultra）
		{model.ProviderAnthropic, "pro", "claude-pro", true},
		{model.ProviderAnthropic, "default_claude_pro", "claude-pro", true},
		{model.ProviderAnthropic, "max", "claude-max", true},
		{model.ProviderAnthropic, "max_5x", "claude-max", true},
		{model.ProviderAnthropic, "default_claude_max_5x", "claude-max", true},
		{model.ProviderAnthropic, "ultra", "claude-ultra", true},
		{model.ProviderAnthropic, "max_20x", "claude-ultra", true},
		{model.ProviderAnthropic, "default_claude_max_20x", "claude-ultra", true},
		{model.ProviderAnthropic, "team_standard", "claude-team-standard", true},
		{model.ProviderAnthropic, "team_premium", "claude-team-premium", true},
		{model.ProviderAnthropic, "team", "", false}, // 无法区分 Standard / Premium
		{model.ProviderAnthropic, "enterprise", "", false},

		// OpenAI / Codex（含曾用名 team -> Business Standard、prolite/pro_5x -> Pro 100、pro_20x -> Pro 200）
		{model.ProviderOpenAI, "plus", "codex-plus", true},
		{model.ProviderOpenAI, "team", "codex-business-standard", true},
		{model.ProviderOpenAI, "business_standard", "codex-business-standard", true},
		{model.ProviderOpenAI, "prolite", "codex-pro-100", true},
		{model.ProviderOpenAI, "pro_5x", "codex-pro-100", true},
		{model.ProviderOpenAI, "pro_100", "codex-pro-100", true},
		{model.ProviderOpenAI, "business_premium", "codex-business-premium", true},
		{model.ProviderOpenAI, "pro_20x", "codex-pro-200", true},
		{model.ProviderOpenAI, "pro_200", "codex-pro-200", true},
		{model.ProviderOpenAI, "pro_500", "codex-pro-500", true},
		{model.ProviderOpenAI, "pro", "", false},      // 无法区分 Pro 100 / 200 / 500
		{model.ProviderOpenAI, "business", "", false}, // 无法区分 Standard / Premium
		{model.ProviderOpenAI, "free", "", false},

		// 无 provider 时不猜测
		{"", "Google AI Pro", "", false},
		{"", "pro", "", false},
	}

	for _, tc := range inferCases {
		got, ok := InferQuotaTier(tc.provider, tc.observed)
		if ok != tc.wantOK || got != tc.wantTier {
			t.Errorf("InferQuotaTier(%q, %q) = (%q, %v), want (%q, %v)",
				tc.provider, tc.observed, got, ok, tc.wantTier, tc.wantOK)
		}
	}

	// 手动设置优先于观测值
	tier, src := ResolveQuotaTier(model.ProviderGoogle, "antigravity-ultra-20x", "Google AI Ultra")
	if tier != "antigravity-ultra-20x" || src != "manual" {
		t.Errorf("manual override failed: got (%q, %q)", tier, src)
	}
	tier, src = ResolveQuotaTier(model.ProviderAnthropic, "claude-ultra", "max_5x")
	if tier != "claude-ultra" || src != "manual" {
		t.Errorf("claude manual override failed: got (%q, %q)", tier, src)
	}
	// 跨厂商手动设置不生效
	if ValidQuotaTierForProvider(model.ProviderAnthropic, "antigravity-pro") {
		t.Errorf("antigravity-pro must not be valid for anthropic")
	}
	if ValidQuotaTierForProvider(model.ProviderOpenAI, "claude-pro") {
		t.Errorf("claude-pro must not be valid for openai")
	}
	if ValidQuotaTierForProvider(model.ProviderGoogle, "codex-plus") {
		t.Errorf("codex-plus must not be valid for google")
	}
}
