package server

import (
	"context"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tokshare/internal/cycles"
	"tokshare/internal/model"
	"tokshare/internal/pricing"
	"tokshare/internal/protocol"
	"tokshare/internal/sqlitedb"
)

func TestPublicQuotaRefsEndpoint(t *testing.T) {
	srv, _ := newTestServer(t)

	rec := doReq(t, srv, http.MethodGet, "/api/v1/quota-refs", nil, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/quota-refs: status %d %s", rec.Code, rec.Body.String())
	}
	cat := mustDecode[pricing.QuotaRefCatalog](t, rec)
	if cat.UpdatedAt == "" || len(cat.Tiers) != 14 || len(cat.Entries) != 29 {
		t.Fatalf("unexpected catalog: updated=%q tiers=%d entries=%d", cat.UpdatedAt, len(cat.Tiers), len(cat.Entries))
	}
}

func TestAccountQuotaTierPermissionsValidationAndPoolIsolation(t *testing.T) {
	srv, clk := newTestServer(t)
	now := clk.Now().UnixMilli()

	_, aliceKey := createUserHelper(t, srv, "Alice", "198.51.100.11")
	_, bobKey := createUserHelper(t, srv, "Bob", "198.51.100.12")

	poolSharedID, poolSharedKey := createPoolHelper(t, srv, aliceKey, "SharedPool", "Alice", "198.51.100.13")
	poolOtherID, _ := createPoolHelper(t, srv, aliceKey, "OtherPool", "Alice", "198.51.100.14")

	// Bob 加入 SharedPool
	rec := doReq(t, srv, http.MethodPost, "/api/v1/me/pools", map[string]any{
		"pool_key": poolSharedKey,
		"nickname": "Bob",
	}, map[string]string{"Authorization": "Bearer " + bobKey}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("bob join pool: %d %s", rec.Code, rec.Body.String())
	}

	// Alice 上报 4 个账号：
	// 1) sharedUltra (Google, plan_tier="Google AI Ultra") -> 共享到 SharedPool
	// 2) privateGoogle (Google, plan_tier="Google AI Pro") -> 不共享
	// 3) claudeAcc (Anthropic, plan_tier="pro") -> 测试跨厂商拒绝
	// 4) apiAcc (OpenAI API) -> 测试 API 账号拒绝
	sharedUltra := model.LoginAccount(model.ProviderGoogle, "alice-ultra@example.invalid", "")
	sharedUltra.PlanTier = "Google AI Ultra"
	privateGoogle := model.LoginAccount(model.ProviderGoogle, "alice-priv@example.invalid", "")
	privateGoogle.PlanTier = "Google AI Pro"
	claudeAcc := model.LoginAccount(model.ProviderAnthropic, "alice-claude@example.invalid", "org-1")
	claudeAcc.PlanTier = "pro"
	apiAcc := model.APIAccount(model.ProviderOpenAI, "https://api.example.invalid", "sk-test-1234567890")

	resetWeekly := now + 5*24*3600*1000
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol: protocol.Version,
		SentAt:   now,
		Heartbeat: protocol.Heartbeat{
			HostID:       "host-alice-1",
			Hostname:     "alice-box",
			OS:           "linux",
			Arch:         "amd64",
			AgentVersion: "0.2.0",
			Channel:      "stable",
		},
		Accounts: []model.Account{sharedUltra, privateGoogle, claudeAcc, apiAcc},
		Events: []model.Event{
			{
				EventID:       "evt-u-1",
				TS:            now - 3600*1000,
				Client:        model.ClientAntigravityCLI,
				ParserVersion: 1,
				AccountRef:    sharedUltra.Key,
				Confidence:    model.ConfidenceExact,
				Model:         "gemini-2.5-pro",
				// 12M output * $10/M = $120 -> 25% of $2400 ($600) => 20% coverage
				Tokens: model.Tokens{Output: 12_000_000},
			},
			{
				EventID:       "evt-p-1",
				TS:            now - 3600*1000,
				Client:        model.ClientAntigravityCLI,
				ParserVersion: 1,
				AccountRef:    privateGoogle.Key,
				Confidence:    model.ConfidenceExact,
				Model:         "gemini-2.5-pro",
				Tokens:        model.Tokens{Output: 3_000_000},
			},
		},
		Observations: []model.Observation{
			{
				AccountRef:   sharedUltra.Key,
				QuotaPool:    "gemini-weekly",
				UsedFraction: 0.25,
				ResetAt:      resetWeekly,
				WindowMin:    10080,
				ObservedAt:   now - 5*60*1000,
				Client:       model.ClientAntigravityCLI,
				PlanTier:     "Google AI Ultra",
			},
			{
				AccountRef:   privateGoogle.Key,
				QuotaPool:    "gemini-weekly",
				UsedFraction: 0.30,
				ResetAt:      resetWeekly,
				WindowMin:    10080,
				ObservedAt:   now - 5*60*1000,
				Client:       model.ClientAntigravityCLI,
				PlanTier:     "Google AI Pro",
			},
		},
	})

	// 查询 Alice 账号列表，验证自动识别行为：
	// - Google AI Ultra 不猜（effective_quota_tier == ""）
	// - Google AI Pro 自动带出 antigravity-pro (source == "auto")
	// - Anthropic pro 自动带出 claude-pro（绝不误判为 antigravity-pro）
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil,
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me/accounts: %d %s", rec.Code, rec.Body.String())
	}
	type meAcc struct {
		ID                 int64  `json:"id"`
		Key                string `json:"key"`
		PlanTier           string `json:"plan_tier"`
		QuotaTier          string `json:"quota_tier"`
		EffectiveQuotaTier string `json:"effective_quota_tier"`
		QuotaTierSource    string `json:"quota_tier_source"`
	}
	accResp := mustDecode[struct {
		Accounts []meAcc `json:"accounts"`
	}](t, rec)
	byKey := map[string]meAcc{}
	for _, a := range accResp.Accounts {
		byKey[a.Key] = a
	}

	if got := byKey[sharedUltra.Key]; got.QuotaTier != "" || got.EffectiveQuotaTier != "" || got.QuotaTierSource != "" {
		t.Fatalf("ambiguous Google AI Ultra should default unset, got %+v", got)
	}
	if got := byKey[privateGoogle.Key]; got.QuotaTier != "" || got.EffectiveQuotaTier != "antigravity-pro" || got.QuotaTierSource != "auto" {
		t.Fatalf("Google AI Pro should auto-infer antigravity-pro, got %+v", got)
	}
	if got := byKey[claudeAcc.Key]; got.EffectiveQuotaTier != "claude-pro" || got.QuotaTierSource != "auto" {
		t.Fatalf("Anthropic pro should auto-infer claude-pro, got %+v", got)
	}

	// 只把 sharedUltra 共享到 SharedPool（privateGoogle 不共享，OtherPool 不共享任何账号）
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares", map[string]any{
		"pool_id":    poolSharedID,
		"account_id": byKey[sharedUltra.Key].ID,
	}, map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create share: %d %s", rec.Code, rec.Body.String())
	}

	// 1. 权限测试：无 Origin 写请求返回 403，带合法 Origin 但未登录返回 401
	ultraIDStr := strconv.FormatInt(byKey[sharedUltra.Key].ID, 10)
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/accounts/"+ultraIDStr,
		map[string]any{"quota_tier": "antigravity-ultra-20x"}, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing Origin PATCH expected 403, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/accounts/"+ultraIDStr,
		map[string]any{"quota_tier": "antigravity-ultra-20x"},
		map[string]string{"Origin": "http://tokshare.local"}, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated PATCH expected 401, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. 权限测试：同池成员 Bob 尝试改 Alice 的账号档位必须被拒绝（404，不得修改）
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/accounts/"+ultraIDStr,
		map[string]any{"quota_tier": "antigravity-ultra-5x"},
		map[string]string{"Authorization": "Bearer " + bobKey}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner PATCH expected 404, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. 参数校验：非法档位、跨厂商档位、API 账号均返回 400
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/accounts/"+ultraIDStr,
		map[string]any{"quota_tier": "nonexistent-tier"},
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid tier expected 400, got %d", rec.Code)
	}
	claudeIDStr := strconv.FormatInt(byKey[claudeAcc.Key].ID, 10)
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/accounts/"+claudeIDStr,
		map[string]any{"quota_tier": "antigravity-pro"},
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("provider mismatch expected 400, got %d", rec.Code)
	}
	apiIDStr := strconv.FormatInt(byKey[apiAcc.Key].ID, 10)
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/accounts/"+apiIDStr,
		map[string]any{"quota_tier": "antigravity-pro"},
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("API account tier expected 400, got %d", rec.Code)
	}

	// 预先读一次池周期，使 cycleCache 处于热缓存状态，验证 PATCH 后缓存立即失效
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolSharedID+"/cycles", nil,
		map[string]string{"Authorization": "Bearer " + bobKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pool cycles before patch: %d %s", rec.Code, rec.Body.String())
	}
	beforeCycles := mustDecode[cycles.Result](t, rec)
	if len(beforeCycles.Cycles) != 1 || beforeCycles.Cycles[0].QuotaValue != nil {
		t.Fatalf("expected 1 cycle with nil QuotaValue before setting tier, got %+v", beforeCycles.Cycles)
	}

	// 建立 SSE 订阅：Bob 订阅 SharedPool，Alice 订阅 OtherPool，验证档位变更仅推给共享了该账号的池
	bobSessionRec := doReq(t, srv, http.MethodPost, "/api/v1/session",
		map[string]any{"key": bobKey}, nil, nil)
	bobCookies := bobSessionRec.Result().Cookies()
	aliceSessionRec := doReq(t, srv, http.MethodPost, "/api/v1/session",
		map[string]any{"key": aliceKey}, nil, nil)
	aliceCookies := aliceSessionRec.Result().Cookies()

	sharedCh, stopShared := startSSEStream(t, srv, "/api/v1/stream?pool_id="+poolSharedID, bobCookies)
	defer stopShared()
	otherCh, stopOther := startSSEStream(t, srv, "/api/v1/stream?pool_id="+poolOtherID, aliceCookies)
	defer stopOther()

	// 4. Alice 修改未共享账号 privateGoogle 的档位：不得向任何池发 SSE
	privIDStr := strconv.FormatInt(byKey[privateGoogle.Key].ID, 10)
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/accounts/"+privIDStr,
		map[string]any{"quota_tier": "antigravity-ultra-5x"},
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner PATCH privateGoogle failed: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case msg := <-sharedCh:
		t.Fatalf("unshared account tier update leaked SSE to SharedPool: %s", msg)
	case msg := <-otherCh:
		t.Fatalf("unshared account tier update leaked SSE to OtherPool: %s", msg)
	case <-time.After(120 * time.Millisecond):
	}

	// 5. Alice 将 sharedUltra 设为 antigravity-ultra-20x：SharedPool 应收到 SSE，OtherPool 不应收到
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/accounts/"+ultraIDStr,
		map[string]any{"quota_tier": "antigravity-ultra-20x"},
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner PATCH sharedUltra failed: %d %s", rec.Code, rec.Body.String())
	}
	select {
	case msg := <-sharedCh:
		if !strings.Contains(msg, `"reason":"account"`) {
			t.Fatalf("expected account SSE event on SharedPool, got %s", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for SharedPool SSE on shared account tier update")
	}
	select {
	case msg := <-otherCh:
		t.Fatalf("SharedPool account tier update leaked SSE to OtherPool: %s", msg)
	case <-time.After(120 * time.Millisecond):
	}

	// 6. 再次上报带 plan_tier="Google AI Ultra" 的观测，确认不会覆盖用户手动设置的 quota_tier
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol: protocol.Version,
		SentAt:   now + 60*1000,
		Heartbeat: protocol.Heartbeat{
			HostID: "host-alice-1", Hostname: "alice-box", OS: "linux", Arch: "amd64", AgentVersion: "0.2.0", Channel: "stable",
		},
		Accounts: []model.Account{sharedUltra},
		Observations: []model.Observation{
			{
				AccountRef:   sharedUltra.Key,
				QuotaPool:    "gemini-weekly",
				UsedFraction: 0.25,
				ResetAt:      resetWeekly,
				WindowMin:    10080,
				ObservedAt:   now - 2*60*1000,
				Client:       model.ClientAntigravityCLI,
				PlanTier:     "Google AI Ultra",
			},
		},
	})

	// 7. 池管理员在 SharedPool 上设置 Ultra 20x 档位；拼车池视角（Bob）能看到池档位与周期参考值，绝看不到 privateGoogle
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/pools/"+poolSharedID+"/admin",
		map[string]any{"quota_tier": "antigravity-ultra-20x"},
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch pool quota_tier: %d %s", rec.Code, rec.Body.String())
	}

	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolSharedID+"/accounts", nil,
		map[string]string{"Authorization": "Bearer " + bobKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pool accounts: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), privateGoogle.Key) {
		t.Fatalf("pool accounts leaked unshared account")
	}
	poolAccs := mustDecode[struct {
		Accounts []struct {
			AccountKey         string `json:"account_key"`
			QuotaTier          string `json:"quota_tier"`
			EffectiveQuotaTier string `json:"effective_quota_tier"`
			QuotaTierSource    string `json:"quota_tier_source"`
		} `json:"accounts"`
	}](t, rec)
	if len(poolAccs.Accounts) != 1 ||
		poolAccs.Accounts[0].AccountKey != sharedUltra.Key ||
		poolAccs.Accounts[0].QuotaTier != "antigravity-ultra-20x" ||
		poolAccs.Accounts[0].EffectiveQuotaTier != "antigravity-ultra-20x" ||
		poolAccs.Accounts[0].QuotaTierSource != "pool" {
		t.Fatalf("unexpected pool accounts: %+v", poolAccs.Accounts)
	}

	// 8. 池周期接口与 poolread.Reader 验证（缓存已失效，立即反映 Ultra 20x $600 / $2,400 与 ~20% 覆盖率）
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolSharedID+"/cycles", nil,
		map[string]string{"Authorization": "Bearer " + bobKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pool cycles after patch: %d %s", rec.Code, rec.Body.String())
	}
	afterCycles := mustDecode[cycles.Result](t, rec)
	if len(afterCycles.Cycles) != 1 {
		t.Fatalf("expected 1 pool cycle, got %d", len(afterCycles.Cycles))
	}
	c := afterCycles.Cycles[0]
	if c.QuotaTier != "antigravity-ultra-20x" || c.QuotaTierSource != "pool" || c.QuotaValue == nil {
		t.Fatalf("expected Ultra 20x pool QuotaValue in pool cycle, got %+v", c)
	}
	if math.Abs(c.QuotaValue.TotalUSD-2400) > 1e-6 || math.Abs(c.QuotaValue.UsedUSD-600) > 1e-6 {
		t.Fatalf("expected $600/$2400, got $%.2f/$%.2f", c.QuotaValue.UsedUSD, c.QuotaValue.TotalUSD)
	}
	if !c.QuotaValue.CoverageShown || c.QuotaValue.CoveragePercent == nil || math.Abs(*c.QuotaValue.CoveragePercent-20.0) > 0.5 || c.QuotaValue.CoverageStatus != cycles.CoverageStatusLow {
		t.Fatalf("expected ~20%% low coverage, got %+v", c.QuotaValue)
	}

	// OtherPool 未设置档位：PoolQuotaTier 必须为空
	otherIn, err := srv.PoolReader().LoadCycleInput(context.Background(), poolOtherID, 0, 0, "", now, nil, nil)
	if err != nil {
		t.Fatalf("LoadCycleInput OtherPool: %v", err)
	}
	if otherIn.PoolQuotaTier != "" {
		t.Fatalf("OtherPool should have empty PoolQuotaTier, got %q", otherIn.PoolQuotaTier)
	}

	// 9. 池管理员可清空池档位回到未设置，池周期随之不显示美元参考值
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/pools/"+poolSharedID+"/admin",
		map[string]any{"quota_tier": ""},
		map[string]string{"Authorization": "Bearer " + aliceKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear pool quota_tier failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolSharedID+"/cycles", nil,
		map[string]string{"Authorization": "Bearer " + bobKey}, nil)
	cleared := mustDecode[cycles.Result](t, rec)
	if len(cleared.Cycles) != 1 || cleared.Cycles[0].QuotaValue != nil {
		t.Fatalf("expected nil QuotaValue after clearing pool tier, got %+v", cleared.Cycles)
	}
}

func TestSchemaMigrationV3ToV4PreservesDataAndCreatesBackup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tokshare.db")
	bakPath := dbPath + ".bak"

	// 先只执行前 3 条迁移，构造旧版 v3 数据库并写入一条账号记录。
	db, err := sqlitedb.Open(dbPath)
	if err != nil {
		t.Fatalf("open v3 db: %v", err)
	}
	if err := sqlitedb.Migrate(db, migrations[:3], bakPath); err != nil {
		t.Fatalf("migrate to v3: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO users (id, key_hash, name, created_at) VALUES ('usr_1', 'hash_1', 'Alice', 1000)`); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO accounts (user_id, account_key, provider, kind, label, plan_tier, first_seen, last_seen) VALUES ('usr_1', 'login|google|a@example.invalid|', 'google', 'login', 'a@example.invalid', 'Google AI Ultra', 1000, 2000)`); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close v3 db: %v", err)
	}

	// 再用完整 migrations（含 v4）打开迁移：应生成 .bak 备份并新增 quota_tier=''
	db2, err := sqlitedb.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer db2.Close()
	if err := sqlitedb.Migrate(db2, migrations, bakPath); err != nil {
		t.Fatalf("migrate v3 -> v4: %v", err)
	}

	if _, err := os.Stat(bakPath); err != nil {
		t.Fatalf("expected migration backup at %s: %v", bakPath, err)
	}
	var qTier, pTier string
	if err := db2.QueryRow(`SELECT plan_tier, quota_tier FROM accounts WHERE user_id = 'usr_1'`).Scan(&pTier, &qTier); err != nil {
		t.Fatalf("query migrated account: %v", err)
	}
	if pTier != "Google AI Ultra" || qTier != "" {
		t.Fatalf("expected preserved plan_tier and empty default quota_tier, got plan=%q quota=%q", pTier, qTier)
	}
}
