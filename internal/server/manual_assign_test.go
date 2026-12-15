package server

import (
	"net/http"
	"reflect"
	"strconv"
	"testing"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
	"tokshare/internal/server/poolread"
)

func TestManualAssignmentValidation(t *testing.T) {
	srv, clk := newTestServer(t)
	now := clk.Now().UnixMilli()
	_, ukey := createUserHelper(t, srv, "Alice", "198.51.100.31")
	auth := map[string]string{"Authorization": "Bearer " + ukey}

	accGoogleLogin := model.LoginAccount(model.ProviderGoogle, "g@example.invalid", "")
	accGoogleAPI := model.APIAccount(model.ProviderGoogle, "https://google-api.example.invalid/v1", "sk-google-1234567890")
	accOpenAILogin := model.LoginAccount(model.ProviderOpenAI, "o@example.invalid", "ws-1")
	accOpenAIAPI := model.APIAccount(model.ProviderOpenAI, "https://router.example.invalid/v1", "sk-openai-1234567890")
	accAnthropicLogin := model.LoginAccount(model.ProviderAnthropic, "a@example.invalid", "org-1")
	accAnthropicAPI := model.APIAccount(model.ProviderAnthropic, "https://anthropic-api.example.invalid/v1", "sk-anth-1234567890")

	ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now,
		Heartbeat: protocol.Heartbeat{HostID: "host-1", Hostname: "box-1"},
		Accounts: []model.Account{
			accGoogleLogin, accGoogleAPI,
			accOpenAILogin, accOpenAIAPI,
			accAnthropicLogin, accAnthropicAPI,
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
	}

	// 1. 拒绝所有厂商不匹配或不支持 API 模式的手动指定，返回 400 provider_mismatch。
	rejectCases := []struct {
		name   string
		client model.Client
		accKey string
	}{
		{"antigravity-app to openai api", model.ClientAntigravityApp, accOpenAIAPI.Key},
		{"antigravity-app to openai login", model.ClientAntigravityApp, accOpenAILogin.Key},
		{"antigravity-app to anthropic login", model.ClientAntigravityApp, accAnthropicLogin.Key},
		{"antigravity-app to google api", model.ClientAntigravityApp, accGoogleAPI.Key},
		{"antigravity-cli to openai login", model.ClientAntigravityCLI, accOpenAILogin.Key},
		{"antigravity-cli to google api", model.ClientAntigravityCLI, accGoogleAPI.Key},
		{"codex to google login", model.ClientCodex, accGoogleLogin.Key},
		{"codex to anthropic api", model.ClientCodex, accAnthropicAPI.Key},
		{"claude-code to google login", model.ClientClaudeCode, accGoogleLogin.Key},
		{"claude-code to openai api", model.ClientClaudeCode, accOpenAIAPI.Key},
	}
	for _, tc := range rejectCases {
		r := doReq(t, srv, http.MethodPost, "/api/v1/me/assignments", map[string]any{
			"host_id":    "host-1",
			"client":     tc.client,
			"valid_from": now - 10_000,
			"valid_to":   now,
			"account_id": idByKey[tc.accKey],
		}, auth, nil)
		if r.Code != http.StatusBadRequest {
			t.Fatalf("[%s] expected 400, got %d: %s", tc.name, r.Code, r.Body.String())
		}
		errBody := mustDecode[protocol.Error](t, r)
		if errBody.Code != "provider_mismatch" || errBody.Message == "" {
			t.Fatalf("[%s] expected provider_mismatch with clear message, got %+v", tc.name, errBody)
		}
	}

	// 2. 允许所有厂商与类型匹配的手动指定（含 codex / claude-code 的 API 类账号）。
	acceptCases := []struct {
		name   string
		client model.Client
		accKey string
	}{
		{"antigravity-app to google login", model.ClientAntigravityApp, accGoogleLogin.Key},
		{"antigravity-cli to google login", model.ClientAntigravityCLI, accGoogleLogin.Key},
		{"codex to openai login", model.ClientCodex, accOpenAILogin.Key},
		{"codex to openai api", model.ClientCodex, accOpenAIAPI.Key},
		{"claude-code to anthropic login", model.ClientClaudeCode, accAnthropicLogin.Key},
		{"claude-code to anthropic api", model.ClientClaudeCode, accAnthropicAPI.Key},
	}
	for i, tc := range acceptCases {
		r := doReq(t, srv, http.MethodPost, "/api/v1/me/assignments", map[string]any{
			"host_id":    "host-1",
			"client":     tc.client,
			"valid_from": now - int64((i+2)*10_000),
			"valid_to":   now - int64((i+1)*10_000),
			"account_id": idByKey[tc.accKey],
		}, auth, nil)
		if r.Code != http.StatusCreated {
			t.Fatalf("[%s] expected 201, got %d: %s", tc.name, r.Code, r.Body.String())
		}
		body := mustDecode[struct {
			Assignment struct {
				Valid bool `json:"valid"`
			} `json:"assignment"`
		}](t, r)
		if !body.Assignment.Valid {
			t.Fatalf("[%s] expected assignment.valid=true", tc.name)
		}
	}

	// 3. ingest 直接提交厂商不匹配的 manual 事件也会被逐条拒绝。
	ingResp := ingestHelper(t, srv, ukey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now,
		Heartbeat: protocol.Heartbeat{HostID: "host-1", Hostname: "box-1"},
		Events: []model.Event{{
			EventID:       "ev-bad-manual-ingest",
			TS:            now - 500,
			Client:        model.ClientAntigravityApp,
			ParserVersion: 1,
			AccountRef:    accOpenAIAPI.Key,
			Confidence:    model.ConfidenceManual,
			Model:         "gemini-4-neon",
			Tokens:        model.Tokens{Input: 100, Output: 50},
		}},
	})
	if ingResp.Accepted != 0 || len(ingResp.Rejected) != 1 || ingResp.Rejected[0].Reason != "account provider mismatch" {
		t.Fatalf("expected mismatched manual ingest rejected, got %+v", ingResp)
	}
}

func TestLegacyMismatchedManualAssignmentInvalidatedAndReassignable(t *testing.T) {
	srv, clk := newTestServer(t)
	now := clk.Now().UnixMilli()
	hour := int64(time.Hour / time.Millisecond)

	userID, aliceKey := createUserHelper(t, srv, "Alice", "198.51.100.41")
	poolID, _ := createPoolWithProviderHelper(t, srv, aliceKey, "OpenAI 拼车池", "Alice", "openai", "", "198.51.100.42")
	auth := map[string]string{"Authorization": "Bearer " + aliceKey}

	accOpenAIAPI := model.LoginAccount(model.ProviderOpenAI, "codex-alice@example.invalid", "ws-1")
	accGoogleLogin := model.LoginAccount(model.ProviderGoogle, "alice@example.invalid", "")

	tBase := now - 2*hour

	// 1. host-codex 上报 OpenAI API 账号、1 条 exact Codex 事件、1 条 unknown Codex 事件（后续走有效 manual）；
	//    host-app-only 仅上报 unknown 的 antigravity-app 事件（模拟仅使用 App 的主机）。
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now,
		Heartbeat: protocol.Heartbeat{HostID: "host-codex", Hostname: "codex-box"},
		Accounts:  []model.Account{accOpenAIAPI},
		Events: []model.Event{
			{
				EventID: "ev-codex-exact", TS: tBase + 1000, Client: model.ClientCodex, ParserVersion: 1,
				AccountRef: accOpenAIAPI.Key, Confidence: model.ConfidenceExact, Model: "gpt-5.2-codex",
				Tokens: model.Tokens{Input: 1000, Output: 500},
			},
			{
				EventID: "ev-codex-unk", TS: tBase + 2000, Client: model.ClientCodex, ParserVersion: 1,
				Confidence: model.ConfidenceUnknown, Model: "gpt-5.2-codex",
				Tokens: model.Tokens{Input: 2000, Output: 1000},
			},
			{
				EventID: "ev-app-pure-unk", TS: tBase + 5000, Client: model.ClientAntigravityApp, ParserVersion: 1,
				Confidence: model.ConfidenceUnknown, Model: "gemini-4-neon",
				Tokens: model.Tokens{Input: 4000, Output: 1000},
			},
		},
	})
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now,
		Heartbeat: protocol.Heartbeat{HostID: "host-app-only", Hostname: "app-only-box"},
		Events: []model.Event{
			{
				EventID: "ev-app-host2-legacy", TS: tBase + 3000, Client: model.ClientAntigravityApp, ParserVersion: 1,
				Confidence: model.ConfidenceUnknown, Model: "gemini-4-carbon",
				Tokens: model.Tokens{Input: 10_000, Output: 2000},
			},
		},
	})

	// 查找 OpenAI API 账号 ID 并将其共享到池中（将共享起点设早于 tBase 以便验证池隔离）。
	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil, auth, nil)
	accs := mustDecode[struct {
		Accounts []struct {
			ID  int64  `json:"id"`
			Key string `json:"key"`
		} `json:"accounts"`
	}](t, rec).Accounts
	openAIAPIID := accs[0].ID

	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares", map[string]any{
		"pool_id":    poolID,
		"account_id": openAIAPIID,
	}, auth, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("share openai api failed: %d %s", rec.Code, rec.Body.String())
	}
	// 将 shares.valid_from 调早到 tBase-hour，确保所有测试事件均落在共享时段内。
	if _, err := srv.db.Exec(`UPDATE shares SET valid_from = ? WHERE pool_id = ?`, tBase-hour, poolID); err != nil {
		t.Fatal(err)
	}

	// 创建一个合法的 Codex -> OpenAI API 手动指定（验证匹配的指定照常生效并进池）。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/assignments", map[string]any{
		"host_id":    "host-codex",
		"client":     model.ClientCodex,
		"valid_from": tBase,
		"valid_to":   tBase + 10_000,
		"account_id": openAIAPIID,
	}, auth, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("valid codex manual assignment failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. 直接往 DB 写入旧版本遗留的“厂商不匹配 manual 指定”与对应的 2 条错配 manual 事件（模拟线上存量库）：
	//    - host-codex 上的 ev-app-mismatched (antigravity-app -> openai/api)
	//    - host-app-only 上的 ev-app-host2-legacy 更新为 manual -> openai/api
	res, err := srv.db.Exec(`
		INSERT INTO account_assignments (user_id, host_id, client, valid_from, valid_to, account_id, created_at)
		VALUES (?, 'host-codex', 'antigravity-app', ?, ?, ?, ?)
	`, userID, tBase, tBase+20_000, openAIAPIID, now-10_000)
	if err != nil {
		t.Fatal(err)
	}
	legacyAssignID, _ := res.LastInsertId()

	if _, err := srv.db.Exec(`
		INSERT INTO events (
			user_id, host_id, event_id, ts, clock_offset, effective_ts, received_at,
			client, client_version, parser_version, deleted,
			account_id, account_confidence, model, model_inferred, session,
			input_tokens, cache_read_tokens, cache_write_5m_tokens,
			cache_write_1h_tokens, output_tokens, reasoning_tokens
		) VALUES (?, 'host-codex', 'ev-app-mismatched', ?, 0, ?, ?, 'antigravity-app', '', 1, 0, ?, 'manual', 'gemini-4-neon', 0, '', 8000, 0, 0, 0, 2000, 0)
	`, userID, tBase+2500, tBase+2500, now, openAIAPIID); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.db.Exec(`
		UPDATE events SET account_id = ?, account_confidence = 'manual'
		WHERE user_id = ? AND event_id = 'ev-app-host2-legacy'
	`, openAIAPIID, userID); err != nil {
		t.Fatal(err)
	}
	srv.cycleCache.InvalidateAll()

	// 3. 验证：原始记录未被删除。
	var rawAssignCount, rawEventCount int
	_ = srv.readDB.QueryRow(`SELECT COUNT(*) FROM account_assignments WHERE id = ?`, legacyAssignID).Scan(&rawAssignCount)
	_ = srv.readDB.QueryRow(`SELECT COUNT(*) FROM events WHERE user_id = ? AND event_id IN ('ev-app-mismatched', 'ev-app-host2-legacy') AND account_confidence = 'manual'`, userID).Scan(&rawEventCount)
	if rawAssignCount != 1 || rawEventCount != 2 {
		t.Fatalf("raw records must not be deleted: assign=%d events=%d", rawAssignCount, rawEventCount)
	}

	// 4. 验证拼车池全部读取入口：错配 manual 事件完全不进池；合法 Codex manual 事件照常进池（共 2 条 Codex 事件 = 4500 tokens）。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/overview", nil, auth, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pool overview: %d %s", rec.Code, rec.Body.String())
	}
	poolOv := mustDecode[poolread.PoolOverview](t, rec)
	if poolOv.Summary.Events != 2 || poolOv.Summary.TotalTokens != 4500 {
		t.Fatalf("pool overview leaked mismatched manual events: got %+v, want 2 events / 4500 tokens", poolOv.Summary)
	}
	if len(poolOv.ByClient) != 1 || poolOv.ByClient[0].Client != "codex" {
		t.Fatalf("pool overview by_client = %+v, want only codex", poolOv.ByClient)
	}

	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/events", nil, auth, nil)
	poolEvs := mustDecode[poolread.PoolEventsPage](t, rec)
	if poolEvs.Total != 2 || len(poolEvs.Events) != 2 {
		t.Fatalf("pool events leaked mismatched manual events: total=%d len=%d", poolEvs.Total, len(poolEvs.Events))
	}

	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/members", nil, auth, nil)
	poolMembers := mustDecode[struct {
		Members []poolread.PoolMember `json:"members"`
	}](t, rec).Members
	if len(poolMembers) != 1 || poolMembers[0].Usage.Events != 2 || poolMembers[0].Usage.TotalTokens != 4500 {
		t.Fatalf("pool members usage leaked: %+v", poolMembers)
	}

	// host-app-only 只有错配的 manual 事件，绝不能出现在池主机列表中。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/hosts", nil, auth, nil)
	poolHosts := mustDecode[struct {
		Hosts []poolread.PoolHost `json:"hosts"`
	}](t, rec).Hosts
	if len(poolHosts) != 1 || poolHosts[0].HostID != "host-codex" {
		t.Fatalf("pool hosts leaked host-app-only: %+v", poolHosts)
	}

	// 池账号与池共享记录的 clients 不得包含 antigravity-app。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/accounts", nil, auth, nil)
	poolAccs := mustDecode[struct {
		Accounts []poolread.PoolAccount `json:"accounts"`
	}](t, rec).Accounts
	if len(poolAccs) != 1 || !reflect.DeepEqual(poolAccs[0].Clients, []string{"codex"}) || poolAccs[0].Usage.Events != 2 {
		t.Fatalf("pool accounts leaked mismatched client/usage: %+v", poolAccs)
	}

	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/shares", nil, auth, nil)
	poolShares := mustDecode[struct {
		Shares []poolread.PoolShare `json:"shares"`
	}](t, rec).Shares
	if len(poolShares) != 1 || !reflect.DeepEqual(poolShares[0].Clients, []string{"codex"}) {
		t.Fatalf("pool shares leaked mismatched client: %+v", poolShares)
	}

	// 池周期输入同样排除错配 manual 事件。
	cycleIn, err := srv.PoolReader().LoadCycleInput(t.Context(), poolID, 0, 0, "", now, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(cycleIn.Events) != 2 || len(cycleIn.Hosts) != 1 || cycleIn.Hosts[0].HostID != "host-codex" {
		t.Fatalf("pool LoadCycleInput leaked mismatched events/hosts: events=%d hosts=%+v", len(cycleIn.Events), cycleIn.Hosts)
	}

	// 5. 验证个人空间接口：错配 manual 事件按 unknown 展示，并向本人报告失效条数。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me", nil, auth, nil)
	me := mustDecode[struct {
		UnknownEventsCount       int `json:"unknown_events_count"`
		InvalidAssignmentsCount  int `json:"invalid_assignments_count"`
		InvalidManualEventsCount int `json:"invalid_manual_events_count"`
	}](t, rec)
	// 2 条错配 manual + 1 条纯 unknown = 3 条有效 unknown；1 条失效规则；2 条失效 manual 事件。
	if me.UnknownEventsCount != 3 || me.InvalidAssignmentsCount != 1 || me.InvalidManualEventsCount != 2 {
		t.Fatalf("GET /me mismatch: %+v, want unknown=3 invalid_assign=1 invalid_manual=2", me)
	}

	// GET /me/assignments 保留原记录并标 valid=false / invalid_reason=provider_mismatch。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/assignments", nil, auth, nil)
	assignList := mustDecode[struct {
		Assignments []struct {
			ID            int64  `json:"id"`
			Client        string `json:"client"`
			Valid         bool   `json:"valid"`
			InvalidReason string `json:"invalid_reason"`
		} `json:"assignments"`
	}](t, rec).Assignments
	if len(assignList) != 2 {
		t.Fatalf("expected 2 assignments (1 valid + 1 invalid), got %+v", assignList)
	}
	foundInvalid, foundValid := false, false
	for _, a := range assignList {
		if a.ID == legacyAssignID {
			if a.Valid || a.InvalidReason != "provider_mismatch" {
				t.Fatalf("legacy assignment should be invalid/provider_mismatch, got %+v", a)
			}
			foundInvalid = true
		} else {
			if !a.Valid || a.InvalidReason != "" {
				t.Fatalf("valid codex assignment should be valid=true, got %+v", a)
			}
			foundValid = true
		}
	}
	if !foundInvalid || !foundValid {
		t.Fatalf("missing expected assignments: %+v", assignList)
	}

	// GET /me/overview：错配事件归入 unknown（3 条 = 27000 tokens），OpenAI API 仅含 2 条 Codex 事件（4500 tokens）。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/overview", nil, auth, nil)
	meOv := mustDecode[struct {
		ByAccount []struct {
			AccountID *int64                `json:"account_id"`
			Label     string                `json:"label"`
			Usage     poolread.UsageSummary `json:"usage"`
		} `json:"by_account"`
	}](t, rec)
	if len(meOv.ByAccount) != 2 {
		t.Fatalf("me overview by_account = %+v, want 2 groups (unknown + openai api)", meOv.ByAccount)
	}
	for _, ba := range meOv.ByAccount {
		if ba.AccountID == nil {
			if ba.Label != "unknown" || ba.Usage.Events != 3 || ba.Usage.TotalTokens != 27_000 {
				t.Fatalf("unknown bucket mismatch: %+v", ba)
			}
		} else if *ba.AccountID == openAIAPIID {
			if ba.Usage.Events != 2 || ba.Usage.TotalTokens != 4500 {
				t.Fatalf("openai api bucket leaked mismatched events: %+v", ba)
			}
		}
	}

	// GET /me/events?account_id=unknown 返回全部 3 条，且错配事件脱归属为 account_id=null / unknown。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/events?account_id=unknown", nil, auth, nil)
	unkEvs := mustDecode[struct {
		Total  int64           `json:"total"`
		Events []PersonalEvent `json:"events"`
	}](t, rec)
	if unkEvs.Total != 3 || len(unkEvs.Events) != 3 {
		t.Fatalf("me events unknown: total=%d len=%d, want 3", unkEvs.Total, len(unkEvs.Events))
	}
	for _, ev := range unkEvs.Events {
		if ev.AccountID != nil || ev.AccountLabel != "unknown" || ev.Confidence != string(model.ConfidenceUnknown) {
			t.Fatalf("invalidated manual event should render as unknown: %+v", ev)
		}
	}

	// GET /me/events?account_id=<openAIAPIID> 仅返回 2 条合法 Codex 事件。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/events?account_id="+strconv.FormatInt(openAIAPIID, 10), nil, auth, nil)
	apiEvs := mustDecode[struct {
		Total  int64           `json:"total"`
		Events []PersonalEvent `json:"events"`
	}](t, rec)
	if apiEvs.Total != 2 || len(apiEvs.Events) != 2 {
		t.Fatalf("me events openai api: total=%d len=%d, want 2", apiEvs.Total, len(apiEvs.Events))
	}

	// GET /me/accounts：OpenAI API 的 clients 与 recent_usage 不含错配的 antigravity-app 事件。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil, auth, nil)
	meAccs := mustDecode[struct {
		Accounts []struct {
			ID          int64                 `json:"id"`
			Clients     []string              `json:"clients"`
			RecentUsage poolread.UsageSummary `json:"recent_usage"`
		} `json:"accounts"`
	}](t, rec).Accounts
	if len(meAccs) != 1 || !reflect.DeepEqual(meAccs[0].Clients, []string{"codex"}) || meAccs[0].RecentUsage.Events != 2 {
		t.Fatalf("me accounts leaked mismatched events: %+v", meAccs)
	}

	// 个人周期输入也排除错配 manual 事件。
	personalCycleIn, err := srv.loadPersonalCycleInput(t.Context(), userID, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(personalCycleIn.Events) != 2 {
		t.Fatalf("personal cycle input leaked mismatched events: got %d, want 2", len(personalCycleIn.Events))
	}

	// 6. 新补报的 unknown antigravity-app 事件落入旧失效规则时间段内，不得被自动套用失效规则。
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now + 1000,
		Heartbeat: protocol.Heartbeat{HostID: "host-codex", Hostname: "codex-box"},
		Accounts:  []model.Account{accGoogleLogin},
		Events: []model.Event{{
			EventID: "ev-app-late-unk", TS: tBase + 6000, Client: model.ClientAntigravityApp, ParserVersion: 1,
			Confidence: model.ConfidenceUnknown, Model: "gemini-4-hydrogen",
			Tokens: model.Tokens{Input: 500, Output: 500},
		}},
	})
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me", nil, auth, nil)
	meAfterLate := mustDecode[struct {
		UnknownEventsCount       int `json:"unknown_events_count"`
		InvalidManualEventsCount int `json:"invalid_manual_events_count"`
	}](t, rec)
	if meAfterLate.UnknownEventsCount != 4 || meAfterLate.InvalidManualEventsCount != 2 {
		t.Fatalf("late unknown event should remain unknown (not matched by invalid rule): %+v", meAfterLate)
	}

	// 7. 用户重新指定为匹配的 Google 登录账号：应一并覆盖 host-codex 上的旧错配 manual 事件 + 纯 unknown 事件（共 3 条）。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil, auth, nil)
	accsAfter := mustDecode[struct {
		Accounts []struct {
			ID  int64  `json:"id"`
			Key string `json:"key"`
		} `json:"accounts"`
	}](t, rec).Accounts
	var googleID int64
	for _, a := range accsAfter {
		if a.Key == accGoogleLogin.Key {
			googleID = a.ID
		}
	}
	if googleID == 0 {
		t.Fatal("missing google login account")
	}

	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/assignments", map[string]any{
		"host_id":    "host-codex",
		"client":     model.ClientAntigravityApp,
		"valid_from": tBase,
		"valid_to":   tBase + 20_000,
		"account_id": googleID,
	}, auth, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("reassign to google login failed: %d %s", rec.Code, rec.Body.String())
	}
	reassignRes := mustDecode[struct {
		UpdatedEvents int64 `json:"updated_events"`
	}](t, rec)
	if reassignRes.UpdatedEvents != 3 {
		t.Fatalf("expected 3 events reassigned (1 mismatched manual + 2 unknown), got %d", reassignRes.UpdatedEvents)
	}

	// 删除旧失效规则：仅清理旧规则，不影响已重新归属给 Google 的事件。
	rec = doReq(t, srv, http.MethodDelete, "/api/v1/me/assignments/"+strconv.FormatInt(legacyAssignID, 10), nil, auth, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete legacy invalid assignment failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = doReq(t, srv, http.MethodGet, "/api/v1/me", nil, auth, nil)
	meFinal := mustDecode[struct {
		UnknownEventsCount       int `json:"unknown_events_count"`
		InvalidAssignmentsCount  int `json:"invalid_assignments_count"`
		InvalidManualEventsCount int `json:"invalid_manual_events_count"`
	}](t, rec)
	// 只剩 host-app-only 上那 1 条尚未重新指定的错配 manual 事件。
	if meFinal.InvalidAssignmentsCount != 0 || meFinal.InvalidManualEventsCount != 1 || meFinal.UnknownEventsCount != 1 {
		t.Fatalf("unexpected final /me counts: %+v", meFinal)
	}
}
