package server

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"

	"tokshare/internal/cycles"
	"tokshare/internal/model"
	"tokshare/internal/pricing"
	"tokshare/internal/protocol"
	"tokshare/internal/server/poolread"
)

// TestRework1QuotaBoundaryPersistsHeartbeatObsAndPartialEvents 验证返工 1：
// 配额临界时，心跳与观测始终落库，配额内事件能收下，429 不影响主机在线状态，次日继续收敛。
func TestRework1QuotaBoundaryPersistsHeartbeatObsAndPartialEvents(t *testing.T) {
	srv, clk := newTestServer(t, func(o *Options, _ *ServerConfig) {
		o.DailyEventQuota = 3
		o.HostBackfillQuota = 0 // 显式聚焦每日配额临界（默认 <=0 会回退默认值，因此先写 1 再消耗 1 条）
	})
	// 将主机初始补录配额手动设为 0，精确构造 dailyQuota=3、backfill=0 的临界场景。
	uid, ukey := createUserHelper(t, srv, "QuotaUser", "198.51.100.1")
	auth := map[string]string{"Authorization": "Bearer " + ukey}
	acc := model.LoginAccount(model.ProviderAnthropic, "q@example.invalid", "org-q")
	t0 := clk.Now().UnixMilli()

	// 先发 1 条事件建立主机，再把 backfill_quota_remaining 置 0（此时 dailyUsed=1，剩余配额 2）。
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box-q"},
		Accounts:  []model.Account{acc},
		Events: []model.Event{{
			EventID: "e1", TS: t0, Client: model.ClientClaudeCode, ParserVersion: 1,
			AccountRef: acc.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: 100, Output: 50},
		}},
	})
	if _, err := srv.db.Exec(`UPDATE hosts SET backfill_quota_remaining = 0 WHERE user_id = ? AND host_id = 'h1'`, uid); err != nil {
		t.Fatal(err)
	}

	// 推进 5 分钟，单批提交 4 条新事件 + 1 条配额观测 + 心跳（剩余配额 2）：
	// 期望：返回 HTTP 200 + Retry-After，心跳、观测与前 2 条事件 (e2, e3) 落库，超出的 e4/e5 逐条 Retryable=true 且不写 rejected_events！
	clk.Advance(5 * time.Minute)
	t1 := clk.Now().UnixMilli()
	makeEv := func(id string, ts int64) model.Event {
		return model.Event{
			EventID: id, TS: ts, Client: model.ClientClaudeCode, ParserVersion: 1,
			AccountRef: acc.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: 100, Output: 50},
		}
	}
	rec := doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t1,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box-q"},
		Events:    []model.Event{makeEv("e2", t1), makeEv("e3", t1+1), makeEv("e4", t1+2), makeEv("e5", t1+3)},
		Observations: []model.Observation{{
			AccountRef: acc.Key, QuotaPool: "five_hour", UsedFraction: 0.4,
			ResetAt: t1 + 4*3600*1000, WindowMin: 300, ObservedAt: t1, Client: model.ClientClaudeCode,
		}},
	}, auth, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 200 with Retry-After, got %d %s", rec.Code, rec.Body.String())
	}
	partResp := mustDecode[protocol.IngestResponse](t, rec)
	// Accepted = 2 events (e2, e3) + 1 observation = 3；Rejected = e4(idx 2), e5(idx 3) 均 Retryable=true。
	if partResp.Accepted != 3 || len(partResp.Rejected) != 2 {
		t.Fatalf("expected 3 accepted + 2 retryable rejected, got %+v", partResp)
	}
	for idx, rj := range partResp.Rejected {
		if rj.Kind != "event" || !rj.Retryable || rj.Reason != "daily_quota_exceeded" || rj.Index != idx+2 {
			t.Fatalf("unexpected retryable reject[%d]: %+v", idx, rj)
		}
	}

	// 检查主机在线状态、心跳时间与 rejected_count：必须为 online，且 retryable 不计入 rejected_count / rejected_events。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/hosts", nil, auth, nil)
	hosts := mustDecode[struct {
		Hosts []struct {
			LastHeartbeat int64  `json:"last_heartbeat"`
			OnlineStatus  string `json:"online_status"`
			RejectedCount int64  `json:"rejected_count"`
		} `json:"hosts"`
	}](t, rec).Hosts
	if len(hosts) != 1 || hosts[0].OnlineStatus != "online" || hosts[0].LastHeartbeat != t1 || hosts[0].RejectedCount != 0 {
		t.Fatalf("quota retryable must keep host online and rejected_count=0; got %+v", hosts)
	}
	var rejRows int
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM rejected_events`).Scan(&rejRows)
	if rejRows != 0 {
		t.Fatalf("retryable events must not enter rejected_events, got %d", rejRows)
	}

	// 检查配额内事件 e1, e2, e3 已落库（共 3 条）且观测已落库（1 条）。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/events", nil, auth, nil)
	evTotal := mustDecode[struct {
		Total int64 `json:"total"`
	}](t, rec).Total
	if evTotal != 3 {
		t.Fatalf("expected 3 events persisted within quota (e1..e3), got %d", evTotal)
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/observations", nil, auth, nil)
	obsList := mustDecode[struct {
		Observations []PersonalObservation `json:"observations"`
	}](t, rec).Observations
	if len(obsList) != 1 {
		t.Fatalf("expected observation persisted on quota-boundary batch, got %d", len(obsList))
	}

	// 配额已满后再过 5 分钟再次重试（携带 e4, e5）：仍返回 200 + Retryable=true，心跳依然更新，主机持续 online！
	clk.Advance(5 * time.Minute)
	t2 := clk.Now().UnixMilli()
	rec = doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t2,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box-q"},
		Events:    []model.Event{makeEv("e4", t1+2), makeEv("e5", t1+3)},
	}, auth, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 200+Retry-After when full, got %d", rec.Code)
	}
	fullResp := mustDecode[protocol.IngestResponse](t, rec)
	if fullResp.Accepted != 0 || len(fullResp.Rejected) != 2 || !fullResp.Rejected[0].Retryable {
		t.Fatalf("expected 0 accepted + 2 retryable, got %+v", fullResp)
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/hosts", nil, auth, nil)
	hosts = mustDecode[struct {
		Hosts []struct {
			LastHeartbeat int64  `json:"last_heartbeat"`
			OnlineStatus  string `json:"online_status"`
			RejectedCount int64  `json:"rejected_count"`
		} `json:"hosts"`
	}](t, rec).Hosts
	if hosts[0].OnlineStatus != "online" || hosts[0].LastHeartbeat != t2 || hosts[0].RejectedCount != 0 {
		t.Fatalf("heartbeat must update even when quota is full; got %+v", hosts)
	}

	// 次日 UTC 重发整批 e2..e5：e2/e3 幂等不占配额，e4/e5 全部入库，最终 5 条且 HTTP 200！
	clk.Advance(24 * time.Hour)
	tNext := clk.Now().UnixMilli()
	rec = doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    tNext,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box-q"},
		Events:    []model.Event{makeEv("e2", t1), makeEv("e3", t1+1), makeEv("e4", t1+2), makeEv("e5", t1+3)},
	}, auth, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("next day retry should succeed (200), got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/events", nil, auth, nil)
	evTotal = mustDecode[struct {
		Total int64 `json:"total"`
	}](t, rec).Total
	if evTotal != 5 {
		t.Fatalf("expected all 5 events after next-day retry, got %d", evTotal)
	}
}

// TestRework2ShareStartIgnoresZeroUsedSlidingReset 验证返工 2：
// findCurrent7dStartTx 与 24h 起点前移均排除 used_fraction=0 的滑动 reset 观测，不把起点算早。
func TestRework2ShareStartIgnoresZeroUsedSlidingReset(t *testing.T) {
	srv, clk := newTestServer(t)
	_, ukey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	pid, _ := createPoolWithProviderHelper(t, srv, ukey, "PoolZero", "Alice", "anthropic", "", "198.51.100.2")
	auth := map[string]string{"Authorization": "Bearer " + ukey}
	poolCookies := loginSessionHelper(t, srv, ukey)

	acc := model.LoginAccount(model.ProviderAnthropic, "zero@example.invalid", "org-z")
	t0 := clk.Now().UnixMilli()

	// 上报 1 条 2 天前的历史事件 + 1 条 used_fraction=0 的滑动 reset 7d 观测（reset_at = t0 + 4d，若未排除会把起点算成 t0 - 3d）。
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box"},
		Accounts:  []model.Account{acc},
		Observations: []model.Observation{{
			AccountRef: acc.Key, QuotaPool: "seven_day", UsedFraction: 0,
			ResetAt: t0 + 4*dayMs, WindowMin: 10080, ObservedAt: t0 - 1000, Client: model.ClientClaudeCode,
		}},
		Events: []model.Event{{
			EventID: "ev-2d-ago", TS: t0 - 2*dayMs, Client: model.ClientClaudeCode, ParserVersion: 1,
			AccountRef: acc.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: 1000, Output: 200},
		}},
	})

	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil, auth, nil)
	accID := mustDecode[struct {
		Accounts []struct {
			ID int64 `json:"id"`
		} `json:"accounts"`
	}](t, rec).Accounts[0].ID

	// 开始共享：因为只有 used=0 的观测，起点必须是 t0 且 start_resolved=false！
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares",
		map[string]any{"pool_id": pid, "account_id": accID}, auth, nil)
	sh := mustDecode[struct {
		ValidFrom     int64 `json:"valid_from"`
		StartResolved bool  `json:"start_resolved"`
	}](t, rec)
	if sh.ValidFrom != t0 || sh.StartResolved {
		t.Fatalf("used=0 sliding reset must not resolve share start early; got %+v (want valid_from=%d resolved=false)", sh, t0)
	}

	// 1 小时后再收到另一条 used=0 的 7d 观测：依然不得触发 24h 前移！
	clk.Advance(time.Hour)
	t1 := clk.Now().UnixMilli()
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t1,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box"},
		Observations: []model.Observation{{
			AccountRef: acc.Key, QuotaPool: "seven_day", UsedFraction: 0,
			ResetAt: t0 + 4*dayMs, WindowMin: 10080, ObservedAt: t1, Client: model.ClientClaudeCode,
		}},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	if ov := mustDecode[poolread.PoolOverview](t, rec); ov.Summary.Events != 0 {
		t.Fatalf("used=0 observation must not advance share start and leak historical event; got %+v", ov.Summary)
	}

	// 2 小时后收到真正 used=0.15 的 7d 观测 [t0 - 3d, t0 + 4d) -> 此时才前移并包含 ev-2d-ago！
	clk.Advance(time.Hour)
	t2 := clk.Now().UnixMilli()
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t2,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box"},
		Observations: []model.Observation{{
			AccountRef: acc.Key, QuotaPool: "seven_day", UsedFraction: 0.15,
			ResetAt: t0 + 4*dayMs, WindowMin: 10080, ObservedAt: t2, Client: model.ClientClaudeCode,
		}},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	if ov := mustDecode[poolread.PoolOverview](t, rec); ov.Summary.Events != 1 || ov.Summary.TotalTokens != 1200 {
		t.Fatalf("used>0 7d observation should advance start; got %+v", ov.Summary)
	}
}

// TestRework3ReinstallNewHostIDReconcileConverges 验证返工 3：
// 重装后 host_id 变化重报既有 event_id，对账收敛（支持 gzip）且合计不变。
func TestRework3ReinstallNewHostIDReconcileConverges(t *testing.T) {
	srv, clk := newTestServer(t)
	_, ukey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	auth := map[string]string{"Authorization": "Bearer " + ukey}
	acc := model.LoginAccount(model.ProviderOpenAI, "re@example.invalid", "ws-1")
	t0 := clk.Now().UnixMilli()
	day := time.UnixMilli(t0).UTC().Format("2006-01-02")

	// 旧主机 host-old 上报 2 条事件。
	evs := []model.Event{
		{
			EventID: "re-ev-1", TS: t0, Client: model.ClientCodex, ParserVersion: 1,
			AccountRef: acc.Key, Confidence: model.ConfidenceExact, Model: "gpt-5",
			Tokens: model.Tokens{Input: 300, Output: 100},
		},
		{
			EventID: "re-ev-2", TS: t0 + 1000, Client: model.ClientCodex, ParserVersion: 1,
			AccountRef: acc.Key, Confidence: model.ConfidenceExact, Model: "gpt-5",
			Tokens: model.Tokens{Input: 400, Output: 200},
		},
	}
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0,
		Heartbeat: protocol.Heartbeat{HostID: "host-old", Hostname: "my-pc"},
		Accounts:  []model.Account{acc},
		Events:    evs,
	})

	// 重装后换了 host-new，重扫本地日志上报相同的 2 条 event_id。
	clk.Advance(time.Hour)
	t1 := clk.Now().UnixMilli()
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t1,
		Heartbeat: protocol.Heartbeat{HostID: "host-new", Hostname: "my-pc"},
		Accounts:  []model.Account{acc},
		Events:    evs,
	})

	// 1. 合计必须保持不变（仍为 2 条、1000 tokens，绝不翻倍）。
	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/overview", nil, auth, nil)
	ov := mustDecode[struct {
		Summary poolread.UsageSummary `json:"summary"`
	}](t, rec)
	if ov.Summary.Events != 2 || ov.Summary.TotalTokens != 1000 {
		t.Fatalf("reinstall rescan must keep totals unchanged; got %+v", ov.Summary)
	}

	// 2. host-new 发送 gzip 压缩的对账请求 -> 必须立即收敛（mismatched 为空）！
	recReq := protocol.ReconcileRequest{
		Protocol: protocol.Version,
		HostID:   "host-new",
		Days:     []protocol.DayTotal{{Day: day, Client: model.ClientCodex, Count: 2, Tokens: 1000}},
	}
	raw, _ := json.Marshal(recReq)
	rec = doReq(t, srv, http.MethodPost, "/api/v1/reconcile", gzipBytes(t, raw),
		map[string]string{"Authorization": "Bearer " + ukey, "Content-Encoding": "gzip"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("gzip reconcile failed: %d %s", rec.Code, rec.Body.String())
	}
	recResp := mustDecode[protocol.ReconcileResponse](t, rec)
	if len(recResp.Mismatched) != 0 {
		t.Fatalf("expected reconcile converged for host-new, got mismatched=%+v", recResp.Mismatched)
	}
}

// TestRework4And5RejectedEventsPerCycleIsolationAndHostFields 验证返工 4、5 及 cycles+pricing 真实集成：
// - 被拒事件带时间戳仅影响所属周期，不影响后续周期（可正常参与 K 校准）
// - 同一 event_id 后来被接受后清除被拒记录，原周期恢复完整
// - 未共享账号/未贡献主机的被拒事件绝不泄露到拼车池
// - poolread.Hosts 的 FirstSeen/Pending/Backfilling 传入 cycles，未贡献主机被隔离
// - 站点价格覆盖生效且 GET /api/v1/prices 返回内置价+覆盖
// - 周期结果缓存命中并在数据变化时自动失效
func TestRework4And5RejectedEventsPerCycleIsolationAndHostFields(t *testing.T) {
	srv, clk := newTestServer(t)
	_, aliceKey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	pid, _ := createPoolWithProviderHelper(t, srv, aliceKey, "IntPool", "Alice", "anthropic", "", "198.51.100.2")
	auth := map[string]string{"Authorization": "Bearer " + aliceKey}
	poolCookies := loginSessionHelper(t, srv, aliceKey)

	accShared := model.LoginAccount(model.ProviderAnthropic, "shared@example.invalid", "org-1")
	accPrivate := model.LoginAccount(model.ProviderAnthropic, "private@example.invalid", "org-2")

	// 设置起始时间，建立两个连续 5h 周期：
	// Cycle 1: [base, base + 5h)
	// Cycle 2: [base + 5h, base + 10h)
	base := clk.Now().UnixMilli()
	c1End := base + 5*3600*1000
	c2End := base + 10*3600*1000

	// 在 base 时刻先注册账号并共享 accShared（共享起点设为 base - 1h，确保 Cycle 1 & 2 均完整覆盖）。
	clk.Advance(-time.Hour)
	tShare := clk.Now().UnixMilli()
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    tShare,
		Heartbeat: protocol.Heartbeat{HostID: "h-shared", Hostname: "shared-pc", OS: "linux", AgentVersion: "1.0.0"},
		Accounts:  []model.Account{accShared, accPrivate},
	})
	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil, auth, nil)
	var sharedAccID int64
	for _, a := range mustDecode[struct {
		Accounts []struct {
			ID  int64  `json:"id"`
			Key string `json:"key"`
		} `json:"accounts"`
	}](t, rec).Accounts {
		if a.Key == accShared.Key {
			sharedAccID = a.ID
		}
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares",
		map[string]any{"pool_id": pid, "account_id": sharedAccID}, auth, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("share failed: %d %s", rec.Code, rec.Body.String())
	}

	// 推进到 c2End + 1m（两个周期均已结束），上报：
	// - Cycle 1：1 条合法事件 + 1 条被拒事件（属于 accShared，在 Cycle 1 内）+ 1 条 5h 观测
	// - Cycle 2：1 条合法事件 + 1 条 5h 观测 + 1 条属于未共享 accPrivate 的被拒事件（在 Cycle 2 内，绝不得影响池 Cycle 2！）
	// - 未贡献主机 h-unshared：离线且有 pending=99，只用 accPrivate（绝不得使池周期标为 host_offline_unbackfilled！）
	clk.Advance(11*time.Hour + time.Minute)
	tNow := clk.Now().UnixMilli()

	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    base, // 模拟很久以前就离线
		Heartbeat: protocol.Heartbeat{HostID: "h-unshared", Hostname: "secret-pc", Pending: 99, Backfilling: true},
		Events: []model.Event{{
			EventID: "priv-bad", TS: c1End + 1000, Client: model.ClientClaudeCode, ParserVersion: 1,
			AccountRef: accPrivate.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: -10}, // 非法被拒
		}},
	})

	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    tNow,
		Heartbeat: protocol.Heartbeat{HostID: "h-shared", Hostname: "shared-pc", OS: "linux", AgentVersion: "1.0.0", Pending: 0, Backfilling: false},
		Observations: []model.Observation{
			{
				AccountRef: accShared.Key, QuotaPool: "five_hour", UsedFraction: 0.40,
				ResetAt: c1End, WindowMin: 300, ObservedAt: base + 2*3600*1000, Client: model.ClientClaudeCode,
			},
			{
				AccountRef: accShared.Key, QuotaPool: "five_hour", UsedFraction: 0.50,
				ResetAt: c2End, WindowMin: 300, ObservedAt: c1End + 2*3600*1000, Client: model.ClientClaudeCode,
			},
		},
		Events: []model.Event{
			{
				EventID: "c1-ok", TS: base + 3600*1000, Client: model.ClientClaudeCode, ParserVersion: 1,
				AccountRef: accShared.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
				Tokens: model.Tokens{Input: 1_000_000, Output: 0}, // 内置价 $3.00 / 1M input
			},
			{
				EventID: "c1-bad", TS: base + 7200*1000, Client: model.ClientClaudeCode, ParserVersion: 1,
				AccountRef: accShared.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
				Tokens: model.Tokens{Input: -5}, // 被拒，落在 Cycle 1
			},
			{
				EventID: "c2-ok", TS: c1End + 3600*1000, Client: model.ClientClaudeCode, ParserVersion: 1,
				AccountRef: accShared.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
				Tokens: model.Tokens{Input: 1_000_000, Output: 0}, // 内置价 $3.00
			},
			{
				EventID: "c2-priv-bad", TS: c1End + 7200*1000, Client: model.ClientClaudeCode, ParserVersion: 1,
				AccountRef: accPrivate.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
				Tokens: model.Tokens{Input: -1}, // 未共享账号被拒，绝不得污染 Cycle 2！
			},
		},
	})

	// 1. 查询拼车池周期：
	//    - Cycle 1 应标为 Complete=false（原因仅 rejected_events）
	//    - Cycle 2 应标为 Complete=true！（既不受 Cycle 1 的被拒影响，也不受未共享账号被拒或离线未贡献主机 h-unshared 影响！）
	//    - 使用内置官方价计算：ReportedUSD == 3.0
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("pool cycles failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "private@example.invalid") || strings.Contains(rec.Body.String(), "h-unshared") {
		t.Fatalf("pool cycles leaked private data: %s", rec.Body.String())
	}
	res := mustDecode[cycles.Result](t, rec)
	if len(res.Cycles) != 2 {
		t.Fatalf("expected 2 cycles, got %d", len(res.Cycles))
	}
	// Cycles 按 StartsAt 倒序：[0]=Cycle 2, [1]=Cycle 1。
	c2, c1 := res.Cycles[0], res.Cycles[1]
	if !c2.Complete {
		t.Fatalf("Cycle 2 must be complete (unaffected by Cycle 1 reject or private host/account), got reasons=%+v", c2.IncompleteReasons)
	}
	if c1.Complete || len(c1.IncompleteReasons) != 1 || c1.IncompleteReasons[0] != cycles.IncompleteRejectedEvents {
		t.Fatalf("Cycle 1 must be incomplete solely due to rejected_events, got complete=%v reasons=%+v", c1.Complete, c1.IncompleteReasons)
	}
	if math.Abs(c2.ReportedUSD-3.0) > 1e-6 {
		t.Fatalf("expected built-in pricing $3.0 for 1M input claude-sonnet-4-5, got %.6f", c2.ReportedUSD)
	}

	// 2. 修复 c1-bad 并重新上报：被拒记录被清除 -> 缓存自动失效 -> Cycle 1 恢复 Complete=true！
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    tNow + 1000,
		Heartbeat: protocol.Heartbeat{HostID: "h-shared", Hostname: "shared-pc", OS: "linux", AgentVersion: "1.0.0"},
		Events: []model.Event{{
			EventID: "c1-bad", TS: base + 7200*1000, Client: model.ClientClaudeCode, ParserVersion: 1,
			AccountRef: accShared.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: 500_000, Output: 0}, // $1.50
		}},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	res = mustDecode[cycles.Result](t, rec)
	if !res.Cycles[1].Complete || math.Abs(res.Cycles[1].ReportedUSD-4.5) > 1e-6 {
		t.Fatalf("after c1-bad accepted, Cycle 1 must recover Complete=true and $4.50; got complete=%v usd=%.4f reasons=%+v",
			res.Cycles[1].Complete, res.Cycles[1].ReportedUSD, res.Cycles[1].IncompleteReasons)
	}

	// 3. 确认 h-shared 的 Backfilling=true 传入 cycles 会正确标为 host_offline_unbackfilled。
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    tNow + 2000,
		Heartbeat: protocol.Heartbeat{HostID: "h-shared", Hostname: "shared-pc", OS: "linux", AgentVersion: "1.0.0", Backfilling: true, Pending: 10},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	res = mustDecode[cycles.Result](t, rec)
	if res.Cycles[0].Complete {
		t.Fatalf("expected backfilling host to mark Cycle 2 incomplete, got complete=true")
	}

	// 4. 站点价格覆盖接入 pricing + 失效周期缓存 + GET /api/v1/prices 返回内置价+覆盖！
	adminLogin := doReq(t, srv, http.MethodPost, "/api/v1/site-admin/session",
		map[string]string{"password": "admin-pass-123"}, nil, nil)
	adminCookies := adminLogin.Result().Cookies()

	rec = doReq(t, srv, http.MethodPost, "/api/v1/site-admin/prices", map[string]any{
		"model_pattern":   "claude-sonnet-4-5",
		"provider":        "anthropic",
		"effective_from":  base - dayMs,
		"input_per_mtok":  10.0, // 覆盖内置价 $3.0 -> $10.0
		"output_per_mtok": 20.0,
		"source_url":      "https://example.invalid/custom",
		"note":            "test-override",
	}, map[string]string{"Origin": "http://tokshare.local"}, adminCookies)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create price override failed: %d %s", rec.Code, rec.Body.String())
	}

	// GET /api/v1/prices 必须同时包含 builtin 条目与 site 覆盖条目。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/prices", nil, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/prices failed: %d", rec.Code)
	}
	pricesResp := mustDecode[struct {
		Prices    []pricing.Entry `json:"prices"`
		Overrides []PriceRule     `json:"overrides"`
	}](t, rec)
	hasBuiltin, hasSite := false, false
	for _, e := range pricesResp.Prices {
		if e.Scope == pricing.ScopeBuiltin {
			hasBuiltin = true
		}
		if e.Scope == pricing.ScopeSite && e.Model == "claude-sonnet-4-5" && e.Rates.Input == 10.0 {
			hasSite = true
		}
	}
	if !hasBuiltin || !hasSite || len(pricesResp.Overrides) != 1 {
		t.Fatalf("GET /api/v1/prices must return builtin + overrides; hasBuiltin=%v hasSite=%v overrides=%d",
			hasBuiltin, hasSite, len(pricesResp.Overrides))
	}

	// 周期接口缓存已因改价失效，Cycle 2 的 1M input 现应按覆盖价 $10.0 计算！
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	res = mustDecode[cycles.Result](t, rec)
	if math.Abs(res.Cycles[0].ReportedUSD-10.0) > 1e-6 {
		t.Fatalf("site price override did not take effect on pool cycles: got %.4f want 10.0", res.Cycles[0].ReportedUSD)
	}

	// 5. 个人空间周期接口 /api/v1/me/cycles 返回 ModePersonal 数据（不算份额与缺口，只含本人用量）。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/cycles", nil, auth, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("me/cycles failed: %d %s", rec.Code, rec.Body.String())
	}
	meRes := mustDecode[cycles.Result](t, rec)
	if len(meRes.Cycles) != 2 || meRes.Cycles[0].KStatus != cycles.KStatusUnavailable || meRes.Cycles[0].GapUSD != 0 {
		t.Fatalf("unexpected personal cycles result: %+v", meRes.Cycles)
	}
	if _, err := srv.db.Exec(`UPDATE events SET model='synthetic-missing' WHERE deleted=0`); err != nil {
		t.Fatal(err)
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/site-admin/prices", nil, nil, adminCookies)
	missing := mustDecode[struct {
		Unpriced []struct {
			Model  string
			Events int
		}
	}](t, rec).Unpriced
	if len(missing) != 1 || missing[0].Model != "synthetic-missing" || missing[0].Events < 1 {
		t.Fatalf("missing prices: %+v", missing)
	}

}

// TestRound3CycleCacheTimeExpiry 验证第三轮要求 2：
// 整个池没有任何新数据时，周期缓存按短 TTL 与最近状态跃迁时刻（周期结束、主机离线 10m）自动到期更新。
func TestRound3CycleCacheTimeExpiry(t *testing.T) {
	srv, clk := newTestServer(t, func(o *Options, _ *ServerConfig) {
		o.CycleCacheTTL = 30 * time.Second
	})
	_, aliceKey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	pid, _ := createPoolWithProviderHelper(t, srv, aliceKey, "TTLPool", "Alice", "anthropic", "", "198.51.100.2")
	auth := map[string]string{"Authorization": "Bearer " + aliceKey}
	poolCookies := loginSessionHelper(t, srv, aliceKey)

	acc := model.LoginAccount(model.ProviderAnthropic, "ttl@example.invalid", "org-ttl")
	// 建立一个 5 分钟后结束的活跃 5h 周期。
	now := clk.Now().UnixMilli()
	cEnd := now + 5*60*1000
	cStart := cEnd - 5*3600*1000

	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box1"},
		Accounts:  []model.Account{acc},
		Observations: []model.Observation{{
			AccountRef: acc.Key, QuotaPool: "five_hour", UsedFraction: 0.30,
			ResetAt: cEnd, WindowMin: 300, ObservedAt: now - 1000, Client: model.ClientClaudeCode,
		}},
		Events: []model.Event{{
			EventID: "ttl-ev1", TS: now - 1000, Client: model.ClientClaudeCode, ParserVersion: 1,
			AccountRef: acc.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: 1000, Output: 500},
		}},
	})
	// 强制将 share valid_from 设为 cStart 之前，确保初始时周期 Complete=true。
	var accID int64
	_ = srv.db.QueryRow(`SELECT id FROM accounts WHERE account_key = ?`, acc.Key).Scan(&accID)
	rec := doReq(t, srv, http.MethodPost, "/api/v1/me/shares",
		map[string]any{"pool_id": pid, "account_id": accID}, auth, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("share failed: %d", rec.Code)
	}
	_, _ = srv.db.Exec(`UPDATE pool_members SET joined_at = ? WHERE pool_id = ?`, cStart-60_000, pid)
	_, _ = srv.db.Exec(`UPDATE shares SET valid_from = ? WHERE pool_id = ?`, cStart-60_000, pid)
	srv.cycleCache.InvalidateAll()

	// T=0：首次查询 -> 周期 active，主机 online（Complete=true）。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	r0 := mustDecode[cycles.Result](t, rec)
	if len(r0.Cycles) != 1 || r0.Cycles[0].Status != cycles.StatusActive || !r0.Cycles[0].Complete {
		t.Fatalf("expected active & complete cycle at T=0, got %+v", r0.Cycles)
	}

	// T=+10s（TTL 30s 内、无状态跃迁）：命中缓存，GeneratedAt 保持不变。
	clk.Advance(10 * time.Second)
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	r10 := mustDecode[cycles.Result](t, rec)
	if r10.GeneratedAt != r0.GeneratedAt {
		t.Fatalf("expected cache hit within TTL: gen %d != %d", r10.GeneratedAt, r0.GeneratedAt)
	}

	// T=+4m55s（距离周期结束仅 5 秒）：先触发一次刷新，此时仍 active，且缓存到期时间被自动收紧到 cEnd（5 秒后）！
	clk.Advance(4*time.Minute + 45*time.Second)
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	rNearEnd := mustDecode[cycles.Result](t, rec)
	if rNearEnd.Cycles[0].Status != cycles.StatusActive {
		t.Fatalf("expected still active 5s before end, got %s", rNearEnd.Cycles[0].Status)
	}

	// 再推进 6 秒（刚好跨过 cEnd，远小于 30s TTL，且全池无新数据）：必须立即自动过期并变为 ended！
	clk.Advance(6 * time.Second)
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	rEnded := mustDecode[cycles.Result](t, rec)
	if rEnded.Cycles[0].Status != cycles.StatusEnded {
		t.Fatalf("expected cycle status transitioned to ended right after EndsAt without new data, got %s", rEnded.Cycles[0].Status)
	}

	// 再推进到 T=+10m10s（超过主机 10 分钟离线阈值，全池无新数据）：自动过期刷新，且因主机离线前 LastHeartbeat < cEnd 标为 host_offline_unbackfilled！
	clk.Advance(5*time.Minute + 9*time.Second)
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	rOffline := mustDecode[cycles.Result](t, rec)
	if rOffline.Cycles[0].Complete {
		t.Fatalf("expected host offline (>10m without heartbeat) to mark cycle incomplete without new data")
	}
	foundOffline := false
	for _, reason := range rOffline.Cycles[0].IncompleteReasons {
		if reason == cycles.IncompleteHostOffline {
			foundOffline = true
		}
	}
	if !foundOffline {
		t.Fatalf("expected host_offline_unbackfilled, got %+v", rOffline.Cycles[0].IncompleteReasons)
	}
}

// TestRound3EmptyModelAndRejectedCountSemantics 验证第三轮要求 3 & 4：
// - 被拒观测不累加 hosts.rejected_count；重复被拒的同一 event_id 不重复累加；后续被接受则清零。
// - 空模型事件（model==""）合法接收，按未定价、未匹配模型处理，总览与明细原样返回 ""。
func TestRound3EmptyModelAndRejectedCountSemantics(t *testing.T) {
	srv, clk := newTestServer(t)
	_, ukey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	pid, _ := createPoolHelper(t, srv, ukey, "NoModelPool", "Alice", "198.51.100.2")
	auth := map[string]string{"Authorization": "Bearer " + ukey}
	poolCookies := loginSessionHelper(t, srv, ukey)

	acc := model.LoginAccount(model.ProviderGoogle, "nm@example.invalid", "")
	now := clk.Now().UnixMilli()

	// 1. 发送：1 条空模型事件（应接受）、1 条非法事件（计入 rejected_count=1）、1 条非法观测（不计入 rejected_count）。
	res := ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box"},
		Accounts:  []model.Account{acc},
		Events: []model.Event{
			{
				EventID: "ev-nomodel", TS: now, Client: model.ClientAntigravityCLI, ParserVersion: 1,
				AccountRef: acc.Key, Confidence: model.ConfidenceExact, Model: "",
				Tokens: model.Tokens{Input: 800, Output: 44},
			},
			{
				EventID: "ev-bad-1", TS: now, Client: model.ClientAntigravityCLI, ParserVersion: 1,
				AccountRef: acc.Key, Confidence: model.ConfidenceExact, Model: "gemini-2.5-pro",
				Tokens: model.Tokens{Input: -1},
			},
		},
		Observations: []model.Observation{
			{
				AccountRef: acc.Key, QuotaPool: "gemini-5h", UsedFraction: 1.5, // 非法观测 > 1
				ResetAt: now + 3600*1000, ObservedAt: now, Client: model.ClientAntigravityCLI,
			},
			{
				AccountRef: acc.Key, QuotaPool: "gemini-5h", UsedFraction: 0.2,
				ResetAt: now + 4*3600*1000, WindowMin: 300, ObservedAt: now, Client: model.ClientAntigravityCLI,
			},
		},
	})
	// Accepted: ev-nomodel + valid obs = 2; Rejected: ev-bad-1 + invalid obs = 2.
	if res.Accepted != 2 || len(res.Rejected) != 2 {
		t.Fatalf("unexpected accept/reject for empty model + bad obs: %+v", res)
	}

	// 重发同一条 ev-bad-1 和另一条非法观测 -> rejected_count 必须仍为 1（不重复累加、不含观测）！
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now + 1000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box"},
		Events: []model.Event{{
			EventID: "ev-bad-1", TS: now, Client: model.ClientAntigravityCLI, ParserVersion: 1,
			AccountRef: acc.Key, Confidence: model.ConfidenceExact, Model: "gemini-2.5-pro",
			Tokens: model.Tokens{Input: -1},
		}},
		Observations: []model.Observation{{
			AccountRef: acc.Key, QuotaPool: "gemini-5h", UsedFraction: -0.5,
			ResetAt: now + 3600*1000, ObservedAt: now + 1000, Client: model.ClientAntigravityCLI,
		}},
	})
	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/hosts", nil, auth, nil)
	hosts := mustDecode[struct {
		Hosts []struct {
			RejectedCount int64 `json:"rejected_count"`
		} `json:"hosts"`
	}](t, rec).Hosts
	if len(hosts) != 1 || hosts[0].RejectedCount != 1 {
		t.Fatalf("rejected_count must equal distinct unresolved rejected events (1), got %+v", hosts)
	}

	// 修复 ev-bad-1 后接受 -> rejected_count 归零！
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now + 2000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box"},
		Events: []model.Event{{
			EventID: "ev-bad-1", TS: now, Client: model.ClientAntigravityCLI, ParserVersion: 1,
			AccountRef: acc.Key, Confidence: model.ConfidenceExact, Model: "gemini-2.5-pro",
			Tokens: model.Tokens{Input: 100, Output: 50},
		}},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/hosts", nil, auth, nil)
	hosts = mustDecode[struct {
		Hosts []struct {
			RejectedCount int64 `json:"rejected_count"`
		} `json:"hosts"`
	}](t, rec).Hosts
	if hosts[0].RejectedCount != 0 {
		t.Fatalf("expected rejected_count=0 after ev-bad-1 accepted, got %d", hosts[0].RejectedCount)
	}

	// 共享账号到池，验证空模型事件在总览为未定价（cost_usd=null/unpriced_events>=1）且在 cycles 中进入 unmatched_models！
	var accID int64
	_ = srv.db.QueryRow(`SELECT id FROM accounts WHERE account_key = ?`, acc.Key).Scan(&accID)
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares",
		map[string]any{"pool_id": pid, "account_id": accID}, auth, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("share failed: %d", rec.Code)
	}
	_, _ = srv.db.Exec(`UPDATE shares SET valid_from = ? WHERE pool_id = ?`, now-60_000, pid)
	srv.cycleCache.InvalidateAll()

	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	ov := mustDecode[poolread.PoolOverview](t, rec)
	if ov.Summary.UnpricedEvents != 1 || ov.Summary.UnpricedTokens != 844 {
		t.Fatalf("empty model event must be unpriced (1 event, 844 tokens), got %+v", ov.Summary)
	}
	foundEmptyModel := false
	for _, mb := range ov.ByModel {
		if mb.Model == "" && mb.Usage.TotalTokens == 844 && mb.Usage.CostUSD == nil {
			foundEmptyModel = true
		}
	}
	if !foundEmptyModel {
		t.Fatalf("expected empty model bucket in by_model, got %+v", ov.ByModel)
	}

	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	cycRes := mustDecode[cycles.Result](t, rec)
	if len(cycRes.UnmatchedModels) != 1 || cycRes.UnmatchedModels[0].Model != "" || cycRes.UnmatchedModels[0].Tokens.Total() != 844 {
		t.Fatalf("expected empty model in cycles.UnmatchedModels, got %+v", cycRes.UnmatchedModels)
	}
}
