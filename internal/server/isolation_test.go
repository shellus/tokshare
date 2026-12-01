package server

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
	"tokshare/internal/server/poolread"
)

// TestPoolHandlersStructuralIsolationGuard 通过静态检查确保 pool_handlers.go 绝不直接查询
// events、quota_observations 或 hosts 表，所有拼车池数据读取只能经由 poolread.Reader。
func TestPoolHandlersStructuralIsolationGuard(t *testing.T) {
	b, err := os.ReadFile("pool_handlers.go")
	if err != nil {
		t.Fatalf("read pool_handlers.go: %v", err)
	}
	src := string(b)
	forbidden := regexp.MustCompile(`(?i)\b(FROM|JOIN)\s+(events|quota_observations|hosts|rejected_events)\b`)
	if loc := forbidden.FindString(src); loc != "" {
		t.Fatalf("pool_handlers.go directly queries restricted table (%q); must use poolread.Reader", loc)
	}
}

func ingestHelper(t *testing.T, srv *Server, userKey string, req protocol.IngestRequest) protocol.IngestResponse {
	t.Helper()
	rec := doReq(t, srv, http.MethodPost, "/api/v1/ingest", req,
		map[string]string{"Authorization": "Bearer " + userKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("ingest failed: %d %s", rec.Code, rec.Body.String())
	}
	return mustDecode[protocol.IngestResponse](t, rec)
}

type ssePipeWriter struct {
	header http.Header
	code   int
	pw     *io.PipeWriter
}

func (w *ssePipeWriter) Header() http.Header         { return w.header }
func (w *ssePipeWriter) WriteHeader(statusCode int)  { w.code = statusCode }
func (w *ssePipeWriter) Write(p []byte) (int, error) { return w.pw.Write(p) }
func (w *ssePipeWriter) Flush()                      {}

func startSSEStream(t *testing.T, srv *Server, path string, cookies []*http.Cookie) (<-chan string, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://tokshare.local"+path, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	pr, pw := io.Pipe()
	w := &ssePipeWriter{header: make(http.Header), code: http.StatusOK, pw: pw}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer pw.Close()
		srv.ServeHTTP(w, req)
	}()

	ch := make(chan string, 32)
	go func() {
		defer pr.Close()
		defer close(ch)
		sc := bufio.NewScanner(pr)
		var eventName, dataLine string
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event:") {
				eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				dataLine = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			} else if line == "" && eventName != "" {
				ch <- eventName + ":" + dataLine
				eventName, dataLine = "", ""
			}
		}
	}()

	stop := func() {
		cancel()
		_ = pr.Close()
		<-done
	}

	// 等待 ready 事件确保订阅已建立。
	select {
	case msg := <-ch:
		if !strings.HasPrefix(msg, "ready:") {
			stop()
			t.Fatalf("expected ready event, got %q", msg)
		}
	case <-time.After(2 * time.Second):
		stop()
		t.Fatal("timed out waiting for SSE ready")
	}
	return ch, stop
}

func TestPoolIsolationHTTPAndSSE(t *testing.T) {
	srv, clk := newTestServer(t)

	_, aliceKey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	_, bobKey := createUserHelper(t, srv, "Bob", "198.51.100.2")
	pid, pkey, _ := createPoolHelper(t, srv, "CarPool", "198.51.100.3")

	aliceCookies := loginSessionHelper(t, srv, aliceKey)
	bobCookies := loginSessionHelper(t, srv, bobKey)
	poolCookies := loginSessionHelper(t, srv, pkey)

	// Alice 与 Bob 均加入池。
	for _, u := range []struct {
		cookies []*http.Cookie
		nick    string
	}{
		{aliceCookies, "Alice"},
		{bobCookies, "Bob"},
	} {
		rec := doReq(t, srv, http.MethodPost, "/api/v1/me/pools",
			map[string]string{"pool_key": pkey, "nickname": u.nick},
			map[string]string{"Origin": "http://tokshare.local"}, u.cookies)
		if rec.Code != http.StatusCreated {
			t.Fatalf("join failed for %s: %d %s", u.nick, rec.Code, rec.Body.String())
		}
	}

	accShared := model.LoginAccount(model.ProviderAnthropic, "shared@example.invalid", "org-1")
	accPrivate := model.LoginAccount(model.ProviderAnthropic, "private@example.invalid", "org-2")
	t0 := clk.Now().UnixMilli()

	// Alice 在两台主机上报：
	// - host-shared: 用了 accShared（含 1 条当前 7d 周期内、1 条 10 天前旧历史）和 1 条 accPrivate，以及 1 条 unknown。
	// - host-private: 只用了 accPrivate（从未贡献共享用量）。
	// 先上报 7d 观测确定当前 7d 周期 [t0 - 2d, t0 + 5d)。
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0,
		Heartbeat: protocol.Heartbeat{HostID: "host-shared", Hostname: "alice-shared-box", OS: "linux", AgentVersion: "1.0.0"},
		Accounts:  []model.Account{accShared, accPrivate},
		Observations: []model.Observation{{
			AccountRef: accShared.Key, QuotaPool: "seven_day", UsedFraction: 0.25,
			ResetAt: t0 + 5*dayMs, WindowMin: 10080, ObservedAt: t0 - 1000, Client: model.ClientClaudeCode,
		}},
		Events: []model.Event{
			{
				EventID: "ev-before-7d", TS: t0 - 10*dayMs, Client: model.ClientClaudeCode,
				ParserVersion: 1, AccountRef: accShared.Key, Confidence: model.ConfidenceExact,
				Model: "claude-sonnet-4-5", Tokens: model.Tokens{Input: 9000, Output: 1000},
			},
			{
				EventID: "ev-in-7d", TS: t0 - dayMs, Client: model.ClientClaudeCode,
				ParserVersion: 1, AccountRef: accShared.Key, Confidence: model.ConfidenceExact,
				Model: "claude-sonnet-4-5", Tokens: model.Tokens{Input: 100, Output: 50},
			},
			{
				EventID: "ev-private-on-shared-host", TS: t0, Client: model.ClientClaudeCode,
				ParserVersion: 1, AccountRef: accPrivate.Key, Confidence: model.ConfidenceExact,
				Model: "claude-opus-4", Tokens: model.Tokens{Input: 5000, Output: 5000},
			},
			{
				EventID: "ev-unknown", TS: t0 - 1000, Client: model.ClientClaudeCode,
				ParserVersion: 1, Confidence: model.ConfidenceUnknown,
				Model: "claude-sonnet-4-5", Tokens: model.Tokens{Input: 777, Output: 111},
			},
		},
	})
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0,
		Heartbeat: protocol.Heartbeat{HostID: "host-private", Hostname: "alice-secret-box", OS: "darwin", AgentVersion: "1.0.0"},
		Accounts:  []model.Account{accPrivate},
		Events: []model.Event{{
			EventID: "ev-only-private-host", TS: t0, Client: model.ClientClaudeCode,
			ParserVersion: 1, AccountRef: accPrivate.Key, Confidence: model.ConfidenceExact,
			Model: "claude-opus-4", Tokens: model.Tokens{Input: 8888, Output: 1112},
		}},
	})

	// 查 Alice 账号 ID，只共享 accShared。
	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil, nil, aliceCookies)
	accs := mustDecode[struct {
		Accounts []struct {
			ID  int64  `json:"id"`
			Key string `json:"key"`
		} `json:"accounts"`
	}](t, rec)
	var sharedAccID int64
	for _, a := range accs.Accounts {
		if a.Key == accShared.Key {
			sharedAccID = a.ID
		}
	}
	if sharedAccID == 0 {
		t.Fatal("shared account not found")
	}

	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares",
		map[string]any{"pool_id": pid, "account_id": sharedAccID},
		map[string]string{"Origin": "http://tokshare.local"}, aliceCookies)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create share failed: %d %s", rec.Code, rec.Body.String())
	}
	shareResp := mustDecode[struct {
		ID            int64 `json:"id"`
		ValidFrom     int64 `json:"valid_from"`
		StartResolved bool  `json:"start_resolved"`
	}](t, rec)
	if shareResp.ValidFrom != t0-2*dayMs || !shareResp.StartResolved {
		t.Fatalf("expected valid_from=%d resolved=true, got %d %v", t0-2*dayMs, shareResp.ValidFrom, shareResp.StartResolved)
	}

	// 同时用“拼车 KEY 会话”和“同池成员 Bob 的个人会话”验证全部池接口的严格隔离！
	for _, viewer := range []struct {
		name    string
		cookies []*http.Cookie
	}{
		{"pool_session", poolCookies},
		{"member_bob_session", bobCookies},
	} {
		t.Run(viewer.name, func(t *testing.T) {
			// 1. Overview：只应包含 ev-in-7d (150 tokens)；不含 ev-before-7d / accPrivate / unknown / host-private。
			rec := doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, viewer.cookies)
			if rec.Code != http.StatusOK {
				t.Fatalf("overview status %d: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			for _, secret := range []string{"private@example.invalid", "host-private", "alice-secret-box", "claude-opus-4"} {
				if strings.Contains(body, secret) {
					t.Fatalf("pool overview leaked unshared data %q: %s", secret, body)
				}
			}
			ov := mustDecode[poolread.PoolOverview](t, rec)
			if ov.Summary.Events != 1 || ov.Summary.TotalTokens != 150 {
				t.Fatalf("expected 1 event / 150 tokens, got %+v", ov.Summary)
			}

			// 2. Events：只返回 ev-in-7d。
			rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/events", nil, nil, viewer.cookies)
			ep := mustDecode[poolread.PoolEventsPage](t, rec)
			if ep.Total != 1 || len(ep.Events) != 1 || ep.Events[0].EventID != "ev-in-7d" {
				t.Fatalf("unexpected pool events: %+v", ep)
			}

			// 3. Hosts：只返回 host-shared，且 last_shared_event_at == t0 - dayMs（绝不能暴露 t0 的未共享事件时间！）。
			rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/hosts", nil, nil, viewer.cookies)
			hp := mustDecode[struct {
				Hosts []poolread.PoolHost `json:"hosts"`
			}](t, rec)
			if len(hp.Hosts) != 1 || hp.Hosts[0].HostID != "host-shared" {
				t.Fatalf("expected only host-shared, got %+v", hp.Hosts)
			}
			if hp.Hosts[0].LastSharedEventAt != t0-dayMs {
				t.Fatalf("host last_shared_event_at leaked unshared event ts: got %d want %d", hp.Hosts[0].LastSharedEventAt, t0-dayMs)
			}

			// 4. Accounts：只返回 accShared。
			rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/accounts", nil, nil, viewer.cookies)
			ap := mustDecode[struct {
				Accounts []poolread.PoolAccount `json:"accounts"`
			}](t, rec)
			if len(ap.Accounts) != 1 || ap.Accounts[0].AccountKey != accShared.Key {
				t.Fatalf("expected only shared account, got %+v", ap.Accounts)
			}
		})
	}

	// 5. SSE 隔离测试：同时订阅 Alice 个人流与 CarPool 池流。
	poolSSE, cancelPool := startSSEStream(t, srv, "/api/v1/stream", poolCookies)
	defer cancelPool()
	aliceSSE, cancelAlice := startSSEStream(t, srv, "/api/v1/stream", aliceCookies)
	defer cancelAlice()

	// 5a. 上报未共享账号事件 & 未贡献主机心跳 -> 个人流收到，池流绝不收到！
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0 + 5000,
		Heartbeat: protocol.Heartbeat{HostID: "host-private", Hostname: "alice-secret-box"},
		Events: []model.Event{{
			EventID: "ev-private-sse", TS: t0 + 5000, Client: model.ClientClaudeCode,
			ParserVersion: 1, AccountRef: accPrivate.Key, Confidence: model.ConfidenceExact,
			Model: "claude-opus-4", Tokens: model.Tokens{Input: 100, Output: 20},
		}},
	})
	// 5b. 上报共享账号但时间早于 valid_from（未共享时段） -> 池流绝不收到！
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0 + 6000,
		Heartbeat: protocol.Heartbeat{HostID: "host-shared", Hostname: "alice-shared-box"},
		Events: []model.Event{{
			EventID: "ev-old-unshared-window", TS: t0 - 5*dayMs, Client: model.ClientClaudeCode,
			ParserVersion: 1, AccountRef: accShared.Key, Confidence: model.ConfidenceExact,
			Model: "claude-sonnet-4-5", Tokens: model.Tokens{Input: 200, Output: 20},
		}},
	})

	// 确认 Alice 个人流收到了通知。
	select {
	case msg := <-aliceSSE:
		if !strings.HasPrefix(msg, "changed:") {
			t.Fatalf("expected alice changed event, got %q", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("alice personal SSE did not receive ingest notification")
	}
	// 确认池流在 200ms 内没有任何消息。
	select {
	case msg := <-poolSSE:
		t.Fatalf("pool SSE leaked unshared activity: %q", msg)
	case <-time.After(200 * time.Millisecond):
	}

	// 5c. 上报命中共享段的事件 -> 池流立即收到通知！
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0 + 7000,
		Heartbeat: protocol.Heartbeat{HostID: "host-shared", Hostname: "alice-shared-box"},
		Events: []model.Event{{
			EventID: "ev-shared-live", TS: t0 + 7000, Client: model.ClientClaudeCode,
			ParserVersion: 1, AccountRef: accShared.Key, Confidence: model.ConfidenceExact,
			Model: "claude-sonnet-4-5", Tokens: model.Tokens{Input: 300, Output: 50},
		}},
	})
	select {
	case msg := <-poolSSE:
		if !strings.HasPrefix(msg, "changed:") {
			t.Fatalf("expected pool changed event, got %q", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("pool SSE did not receive notification for shared event")
	}
}

func TestShareLifecycleOverlapDedupAndStartAdvance(t *testing.T) {
	srv, clk := newTestServer(t)
	_, aliceKey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	pid, pkey, _ := createPoolHelper(t, srv, "PoolLife", "198.51.100.2")
	aliceCookies := loginSessionHelper(t, srv, aliceKey)
	poolCookies := loginSessionHelper(t, srv, pkey)

	doReq(t, srv, http.MethodPost, "/api/v1/me/pools",
		map[string]string{"pool_key": pkey, "nickname": "Alice"},
		map[string]string{"Origin": "http://tokshare.local"}, aliceCookies)

	acc := model.LoginAccount(model.ProviderOpenAI, "alice@example.invalid", "ws-1")
	t0 := clk.Now().UnixMilli()

	// 1. 尚无 7d 观测：先上报一条 1 天前的事件，再开始共享。
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box1"},
		Accounts:  []model.Account{acc},
		Events: []model.Event{{
			EventID: "ev-day-before", TS: t0 - dayMs, Client: model.ClientCodex,
			ParserVersion: 1, AccountRef: acc.Key, Confidence: model.ConfidenceExact,
			Model: "gpt-5", Tokens: model.Tokens{Input: 100, Output: 0},
		}},
	})

	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil, nil, aliceCookies)
	accID := mustDecode[struct {
		Accounts []struct {
			ID int64 `json:"id"`
		} `json:"accounts"`
	}](t, rec).Accounts[0].ID

	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares",
		map[string]any{"pool_id": pid, "account_id": accID},
		map[string]string{"Origin": "http://tokshare.local"}, aliceCookies)
	sh1 := mustDecode[struct {
		ID            int64 `json:"id"`
		ValidFrom     int64 `json:"valid_from"`
		StartResolved bool  `json:"start_resolved"`
	}](t, rec)
	if sh1.ValidFrom != t0 || sh1.StartResolved {
		t.Fatalf("expected unresolved valid_from=%d, got %+v", t0, sh1)
	}

	// 此时池里应看不到 ev-day-before。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	if ov := mustDecode[poolread.PoolOverview](t, rec); ov.Summary.Events != 0 {
		t.Fatalf("expected 0 events before 7d advance, got %+v", ov.Summary)
	}

	// 2. 6 小时后（24h 内）收到包含 t0 的 7d 观测 [t0 - 3d, t0 + 4d) -> 起点前移到 t0 - 3d！
	clk.Advance(6 * time.Hour)
	t1 := clk.Now().UnixMilli()
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t1,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box1"},
		Observations: []model.Observation{{
			AccountRef: acc.Key, QuotaPool: "codex:secondary", UsedFraction: 0.3,
			ResetAt: t0 + 4*dayMs, WindowMin: 10080, ObservedAt: t1, Client: model.ClientCodex,
		}},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	if ov := mustDecode[poolread.PoolOverview](t, rec); ov.Summary.Events != 1 || ov.Summary.TotalTokens != 100 {
		t.Fatalf("expected ev-day-before visible after 7d start advance, got %+v", ov.Summary)
	}

	// 3. 停止共享 -> 新事件不进池，历史保留。
	clk.Advance(time.Hour)
	tStop := clk.Now().UnixMilli()
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares/"+strconv.FormatInt(sh1.ID, 10)+"/stop", nil,
		map[string]string{"Origin": "http://tokshare.local"}, aliceCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop share failed: %d %s", rec.Code, rec.Body.String())
	}
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    tStop + 1000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box1"},
		Events: []model.Event{{
			EventID: "ev-during-gap", TS: tStop + 1000, Client: model.ClientCodex,
			ParserVersion: 1, AccountRef: acc.Key, Confidence: model.ConfidenceExact,
			Model: "gpt-5", Tokens: model.Tokens{Input: 200, Output: 0},
		}},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	if ov := mustDecode[poolread.PoolOverview](t, rec); ov.Summary.Events != 1 || ov.Summary.TotalTokens != 100 {
		t.Fatalf("after stop share, gap event must be invisible and history preserved; got %+v", ov.Summary)
	}

	// 4. 在同一 7d 周期内重新共享 -> 形成第二段重叠共享 [t0-3d, NULL)；ev-day-before 命中两段但只计一次！
	clk.Advance(time.Hour)
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares",
		map[string]any{"pool_id": pid, "account_id": accID},
		map[string]string{"Origin": "http://tokshare.local"}, aliceCookies)
	if rec.Code != http.StatusCreated {
		t.Fatalf("reshare failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	ov := mustDecode[poolread.PoolOverview](t, rec)
	// ev-day-before (100) + ev-during-gap (200) = 300，绝不能因为两段共享重叠变成 400！
	if ov.Summary.Events != 2 || ov.Summary.TotalTokens != 300 {
		t.Fatalf("overlap dedup failed: expected 2 events / 300 tokens, got %+v", ov.Summary)
	}

	// 5. 退出池 -> 结束全部活跃共享，历史保留；新事件不进池；不能再用个人会话读池。
	clk.Advance(time.Hour)
	tLeave := clk.Now().UnixMilli()
	rec = doReq(t, srv, http.MethodDelete, "/api/v1/me/pools/"+pid, nil,
		map[string]string{"Origin": "http://tokshare.local"}, aliceCookies)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("leave pool failed: %d %s", rec.Code, rec.Body.String())
	}
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    tLeave + 1000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box1"},
		Events: []model.Event{{
			EventID: "ev-after-leave", TS: tLeave + 1000, Client: model.ClientCodex,
			ParserVersion: 1, AccountRef: acc.Key, Confidence: model.ConfidenceExact,
			Model: "gpt-5", Tokens: model.Tokens{Input: 500, Output: 0},
		}},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, aliceCookies)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("ex-member should be forbidden from pool read, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	ov = mustDecode[poolread.PoolOverview](t, rec)
	if ov.Summary.Events != 2 || ov.Summary.TotalTokens != 300 {
		t.Fatalf("history must be preserved after leave and post-leave event excluded: %+v", ov.Summary)
	}

	// 6. 销毁个人空间 -> 从池中移除其数据，并在池信息中标记周期不完整！
	rec = doReq(t, srv, http.MethodDelete, "/api/v1/me", map[string]bool{"confirm": true},
		map[string]string{"Origin": "http://tokshare.local"}, aliceCookies)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("destroy user failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	ov = mustDecode[poolread.PoolOverview](t, rec)
	if ov.Summary.Events != 0 || ov.Summary.TotalTokens != 0 {
		t.Fatalf("destroyed user's data must be removed from pool, got %+v", ov.Summary)
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid, nil, nil, poolCookies)
	info := mustDecode[poolread.PoolInfo](t, rec)
	if !info.HasIncompleteMarkers || len(info.IncompleteMarkers) == 0 || info.IncompleteMarkers[0].Reason != "member_destroyed" {
		t.Fatalf("expected pool incomplete marker after member destroyed, got %+v", info)
	}
}

func TestShareStartNotAdvancedAfter24HoursAndDuplicateHostFlag(t *testing.T) {
	srv, clk := newTestServer(t)
	_, u1Key := createUserHelper(t, srv, "U1", "198.51.100.1")
	_, u2Key := createUserHelper(t, srv, "U2", "198.51.100.2")
	pid, pkey, _ := createPoolHelper(t, srv, "PoolDup", "198.51.100.3")
	poolCookies := loginSessionHelper(t, srv, pkey)

	for _, u := range []struct{ key, nick string }{{u1Key, "U1"}, {u2Key, "U2"}} {
		rec := doReq(t, srv, http.MethodPost, "/api/v1/me/pools",
			map[string]string{"pool_key": pkey, "nickname": u.nick},
			map[string]string{"Authorization": "Bearer " + u.key}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("join failed: %d", rec.Code)
		}
	}

	acc := model.LoginAccount(model.ProviderGoogle, "g@example.invalid", "")
	t0 := clk.Now().UnixMilli()
	// 两人都用相同 host_id 上报同一账号。
	for _, k := range []string{u1Key, u2Key} {
		ingestHelper(t, srv, k, protocol.IngestRequest{
			Protocol:  protocol.Version,
			SentAt:    t0,
			Heartbeat: protocol.Heartbeat{HostID: "same-host-id", Hostname: "shared-pc"},
			Accounts:  []model.Account{acc},
			Events: []model.Event{{
				EventID: "ev-before", TS: t0 - dayMs, Client: model.ClientAntigravityCLI,
				ParserVersion: 1, AccountRef: acc.Key, Confidence: model.ConfidenceExact,
				Model: "gemini-2.5-pro", Tokens: model.Tokens{Input: 50, Output: 50},
			}},
		})
		rec := doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil, map[string]string{"Authorization": "Bearer " + k}, nil)
		aid := mustDecode[struct {
			Accounts []struct {
				ID int64 `json:"id"`
			} `json:"accounts"`
		}](t, rec).Accounts[0].ID
		rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares",
			map[string]any{"pool_id": pid, "account_id": aid},
			map[string]string{"Authorization": "Bearer " + k}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("share failed: %d", rec.Code)
		}
	}

	// 推进 25 小时（超过 24 小时前移窗口）后再收到 7d 观测 -> valid_from 不得前移！
	clk.Advance(25 * time.Hour)
	tLate := clk.Now().UnixMilli()
	ingestHelper(t, srv, u1Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    tLate,
		Heartbeat: protocol.Heartbeat{HostID: "same-host-id", Hostname: "shared-pc"},
		Observations: []model.Observation{{
			AccountRef: acc.Key, QuotaPool: "gemini_weekly", UsedFraction: 0.4,
			ResetAt: t0 + 4*dayMs, ObservedAt: tLate, Client: model.ClientAntigravityCLI,
		}},
		Events: []model.Event{{
			EventID: "ev-now", TS: tLate, Client: model.ClientAntigravityCLI,
			ParserVersion: 1, AccountRef: acc.Key, Confidence: model.ConfidenceExact,
			Model: "gemini-2.5-pro", Tokens: model.Tokens{Input: 10, Output: 10},
		}},
	})
	ingestHelper(t, srv, u2Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    tLate,
		Heartbeat: protocol.Heartbeat{HostID: "same-host-id", Hostname: "shared-pc"},
		Events: []model.Event{{
			EventID: "ev-now-2", TS: tLate, Client: model.ClientAntigravityCLI,
			ParserVersion: 1, AccountRef: acc.Key, Confidence: model.ConfidenceExact,
			Model: "gemini-2.5-pro", Tokens: model.Tokens{Input: 10, Output: 10},
		}},
	})

	rec := doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	ov := mustDecode[poolread.PoolOverview](t, rec)
	// ev-before 不得进入池，只有两条 ev-now (各 20 tokens)。
	if ov.Summary.Events != 2 || ov.Summary.TotalTokens != 40 {
		t.Fatalf("expected 7d advance NOT triggered after 24h; got %+v", ov.Summary)
	}

	// 相同 host_id 经两个个人空间进池，应标记 duplicate_host: true。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/hosts", nil, nil, poolCookies)
	hp := mustDecode[struct {
		Hosts []poolread.PoolHost `json:"hosts"`
	}](t, rec)
	if len(hp.Hosts) != 2 || !hp.Hosts[0].DuplicateHost || !hp.Hosts[1].DuplicateHost {
		t.Fatalf("expected duplicate_host=true on both entries, got %+v", hp.Hosts)
	}
}
