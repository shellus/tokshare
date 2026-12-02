package attribution

import (
	"testing"

	"tokshare/internal/collect"
	"tokshare/internal/model"
)

var (
	accAlice  = model.LoginAccount(model.ProviderGoogle, "alice@example.com", "ws1")
	accBob    = model.LoginAccount(model.ProviderGoogle, "bob@example.com", "ws2")
	accCodex1 = model.LoginAccount(model.ProviderOpenAI, "u1@example.com", "org1")
	accCodex2 = model.LoginAccount(model.ProviderOpenAI, "u2@example.com", "org2")
	accAPI    = model.APIAccount(model.ProviderAnthropic, "https://api.example.com/v1", "sk-synth-1234567890")
)

func TestRule1_SessionAccount_PriorAndSubsequent(t *testing.T) {
	r := NewResolver(State{
		InstalledAt: 1000,
		SessionAccounts: []collect.SessionAccount{
			{Client: model.ClientAntigravityCLI, SessionID: "s1", At: 2000, Account: accAlice},
			{Client: model.ClientAntigravityCLI, SessionID: "s2", At: 5000, Account: accBob},
		},
		Timeline: []TimelineEntry{
			{Client: model.ClientAntigravityCLI, At: 1500, AccountKey: accAlice.Key, Source: SourcePoll},
			{Client: model.ClientAntigravityCLI, At: 4000, AccountKey: accBob.Key, Source: SourcePoll},
		},
	})

	// 1a. 事件之前有同会话 statusLine 观测 -> exact。
	k, c := r.ResolveEvent(collect.RawEvent{
		Event:     model.Event{Client: model.ClientAntigravityCLI, TS: 2500},
		SessionID: "s1",
	})
	if k != accAlice.Key || c != model.ConfidenceExact {
		t.Fatalf("prior session obs: got (%q, %q), want (%q, exact)", k, c, accAlice.Key)
	}

	// 1b. 事件之前无观测，取之后第一次且其间无切换 -> exact。
	k, c = r.ResolveEvent(collect.RawEvent{
		Event:     model.Event{Client: model.ClientAntigravityCLI, TS: 4500},
		SessionID: "s2",
	})
	if k != accBob.Key || c != model.ConfidenceExact {
		t.Fatalf("subsequent session obs without switch: got (%q, %q), want (%q, exact)", k, c, accBob.Key)
	}

	// 1c. 事件之前无观测，之后第一次与事件之间发生过切换 -> 不能用之后那次 exact，回落到规则 2 时间线。
	k, c = r.ResolveEvent(collect.RawEvent{
		Event:     model.Event{Client: model.ClientAntigravityCLI, TS: 3000},
		SessionID: "s2",
	})
	if k != accAlice.Key || c != model.ConfidenceInferred {
		t.Fatalf("subsequent obs across switch should fall back to timeline: got (%q, %q), want (%q, inferred)", k, c, accAlice.Key)
	}
}

func TestAccountHintAlwaysExact(t *testing.T) {
	r := NewResolver(State{InstalledAt: 1000})
	k, c := r.ResolveEvent(collect.RawEvent{
		Event:       model.Event{Client: model.ClientClaudeCode, TS: 500},
		AccountHint: &accAPI,
	})
	if k != accAPI.Key || c != model.ConfidenceExact {
		t.Fatalf("got (%q, %q), want (%q, exact)", k, c, accAPI.Key)
	}
}

func TestRule2_PolledTimeline(t *testing.T) {
	r := NewResolver(State{
		InstalledAt: 1000,
		FollowsSwitch: map[model.Client]bool{
			model.ClientCodex: true,
		},
		Timeline: []TimelineEntry{
			{Client: model.ClientCodex, At: 1000, AccountKey: accCodex1.Key, Source: SourcePoll},
			{Client: model.ClientCodex, At: 3000, AccountKey: accCodex2.Key, Source: SourcePoll},
		},
	})

	k1, c1 := r.ResolveEvent(collect.RawEvent{
		Event: model.Event{Client: model.ClientCodex, TS: 2000},
	})
	if k1 != accCodex1.Key || c1 != model.ConfidenceInferred {
		t.Fatalf("before switch: got (%q, %q)", k1, c1)
	}

	k2, c2 := r.ResolveEvent(collect.RawEvent{
		Event: model.Event{Client: model.ClientCodex, TS: 3500},
	})
	if k2 != accCodex2.Key || c2 != model.ConfidenceInferred {
		t.Fatalf("after switch: got (%q, %q)", k2, c2)
	}
}

func TestRule3_SwitchLogCoversPreInstall(t *testing.T) {
	r := NewResolver(State{
		InstalledAt: 10_000,
		Timeline: []TimelineEntry{
			{Client: model.ClientAntigravityCLI, At: 1000, AccountKey: accAlice.Key, Source: SourceSwitchLog},
			{Client: model.ClientAntigravityCLI, At: 5000, AccountKey: accBob.Key, Source: SourceSwitchLog},
		},
	})

	// 安装前历史可由 applyAuthResult 切换日志确定。
	k, c := r.ResolveEvent(collect.RawEvent{
		Event: model.Event{Client: model.ClientAntigravityCLI, TS: 3000},
	})
	if k != accAlice.Key || c != model.ConfidenceInferred {
		t.Fatalf("pre-install switch log 1: got (%q, %q)", k, c)
	}

	k, c = r.ResolveEvent(collect.RawEvent{
		Event: model.Event{Client: model.ClientAntigravityCLI, TS: 7000},
	})
	if k != accBob.Key || c != model.ConfidenceInferred {
		t.Fatalf("pre-install switch log 2: got (%q, %q)", k, c)
	}

	// 早于第一条切换日志的事件 -> unknown。
	k, c = r.ResolveEvent(collect.RawEvent{
		Event: model.Event{Client: model.ClientAntigravityCLI, TS: 500},
	})
	if k != "" || c != model.ConfidenceUnknown {
		t.Fatalf("before first switch log: got (%q, %q), want unknown", k, c)
	}
}

func TestRule4_SingleAccountPostInstallOnly(t *testing.T) {
	// 安装时间 10000，仅在 12000 出现过一个账号（例如从其他会话的 statusLine 见到）。
	r := NewResolver(State{
		InstalledAt: 10_000,
		SessionAccounts: []collect.SessionAccount{
			{Client: model.ClientAntigravityApp, SessionID: "other", At: 12_000, Account: accAlice},
		},
	})

	// 安装后的事件（即使早于首次观测 12000，但在 InstalledAt 之后）-> 规则 4 inferred。
	k, c := r.ResolveEvent(collect.RawEvent{
		Event:     model.Event{Client: model.ClientAntigravityApp, TS: 10_500},
		SessionID: "s-new",
	})
	if k != accAlice.Key || c != model.ConfidenceInferred {
		t.Fatalf("post-install single account: got (%q, %q), want (%q, inferred)", k, c, accAlice.Key)
	}

	// 安装前的历史 -> 规则 4 不适用，必须为 unknown。
	k, c = r.ResolveEvent(collect.RawEvent{
		Event:     model.Event{Client: model.ClientAntigravityApp, TS: 9_000},
		SessionID: "s-old",
	})
	if k != "" || c != model.ConfidenceUnknown {
		t.Fatalf("pre-install must NOT use rule 4: got (%q, %q), want unknown", k, c)
	}

	// 若安装后出现过两个不同账号 -> 规则 4 失效。
	r2 := NewResolver(State{
		InstalledAt: 10_000,
		SessionAccounts: []collect.SessionAccount{
			{Client: model.ClientAntigravityApp, SessionID: "other1", At: 12_000, Account: accAlice},
			{Client: model.ClientAntigravityApp, SessionID: "other2", At: 13_000, Account: accBob},
		},
	})
	k, c = r2.ResolveEvent(collect.RawEvent{
		Event:     model.Event{Client: model.ClientAntigravityApp, TS: 10_500},
		SessionID: "s-new",
	})
	if k != "" || c != model.ConfidenceUnknown {
		t.Fatalf("multiple post-install accounts must disable rule 4: got (%q, %q)", k, c)
	}
}

func TestRule5_UnknownAndManualRecent7Days(t *testing.T) {
	now := int64(20 * 24 * 3600 * 1000) // 第 20 天
	rule := NewRecent7DaysRule(model.ClientClaudeCode, accAPI.Key, now)

	r := NewResolver(State{
		InstalledAt: now,
		ManualRules: []ManualRule{rule},
		Timeline: []TimelineEntry{
			{Client: model.ClientClaudeCode, At: now, AccountKey: accAPI.Key, Source: SourcePoll},
		},
	})

	// 最近 7 天内的安装前事件 -> manual。
	k, c := r.ResolveEvent(collect.RawEvent{
		Event: model.Event{Client: model.ClientClaudeCode, TS: now - 3*24*3600*1000},
	})
	if k != accAPI.Key || c != model.ConfidenceManual {
		t.Fatalf("within 7 days: got (%q, %q), want (%q, manual)", k, c, accAPI.Key)
	}

	// 超过 7 天的安装前事件 -> unknown。
	k, c = r.ResolveEvent(collect.RawEvent{
		Event: model.Event{Client: model.ClientClaudeCode, TS: now - 8*24*3600*1000},
	})
	if k != "" || c != model.ConfidenceUnknown {
		t.Fatalf("older than 7 days: got (%q, %q), want unknown", k, c)
	}

	// 安装后已有时间线覆盖的事件 -> inferred（优先级高于 manual）。
	k, c = r.ResolveEvent(collect.RawEvent{
		Event: model.Event{Client: model.ClientClaudeCode, TS: now},
	})
	if k != accAPI.Key || c != model.ConfidenceInferred {
		t.Fatalf("timeline should beat manual: got (%q, %q), want inferred", k, c)
	}
}

func TestMidSessionSwitch_FollowsVsDoesNotFollow(t *testing.T) {
	baseTimeline := []TimelineEntry{
		{Client: model.ClientCodex, At: 1000, AccountKey: accCodex1.Key, Source: SourcePoll},
		{Client: model.ClientCodex, At: 5000, AccountKey: accCodex2.Key, Source: SourcePoll},
	}
	baseSessions := []collect.SessionAccount{
		{Client: model.ClientCodex, SessionID: "s-old", At: 2000, Account: accCodex1},
	}

	// 1. 不跟随切换：旧会话（开始于 1500）在 6000（切换后）产生的事件仍归旧账号 accCodex1。
	rNoFollow := NewResolver(State{
		InstalledAt:     1000,
		FollowsSwitch:   map[model.Client]bool{model.ClientCodex: false},
		Timeline:        baseTimeline,
		SessionAccounts: baseSessions,
	})
	k, c := rNoFollow.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientCodex, TS: 6000},
		SessionID:    "s-old",
		SessionStart: 1500,
	})
	if k != accCodex1.Key || c != model.ConfidenceExact {
		t.Fatalf("no-follow with session obs: got (%q, %q), want (%q, exact)", k, c, accCodex1.Key)
	}
	// 无 statusLine 的旧会话按 SessionStart 查时间线，也归 accCodex1。
	k, c = rNoFollow.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientCodex, TS: 6000},
		SessionID:    "s-old-no-sl",
		SessionStart: 1500,
	})
	if k != accCodex1.Key || c != model.ConfidenceInferred {
		t.Fatalf("no-follow via timeline: got (%q, %q), want (%q, inferred)", k, c, accCodex1.Key)
	}

	// 2. 跟随切换：旧会话在 6000（切换后）产生的事件归新账号 accCodex2，且 2000 时的旧 statusLine 失效。
	rFollow := NewResolver(State{
		InstalledAt:     1000,
		FollowsSwitch:   map[model.Client]bool{model.ClientCodex: true},
		Timeline:        baseTimeline,
		SessionAccounts: baseSessions,
	})
	k, c = rFollow.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientCodex, TS: 6000},
		SessionID:    "s-old",
		SessionStart: 1500,
	})
	if k != accCodex2.Key || c != model.ConfidenceInferred {
		t.Fatalf("follow switch: got (%q, %q), want (%q, inferred)", k, c, accCodex2.Key)
	}

	// 3. 补报旧事件（发生在切换前 t=3000，切换后才上报）：仍按发生时间归 accCodex1。
	k, c = rFollow.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientCodex, TS: 3000},
		SessionID:    "s-backfill",
		SessionStart: 2500,
	})
	if k != accCodex1.Key || c != model.ConfidenceInferred {
		t.Fatalf("backfill pre-switch event: got (%q, %q), want (%q, inferred)", k, c, accCodex1.Key)
	}
}

func TestObservationAttributionAndSwitchDiscard(t *testing.T) {
	r := NewResolver(State{
		InstalledAt: 1000,
		Timeline: []TimelineEntry{
			{Client: model.ClientCodex, At: 1000, AccountKey: accCodex1.Key, Source: SourcePoll},
			{Client: model.ClientCodex, At: 5000, AccountKey: accCodex2.Key, Source: SourcePoll},
		},
	})

	// 1. 自带账号（如 statusLine email）即使来自切换前会话，照常使用。
	k, d := r.ResolveObservation(collect.RawObservation{
		Obs:          model.Observation{Client: model.ClientCodex, ObservedAt: 6000},
		SessionID:    "s-old",
		SessionStart: 2000,
		Account:      &accCodex1,
	})
	if d != ObsResolved || k != accCodex1.Key {
		t.Fatalf("explicit account obs: got (%q, %v), want (%q, ObsResolved)", k, d, accCodex1.Key)
	}

	// 2. 无自带账号且来自切换前已开始的会话，切换后一律丢弃。
	_, d = r.ResolveObservation(collect.RawObservation{
		Obs:          model.Observation{Client: model.ClientCodex, ObservedAt: 6000},
		SessionID:    "s-old",
		SessionStart: 2000,
		Account:      nil,
	})
	if d != ObsDiscard {
		t.Fatalf("pre-switch session obs after switch must be discarded, got %v", d)
	}

	// 3. 切换前会话在切换前的观测：正常归属旧账号。
	k, d = r.ResolveObservation(collect.RawObservation{
		Obs:          model.Observation{Client: model.ClientCodex, ObservedAt: 4000},
		SessionID:    "s-old",
		SessionStart: 2000,
	})
	if d != ObsResolved || k != accCodex1.Key {
		t.Fatalf("pre-switch obs before switch: got (%q, %v)", k, d)
	}

	// 4. 切换后新开的会话：正常归属新账号。
	k, d = r.ResolveObservation(collect.RawObservation{
		Obs:          model.Observation{Client: model.ClientCodex, ObservedAt: 6500},
		SessionID:    "s-new",
		SessionStart: 5500,
	})
	if d != ObsResolved || k != accCodex2.Key {
		t.Fatalf("post-switch new session obs: got (%q, %v)", k, d)
	}

	// 5. 会话开始时间未知且之前发生过切换：保守丢弃。
	_, d = r.ResolveObservation(collect.RawObservation{
		Obs:          model.Observation{Client: model.ClientCodex, ObservedAt: 6500},
		SessionStart: 0,
	})
	if d != ObsDiscard {
		t.Fatalf("unknown session start after switch must be discarded, got %v", d)
	}

	// 6. 从未发生切换且暂无账号：ObsUnknown（等待后续确定）。
	rEmpty := NewResolver(State{InstalledAt: 1000})
	_, d = rEmpty.ResolveObservation(collect.RawObservation{
		Obs:          model.Observation{Client: model.ClientCodex, ObservedAt: 500},
		SessionStart: 400,
	})
	if d != ObsUnknown {
		t.Fatalf("no switch and unknown account: got %v, want ObsUnknown", d)
	}

	// 7. 跟随切换的客户端（Claude Code）：切换后即使无自带账号、来自旧会话或 SessionStart 未知，
	// 观测仍应按观测时刻归属新账号，而不是丢弃。
	accClaudeA := model.LoginAccount(model.ProviderAnthropic, "ca@example.com", "org-a")
	accClaudeB := model.LoginAccount(model.ProviderAnthropic, "cb@example.com", "org-b")
	rFollow := NewResolver(State{
		InstalledAt:   1000,
		FollowsSwitch: map[model.Client]bool{model.ClientClaudeCode: true},
		Timeline: []TimelineEntry{
			{Client: model.ClientClaudeCode, At: 1000, AccountKey: accClaudeA.Key, Source: SourcePoll},
			{Client: model.ClientClaudeCode, At: 5000, AccountKey: accClaudeB.Key, Source: SourcePoll},
		},
	})
	// 切换后旧会话（SessionStart=2000）发出的无账号观测 -> 归新账号 B
	k, d = rFollow.ResolveObservation(collect.RawObservation{
		Obs:          model.Observation{Client: model.ClientClaudeCode, ObservedAt: 6000},
		SessionID:    "claude-old",
		SessionStart: 2000,
	})
	if d != ObsResolved || k != accClaudeB.Key {
		t.Fatalf("following client post-switch old session obs: got (%q, %v), want (%q, ObsResolved)", k, d, accClaudeB.Key)
	}
	// 切换后 SessionStart=0（如 hook spool 写入的无起点观测）-> 归新账号 B
	k, d = rFollow.ResolveObservation(collect.RawObservation{
		Obs:          model.Observation{Client: model.ClientClaudeCode, ObservedAt: 6200},
		SessionID:    "claude-old",
		SessionStart: 0,
	})
	if d != ObsResolved || k != accClaudeB.Key {
		t.Fatalf("following client post-switch unknown start obs: got (%q, %v), want (%q, ObsResolved)", k, d, accClaudeB.Key)
	}
	// 跟随切换的客户端：规则 1 旧 statusLine 在切换后失效，但切换后同会话新 statusLine 生效为 exact
	accAPIA := model.APIAccount(model.ProviderAnthropic, "https://api.example.com", "sk-ant-synth-aaaa0001")
	accAPIB := model.APIAccount(model.ProviderAnthropic, "https://api.example.com", "sk-ant-synth-bbbb0002")
	rFollowSL := NewResolver(State{
		InstalledAt:   1000,
		FollowsSwitch: map[model.Client]bool{model.ClientClaudeCode: true},
		Timeline: []TimelineEntry{
			{Client: model.ClientClaudeCode, At: 1000, AccountKey: accAPIA.Key, Source: SourcePoll},
			{Client: model.ClientClaudeCode, At: 5000, AccountKey: accAPIB.Key, Source: SourcePoll},
		},
		SessionAccounts: []collect.SessionAccount{
			{Client: model.ClientClaudeCode, SessionID: "s-api", At: 2000, Account: accAPIA},
			{Client: model.ClientClaudeCode, SessionID: "s-api", At: 6400, Account: accAPIB},
		},
	})
	// 事件在 t=6000（切换 5000 之后，新 statusLine 6400 之前）：旧 statusLine 2000 失效，后向 6400 其间无切换 -> exact(accAPIB)
	ek, ec := rFollowSL.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientClaudeCode, TS: 6000},
		SessionID:    "s-api",
		SessionStart: 1500,
	})
	if ek != accAPIB.Key || ec != model.ConfidenceExact {
		t.Fatalf("following client post-switch subsequent statusLine: got (%q, %q), want (%q, exact)", ek, ec, accAPIB.Key)
	}
}

func TestDowntimeSwitchDetection(t *testing.T) {
	const threshold = 60_000 // 60s

	// 场景 A：停止期间前后账号相同 -> 视为未切换，不产生条目。
	entries := PlanPollUpdate(model.ClientCodex, 10_000, 500_000, threshold, accCodex1.Key, true, &accCodex1, nil)
	if len(entries) != 0 {
		t.Fatalf("same account across downtime should produce 0 entries, got %+v", entries)
	}

	// 场景 B：停止期间账号变化且无切换日志 -> 产生 SourceGap + 新账号 Poll。
	entries = PlanPollUpdate(model.ClientCodex, 10_000, 500_000, threshold, accCodex1.Key, true, &accCodex2, nil)
	if len(entries) != 2 || entries[0].Source != SourceGap || entries[0].AccountKey != "" || entries[1].AccountKey != accCodex2.Key {
		t.Fatalf("downtime without switch log: unexpected entries %+v", entries)
	}
	timeline := append([]TimelineEntry{
		{Client: model.ClientCodex, At: 1000, AccountKey: accCodex1.Key, Source: SourcePoll},
		// 即使之前有旧的切换日志，也不能错误覆盖停机缺口。
		{Client: model.ClientCodex, At: 500, AccountKey: accCodex1.Key, Source: SourceSwitchLog},
	}, entries...)
	r := NewResolver(State{InstalledAt: 1000, Timeline: timeline})

	// 停机前：accCodex1
	if k, c := r.ResolveEvent(collect.RawEvent{Event: model.Event{Client: model.ClientCodex, TS: 9_000}}); k != accCodex1.Key || c != model.ConfidenceInferred {
		t.Fatalf("before downtime: got (%q, %q)", k, c)
	}
	// 停机期间：unknown
	if k, c := r.ResolveEvent(collect.RawEvent{Event: model.Event{Client: model.ClientCodex, TS: 250_000}}); k != "" || c != model.ConfidenceUnknown {
		t.Fatalf("during downtime gap: got (%q, %q), want unknown", k, c)
	}
	// 重启后：accCodex2
	if k, c := r.ResolveEvent(collect.RawEvent{Event: model.Event{Client: model.ClientCodex, TS: 500_001}}); k != accCodex2.Key || c != model.ConfidenceInferred {
		t.Fatalf("after restart: got (%q, %q)", k, c)
	}

	// 场景 C：停止期间账号变化，且 Antigravity CLI 切换日志记录了精确时刻 300_000。
	swEntries := PlanPollUpdate(
		model.ClientAntigravityCLI,
		10_000, 500_000, threshold,
		accAlice.Key, true, &accBob,
		[]collect.AccountSwitch{{At: 300_000, Account: &accBob}},
	)
	if len(swEntries) != 1 || swEntries[0].Source != SourceSwitchLog || swEntries[0].At != 300_000 {
		t.Fatalf("downtime with switch log: unexpected entries %+v", swEntries)
	}
	cliTimeline := append([]TimelineEntry{
		{Client: model.ClientAntigravityCLI, At: 1000, AccountKey: accAlice.Key, Source: SourcePoll},
	}, swEntries...)
	rCLI := NewResolver(State{InstalledAt: 1000, Timeline: cliTimeline})

	if k, c := rCLI.ResolveEvent(collect.RawEvent{Event: model.Event{Client: model.ClientAntigravityCLI, TS: 200_000}}); k != accAlice.Key || c != model.ConfidenceInferred {
		t.Fatalf("before switch log inside downtime: got (%q, %q)", k, c)
	}
	if k, c := rCLI.ResolveEvent(collect.RawEvent{Event: model.Event{Client: model.ClientAntigravityCLI, TS: 350_000}}); k != accBob.Key || c != model.ConfidenceInferred {
		t.Fatalf("after switch log inside downtime: got (%q, %q)", k, c)
	}

	// 场景 D：正常运行 10 秒轮询内切换（未超过停机阈值）-> 直接记录新账号，不产生 gap。
	normalEntries := PlanPollUpdate(model.ClientCodex, 10_000, 20_000, threshold, accCodex1.Key, true, &accCodex2, nil)
	if len(normalEntries) != 1 || normalEntries[0].Source != SourcePoll || normalEntries[0].AccountKey != accCodex2.Key {
		t.Fatalf("normal poll switch: got %+v", normalEntries)
	}
}

func TestCanUpgrade(t *testing.T) {
	cases := []struct {
		oldK string
		oldC model.Confidence
		newK string
		newC model.Confidence
		want bool
	}{
		{"", model.ConfidenceUnknown, accAlice.Key, model.ConfidenceManual, true},
		{"", model.ConfidenceUnknown, accAlice.Key, model.ConfidenceInferred, true},
		{accAlice.Key, model.ConfidenceManual, accBob.Key, model.ConfidenceInferred, true},
		{accAlice.Key, model.ConfidenceInferred, accBob.Key, model.ConfidenceExact, true},
		{accAlice.Key, model.ConfidenceExact, accBob.Key, model.ConfidenceInferred, false},
		{accAlice.Key, model.ConfidenceInferred, accBob.Key, model.ConfidenceManual, false},
		{accAlice.Key, model.ConfidenceInferred, accBob.Key, model.ConfidenceInferred, false},
		{accAlice.Key, model.ConfidenceManual, "", model.ConfidenceUnknown, false},
	}
	for _, tc := range cases {
		if got := CanUpgrade(tc.oldK, tc.oldC, tc.newK, tc.newC); got != tc.want {
			t.Errorf("CanUpgrade(%q,%q -> %q,%q) = %v, want %v", tc.oldK, tc.oldC, tc.newK, tc.newC, got, tc.want)
		}
	}
}

func TestAppPluginTimelineAndConservativePolicy(t *testing.T) {
	const threshold = 60_000 // 60s
	appAlice := model.LoginAccount(model.ProviderGoogle, "app-alice@example.invalid", "")
	appBob := model.LoginAccount(model.ProviderGoogle, "app-bob@example.invalid", "")

	// 1. 首次插件观测 -> SourcePlugin
	first := PlanPluginUpdate(model.ClientAntigravityApp, 0, 10_000, threshold, "", false, &appAlice)
	if len(first) != 1 || first[0].Source != SourcePlugin || first[0].AccountKey != appAlice.Key || first[0].At != 10_000 {
		t.Fatalf("first plugin obs: got %+v", first)
	}
	// 2. 相同账号重复观测 -> 不产生新条目
	if dup := PlanPluginUpdate(model.ClientAntigravityApp, 10_000, 30_000, threshold, appAlice.Key, true, &appAlice); len(dup) != 0 {
		t.Fatalf("same account should not append: got %+v", dup)
	}
	// 3. 正常运行期间切换账号（间隔 <= 阈值）-> 直接记录新账号 SourcePlugin
	normalSwitch := PlanPluginUpdate(model.ClientAntigravityApp, 30_000, 50_000, threshold, appAlice.Key, true, &appBob)
	if len(normalSwitch) != 1 || normalSwitch[0].Source != SourcePlugin || normalSwitch[0].AccountKey != appBob.Key {
		t.Fatalf("normal plugin switch: got %+v", normalSwitch)
	}
	// 4. 插件停止超过阈值后切换回 alice -> 插入 SourceGap + SourcePlugin
	gapSwitch := PlanPluginUpdate(model.ClientAntigravityApp, 50_000, 300_000, threshold, appBob.Key, true, &appAlice)
	if len(gapSwitch) != 2 || gapSwitch[0].Source != SourceGap || gapSwitch[0].AccountKey != "" || gapSwitch[1].Source != SourcePlugin || gapSwitch[1].AccountKey != appAlice.Key {
		t.Fatalf("downtime plugin switch: got %+v", gapSwitch)
	}

	timeline := append(append([]TimelineEntry{}, first...), normalSwitch...)
	timeline = append(timeline, gapSwitch...)

	policy := collect.PolicyOf(model.ClientAntigravityApp)
	if policy.FollowsAccountSwitch || policy.SessionProvesAccount {
		t.Fatalf("App policy must remain conservative (no-follow, no session proof), got %+v", policy)
	}

	r := NewResolver(State{
		InstalledAt:   5_000,
		FollowsSwitch: map[model.Client]bool{model.ClientAntigravityApp: policy.FollowsAccountSwitch},
		Timeline:      timeline,
	})

	// 安装前历史事件（早于 InstalledAt）-> unknown
	if k, c := r.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientAntigravityApp, TS: 2_000},
		SessionID:    "app-s0",
		SessionStart: 2_000,
	}); k != "" || c != model.ConfidenceUnknown {
		t.Fatalf("pre-install app event must stay unknown, got (%q, %q)", k, c)
	}

	// 安装后但早于首次插件观测（且安装后已有多个账号）-> unknown
	if k, c := r.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientAntigravityApp, TS: 8_000},
		SessionID:    "app-s-pre-plugin",
		SessionStart: 8_000,
	}); k != "" || c != model.ConfidenceUnknown {
		t.Fatalf("pre-plugin app event with multiple accounts must stay unknown, got (%q, %q)", k, c)
	}

	// 插件观测 alice 后的会话 -> inferred(alice)
	if k, c := r.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientAntigravityApp, TS: 20_000},
		SessionID:    "app-s1",
		SessionStart: 15_000,
	}); k != appAlice.Key || c != model.ConfidenceInferred {
		t.Fatalf("post-plugin alice event: got (%q, %q)", k, c)
	}

	// 不跟随策略：在 alice 期间开始的旧会话，切换 bob 后继续发消息仍归 alice
	if k, c := r.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientAntigravityApp, TS: 55_000},
		SessionID:    "app-s1",
		SessionStart: 15_000,
	}); k != appAlice.Key || c != model.ConfidenceInferred {
		t.Fatalf("old app session must not follow switch: got (%q, %q)", k, c)
	}

	// 切换到 bob 后新开的会话 -> inferred(bob)
	if k, c := r.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientAntigravityApp, TS: 55_000},
		SessionID:    "app-s2",
		SessionStart: 50_000,
	}); k != appBob.Key || c != model.ConfidenceInferred {
		t.Fatalf("new session after bob switch: got (%q, %q)", k, c)
	}

	// 插件停机缺口内开始的会话 -> unknown
	if k, c := r.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientAntigravityApp, TS: 180_000},
		SessionID:    "app-s-gap",
		SessionStart: 180_000,
	}); k != "" || c != model.ConfidenceUnknown {
		t.Fatalf("session during plugin gap must stay unknown, got (%q, %q)", k, c)
	}

	// 插件恢复后新开的会话 -> inferred(alice)
	if k, c := r.ResolveEvent(collect.RawEvent{
		Event:        model.Event{Client: model.ClientAntigravityApp, TS: 310_000},
		SessionID:    "app-s3",
		SessionStart: 305_000,
	}); k != appAlice.Key || c != model.ConfidenceInferred {
		t.Fatalf("session after plugin recovery: got (%q, %q)", k, c)
	}
}
