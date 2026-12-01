package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"tokshare/internal/agent"
	"tokshare/internal/collect"
	"tokshare/internal/config"
	"tokshare/internal/model"
	"tokshare/internal/server/poolread"
)

// e2eCollector 是可控采集器，用于驱动真实 internal/agent 扫描、补录、重扫、解析版本升级与删除标记。
type e2eCollector struct {
	mu            sync.Mutex
	client        model.Client
	parserVersion int
	sourcePath    string
	events        []collect.RawEvent
	obs           []collect.RawObservation
}

func (c *e2eCollector) Client() model.Client { return c.client }

func (c *e2eCollector) ParserVersion() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.parserVersion
}

func (c *e2eCollector) Discover(_ context.Context) ([]collect.Source, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Size 随事件数与版本变化，确保修改夹具后 agent 触发增量/全量重扫。
	return []collect.Source{{
		Path:    c.sourcePath,
		Size:    int64(len(c.events)*100 + c.parserVersion),
		ModTime: int64(len(c.events)*1000 + c.parserVersion),
	}}, nil
}

func (c *e2eCollector) Read(_ context.Context, src collect.Source, cur collect.Cursor, emit func(collect.Batch) error) error {
	c.mu.Lock()
	pv := c.parserVersion
	evs := make([]collect.RawEvent, len(c.events))
	for i, e := range c.events {
		e.Event.ParserVersion = pv
		e.SourcePath = src.Path
		evs[i] = e
	}
	obs := append([]collect.RawObservation(nil), c.obs...)
	c.mu.Unlock()

	if cur.Offset >= src.Size && len(evs) == 0 && len(obs) == 0 {
		return nil
	}
	return emit(collect.Batch{
		Events:       evs,
		Observations: obs,
		Cursor: collect.Cursor{
			Path:    src.Path,
			Size:    src.Size,
			ModTime: src.ModTime,
			Offset:  src.Size,
		},
	})
}

type e2eAccountSource struct {
	client model.Client
	acc    *model.Account
}

func (s *e2eAccountSource) Client() model.Client { return s.client }
func (s *e2eAccountSource) Current(_ context.Context) (*model.Account, error) {
	return s.acc, nil
}

// e2eFaultTransport 将真实 agent 的 HTTP 请求直接路由到真实 Server（无假服务端），
// 支持精确注入断网、服务端落库后响应丢失、以及服务端热替换（模拟备份回滚）。
type e2eFaultTransport struct {
	mu      sync.Mutex
	servers map[string]*Server
	offline map[string]bool
	dropRsp map[string]bool // 执行服务端写入后丢弃响应，模拟“服务端已入库但响应丢失”
}

func newE2ETransport() *e2eFaultTransport {
	return &e2eFaultTransport{
		servers: map[string]*Server{},
		offline: map[string]bool{},
		dropRsp: map[string]bool{},
	}
}

func (tr *e2eFaultTransport) SetServer(baseURL string, srv *Server) {
	tr.mu.Lock()
	tr.servers[baseURL] = srv
	tr.mu.Unlock()
}

func (tr *e2eFaultTransport) SetOffline(baseURL string, off bool) {
	tr.mu.Lock()
	tr.offline[baseURL] = off
	tr.mu.Unlock()
}

func (tr *e2eFaultTransport) SetDropResponse(baseURL string, drop bool) {
	tr.mu.Lock()
	tr.dropRsp[baseURL] = drop
	tr.mu.Unlock()
}

func (tr *e2eFaultTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := req.URL.Scheme + "://" + req.URL.Host
	tr.mu.Lock()
	srv := tr.servers[base]
	off := tr.offline[base]
	drop := tr.dropRsp[base]
	tr.mu.Unlock()

	if off || srv == nil {
		return nil, errors.New("simulated network unreachable")
	}

	reqClone := req.Clone(req.Context())
	reqClone.RemoteAddr = "198.51.100.42:54321"
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, reqClone)

	if drop {
		return nil, io.ErrUnexpectedEOF
	}
	return rec.Result(), nil
}

func queryServerMeOverview(t *testing.T, srv *Server, userKey string) poolread.UsageSummary {
	t.Helper()
	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/overview", nil, map[string]string{"Authorization": "Bearer " + userKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("server me/overview failed: %d %s", rec.Code, rec.Body.String())
	}
	return mustDecode[struct {
		Summary poolread.UsageSummary `json:"summary"`
	}](t, rec).Summary
}

func assertAgentMatchesServer(t *testing.T, label string, a *agent.Agent, targets []config.Target, srv *Server, userKey string) {
	t.Helper()
	rep, err := a.Store().LocalReport(context.Background(), targets)
	if err != nil {
		t.Fatalf("%s: agent LocalReport failed: %v", label, err)
	}
	sum := queryServerMeOverview(t, srv, userKey)
	if sum.Events != rep.TotalEvents || sum.TotalTokens != rep.TotalTokens {
		t.Fatalf("%s: mismatch between agent local (%d events, %d tokens) and server (%d events, %d tokens)",
			label, rep.TotalEvents, rep.TotalTokens, sum.Events, sum.TotalTokens)
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
}

// TestE2ERealAgentAndRealServerFaultRecovery 使用真实 internal/agent 与真实 internal/server，
// 端到端覆盖：断网、响应丢失、服务端回滚到旧备份、配额临界（200+Retryable）、重装 host_id、
// 解析更正与删除、两目标之一不可达、空模型事件，并核对两端合计完全一致且无重复（v1 验收 2/3/10）。
func TestE2ERealAgentAndRealServerFaultRecovery(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))

	// 启动两台真实服务端（srv1 为主目标，含磁盘 DB 供备份与回滚；srv2 为第二目标，用于双目标容灾测试）。
	srv1Dir := t.TempDir()
	srv1DBPath := filepath.Join(srv1Dir, "tokshare.db")
	srv1Cfg := NewMemoryConfigManager(ServerConfig{
		Listen:       "127.0.0.1:0",
		DataDir:      srv1Dir,
		SelfRegister: true,
	})
	openSrv1 := func(dailyQuota, backfillQuota int64) *Server {
		s, err := New(Options{
			Config:            srv1Cfg,
			DBPath:            srv1DBPath,
			Now:               clk.Now,
			DailyEventQuota:   dailyQuota,
			HostBackfillQuota: backfillQuota,
		})
		if err != nil {
			t.Fatalf("open srv1: %v", err)
		}
		return s
	}

	srv1 := openSrv1(100_000, 100_000)
	defer func() {
		if srv1 != nil {
			_ = srv1.Close()
		}
	}()
	srv2, _ := newTestServer(t, func(o *Options, _ *ServerConfig) {
		o.Now = clk.Now
	})

	uid1, key1 := createUserHelper(t, srv1, "E2EUser", "198.51.100.1")
	_, key2 := createUserHelper(t, srv2, "E2EUser", "198.51.100.2")

	const url1 = "http://srv1.local"
	const url2 = "http://srv2.local"
	tr := newE2ETransport()
	tr.SetServer(url1, srv1)
	tr.SetServer(url2, srv2)

	target1 := config.Target{Server: url1, Key: key1}
	target2 := config.Target{Server: url2, Key: key2}
	targets := []config.Target{target1, target2}

	acc := model.LoginAccount(model.ProviderAnthropic, "e2e@example.invalid", "org-e2e")
	t0 := clk.Now().UnixMilli()
	col := &e2eCollector{
		client:        model.ClientClaudeCode,
		parserVersion: 1,
		sourcePath:    "synthetic/sess-1.jsonl",
		events: []collect.RawEvent{
			{
				Event: model.Event{
					EventID: "e2e-ev-1", TS: t0, Client: model.ClientClaudeCode,
					Model: "claude-sonnet-4-5", Tokens: model.Tokens{Input: 1000, CacheRead: 500, Output: 200},
				},
				SessionID: "sess-1", AccountHint: &acc,
			},
			{
				Event: model.Event{
					EventID: "e2e-ev-2", TS: t0 + 1000, Client: model.ClientClaudeCode,
					Model: "claude-sonnet-4-5", Tokens: model.Tokens{Input: 800, Output: 100},
				},
				SessionID: "sess-1", AccountHint: &acc,
			},
			{
				// 空模型事件：应被真实服务端正常接受并与 agent 合计一致。
				Event: model.Event{
					EventID: "e2e-ev-nomodel", TS: t0 + 2000, Client: model.ClientClaudeCode,
					Model: "", Tokens: model.Tokens{Input: 300, Output: 50},
				},
				SessionID: "sess-1", AccountHint: &acc,
			},
		},
	}

	makeAgent := func(hostID, storeDir string) (*agent.Agent, *agent.Store) {
		st, err := agent.OpenStore(filepath.Join(storeDir, "state.db"), filepath.Join(storeDir, "state.db.bak"))
		if err != nil {
			t.Fatalf("OpenStore: %v", err)
		}
		cfg := &config.Config{
			Version: 1,
			HostID:  hostID,
			Targets: targets,
			Update:  config.Update{Policy: "off", Channel: "stable"},
		}
		a, err := agent.New(cfg, st, agent.Deps{
			Collectors:     []collect.Collector{col},
			AccountSources: []collect.AccountSource{&e2eAccountSource{client: model.ClientClaudeCode, acc: &acc}},
			AgentVersion:   "0.1.0-test",
		}, agent.Options{
			HTTPClient: &http.Client{Transport: tr},
			Now:        clk.Now,
			Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		if err != nil {
			t.Fatalf("agent.New: %v", err)
		}
		return a, st
	}

	ag, st := makeAgent("host-orig", t.TempDir())
	defer st.Close()

	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatalf("ScanOnce: %v", err)
	}

	// --- 场景 1：两目标之一不可达（v1 验收 2）+ 断网恢复 ---
	tr.SetOffline(url2, true)
	if _, err := ag.SyncTargetOnce(ctx, target2); err == nil {
		t.Fatal("expected target2 offline error")
	}
	if _, err := ag.SyncTargetOnce(ctx, target1); err != nil {
		t.Fatalf("target1 must succeed while target2 is offline: %v", err)
	}
	assertAgentMatchesServer(t, "target1-while-target2-offline", ag, targets, srv1, key1)
	if sum2 := queryServerMeOverview(t, srv2, key2); sum2.Events != 0 {
		t.Fatalf("target2 should still have 0 events while offline, got %+v", sum2)
	}

	// target2 恢复后补齐，两个目标与本机完全一致。
	tr.SetOffline(url2, false)
	if _, err := ag.SyncTargetOnce(ctx, target2); err != nil {
		t.Fatalf("target2 recovery sync failed: %v", err)
	}
	assertAgentMatchesServer(t, "target2-recovered", ag, targets, srv2, key2)

	// --- 场景 2：服务端已入库但响应丢失 -> 幂等重发无重复 ---
	clk.Advance(time.Minute)
	tDrop := clk.Now().UnixMilli()
	col.mu.Lock()
	col.events = append(col.events, collect.RawEvent{
		Event: model.Event{
			EventID: "e2e-ev-drop", TS: tDrop, Client: model.ClientClaudeCode,
			Model: "claude-sonnet-4-5", Tokens: model.Tokens{Input: 400, Output: 100},
		},
		SessionID: "sess-1", AccountHint: &acc,
	})
	col.mu.Unlock()
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatalf("ScanOnce drop: %v", err)
	}

	tr.SetDropResponse(url1, true)
	if _, err := ag.SyncTargetOnce(ctx, target1); err == nil {
		t.Fatal("expected dropped response error")
	}
	// 此时 srv1 实际已落库，但 agent 未收到响应仍保留待发；恢复响应后 agent 重发，按 event_id 幂等不重复！
	tr.SetDropResponse(url1, false)
	if _, err := ag.SyncTargetOnce(ctx, target1); err != nil {
		t.Fatalf("retry after dropped response failed: %v", err)
	}
	if _, err := ag.SyncTargetOnce(ctx, target2); err != nil {
		t.Fatalf("sync target2 failed: %v", err)
	}
	assertAgentMatchesServer(t, "after-dropped-response-retry", ag, targets, srv1, key1)

	// --- 场景 3：服务端回滚到旧备份（真实 SQLite 备份与回滚）-> 对账发现缺失并补发 ---
	// 关闭 srv1 做冷备份（确保 WAL 完整合入主库文件），再重开。
	if err := srv1.Close(); err != nil {
		t.Fatal(err)
	}
	backupDB := filepath.Join(t.TempDir(), "backup.db")
	copyFile(t, srv1DBPath, backupDB)
	srv1 = openSrv1(100_000, 100_000)
	tr.SetServer(url1, srv1)

	// 次日新增事件并上报到 srv1 & srv2。
	clk.Advance(24 * time.Hour)
	tDay2 := clk.Now().UnixMilli()
	col.mu.Lock()
	col.events = append(col.events, collect.RawEvent{
		Event: model.Event{
			EventID: "e2e-ev-day2", TS: tDay2, Client: model.ClientClaudeCode,
			Model: "claude-sonnet-4-5", Tokens: model.Tokens{Input: 600, Output: 150},
		},
		SessionID: "sess-1", AccountHint: &acc,
	})
	col.mu.Unlock()
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatalf("ScanOnce day2: %v", err)
	}
	if _, err := ag.SyncTargetOnce(ctx, target1); err != nil {
		t.Fatalf("sync day2 srv1: %v", err)
	}
	if _, err := ag.SyncTargetOnce(ctx, target2); err != nil {
		t.Fatalf("sync day2 srv2: %v", err)
	}
	assertAgentMatchesServer(t, "before-rollback", ag, targets, srv1, key1)

	// 将 srv1 回滚到旧备份（丢失 e2e-ev-day2）！
	if err := srv1.Close(); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(srv1DBPath + "-wal")
	_ = os.Remove(srv1DBPath + "-shm")
	copyFile(t, backupDB, srv1DBPath)
	srv1 = openSrv1(100_000, 100_000)
	tr.SetServer(url1, srv1)

	if sumBeforeRec := queryServerMeOverview(t, srv1, key1); sumBeforeRec.Events != 4 {
		t.Fatalf("rolled back srv1 should only have 4 events, got %+v", sumBeforeRec)
	}
	// 真实 agent 执行对账 -> 检出不一致日期 -> 立即重发补齐！
	mismatched, err := ag.ReconcileTargetOnce(ctx, target1)
	if err != nil {
		t.Fatalf("ReconcileTargetOnce after rollback: %v", err)
	}
	if mismatched == 0 {
		t.Fatal("expected reconcile to detect missing day after DB rollback")
	}
	if _, err := ag.SyncTargetOnce(ctx, target1); err != nil {
		t.Fatalf("resync after rollback failed: %v", err)
	}
	assertAgentMatchesServer(t, "after-rollback-reconcile", ag, targets, srv1, key1)

	// --- 场景 4：配额临界（200 + Retryable=true + Retry-After）---
	// 将 srv1 重开为每日配额 1 条，并把 host-orig 补录余量清零，新进 3 条事件：
	// 第 1 次 SyncTargetOnce：收下 1 条（HTTP 200），其余 2 条 Retryable=true 不被 agent 隔离也不写 rejected_events；
	// 推进到次日后重开/恢复配额再同步：其余 2 条顺利补齐，合计完全一致！
	if err := srv1.Close(); err != nil {
		t.Fatal(err)
	}
	srv1 = openSrv1(1, 1)
	tr.SetServer(url1, srv1)
	_, _ = srv1.db.Exec(`UPDATE hosts SET backfill_quota_remaining = 0 WHERE user_id = ?`, uid1)
	_, _ = srv1.db.Exec(`DELETE FROM daily_ingest_counters WHERE user_id = ?`, uid1)

	clk.Advance(time.Hour)
	tQ := clk.Now().UnixMilli()
	col.mu.Lock()
	for i := 1; i <= 3; i++ {
		col.events = append(col.events, collect.RawEvent{
			Event: model.Event{
				EventID: "e2e-ev-q" + string(rune('0'+i)), TS: tQ + int64(i)*1000, Client: model.ClientClaudeCode,
				Model: "claude-sonnet-4-5", Tokens: model.Tokens{Input: 200, Output: 50},
			},
			SessionID: "sess-1", AccountHint: &acc,
		})
	}
	col.mu.Unlock()
	if _, err := ag.ScanOnce(ctx); err != nil {
		t.Fatalf("ScanOnce quota: %v", err)
	}

	qSync, err := ag.SyncTargetOnce(ctx, target1)
	if err != nil {
		t.Fatalf("quota boundary sync should return HTTP 200 (no error), got: %v", err)
	}
	if qSync.Accepted != 1 || qSync.RetryableEventRejects != 2 || qSync.Rejected != 0 || qSync.RetryAfter <= 0 {
		t.Fatalf("expected 1 accepted + 2 retryable + RetryAfter>0, got %+v", qSync)
	}
	// 确认 agent 未永久隔离，2 条仍为 pending；且服务端 rejected_events 为 0。
	repQ, _ := ag.Store().LocalReport(ctx, targets)
	if repQ.Targets[0].Rejected != 0 || repQ.Targets[0].Pending != 2 {
		t.Fatalf("agent should keep 2 retryable events pending (not rejected), got %+v", repQ.Targets[0])
	}
	var rejCnt int
	_ = srv1.db.QueryRow(`SELECT COUNT(*) FROM rejected_events`).Scan(&rejCnt)
	if rejCnt != 0 {
		t.Fatalf("server must not record retryable rejects in rejected_events, got %d", rejCnt)
	}

	// 推进到次日并调回充足配额，再次同步，剩余 2 条全部收敛！
	clk.Advance(24 * time.Hour)
	if err := srv1.Close(); err != nil {
		t.Fatal(err)
	}
	srv1 = openSrv1(100_000, 100_000)
	tr.SetServer(url1, srv1)
	if _, err := ag.SyncTargetOnce(ctx, target1); err != nil {
		t.Fatalf("next day sync srv1 failed: %v", err)
	}
	if _, err := ag.SyncTargetOnce(ctx, target2); err != nil {
		t.Fatalf("sync srv2 failed: %v", err)
	}
	assertAgentMatchesServer(t, "after-quota-recovery", ag, targets, srv1, key1)
	assertAgentMatchesServer(t, "after-quota-recovery-srv2", ag, targets, srv2, key2)

	// --- 场景 5：解析更正与删除（parser_version 1 -> 2，修正 e2e-ev-1 token，删除 e2e-ev-2）---
	clk.Advance(time.Minute)
	col.mu.Lock()
	col.parserVersion = 2
	col.events[0].Event.Tokens = model.Tokens{Input: 1500, CacheRead: 500, Output: 250} // 修正值
	// 删除索引 1 的 e2e-ev-2，真实 agent 重扫同源文件时会自动对消失的 event_id 发 deleted=true！
	col.events = append(col.events[:1], col.events[2:]...)
	col.mu.Unlock()

	scanRes, err := ag.ScanOnce(ctx)
	if err != nil {
		t.Fatalf("ScanOnce parser v2: %v", err)
	}
	if scanRes.EventsCorrected == 0 || scanRes.EventsDeleted == 0 {
		t.Fatalf("expected agent to detect correction & deletion on parser v2, got %+v", scanRes)
	}
	if _, err := ag.SyncTargetOnce(ctx, target1); err != nil {
		t.Fatalf("sync parser v2 srv1: %v", err)
	}
	if _, err := ag.SyncTargetOnce(ctx, target2); err != nil {
		t.Fatalf("sync parser v2 srv2: %v", err)
	}
	assertAgentMatchesServer(t, "after-parser-v2-srv1", ag, targets, srv1, key1)
	assertAgentMatchesServer(t, "after-parser-v2-srv2", ag, targets, srv2, key2)
	if m, err := ag.ReconcileTargetOnce(ctx, target1); err != nil || m != 0 {
		t.Fatalf("reconcile after correction/deletion should be 0 mismatches, got m=%d err=%v", m, err)
	}

	// --- 场景 6：重装客户端、更换 host_id 重扫 -> 合计不变且对账收敛（v1 验收 3）---
	clk.Advance(time.Minute)
	ag2, st2 := makeAgent("host-reinstalled", t.TempDir())
	defer st2.Close()

	if _, err := ag2.ScanOnce(ctx); err != nil {
		t.Fatalf("reinstalled agent ScanOnce: %v", err)
	}
	if _, err := ag2.SyncTargetOnce(ctx, target1); err != nil {
		t.Fatalf("reinstalled agent sync srv1: %v", err)
	}
	if _, err := ag2.SyncTargetOnce(ctx, target2); err != nil {
		t.Fatalf("reinstalled agent sync srv2: %v", err)
	}
	assertAgentMatchesServer(t, "after-reinstall-srv1", ag2, targets, srv1, key1)
	assertAgentMatchesServer(t, "after-reinstall-srv2", ag2, targets, srv2, key2)
	if m, err := ag2.ReconcileTargetOnce(ctx, target1); err != nil || m != 0 {
		t.Fatalf("reinstalled host_id reconcile must converge to 0 mismatches, got m=%d err=%v", m, err)
	}
	if m, err := ag2.ReconcileTargetOnce(ctx, target2); err != nil || m != 0 {
		t.Fatalf("reinstalled host_id reconcile srv2 must converge to 0 mismatches, got m=%d err=%v", m, err)
	}
}
