package server

import (
	"fmt"
	"net/http"
	"sort"
	"sync"
	"testing"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

// TestPerformance100kEventsConcurrentIngestAndCyclesCache 在 10 万事件数据集下验证：
// - WAL 读写分离下并发执行池周期/总览查询 + 模拟 50 次/分钟（及更高并发）上报，ingest p95 < 200ms
// - 周期接口首次计算 < 2s
// - 周期接口缓存命中 < 50ms
// 同时在日志输出实测延迟数字供交付核验。
func TestPerformance100kEventsConcurrentIngestAndCyclesCache(t *testing.T) {
	if raceEnabled {
		t.Skip("竞态检测构建不校验性能阈值，由非竞态构建把关")
	}
	if testing.Short() {
		t.Skip("skipping 100k performance test in short mode")
	}
	srv, clk := newTestServer(t, func(o *Options, _ *ServerConfig) {
		o.DailyEventQuota = 500_000
		o.HostBackfillQuota = 500_000
	})

	uid, ukey := createUserHelper(t, srv, "PerfUser", "198.51.100.1")
	pid, pkey, _ := createPoolHelper(t, srv, "PerfPool", "198.51.100.2")
	auth := map[string]string{"Authorization": "Bearer " + ukey}
	poolCookies := loginSessionHelper(t, srv, pkey)

	doReq(t, srv, http.MethodPost, "/api/v1/me/pools",
		map[string]string{"pool_key": pkey, "nickname": "PerfUser"}, auth, nil)

	acc := model.LoginAccount(model.ProviderAnthropic, "perf@example.invalid", "org-perf")
	now := clk.Now().UnixMilli()
	const totalEvents = 100_000
	const spanMs = 14 * 24 * 3600 * 1000
	startTS := now - spanMs

	// 初始化主机与账号，开启共享（valid_from 覆盖全部 14 天）。
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now,
		Heartbeat: protocol.Heartbeat{HostID: "perf-host-1", Hostname: "perf-box", OS: "linux", AgentVersion: "1.0.0"},
		Accounts:  []model.Account{acc},
	})
	var accID int64
	if err := srv.db.QueryRow(`SELECT id FROM accounts WHERE user_id = ? AND account_key = ?`, uid, acc.Key).Scan(&accID); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.Exec(`
		INSERT INTO shares (pool_id, user_id, account_id, created_at, valid_from, valid_to, start_resolved)
		VALUES (?, ?, ?, ?, ?, NULL, 1)
	`, pid, uid, accID, startTS, startTS); err != nil {
		t.Fatal(err)
	}

	// 批量灌入 10 万条事件与 60 条 5h 周期观测（模拟 14 天真实数据）。
	tx, err := srv.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	evStmt, err := tx.Prepare(`
		INSERT INTO events (
			user_id, host_id, event_id, ts, clock_offset, effective_ts, received_at,
			client, client_version, parser_version, deleted,
			account_id, account_confidence, model, model_inferred, session,
			input_tokens, cache_read_tokens, cache_write_5m_tokens,
			cache_write_1h_tokens, output_tokens, reasoning_tokens
		) VALUES (?, 'perf-host-1', ?, ?, 0, ?, ?, 'claude-code', '1.0.0', 1, 0, ?, 'exact', ?, 0, 'sess1', 500, 1000, 50, 0, 200, 0)
	`)
	if err != nil {
		t.Fatal(err)
	}
	models := []string{"claude-sonnet-4-5", "claude-opus-4-6", "claude-haiku-4-5"}
	step := int64(spanMs) / totalEvents
	for i := 0; i < totalEvents; i++ {
		ts := startTS + int64(i)*step
		if _, err := evStmt.Exec(uid, fmt.Sprintf("perf-ev-%06d", i), ts, ts, now, accID, models[i%len(models)]); err != nil {
			t.Fatal(err)
		}
	}
	_ = evStmt.Close()

	obsStmt, err := tx.Prepare(`
		INSERT INTO quota_observations (
			user_id, host_id, account_id, quota_pool, used_fraction, reset_at, window_minutes,
			observed_at, clock_offset, effective_observed_at, client, disabled, plan_tier, received_at
		) VALUES (?, 'perf-host-1', ?, 'five_hour', ?, ?, 300, ?, 0, ?, 'claude-code', 0, 'pro', ?)
	`)
	if err != nil {
		t.Fatal(err)
	}
	const fiveH = 5 * 3600 * 1000
	for c := 0; c < 30; c++ {
		cStart := startTS + int64(c)*fiveH
		cEnd := cStart + fiveH
		obsAt := cStart + 4*3600*1000
		if _, err := obsStmt.Exec(uid, accID, 0.35, cEnd, obsAt, obsAt, now); err != nil {
			t.Fatal(err)
		}
	}
	_ = obsStmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	srv.cycleCache.InvalidateAll()

	// 1. 测量周期接口首次计算延迟（冷缓存，目标 < 2s）。
	t0 := time.Now()
	rec := doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	firstCyclesDur := time.Since(t0)
	if rec.Code != http.StatusOK {
		t.Fatalf("first cycles failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. 测量周期接口缓存命中延迟（目标 < 50ms）。
	var hitDurs []time.Duration
	for i := 0; i < 10; i++ {
		ts := time.Now()
		r := doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
		hitDurs = append(hitDurs, time.Since(ts))
		if r.Code != http.StatusOK {
			t.Fatalf("cached cycles failed: %d", r.Code)
		}
	}
	sort.Slice(hitDurs, func(i, j int) bool { return hitDurs[i] < hitDurs[j] })
	cacheHitP95 := hitDurs[len(hitDurs)-1]

	// 3. 并发压测：在 10 万事件基础上，同时并发运行池总览/周期只读查询 + 50 次连续上报（高于 50 次/分钟，覆盖突发负载），
	//    验证 WAL 读写分离下 ingest p95 < 200ms。
	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	for r := 0; r < 2; r++ {
		readerWG.Add(1)
		go func(id int) {
			defer readerWG.Done()
			for {
				select {
				case <-stopReaders:
					return
				default:
					if id == 0 {
						doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
					} else {
						doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
					}
				}
			}
		}(r)
	}

	const ingestCount = 50
	ingestDurs := make([]time.Duration, 0, ingestCount)
	for i := 0; i < ingestCount; i++ {
		ts := now + int64(i+1)*1000
		req := protocol.IngestRequest{
			Protocol:  protocol.Version,
			SentAt:    ts,
			Heartbeat: protocol.Heartbeat{HostID: "perf-host-1", Hostname: "perf-box", OS: "linux", AgentVersion: "1.0.0"},
			Events: []model.Event{{
				EventID: fmt.Sprintf("live-ev-%03d", i), TS: ts, Client: model.ClientClaudeCode, ParserVersion: 1,
				AccountRef: acc.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
				Tokens: model.Tokens{Input: 500, CacheRead: 1000, Output: 200},
			}},
		}
		start := time.Now()
		r := doReq(t, srv, http.MethodPost, "/api/v1/ingest", req, auth, nil)
		ingestDurs = append(ingestDurs, time.Since(start))
		if r.Code != http.StatusOK {
			close(stopReaders)
			readerWG.Wait()
			t.Fatalf("live ingest %d failed: %d %s", i, r.Code, r.Body.String())
		}
	}
	close(stopReaders)
	readerWG.Wait()

	sort.Slice(ingestDurs, func(i, j int) bool { return ingestDurs[i] < ingestDurs[j] })
	p50 := ingestDurs[len(ingestDurs)/2]
	p95 := ingestDurs[int(float64(len(ingestDurs)-1)*0.95)]
	maxDur := ingestDurs[len(ingestDurs)-1]

	t.Logf("100k events perf: cycles_first=%v, cycles_cache_hit_p95=%v, ingest_p50=%v, ingest_p95=%v, ingest_max=%v",
		firstCyclesDur, cacheHitP95, p50, p95, maxDur)

	if firstCyclesDur >= 2*time.Second {
		t.Errorf("cycles first compute too slow: %v >= 2s", firstCyclesDur)
	}
	if cacheHitP95 >= 50*time.Millisecond {
		t.Errorf("cycles cache hit too slow: %v >= 50ms", cacheHitP95)
	}
	if p95 >= 200*time.Millisecond {
		t.Errorf("ingest p95 under concurrent reads too slow: %v >= 200ms", p95)
	}
}

func setup100kServer(tb testing.TB) (*Server, string, string, []*http.Cookie, string, int64) {
	tb.Helper()
	dir := tb.TempDir()
	clk := newFakeClock(time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC))
	cm := NewMemoryConfigManager(ServerConfig{
		Listen:       "127.0.0.1:0",
		DataDir:      dir,
		SelfRegister: true,
	})
	srv, err := New(Options{
		Config:            cm,
		Now:               clk.Now,
		DailyEventQuota:   500_000,
		HostBackfillQuota: 500_000,
	})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = srv.Close() })

	// 直接走 SQLite + HTTP 创建用户/池并灌入 10 万条事件。
	now := clk.Now().UnixMilli()
	uid := "usr_bench"
	ukey := "BENC12345678"
	pid := "pol_bench"
	pkey := "POOL12345678"
	_, _ = srv.db.Exec(`INSERT INTO users (id, key_hash, name, created_at) VALUES (?, ?, 'Bench', ?)`, uid, HashSecret(ukey), now)
	_, _ = srv.db.Exec(`INSERT INTO pools (id, key_hash, admin_hash, name, created_at) VALUES (?, ?, ?, 'BenchPool', ?)`, pid, HashSecret(pkey), HashSecret("ADMIN12345678901"), now)
	_, _ = srv.db.Exec(`INSERT INTO pool_members (pool_id, user_id, nickname, joined_at) VALUES (?, ?, 'Bench', ?)`, pid, uid, now)

	acc := model.LoginAccount(model.ProviderAnthropic, "bench@example.invalid", "org-b")
	const totalEvents = 100_000
	const spanMs = 14 * 24 * 3600 * 1000
	startTS := now - spanMs

	_, _ = srv.db.Exec(`
		INSERT INTO hosts (user_id, host_id, hostname, os, arch, agent_version, channel, first_seen, last_heartbeat, last_event_at)
		VALUES (?, 'bench-host', 'bench-box', 'linux', 'amd64', '1.0.0', 'stable', ?, ?, ?)
	`, uid, startTS, now, now)
	res, err := srv.db.Exec(`
		INSERT INTO accounts (user_id, account_key, provider, kind, label, plan_tier, first_seen, last_seen)
		VALUES (?, ?, 'anthropic', 'login', 'bench@example.invalid', 'pro', ?, ?)
	`, uid, acc.Key, startTS, now)
	if err != nil {
		tb.Fatal(err)
	}
	accID, _ := res.LastInsertId()
	_, _ = srv.db.Exec(`
		INSERT INTO shares (pool_id, user_id, account_id, created_at, valid_from, valid_to, start_resolved)
		VALUES (?, ?, ?, ?, ?, NULL, 1)
	`, pid, uid, accID, startTS, startTS)

	tx, err := srv.db.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	evStmt, _ := tx.Prepare(`
		INSERT INTO events (
			user_id, host_id, event_id, ts, clock_offset, effective_ts, received_at,
			client, client_version, parser_version, deleted,
			account_id, account_confidence, model, model_inferred, session,
			input_tokens, cache_read_tokens, cache_write_5m_tokens,
			cache_write_1h_tokens, output_tokens, reasoning_tokens
		) VALUES (?, 'bench-host', ?, ?, 0, ?, ?, 'claude-code', '1.0.0', 1, 0, ?, 'exact', ?, 0, 's1', 500, 1000, 50, 0, 200, 0)
	`)
	models := []string{"claude-sonnet-4-5", "claude-opus-4-6", "claude-haiku-4-5"}
	step := int64(spanMs) / totalEvents
	for i := 0; i < totalEvents; i++ {
		ts := startTS + int64(i)*step
		_, _ = evStmt.Exec(uid, fmt.Sprintf("b-ev-%06d", i), ts, ts, now, accID, models[i%len(models)])
	}
	_ = evStmt.Close()

	obsStmt, _ := tx.Prepare(`
		INSERT INTO quota_observations (
			user_id, host_id, account_id, quota_pool, used_fraction, reset_at, window_minutes,
			observed_at, clock_offset, effective_observed_at, client, disabled, plan_tier, received_at
		) VALUES (?, 'bench-host', ?, 'five_hour', 0.35, ?, 300, ?, 0, ?, 'claude-code', 0, 'pro', ?)
	`)
	const fiveH = 5 * 3600 * 1000
	for c := 0; c < 30; c++ {
		cStart := startTS + int64(c)*fiveH
		obsAt := cStart + 4*3600*1000
		_, _ = obsStmt.Exec(uid, accID, cStart+fiveH, obsAt, obsAt, now)
	}
	_ = obsStmt.Close()
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
	srv.cycleCache.InvalidateAll()

	// 登录获取拼车会话 Cookie。
	sessTok, err := srv.createSession(tb.Context(), "pool", pid, sessionTTL)
	if err != nil {
		tb.Fatal(err)
	}
	cookies := []*http.Cookie{{Name: cookieSession, Value: sessTok}}
	return srv, pid, ukey, cookies, acc.Key, now
}

func BenchmarkPoolCycles100kCold(b *testing.B) {
	srv, pid, _, cookies, _, _ := setup100kServer(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		srv.cycleCache.Invalidate("pool", pid)
		req, _ := http.NewRequest(http.MethodGet, "http://tokshare.local/api/v1/pools/"+pid+"/cycles", nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := newDiscardRecorder()
		srv.ServeHTTP(rec, req)
		if rec.code != http.StatusOK {
			b.Fatalf("status %d", rec.code)
		}
	}
}

func BenchmarkPoolCycles100kCacheHit(b *testing.B) {
	srv, pid, _, cookies, _, _ := setup100kServer(b)
	// 预热缓存。
	req0, _ := http.NewRequest(http.MethodGet, "http://tokshare.local/api/v1/pools/"+pid+"/cycles", nil)
	for _, c := range cookies {
		req0.AddCookie(c)
	}
	srv.ServeHTTP(newDiscardRecorder(), req0)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req, _ := http.NewRequest(http.MethodGet, "http://tokshare.local/api/v1/pools/"+pid+"/cycles", nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := newDiscardRecorder()
		srv.ServeHTTP(rec, req)
		if rec.code != http.StatusOK {
			b.Fatalf("status %d", rec.code)
		}
	}
}

type discardRecorder struct {
	h    http.Header
	code int
}

func newDiscardRecorder() *discardRecorder {
	return &discardRecorder{h: make(http.Header), code: http.StatusOK}
}

func (d *discardRecorder) Header() http.Header         { return d.h }
func (d *discardRecorder) WriteHeader(code int)        { d.code = code }
func (d *discardRecorder) Write(p []byte) (int, error) { return len(p), nil }
