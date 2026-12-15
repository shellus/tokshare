package pricing

import (
	"math"
	"testing"
	"time"

	"tokshare/internal/model"
)

func almostEqual(a, b, eps float64) bool {
	return math.Abs(a-b) <= eps
}

func TestNormalizeModel(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"Gemini 4 Neon (High)", "gemini-4-neon"},
		{"Gemini 4 Argon (Medium)", "gemini-4-argon"},
		{"Gemini 4 Carbon (Xhigh)", "gemini-4-carbon"},
		{"gemini-4-hydrogen-tiered-high", "gemini-4-hydrogen"},
		{"gemini-4-hydrogen-tiered-xhigh", "gemini-4-hydrogen"},
		{"gemini-3.1-pro-high", "gemini-3.1-pro"},
		{"gemini-3.1-pro-preview", "gemini-3.1-pro"},
		{"gemini-2.5-pro-preview-06-05", "gemini-2.5-pro"},
		{"gemini-2.5-flash-lite-preview-06-17", "gemini-2.5-flash-lite"},
		{"models/gemini-3-flash-preview", "gemini-3-flash"},
		{"publishers/google/models/gemini-2.5-flash", "gemini-2.5-flash"},
		{"Claude Opus 4.6 (Thinking)", "claude-opus-4-6"},
		{"Claude Sonnet 5.5 (High)", "claude-sonnet-5-5"},
		{"claude-opus-4-6-thinking-high", "claude-opus-4-6"},
		{"CLAUDE_4_5_SONNET_THINKING", "claude-sonnet-4-5"},
		{"claude-sonnet-4-5-20250929", "claude-sonnet-4-5"},
		{"claude-sonnet-4-5@20250929", "claude-sonnet-4-5"},
		{"global.anthropic.claude-fable-5-2", "claude-fable-5-2"},
		{"anthropic.claude-opus-5-5", "claude-opus-5-5"},
		{"claude-haiku-5-5", "claude-haiku-5-5"},
		{"gpt-5.4-2026-03-05", "gpt-5.4"},
		{"gpt-5.3-codex", "gpt-5.3-codex"},
		{"gpt-4.1-mini-2025-04-14", "gpt-4.1-mini"},
		{"gpt-4.1-nano-2025-04-14", "gpt-4.1-nano"},
		{"o3-2025-04-16", "o3"},
		{"o4-mini-2025-04-16", "o4-mini"},
		{"gpt-6.2-astra", "gpt-6.2-astra"},
		{"openai/gpt-5-mini", "gpt-5-mini"},
		{"", ""},
		{"   ", ""},
	}
	for _, tc := range cases {
		if got := NormalizeModel(tc.raw); got != tc.want {
			t.Errorf("NormalizeModel(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestBuiltinMetadataComplete(t *testing.T) {
	entries := BuiltinEntries()
	if len(entries) == 0 {
		t.Fatal("BuiltinEntries 为空")
	}
	for _, e := range entries {
		if e.Model == "" {
			t.Errorf("存在空模型名的内置价格条目")
		}
		if e.Scope != ScopeBuiltin {
			t.Errorf("%s: Scope = %q, want %q", e.Model, e.Scope, ScopeBuiltin)
		}
		if e.SourceURL == "" {
			t.Errorf("%s: 缺少 SourceURL", e.Model)
		}
		if e.EffectiveFrom <= 0 {
			t.Errorf("%s: 缺少 EffectiveFrom", e.Model)
		}
		if e.Provider == "" {
			t.Errorf("%s: 缺少 Provider", e.Model)
		}
		if e.Rates.Input < 0 || e.Rates.Output < 0 || e.Rates.CacheRead < 0 || e.Rates.CacheWrite5m < 0 || e.Rates.CacheWrite1h < 0 {
			t.Errorf("%s: 存在负单价", e.Model)
		}
		if e.LongContext != nil && e.LongContext.ThresholdTokens <= 0 {
			t.Errorf("%s: LongContext 阈值必须大于 0", e.Model)
		}
	}
}

func TestCalculateAllComponentsAndReasoningNotDoubleCounted(t *testing.T) {
	cat := Default()
	at := EffectiveDate(2026, time.December, 1)
	tokens := model.Tokens{
		Input:        1_000_000, // $4.00
		CacheRead:    1_000_000, // $0.20
		CacheWrite5m: 1_000_000, // $5.00
		CacheWrite1h: 1_000_000, // $8.00
		Output:       1_000_000, // $20.00
		Reasoning:    500_000,   // 已含于 Output，不单独计价
	}
	res := cat.Calculate("Claude Opus 5.5 (Thinking)", at, tokens)
	if !res.Priced {
		t.Fatal("预期已定价")
	}
	if res.BeforeEarliest {
		t.Error("不应标记 BeforeEarliest")
	}
	if res.LongContext {
		t.Error("不应触发 LongContext")
	}
	want := 4.0 + 0.20 + 5.0 + 8.0 + 20.0
	if !almostEqual(res.USD, want, 1e-9) {
		t.Errorf("USD = %.6f, want %.6f", res.USD, want)
	}
}

func TestLongContextTiers(t *testing.T) {
	cat := Default()
	at := EffectiveDate(2026, time.December, 1)

	// 1. Anthropic Haiku 5.5：阈值 100,000（按输入总分量，含缓存读/写）
	haikuShort := cat.Calculate("claude-haiku-5-5", at, model.Tokens{
		Input:     50_000,
		CacheRead: 50_000, // 总输入 = 100,000（不超过阈值）
		Output:    100_000,
	})
	if haikuShort.LongContext {
		t.Error("Haiku 5.5 恰好 100,000 不应触发长上下文")
	}
	wantShort := (50_000*0.10 + 50_000*0.01 + 100_000*0.50) / 1e6
	if !almostEqual(haikuShort.USD, wantShort, 1e-9) {
		t.Errorf("Haiku short USD = %.6f, want %.6f", haikuShort.USD, wantShort)
	}

	haikuLong := cat.Calculate("claude-haiku-5-5", at, model.Tokens{
		Input:        50_000,
		CacheRead:    50_000,
		CacheWrite5m: 1, // 总输入 = 100,001 > 100,000
		Output:       100_000,
	})
	if !haikuLong.LongContext {
		t.Error("Haiku 5.5 超过 100,000 应触发长上下文")
	}
	wantLong := (50_000*0.50 + 50_000*0.05 + 1*0.625 + 100_000*2.50) / 1e6
	if !almostEqual(haikuLong.USD, wantLong, 1e-9) {
		t.Errorf("Haiku long USD = %.6f, want %.6f", haikuLong.USD, wantLong)
	}

	// 2. Google Gemini 3.1 Pro：阈值 200,000
	gemLong := cat.Calculate("gemini-3.1-pro-high", at, model.Tokens{
		Input:     150_000,
		CacheRead: 60_000, // 210,000 > 200,000
		Output:    10_000,
	})
	if !gemLong.LongContext {
		t.Error("Gemini 3.1 Pro > 200k 应触发长上下文")
	}
	wantGem := (150_000*4.00 + 60_000*0.40 + 10_000*18.00) / 1e6
	if !almostEqual(gemLong.USD, wantGem, 1e-9) {
		t.Errorf("Gemini 3.1 Pro long USD = %.6f, want %.6f", gemLong.USD, wantGem)
	}

	// 3. OpenAI GPT-5.4：阈值 272,000
	gptLong := cat.Calculate("gpt-5.4-2026-03-05", at, model.Tokens{
		Input:  300_000,
		Output: 20_000,
	})
	if !gptLong.LongContext {
		t.Error("GPT-5.4 > 272k 应触发长上下文")
	}
	wantGPT := (300_000*5.00 + 20_000*22.50) / 1e6
	if !almostEqual(gptLong.USD, wantGPT, 1e-9) {
		t.Errorf("GPT-5.4 long USD = %.6f, want %.6f", gptLong.USD, wantGPT)
	}
}

func TestEffectiveDateSelectionAndBeforeEarliest(t *testing.T) {
	cat := Default()
	tokens := model.Tokens{Input: 1_000_000}

	// gemini-4-carbon：2026-09-01 推广价 $2，2026-12-01 标准价 $4
	rEarly := cat.Calculate("gemini-4-carbon", EffectiveDate(2026, time.August, 1), tokens)
	if !rEarly.Priced || !rEarly.BeforeEarliest {
		t.Fatalf("早于最早生效日应按最早价并标 BeforeEarliest=true，got %+v", rEarly)
	}
	if !almostEqual(rEarly.USD, 2.0, 1e-9) {
		t.Errorf("BeforeEarliest USD = %.4f, want 2.0", rEarly.USD)
	}

	rPromo := cat.Calculate("gemini-4-carbon", EffectiveDate(2026, time.November, 15), tokens)
	if !rPromo.Priced || rPromo.BeforeEarliest {
		t.Fatalf("推广期内不应标 BeforeEarliest，got %+v", rPromo)
	}
	if !almostEqual(rPromo.USD, 2.0, 1e-9) {
		t.Errorf("Promo USD = %.4f, want 2.0", rPromo.USD)
	}

	rStd := cat.Calculate("gemini-4-carbon", EffectiveDate(2026, time.December, 1), tokens)
	if !rStd.Priced || rStd.BeforeEarliest {
		t.Fatalf("标准生效日不应标 BeforeEarliest，got %+v", rStd)
	}
	if !almostEqual(rStd.USD, 4.0, 1e-9) {
		t.Errorf("Standard USD = %.4f, want 4.0", rStd.USD)
	}
}

func TestSiteOverrideAndWildcardAndUnpriced(t *testing.T) {
	cat := New([]Entry{
		{
			Model:         "claude-sonnet-5-5",
			Scope:         ScopeSite,
			EffectiveFrom: EffectiveDate(2026, time.November, 1),
			Rates:         Rates{Input: 3.5, CacheRead: 0.35, CacheWrite5m: 4.0, CacheWrite1h: 7.0, Output: 18.0},
			Note:          "站点自定义价",
		},
		{
			Model:         "custom-local-*",
			Scope:         ScopeSite,
			EffectiveFrom: EffectiveDate(2026, time.October, 1),
			Rates:         Rates{Input: 0.5, CacheRead: 0.05, CacheWrite5m: 0.5, CacheWrite1h: 0.5, Output: 1.5},
		},
	})
	tokens := model.Tokens{Input: 1_000_000, Output: 1_000_000}

	// 覆盖生效前走内置价（$2 + $10 = $12）
	before := cat.Calculate("claude-sonnet-5-5", EffectiveDate(2026, time.October, 15), tokens)
	if !almostEqual(before.USD, 12.0, 1e-9) || before.Entry.Scope != ScopeBuiltin {
		t.Errorf("覆盖生效前应走内置价，got USD=%.4f scope=%s", before.USD, before.Entry.Scope)
	}

	// 覆盖生效后走站点价（$3.5 + $18 = $21.5）
	after := cat.Calculate("Claude Sonnet 5.5 (High)", EffectiveDate(2026, time.December, 1), tokens)
	if !almostEqual(after.USD, 21.5, 1e-9) || after.Entry.Scope != ScopeSite {
		t.Errorf("覆盖生效后应走站点价，got USD=%.4f scope=%s", after.USD, after.Entry.Scope)
	}

	// 通配模式匹配
	wild := cat.Calculate("custom-local-v2", EffectiveDate(2026, time.December, 1), tokens)
	if !wild.Priced || !almostEqual(wild.USD, 2.0, 1e-9) {
		t.Errorf("通配模式未命中，got %+v", wild)
	}

	// 查不到返回未定价
	unknown := cat.Calculate("mystery-model-999", EffectiveDate(2026, time.December, 1), tokens)
	if unknown.Priced || unknown.USD != 0 || unknown.UnpricedLabel != UnpricedLabel {
		t.Errorf("未知模型应返回未定价，got %+v", unknown)
	}

	// 同作用域同生效日时，精确原始模型名优先于归一模型名
	catExact := New([]Entry{
		{
			Model:         "claude-opus-5-5",
			Scope:         ScopeSite,
			EffectiveFrom: EffectiveDate(2026, time.December, 1),
			Rates:         Rates{Input: 4.0, Output: 20.0},
		},
		{
			Model:         "claude-opus-5-5-thinking",
			Scope:         ScopeSite,
			EffectiveFrom: EffectiveDate(2026, time.December, 1),
			Rates:         Rates{Input: 6.0, Output: 30.0},
		},
	})
	exactRes := catExact.Calculate("claude-opus-5-5-thinking", EffectiveDate(2026, time.December, 2), model.Tokens{Input: 1_000_000})
	if !almostEqual(exactRes.USD, 6.0, 1e-9) {
		t.Errorf("精确原始名应优先于归一名，got USD=%.4f want 6.0", exactRes.USD)
	}
}

func TestCodexModelRates(t *testing.T) {
	c := Default()
	for _, tc := range []struct {
		day, hour int
		want      float64
	}{{14, 0, .753}, {14, 1, 1.506}, {14, 4, .753}, {14, 6, 1.506}, {14, 10, .753}, {12, 6, .753}} {
		at := time.Date(2026, 12, tc.day, tc.hour, 0, 0, 0, time.UTC).UnixMilli()
		r := c.Calculate("deepseek-flash", at, model.Tokens{Input: 1000000, CacheRead: 1000000, Output: 1000000})
		if !almostEqual(r.USD, tc.want, 1e-9) {
			t.Errorf("%+v got %v", tc, r.USD)
		}
	}
	for n, want := range map[int64]float64{272000: 2.176, 272001: 4.352016} {
		if got := c.Calculate("gpt-6.3-astra", EffectiveDate(2026, 12, 15), model.Tokens{Input: n}).USD; !almostEqual(got, want, 1e-9) {
			t.Errorf("%d got %v", n, got)
		}
	}
}
