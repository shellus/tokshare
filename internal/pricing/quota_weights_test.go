package pricing

import (
	"testing"
	"time"
)

func TestLookupQuotaWeight(t *testing.T) {
	beforeDec1 := EffectiveDate(2026, time.November, 30) + (23*time.Hour + 59*time.Minute).Milliseconds()
	atDec1 := EffectiveDate(2026, time.December, 1)
	afterDec1 := EffectiveDate(2026, time.December, 10)

	cases := []struct {
		name    string
		pool    string
		model   string
		at      int64
		scope   Scope
		wantW   float64
		wantApp bool
	}{
		{
			name: "carbon gemini-5h on/after 2026-12-01 builtin",
			pool: "gemini-5h", model: "gemini-4-carbon-high", at: afterDec1, scope: ScopeBuiltin,
			wantW: 3.0, wantApp: true,
		},
		{
			name: "carbon gemini-weekly exact effective boundary",
			pool: "gemini-weekly", model: "Gemini 4 Carbon (Medium)", at: atDec1, scope: ScopeBuiltin,
			wantW: 3.0, wantApp: true,
		},
		{
			name: "carbon before 2026-12-01 promo period stays 1x",
			pool: "gemini-5h", model: "gemini-4-carbon-high", at: beforeDec1, scope: ScopeBuiltin,
			wantW: 1.0, wantApp: false,
		},
		{
			name: "argon gemini-5h after 2026-12-01 builtin",
			pool: "gemini-5h", model: "gemini-4-argon-high", at: afterDec1, scope: ScopeBuiltin,
			wantW: 3.0, wantApp: true,
		},
		{
			name: "argon before 2026-12-01 stays 1x",
			pool: "gemini-5h", model: "gemini-4-argon-high", at: beforeDec1, scope: ScopeBuiltin,
			wantW: 1.0, wantApp: false,
		},
		{
			name: "carbon with site custom price override bypasses builtin weight",
			pool: "gemini-5h", model: "gemini-4-carbon-high", at: afterDec1, scope: ScopeSite,
			wantW: 1.0, wantApp: false,
		},
		{
			name: "carbon with pool custom price override bypasses builtin weight",
			pool: "gemini-5h", model: "gemini-4-carbon-high", at: afterDec1, scope: ScopePool,
			wantW: 1.0, wantApp: false,
		},
		{
			name: "carbon in 3p pool is unaffected",
			pool: "3p-5h", model: "gemini-4-carbon-high", at: afterDec1, scope: ScopeBuiltin,
			wantW: 1.0, wantApp: false,
		},
		{
			name: "neon in gemini pool stays 1x",
			pool: "gemini-5h", model: "gemini-4-neon-high", at: afterDec1, scope: ScopeBuiltin,
			wantW: 1.0, wantApp: false,
		},
		{
			name: "hydrogen tiered in gemini pool stays 1x",
			pool: "gemini-weekly", model: "gemini-4-hydrogen-tiered-high", at: afterDec1, scope: ScopeBuiltin,
			wantW: 1.0, wantApp: false,
		},
		{
			name: "claude in 3p pool stays 1x",
			pool: "3p-5h", model: "claude-opus-5-5-high", at: afterDec1, scope: ScopeBuiltin,
			wantW: 1.0, wantApp: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, app := LookupQuotaWeight(tc.pool, tc.model, tc.at, tc.scope)
			if w != tc.wantW || app != tc.wantApp {
				t.Errorf("LookupQuotaWeight(%q, %q, %d, %q) = (%v, %v), want (%v, %v)",
					tc.pool, tc.model, tc.at, tc.scope, w, app, tc.wantW, tc.wantApp)
			}
		})
	}
}
