package cycles

import (
	"math"
	"testing"
	"time"

	"tokshare/internal/model"
)

func TestComputeQuotaValueBoundaries(t *testing.T) {
	t.Run("no_tier_and_ambiguous_ultra_return_nil", func(t *testing.T) {
		tid, _, _, qv := ComputeQuotaValue(model.ProviderGoogle, "gemini-weekly", "", "", 0.50, 400)
		if tid != "" || qv != nil {
			t.Fatalf("unset tier should return nil QuotaValue, got tid=%q qv=%+v", tid, qv)
		}
		tid, _, _, qv = ComputeQuotaValue(model.ProviderGoogle, "gemini-weekly", "", "Google AI Ultra", 0.50, 400)
		if tid != "" || qv != nil {
			t.Fatalf("ambiguous Google AI Ultra should not guess tier, got tid=%q qv=%+v", tid, qv)
		}
		tid, _, _, qv = ComputeQuotaValue(model.ProviderGoogle, "gemini-weekly", "", "Pro", 0.50, 400)
		if tid != "" || qv != nil {
			t.Fatalf("ambiguous bare Google Pro (App/family member) should not guess tier, got tid=%q qv=%+v", tid, qv)
		}
		// 同理，OpenAI 仅观测到 "pro" / "business"、Anthropic 仅观测到 "team" 均不猜测
		tid, _, _, qv = ComputeQuotaValue(model.ProviderOpenAI, "codex-weekly", "", "pro", 0.50, 100)
		if tid != "" || qv != nil {
			t.Fatalf("ambiguous OpenAI pro should not guess tier, got tid=%q qv=%+v", tid, qv)
		}
		tid, _, _, qv = ComputeQuotaValue(model.ProviderOpenAI, "codex-weekly", "", "business", 0.50, 100)
		if tid != "" || qv != nil {
			t.Fatalf("ambiguous OpenAI business should not guess tier, got tid=%q qv=%+v", tid, qv)
		}
		tid, _, _, qv = ComputeQuotaValue(model.ProviderAnthropic, "seven_day", "", "team", 0.50, 100)
		if tid != "" || qv != nil {
			t.Fatalf("ambiguous Anthropic team should not guess tier, got tid=%q qv=%+v", tid, qv)
		}
	})

	t.Run("claude_and_codex_tiers_and_no_5h_pools", func(t *testing.T) {
		// Claude Pro 自动识别（不误判为 Antigravity Pro）
		tid, label, src, qv := ComputeQuotaValue(model.ProviderAnthropic, "seven_day", "", "pro", 0.50, 112.5)
		if tid != "claude-pro" || label != "Claude Pro" || src != "auto" || qv == nil {
			t.Fatalf("anthropic pro got (%q, %q, %q, %+v)", tid, label, src, qv)
		}
		if math.Abs(qv.TotalUSD-250) > 1e-9 || math.Abs(qv.UsedUSD-125) > 1e-9 {
			t.Fatalf("claude-pro seven_day unexpected totals: %.2f / %.2f", qv.UsedUSD, qv.TotalUSD)
		}
		if !qv.CoverageShown || qv.CoveragePercent == nil || math.Abs(*qv.CoveragePercent-90.0) > 1e-6 || qv.CoverageStatus != CoverageStatusNormal {
			t.Fatalf("claude-pro expected 90%% normal, got %+v", qv)
		}

		// Claude Ultra (曾用名 max_20x)：seven_day = $2,500，five_hour 无 5h 限返回 nil
		tid, _, src, qv = ComputeQuotaValue(model.ProviderAnthropic, "seven_day", "", "default_claude_max_20x", 0.40, 800)
		if tid != "claude-ultra" || src != "auto" || qv == nil || math.Abs(qv.TotalUSD-2500) > 1e-9 || math.Abs(qv.UsedUSD-1000) > 1e-9 {
			t.Fatalf("claude-ultra seven_day unexpected: tid=%q src=%q qv=%+v", tid, src, qv)
		}
		tid, _, _, qv = ComputeQuotaValue(model.ProviderAnthropic, "five_hour", "", "default_claude_max_20x", 0.40, 100)
		if tid != "claude-ultra" || qv != nil {
			t.Fatalf("claude-ultra five_hour should have no reference value, got tid=%q qv=%+v", tid, qv)
		}

		// Codex Plus：codex-5h = $8, codex-weekly = $50
		tid, _, src, qv = ComputeQuotaValue(model.ProviderOpenAI, "codex-5h", "", "plus", 0.50, 3.6)
		if tid != "codex-plus" || src != "auto" || qv == nil || math.Abs(qv.TotalUSD-8) > 1e-9 || math.Abs(qv.UsedUSD-4) > 1e-9 {
			t.Fatalf("codex-plus 5h unexpected: tid=%q src=%q qv=%+v", tid, src, qv)
		}

		// Codex Pro 100 (曾用名 prolite)：codex-weekly = $480，codex-5h 无 5h 限返回 nil
		tid, _, src, qv = ComputeQuotaValue(model.ProviderOpenAI, "codex-weekly", "", "prolite", 0.50, 120)
		if tid != "codex-pro-100" || src != "auto" || qv == nil || math.Abs(qv.TotalUSD-480) > 1e-9 || math.Abs(qv.UsedUSD-240) > 1e-9 {
			t.Fatalf("codex-pro-100 weekly unexpected: tid=%q src=%q qv=%+v", tid, src, qv)
		}
		tid, _, _, qv = ComputeQuotaValue(model.ProviderOpenAI, "codex-5h", "", "prolite", 0.50, 10)
		if tid != "codex-pro-100" || qv != nil {
			t.Fatalf("codex-pro-100 5h should have no reference value, got tid=%q qv=%+v", tid, qv)
		}
	})

	t.Run("auto_inferred_pro", func(t *testing.T) {
		tid, label, src, qv := ComputeQuotaValue(model.ProviderGoogle, "gemini-weekly", "", "Google AI Pro", 0.50, 54)
		if tid != "antigravity-pro" || label != "Google AI Pro" || src != "auto" {
			t.Fatalf("got (%q, %q, %q), want (antigravity-pro, Google AI Pro, auto)", tid, label, src)
		}
		if qv == nil {
			t.Fatalf("expected non-nil QuotaValue")
		}
		if math.Abs(qv.TotalUSD-120) > 1e-9 || math.Abs(qv.UsedUSD-60) > 1e-9 {
			t.Fatalf("unexpected totals: total=%.2f used=%.2f", qv.TotalUSD, qv.UsedUSD)
		}
		if !qv.CoverageShown || qv.CoveragePercent == nil || math.Abs(*qv.CoveragePercent-90.0) > 1e-6 {
			t.Fatalf("expected coverage 90%%, got shown=%v pct=%v", qv.CoverageShown, qv.CoveragePercent)
		}
		if qv.CoverageStatus != CoverageStatusNormal {
			t.Fatalf("expected normal coverage status, got %q", qv.CoverageStatus)
		}
	})

	t.Run("used_below_3_percent_hides_coverage", func(t *testing.T) {
		_, _, _, qv := ComputeQuotaValue(model.ProviderGoogle, "gemini-weekly", "antigravity-ultra-20x", "Google AI Ultra", 0.029, 50)
		if qv == nil {
			t.Fatalf("expected non-nil QuotaValue for manual Ultra 20x")
		}
		if qv.CoverageShown {
			t.Fatalf("expected coverage hidden when used < 3%%, got %+v", qv)
		}
		if qv.CoverageStatus != CoverageStatusUsedTooSmall {
			t.Fatalf("expected status %q, got %q", CoverageStatusUsedTooSmall, qv.CoverageStatus)
		}
		if qv.CoveragePercent != nil || qv.CoverageRatio != nil {
			t.Fatalf("expected nil coverage numbers when hidden")
		}
		// 刚好 3% 时应当显示
		_, _, _, qvAt3 := ComputeQuotaValue(model.ProviderGoogle, "gemini-weekly", "antigravity-ultra-20x", "Google AI Ultra", 0.03, 36)
		if qvAt3 == nil || !qvAt3.CoverageShown || qvAt3.CoveragePercent == nil {
			t.Fatalf("expected coverage shown at exactly 3%%, got %+v", qvAt3)
		}
		if math.Abs(*qvAt3.CoveragePercent-50.0) > 1e-6 || qvAt3.CoverageStatus != CoverageStatusLow {
			t.Fatalf("at 3%% ($72 used, $36 reported), expected 50%% low, got pct=%.2f status=%q", *qvAt3.CoveragePercent, qvAt3.CoverageStatus)
		}
	})

	t.Run("low_coverage_family_group_scenario", func(t *testing.T) {
		// 家庭组场景：Ultra 20x 周限 $2,400，已用 50% ($1,200)，tokshare 统计到 $240 => 20%（low）
		_, _, _, qv := ComputeQuotaValue(model.ProviderGoogle, "gemini-weekly", "antigravity-ultra-20x", "Google AI Ultra", 0.50, 240)
		if qv == nil || !qv.CoverageShown || qv.CoveragePercent == nil {
			t.Fatalf("expected coverage shown")
		}
		if math.Abs(*qv.CoveragePercent-20.0) > 1e-6 {
			t.Fatalf("expected 20%% coverage, got %.4f", *qv.CoveragePercent)
		}
		if qv.CoverageStatus != CoverageStatusLow {
			t.Fatalf("expected low status, got %q", qv.CoverageStatus)
		}
	})

	t.Run("coverage_over_100_percent", func(t *testing.T) {
		// 第三方模型池：Ultra 20x 3p-weekly $50，已用 50% ($25)，tokshare 统计到 $32.5 => 130%（over_100）
		_, _, _, qv := ComputeQuotaValue(model.ProviderGoogle, "3p-weekly", "antigravity-ultra-20x", "Google AI Ultra", 0.50, 32.5)
		if qv == nil || !qv.CoverageShown || qv.CoveragePercent == nil {
			t.Fatalf("expected coverage shown")
		}
		if math.Abs(*qv.CoveragePercent-130.0) > 1e-6 {
			t.Fatalf("expected 130%% coverage, got %.4f", *qv.CoveragePercent)
		}
		if qv.CoverageStatus != CoverageStatusOver100 {
			t.Fatalf("expected over_100 status, got %q", qv.CoverageStatus)
		}
	})
}

func TestComputePopulatesQuotaValueForPersonalAndFamilyGroupPool(t *testing.T) {
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	reset := base.Add(7 * 24 * time.Hour)
	now := base.Add(24 * time.Hour)

	accA := "login|google|alice-fam@example.invalid|"
	accB := "login|google|bob-fam@example.invalid|"

	in := Input{
		Now:  now.UnixMilli(),
		Mode: ModePool,
		Members: []Member{
			{UserID: "u1", Nickname: "Alice", JoinedAt: base.Add(-24 * time.Hour).UnixMilli()},
			{UserID: "u2", Nickname: "Bob", JoinedAt: base.Add(-24 * time.Hour).UnixMilli()},
		},
		Hosts: []Host{
			{HostID: "h1", UserID: "u1", Hostname: "alice-pc", LastHeartbeat: now.UnixMilli()},
			{HostID: "h2", UserID: "u2", Hostname: "bob-pc", LastHeartbeat: now.UnixMilli()},
		},
		QuotaGroups: []QuotaGroup{
			{ID: "qg-fam", Provider: model.ProviderGoogle, Name: "家庭组"},
		},
		GroupAssignments: []GroupAssignment{
			{GroupID: "qg-fam", AccountKey: accA, ValidFrom: 0},
			{GroupID: "qg-fam", AccountKey: accB, ValidFrom: 0},
		},
		// 仅 Alice 设置了 Ultra 20x，Bob 未设置；合并额度组周期应正确采用 Ultra 20x
		AccountTiers: map[string]string{
			accA: "antigravity-ultra-20x",
		},
		Observations: []SharedObservation{
			{
				Observation: model.Observation{
					AccountRef:   accB,
					QuotaPool:    "gemini-weekly",
					UsedFraction: 0.25,
					ResetAt:      reset.UnixMilli(),
					WindowMin:    10080,
					ObservedAt:   now.Add(-5 * time.Minute).UnixMilli(),
					Client:       model.ClientAntigravityCLI,
					PlanTier:     "Google AI Ultra",
				},
				UserID: "u2",
				HostID: "h2",
			},
		},
		Events: []SharedEvent{
			{
				Event: model.Event{
					EventID:       "e1",
					TS:            base.Add(2 * time.Hour).UnixMilli(),
					Client:        model.ClientAntigravityCLI,
					ParserVersion: 1,
					AccountRef:    accA,
					Confidence:    model.ConfidenceExact,
					Model:         "gemini-2.5-pro",
					// 12M output * $10/M = $120.00 (25% of $2400 = $600 -> 20% coverage)
					Tokens: model.Tokens{Output: 12_000_000},
				},
				UserID: "u1",
				HostID: "h1",
			},
		},
	}

	res := Compute(in)
	if len(res.Cycles) != 1 {
		t.Fatalf("expected 1 cycle, got %d", len(res.Cycles))
	}
	c := res.Cycles[0]
	if c.QuotaTier != "antigravity-ultra-20x" || c.QuotaTierSource != "manual" {
		t.Fatalf("expected manual antigravity-ultra-20x, got tier=%q src=%q", c.QuotaTier, c.QuotaTierSource)
	}
	if c.QuotaValue == nil {
		t.Fatalf("expected non-nil QuotaValue")
	}
	if math.Abs(c.QuotaValue.TotalUSD-2400) > 1e-6 || math.Abs(c.QuotaValue.UsedUSD-600) > 1e-6 {
		t.Fatalf("expected $600/$2400, got $%.2f/$%.2f", c.QuotaValue.UsedUSD, c.QuotaValue.TotalUSD)
	}
	if !c.QuotaValue.CoverageShown || c.QuotaValue.CoveragePercent == nil {
		t.Fatalf("expected coverage shown")
	}
	if math.Abs(*c.QuotaValue.CoveragePercent-20.0) > 0.5 || c.QuotaValue.CoverageStatus != CoverageStatusLow {
		t.Fatalf("expected ~20%% low coverage, got pct=%.2f status=%q", *c.QuotaValue.CoveragePercent, c.QuotaValue.CoverageStatus)
	}
}

func TestMergedGroupIgnoresSplitOutAccountManualTier(t *testing.T) {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	reset1 := base.Add(7 * 24 * time.Hour)
	splitAt := base.Add(3 * 24 * time.Hour)
	reset2 := base.Add(14 * 24 * time.Hour)
	now := base.Add(10 * 24 * time.Hour)

	accLeft := "login|google|left-member@example.invalid|"
	accStay := "login|google|stay-member@example.invalid|"

	in := Input{
		Now:  now.UnixMilli(),
		Mode: ModePool,
		Members: []Member{
			{UserID: "u1", Nickname: "U1", JoinedAt: base.Add(-24 * time.Hour).UnixMilli()},
			{UserID: "u2", Nickname: "U2", JoinedAt: base.Add(-24 * time.Hour).UnixMilli()},
		},
		QuotaGroups: []QuotaGroup{
			{ID: "qg-fam", Provider: model.ProviderGoogle, Name: "家庭组"},
			{ID: accLeft, Provider: model.ProviderGoogle, Name: "left-member"},
		},
		GroupAssignments: []GroupAssignment{
			{GroupID: "qg-fam", AccountKey: accLeft, ValidFrom: 0, ValidTo: splitAt.UnixMilli()},
			{GroupID: "qg-fam", AccountKey: accStay, ValidFrom: 0, ValidTo: 0},
		},
		// accLeft 拆出家庭组后自己开了 Pro 并手动设为 antigravity-pro；仍在组内的 accStay 为 Ultra 20x。
		AccountTiers: map[string]string{
			accLeft: "antigravity-pro",
			accStay: "antigravity-ultra-20x",
		},
		Observations: []SharedObservation{
			// 拆出前：只有 accLeft 上报了家庭组周期观测。
			{
				Observation: model.Observation{
					AccountRef:   accLeft,
					QuotaPool:    "gemini-weekly",
					UsedFraction: 0.30,
					ResetAt:      reset1.UnixMilli(),
					WindowMin:    10080,
					ObservedAt:   base.Add(2 * 24 * time.Hour).UnixMilli(),
					Client:       model.ClientAntigravityCLI,
					PlanTier:     "Google AI Ultra",
				},
				UserID: "u1",
				HostID: "h1",
			},
			// 拆出后：accLeft 单独使用时自己的周期。
			{
				Observation: model.Observation{
					AccountRef:   accLeft,
					QuotaPool:    "gemini-weekly",
					UsedFraction: 0.40,
					ResetAt:      reset2.UnixMilli(),
					WindowMin:    10080,
					ObservedAt:   base.Add(8 * 24 * time.Hour).UnixMilli(),
					Client:       model.ClientAntigravityCLI,
					PlanTier:     "Google AI Pro",
				},
				UserID: "u1",
				HostID: "h1",
			},
		},
	}

	res := Compute(in)
	if len(res.Cycles) != 2 {
		t.Fatalf("expected 2 cycles, got %d", len(res.Cycles))
	}
	byGroup := map[string]Cycle{}
	for _, c := range res.Cycles {
		byGroup[c.QuotaGroupID] = c
	}
	if got := byGroup["qg-fam"].QuotaTier; got != "antigravity-ultra-20x" {
		t.Fatalf("merged group historical cycle must ignore split-out account's manual Pro tier, want antigravity-ultra-20x got %q", got)
	}
	if got := byGroup[accLeft].QuotaTier; got != "antigravity-pro" {
		t.Fatalf("standalone cycle after split should use account's manual Pro tier, want antigravity-pro got %q", got)
	}
}
