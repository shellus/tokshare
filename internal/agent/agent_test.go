package agent

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tokshare/internal/attribution"
	"tokshare/internal/collect"
	"tokshare/internal/collect/antigravity"
	"tokshare/internal/config"
	"tokshare/internal/hook"
	"tokshare/internal/model"
	"tokshare/internal/protocol"
	"tokshare/internal/sqlitedb"
)

var (
	testAccA = model.LoginAccount(model.ProviderOpenAI, "alice@example.com", "org-a")
	testAccB = model.LoginAccount(model.ProviderOpenAI, "bob@example.com", "org-b")
	testCLI1 = model.LoginAccount(model.ProviderGoogle, "cli1@example.com", "ws-1")
	testCLI2 = model.LoginAccount(model.ProviderGoogle, "cli2@example.com", "ws-2")
)

func makeRawEvent(id string, client model.Client, tsMS int64, input, output int64, sessionID string, sessionStart int64, sourcePath string) collect.RawEvent {
	return collect.RawEvent{
		Event: model.Event{
			EventID:       id,
			TS:            tsMS,
			Client:        client,
			ParserVersion: 1,
			Model:         "gpt-synth-1",
			Tokens: model.Tokens{
				Input:     input,
				Output:    output,
				Reasoning: output / 2,
			},
		},
		SessionID:    sessionID,
		SessionStart: sessionStart,
		SourcePath:   sourcePath,
	}
}

func newTestConfig(targets ...config.Target) *config.Config {
	return &config.Config{
		Version: 1,
		HostID:  "0123456789abcdef0123456789abcdef",
		Targets: targets,
		Update:  config.Update{Policy: "auto", Channel: "stable"},
	}
}

func fastOptions(nowFn func() time.Time) Options {
	return Options{
		ScanInterval:       20 * time.Millisecond,
		UploadMinInterval:  20 * time.Millisecond,
		HeartbeatInterval:  40 * time.Millisecond,
		BackfillBatchDelay: 10 * time.Millisecond,
		InitialBackoff:     15 * time.Millisecond,
		MaxBackoff:         60 * time.Millisecond,
		MaxRateLimitWait:   80 * time.Millisecond,
		AuthRetryInterval:  40 * time.Millisecond,
		ReconcileInterval:  200 * time.Millisecond,
		DowntimeThreshold:  60 * time.Second,
		Now:                nowFn,
	}
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", desc)
}

// 故障表 1：断网、服务端停机 -> 指数退避上限 5 分钟，恢复后补报不丢数据。
func TestFault_NetworkOutageAndBackoffRecovery(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()
	srv.SetMode(modeDown503)

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	col := newFakeCollector(model.ClientCodex, 1)
	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/s1.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("e1", model.ClientCodex, nowMS-2000, 100, 50, "s1", nowMS-5000, "/synth/codex/s1.jsonl"),
			makeRawEvent("e2", model.ClientCodex, nowMS-1000, 200, 80, "s1", nowMS-5000, "/synth/codex/s1.jsonl"),
		},
	})
	accSrc := &fakeAccountSource{client: model.ClientCodex, current: &testAccA}
	cfg := newTestConfig(config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"})

	// 先验证指数退避与 5 分钟上限计算。
	agDefault, err := New(cfg, store, Deps{Collectors: []collect.Collector{col}, AccountSources: []collect.AccountSource{accSrc}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := agDefault.computeBackoff(1); got != 5*time.Second {
		t.Fatalf("backoff(1)=%v, want 5s", got)
	}
	if got := agDefault.computeBackoff(2); got != 10*time.Second {
		t.Fatalf("backoff(2)=%v, want 10s", got)
	}
	if got := agDefault.computeBackoff(10); got != 5*time.Minute {
		t.Fatalf("backoff(10)=%v, want 5m cap", got)
	}

	// 启动快速循环测试断网 -> 恢复补报。
	ag, err := New(cfg, store, Deps{
		Collectors:     []collect.Collector{col},
		AccountSources: []collect.AccountSource{accSrc},
	}, fastOptions(nil))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ag.Run(ctx) }()

	// 等待至少发生 2 次 503 失败。
	waitUntil(t, 2*time.Second, func() bool {
		ic, _ := srv.Stats()
		return ic >= 2
	}, "服务端 503 期间应持续退避重试")

	if cnt, _ := srv.ActiveEventTotals(); cnt != 0 {
		t.Fatalf("停机期间服务端不应有事件，got %d", cnt)
	}

	// 恢复服务 -> 应自动补齐全部事件并触发对账。
	srv.SetMode(modeNormal)
	waitUntil(t, 3*time.Second, func() bool {
		cnt, toks := srv.ActiveEventTotals()
		_, rc := srv.Stats()
		return cnt == 2 && toks == 430 && rc >= 1
	}, "恢复后应补报全部事件并触发对账")

	cancel()
	<-done
}

// 故障表 2：服务端已入库但响应丢失 -> 重发按 event_id 去重，不丢不重。
func TestFault_ServerWroteButResponseLost(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()
	srv.SetDropAfterWriteOnce()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()
	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/s1.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("e-drop-1", model.ClientCodex, nowMS, 300, 100, "s1", nowMS, "/synth/codex/s1.jsonl"),
			makeRawEvent("e-drop-2", model.ClientCodex, nowMS+1, 400, 200, "s1", nowMS, "/synth/codex/s1.jsonl"),
		},
	})
	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// 第一次上报：服务端已写入内存，但连接断开 -> agent 收到错误，事件保持未确认。
	if _, err := ag.SyncTargetOnce(ctx, target); err == nil {
		t.Fatal("响应丢失应返回错误")
	}
	if cnt, toks := srv.ActiveEventTotals(); cnt != 2 || toks != 1000 {
		t.Fatalf("服务端应已入库，got cnt=%d toks=%d", cnt, toks)
	}
	pending, _, err := store.PendingCountForTarget(ctx, TargetID(target.Server, target.Key))
	if err != nil || pending != 2 {
		t.Fatalf("响应丢失后本地应仍保持 2 条未确认，got %d err=%v", pending, err)
	}

	// 第二次重发：服务端按 event_id 幂等去重，合计不变，本地确认归零。
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatalf("重发应成功: %v", err)
	}
	if cnt, toks := srv.ActiveEventTotals(); cnt != 2 || toks != 1000 {
		t.Fatalf("去重后合计应保持 cnt=2 toks=1000，got cnt=%d toks=%d", cnt, toks)
	}
	pending, _, _ = store.PendingCountForTarget(ctx, TargetID(target.Server, target.Key))
	if pending != 0 {
		t.Fatalf("重发成功后 pending 应为 0，got %d", pending)
	}
}

// 故障表 3：鉴权失败或反代误返回 4xx -> 不永久停止，每 10 分钟重试，status 显示错误，恢复后补报。
func TestFault_Auth4xxAndProxy4xxRetriesPeriodically(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()
	srv.SetMode(modeAuth401)

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()
	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/s1.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("e-auth-1", model.ClientCodex, nowMS, 100, 50, "s1", nowMS, "/synth/codex/s1.jsonl"),
		},
	})
	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	cfg := newTestConfig(target)

	// 先验证默认配置下 401/403 返回 10 分钟重试间隔。
	agDefault, err := New(cfg, store, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := agDefault.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := agDefault.SyncTargetOnce(ctx, target)
	if err == nil || res.StatusCode != 401 || res.RetryAfter != 10*time.Minute {
		t.Fatalf("401 应返回 10m 重试间隔，got res=%+v err=%v", res, err)
	}
	// status/LocalReport 必须显示错误。
	rep, err := store.LocalReport(ctx, cfg.Targets)
	if err != nil || len(rep.Targets) != 1 || !strings.Contains(rep.Targets[0].LastError, "401") {
		t.Fatalf("status 应显示 401 错误，got %+v err=%v", rep, err)
	}

	// 验证反代 403 也不永久停止，并在恢复后自动补报。
	srv.SetMode(modeProxy403)
	agFast, err := New(cfg, store, Deps{Collectors: []collect.Collector{col}}, fastOptions(nil))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- agFast.Run(runCtx) }()

	waitUntil(t, 2*time.Second, func() bool {
		ic, _ := srv.Stats()
		return ic >= 3
	}, "4xx 不应永久停止，应周期重试")

	srv.SetMode(modeNormal)
	waitUntil(t, 2*time.Second, func() bool {
		cnt, _ := srv.ActiveEventTotals()
		return cnt == 1
	}, "4xx 恢复后应自动补报")

	cancel()
	<-done
}

// 故障表 4：批次中个别事件/观测非法 -> 逐条隔离并计数，不阻塞其余事件，不引起对账死循环；parser_version 修复后可重发。
func TestFault_PartialBatchRejectionIsolation(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()
	srv.RejectEvent("e-bad", "invalid_model")
	srv.RejectObsPool("bad-pool", "invalid_pool")

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()
	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/s1.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("e-ok-1", model.ClientCodex, nowMS-2000, 100, 50, "s1", nowMS-5000, "/synth/codex/s1.jsonl"),
			makeRawEvent("e-bad", model.ClientCodex, nowMS-1000, 999, 1, "s1", nowMS-5000, "/synth/codex/s1.jsonl"),
			makeRawEvent("e-ok-2", model.ClientCodex, nowMS, 200, 100, "s1", nowMS-5000, "/synth/codex/s1.jsonl"),
		},
		observations: []collect.RawObservation{
			{Obs: model.Observation{Client: model.ClientCodex, QuotaPool: "good-pool", UsedFraction: 0.2, ResetAt: nowMS + 3600_000, ObservedAt: nowMS}, Account: &testAccA},
			{Obs: model.Observation{Client: model.ClientCodex, QuotaPool: "bad-pool", UsedFraction: 0.5, ResetAt: nowMS + 3600_000, ObservedAt: nowMS}, Account: &testAccA},
		},
	})
	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	cfg := newTestConfig(target)
	ag, err := New(cfg, store, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}

	res, err := ag.SyncTargetOnce(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if res.Accepted != 3 || res.Rejected != 2 {
		t.Fatalf("应接受 3 条（2 事件+1 观测）并拒绝 2 条，got %+v", res)
	}
	if cnt, toks := srv.ActiveEventTotals(); cnt != 2 || toks != 450 {
		t.Fatalf("服务端应已保存其余 2 条正常事件，got cnt=%d toks=%d", cnt, toks)
	}
	if srv.ObsCount() != 1 {
		t.Fatalf("服务端应已保存 1 条正常观测，got %d", srv.ObsCount())
	}

	// 再次上报：被拒条目已隔离，pending 必须为 0，不再重发被拒项。
	pending, _, _ := store.PendingCountForTarget(ctx, TargetID(target.Server, target.Key))
	if pending != 0 {
		t.Fatalf("被拒条目隔离后 pending 应为 0，got %d", pending)
	}
	rep, err := store.LocalReport(ctx, cfg.Targets)
	if err != nil || rep.Targets[0].Rejected != 2 {
		t.Fatalf("rejected_count 应为 2，got %+v err=%v", rep.Targets, err)
	}

	// 对账不应因被拒事件误报不一致。
	mismatched, err := ag.ReconcileTargetOnce(ctx, target)
	if err != nil || mismatched != 0 {
		t.Fatalf("被拒事件不应引起对账不一致，got mismatched=%d err=%v", mismatched, err)
	}

	// 若 parser_version 升级修复了 e-bad，允许重新发送并被服务端接受。
	srv.ClearRejectEvent("e-bad")
	col.SetParserVersion(2)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/s1.jsonl",
		modTime: nowMS + 1000,
		events: []collect.RawEvent{
			makeRawEvent("e-ok-1", model.ClientCodex, nowMS-2000, 100, 50, "s1", nowMS-5000, "/synth/codex/s1.jsonl"),
			makeRawEvent("e-bad", model.ClientCodex, nowMS-1000, 500, 100, "s1", nowMS-5000, "/synth/codex/s1.jsonl"),
			makeRawEvent("e-ok-2", model.ClientCodex, nowMS, 200, 100, "s1", nowMS-5000, "/synth/codex/s1.jsonl"),
		},
	})
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatal(err)
	}
	if cnt, toks := srv.ActiveEventTotals(); cnt != 3 || toks != 1050 {
		t.Fatalf("修复后 e-bad 应被重新上报并接受，got cnt=%d toks=%d", cnt, toks)
	}
}

// 故障表 5：agent 停止期间使用了 AI 且发生换账号 -> 重启从游标继续，有日志按日志，无日志标 unknown，不换账号视为连续。
func TestFault_AgentStoppedDuringAIUsageAndSwitch(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	dbPath, bakPath := filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak")

	t0 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(t0.UnixMilli())
	nowFn := func() time.Time { return time.UnixMilli(clock.Load()) }

	codexCol := newFakeCollector(model.ClientCodex, 1)
	cliCol := newFakeCollector(model.ClientAntigravityCLI, 1)
	codexAcc := &fakeAccountSource{client: model.ClientCodex, current: &testAccA}
	cliAcc := &fakeAccountSource{client: model.ClientAntigravityCLI, current: &testCLI1}
	cliLog := &fakeSwitchLog{client: model.ClientAntigravityCLI}

	codexCol.SetSource(&fakeSourceData{
		path:    "/synth/codex/a.jsonl",
		modTime: t0.UnixMilli(),
		events: []collect.RawEvent{
			makeRawEvent("codex-before", model.ClientCodex, t0.UnixMilli(), 100, 20, "cs1", t0.UnixMilli(), "/synth/codex/a.jsonl"),
		},
	})
	cliCol.SetSource(&fakeSourceData{
		path:    "/synth/cli/a.jsonl",
		modTime: t0.UnixMilli(),
		events: []collect.RawEvent{
			makeRawEvent("cli-before", model.ClientAntigravityCLI, t0.UnixMilli(), 100, 20, "gs1", t0.UnixMilli(), "/synth/cli/a.jsonl"),
		},
	})

	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	cfg := newTestConfig(target)
	deps := Deps{
		Collectors:     []collect.Collector{codexCol, cliCol},
		AccountSources: []collect.AccountSource{codexAcc, cliAcc},
		SwitchLogs:     []collect.SwitchLog{cliLog},
		FollowsSwitch:  map[model.Client]bool{model.ClientCodex: true, model.ClientAntigravityCLI: true},
	}

	// 第一阶段：agent 启动、扫描并上报，然后停止。
	store1, err := OpenStore(dbPath, bakPath)
	if err != nil {
		t.Fatal(err)
	}
	ag1, err := New(cfg, store1, deps, Options{Now: nowFn, DowntimeThreshold: 60 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := ag1.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	store1.Close()

	// agent 停止 10 分钟：期间两个客户端都切换了账号并产生了新用量。
	tMid1 := t0.Add(3 * time.Minute).UnixMilli()
	tSwitch := t0.Add(5 * time.Minute).UnixMilli()
	tMid2 := t0.Add(7 * time.Minute).UnixMilli()
	tRestart := t0.Add(10 * time.Minute).UnixMilli()

	codexAcc.Set(&testAccB)
	cliAcc.Set(&testCLI2)
	cliLog.Add(collect.AccountSwitch{At: tSwitch, Account: &testCLI2})

	codexCol.SetSource(&fakeSourceData{
		path:    "/synth/codex/a.jsonl",
		modTime: tRestart,
		events: []collect.RawEvent{
			makeRawEvent("codex-before", model.ClientCodex, t0.UnixMilli(), 100, 20, "cs1", t0.UnixMilli(), "/synth/codex/a.jsonl"),
			makeRawEvent("codex-during", model.ClientCodex, tMid1, 200, 40, "cs2", tMid1, "/synth/codex/a.jsonl"),
			makeRawEvent("codex-after", model.ClientCodex, tRestart+1000, 300, 60, "cs3", tRestart, "/synth/codex/a.jsonl"),
		},
	})
	cliCol.SetSource(&fakeSourceData{
		path:    "/synth/cli/a.jsonl",
		modTime: tRestart,
		events: []collect.RawEvent{
			makeRawEvent("cli-before", model.ClientAntigravityCLI, t0.UnixMilli(), 100, 20, "gs1", t0.UnixMilli(), "/synth/cli/a.jsonl"),
			makeRawEvent("cli-during-1", model.ClientAntigravityCLI, tMid1, 150, 30, "gs2", tMid1, "/synth/cli/a.jsonl"),
			makeRawEvent("cli-during-2", model.ClientAntigravityCLI, tMid2, 250, 50, "gs3", tMid2, "/synth/cli/a.jsonl"),
		},
	})

	// 第二阶段：agent 重启，继续从游标读取并上报。
	clock.Store(tRestart)
	store2, err := OpenStore(dbPath, bakPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store2.Close()
	ag2, err := New(cfg, store2, deps, Options{Now: nowFn, DowntimeThreshold: 60 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := ag2.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// 验证 Codex（无切换日志）：停机期间事件为 unknown，重启后为 B。
	if ev, ok := srv.GetEvent("codex-during"); !ok || ev.AccountRef != "" || ev.Confidence != model.ConfidenceUnknown {
		t.Fatalf("Codex 停机期间换号应标 unknown，got %+v ok=%v", ev, ok)
	}
	if ev, ok := srv.GetEvent("codex-after"); !ok || ev.AccountRef != testAccB.Key || ev.Confidence != model.ConfidenceInferred {
		t.Fatalf("Codex 重启后应归新账号 B，got %+v ok=%v", ev, ok)
	}

	// 验证 Antigravity CLI（有 applyAuthResult 切换日志）：tMid1 归 CLI1，tMid2 归 CLI2。
	if ev, ok := srv.GetEvent("cli-during-1"); !ok || ev.AccountRef != testCLI1.Key {
		t.Fatalf("CLI 切换前停机事件应归 CLI1，got %+v ok=%v", ev, ok)
	}
	if ev, ok := srv.GetEvent("cli-during-2"); !ok || ev.AccountRef != testCLI2.Key {
		t.Fatalf("CLI 切换后停机事件应归 CLI2，got %+v ok=%v", ev, ok)
	}
}

// 故障表 6：本地状态库损坏 -> 自动重建并全量重扫，服务端去重后合计不变；版本更高时拒绝打开不销毁。
func TestFault_CorruptStateDBRebuildAndDedupe(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	dbPath, bakPath := filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak")
	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()

	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/s1.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("e-c1", model.ClientCodex, nowMS-1000, 100, 50, "s1", nowMS-2000, "/synth/codex/s1.jsonl"),
			makeRawEvent("e-c2", model.ClientCodex, nowMS, 200, 100, "s1", nowMS-2000, "/synth/codex/s1.jsonl"),
		},
	})
	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	cfg := newTestConfig(target)
	ctx := context.Background()

	// 首次运行并上报。
	store1, err := OpenStore(dbPath, bakPath)
	if err != nil {
		t.Fatal(err)
	}
	ag1, err := New(cfg, store1, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ag1.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	store1.Close()

	// 故意写垃圾字节破坏 state.db。
	if err := os.WriteFile(dbPath, []byte("THIS IS NOT A VALID SQLITE DATABASE FILE!!!"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 重新打开：必须自动检测损坏并重建（Rebuilt=true）。
	store2, err := OpenStore(dbPath, bakPath)
	if err != nil {
		t.Fatalf("损坏库应自动重建而非失败: %v", err)
	}
	if !store2.Rebuilt {
		t.Fatal("期望 store2.Rebuilt == true")
	}

	// 全量重扫并重发 -> 服务端去重后合计完全不变。
	ag2, err := New(cfg, store2, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ag2.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	store2.Close()

	if cnt, toks := srv.ActiveEventTotals(); cnt != 2 || toks != 450 {
		t.Fatalf("重建重扫后服务端合计应保持 cnt=2 toks=450，got cnt=%d toks=%d", cnt, toks)
	}

	// 额外验证：若数据库 user_version 高于当前程序（OTA 降级保护），必须拒绝打开，不得误当损坏删除。
	rawDB, err := sqlitedb.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec("PRAGMA user_version = 999"); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	rawDB.Close()

	if _, err := OpenStore(dbPath, bakPath); err == nil {
		t.Fatal("user_version 高于程序支持时必须拒绝打开，不可重建")
	}
}

// 故障表 7：服务端丢数据（如从旧备份恢复）-> 对账发现不一致日期后自动重发恢复。
func TestFault_ServerDataLossRollbackAndReconcile(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	day1 := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC).UnixMilli()
	day2 := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC).UnixMilli()
	day3 := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()

	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/hist.jsonl",
		modTime: day3,
		events: []collect.RawEvent{
			makeRawEvent("e-d1", model.ClientCodex, day1, 100, 10, "s1", day1, "/synth/codex/hist.jsonl"),
			makeRawEvent("e-d2-a", model.ClientCodex, day2, 200, 20, "s2", day2, "/synth/codex/hist.jsonl"),
			makeRawEvent("e-d2-b", model.ClientCodex, day2+1000, 300, 30, "s2", day2, "/synth/codex/hist.jsonl"),
			makeRawEvent("e-d3", model.ClientCodex, day3, 400, 40, "s3", day3, "/synth/codex/hist.jsonl"),
		},
	})
	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if cnt, toks := srv.ActiveEventTotals(); cnt != 4 || toks != 1100 {
		t.Fatalf("初次上报合计错误: cnt=%d toks=%d", cnt, toks)
	}

	// 模拟服务端从旧备份恢复，丢失 2026-11-09 的全部数据。
	lost := srv.DeleteEventsOnDay("2026-11-09")
	if lost != 2 {
		t.Fatalf("应删除 2 条，got %d", lost)
	}

	// 执行对账 -> 应发现 1 个不一致日期并重置其 ack。
	mismatched, err := ag.ReconcileTargetOnce(ctx, target)
	if err != nil || mismatched != 1 {
		t.Fatalf("对账应发现 1 个不一致日期，got mismatched=%d err=%v", mismatched, err)
	}
	pending, _, _ := store.PendingCountForTarget(ctx, TargetID(target.Server, target.Key))
	if pending != 2 {
		t.Fatalf("重置后应有 2 条待重发，got %d", pending)
	}

	// 再次上报 -> 丢失的 2 条全部恢复，再次对账一致。
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatal(err)
	}
	if cnt, toks := srv.ActiveEventTotals(); cnt != 4 || toks != 1100 {
		t.Fatalf("补发后服务端应完全恢复: cnt=%d toks=%d", cnt, toks)
	}
	if m2, err := ag.ReconcileTargetOnce(ctx, target); err != nil || m2 != 0 {
		t.Fatalf("恢复后对账应完全一致，got %d err=%v", m2, err)
	}
}

// 服务端快速回滚到旧备份：停机短于心跳、agent 没有任何失败请求，仅凭启动标识变化即对账补齐；标识不变时不重复对账。
func TestFault_QuickRollbackDetectedByBootID(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()
	srv.mu.Lock()
	srv.bootID = "boot-1"
	srv.mu.Unlock()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ts := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC).UnixMilli()
	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/boot.jsonl",
		modTime: ts,
		events:  []collect.RawEvent{makeRawEvent("e1", model.ClientCodex, ts, 100, 10, "s1", ts, "/synth/codex/boot.jsonl")},
	})
	opts := fastOptions(nil)
	opts.ReconcileInterval = time.Hour
	ag, err := New(newTestConfig(config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}), store, Deps{Collectors: []collect.Collector{col}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ag.Run(ctx) }()
	defer func() { cancel(); <-done }()

	waitUntil(t, 5*time.Second, func() bool {
		cnt, _ := srv.ActiveEventTotals()
		_, rc := srv.Stats()
		return cnt == 1 && rc >= 1
	}, "首次上报与对账")
	time.Sleep(200 * time.Millisecond) // 多个心跳周期
	if _, rc := srv.Stats(); rc != 1 {
		t.Fatalf("启动标识未变时不应重复对账，got %d", rc)
	}

	if lost := srv.DeleteEventsOnDay("2026-11-09"); lost != 1 {
		t.Fatalf("应删除 1 条，got %d", lost)
	}
	srv.mu.Lock()
	srv.bootID = "boot-2"
	srv.mu.Unlock()
	waitUntil(t, 5*time.Second, func() bool {
		cnt, _ := srv.ActiveEventTotals()
		return cnt == 1
	}, "启动标识变化后应对账补齐")
}

// 故障表 8 + 429 + 心跳新版本通知：426 保留本地事件并立即触发 OTA；429 遵守 Retry-After；心跳带新版本通知 OTA。
func TestFault_Protocol426_429_AndHeartbeatOTA(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()
	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/s1.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("e-426", model.ClientCodex, nowMS, 100, 50, "s1", nowMS, "/synth/codex/s1.jsonl"),
		},
	})
	updater := &fakeUpdater{statusText: "ok"}
	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	cfg := newTestConfig(target)
	ag, err := New(cfg, store, Deps{
		Collectors:   []collect.Collector{col},
		Updater:      updater,
		AgentVersion: "v1.0.0",
	}, Options{})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// 1. 426 Upgrade Required -> 立即触发 OnUpgradeRequired，事件保留在本地。
	srv.SetMode(modeUpgrade426)
	res, err := ag.SyncTargetOnce(ctx, target)
	if err == nil || !res.UpgradeNeeded || res.StatusCode != 426 {
		t.Fatalf("应返回 426 UpgradeNeeded，got res=%+v err=%v", res, err)
	}
	updater.mu.Lock()
	got426 := len(updater.upgrade426)
	updater.mu.Unlock()
	if got426 != 1 {
		t.Fatalf("426 应立即触发 OTA，got calls=%d", got426)
	}
	pending, _, _ := store.PendingCountForTarget(ctx, TargetID(target.Server, target.Key))
	if pending != 1 {
		t.Fatalf("426 后事件必须留在本地，got pending=%d", pending)
	}

	// 2. 429 Too Many Requests 带 Retry-After: 120。
	srv.SetMode(modeRateLimit429)
	srv.SetRetryAfter("120")
	res, err = ag.SyncTargetOnce(ctx, target)
	if err == nil || res.StatusCode != 429 || res.RetryAfter != 120*time.Second {
		t.Fatalf("429 应遵循 Retry-After=120s，got res=%+v err=%v", res, err)
	}

	// 3. 恢复正常并返回新版本 -> 触发 OnHeartbeatVersion 并补报本地留存的事件。
	srv.SetMode(modeNormal)
	srv.SetLatestVersion(map[string]string{"stable": "v1.2.0", "beta": "v1.3.0-beta.1"})
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatalf("恢复后上报应成功: %v", err)
	}
	if cnt, _ := srv.ActiveEventTotals(); cnt != 1 {
		t.Fatalf("426/429 后留存事件应成功补报，got %d", cnt)
	}
	updater.mu.Lock()
	hbLen := len(updater.heartbeatLatest)
	var stableVer string
	if hbLen > 0 {
		stableVer = updater.heartbeatLatest[0]["stable"]
	}
	updater.mu.Unlock()
	if hbLen != 1 || stableVer != "v1.2.0" {
		t.Fatalf("心跳新版本应触发 OTA 通知，got len=%d stable=%q", hbLen, stableVer)
	}
}

// 多目标隔离：单目标故障不影响另一目标正常上报，故障目标恢复后独立补齐全部历史。
func TestMultiTarget_SingleTargetFailureDoesNotAffectOthers(t *testing.T) {
	srvA := newFakeServer("KEY-A")
	defer srvA.Close()
	srvB := newFakeServer("KEY-B")
	defer srvB.Close()

	srvA.SetMode(modeDown503) // 目标 A 不可达

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()
	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/m.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("e-m1", model.ClientCodex, nowMS-1000, 100, 50, "s1", nowMS-2000, "/synth/codex/m.jsonl"),
			makeRawEvent("e-m2", model.ClientCodex, nowMS, 200, 100, "s1", nowMS-2000, "/synth/codex/m.jsonl"),
		},
	})

	cfg := newTestConfig(
		config.Target{Server: srvA.URL(), Key: "KEY-A"},
		config.Target{Server: srvB.URL(), Key: "KEY-B"},
	)
	updater := &fakeUpdater{}
	ag, err := New(cfg, store, Deps{
		Collectors: []collect.Collector{col},
		Updater:    updater,
	}, fastOptions(nil))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ag.Run(ctx) }()

	// 目标 B 立即收到全部数据，不受目标 A 故障影响。
	waitUntil(t, 2*time.Second, func() bool {
		cnt, toks := srvB.ActiveEventTotals()
		return cnt == 2 && toks == 450
	}, "目标 B 应在目标 A 故障时正常收齐数据")

	if cntA, _ := srvA.ActiveEventTotals(); cntA != 0 {
		t.Fatalf("目标 A 故障期间应为 0，got %d", cntA)
	}
	updater.mu.Lock()
	healthy := updater.healthyCalled
	updater.mu.Unlock()
	if healthy != 1 {
		t.Fatalf("首次本地扫描完成后应写健康标记，got %d", healthy)
	}

	// 目标 A 恢复后自动补齐全部数据。
	srvA.SetMode(modeNormal)
	waitUntil(t, 3*time.Second, func() bool {
		cnt, toks := srvA.ActiveEventTotals()
		return cnt == 2 && toks == 450
	}, "目标 A 恢复后应独立补齐全部历史")

	cancel()
	<-done
}

// 历史补录新到旧、实时优先、MaxItems 与 MaxBodyBytes（gzip 前后 <= 1 MiB）限制。
func TestBackfill_NewestToOldest_RealtimePriority_AndLimits(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	baseTS := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	const totalHist = 2200 // 超过单批 MaxItems=2000
	histEvents := make([]collect.RawEvent, totalHist)
	for i := 0; i < totalHist; i++ {
		ts := baseTS + int64(i)*1000
		histEvents[i] = makeRawEvent(fmt.Sprintf("hist-%04d", i), model.ClientCodex, ts, 10, 5, "s-hist", baseTS, "/synth/codex/hist.jsonl")
	}
	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/hist.jsonl",
		modTime: baseTS + int64(totalHist)*1000,
		events:  histEvents,
		observations: []collect.RawObservation{
			{Obs: model.Observation{Client: model.ClientCodex, QuotaPool: "5h", UsedFraction: 0.3, ResetAt: baseTS + 99999999, ObservedAt: baseTS + 5000000}, Account: &testAccA},
		},
	})

	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// 第一批上报：应最多发送 MaxItems (1 obs + 1999 events = 2000)，且按 ts 从新到旧！
	res1, err := ag.SyncTargetOnce(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if res1.SentEvents+res1.SentObs != protocol.MaxItems {
		t.Fatalf("第一批应满批 %d 条，got events=%d obs=%d", protocol.MaxItems, res1.SentEvents, res1.SentObs)
	}
	if !res1.HitCap {
		t.Fatal("第一批应标记 HitCap=true")
	}
	srv.mu.Lock()
	batch1 := srv.batches[0]
	srv.mu.Unlock()
	if len(batch1.Events) < 2 || batch1.Events[0].TS <= batch1.Events[len(batch1.Events)-1].TS {
		t.Fatalf("补录顺序必须新到旧，首条 ts=%d 末条 ts=%d", batch1.Events[0].TS, batch1.Events[len(batch1.Events)-1].TS)
	}
	if batch1.Events[0].EventID != "hist-2199" {
		t.Fatalf("第一条应为最新历史事件 hist-2199，got %s", batch1.Events[0].EventID)
	}

	// 补录中途产生一条实时新事件 -> 下一批必须排在剩余旧历史前面（实时优先）！
	rtTS := baseTS + 10_000_000
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/rt.jsonl",
		modTime: rtTS,
		events: []collect.RawEvent{
			makeRawEvent("realtime-now", model.ClientCodex, rtTS, 50, 50, "s-rt", rtTS, "/synth/codex/rt.jsonl"),
		},
	})
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}

	res2, err := ag.SyncTargetOnce(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	if res2.SentEvents != totalHist-res1.SentEvents+1 {
		t.Fatalf("第二批应发完剩余历史 + 1 条实时，got %d", res2.SentEvents)
	}
	srv.mu.Lock()
	batch2 := srv.batches[1]
	maxRaw, maxGZ, maxItems := srv.maxRawBytes, srv.maxGzipBytes, srv.maxBatchItems
	srv.mu.Unlock()
	if batch2.Events[0].EventID != "realtime-now" {
		t.Fatalf("实时事件必须优先于剩余旧历史发送，got first=%s", batch2.Events[0].EventID)
	}
	if maxRaw > protocol.MaxBodyBytes || maxGZ > protocol.MaxBodyBytes || maxItems > protocol.MaxItems {
		t.Fatalf("超出协议上限: raw=%d gz=%d items=%d", maxRaw, maxGZ, maxItems)
	}
}

// 验证超大事件导致 rawJSON 超过 1 MiB 时自动二分拆批（gzip 前后均不超过 1 MiB）。
func TestBatchBodySizeSplitUnder1MiB(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// 构造 600 条每条 ~3KB 的事件（总 rawJSON ~1.8MB > 1 MiB，但条数 < 2000），触发按字节拆批。
	baseTS := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	longModel := "model-" + strings.Repeat("x", 2800)
	evs := make([]collect.RawEvent, 600)
	for i := range evs {
		re := makeRawEvent(fmt.Sprintf("big-%04d", i), model.ClientClaudeCode, baseTS+int64(i)*1000, 10, 10, "s", baseTS, "/synth/big.jsonl")
		re.Event.Model = longModel
		evs[i] = re
	}
	col := newFakeCollector(model.ClientClaudeCode, 1)
	col.SetSource(&fakeSourceData{path: "/synth/big.jsonl", modTime: baseTS, events: evs})

	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}

	batches := 0
	for {
		pending, _, _ := store.PendingCountForTarget(ctx, TargetID(target.Server, target.Key))
		if pending == 0 {
			break
		}
		if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
			t.Fatal(err)
		}
		batches++
		if batches > 20 {
			t.Fatal("拆批次数过多")
		}
	}
	if batches < 2 {
		t.Fatalf("应拆成至少 2 批以满足 1 MiB 上限，got %d 批", batches)
	}
	if cnt, _ := srv.ActiveEventTotals(); cnt != 600 {
		t.Fatalf("拆批后应完整送达 600 条，got %d", cnt)
	}
	srv.mu.Lock()
	maxRaw, maxGZ := srv.maxRawBytes, srv.maxGzipBytes
	srv.mu.Unlock()
	if maxRaw > protocol.MaxBodyBytes || maxGZ > protocol.MaxBodyBytes {
		t.Fatalf("超过 1 MiB 限制: maxRaw=%d maxGZ=%d", maxRaw, maxGZ)
	}
}

// 解析更正与删除：parser_version 升级后重扫仍存在的源文件，更正 token、标记 deleted，
// 源文件已不存在的事件不动，对账不含已删除事件。
func TestParserVersionUpgrade_CorrectionAndDeleted(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()
	col := newFakeCollector(model.ClientAntigravityCLI, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/cli/exists.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("e-fix", model.ClientAntigravityCLI, nowMS-3000, 1000, 500, "s1", nowMS-5000, "/synth/cli/exists.jsonl"), // v1 多算了，v2 应改小
			makeRawEvent("e-same", model.ClientAntigravityCLI, nowMS-2000, 200, 100, "s1", nowMS-5000, "/synth/cli/exists.jsonl"), // v2 不变
			makeRawEvent("e-drop", model.ClientAntigravityCLI, nowMS-1000, 400, 200, "s1", nowMS-5000, "/synth/cli/exists.jsonl"), // v2 判定不应存在 -> deleted
		},
	})
	col.SetSource(&fakeSourceData{
		path:    "/synth/cli/gone.jsonl",
		modTime: nowMS - 10_000,
		events: []collect.RawEvent{
			makeRawEvent("e-gone-src", model.ClientAntigravityCLI, nowMS-10_000, 300, 100, "s0", nowMS-15_000, "/synth/cli/gone.jsonl"),
		},
	})

	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if cnt, toks := srv.ActiveEventTotals(); cnt != 4 || toks != 2800 {
		t.Fatalf("v1 上报合计错误: cnt=%d toks=%d", cnt, toks)
	}

	// 升级到 parser_version=2：gone.jsonl 已被清理；exists.jsonl 修复 e-fix 并去掉 e-drop。
	col.RemoveSource("/synth/cli/gone.jsonl")
	col.SetParserVersion(2)
	col.SetSource(&fakeSourceData{
		path:    "/synth/cli/exists.jsonl",
		modTime: nowMS, // 即使 mtime 未变，parser_version 升级也必须强制重扫！
		events: []collect.RawEvent{
			makeRawEvent("e-fix", model.ClientAntigravityCLI, nowMS-3000, 600, 200, "s1", nowMS-5000, "/synth/cli/exists.jsonl"),
			makeRawEvent("e-same", model.ClientAntigravityCLI, nowMS-2000, 200, 100, "s1", nowMS-5000, "/synth/cli/exists.jsonl"),
		},
	})

	sum, err := ag.ScanOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sum.EventsDeleted != 1 || sum.EventsCorrected < 2 {
		t.Fatalf("应有 1 条删除和至少 2 条更正，got %+v", sum)
	}
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatal(err)
	}

	// 验证服务端状态：
	// e-fix = 800 (v2 整条覆盖为更小值)
	// e-same = 300
	// e-drop = deleted (不计入合计)
	// e-gone-src = 400 (源文件不存在，保持不动！)
	// 有效合计：3 条，800 + 300 + 400 = 1500
	if cnt, toks := srv.ActiveEventTotals(); cnt != 3 || toks != 1500 {
		t.Fatalf("v2 更正后服务端合计错误: cnt=%d toks=%d, want 3 / 1500", cnt, toks)
	}
	if ev, ok := srv.GetEvent("e-fix"); !ok || ev.ParserVersion != 2 || ev.Tokens.Total() != 800 {
		t.Fatalf("e-fix 未被 v2 覆盖: %+v", ev)
	}
	if ev, ok := srv.GetEvent("e-drop"); !ok || !ev.Deleted || ev.ParserVersion != 2 {
		t.Fatalf("e-drop 未标记 deleted: %+v", ev)
	}
	if ev, ok := srv.GetEvent("e-gone-src"); !ok || ev.Deleted || ev.Tokens.Total() != 400 {
		t.Fatalf("已消失源文件的事件不应被删除或修改: %+v", ev)
	}

	// 对账合计不含已删除事件，应完全一致。
	if m, err := ag.ReconcileTargetOnce(ctx, target); err != nil || m != 0 {
		t.Fatalf("更正与删除后对账应完全一致，got mismatched=%d err=%v", m, err)
	}
}

// 中途换账号（不跟随切换 vs 跟随切换）、观测丢弃、以及迟到 statusLine 触发归属提升与补发。
func TestMidSessionSwitchAndAttributionUpgrade(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	t0 := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(t0.UnixMilli())
	nowFn := func() time.Time { return time.UnixMilli(clock.Load()) }

	col := newFakeCollector(model.ClientCodex, 1)
	accSrc := &fakeAccountSource{client: model.ClientCodex, current: &testAccA}
	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}

	// 配置 Codex 为不跟随切换（旧会话保持开始时的账号 A）。
	ag, err := New(newTestConfig(target), store, Deps{
		Collectors:     []collect.Collector{col},
		AccountSources: []collect.AccountSource{accSrc},
		FollowsSwitch:  map[model.Client]bool{model.ClientCodex: false},
	}, Options{Now: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// t0：账号 A，旧会话 s-old 开始并产生事件 1（此时为 inferred）。
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/s-old.jsonl",
		modTime: t0.UnixMilli(),
		events: []collect.RawEvent{
			makeRawEvent("e-before", model.ClientCodex, t0.UnixMilli()+1000, 100, 50, "s-old", t0.UnixMilli(), "/synth/codex/s-old.jsonl"),
		},
	})
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if ev, _ := srv.GetEvent("e-before"); ev.AccountRef != testAccA.Key || ev.Confidence != model.ConfidenceInferred {
		t.Fatalf("切换前应为 (A, inferred)，got (%q, %q)", ev.AccountRef, ev.Confidence)
	}

	// t0+10s：中途切换到账号 B。旧会话 s-old 继续产生事件 2 和一条无自带账号的配额观测；新会话 s-new 产生事件 3。
	tSwitch := t0.Add(10 * time.Second).UnixMilli()
	clock.Store(tSwitch)
	accSrc.Set(&testAccB)

	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/s-old.jsonl",
		modTime: tSwitch + 2000,
		events: []collect.RawEvent{
			makeRawEvent("e-before", model.ClientCodex, t0.UnixMilli()+1000, 100, 50, "s-old", t0.UnixMilli(), "/synth/codex/s-old.jsonl"),
			makeRawEvent("e-old-after-switch", model.ClientCodex, tSwitch+1000, 200, 50, "s-old", t0.UnixMilli(), "/synth/codex/s-old.jsonl"),
		},
		observations: []collect.RawObservation{
			// 来自切换前已开始的旧会话、无自带账号 -> 必须丢弃！
			{
				Obs:          model.Observation{Client: model.ClientCodex, QuotaPool: "5h", UsedFraction: 0.88, ResetAt: tSwitch + 3600_000, ObservedAt: tSwitch + 1500},
				SessionID:    "s-old",
				SessionStart: t0.UnixMilli(),
				Account:      nil,
			},
		},
	})
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/s-new.jsonl",
		modTime: tSwitch + 2000,
		events: []collect.RawEvent{
			makeRawEvent("e-new-after-switch", model.ClientCodex, tSwitch+2000, 300, 50, "s-new", tSwitch+500, "/synth/codex/s-new.jsonl"),
		},
		// 新会话收到 statusLine 直接证据 -> 归属为 exact！
		sessions: []collect.SessionAccount{
			{Client: model.ClientCodex, SessionID: "s-new", At: tSwitch + 1800, Account: testAccB},
		},
	})
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}

	if ev, _ := srv.GetEvent("e-old-after-switch"); ev.AccountRef != testAccA.Key {
		t.Fatalf("不跟随切换时，旧会话切换后事件仍应归 A，got %q", ev.AccountRef)
	}
	if ev, _ := srv.GetEvent("e-new-after-switch"); ev.AccountRef != testAccB.Key || ev.Confidence != model.ConfidenceExact {
		t.Fatalf("新会话应归 (B, exact)，got (%q, %q)", ev.AccountRef, ev.Confidence)
	}
	if srv.ObsCount() != 0 {
		t.Fatalf("来自切换前旧会话且无自带账号的观测必须丢弃，got %d", srv.ObsCount())
	}

	// 稍后 s-old 迟到的 statusLine 证据到达 -> 触发 e-before 与 e-old-after-switch 从 inferred 提升为 exact 并重新上报！
	clock.Store(tSwitch + 10_000)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/s-old-sl.jsonl",
		modTime: tSwitch + 10_000,
		sessions: []collect.SessionAccount{
			{Client: model.ClientCodex, SessionID: "s-old", At: t0.UnixMilli() + 500, Account: testAccA},
		},
	})
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if ev, _ := srv.GetEvent("e-before"); ev.Confidence != model.ConfidenceExact {
		t.Fatalf("迟到 statusLine 应将 e-before 提升为 exact 并补发到服务端，got %q", ev.Confidence)
	}
}

// 时钟偏差：采集时记录偏差，后续时钟恢复后重发/补报时仍保留原采集时的 clock_offset。
func TestClockOffsetEstimationAndPreservation(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()
	// 服务端比本机慢 5 分钟 => 本机时钟 - 服务端时钟 ≈ +300_000 ms。
	srv.SetClockSkewMS(-300_000)

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	col := newFakeCollector(model.ClientCodex, 1)
	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 首次心跳学习时钟偏差。
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatal(err)
	}
	off := ag.ClockOffsetMS()
	if off < 295_000 || off > 305_000 {
		t.Fatalf("估算时钟偏差应接近 +300000ms，got %d", off)
	}

	// 在时钟偏差为 +5min 时采集事件 e1（暂不上报）。
	nowMS := time.Now().UnixMilli()
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/clk.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("e-skewed", model.ClientCodex, nowMS, 100, 50, "s1", nowMS, "/synth/codex/clk.jsonl"),
		},
	})
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// 之后本机时钟校对了（偏差变回 0），此时补报 e-skewed：
	// e-skewed 必须仍携带采集时的 +300000ms 偏差！
	srv.SetClockSkewMS(0)
	ag.SetClockOffsetMS(ctx, 0)
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatal(err)
	}
	ev, ok := srv.GetEvent("e-skewed")
	if !ok || ev.ClockOffset < 295_000 || ev.ClockOffset > 305_000 {
		t.Fatalf("补报事件必须保留采集时的 clock_offset ≈ +300000ms，got %+v", ev)
	}
}

// 隐私约束验证：上报载荷不含原始 SessionID 与本地 SourcePath，Session 必须为短哈希。
func TestPrivacy_NoRawSessionIDOrSourcePathUploaded(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	secretSession := "raw-secret-session-id-should-never-leave-host"
	secretPath := "/home/synth/private/work/dir/transcript.jsonl"
	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()

	col := newFakeCollector(model.ClientClaudeCode, 1)
	col.SetSource(&fakeSourceData{
		path:    secretPath,
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("e-priv", model.ClientClaudeCode, nowMS, 100, 50, secretSession, nowMS, secretPath),
		},
	})
	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ag.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()
	for _, body := range srv.rawBodies {
		if bytes.Contains(body, []byte(secretSession)) {
			t.Fatal("上报载荷不得包含原始 SessionID")
		}
		if bytes.Contains(body, []byte(secretPath)) {
			t.Fatal("上报载荷不得包含本地 SourcePath")
		}
	}
	ev := srv.events["e-priv"]
	if ev.Session != model.SessionHash(secretSession) {
		t.Fatalf("上报的 Session 必须为 SessionHash，got %q want %q", ev.Session, model.SessionHash(secretSession))
	}
}

// 本机 manual“最近 7 天是否一直用当前账号”与后续 exact 覆盖验证。
func TestManual7DaysRuleAndUpgradeToExact(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	installNow := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return installNow }
	twoDaysAgo := installNow.Add(-48 * time.Hour).UnixMilli()
	tenDaysAgo := installNow.Add(-10 * 24 * time.Hour).UnixMilli()

	col := newFakeCollector(model.ClientClaudeCode, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/claude/old.jsonl",
		modTime: twoDaysAgo,
		events: []collect.RawEvent{
			makeRawEvent("e-2d", model.ClientClaudeCode, twoDaysAgo, 100, 50, "s-2d", twoDaysAgo, "/synth/claude/old.jsonl"),
			makeRawEvent("e-10d", model.ClientClaudeCode, tenDaysAgo, 200, 50, "s-10d", tenDaysAgo, "/synth/claude/old.jsonl"),
		},
	})

	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, Deps{Collectors: []collect.Collector{col}}, Options{Now: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// 安装前历史初始均为 unknown。
	if ev, _ := srv.GetEvent("e-2d"); ev.Confidence != model.ConfidenceUnknown || ev.AccountRef != "" {
		t.Fatalf("安装前历史初始应为 unknown，got (%q, %q)", ev.AccountRef, ev.Confidence)
	}

	// 用户确认“最近 7 天一直用当前账号”-> 写入 manual 规则并重算。
	if err := store.UpsertAccount(ctx, testAccA); err != nil {
		t.Fatal(err)
	}
	if err := store.AddManualRule(ctx, attribution.NewRecent7DaysRule(model.ClientClaudeCode, testAccA.Key, installNow.UnixMilli())); err != nil {
		t.Fatal(err)
	}
	updated, err := ag.ReattributeAll(ctx)
	if err != nil || updated != 1 {
		t.Fatalf("应仅更新 7 天内的 1 条事件，got updated=%d err=%v", updated, err)
	}
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatal(err)
	}
	if ev, _ := srv.GetEvent("e-2d"); ev.AccountRef != testAccA.Key || ev.Confidence != model.ConfidenceManual {
		t.Fatalf("2 天前事件应升级为 (A, manual)，got (%q, %q)", ev.AccountRef, ev.Confidence)
	}
	if ev, _ := srv.GetEvent("e-10d"); ev.Confidence != model.ConfidenceUnknown {
		t.Fatalf("10 天前事件应保持 unknown，got %q", ev.Confidence)
	}

	// 后续若采集到更可靠的 exact 归属，必须覆盖 manual。
	col.SetSource(&fakeSourceData{
		path:    "/synth/claude/sl.jsonl",
		modTime: installNow.UnixMilli(),
		sessions: []collect.SessionAccount{
			{Client: model.ClientClaudeCode, SessionID: "s-2d", At: twoDaysAgo, Account: testAccB},
		},
	})
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if ev, _ := srv.GetEvent("e-2d"); ev.AccountRef != testAccB.Key || ev.Confidence != model.ConfidenceExact {
		t.Fatalf("exact 应覆盖 manual，got (%q, %q)", ev.AccountRef, ev.Confidence)
	}
}

// 运行中动态添加新目标到 config.yaml，agent 自动启动新目标并补齐全部历史。
func TestDynamicConfigReloadAddsNewTarget(t *testing.T) {
	srv1 := newFakeServer("KEY-1")
	defer srv1.Close()
	srv2 := newFakeServer("KEY-2")
	defer srv2.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfg := newTestConfig(config.Target{Server: srv1.URL(), Key: "KEY-1"})
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()
	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/r.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("e-dyn-1", model.ClientCodex, nowMS, 120, 30, "s1", nowMS, "/synth/codex/r.jsonl"),
		},
	})

	opts := fastOptions(nil)
	opts.ConfigPath = cfgPath
	ag, err := New(cfg, store, Deps{Collectors: []collect.Collector{col}}, opts)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ag.Run(ctx) }()

	waitUntil(t, 2*time.Second, func() bool {
		cnt, _ := srv1.ActiveEventTotals()
		return cnt == 1
	}, "目标 1 应收到数据")

	// 运行中追加目标 2 到 config.yaml（确保 mtime 变化）。
	time.Sleep(25 * time.Millisecond)
	cfg.Targets = append(cfg.Targets, config.Target{Server: srv2.URL(), Key: "KEY-2"})
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	waitUntil(t, 2*time.Second, func() bool {
		cnt, toks := srv2.ActiveEventTotals()
		return cnt == 1 && toks == 150
	}, "动态新增的目标 2 应自动收到全部历史")

	cancel()
	<-done
}

// 返工 1：服务端从旧备份恢复丢失事件与配额观测 -> 对账发现不一致日期时，事件与该日配额观测一并重发，服务端按唯一键去重。
func TestReconcile_ResendsLostObservationsAndDeduplicates(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()
	srv.RejectObsPool("bad-pool", "invalid_pool")

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	day1 := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC).UnixMilli()
	day2 := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC).UnixMilli()
	day3 := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()

	codexCol := newFakeCollector(model.ClientCodex, 1)
	codexCol.SetSource(&fakeSourceData{
		path:    "/synth/codex/hist.jsonl",
		modTime: day3,
		events: []collect.RawEvent{
			makeRawEvent("obs-rec-d1", model.ClientCodex, day1, 100, 10, "s1", day1, "/synth/codex/hist.jsonl"),
			makeRawEvent("obs-rec-d2", model.ClientCodex, day2, 200, 20, "s2", day2, "/synth/codex/hist.jsonl"),
			makeRawEvent("obs-rec-d3", model.ClientCodex, day3, 300, 30, "s3", day3, "/synth/codex/hist.jsonl"),
		},
		observations: []collect.RawObservation{
			{Obs: model.Observation{Client: model.ClientCodex, QuotaPool: "5h", UsedFraction: 0.25, ResetAt: day1 + 3600_000, ObservedAt: day1}, Account: &testAccA},
			{Obs: model.Observation{Client: model.ClientCodex, QuotaPool: "5h", UsedFraction: 0.65, ResetAt: day2 + 3600_000, ObservedAt: day2}, Account: &testAccA},
			{Obs: model.Observation{Client: model.ClientCodex, QuotaPool: "bad-pool", UsedFraction: 0.90, ResetAt: day2 + 3600_000, ObservedAt: day2 + 500}, Account: &testAccA},
			{Obs: model.Observation{Client: model.ClientCodex, QuotaPool: "5h", UsedFraction: 0.85, ResetAt: day3 + 3600_000, ObservedAt: day3}, Account: &testAccA},
		},
	})
	// 另一客户端（如 CLI）在同一天也贡献了配额观测，回滚丢失后应随不一致日期一并重发。
	cliCol := newFakeCollector(model.ClientAntigravityCLI, 1)
	cliCol.SetSource(&fakeSourceData{
		path:    "/synth/cli/obs.jsonl",
		modTime: day2,
		observations: []collect.RawObservation{
			{Obs: model.Observation{Client: model.ClientAntigravityCLI, QuotaPool: "gemini-5h", UsedFraction: 0.72, ResetAt: day2 + 3600_000, ObservedAt: day2 + 1000}, Account: &testCLI1},
		},
	})

	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, Deps{Collectors: []collect.Collector{codexCol, cliCol}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	// 初始：3 条事件 + 4 条有效观测（bad-pool 被隔离）。
	if cnt, _ := srv.ActiveEventTotals(); cnt != 3 {
		t.Fatalf("初始事件应为 3，got %d", cnt)
	}
	if srv.ObsCount() != 4 {
		t.Fatalf("初始有效观测应为 4，got %d", srv.ObsCount())
	}

	// 模拟服务端从旧备份恢复：2026-11-09 的事件与全部观测丢失（含 codex 和 cli 观测）。
	if delEv := srv.DeleteEventsOnDay("2026-11-09"); delEv != 1 {
		t.Fatalf("应删除 1 条事件，got %d", delEv)
	}
	if delObs := srv.DeleteObservationsOnDay("2026-11-09"); delObs != 2 {
		t.Fatalf("应删除 2 条观测，got %d", delObs)
	}
	if srv.ObsCount() != 2 {
		t.Fatalf("回滚后剩余观测应为 2，got %d", srv.ObsCount())
	}

	// 执行对账：应发现 2026-11-09 不一致，同时重置该日事件与非拒绝观测的 ack（永久拒绝的 bad-pool 仍隔离）。
	mismatched, err := ag.ReconcileTargetOnce(ctx, target)
	if err != nil || mismatched != 1 {
		t.Fatalf("对账应发现 1 个不一致日期，got mismatched=%d err=%v", mismatched, err)
	}
	pendingEv, pendingObs, _, err := store.PendingBreakdownForTarget(ctx, TargetID(target.Server, target.Key))
	if err != nil || pendingEv != 1 || pendingObs != 2 {
		t.Fatalf("重置后应有 1 条事件与 2 条观测待重发（不含被拒的 bad-pool），got ev=%d obs=%d err=%v", pendingEv, pendingObs, err)
	}

	// 重发后服务端恢复全部事件与观测，且不重复。
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatal(err)
	}
	if cnt, toks := srv.ActiveEventTotals(); cnt != 3 || toks != 660 {
		t.Fatalf("补发后事件合计应为 3 / 660，got %d / %d", cnt, toks)
	}
	if srv.ObsCount() != 4 {
		t.Fatalf("补发后观测应完整恢复为 4 条（去重后不增不少），got %d", srv.ObsCount())
	}
}

// 返工 2：429 的 Retry-After 超过上限（如“次日”86400s 或次日 HTTP-Date）时必须截断到 MaxRateLimitWait；
// 且限流期间心跳与配额观测照常发送，主机保持在线，配额恢复后事件继续补发。
func TestRateLimit429_CappedWait_HeartbeatAndObsContinue(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()
	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/rl.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("rl-e1", model.ClientCodex, nowMS, 100, 50, "s1", nowMS, "/synth/codex/rl.jsonl"),
		},
		observations: []collect.RawObservation{
			{Obs: model.Observation{Client: model.ClientCodex, QuotaPool: "5h", UsedFraction: 0.4, ResetAt: nowMS + 3600_000, ObservedAt: nowMS}, Account: &testAccA},
		},
	})
	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	cfg := newTestConfig(target)

	// 1. 先验证默认配置下 Retry-After: 86400 与次日 HTTP-Date 均被截断为 DefaultMaxRateLimitWait (10m)。
	agDefault, err := New(cfg, store, Deps{Collectors: []collect.Collector{col}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := agDefault.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}

	srv.SetMode(modeRateLimit429EventsOnly)
	srv.SetRetryAfter("86400") // 24 小时
	res, err := agDefault.SyncTargetOnce(ctx, target)
	if err == nil || res.StatusCode != 429 || res.RetryAfter != DefaultMaxRateLimitWait {
		t.Fatalf("Retry-After=86400 应被截断为 %v，got res=%+v err=%v", DefaultMaxRateLimitWait, res, err)
	}

	tomorrow := time.Now().UTC().Add(20 * time.Hour).Format(http.TimeFormat)
	srv.SetRetryAfter(tomorrow)
	res, err = agDefault.SyncTargetOnce(ctx, target)
	if err == nil || res.StatusCode != 429 || res.RetryAfter != DefaultMaxRateLimitWait {
		t.Fatalf("次日 HTTP-Date 应被截断为 %v，got res=%+v err=%v", DefaultMaxRateLimitWait, res, err)
	}

	// 2. 启动后台循环：服务端对带事件批次持续返回 429 (Retry-After: 86400)，纯心跳与观测放行。
	srv.SetRetryAfter("86400")
	opts := fastOptions(nil)
	opts.MaxRateLimitWait = 120 * time.Millisecond
	opts.HeartbeatInterval = 30 * time.Millisecond
	ag, err := New(cfg, store, Deps{Collectors: []collect.Collector{col}}, opts)
	if err != nil {
		t.Fatal(err)
	}

	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ag.Run(runCtx) }()

	// 在事件被 429 暂停期间：观测必须送达，且心跳必须持续发送（>=2 次纯心跳/观测请求），主机不离线！
	waitUntil(t, 2*time.Second, func() bool {
		return srv.ObsCount() == 1 && srv.HeartbeatOnlyCount() >= 2
	}, "429 事件限流期间，配额观测与心跳必须照常送达")

	// 再追加一条新的配额观测，限流期间仍应照常送达。
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/rl2.jsonl",
		modTime: nowMS + 10_000,
		observations: []collect.RawObservation{
			{Obs: model.Observation{Client: model.ClientCodex, QuotaPool: "5h", UsedFraction: 0.55, ResetAt: nowMS + 3600_000, ObservedAt: nowMS + 10_000}, Account: &testAccA},
		},
	})
	waitUntil(t, 2*time.Second, func() bool {
		return srv.ObsCount() == 2
	}, "限流期间新产生的配额观测也应照常送达")

	// 此时事件仍未丢失、留在本地等待限流解除。
	if cnt, _ := srv.ActiveEventTotals(); cnt != 0 {
		t.Fatalf("限流未解除前服务端事件应为 0，got %d", cnt)
	}

	// 解除限流：因等待被截断到 MaxRateLimitWait (120ms)，很快自动恢复并送达事件（不必等到 86400s）。
	srv.SetMode(modeNormal)
	waitUntil(t, 2*time.Second, func() bool {
		cnt, toks := srv.ActiveEventTotals()
		return cnt == 1 && toks == 150
	}, "限流解除后事件应在上限等待到期后自动补发")

	cancel()
	<-done
}

// 返工 3：服务端部分收下 + 超额事件返回 Reject{Retryable: true}：
// 已收下的确认、永久拒绝的隔离、可重试拒绝的不隔离且不计入 rejected_count，
// 限流期间心跳与观测照常，配额恢复后暂拒事件成功补发。
func TestPartialAccept_RetryableRejectNotIsolated(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()
	// 1 条永久非法事件 + 每日配额仅剩 2 条 -> 5 条事件中：2 条收下，1 条永久拒绝，2 条 Retryable=true 暂时拒绝。
	srv.RejectEvent("p-perm-bad", "missing model")
	srv.SetPartialEventQuota(true, 2)
	srv.SetRetryAfter("86400") // 同时验证 200 响应携带超大 Retry-After 也会被截断到 MaxRateLimitWait

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	nowMS := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()
	col := newFakeCollector(model.ClientCodex, 1)
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/partial.jsonl",
		modTime: nowMS,
		events: []collect.RawEvent{
			makeRawEvent("p-1", model.ClientCodex, nowMS+5000, 100, 10, "s1", nowMS, "/synth/codex/partial.jsonl"),
			makeRawEvent("p-perm-bad", model.ClientCodex, nowMS+4000, 100, 10, "s1", nowMS, "/synth/codex/partial.jsonl"),
			makeRawEvent("p-2", model.ClientCodex, nowMS+3000, 100, 20, "s1", nowMS, "/synth/codex/partial.jsonl"),
			makeRawEvent("p-3", model.ClientCodex, nowMS+2000, 100, 30, "s1", nowMS, "/synth/codex/partial.jsonl"),
			makeRawEvent("p-4", model.ClientCodex, nowMS+1000, 100, 40, "s1", nowMS, "/synth/codex/partial.jsonl"),
		},
		observations: []collect.RawObservation{
			{Obs: model.Observation{Client: model.ClientCodex, QuotaPool: "5h", UsedFraction: 0.5, ResetAt: nowMS + 3600_000, ObservedAt: nowMS}, Account: &testAccA},
		},
	})

	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	cfg := newTestConfig(target)
	opts := fastOptions(nil)
	opts.MaxRateLimitWait = 120 * time.Millisecond
	opts.HeartbeatInterval = 30 * time.Millisecond
	ag, err := New(cfg, store, Deps{Collectors: []collect.Collector{col}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// 单次上报验证精确分类。
	res, err := ag.SyncTargetOnce(ctx, target)
	if err != nil {
		t.Fatalf("部分收下应返回 200 OK，err=%v", err)
	}
	if res.Accepted != 3 || res.Rejected != 1 || res.RetryableEventRejects != 2 {
		t.Fatalf("期望 Accepted=3(2事件+1观测) Rejected=1(永久) RetryableEventRejects=2，got %+v", res)
	}
	if res.RetryAfter != opts.MaxRateLimitWait {
		t.Fatalf("200 响应中的超大 Retry-After 应被截断为 %v，got %v", opts.MaxRateLimitWait, res.RetryAfter)
	}

	// 验证本地状态：2 条可重试事件保持 pending，仅 1 条永久拒绝计入 rejected_count。
	pendingEv, pendingObs, _, err := store.PendingBreakdownForTarget(ctx, TargetID(target.Server, target.Key))
	if err != nil || pendingEv != 2 || pendingObs != 0 {
		t.Fatalf("期望 pendingEv=2 pendingObs=0，got ev=%d obs=%d err=%v", pendingEv, pendingObs, err)
	}
	rep, err := store.LocalReport(ctx, cfg.Targets)
	if err != nil || rep.Targets[0].Rejected != 1 {
		t.Fatalf("暂时拒绝不得计入 rejected_count，期望 1，got %+v err=%v", rep.Targets, err)
	}

	// 启动后台循环：配额仍为 0 时心跳与新观测照常送达；配额恢复后 2 条暂拒事件自动送达，永久拒绝项保持隔离。
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- ag.Run(runCtx) }()

	// 配额为 0 期间追加一条新观测，应立即通过纯心跳/观测通道送达。
	col.SetSource(&fakeSourceData{
		path:    "/synth/codex/partial-obs.jsonl",
		modTime: nowMS + 20_000,
		observations: []collect.RawObservation{
			{Obs: model.Observation{Client: model.ClientCodex, QuotaPool: "5h", UsedFraction: 0.62, ResetAt: nowMS + 3600_000, ObservedAt: nowMS + 20_000}, Account: &testAccA},
		},
	})
	waitUntil(t, 2*time.Second, func() bool {
		return srv.ObsCount() == 2 && srv.HeartbeatOnlyCount() >= 1
	}, "配额耗尽期间心跳与新观测应照常送达")

	// 配额恢复（如次日重置）：2 条之前暂时拒绝的事件应自动重发并被收下，永久拒绝的 p-perm-bad 仍被隔离。
	srv.SetPartialEventQuota(false, 0)
	waitUntil(t, 2*time.Second, func() bool {
		cnt, toks := srv.ActiveEventTotals()
		return cnt == 4 && toks == 500
	}, "配额恢复后 2 条可重试拒绝事件应自动补发（总计 4 条 / 500 tokens）")

	// 服务端先落库、agent 后写确认，须等待确认完成。
	waitUntil(t, 2*time.Second, func() bool {
		n, _, _, err := store.PendingBreakdownForTarget(ctx, TargetID(target.Server, target.Key))
		return err == nil && n == 0
	}, "补发完成后 pendingEv 应为 0")
	if _, exists := srv.GetEvent("p-perm-bad"); exists {
		t.Fatal("永久拒绝事件 p-perm-bad 不应被服务端收下")
	}

	cancel()
	<-done
}

// Antigravity App 插件观测（无 session、可无配额观测）-> App 客户端时间线 -> App 事件 inferred 归属；
// 已有 unknown 事件仅在规则允许范围内升级（unknown->inferred），插件/安装之前的历史维持 unknown；
// AppAccountSource 返回 nil 不得覆盖插件时间线；切换保持不跟随保守策略。
func TestAppPluginSpoolToTimelineAndReattribution(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	sp := hook.NewSpool(filepath.Join(dir, "spool"))
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(t0.UnixMilli())
	nowFn := func() time.Time { return time.UnixMilli(clock.Load()) }

	appAlice := model.LoginAccount(model.ProviderGoogle, "app-alice@example.invalid", "")
	appAlice.PlanTier = "Pro"
	appBob := model.LoginAccount(model.ProviderGoogle, "app-bob@example.invalid", "")
	appCarol := model.LoginAccount(model.ProviderGoogle, "app-carol@example.invalid", "")

	appCol := newFakeCollector(model.ClientAntigravityApp, 1)
	srcPath := "/synth/antigravity/brain/s/transcript.jsonl"
	evPreInstall := makeRawEvent("app-pre-install", model.ClientAntigravityApp, t0.Add(-10*time.Minute).UnixMilli(), 100, 20, "s-pre", t0.Add(-10*time.Minute).UnixMilli(), srcPath)
	evPostInstallPrePlugin := makeRawEvent("app-post-install-pre-plugin", model.ClientAntigravityApp, t0.Add(1*time.Minute).UnixMilli(), 120, 30, "s-post-pre", t0.Add(1*time.Minute).UnixMilli(), srcPath)

	appCol.SetSource(&fakeSourceData{
		path:    srcPath,
		modTime: t0.Add(1 * time.Minute).UnixMilli(),
		events:  []collect.RawEvent{evPreInstall, evPostInstallPrePlugin},
	})

	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, Deps{
		Collectors:     []collect.Collector{appCol},
		AccountSources: []collect.AccountSource{antigravity.NewAppAccountSource(dir)},
		FollowsSwitch: map[model.Client]bool{
			model.ClientAntigravityApp: collect.PolicyOf(model.ClientAntigravityApp).FollowsAccountSwitch,
		},
		Spool: sp,
	}, Options{Now: nowFn, DowntimeThreshold: 60 * time.Second})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// 阶段 1：插件尚未运行 -> 两条既有 App 事件均按 unknown 上报。
	clock.Store(t0.Add(2 * time.Minute).UnixMilli())
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if ev, ok := srv.GetEvent("app-pre-install"); !ok || ev.AccountRef != "" || ev.Confidence != model.ConfidenceUnknown {
		t.Fatalf("阶段 1 pre-install 应为 unknown，got %+v ok=%v", ev, ok)
	}
	if ev, ok := srv.GetEvent("app-post-install-pre-plugin"); !ok || ev.AccountRef != "" || ev.Confidence != model.ConfidenceUnknown {
		t.Fatalf("阶段 1 post-install 尚未有插件记录时应为 unknown，got %+v ok=%v", ev, ok)
	}

	// 阶段 2：App 插件落盘（无 session_id，无配额观测，仅账号 appAlice）+ 新 App 事件产生。
	tPlugin1 := t0.Add(5 * time.Minute).UnixMilli()
	if err := sp.Append(&hook.Record{
		Client:  model.ClientAntigravityApp,
		At:      tPlugin1,
		Account: &appAlice,
	}); err != nil {
		t.Fatal(err)
	}
	evAfterPlugin1 := makeRawEvent("app-after-plugin-1", model.ClientAntigravityApp, t0.Add(6*time.Minute).UnixMilli(), 200, 40, "s-alice", t0.Add(6*time.Minute).UnixMilli(), srcPath)
	appCol.SetSource(&fakeSourceData{
		path:    srcPath,
		modTime: t0.Add(6 * time.Minute).UnixMilli(),
		events:  []collect.RawEvent{evPreInstall, evPostInstallPrePlugin, evAfterPlugin1},
	})
	clock.Store(t0.Add(6*time.Minute + 5*time.Second).UnixMilli())
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// 插件之后的事件归属 appAlice (inferred)。
	if ev, ok := srv.GetEvent("app-after-plugin-1"); !ok || ev.AccountRef != appAlice.Key || ev.Confidence != model.ConfidenceInferred {
		t.Fatalf("插件之后的 App 事件应为 inferred(%s)，got %+v ok=%v", appAlice.Key, ev, ok)
	}
	// 安装前的历史事件（插件之前且早于 installed_at）仍保持 unknown，绝不猜测。
	if ev, ok := srv.GetEvent("app-pre-install"); !ok || ev.AccountRef != "" || ev.Confidence != model.ConfidenceUnknown {
		t.Fatalf("安装前 App 历史事件应保持 unknown，got %+v ok=%v", ev, ok)
	}
	// 安装后单账号规则（规则 4）允许范围内的已有 unknown 事件自动升级为 inferred 并补发到服务端。
	if ev, ok := srv.GetEvent("app-post-install-pre-plugin"); !ok || ev.AccountRef != appAlice.Key || ev.Confidence != model.ConfidenceInferred {
		t.Fatalf("规则允许范围内的已有 unknown 事件应升级为 inferred(%s)，got %+v ok=%v", appAlice.Key, ev, ok)
	}

	// 阶段 3：后续多轮扫描（无新 spool 记录，AppAccountSource.Current 持续返回 nil）不得把时间线覆盖为登出。
	clock.Store(t0.Add(8 * time.Minute).UnixMilli())
	evAfterNilPoll := makeRawEvent("app-after-nil-poll", model.ClientAntigravityApp, t0.Add(8*time.Minute).UnixMilli(), 150, 30, "s-alice-2", t0.Add(8*time.Minute).UnixMilli(), srcPath)
	appCol.SetSource(&fakeSourceData{
		path:    srcPath,
		modTime: t0.Add(8 * time.Minute).UnixMilli(),
		events:  []collect.RawEvent{evPreInstall, evPostInstallPrePlugin, evAfterPlugin1, evAfterNilPoll},
	})
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if ev, ok := srv.GetEvent("app-after-nil-poll"); !ok || ev.AccountRef != appAlice.Key || ev.Confidence != model.ConfidenceInferred {
		t.Fatalf("AppAccountSource 返回 nil 不得破坏插件时间线，got %+v ok=%v", ev, ok)
	}

	// 阶段 4：插件连续运行期间切换账号 appAlice -> appBob（间隔 20s <= 60s 阈值），不跟随策略下旧会话保 alice、新会话归 bob。
	if err := sp.Append(&hook.Record{Client: model.ClientAntigravityApp, At: t0.Add(9*time.Minute + 30*time.Second).UnixMilli(), Account: &appAlice}); err != nil {
		t.Fatal(err)
	}
	if err := sp.Append(&hook.Record{Client: model.ClientAntigravityApp, At: t0.Add(9*time.Minute + 50*time.Second).UnixMilli(), Account: &appBob}); err != nil {
		t.Fatal(err)
	}
	evOldSessAfterSwitch := makeRawEvent("app-old-sess-after-switch", model.ClientAntigravityApp, t0.Add(10*time.Minute).UnixMilli(), 80, 20, "s-alice", t0.Add(6*time.Minute).UnixMilli(), srcPath)
	evNewSessBob := makeRawEvent("app-new-sess-bob", model.ClientAntigravityApp, t0.Add(10*time.Minute+10*time.Second).UnixMilli(), 90, 25, "s-bob", t0.Add(10*time.Minute).UnixMilli(), srcPath)
	appCol.SetSource(&fakeSourceData{
		path:    srcPath,
		modTime: t0.Add(10*time.Minute + 10*time.Second).UnixMilli(),
		events:  []collect.RawEvent{evPreInstall, evPostInstallPrePlugin, evAfterPlugin1, evAfterNilPoll, evOldSessAfterSwitch, evNewSessBob},
	})
	clock.Store(t0.Add(10*time.Minute + 15*time.Second).UnixMilli())
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if ev, ok := srv.GetEvent("app-old-sess-after-switch"); !ok || ev.AccountRef != appAlice.Key || ev.Confidence != model.ConfidenceInferred {
		t.Fatalf("不跟随策略下旧会话切换后应保持 alice，got %+v ok=%v", ev, ok)
	}
	if ev, ok := srv.GetEvent("app-new-sess-bob"); !ok || ev.AccountRef != appBob.Key || ev.Confidence != model.ConfidenceInferred {
		t.Fatalf("切换后新会话应归 bob，got %+v ok=%v", ev, ok)
	}

	// 阶段 5：插件停止超过阈值（10 分钟 > 60s）后以新账号 appCarol 恢复 -> 停机缺口内事件保持 unknown，恢复后事件归 appCarol。
	if err := sp.Append(&hook.Record{Client: model.ClientAntigravityApp, At: t0.Add(20 * time.Minute).UnixMilli(), Account: &appCarol}); err != nil {
		t.Fatal(err)
	}
	evDuringGap := makeRawEvent("app-during-gap", model.ClientAntigravityApp, t0.Add(15*time.Minute).UnixMilli(), 60, 15, "s-gap", t0.Add(15*time.Minute).UnixMilli(), srcPath)
	evAfterCarol := makeRawEvent("app-after-carol", model.ClientAntigravityApp, t0.Add(21*time.Minute).UnixMilli(), 70, 20, "s-carol", t0.Add(20*time.Minute+30*time.Second).UnixMilli(), srcPath)
	appCol.SetSource(&fakeSourceData{
		path:    srcPath,
		modTime: t0.Add(21 * time.Minute).UnixMilli(),
		events:  []collect.RawEvent{evPreInstall, evPostInstallPrePlugin, evAfterPlugin1, evAfterNilPoll, evOldSessAfterSwitch, evNewSessBob, evDuringGap, evAfterCarol},
	})
	clock.Store(t0.Add(21*time.Minute + 5*time.Second).UnixMilli())
	if err := ag.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if ev, ok := srv.GetEvent("app-during-gap"); !ok || ev.AccountRef != "" || ev.Confidence != model.ConfidenceUnknown {
		t.Fatalf("插件停机换号缺口内的 App 事件应保持 unknown，got %+v ok=%v", ev, ok)
	}
	if ev, ok := srv.GetEvent("app-after-carol"); !ok || ev.AccountRef != appCarol.Key || ev.Confidence != model.ConfidenceInferred {
		t.Fatalf("插件恢复后的 App 事件应归 carol，got %+v ok=%v", ev, ok)
	}
}

// 多账号场景下，早于首次插件观测的 App 事件（即使在安装之后）仍保持 unknown，不被规则 4 误归属。
func TestAppPlugin_PrePluginEventStaysUnknownWithMultipleAccounts(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	sp := hook.NewSpool(filepath.Join(dir, "spool"))
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(t0.UnixMilli())
	nowFn := func() time.Time { return time.UnixMilli(clock.Load()) }

	appAlice := model.LoginAccount(model.ProviderGoogle, "app-a@example.invalid", "")
	appBob := model.LoginAccount(model.ProviderGoogle, "app-b@example.invalid", "")

	appCol := newFakeCollector(model.ClientAntigravityApp, 1)
	srcPath := "/synth/antigravity/brain/m/transcript.jsonl"
	evBeforePlugin := makeRawEvent("app-before-plugin", model.ClientAntigravityApp, t0.Add(1*time.Minute).UnixMilli(), 100, 10, "s-before", t0.Add(1*time.Minute).UnixMilli(), srcPath)
	evAfterAlice := makeRawEvent("app-after-alice", model.ClientAntigravityApp, t0.Add(5*time.Minute+5*time.Second).UnixMilli(), 100, 10, "s-a", t0.Add(5*time.Minute+5*time.Second).UnixMilli(), srcPath)
	evAfterBob := makeRawEvent("app-after-bob", model.ClientAntigravityApp, t0.Add(5*time.Minute+30*time.Second).UnixMilli(), 100, 10, "s-b", t0.Add(5*time.Minute+30*time.Second).UnixMilli(), srcPath)
	appCol.SetSource(&fakeSourceData{
		path:    srcPath,
		modTime: t0.Add(6 * time.Minute).UnixMilli(),
		events:  []collect.RawEvent{evBeforePlugin, evAfterAlice, evAfterBob},
	})

	if err := sp.Append(&hook.Record{Client: model.ClientAntigravityApp, At: t0.Add(5 * time.Minute).UnixMilli(), Account: &appAlice}); err != nil {
		t.Fatal(err)
	}
	if err := sp.Append(&hook.Record{Client: model.ClientAntigravityApp, At: t0.Add(5*time.Minute + 20*time.Second).UnixMilli(), Account: &appBob}); err != nil {
		t.Fatal(err)
	}

	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, Deps{
		Collectors:     []collect.Collector{appCol},
		AccountSources: []collect.AccountSource{antigravity.NewAppAccountSource(dir)},
		FollowsSwitch:  map[model.Client]bool{model.ClientAntigravityApp: false},
		Spool:          sp,
	}, Options{Now: nowFn, DowntimeThreshold: 60 * time.Second})
	if err != nil {
		t.Fatal(err)
	}

	clock.Store(t0.Add(6 * time.Minute).UnixMilli())
	if err := ag.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}

	if ev, ok := srv.GetEvent("app-before-plugin"); !ok || ev.AccountRef != "" || ev.Confidence != model.ConfidenceUnknown {
		t.Fatalf("多账号场景下首次插件观测前的事件必须保持 unknown，got %+v ok=%v", ev, ok)
	}
	if ev, ok := srv.GetEvent("app-after-alice"); !ok || ev.AccountRef != appAlice.Key || ev.Confidence != model.ConfidenceInferred {
		t.Fatalf("alice 时段事件应归 alice，got %+v ok=%v", ev, ok)
	}
	if ev, ok := srv.GetEvent("app-after-bob"); !ok || ev.AccountRef != appBob.Key || ev.Confidence != model.ConfidenceInferred {
		t.Fatalf("bob 时段事件应归 bob，got %+v ok=%v", ev, ok)
	}
}
