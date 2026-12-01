package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
	"tokshare/internal/server/poolread"
)

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestIngestSemanticsMergeCorrectionPromotionAndReconcile(t *testing.T) {
	srv, clk := newTestServer(t)
	_, ukey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	auth := map[string]string{"Authorization": "Bearer " + ukey}
	t0 := clk.Now().UnixMilli()

	accA := model.LoginAccount(model.ProviderAnthropic, "a@example.invalid", "org-a")
	accB := model.LoginAccount(model.ProviderAnthropic, "b@example.invalid", "org-b")

	// 1. 协议版本过旧 -> 426。
	rec := doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol: 0, Heartbeat: protocol.Heartbeat{HostID: "h1"},
	}, auth, nil)
	if rec.Code != http.StatusUpgradeRequired {
		t.Fatalf("expected 426 for old protocol, got %d", rec.Code)
	}

	// 2. gzip 上报 + 逐条接受与拒绝。
	req1 := protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "laptop", OS: "windows", AgentVersion: "0.1.0"},
		Accounts:  []model.Account{accA, accB},
		Events: []model.Event{
			{
				EventID: "e1", TS: t0, Client: model.ClientClaudeCode, ParserVersion: 1,
				Confidence: model.ConfidenceUnknown, Model: "claude-sonnet-4-5",
				Tokens: model.Tokens{Input: 100, CacheRead: 50, Output: 20},
			},
			{
				// 非法事件：负 token，应被拒绝而不阻塞同批其余事件。
				EventID: "e-bad", TS: t0, Client: model.ClientClaudeCode, ParserVersion: 1,
				Confidence: model.ConfidenceUnknown, Model: "claude-sonnet-4-5",
				Tokens: model.Tokens{Input: -1},
			},
		},
	}
	raw, _ := json.Marshal(req1)
	rec = doReq(t, srv, http.MethodPost, "/api/v1/ingest", gzipBytes(t, raw),
		map[string]string{"Authorization": "Bearer " + ukey, "Content-Encoding": "gzip"}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("gzip ingest failed: %d %s", rec.Code, rec.Body.String())
	}
	res1 := mustDecode[protocol.IngestResponse](t, rec)
	if res1.Accepted != 1 || len(res1.Rejected) != 1 || res1.Rejected[0].Index != 1 {
		t.Fatalf("unexpected accept/reject: %+v", res1)
	}

	// 3. 幂等重发 + 同 parser_version 整条取舍（Total 较大者胜，不逐分量拼接）+ 归属提升 (unknown -> inferred -> exact, 不降级)。
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0 + 1000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "laptop"},
		Events: []model.Event{{
			EventID: "e1", TS: t0, Client: model.ClientClaudeCode, ParserVersion: 1,
			AccountRef: accA.Key, Confidence: model.ConfidenceInferred, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: 80, CacheRead: 200, Output: 30}, // Total=310 > 原 170，整条取新值（Input 为 80 而非 100）
		}},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/events", nil, auth, nil)
	evCheck := mustDecode[struct {
		Total  int64           `json:"total"`
		Events []PersonalEvent `json:"events"`
	}](t, rec)
	if evCheck.Total != 1 || evCheck.Events[0].Input != 80 || evCheck.Events[0].CacheRead != 200 || evCheck.Events[0].Output != 30 {
		t.Fatalf("whole-record merge should keep Input=80 (not 100): %+v", evCheck.Events)
	}
	// 再提升至 exact (accB)，并随后尝试降级回 inferred (accA) 与更小 Total 应被忽略！
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0 + 2000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "laptop"},
		Events: []model.Event{{
			EventID: "e1", TS: t0, Client: model.ClientClaudeCode, ParserVersion: 1,
			AccountRef: accB.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: 100, CacheRead: 200, Output: 30},
		}},
	})
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0 + 3000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "laptop"},
		Events: []model.Event{{
			EventID: "e1", TS: t0, Client: model.ClientClaudeCode, ParserVersion: 1,
			AccountRef: accA.Key, Confidence: model.ConfidenceInferred, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: 10, CacheRead: 10, Output: 10},
		}},
	})

	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/events", nil, auth, nil)
	evPage := mustDecode[struct {
		Total  int64           `json:"total"`
		Events []PersonalEvent `json:"events"`
	}](t, rec)
	if evPage.Total != 1 || evPage.Events[0].Input != 100 || evPage.Events[0].CacheRead != 200 || evPage.Events[0].Output != 30 {
		t.Fatalf("unexpected merged tokens: %+v", evPage.Events)
	}
	if evPage.Events[0].Confidence != "exact" || evPage.Events[0].AccountKey != accB.Key {
		t.Fatalf("attribution promotion/no-downgrade failed: %+v", evPage.Events[0])
	}

	// 4. 更高 parser_version 整条覆盖（允许调小 token），旧版本忽略！
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0 + 4000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "laptop"},
		Events: []model.Event{{
			EventID: "e1", TS: t0, Client: model.ClientClaudeCode, ParserVersion: 2,
			AccountRef: accB.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: 50, CacheRead: 50, Output: 10},
		}},
	})
	// 旧 parser_version=1 必须被忽略。
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0 + 5000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "laptop"},
		Events: []model.Event{{
			EventID: "e1", TS: t0, Client: model.ClientClaudeCode, ParserVersion: 1,
			AccountRef: accA.Key, Confidence: model.ConfidenceExact, Model: "claude-sonnet-4-5",
			Tokens: model.Tokens{Input: 9999, CacheRead: 9999, Output: 9999},
		}},
	})

	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/events", nil, auth, nil)
	evPage = mustDecode[struct {
		Total  int64           `json:"total"`
		Events []PersonalEvent `json:"events"`
	}](t, rec)
	if evPage.Events[0].ParserVersion != 2 || evPage.Events[0].TotalTokens != 110 {
		t.Fatalf("parser_version overwrite / ignore old failed: %+v", evPage.Events[0])
	}

	// 5. deleted 标记生效，并检查对账（reconcile 按原始 TS、不含 deleted）。
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0 + 6000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "laptop"},
		Events: []model.Event{
			{
				EventID: "e-del", TS: t0, Client: model.ClientClaudeCode, ParserVersion: 1,
				Confidence: model.ConfidenceUnknown, Model: "claude-sonnet-4-5",
				Tokens: model.Tokens{Input: 400, Output: 100},
			},
			{
				// 带 5 分钟时钟偏差：原始 TS 与校正 effective_ts 不同。
				EventID: "e-skew", TS: t0 + 300_000, ClockOffset: 300_000, Client: model.ClientCodex, ParserVersion: 1,
				Confidence: model.ConfidenceUnknown, Model: "gpt-5",
				Tokens: model.Tokens{Input: 60, Output: 40},
			},
		},
	})
	// 标记 e-del 为 deleted。
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0 + 7000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "laptop"},
		Events: []model.Event{{
			EventID: "e-del", TS: t0, Client: model.ClientClaudeCode, ParserVersion: 1,
			Deleted: true, Confidence: model.ConfidenceUnknown,
		}},
	})

	utcDay := time.UnixMilli(t0).UTC().Format("2006-01-02")
	// 对账：claude-code 匹配 (1 条, 110 tokens)，codex 不匹配（客户端报 999），外加一个服务端缺失的日期。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/reconcile", protocol.ReconcileRequest{
		Protocol: protocol.Version,
		HostID:   "h1",
		Days: []protocol.DayTotal{
			{Day: utcDay, Client: model.ClientClaudeCode, Count: 1, Tokens: 110},
			{Day: utcDay, Client: model.ClientCodex, Count: 1, Tokens: 999},
			{Day: "2026-11-30", Client: model.ClientClaudeCode, Count: 2, Tokens: 500},
		},
	}, auth, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reconcile failed: %d %s", rec.Code, rec.Body.String())
	}
	recResp := mustDecode[protocol.ReconcileResponse](t, rec)
	if len(recResp.Mismatched) != 2 {
		t.Fatalf("expected 2 mismatched day-clients, got %+v", recResp.Mismatched)
	}

	// 检查 hosts 统计：rejected_count=1, corrected_count>=2。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/hosts", nil, auth, nil)
	hosts := mustDecode[struct {
		Hosts []struct {
			RejectedCount  int64 `json:"rejected_count"`
			CorrectedCount int64 `json:"corrected_count"`
		} `json:"hosts"`
	}](t, rec).Hosts
	if len(hosts) != 1 || hosts[0].RejectedCount != 1 || hosts[0].CorrectedCount < 2 {
		t.Fatalf("unexpected host stats: %+v", hosts)
	}
}

func TestManualAssignmentQuotaGroupsAndAssemblyPoints(t *testing.T) {
	// 注入自定义 Pricer 与 CycleCalculator 验证装配点清晰可用。
	pricer := testPricer{}
	var capturedCycleInput *CycleInput
	calc := testCycleCalc{onPool: func(in CycleInput) {
		cp := in
		capturedCycleInput = &cp
	}}
	srv, clk := newTestServer(t, func(o *Options, _ *ServerConfig) {
		o.Pricer = pricer
		o.Cycles = calc
		o.WebFS = fstest.MapFS{
			"index.html":    &fstest.MapFile{Data: []byte("<html>SPA-INDEX</html>")},
			"assets/app.js": &fstest.MapFile{Data: []byte("console.log('ok')")},
		}
	})

	_, ukey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	pid, pkey, adminCode := createPoolHelper(t, srv, "FamilyPool", "198.51.100.2")
	auth := map[string]string{"Authorization": "Bearer " + ukey}
	poolCookies := loginSessionHelper(t, srv, pkey)

	doReq(t, srv, http.MethodPost, "/api/v1/me/pools",
		map[string]string{"pool_key": pkey, "nickname": "Alice"}, auth, nil)

	acc1 := model.LoginAccount(model.ProviderGoogle, "g1@example.invalid", "")
	acc2 := model.LoginAccount(model.ProviderGoogle, "g2@example.invalid", "")
	accAPI := model.APIAccount(model.ProviderGoogle, "https://api.example.invalid", "sk-synthetic-12345678")
	t0 := clk.Now().UnixMilli()

	// 上报账号、1 条 unknown 事件（将被 manual 指定）、1 条 acc2 事件。
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box"},
		Accounts:  []model.Account{acc1, acc2, accAPI},
		Events: []model.Event{
			{
				EventID: "ev-unk", TS: t0 + 1000, Client: model.ClientAntigravityApp, ParserVersion: 1,
				Confidence: model.ConfidenceUnknown, Model: "gemini-2.5-pro",
				Tokens: model.Tokens{Input: 1_000_000, Output: 0},
			},
			{
				EventID: "ev-acc2", TS: t0 + 2000, Client: model.ClientAntigravityCLI, ParserVersion: 1,
				AccountRef: acc2.Key, Confidence: model.ConfidenceExact, Model: "gemini-2.5-pro",
				Tokens: model.Tokens{Input: 1_000_000, Output: 0},
			},
		},
	})

	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil, auth, nil)
	accs := mustDecode[struct {
		Accounts []struct {
			ID  int64  `json:"id"`
			Key string `json:"key"`
		} `json:"accounts"`
	}](t, rec).Accounts
	idByKey := map[string]int64{}
	for _, a := range accs {
		idByKey[a.Key] = a.ID
		// 全部共享到池。
		r := doReq(t, srv, http.MethodPost, "/api/v1/me/shares",
			map[string]any{"pool_id": pid, "account_id": a.ID}, auth, nil)
		if r.Code != http.StatusCreated {
			t.Fatalf("share failed for %s: %d %s", a.Key, r.Code, r.Body.String())
		}
	}

	// 手动把 ev-unk 指定给 acc1（标记 manual），使其进入池。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/assignments", map[string]any{
		"host_id":    "h1",
		"client":     model.ClientAntigravityApp,
		"valid_from": t0,
		"valid_to":   t0 + 10_000,
		"account_id": idByKey[acc1.Key],
	}, auth, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create assignment failed: %d %s", rec.Code, rec.Body.String())
	}
	assignRes := mustDecode[struct {
		Assignment    struct{ ID int64 } `json:"assignment"`
		UpdatedEvents int64              `json:"updated_events"`
	}](t, rec)
	if assignRes.UpdatedEvents != 1 {
		t.Fatalf("expected 1 updated event, got %d", assignRes.UpdatedEvents)
	}

	// 后续补报的 unknown 事件命中规则也自动标为 manual；inferred/exact 会覆盖 manual。
	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    t0 + 3000,
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "box"},
		Events: []model.Event{{
			EventID: "ev-unk-late", TS: t0 + 3000, Client: model.ClientAntigravityApp, ParserVersion: 1,
			Confidence: model.ConfidenceUnknown, Model: "gemini-2.5-pro",
			Tokens: model.Tokens{Input: 1_000_000, Output: 0},
		}},
	})
	// 验证 Pricer 注入后动态计价：3 条事件每条 1M input -> 每条 $2.0 -> 合计 $6.0。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	ov := mustDecode[poolread.PoolOverview](t, rec)
	if ov.Summary.Events != 3 || ov.Summary.CostUSD == nil || *ov.Summary.CostUSD != 6.0 {
		t.Fatalf("expected 3 events and dynamic cost $6.0, got %+v", ov.Summary)
	}

	// 删除手动归属规则 -> manual 事件还原为 unknown，从池中消失。
	rec = doReq(t, srv, http.MethodDelete, "/api/v1/me/assignments/"+strconv.FormatInt(assignRes.Assignment.ID, 10), nil, auth, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete assignment failed: %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview", nil, nil, poolCookies)
	ov = mustDecode[poolread.PoolOverview](t, rec)
	if ov.Summary.Events != 1 {
		t.Fatalf("expected only ev-acc2 after deleting assignment, got %+v", ov.Summary)
	}

	// 额度组合并：拒绝 API 账号，允许同提供方登录账号合并并拆分。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools/"+pid+"/admin/quota-groups/merge", map[string]any{
		"name":         "BadGroup",
		"account_keys": []string{acc1.Key, accAPI.Key},
	}, map[string]string{"X-Pool-Admin-Code": adminCode}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 merging API account, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools/"+pid+"/admin/quota-groups/merge", map[string]any{
		"name":         "GoogleFamily",
		"account_keys": []string{acc1.Key, acc2.Key},
	}, map[string]string{"X-Pool-Admin-Code": adminCode}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("merge login accounts failed: %d %s", rec.Code, rec.Body.String())
	}
	qg := mustDecode[poolread.QuotaGroup](t, rec)

	// 按额度组筛选总览。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/overview?quota_group_id="+qg.ID, nil, nil, poolCookies)
	ov = mustDecode[poolread.PoolOverview](t, rec)
	if ov.Summary.Events != 1 {
		t.Fatalf("expected 1 event in merged quota group, got %+v", ov.Summary)
	}

	// 拆分 acc2。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools/"+pid+"/admin/quota-groups/"+qg.ID+"/split",
		map[string]any{"account_key": acc2.Key}, map[string]string{"X-Pool-Admin-Code": adminCode}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("split quota group failed: %d %s", rec.Code, rec.Body.String())
	}

	// 周期装配点：调用 /api/v1/pools/{id}/cycles 应把经 PoolReader 过滤的数据交给 CycleCalculator。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, poolCookies)
	if rec.Code != http.StatusOK || capturedCycleInput == nil || len(capturedCycleInput.Events) != 1 {
		t.Fatalf("cycles assembly hook failed: code=%d input=%+v", rec.Code, capturedCycleInput)
	}

	// /download 内嵌脚本 + 拒绝未验签文件 + 防止路径穿越。
	dlDir := srv.cfgMgr.Current().DownloadDir
	if err := os.WriteFile(filepath.Join(dlDir, "manifest-stable.json"), []byte(`{"version":"1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = doReq(t, srv, http.MethodGet, "/download/manifest-stable.json", nil, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unsigned manifest must return 404, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/download/install.sh", nil, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "tokshare") {
		t.Fatalf("embedded /download/install.sh failed: %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodGet, "/download/%2e%2e/tokshare.db", nil, nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("encoded path traversal must return 404, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodGet, "/download/../tokshare.db", nil, nil, nil)
	if rec.Code == http.StatusOK {
		t.Fatalf("raw path traversal must not return 200, got %d", rec.Code)
	}

	// 验证超过 1 MiB 与超过 2000 条限制。
	bigBody := bytes.Repeat([]byte("a"), protocol.MaxBodyBytes+10)
	rec = doReq(t, srv, http.MethodPost, "/api/v1/ingest", bigBody, auth, nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for >1 MiB body, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/ingest", gzipBytes(t, bigBody),
		map[string]string{"Authorization": "Bearer " + ukey, "Content-Encoding": "gzip"}, nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for >1 MiB gunzipped body, got %d", rec.Code)
	}
	tooMany := make([]model.Event, protocol.MaxItems+1)
	rec = doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
		Protocol:  protocol.Version,
		Heartbeat: protocol.Heartbeat{HostID: "h1"},
		Events:    tooMany,
	}, auth, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >2000 items, got %d", rec.Code)
	}

	// 池管理 Cookie、移出成员与销毁池（不删除个人数据）。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools/"+pid+"/admin/session",
		map[string]string{"admin_code": adminCode}, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pool admin login failed: %d", rec.Code)
	}
	poolAdminCookies := rec.Result().Cookies()
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/pools/"+pid+"/admin",
		map[string]string{"name": "RenamedPool"},
		map[string]string{"Origin": "http://tokshare.local"}, poolAdminCookies)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "RenamedPool") {
		t.Fatalf("rename pool failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodDelete, "/api/v1/pools/"+pid+"/admin",
		map[string]bool{"confirm": true},
		map[string]string{"Origin": "http://tokshare.local"}, poolAdminCookies)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("destroy pool failed: %d %s", rec.Code, rec.Body.String())
	}
	// 销毁池后，个人空间数据不受影响！
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/overview", nil, auth, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"events":3`) {
		t.Fatalf("destroying pool must not delete personal events: %d %s", rec.Code, rec.Body.String())
	}

	// SPA 静态文件与回退到 index.html。
	rec = doReq(t, srv, http.MethodGet, "/assets/app.js", nil, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "console.log") {
		t.Fatalf("SPA asset failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/pools/some-route", nil, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SPA-INDEX") {
		t.Fatalf("SPA fallback failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCyclesDefaultWiredAndSPAPlaceholder(t *testing.T) {
	srv, _ := newTestServer(t)
	_, ukey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	pid, pkey, _ := createPoolHelper(t, srv, "PoolWired", "198.51.100.2")
	pCookies := loginSessionHelper(t, srv, pkey)

	rec := doReq(t, srv, http.MethodGet, "/api/v1/pools/"+pid+"/cycles", nil, nil, pCookies)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 when cycles wired by default, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/cycles", nil, map[string]string{"Authorization": "Bearer " + ukey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/v1/me/cycles when wired, got %d %s", rec.Code, rec.Body.String())
	}
	// 默认嵌入只有 .gitkeep 占位时返回占位 HTML。
	rec = doReq(t, srv, http.MethodGet, "/any/spa/path", nil, nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "tokshare") {
		t.Fatalf("expected placeholder SPA html, got %d %s", rec.Code, rec.Body.String())
	}
}

type testPricer struct{}

func (testPricer) PriceEvent(modelName string, ts int64, tok model.Tokens, _ []PriceRule) PriceResult {
	if modelName == "gemini-2.5-pro" {
		return PriceResult{Priced: true, CostUSD: float64(tok.Input) / 1_000_000 * 2.0}
	}
	return PriceResult{Priced: false}
}

type testCycleCalc struct {
	onPool func(CycleInput)
}

func (c testCycleCalc) ComputePoolCycles(_ context.Context, in CycleInput) (any, error) {
	if c.onPool != nil {
		c.onPool(in)
	}
	return map[string]any{"pool_id": in.PoolID, "events": len(in.Events)}, nil
}

func (c testCycleCalc) ComputePersonalCycles(_ context.Context, in PersonalCycleInput) (any, error) {
	return map[string]any{"user_id": in.UserID}, nil
}
