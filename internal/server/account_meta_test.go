package server

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
	"tokshare/internal/server/poolread"
)

func TestAccountMetadataAndPoolIsolation(t *testing.T) {
	srv, clk := newTestServer(t)
	now := clk.Now().UnixMilli()
	hour := int64(time.Hour / time.Millisecond)
	day := 24 * hour

	_, aliceKey := createUserHelper(t, srv, "Alice", "198.51.100.10")
	poolID, _ := createPoolHelper(t, srv, aliceKey, "Antigravity 拼车池", "Alice", "198.51.100.11")

	// 同邮箱双厂商（Google Antigravity vs OpenAI Codex）+ OpenAI API 账号（无官方额度池）
	accGoogle := model.LoginAccount(model.ProviderGoogle, "same@example.invalid", "")
	accGoogle.PlanTier = "ultra"
	accOpenAI := model.LoginAccount(model.ProviderOpenAI, "same@example.invalid", "")
	accOpenAI.PlanTier = "plus"
	accOpenAIAPI := model.APIAccount(model.ProviderOpenAI, "https://proxy.example.invalid/v1", "sk-demo-0123456789abcdef")

	oldTS := now - 10*day    // 早于 7 天，不应计入 recent_usage，也不应落入共享段
	recentTS := now - 2*hour // 最近 7 天内

	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol: 1,
		SentAt:   now,
		Heartbeat: protocol.Heartbeat{
			HostID:       "host-alice",
			Hostname:     "alice-dev",
			OS:           "linux",
			Arch:         "amd64",
			AgentVersion: "0.2.1",
			Channel:      "stable",
		},
		Accounts: []model.Account{accGoogle, accOpenAI, accOpenAIAPI},
		Events: []model.Event{
			{
				EventID:       "evt-google-old",
				TS:            oldTS,
				Client:        model.ClientAntigravityApp,
				ParserVersion: 1,
				AccountRef:    accGoogle.Key,
				Confidence:    model.ConfidenceExact,
				Model:         "gemini-2.5-pro",
				Tokens:        model.Tokens{Input: 1000, Output: 500},
			},
			{
				EventID:       "evt-google-recent",
				TS:            recentTS,
				Client:        model.ClientAntigravityCLI,
				ParserVersion: 1,
				AccountRef:    accGoogle.Key,
				Confidence:    model.ConfidenceExact,
				Model:         "gemini-2.5-pro",
				Tokens:        model.Tokens{Input: 2000, Output: 1000},
			},
			{
				EventID:       "evt-openai-recent",
				TS:            recentTS + 1000,
				Client:        model.ClientCodex,
				ParserVersion: 1,
				AccountRef:    accOpenAI.Key,
				Confidence:    model.ConfidenceExact,
				Model:         "gpt-5.2-codex",
				Tokens:        model.Tokens{Input: 5000, Output: 2500},
			},
			{
				EventID:       "evt-api-recent",
				TS:            recentTS + 2000,
				Client:        model.ClientCodex,
				ParserVersion: 1,
				AccountRef:    accOpenAIAPI.Key,
				Confidence:    model.ConfidenceExact,
				Model:         "gpt-5.2-codex",
				Tokens:        model.Tokens{Input: 3000, Output: 1500},
			},
		},
		Observations: []model.Observation{
			{
				AccountRef:   accGoogle.Key,
				QuotaPool:    "gemini-5h",
				UsedFraction: 0.35,
				ResetAt:      now + 3*hour,
				WindowMin:    300,
				ObservedAt:   recentTS,
				Client:       model.ClientAntigravityCLI,
				PlanTier:     "ultra",
			},
			{
				AccountRef:   accGoogle.Key,
				QuotaPool:    "gemini-weekly",
				UsedFraction: 0.20,
				ResetAt:      now + 5*day,
				WindowMin:    10080,
				ObservedAt:   recentTS,
				Client:       model.ClientAntigravityCLI,
				PlanTier:     "ultra",
			},
			{
				// 已禁用的额度池观测不应出现在 quota_pools 中
				AccountRef:   accGoogle.Key,
				QuotaPool:    "3p-5h",
				UsedFraction: 0.0,
				ResetAt:      now + 3*hour,
				WindowMin:    300,
				ObservedAt:   recentTS,
				Client:       model.ClientAntigravityCLI,
				Disabled:     true,
			},
			{
				// 10 天前（未共享时段）的观测，用于验证池接口隔离
				AccountRef:   accGoogle.Key,
				QuotaPool:    "3p-weekly",
				UsedFraction: 0.15,
				ResetAt:      oldTS + 2*day,
				WindowMin:    10080,
				ObservedAt:   oldTS,
				Client:       model.ClientAntigravityApp,
			},
			{
				AccountRef:   accOpenAI.Key,
				QuotaPool:    "codex-5h",
				UsedFraction: 0.42,
				ResetAt:      now + 2*hour,
				WindowMin:    300,
				ObservedAt:   recentTS,
				Client:       model.ClientCodex,
				PlanTier:     "plus",
			},
		},
	})

	// 1. 验证 GET /api/v1/me/accounts 返回 clients、quota_pools、last_used_at、recent_usage（近 7 天）
	type meAccount struct {
		ID          int64                 `json:"id"`
		Key         string                `json:"key"`
		Provider    string                `json:"provider"`
		Kind        string                `json:"kind"`
		Label       string                `json:"label"`
		Clients     []string              `json:"clients"`
		QuotaPools  []string              `json:"quota_pools"`
		LastUsedAt  int64                 `json:"last_used_at"`
		RecentUsage poolread.UsageSummary `json:"recent_usage"`
	}
	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil,
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /me/accounts: %d %s", rec.Code, rec.Body.String())
	}
	var accResp struct {
		Accounts []meAccount `json:"accounts"`
	}
	accResp = mustDecode[struct {
		Accounts []meAccount `json:"accounts"`
	}](t, rec)

	byKey := map[string]meAccount{}
	for _, a := range accResp.Accounts {
		byKey[a.Key] = a
	}

	gAcc, ok := byKey[accGoogle.Key]
	if !ok {
		t.Fatalf("missing google account")
	}
	if !reflect.DeepEqual(gAcc.Clients, []string{"antigravity-app", "antigravity-cli"}) {
		t.Fatalf("google clients = %v, want [antigravity-app antigravity-cli]", gAcc.Clients)
	}
	if !reflect.DeepEqual(gAcc.QuotaPools, []string{"3p-weekly", "gemini-5h", "gemini-weekly"}) {
		t.Fatalf("google quota_pools = %v, want [3p-weekly gemini-5h gemini-weekly] (disabled excluded)", gAcc.QuotaPools)
	}
	if gAcc.LastUsedAt != recentTS {
		t.Fatalf("google last_used_at = %d, want %d", gAcc.LastUsedAt, recentTS)
	}
	// recent_usage 只含近 7 天（3000 tokens），不含 10 天前的 1500 tokens
	if gAcc.RecentUsage.Events != 1 || gAcc.RecentUsage.TotalTokens != 3000 {
		t.Fatalf("google recent_usage = %+v, want 1 event / 3000 tokens", gAcc.RecentUsage)
	}

	oAcc, ok := byKey[accOpenAI.Key]
	if !ok {
		t.Fatalf("missing openai login account")
	}
	if !reflect.DeepEqual(oAcc.Clients, []string{"codex"}) || !reflect.DeepEqual(oAcc.QuotaPools, []string{"codex-5h"}) {
		t.Fatalf("openai login meta mismatch: clients=%v pools=%v", oAcc.Clients, oAcc.QuotaPools)
	}

	apiAcc, ok := byKey[accOpenAIAPI.Key]
	if !ok {
		t.Fatalf("missing openai api account")
	}
	if apiAcc.Provider != "openai" || apiAcc.Kind != "api" {
		t.Fatalf("api account provider/kind = %s/%s", apiAcc.Provider, apiAcc.Kind)
	}
	if !reflect.DeepEqual(apiAcc.Clients, []string{"codex"}) {
		t.Fatalf("api clients = %v, want [codex]", apiAcc.Clients)
	}
	if len(apiAcc.QuotaPools) != 0 {
		t.Fatalf("api quota_pools = %v, want empty", apiAcc.QuotaPools)
	}
	if apiAcc.RecentUsage.Events != 1 || apiAcc.RecentUsage.TotalTokens != 4500 {
		t.Fatalf("api recent_usage = %+v, want 1 event / 4500 tokens", apiAcc.RecentUsage)
	}

	// 2. 共享 Google 账号到池中（其 7d 起点为 now-2d，因此 10 天前的 antigravity-app 与 3p-weekly 不在共享段内）
	//    同时共享 API 账号以验证 provider/kind 字段。
	shareRec := doReq(t, srv, http.MethodPost, "/api/v1/me/shares", map[string]any{
		"pool_id":    poolID,
		"account_id": gAcc.ID,
	}, map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if shareRec.Code != http.StatusCreated {
		t.Fatalf("POST /me/shares google: %d %s", shareRec.Code, shareRec.Body.String())
	}
	createdShare := mustDecode[map[string]any](t, shareRec)
	if createdShare["provider"] != "google" || createdShare["kind"] != "login" {
		t.Fatalf("POST /me/shares missing provider/kind: %+v", createdShare)
	}

	apiShareRec := doReq(t, srv, http.MethodPost, "/api/v1/me/shares", map[string]any{
		"pool_id":    poolID,
		"account_id": apiAcc.ID,
	}, map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if apiShareRec.Code != http.StatusBadRequest {
		t.Fatalf("POST /me/shares api must be rejected with 400, got %d %s", apiShareRec.Code, apiShareRec.Body.String())
	}

	// 校验 GET /api/v1/me/shares 返回 provider 与 kind
	meSharesRec := doReq(t, srv, http.MethodGet, "/api/v1/me/shares", nil,
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if meSharesRec.Code != http.StatusOK {
		t.Fatalf("GET /me/shares: %d %s", meSharesRec.Code, meSharesRec.Body.String())
	}
	meShares := mustDecode[struct {
		Shares []struct {
			AccountKey string `json:"account_key"`
			Provider   string `json:"provider"`
			Kind       string `json:"kind"`
		} `json:"shares"`
	}](t, meSharesRec)
	if len(meShares.Shares) != 1 {
		t.Fatalf("expected 1 share, got %d", len(meShares.Shares))
	}
	for _, s := range meShares.Shares {
		if s.Provider == "" || s.Kind == "" {
			t.Fatalf("me share missing provider/kind: %+v", s)
		}
	}

	// 3. 验证拼车池接口严格隔离：
	//    Google 账号在 10 天前（共享起点前）用过的 antigravity-app 和 3p-weekly 绝不得泄漏到池接口！
	poolAccRec := doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/accounts", nil,
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if poolAccRec.Code != http.StatusOK {
		t.Fatalf("GET /pools/{id}/accounts: %d %s", poolAccRec.Code, poolAccRec.Body.String())
	}
	poolAccs := mustDecode[struct {
		Accounts []poolread.PoolAccount `json:"accounts"`
	}](t, poolAccRec)
	poolAccByKey := map[string]poolread.PoolAccount{}
	for _, pa := range poolAccs.Accounts {
		poolAccByKey[pa.AccountKey] = pa
	}
	if _, leaked := poolAccByKey[accOpenAI.Key]; leaked {
		t.Fatalf("unshared openai login account leaked into pool accounts")
	}
	pg := poolAccByKey[accGoogle.Key]
	if !reflect.DeepEqual(pg.Clients, []string{"antigravity-cli"}) {
		t.Fatalf("pool google clients = %v, want [antigravity-cli] (must not leak unshared antigravity-app)", pg.Clients)
	}
	if !reflect.DeepEqual(pg.QuotaPools, []string{"gemini-5h", "gemini-weekly"}) {
		t.Fatalf("pool google quota_pools = %v, want [gemini-5h gemini-weekly] (must not leak unshared 3p-weekly)", pg.QuotaPools)
	}
	if pg.LastUsedAt != recentTS {
		t.Fatalf("pool google last_used_at = %d, want %d", pg.LastUsedAt, recentTS)
	}

	// 校验 GET /api/v1/pools/{id}/shares 同样严格隔离
	poolSharesRec := doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/shares", nil,
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if poolSharesRec.Code != http.StatusOK {
		t.Fatalf("GET /pools/{id}/shares: %d %s", poolSharesRec.Code, poolSharesRec.Body.String())
	}
	poolShares := mustDecode[struct {
		Shares []poolread.PoolShare `json:"shares"`
	}](t, poolSharesRec)
	for _, ps := range poolShares.Shares {
		if ps.AccountKey == accGoogle.Key {
			if !reflect.DeepEqual(ps.Clients, []string{"antigravity-cli"}) {
				t.Fatalf("pool share google clients = %v, want [antigravity-cli]", ps.Clients)
			}
			if !reflect.DeepEqual(ps.QuotaPools, []string{"gemini-5h", "gemini-weekly"}) {
				t.Fatalf("pool share google quota_pools = %v, want [gemini-5h gemini-weekly]", ps.QuotaPools)
			}
		}
		if ps.AccountKey == accOpenAIAPI.Key {
			if ps.Provider != "openai" || ps.Kind != "api" || len(ps.QuotaPools) != 0 {
				t.Fatalf("pool share api meta mismatch: %+v", ps)
			}
		}
	}
}
