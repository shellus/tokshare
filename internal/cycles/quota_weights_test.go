package cycles

import (
	"testing"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/pricing"
)

func TestGeminiQuotaWeightsMixedSharesAndCoverage(t *testing.T) {
	// 2026-12-10（标准列表价时段，gemini-4-carbon 3×，gemini-4-neon 1×）
	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	resetAt := ms(base.Add(5 * time.Hour))

	// Carbon: 2.5M input @ $4/M = $10.00 列表价 -> $30.00 额度等值
	// Neon:   10M input @ $3/M  = $30.00 列表价 -> $30.00 额度等值
	// Wait: let's make Member B Neon $20.00 (input 2M @ $3 = $6, output 0.9333M... or simpler: input 4M @ $3 = $12, + 0.5333M... even cleaner: Neon 1M output = $15 + 1M input = $3 -> $18; or Neon 5M input = $15, Carbon 1.25M input = $5 -> $15 quota!)
	// Even cleaner integers:
	// Member A (Carbon): 2.5M input @ $4/M = $10.00 list -> $30.00 quota (60% share)
	// Member B (Neon):   5.0M input @ $3/M + 1.0M/3... use 2M input ($6) + ... wait: 1M output @ $15 + 1M input... no, 1M input @ $3 = $3, 5M input = $15; or 10M input @ $3 = $30 -> A=$30 quota (50%), B=$30 quota (50%), while list USD is A=$10 (25%), B=$30 (75%)!
	// Let's use A=$10 list ($30 quota) and B=$15 list ($15 quota) -> shares 2/3 and 1/3!
	res := Compute(Input{
		Now:     ms(base.Add(2 * time.Hour)),
		Mode:    ModePool,
		Pricing: pricing.Default(),
		Members: []Member{
			{UserID: "uA", Nickname: "Alice", JoinedAt: ms(base.Add(-24 * time.Hour))},
			{UserID: "uB", Nickname: "Bob", JoinedAt: ms(base.Add(-24 * time.Hour))},
		},
		Hosts: []Host{
			{HostID: "hA", UserID: "uA", FirstSeen: ms(base.Add(-24 * time.Hour)), LastHeartbeat: ms(base.Add(2 * time.Hour))},
			{HostID: "hB", UserID: "uB", FirstSeen: ms(base.Add(-24 * time.Hour)), LastHeartbeat: ms(base.Add(2 * time.Hour))},
		},
		QuotaGroups: []QuotaGroup{
			{ID: "login|google|acc1", Provider: model.ProviderGoogle, Name: "Pro Acc"},
		},
		AccountTiers: map[string]string{
			"login|google|acc1": "antigravity-ultra-5x", // gemini-5h ref = $150
		},
		Observations: []SharedObservation{
			{
				Observation: model.Observation{
					AccountRef:   "login|google|acc1",
					QuotaPool:    "gemini-5h",
					UsedFraction: 0.30, // ref used = 0.30 * $150 = $45
					ResetAt:      resetAt,
					ObservedAt:   ms(base.Add(90 * time.Minute)),
					Client:       model.ClientAntigravityCLI,
					PlanTier:     "Google AI Ultra",
				},
				UserID: "uA", HostID: "hA",
			},
		},
		Events: []SharedEvent{
			{
				Event: model.Event{
					EventID:    "eA",
					TS:         ms(base.Add(30 * time.Minute)),
					Client:     model.ClientAntigravityCLI,
					AccountRef: "login|google|acc1",
					Model:      "gemini-4-carbon-high",
					Tokens:     model.Tokens{Input: 2_500_000}, // $10 list -> $30 quota
				},
				UserID: "uA", HostID: "hA",
			},
			{
				Event: model.Event{
					EventID:    "eB",
					TS:         ms(base.Add(40 * time.Minute)),
					Client:     model.ClientAntigravityCLI,
					AccountRef: "login|google|acc1",
					Model:      "gemini-4-neon-high",
					Tokens:     model.Tokens{Input: 5_000_000}, // $15 list -> $15 quota
				},
				UserID: "uB", HostID: "hB",
			},
		},
	})

	if len(res.Cycles) != 1 {
		t.Fatalf("got %d cycles, want 1", len(res.Cycles))
	}
	c := res.Cycles[0]
	if !c.QuotaWeighted {
		t.Fatalf("expected QuotaWeighted=true")
	}
	if !almostEqual(c.ReportedUSD, 25.0, 1e-6) {
		t.Errorf("ReportedUSD (list) = %.4f, want 25.0", c.ReportedUSD)
	}
	if !almostEqual(c.QuotaUSD, 45.0, 1e-6) {
		t.Errorf("QuotaUSD (weighted) = %.4f, want 45.0", c.QuotaUSD)
	}
	if len(c.AppliedWeights) != 1 || c.AppliedWeights[0].Model != "gemini-4-carbon" || c.AppliedWeights[0].Weight != 3.0 {
		t.Errorf("AppliedWeights = %+v, want [{gemini-4-carbon 3}]", c.AppliedWeights)
	}

	if len(c.Members) != 2 {
		t.Fatalf("got %d members, want 2", len(c.Members))
	}
	// Sorted by QuotaUSD desc -> Alice ($30 quota, $10 list) first, Bob ($15 quota, $15 list) second
	alice, bob := c.Members[0], c.Members[1]
	if alice.UserID != "uA" || !almostEqual(alice.USD, 10.0, 1e-6) || !almostEqual(alice.QuotaUSD, 30.0, 1e-6) || !almostEqual(alice.Share, 2.0/3.0, 1e-6) {
		t.Errorf("Alice = %+v, want USD=10 QuotaUSD=30 Share=0.6667", alice)
	}
	if bob.UserID != "uB" || !almostEqual(bob.USD, 15.0, 1e-6) || !almostEqual(bob.QuotaUSD, 15.0, 1e-6) || !almostEqual(bob.Share, 1.0/3.0, 1e-6) {
		t.Errorf("Bob = %+v, want USD=15 QuotaUSD=15 Share=0.3333", bob)
	}

	// QuotaValue coverage: QuotaUSD ($45) / (0.30 * $150) = 100%
	if c.QuotaValue == nil || !c.QuotaValue.CoverageShown || c.QuotaValue.CoverageRatio == nil {
		t.Fatalf("expected QuotaValue with coverage, got %+v", c.QuotaValue)
	}
	if !almostEqual(*c.QuotaValue.CoverageRatio, 1.0, 1e-6) {
		t.Errorf("CoverageRatio = %.4f, want 1.0 (using QuotaUSD $45 / $45)", *c.QuotaValue.CoverageRatio)
	}
}

func TestGeminiQuotaWeightsKCalibrationAndGap(t *testing.T) {
	// 5 个历史已结束周期（Pro $30/5h -> K = $0.30/1%），混用 Neon 和 Carbon。
	// 若不加权，Carbon 周期样本会掉到 $0.10/1%，拖低 K；加权后所有周期样本都是 $0.30/1%。
	base := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	var obs []SharedObservation
	var evs []SharedEvent

	for i := 0; i < 5; i++ {
		st := base.Add(time.Duration(i*6) * time.Hour)
		ra := ms(st.Add(5 * time.Hour))
		obs = append(obs, SharedObservation{
			Observation: model.Observation{
				AccountRef:   "login|google|pro1",
				QuotaPool:    "gemini-5h",
				UsedFraction: 0.50, // 50% * $0.30 = $15 quota
				ResetAt:      ra,
				ObservedAt:   ms(st.Add(4 * time.Hour)),
				Client:       model.ClientAntigravityCLI,
				PlanTier:     "Google AI Pro",
			},
			UserID: "uA", HostID: "hA",
		})
		if i%2 == 0 {
			// 纯 Neon: 5M input @ $3/M = $15 list = $15 quota
			evs = append(evs, SharedEvent{
				Event: model.Event{
					EventID:    "hist-neon-" + string(rune('0'+i)),
					TS:         ms(st.Add(1 * time.Hour)),
					Client:     model.ClientAntigravityCLI,
					AccountRef: "login|google|pro1",
					Model:      "gemini-4-neon-high",
					Tokens:     model.Tokens{Input: 5_000_000},
				},
				UserID: "uA", HostID: "hA",
			})
		} else {
			// 纯 Carbon: 1.25M input @ $4/M = $5 list = $15 quota
			evs = append(evs, SharedEvent{
				Event: model.Event{
					EventID:    "hist-carbon-" + string(rune('0'+i)),
					TS:         ms(st.Add(1 * time.Hour)),
					Client:     model.ClientAntigravityCLI,
					AccountRef: "login|google|pro1",
					Model:      "gemini-4-carbon-high",
					Tokens:     model.Tokens{Input: 1_250_000},
				},
				UserID: "uA", HostID: "hA",
			})
		}
	}

	// 当前周期：used=50%（应有 $15 quota），uA 用 Carbon $3 list（=$9 quota），缺口应为 $6 quota（40%）
	curStart := base.Add(36 * time.Hour)
	obs = append(obs, SharedObservation{
		Observation: model.Observation{
			AccountRef:   "login|google|pro1",
			QuotaPool:    "gemini-5h",
			UsedFraction: 0.50,
			ResetAt:      ms(curStart.Add(5 * time.Hour)),
			ObservedAt:   ms(curStart.Add(2 * time.Hour)),
			Client:       model.ClientAntigravityCLI,
			PlanTier:     "Google AI Pro",
		},
		UserID: "uA", HostID: "hA",
	})
	evs = append(evs, SharedEvent{
		Event: model.Event{
			EventID:    "cur-carbon",
			TS:         ms(curStart.Add(1 * time.Hour)),
			Client:     model.ClientAntigravityCLI,
			AccountRef: "login|google|pro1",
			Model:      "gemini-4-carbon-medium",
			Tokens:     model.Tokens{Input: 750_000}, // $3 list -> $9 quota
		},
		UserID: "uA", HostID: "hA",
	})

	now := ms(curStart.Add(2*time.Hour + 30*time.Minute))
	res := Compute(Input{
		Now:          now,
		Mode:         ModePool,
		Pricing:      pricing.Default(),
		Members:      []Member{{UserID: "uA", Nickname: "Alice", JoinedAt: ms(base.Add(-24 * time.Hour))}},
		Hosts:        []Host{{HostID: "hA", UserID: "uA", FirstSeen: ms(base.Add(-24 * time.Hour)), LastHeartbeat: now}},
		Events:       evs,
		Observations: obs,
	})

	// Latest cycle is first
	cur := res.Cycles[0]
	if cur.KStatus != KStatusCalibrated {
		t.Fatalf("KStatus = %s, want calibrated", cur.KStatus)
	}
	if !almostEqual(cur.K, 0.30, 1e-6) {
		t.Errorf("K = %.4f, want 0.30", cur.K)
	}
	if !almostEqual(cur.ReportedUSD, 3.0, 1e-6) || !almostEqual(cur.QuotaUSD, 9.0, 1e-6) {
		t.Errorf("ReportedUSD=%.2f QuotaUSD=%.2f, want 3.0 / 9.0", cur.ReportedUSD, cur.QuotaUSD)
	}
	if !almostEqual(cur.ExpectedUSD, 15.0, 1e-6) || !almostEqual(cur.GapUSD, 6.0, 1e-6) || !almostEqual(cur.GapShare, 0.40, 1e-6) {
		t.Errorf("Expected=%.2f Gap=%.2f GapShare=%.4f, want 15 / 6 / 0.40", cur.ExpectedUSD, cur.GapUSD, cur.GapShare)
	}
	if len(cur.Members) != 1 || !almostEqual(cur.Members[0].Share, 0.60, 1e-6) {
		t.Errorf("Alice share = %+v, want 0.60", cur.Members)
	}
}

func TestGeminiQuotaWeightsEffectiveDateAndSiteOverrideAnd3pIsolation(t *testing.T) {
	// 1. 生效日期边界：2026-11-30 推广价时段不应用 3×；2026-12-01 标准价时段应用 3×。
	promoBase := time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)
	stdBase := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	res := Compute(Input{
		Now:     ms(stdBase.Add(6 * time.Hour)),
		Mode:    ModePool,
		Pricing: pricing.Default(),
		Members: []Member{{UserID: "uA", Nickname: "Alice", JoinedAt: ms(promoBase.Add(-24 * time.Hour))}},
		Hosts:   []Host{{HostID: "hA", UserID: "uA", FirstSeen: ms(promoBase.Add(-24 * time.Hour)), LastHeartbeat: ms(stdBase.Add(6 * time.Hour))}},
		Observations: []SharedObservation{
			{
				Observation: model.Observation{
					AccountRef: "login|google|a1", QuotaPool: "gemini-5h",
					UsedFraction: 0.20, ResetAt: ms(promoBase.Add(5 * time.Hour)), ObservedAt: ms(promoBase.Add(2 * time.Hour)),
					Client: model.ClientAntigravityCLI,
				},
				UserID: "uA", HostID: "hA",
			},
			{
				Observation: model.Observation{
					AccountRef: "login|google|a1", QuotaPool: "gemini-5h",
					UsedFraction: 0.20, ResetAt: ms(stdBase.Add(5 * time.Hour)), ObservedAt: ms(stdBase.Add(2 * time.Hour)),
					Client: model.ClientAntigravityCLI,
				},
				UserID: "uA", HostID: "hA",
			},
			{
				Observation: model.Observation{
					AccountRef: "login|google|a1", QuotaPool: "3p-5h",
					UsedFraction: 0.40, ResetAt: ms(stdBase.Add(5 * time.Hour)), ObservedAt: ms(stdBase.Add(2 * time.Hour)),
					Client: model.ClientAntigravityCLI,
				},
				UserID: "uA", HostID: "hA",
			},
		},
		Events: []SharedEvent{
			{
				// 推广价时段：$2/M * 1M = $2，权重 1×
				Event: model.Event{
					EventID: "e-promo", TS: ms(promoBase.Add(1 * time.Hour)),
					Client: model.ClientAntigravityCLI, AccountRef: "login|google|a1",
					Model: "gemini-4-carbon-high", Tokens: model.Tokens{Input: 1_000_000},
				},
				UserID: "uA", HostID: "hA",
			},
			{
				// 标准价时段：$4/M * 1M = $4，权重 3× -> $12 quota
				Event: model.Event{
					EventID: "e-std", TS: ms(stdBase.Add(1 * time.Hour)),
					Client: model.ClientAntigravityCLI, AccountRef: "login|google|a1",
					Model: "gemini-4-carbon-high", Tokens: model.Tokens{Input: 1_000_000},
				},
				UserID: "uA", HostID: "hA",
			},
			{
				// 3p 池 Claude 事件：只进入 3p-5h，不影响 gemini-5h，也不加权
				Event: model.Event{
					EventID: "e-3p", TS: ms(stdBase.Add(1 * time.Hour)),
					Client: model.ClientAntigravityCLI, AccountRef: "login|google|a1",
					Model: "claude-opus-5-5-high", Tokens: model.Tokens{Input: 1_000_000}, // $4
				},
				UserID: "uA", HostID: "hA",
			},
		},
	})

	var cPromo, cStd, c3p *Cycle
	for i := range res.Cycles {
		c := &res.Cycles[i]
		switch {
		case c.QuotaPool == "3p-5h":
			c3p = c
		case c.QuotaPool == "gemini-5h" && c.StartsAt == ms(promoBase):
			cPromo = c
		case c.QuotaPool == "gemini-5h" && c.StartsAt == ms(stdBase):
			cStd = c
		}
	}
	if cPromo == nil || cStd == nil || c3p == nil {
		t.Fatalf("missing expected cycles: promo=%v std=%v 3p=%v", cPromo != nil, cStd != nil, c3p != nil)
	}
	if cPromo.QuotaWeighted || !almostEqual(cPromo.ReportedUSD, 2.0, 1e-6) || cPromo.QuotaUSD != 0 {
		t.Errorf("promo cycle = (weighted=%v, list=%.2f, quota=%.2f), want (false, 2.0, 0)", cPromo.QuotaWeighted, cPromo.ReportedUSD, cPromo.QuotaUSD)
	}
	if !cStd.QuotaWeighted || !almostEqual(cStd.ReportedUSD, 4.0, 1e-6) || !almostEqual(cStd.QuotaUSD, 12.0, 1e-6) {
		t.Errorf("std cycle = (weighted=%v, list=%.2f, quota=%.2f), want (true, 4.0, 12.0)", cStd.QuotaWeighted, cStd.ReportedUSD, cStd.QuotaUSD)
	}
	if c3p.QuotaWeighted || !almostEqual(c3p.ReportedUSD, 4.0, 1e-6) || c3p.QuotaUSD != 0 {
		t.Errorf("3p cycle = (weighted=%v, list=%.2f, quota=%.2f), want (false, 4.0, 0)", c3p.QuotaWeighted, c3p.ReportedUSD, c3p.QuotaUSD)
	}

	// 2. 站点管理员自定义 gemini-4-carbon 单价时，内置 3× 权重跳过，避免叠加失真。
	siteCat := pricing.New([]pricing.Entry{
		{
			Model:         "gemini-4-carbon",
			Provider:      model.ProviderGoogle,
			Scope:         pricing.ScopeSite,
			EffectiveFrom: pricing.EffectiveDate(2026, time.December, 1),
			Rates:         pricing.Rates{Input: 12.0, CacheRead: 0.60, CacheWrite5m: 12.0, CacheWrite1h: 12.0, Output: 60.0},
		},
	})
	resSite := Compute(Input{
		Now:     ms(stdBase.Add(6 * time.Hour)),
		Mode:    ModePool,
		Pricing: siteCat,
		Members: []Member{{UserID: "uA", Nickname: "Alice", JoinedAt: ms(stdBase.Add(-24 * time.Hour))}},
		Hosts:   []Host{{HostID: "hA", UserID: "uA", FirstSeen: ms(stdBase.Add(-24 * time.Hour)), LastHeartbeat: ms(stdBase.Add(6 * time.Hour))}},
		Observations: []SharedObservation{
			{
				Observation: model.Observation{
					AccountRef: "login|google|a1", QuotaPool: "gemini-5h",
					UsedFraction: 0.20, ResetAt: ms(stdBase.Add(5 * time.Hour)), ObservedAt: ms(stdBase.Add(2 * time.Hour)),
					Client: model.ClientAntigravityCLI,
				},
				UserID: "uA", HostID: "hA",
			},
		},
		Events: []SharedEvent{
			{
				Event: model.Event{
					EventID: "e-site", TS: ms(stdBase.Add(1 * time.Hour)),
					Client: model.ClientAntigravityCLI, AccountRef: "login|google|a1",
					Model: "gemini-4-carbon-high", Tokens: model.Tokens{Input: 1_000_000}, // site $12, no 3x
				},
				UserID: "uA", HostID: "hA",
			},
		},
	})
	if len(resSite.Cycles) != 1 {
		t.Fatalf("site override got %d cycles, want 1", len(resSite.Cycles))
	}
	cs := resSite.Cycles[0]
	if cs.QuotaWeighted || !almostEqual(cs.ReportedUSD, 12.0, 1e-6) || cs.QuotaUSD != 0 {
		t.Errorf("site override cycle = (weighted=%v, list=%.2f, quota=%.2f), want (false, 12.0, 0)", cs.QuotaWeighted, cs.ReportedUSD, cs.QuotaUSD)
	}
}
