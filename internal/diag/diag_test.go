package diag

import (
	"testing"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

const testNow = int64(1_800_000_000_000)

func codes(fs []protocol.Finding) map[string]protocol.Finding {
	m := make(map[string]protocol.Finding, len(fs))
	for _, f := range fs {
		m[f.Code] = f
	}
	return m
}

func baseDiag() *protocol.Diagnostics {
	return &protocol.Diagnostics{
		AgentVersion: "v0.2.0",
		Integrations: []protocol.IntegrationStatus{
			{Target: TargetAppPlugin, OK: true},
			{Target: TargetCLIStatusLine, OK: true},
			{Target: TargetClaudeStatusLine, OK: true},
		},
		Clients: []protocol.ClientDiag{
			{Client: model.ClientAntigravityApp, Recent: 10, LastEventAt: testNow - 60_000},
		},
		Plugin: &protocol.PluginStatus{
			Version:   "v0.2.0",
			PID:       123,
			UpdatedAt: testNow - 30_000,
			Account:   "user@example.invalid",
			Calls: []protocol.PluginCall{
				{Endpoint: "RetrieveUserQuotaSummary", Observations: 2, Account: true},
				{Endpoint: "GetUserStatus", Account: true},
			},
		},
	}
}

func TestEvaluate_HealthyHasNoFindings(t *testing.T) {
	if got := Evaluate(baseDiag(), testNow); len(got) != 0 {
		t.Fatalf("healthy diagnostics should have no findings, got %+v", got)
	}
}

func TestEvaluate_AppPluginCases(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(d *protocol.Diagnostics)
		want   string
		absent []string
	}{
		{
			name: "not integrated with app usage",
			mutate: func(d *protocol.Diagnostics) {
				d.Integrations[0] = protocol.IntegrationStatus{Target: TargetAppPlugin, OK: false, Reason: "x"}
			},
			want: CodeAppPluginNotIntegrated,
		},
		{
			name:   "status file missing",
			mutate: func(d *protocol.Diagnostics) { d.Plugin = nil },
			want:   CodeAppPluginNotRunning,
		},
		{
			name: "stale while app has newer usage",
			mutate: func(d *protocol.Diagnostics) {
				d.Plugin.UpdatedAt = testNow - 3_600_000
				d.Plugin.Version = "v0.1.0"
			},
			want:   CodeAppPluginStale,
			absent: []string{CodeAppPluginOutdated},
		},
		{
			name:   "outdated plugin process",
			mutate: func(d *protocol.Diagnostics) { d.Plugin.Version = "v0.1.0" },
			want:   CodeAppPluginOutdated,
		},
		{
			name:   "env missing",
			mutate: func(d *protocol.Diagnostics) { d.Plugin.EnvMissing = true; d.Plugin.Calls = nil },
			want:   CodeAppPluginEnvMissing,
		},
		{
			name: "all LS calls fail",
			mutate: func(d *protocol.Diagnostics) {
				d.Plugin.Calls = []protocol.PluginCall{
					{Endpoint: "RetrieveUserQuotaSummary", HTTPStatus: 401, Error: "HTTP 401"},
					{Endpoint: "GetUserStatus", HTTPStatus: 401, Error: "HTTP 401"},
				}
			},
			want:   CodeAppPluginLSError,
			absent: []string{CodeAppPluginNoQuota},
		},
		{
			name: "no quota observations",
			mutate: func(d *protocol.Diagnostics) {
				d.Plugin.Calls[0].Observations = 0
			},
			want: CodeAppPluginNoQuota,
		},
		{
			name: "old sessions unknown",
			mutate: func(d *protocol.Diagnostics) {
				d.Clients[0].RecentUnknown = 4
			},
			want: CodeAppOldSessions,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := baseDiag()
			tc.mutate(d)
			got := codes(Evaluate(d, testNow))
			if _, ok := got[tc.want]; !ok {
				t.Fatalf("want finding %s, got %+v", tc.want, got)
			}
			for _, a := range tc.absent {
				if _, ok := got[a]; ok {
					t.Fatalf("finding %s should be absent, got %+v", a, got)
				}
			}
		})
	}
}

func TestEvaluate_NoAppUsageNoPluginNoise(t *testing.T) {
	d := baseDiag()
	d.Plugin = nil
	d.Clients[0].Recent = 0
	if got := Evaluate(d, testNow); len(got) != 0 {
		t.Fatalf("idle App without plugin should not warn, got %+v", got)
	}
}

func TestEvaluate_OtherRulesAndOrdering(t *testing.T) {
	d := baseDiag()
	d.ClockOffsetMS = 5 * 60 * 1000
	d.Clients = append(d.Clients,
		protocol.ClientDiag{Client: model.ClientCodex, Recent: 10, RecentUnknown: 8, ParseErrors: 3},
		protocol.ClientDiag{Client: model.ClientClaudeCode, Recent: 5},
	)
	d.Integrations[2] = protocol.IntegrationStatus{Target: TargetClaudeStatusLine, OK: false, Reason: "未接入"}
	d.QuotaProbe = &protocol.QuotaProbeDiag{Enabled: true, ConsecutiveFailures: 3, LastError: "timeout"}
	d.Plugin.Calls = []protocol.PluginCall{{Endpoint: "GetUserStatus", Error: "HTTP 500"}}

	fs := Evaluate(d, testNow)
	got := codes(fs)
	for _, c := range []string{CodeClockSkew, CodeAttributionUnknown, CodeParseErrors, CodeStatusLineMissing, CodeQuotaProbeFailing, CodeAppPluginLSError} {
		if _, ok := got[c]; !ok {
			t.Fatalf("missing %s in %+v", c, fs)
		}
	}
	if fs[0].Level != LevelError {
		t.Fatalf("errors should come first, got %+v", fs[0])
	}
	if fs[len(fs)-1].Level != LevelInfo {
		t.Fatalf("info should come last, got %+v", fs[len(fs)-1])
	}
}

func TestFix_OnlyAutoFixFindings(t *testing.T) {
	d := baseDiag()
	d.Findings = []protocol.Finding{{Code: CodeClockSkew}}
	if res := Fix(d); len(res) != 0 {
		t.Fatalf("non auto-fix findings must not be handled, got %+v", res)
	}
	d.Plugin.PID = 0
	d.Findings = []protocol.Finding{{Code: CodeAppPluginOutdated, AutoFix: true}}
	res := Fix(d)
	if len(res) != 1 || res[0].OK {
		t.Fatalf("missing PID should not be reported as fixed, got %+v", res)
	}
}
