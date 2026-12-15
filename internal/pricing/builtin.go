package pricing

import (
	"time"

	"tokshare/internal/model"
)

const (
	sourceAnthropic = "https://platform.claude.com/docs/en/about-claude/pricing"
	sourceOpenAI    = "https://developers.openai.com/api/docs/pricing"
	sourceGoogle    = "https://ai.google.dev/gemini-api/docs/pricing"
)

// BuiltinEntries 返回内置官方 API 列表价的拷贝。
func BuiltinEntries() []Entry {
	out := make([]Entry, len(builtinEntries))
	for i, e := range builtinEntries {
		out[i] = cloneEntry(e)
	}
	return out
}

// builtinEntries 采用各厂商官方 Standard 列表价（USD / 1M tokens）。
var builtinEntries = []Entry{
	{
		Model: "deepseek-flash", Provider: "deepseek", Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.December, 1),
		Rates:         Rates{Input: 0.15, CacheRead: 0.003, Output: 0.60},
		SourceURL:     "https://api-docs.deepseek.com/quick_start/pricing/",
		Note:          "表列谷价。周一至周五 UTC 01–04、06–10 按双倍峰价估算，未扣除中国法定节假日。",
	},
	// =========================================================================
	// Anthropic Claude API
	// 来源: https://platform.claude.com/docs/en/about-claude/pricing
	// =========================================================================
	{
		Model: "claude-fable-5-2", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.November, 1),
		Rates:         Rates{Input: 8, CacheRead: 0.20, CacheWrite5m: 10, CacheWrite1h: 16, Output: 40},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-mythos-5-2", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.November, 1),
		Rates:         Rates{Input: 8, CacheRead: 0.20, CacheWrite5m: 10, CacheWrite1h: 16, Output: 40},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-fable-5-1", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.September, 1),
		Rates:         Rates{Input: 10, CacheRead: 0.25, CacheWrite5m: 12.50, CacheWrite1h: 20, Output: 50},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-mythos-5-1", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.September, 1),
		Rates:         Rates{Input: 10, CacheRead: 0.25, CacheWrite5m: 12.50, CacheWrite1h: 20, Output: 50},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-fable-5", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.July, 1),
		Rates:         Rates{Input: 10, CacheRead: 1.00, CacheWrite5m: 12.50, CacheWrite1h: 20, Output: 50},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-mythos-5", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.July, 1),
		Rates:         Rates{Input: 10, CacheRead: 1.00, CacheWrite5m: 12.50, CacheWrite1h: 20, Output: 50},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-opus-5-5", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.September, 22),
		Rates:         Rates{Input: 4, CacheRead: 0.20, CacheWrite5m: 5, CacheWrite1h: 8, Output: 20},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-opus-5", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.June, 1),
		Rates:         Rates{Input: 5, CacheRead: 0.50, CacheWrite5m: 6.25, CacheWrite1h: 10, Output: 25},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-opus-4-8", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.May, 1),
		Rates:         Rates{Input: 5, CacheRead: 0.50, CacheWrite5m: 6.25, CacheWrite1h: 10, Output: 25},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-opus-4-7", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.April, 1),
		Rates:         Rates{Input: 5, CacheRead: 0.50, CacheWrite5m: 6.25, CacheWrite1h: 10, Output: 25},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-opus-4-6", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.February, 5),
		Rates:         Rates{Input: 5, CacheRead: 0.50, CacheWrite5m: 6.25, CacheWrite1h: 10, Output: 25},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-opus-4-5", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.November, 24),
		Rates:         Rates{Input: 5, CacheRead: 0.50, CacheWrite5m: 6.25, CacheWrite1h: 10, Output: 25},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-opus-4-1", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.August, 5),
		Rates:         Rates{Input: 15, CacheRead: 1.50, CacheWrite5m: 18.75, CacheWrite1h: 30, Output: 75},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-opus-4", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.May, 22),
		Rates:         Rates{Input: 15, CacheRead: 1.50, CacheWrite5m: 18.75, CacheWrite1h: 30, Output: 75},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-sonnet-5-5", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.September, 28),
		Rates:         Rates{Input: 2, CacheRead: 0.10, CacheWrite5m: 2.50, CacheWrite1h: 4, Output: 10},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-sonnet-5", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.June, 1),
		Rates:         Rates{Input: 2, CacheRead: 0.20, CacheWrite5m: 2.50, CacheWrite1h: 4, Output: 10},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-sonnet-4-6", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.February, 17),
		Rates:         Rates{Input: 3, CacheRead: 0.30, CacheWrite5m: 3.75, CacheWrite1h: 6, Output: 15},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-sonnet-4-5", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.September, 29),
		Rates:         Rates{Input: 3, CacheRead: 0.30, CacheWrite5m: 3.75, CacheWrite1h: 6, Output: 15},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-sonnet-4", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.May, 22),
		Rates:         Rates{Input: 3, CacheRead: 0.30, CacheWrite5m: 3.75, CacheWrite1h: 6, Output: 15},
		SourceURL:     sourceAnthropic,
	},
	{
		Model: "claude-haiku-5-5", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.October, 7),
		Rates:         Rates{Input: 0.10, CacheRead: 0.01, CacheWrite5m: 0.125, CacheWrite1h: 0.20, Output: 0.50},
		LongContext: &LongContextTier{
			ThresholdTokens: 100_000,
			Rates:           Rates{Input: 0.50, CacheRead: 0.05, CacheWrite5m: 0.625, CacheWrite1h: 1.00, Output: 2.50},
		},
		SourceURL: sourceAnthropic,
	},
	{
		Model: "claude-haiku-4-5", Provider: model.ProviderAnthropic, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.October, 15),
		Rates:         Rates{Input: 1, CacheRead: 0.10, CacheWrite5m: 1.25, CacheWrite1h: 2, Output: 5},
		SourceURL:     sourceAnthropic,
	},

	// =========================================================================
	// OpenAI API (Standard Tier)
	// 来源: https://developers.openai.com/api/docs/pricing
	// 说明: GPT-5.6/6.x 的 30m/12h 缓存写对应 CacheWrite5m/CacheWrite1h；
	//       长上下文阈值为 >272,000 input tokens。
	// =========================================================================
	{
		Model: "gpt-6.3-astra", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.December, 1),
		Rates:         Rates{Input: 8.00, CacheRead: 0.40, CacheWrite5m: 10.00, CacheWrite1h: 20.00, Output: 40.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 16.00, CacheRead: 0.80, CacheWrite5m: 20.00, CacheWrite1h: 40.00, Output: 60.00},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-6.2-astra", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.November, 1),
		Rates:         Rates{Input: 8.00, CacheRead: 0.40, CacheWrite5m: 10.00, CacheWrite1h: 20.00, Output: 40.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 16.00, CacheRead: 0.80, CacheWrite5m: 20.00, CacheWrite1h: 40.00, Output: 60.00},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-6.2-sol", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.November, 1),
		Rates:         Rates{Input: 2.00, CacheRead: 0.10, CacheWrite5m: 2.50, CacheWrite1h: 5.00, Output: 10.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 4.00, CacheRead: 0.20, CacheWrite5m: 5.00, CacheWrite1h: 10.00, Output: 15.00},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-6-astra", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.August, 1),
		Rates:         Rates{Input: 10.00, CacheRead: 1.00, CacheWrite5m: 12.50, CacheWrite1h: 25.00, Output: 50.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 20.00, CacheRead: 2.00, CacheWrite5m: 25.00, CacheWrite1h: 50.00, Output: 75.00},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-6.1-sol", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.September, 1),
		Rates:         Rates{Input: 2.00, CacheRead: 0.10, CacheWrite5m: 2.50, CacheWrite1h: 5.00, Output: 10.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 4.00, CacheRead: 0.20, CacheWrite5m: 5.00, CacheWrite1h: 10.00, Output: 15.00},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-6.1-terra", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.September, 1),
		Rates:         Rates{Input: 1.00, CacheRead: 0.05, CacheWrite5m: 1.25, CacheWrite1h: 2.50, Output: 5.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 2.00, CacheRead: 0.10, CacheWrite5m: 2.50, CacheWrite1h: 5.00, Output: 7.50},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-6-luna", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.August, 1),
		Rates:         Rates{Input: 0.10, CacheRead: 0.01, CacheWrite5m: 0.125, CacheWrite1h: 0.25, Output: 0.50},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 0.20, CacheRead: 0.02, CacheWrite5m: 0.25, CacheWrite1h: 0.50, Output: 0.75},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-6-sol", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.August, 1),
		Rates:         Rates{Input: 2.00, CacheRead: 0.20, CacheWrite5m: 2.50, CacheWrite1h: 5.00, Output: 10.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 4.00, CacheRead: 0.40, CacheWrite5m: 5.00, CacheWrite1h: 10.00, Output: 15.00},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-5.6-sol", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.June, 1),
		Rates:         Rates{Input: 4.00, CacheRead: 0.40, CacheWrite5m: 5.00, CacheWrite1h: 10.00, Output: 20.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 8.00, CacheRead: 0.80, CacheWrite5m: 10.00, CacheWrite1h: 20.00, Output: 30.00},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-5.6-terra", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.June, 1),
		Rates:         Rates{Input: 2.00, CacheRead: 0.20, CacheWrite5m: 2.50, CacheWrite1h: 5.00, Output: 12.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 4.00, CacheRead: 0.40, CacheWrite5m: 5.00, CacheWrite1h: 10.00, Output: 18.00},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-5.6-luna", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.June, 1),
		Rates:         Rates{Input: 0.20, CacheRead: 0.02, CacheWrite5m: 0.25, CacheWrite1h: 0.50, Output: 1.20},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 0.40, CacheRead: 0.04, CacheWrite5m: 0.50, CacheWrite1h: 1.00, Output: 1.80},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-5.5", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.April, 1),
		Rates:         Rates{Input: 5.00, CacheRead: 0.50, CacheWrite5m: 5.00, CacheWrite1h: 5.00, Output: 30.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 10.00, CacheRead: 1.00, CacheWrite5m: 10.00, CacheWrite1h: 10.00, Output: 45.00},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-5.5-pro", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.April, 1),
		Rates:         Rates{Input: 30.00, CacheRead: 30.00, CacheWrite5m: 30.00, CacheWrite1h: 30.00, Output: 180.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 60.00, CacheRead: 60.00, CacheWrite5m: 60.00, CacheWrite1h: 60.00, Output: 270.00},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-5.4", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.March, 5),
		Rates:         Rates{Input: 2.50, CacheRead: 0.25, CacheWrite5m: 2.50, CacheWrite1h: 2.50, Output: 15.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 5.00, CacheRead: 0.50, CacheWrite5m: 5.00, CacheWrite1h: 5.00, Output: 22.50},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-5.4-pro", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.March, 5),
		Rates:         Rates{Input: 30.00, CacheRead: 30.00, CacheWrite5m: 30.00, CacheWrite1h: 30.00, Output: 180.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 272_000,
			Rates:           Rates{Input: 60.00, CacheRead: 60.00, CacheWrite5m: 60.00, CacheWrite1h: 60.00, Output: 270.00},
		},
		SourceURL: sourceOpenAI,
	},
	{
		Model: "gpt-5.4-mini", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.March, 17),
		Rates:         Rates{Input: 0.75, CacheRead: 0.075, CacheWrite5m: 0.75, CacheWrite1h: 0.75, Output: 4.50},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5.4-nano", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.March, 17),
		Rates:         Rates{Input: 0.20, CacheRead: 0.02, CacheWrite5m: 0.20, CacheWrite1h: 0.20, Output: 1.25},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5.3-codex", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.February, 5),
		Rates:         Rates{Input: 1.75, CacheRead: 0.175, CacheWrite5m: 1.75, CacheWrite1h: 1.75, Output: 14.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5.2", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.December, 11),
		Rates:         Rates{Input: 1.75, CacheRead: 0.175, CacheWrite5m: 1.75, CacheWrite1h: 1.75, Output: 14.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5.2-codex", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.December, 18),
		Rates:         Rates{Input: 1.75, CacheRead: 0.175, CacheWrite5m: 1.75, CacheWrite1h: 1.75, Output: 14.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5.2-pro", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.December, 11),
		Rates:         Rates{Input: 21.00, CacheRead: 21.00, CacheWrite5m: 21.00, CacheWrite1h: 21.00, Output: 168.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5.1", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.November, 13),
		Rates:         Rates{Input: 1.25, CacheRead: 0.125, CacheWrite5m: 1.25, CacheWrite1h: 1.25, Output: 10.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5.1-codex", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.November, 13),
		Rates:         Rates{Input: 1.25, CacheRead: 0.125, CacheWrite5m: 1.25, CacheWrite1h: 1.25, Output: 10.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.August, 7),
		Rates:         Rates{Input: 1.25, CacheRead: 0.125, CacheWrite5m: 1.25, CacheWrite1h: 1.25, Output: 10.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5-codex", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.September, 15),
		Rates:         Rates{Input: 1.25, CacheRead: 0.125, CacheWrite5m: 1.25, CacheWrite1h: 1.25, Output: 10.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5-mini", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.August, 7),
		Rates:         Rates{Input: 0.25, CacheRead: 0.025, CacheWrite5m: 0.25, CacheWrite1h: 0.25, Output: 2.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5-nano", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.August, 7),
		Rates:         Rates{Input: 0.05, CacheRead: 0.005, CacheWrite5m: 0.05, CacheWrite1h: 0.05, Output: 0.40},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-5-pro", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.October, 6),
		Rates:         Rates{Input: 15.00, CacheRead: 15.00, CacheWrite5m: 15.00, CacheWrite1h: 15.00, Output: 120.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-4.1", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.April, 14),
		Rates:         Rates{Input: 2.00, CacheRead: 0.50, CacheWrite5m: 2.00, CacheWrite1h: 2.00, Output: 8.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-4.1-mini", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.April, 14),
		Rates:         Rates{Input: 0.40, CacheRead: 0.10, CacheWrite5m: 0.40, CacheWrite1h: 0.40, Output: 1.60},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-4.1-nano", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.April, 14),
		Rates:         Rates{Input: 0.10, CacheRead: 0.025, CacheWrite5m: 0.10, CacheWrite1h: 0.10, Output: 0.40},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-4o", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2024, time.August, 6),
		Rates:         Rates{Input: 2.50, CacheRead: 1.25, CacheWrite5m: 2.50, CacheWrite1h: 2.50, Output: 10.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "gpt-4o-mini", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2024, time.July, 18),
		Rates:         Rates{Input: 0.15, CacheRead: 0.075, CacheWrite5m: 0.15, CacheWrite1h: 0.15, Output: 0.60},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "o3", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.June, 10),
		Rates:         Rates{Input: 2.00, CacheRead: 0.50, CacheWrite5m: 2.00, CacheWrite1h: 2.00, Output: 8.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "o3-pro", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.June, 10),
		Rates:         Rates{Input: 20.00, CacheRead: 20.00, CacheWrite5m: 20.00, CacheWrite1h: 20.00, Output: 80.00},
		SourceURL:     sourceOpenAI,
	},
	{
		Model: "o4-mini", Provider: model.ProviderOpenAI, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.April, 16),
		Rates:         Rates{Input: 1.10, CacheRead: 0.275, CacheWrite5m: 1.10, CacheWrite1h: 1.10, Output: 4.40},
		SourceURL:     sourceOpenAI,
	},

	// =========================================================================
	// Google Gemini API (Paid Tier Standard)
	// 来源: https://ai.google.dev/gemini-api/docs/pricing
	// =========================================================================
	{
		Model: "gemini-4-carbon", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.September, 1),
		Rates:         Rates{Input: 2.00, CacheRead: 0.10, CacheWrite5m: 2.00, CacheWrite1h: 2.00, Output: 10.00},
		SourceURL:     sourceGoogle,
		Note:          "推广期价格（至 2026-11-30）",
	},
	{
		Model: "gemini-4-carbon", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.December, 1),
		Rates:         Rates{Input: 4.00, CacheRead: 0.20, CacheWrite5m: 4.00, CacheWrite1h: 4.00, Output: 20.00},
		SourceURL:     sourceGoogle,
	},
	{
		Model: "gemini-4-argon", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.September, 1),
		Rates:         Rates{Input: 2.00, CacheRead: 0.10, CacheWrite5m: 2.00, CacheWrite1h: 2.00, Output: 10.00},
		SourceURL:     sourceGoogle,
		Note:          "推广期价格（至 2026-11-30）",
	},
	{
		Model: "gemini-4-argon", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.December, 1),
		Rates:         Rates{Input: 4.00, CacheRead: 0.20, CacheWrite5m: 4.00, CacheWrite1h: 4.00, Output: 20.00},
		SourceURL:     sourceGoogle,
	},
	{
		Model: "gemini-4-neon", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.September, 1),
		Rates:         Rates{Input: 3.00, CacheRead: 0.15, CacheWrite5m: 3.00, CacheWrite1h: 3.00, Output: 15.00},
		SourceURL:     sourceGoogle,
	},
	{
		Model: "gemini-4-hydrogen", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.September, 1),
		Rates:         Rates{Input: 1.50, CacheRead: 0.075, CacheWrite5m: 1.50, CacheWrite1h: 1.50, Output: 7.50},
		SourceURL:     sourceGoogle,
	},
	{
		Model: "gemini-3.8-flash", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.October, 1),
		Rates:         Rates{Input: 0.75, CacheRead: 0.075, CacheWrite5m: 0.75, CacheWrite1h: 0.75, Output: 3.75},
		SourceURL:     sourceGoogle,
		Note:          "推广期价格（至 2026-12-31）",
	},
	{
		Model: "gemini-3.8-flash", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2027, time.January, 1),
		Rates:         Rates{Input: 1.50, CacheRead: 0.15, CacheWrite5m: 1.50, CacheWrite1h: 1.50, Output: 7.50},
		SourceURL:     sourceGoogle,
	},
	{
		Model: "gemini-3.5-flash", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.July, 1),
		Rates:         Rates{Input: 1.50, CacheRead: 0.15, CacheWrite5m: 1.50, CacheWrite1h: 1.50, Output: 9.00},
		SourceURL:     sourceGoogle,
	},
	{
		Model: "gemini-3.5-flash-lite", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.July, 1),
		Rates:         Rates{Input: 0.30, CacheRead: 0.03, CacheWrite5m: 0.30, CacheWrite1h: 0.30, Output: 2.50},
		SourceURL:     sourceGoogle,
	},
	{
		Model: "gemini-3.1-pro", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.February, 19),
		Rates:         Rates{Input: 2.00, CacheRead: 0.20, CacheWrite5m: 2.00, CacheWrite1h: 2.00, Output: 12.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 200_000,
			Rates:           Rates{Input: 4.00, CacheRead: 0.40, CacheWrite5m: 4.00, CacheWrite1h: 4.00, Output: 18.00},
		},
		SourceURL: sourceGoogle,
	},
	{
		Model: "gemini-3.1-flash-lite", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2026, time.March, 3),
		Rates:         Rates{Input: 0.25, CacheRead: 0.025, CacheWrite5m: 0.25, CacheWrite1h: 0.25, Output: 1.50},
		SourceURL:     sourceGoogle,
	},
	{
		Model: "gemini-3-pro", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.November, 18),
		Rates:         Rates{Input: 2.00, CacheRead: 0.20, CacheWrite5m: 2.00, CacheWrite1h: 2.00, Output: 12.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 200_000,
			Rates:           Rates{Input: 4.00, CacheRead: 0.40, CacheWrite5m: 4.00, CacheWrite1h: 4.00, Output: 18.00},
		},
		SourceURL: sourceGoogle,
	},
	{
		Model: "gemini-3-flash", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.December, 17),
		Rates:         Rates{Input: 0.50, CacheRead: 0.05, CacheWrite5m: 0.50, CacheWrite1h: 0.50, Output: 3.00},
		SourceURL:     sourceGoogle,
	},
	{
		Model: "gemini-2.5-pro", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.June, 17),
		Rates:         Rates{Input: 1.25, CacheRead: 0.125, CacheWrite5m: 1.25, CacheWrite1h: 1.25, Output: 10.00},
		LongContext: &LongContextTier{
			ThresholdTokens: 200_000,
			Rates:           Rates{Input: 2.50, CacheRead: 0.25, CacheWrite5m: 2.50, CacheWrite1h: 2.50, Output: 15.00},
		},
		SourceURL: sourceGoogle,
	},
	{
		Model: "gemini-2.5-flash", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.June, 17),
		Rates:         Rates{Input: 0.30, CacheRead: 0.03, CacheWrite5m: 0.30, CacheWrite1h: 0.30, Output: 2.50},
		SourceURL:     sourceGoogle,
	},
	{
		Model: "gemini-2.5-flash-lite", Provider: model.ProviderGoogle, Scope: ScopeBuiltin,
		EffectiveFrom: EffectiveDate(2025, time.July, 22),
		Rates:         Rates{Input: 0.10, CacheRead: 0.01, CacheWrite5m: 0.10, CacheWrite1h: 0.10, Output: 0.40},
		SourceURL:     sourceGoogle,
	},
}
