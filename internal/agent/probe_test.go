package agent

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tokshare/internal/collect"
	"tokshare/internal/config"
	"tokshare/internal/hook"
	"tokshare/internal/model"
)

type fakePTYRunner struct {
	lookPathFn func() (string, error)
	runFn      func(ctx context.Context, opts PTYRunOptions) error
	calls      atomic.Int32
}

func (f *fakePTYRunner) LookPath() (string, error) {
	if f.lookPathFn != nil {
		return f.lookPathFn()
	}
	return "/fake/agy", nil
}

func (f *fakePTYRunner) Run(ctx context.Context, opts PTYRunOptions) error {
	f.calls.Add(1)
	if f.runFn != nil {
		return f.runFn(ctx, opts)
	}
	<-ctx.Done()
	return ctx.Err()
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{now: t} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newProbeTestAgent(t *testing.T, clk *fakeClock, runner PTYRunner, slReady func() (bool, string), cfg *config.Config, pOpts QuotaProbeOptions) (*Agent, *hook.Spool) {
	t.Helper()
	dir := t.TempDir()
	st, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if cfg == nil {
		cfg = &config.Config{
			Version: 1,
			HostID:  "h-probe-test",
			Update:  config.Update{Policy: "off", Channel: "stable"},
		}
	}
	sp := hook.NewSpool(filepath.Join(dir, "spool"))
	ag, err := New(cfg, st, Deps{
		Spool:            sp,
		FollowsSwitch:    map[model.Client]bool{model.ClientAntigravityCLI: false},
		QuotaProbeRunner: runner,
		StatusLineReady:  slReady,
		AgentVersion:     "test",
	}, Options{
		Now:        clk.Now,
		QuotaProbe: pOpts,
	})
	if err != nil {
		t.Fatal(err)
	}
	return ag, sp
}

func insertSynthEvent(t *testing.T, st *Store, client model.Client, id string, ts int64, acc *model.Account) {
	t.Helper()
	ev := collect.RawEvent{
		Event: model.Event{
			EventID:       id,
			TS:            ts,
			Client:        client,
			ParserVersion: 1,
			Model:         "gemini-synth",
			Tokens:        model.Tokens{Input: 100, Output: 50},
		},
		AccountHint: acc,
		SourcePath:  "/synth/transcript.jsonl",
	}
	if acc != nil {
		ev.Event.AccountRef = acc.Key
		ev.Event.Confidence = model.ConfidenceExact
	}
	_, err := st.ApplyBatch(context.Background(), client, collect.Batch{Events: []collect.RawEvent{ev}}, nil, 0, nil, 60000)
	if err != nil {
		t.Fatal(err)
	}
}

func insertSynthObs(t *testing.T, st *Store, client model.Client, acc model.Account, pool string, observedAt int64) {
	t.Helper()
	_, err := st.ApplyBatch(context.Background(), client, collect.Batch{
		Observations: []collect.RawObservation{{
			Account: &acc,
			Obs: model.Observation{
				AccountRef:   acc.Key,
				QuotaPool:    pool,
				UsedFraction: 0.2,
				ResetAt:      observedAt + int64(5*time.Hour/time.Millisecond),
				ObservedAt:   observedAt,
				Client:       client,
			},
		}},
	}, nil, 0, nil, 60000)
	if err != nil {
		t.Fatal(err)
	}
}

func TestQuotaProbe_SchedulingConditions(t *testing.T) {
	base := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)
	ready := true
	cfg := &config.Config{
		Version: 1,
		HostID:  "h-sched",
		Update:  config.Update{Policy: "off", Channel: "stable"},
	}
	ag, _ := newProbeTestAgent(t, clk, &fakePTYRunner{}, func() (bool, string) {
		if !ready {
			return false, "not installed"
		}
		return true, ""
	}, cfg, QuotaProbeOptions{
		ActiveWindow:   20 * time.Minute,
		StaleThreshold: 15 * time.Minute,
	})
	ctx := context.Background()

	// 1. 无事件 -> 不活跃 -> 不探
	if ag.shouldProbeQuota(ctx) {
		t.Fatal("no events should not trigger probe")
	}

	// 2. 仅有其他客户端事件 -> 不探
	codexAcc := model.LoginAccount(model.ProviderOpenAI, "codex@example.com", "ws-1")
	insertSynthEvent(t, ag.Store(), model.ClientCodex, "c-1", base.Add(-1*time.Minute).UnixMilli(), &codexAcc)
	if ag.shouldProbeQuota(ctx) {
		t.Fatal("non-antigravity-cli events should not trigger probe")
	}

	// 3. Antigravity CLI 只有历史旧事件（超出 ActiveWindow） -> 不活跃 -> 不探
	accA := model.LoginAccount(model.ProviderGoogle, "alice@example.com", "")
	insertSynthEvent(t, ag.Store(), model.ClientAntigravityCLI, "a-old", base.Add(-25*time.Minute).UnixMilli(), &accA)
	if ag.shouldProbeQuota(ctx) {
		t.Fatal("stale event beyond ActiveWindow should not trigger probe")
	}

	// 4. Antigravity CLI 近期活跃（5 分钟前），尚无观测 -> 应该探
	insertSynthEvent(t, ag.Store(), model.ClientAntigravityCLI, "a-recent", base.Add(-5*time.Minute).UnixMilli(), &accA)
	if !ag.shouldProbeQuota(ctx) {
		t.Fatal("recent event with no observation should trigger probe")
	}

	// 5. statusLine 未接入 -> 不探
	ready = false
	if ag.shouldProbeQuota(ctx) {
		t.Fatal("should not probe when statusLine is not integrated")
	}
	ready = true

	// 6. 配置显式关闭 -> 不探
	disabled := false
	ag.cfgMu.Lock()
	ag.cfg.QuotaProbe.Enabled = &disabled
	ag.cfgMu.Unlock()
	if ag.shouldProbeQuota(ctx) {
		t.Fatal("should not probe when quota_probe.enabled=false")
	}
	enabled := true
	ag.cfgMu.Lock()
	ag.cfg.QuotaProbe.Enabled = &enabled
	ag.cfgMu.Unlock()

	// 7. 其他账号 B 有新观测，但当前活跃账号 A 仍无观测 -> 仍应该探
	accB := model.LoginAccount(model.ProviderGoogle, "bob@example.com", "")
	insertSynthObs(t, ag.Store(), model.ClientAntigravityCLI, accB, "gemini-5h", base.Add(-2*time.Minute).UnixMilli())
	if !ag.shouldProbeQuota(ctx) {
		t.Fatal("fresh obs for other account B should not suppress probe for active account A")
	}

	// 8. 账号 A 有新鲜观测（10 分钟前 < 15 分钟） -> 不探
	insertSynthObs(t, ag.Store(), model.ClientAntigravityCLI, accA, "gemini-5h", base.Add(-10*time.Minute).UnixMilli())
	if ag.shouldProbeQuota(ctx) {
		t.Fatal("fresh observation within StaleThreshold should not trigger probe")
	}

	// 9. 时间推进 6 分钟：事件距今 11 分钟（<=20m 活跃），观测距今 16 分钟（>=15m 过期） -> 应该探
	clk.Advance(6 * time.Minute)
	if !ag.shouldProbeQuota(ctx) {
		t.Fatal("active event with stale observation should trigger probe")
	}

	// 10. 时间再推进 10 分钟：事件距今 21 分钟（>20m 不活跃） -> 不再探
	clk.Advance(10 * time.Minute)
	if ag.shouldProbeQuota(ctx) {
		t.Fatal("inactive after ActiveWindow should stop probing")
	}
}

func TestQuotaProbe_SuccessKillsImmediatelyAndUsesSpool(t *testing.T) {
	base := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)

	var (
		sp             *hook.Spool
		killedEarly    atomic.Bool
		probeCancelled = make(chan struct{})
	)
	acc := model.LoginAccount(model.ProviderGoogle, "probe-user@example.com", "")

	runner := &fakePTYRunner{
		runFn: func(ctx context.Context, _ PTYRunOptions) error {
			// 模拟交互式 agy 在短时间内触发 statusLine 写入 4 个池的配额观测
			time.Sleep(40 * time.Millisecond)
			obsAt := clk.Now().UnixMilli()
			reset5h := obsAt + int64(5*time.Hour/time.Millisecond)
			reset7d := obsAt + int64(7*24*time.Hour/time.Millisecond)
			_ = sp.Append(&hook.Record{
				Client:  model.ClientAntigravityCLI,
				At:      obsAt,
				Account: &acc,
				Observations: []model.Observation{
					{QuotaPool: "gemini-5h", UsedFraction: 0.1, ResetAt: reset5h, ObservedAt: obsAt, Client: model.ClientAntigravityCLI},
					{QuotaPool: "gemini-weekly", UsedFraction: 0.05, ResetAt: reset7d, ObservedAt: obsAt, Client: model.ClientAntigravityCLI},
					{QuotaPool: "3p-5h", UsedFraction: 0.3, ResetAt: reset5h, ObservedAt: obsAt, Client: model.ClientAntigravityCLI},
					{QuotaPool: "3p-weekly", UsedFraction: 0.15, ResetAt: reset7d, ObservedAt: obsAt, Client: model.ClientAntigravityCLI},
				},
			})
			<-ctx.Done()
			killedEarly.Store(true)
			close(probeCancelled)
			return ctx.Err()
		},
	}

	ag, spool := newProbeTestAgent(t, clk, runner, func() (bool, string) { return true, "" }, nil, QuotaProbeOptions{
		Timeout:      5 * time.Second,
		PollInterval: 20 * time.Millisecond,
		SettleDelay:  30 * time.Millisecond,
		MinInterval:  15 * time.Minute,
	})
	sp = spool

	// 写入近期无账号事件（模拟仅用 agy -p 且尚无账号时间线的场景）
	insertSynthEvent(t, ag.Store(), model.ClientAntigravityCLI, "headless-1", base.Add(-1*time.Minute).UnixMilli(), nil)

	startWall := time.Now()
	st, err := ag.ProbeQuotaOnce(context.Background())
	elapsed := time.Since(startWall)
	if err != nil {
		t.Fatalf("ProbeQuotaOnce failed: %v", err)
	}
	if !killedEarly.Load() {
		t.Fatal("probe should cancel PTY runner immediately after observation arrives")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("probe took too long (%v), expected early termination well before 5s timeout", elapsed)
	}
	if st.LastResult != ProbeResultOK || st.LastObsCount != 4 || st.ConsecutiveFailures != 0 {
		t.Fatalf("unexpected probe status: %+v", st)
	}
	if st.NextAllowedAt != base.Add(15*time.Minute).UnixMilli() {
		t.Fatalf("unexpected NextAllowedAt: got %d want %d", st.NextAllowedAt, base.Add(15*time.Minute).UnixMilli())
	}

	// 验证观测已通过与正常 statusLine 相同的路径落库且 LocalReport 可读
	rep, err := ag.Store().LocalReport(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.TotalObs != 4 {
		t.Fatalf("expected 4 observations in store, got %d", rep.TotalObs)
	}
	if rep.QuotaProbe == nil || rep.QuotaProbe.LastResult != ProbeResultOK || rep.QuotaProbe.LastObsCount != 4 {
		t.Fatalf("LocalReport.QuotaProbe mismatch: %+v", rep.QuotaProbe)
	}

	// 冷却期内不应再次触发
	if ag.shouldProbeQuota(context.Background()) {
		t.Fatal("should not re-probe immediately after success")
	}
}

func TestQuotaProbe_ConcurrencyMaxOne(t *testing.T) {
	base := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)
	started := make(chan struct{})
	release := make(chan struct{})

	runner := &fakePTYRunner{
		runFn: func(ctx context.Context, _ PTYRunOptions) error {
			select {
			case <-started:
			default:
				close(started)
			}
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}

	ag, _ := newProbeTestAgent(t, clk, runner, func() (bool, string) { return true, "" }, nil, QuotaProbeOptions{
		Timeout:      5 * time.Second,
		PollInterval: 20 * time.Millisecond,
	})
	acc := model.LoginAccount(model.ProviderGoogle, "conc@example.com", "")
	insertSynthEvent(t, ag.Store(), model.ClientAntigravityCLI, "ev-1", base.Add(-1*time.Minute).UnixMilli(), &acc)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if !ag.maybeStartQuotaProbe(ctx) {
		t.Fatal("first maybeStartQuotaProbe should start")
	}
	<-started

	// 并发再触发多次，均应被挡住
	for i := 0; i < 5; i++ {
		if ag.maybeStartQuotaProbe(ctx) {
			t.Fatalf("concurrent probe #%d should not start while one is running", i)
		}
	}
	if _, err := ag.ProbeQuotaOnce(ctx); err == nil {
		t.Fatal("ProbeQuotaOnce should fail while another probe is running")
	}
	if got := runner.calls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 PTY runner invocation, got %d", got)
	}

	close(release)
	ag.workersWG.Wait()
}

func TestQuotaProbe_TimeoutBackoffAndRecovery(t *testing.T) {
	base := time.Date(2026, 12, 2, 13, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)

	// 永不产出观测（模拟未登录/登录界面/信任提示），超时后取消
	runner := &fakePTYRunner{
		runFn: func(ctx context.Context, _ PTYRunOptions) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}

	ag, _ := newProbeTestAgent(t, clk, runner, func() (bool, string) { return true, "" }, nil, QuotaProbeOptions{
		ActiveWindow:   24 * time.Hour,
		StaleThreshold: 15 * time.Minute,
		Timeout:        50 * time.Millisecond,
		PollInterval:   15 * time.Millisecond,
		InitialBackoff: 5 * time.Minute,
		MaxBackoff:     15 * time.Minute,
	})
	ctx := context.Background()
	acc := model.LoginAccount(model.ProviderGoogle, "backoff@example.com", "")
	insertSynthEvent(t, ag.Store(), model.ClientAntigravityCLI, "ev-b1", base.Add(-1*time.Minute).UnixMilli(), &acc)

	// 第 1 次超时 -> 退避 5m
	st1, err := ag.ProbeQuotaOnce(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if st1.LastResult != ProbeResultTimeout || st1.ConsecutiveFailures != 1 {
		t.Fatalf("unexpected st1: %+v", st1)
	}
	if st1.NextAllowedAt != base.Add(5*time.Minute).UnixMilli() {
		t.Fatalf("expected 5m backoff, got %d", st1.NextAllowedAt-base.UnixMilli())
	}
	if ag.shouldProbeQuota(ctx) {
		t.Fatal("should respect 5m backoff")
	}

	// 推进 4m 仍在退避期
	clk.Advance(4 * time.Minute)
	if ag.shouldProbeQuota(ctx) {
		t.Fatal("should still be in backoff at 4m")
	}

	// 推进到 5m -> 允许重试；第 2 次超时 -> 退避 10m
	clk.Advance(1 * time.Minute)
	if !ag.shouldProbeQuota(ctx) {
		t.Fatal("should allow retry after 5m backoff")
	}
	st2, err2 := ag.ProbeQuotaOnce(ctx)
	if !errors.Is(err2, context.DeadlineExceeded) || st2.LastResult != ProbeResultTimeout {
		t.Fatalf("expected timeout on 2nd failure, got st=%+v err=%v", st2, err2)
	}
	if st2.ConsecutiveFailures != 2 || st2.NextAllowedAt != clk.Now().Add(10*time.Minute).UnixMilli() {
		t.Fatalf("expected 10m backoff on 2nd failure, got %+v", st2)
	}

	// 推进到 10m -> 第 3 次超时 -> 封顶 15m (MaxBackoff)
	clk.Advance(10 * time.Minute)
	st3, err3 := ag.ProbeQuotaOnce(ctx)
	if !errors.Is(err3, context.DeadlineExceeded) || st3.LastResult != ProbeResultTimeout {
		t.Fatalf("expected timeout on 3rd failure, got st=%+v err=%v", st3, err3)
	}
	if st3.ConsecutiveFailures != 3 || st3.NextAllowedAt != clk.Now().Add(15*time.Minute).UnixMilli() {
		t.Fatalf("expected capped 15m backoff on 3rd failure, got %+v", st3)
	}

	// 正常交互产生一次新观测 -> 自动解除退避；随后过期后即可立即再探，无需等旧退避
	clk.Advance(1 * time.Minute)
	insertSynthObs(t, ag.Store(), model.ClientAntigravityCLI, acc, "gemini-5h", clk.Now().UnixMilli())
	if ag.shouldProbeQuota(ctx) {
		t.Fatal("fresh obs should suppress probe")
	}
	stCleared, _ := ag.Store().GetQuotaProbeStatus(ctx)
	if stCleared.ConsecutiveFailures != 0 || stCleared.NextAllowedAt != 0 {
		t.Fatalf("expected backoff cleared after fresh interactive obs, got %+v", stCleared)
	}
}

func TestQuotaProbe_AgyNotFoundAndEarlyExit(t *testing.T) {
	base := time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)

	t.Run("not_found", func(t *testing.T) {
		runner := &fakePTYRunner{
			lookPathFn: func() (string, error) { return "", exec.ErrNotFound },
		}
		ag, _ := newProbeTestAgent(t, clk, runner, func() (bool, string) { return true, "" }, nil, QuotaProbeOptions{
			InitialBackoff: 5 * time.Minute,
		})
		st, err := ag.ProbeQuotaOnce(context.Background())
		if !errors.Is(err, exec.ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
		if st.LastResult != ProbeResultAgyNotFound || st.ConsecutiveFailures != 1 {
			t.Fatalf("unexpected status: %+v", st)
		}
		if runner.calls.Load() != 0 {
			t.Fatal("Run should not be called when LookPath fails")
		}
	})

	t.Run("early_exit", func(t *testing.T) {
		runner := &fakePTYRunner{
			runFn: func(_ context.Context, _ PTYRunOptions) error {
				return errors.New("exit status 1")
			},
		}
		ag, _ := newProbeTestAgent(t, clk, runner, func() (bool, string) { return true, "" }, nil, QuotaProbeOptions{
			InitialBackoff: 5 * time.Minute,
		})
		st, err := ag.ProbeQuotaOnce(context.Background())
		if err == nil {
			t.Fatal("expected error on early exit")
		}
		if st.LastResult != ProbeResultExited || st.ConsecutiveFailures != 1 {
			t.Fatalf("unexpected status: %+v", st)
		}
	})
}

func TestQuotaProbe_AgentShutdownCancelsActiveProbe(t *testing.T) {
	base := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)
	started := make(chan struct{})
	cancelled := make(chan struct{})

	runner := &fakePTYRunner{
		runFn: func(ctx context.Context, _ PTYRunOptions) error {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return ctx.Err()
		},
	}

	ag, _ := newProbeTestAgent(t, clk, runner, func() (bool, string) { return true, "" }, nil, QuotaProbeOptions{
		Timeout:      10 * time.Second,
		PollInterval: 20 * time.Millisecond,
	})
	acc := model.LoginAccount(model.ProviderGoogle, "shut@example.com", "")
	insertSynthEvent(t, ag.Store(), model.ClientAntigravityCLI, "ev-shut", base.Add(-1*time.Minute).UnixMilli(), &acc)

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- ag.Run(runCtx)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not start on Agent.Run")
	}

	cancel()

	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("probe was not cancelled when Agent.Run stopped")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Agent.Run did not exit cleanly")
	}

	// 优雅关闭中断不应累加失败退避
	st, err := ag.Store().GetQuotaProbeStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.ConsecutiveFailures != 0 {
		t.Fatalf("graceful shutdown should not record failure backoff: %+v", st)
	}
}

func TestQuotaProbe_TimeoutWinsOverRunnerError(t *testing.T) {
	base := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	clk := newFakeClock(base)

	// 模拟执行器在探针超时瞬间立刻返回非 DeadlineExceeded 错误，验证不依赖 select 顺序一律记为 timeout。
	runner := &fakePTYRunner{
		runFn: func(ctx context.Context, _ PTYRunOptions) error {
			<-ctx.Done()
			return errors.New("signal: killed")
		},
	}

	ag, _ := newProbeTestAgent(t, clk, runner, func() (bool, string) { return true, "" }, nil, QuotaProbeOptions{
		Timeout:        20 * time.Millisecond,
		PollInterval:   5 * time.Millisecond,
		InitialBackoff: 5 * time.Minute,
	})

	for i := 0; i < 10; i++ {
		st, err := ag.ProbeQuotaOnce(context.Background())
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("iter %d: expected DeadlineExceeded, got %v", i, err)
		}
		if st.LastResult != ProbeResultTimeout {
			t.Fatalf("iter %d: expected timeout, got %+v", i, st)
		}
	}
}
