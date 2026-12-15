package server

import (
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"tokshare/internal/cycles"
	"tokshare/internal/model"
	"tokshare/internal/protocol"
	"tokshare/internal/sqlitedb"
)

func TestOnePoolRulesShareConstraintsAndPoolTier(t *testing.T) {
	srv, clk := newTestServer(t)
	now := clk.Now().UnixMilli()

	_, aliceKey := createUserHelper(t, srv, "Alice", "198.51.100.1")
	_, bobKey := createUserHelper(t, srv, "Bob", "198.51.100.2")
	aliceAuth := map[string]string{"Authorization": "Bearer " + aliceKey}
	bobAuth := map[string]string{"Authorization": "Bearer " + bobKey}

	// 1. 创建池校验：缺少/非法厂商拒绝，不匹配档位拒绝，合法厂商+档位成功。
	rec := doReq(t, srv, http.MethodPost, "/api/v1/pools", map[string]string{
		"name": "BadPool", "nickname": "Alice", "provider": "invalid",
	}, aliceAuth, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid provider must fail with 400, got %d", rec.Code)
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools", map[string]string{
		"name": "BadTierPool", "nickname": "Alice", "provider": "google", "quota_tier": "claude-max",
	}, aliceAuth, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched quota_tier must fail with 400, got %d", rec.Code)
	}

	pool1ID, pool1Key := createPoolWithProviderHelper(t, srv, aliceKey, "反重力池1", "Alice", "google", "antigravity-ultra-20x", "198.51.100.3")
	pool2ID, pool2Key := createPoolWithProviderHelper(t, srv, aliceKey, "反重力池2", "Alice", "google", "", "198.51.100.4")
	joinPoolByBearer(t, srv, bobKey, pool1Key, "Bob")
	joinPoolByBearer(t, srv, bobKey, pool2Key, "Bob")

	// 上报账号：Google 登录（共登）、Anthropic 登录、Google API（用 openai API 模拟）。
	accShared := model.LoginAccount(model.ProviderGoogle, "shared-seat@example.invalid", "")
	accPrivate := model.LoginAccount(model.ProviderGoogle, "private-seat@example.invalid", "")
	accClaude := model.LoginAccount(model.ProviderAnthropic, "claude-user@example.invalid", "org-1")
	accAPI := model.APIAccount(model.ProviderOpenAI, "https://api.example.invalid/v1", "sk-t-12345678")

	resetWeekly := now + 5*24*time.Hour.Milliseconds()
	ingestHelper(t, srv, aliceKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now,
		Heartbeat: protocol.Heartbeat{HostID: "h-a", Hostname: "alice-pc"},
		Accounts:  []model.Account{accShared, accPrivate, accClaude, accAPI},
		Observations: []model.Observation{{
			AccountRef:   accShared.Key,
			QuotaPool:    "gemini-weekly",
			UsedFraction: 0.25,
			ResetAt:      resetWeekly,
			WindowMin:    10080,
			ObservedAt:   now - 1000,
			Client:       model.ClientAntigravityCLI,
			PlanTier:     "Pro",
		}},
	})
	ingestHelper(t, srv, bobKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now,
		Heartbeat: protocol.Heartbeat{HostID: "h-b", Hostname: "bob-pc"},
		Accounts:  []model.Account{accShared},
	})

	aliceSharedID := getTestAccountID(t, srv, aliceKey, accShared.Key)
	alicePrivateID := getTestAccountID(t, srv, aliceKey, accPrivate.Key)
	aliceClaudeID := getTestAccountID(t, srv, aliceKey, accClaude.Key)
	aliceAPIID := getTestAccountID(t, srv, aliceKey, accAPI.Key)
	bobSharedID := getTestAccountID(t, srv, bobKey, accShared.Key)

	// 2. 拒绝 API KEY 账号和其他厂商登录账号。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares", map[string]any{
		"pool_id": pool1ID, "account_id": aliceAPIID,
	}, aliceAuth, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("API account share must fail with 400, got %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares", map[string]any{
		"pool_id": pool1ID, "account_id": aliceClaudeID,
	}, aliceAuth, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("other-provider account share must fail with 400, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Alice 把 accShared 共享给 pool1 -> 成功；再共享给 pool2 -> 409 拒绝。
	share1ID, _, _ := createTestShare(t, srv, aliceKey, pool1ID, aliceSharedID)
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares", map[string]any{
		"pool_id": pool2ID, "account_id": aliceSharedID,
	}, aliceAuth, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("same user sharing same account to 2nd pool must return 409, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. 共登：Bob 把同一 account_key 共享给 pool2 -> 409 拒绝；共享给同一个 pool1 -> 允许！
	rec = doReq(t, srv, http.MethodPost, "/api/v1/me/shares", map[string]any{
		"pool_id": pool2ID, "account_id": bobSharedID,
	}, bobAuth, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("co-logged account shared to a different pool must return 409, got %d %s", rec.Code, rec.Body.String())
	}
	bobShareID, _, _ := createTestShare(t, srv, bobKey, pool1ID, bobSharedID)

	// 5. 个人账号页与个人周期页：
	//    - Alice 给 accPrivate 手动设 Pro，给 accShared 手动设 Pro；
	//    - accShared 正在共享给 pool1（Ultra 20x），账号页和个人周期页应显示随拼车池 Ultra 20x；
	//    - accPrivate 未共享，仍按手动设置 Pro 显示。
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/accounts/"+strconv.FormatInt(alicePrivateID, 10),
		map[string]string{"quota_tier": "antigravity-pro"}, aliceAuth, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch private account tier: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(t, srv, http.MethodPatch, "/api/v1/me/accounts/"+strconv.FormatInt(aliceSharedID, 10),
		map[string]string{"quota_tier": "antigravity-pro"}, aliceAuth, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch shared account tier: %d %s", rec.Code, rec.Body.String())
	}

	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil, aliceAuth, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get me accounts: %d %s", rec.Code, rec.Body.String())
	}
	meAccs := mustDecode[struct {
		Accounts []struct {
			ID                 int64  `json:"id"`
			QuotaTier          string `json:"quota_tier"`
			EffectiveQuotaTier string `json:"effective_quota_tier"`
			QuotaTierSource    string `json:"quota_tier_source"`
			ActiveShares       []struct {
				PoolID             string `json:"pool_id"`
				PoolQuotaTier      string `json:"pool_quota_tier"`
				PoolQuotaTierLabel string `json:"pool_quota_tier_label"`
			} `json:"active_shares"`
		} `json:"accounts"`
	}](t, rec)
	for _, a := range meAccs.Accounts {
		switch a.ID {
		case aliceSharedID:
			if a.EffectiveQuotaTier != "antigravity-ultra-20x" || a.QuotaTierSource != "pool" {
				t.Fatalf("shared account must follow pool tier, got %+v", a)
			}
			if len(a.ActiveShares) != 1 || a.ActiveShares[0].PoolQuotaTier != "antigravity-ultra-20x" {
				t.Fatalf("shared account active_shares missing pool tier: %+v", a.ActiveShares)
			}
		case alicePrivateID:
			if a.EffectiveQuotaTier != "antigravity-pro" || a.QuotaTierSource != "manual" {
				t.Fatalf("unshared account must use manual tier, got %+v", a)
			}
		}
	}

	// 个人周期页也应随拼车池使用 Ultra 20x。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/cycles", nil, aliceAuth, nil)
	meCycles := mustDecode[cycles.Result](t, rec)
	if len(meCycles.Cycles) != 1 || meCycles.Cycles[0].QuotaTier != "antigravity-ultra-20x" || meCycles.Cycles[0].QuotaTierSource != "pool" {
		t.Fatalf("personal cycle for shared account must follow pool tier, got %+v", meCycles.Cycles)
	}

	// 6. 双方停止 pool1 的共享后，Alice 可以把 accShared 共享给 pool2；未共享期间恢复手动档位 Pro。
	doReq(t, srv, http.MethodPost, "/api/v1/me/shares/"+strconv.FormatInt(share1ID, 10)+"/stop", nil, aliceAuth, nil)
	doReq(t, srv, http.MethodPost, "/api/v1/me/shares/"+strconv.FormatInt(bobShareID, 10)+"/stop", nil, bobAuth, nil)

	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/cycles", nil, aliceAuth, nil)
	meCyclesAfterStop := mustDecode[cycles.Result](t, rec)
	if len(meCyclesAfterStop.Cycles) != 1 || meCyclesAfterStop.Cycles[0].QuotaTier != "antigravity-pro" || meCyclesAfterStop.Cycles[0].QuotaTierSource != "manual" {
		t.Fatalf("after stopping share, personal cycle should revert to manual Pro tier, got %+v", meCyclesAfterStop.Cycles)
	}

	createTestShare(t, srv, aliceKey, pool2ID, aliceSharedID)
}

func TestSchemaMigrationV5ToV6BackfillsPoolProviderAndTierAndDropsQuotaGroups(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "tokshare.db")
	bakPath := dbPath + ".bak"

	db, err := sqlitedb.Open(dbPath)
	if err != nil {
		t.Fatalf("open v5 db: %v", err)
	}
	if err := sqlitedb.Migrate(db, migrations[:5], bakPath); err != nil {
		t.Fatalf("migrate to v5: %v", err)
	}

	// 写入模拟线上结构的 v5 数据：
	// - pol_merged: 有合并组 qg_1，组内账号手动设 Ultra 20x
	// - pol_single: 无合并组（共登单账号），账号手动设 Ultra 20x
	// - pol_empty: 已停用空池
	stmts := []string{
		`INSERT INTO users (id, key_hash, name, created_at) VALUES ('usr_1', 'h1', 'U1', 1000)`,
		`INSERT INTO pools (id, key_hash, owner_user_id, name, created_at) VALUES ('pol_merged', 'ph1', 'usr_1', '反重力1', 1000)`,
		`INSERT INTO pools (id, key_hash, owner_user_id, name, created_at) VALUES ('pol_single', 'ph2', 'usr_1', '反重力3', 1000)`,
		`INSERT INTO pools (id, key_hash, owner_user_id, name, created_at, disabled_at) VALUES ('pol_empty', 'ph3', 'usr_1', '空池', 1000, 2000)`,
		`INSERT INTO accounts (id, user_id, account_key, provider, kind, label, plan_tier, quota_tier, first_seen, last_seen)
		 VALUES (1, 'usr_1', 'login|google|a1@example.invalid|', 'google', 'login', 'a1@example.invalid', 'Pro', 'antigravity-ultra-20x', 1000, 2000)`,
		`INSERT INTO accounts (id, user_id, account_key, provider, kind, label, plan_tier, quota_tier, first_seen, last_seen)
		 VALUES (2, 'usr_1', 'login|google|a2@example.invalid|', 'google', 'login', 'a2@example.invalid', 'Google AI Ultra', 'antigravity-ultra-20x', 1000, 2000)`,
		`INSERT INTO shares (pool_id, user_id, account_id, created_at, valid_from, valid_to, start_resolved) VALUES ('pol_merged', 'usr_1', 1, 1000, 1000, NULL, 1)`,
		`INSERT INTO shares (pool_id, user_id, account_id, created_at, valid_from, valid_to, start_resolved) VALUES ('pol_single', 'usr_1', 2, 1000, 1000, NULL, 1)`,
		`INSERT INTO quota_groups (id, pool_id, provider, name, created_at) VALUES ('qg_1', 'pol_merged', 'google', '合并组', 1000)`,
		`INSERT INTO quota_group_accounts (group_id, account_key, valid_from, valid_to) VALUES ('qg_1', 'login|google|a1@example.invalid|', 0, NULL)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("seed v5 failed (%s): %v", s, err)
		}
	}

	// 执行全量迁移升到 v6。
	if err := sqlitedb.Migrate(db, migrations, bakPath); err != nil {
		t.Fatalf("migrate v5->v6: %v", err)
	}
	defer db.Close()

	checkPool := func(id, wantProv, wantTier string) {
		t.Helper()
		var prov, tier string
		if err := db.QueryRow(`SELECT provider, quota_tier FROM pools WHERE id = ?`, id).Scan(&prov, &tier); err != nil {
			t.Fatalf("query pool %s: %v", id, err)
		}
		if prov != wantProv || tier != wantTier {
			t.Fatalf("pool %s: got (%q, %q), want (%q, %q)", id, prov, tier, wantProv, wantTier)
		}
	}
	checkPool("pol_merged", "google", "antigravity-ultra-20x")
	checkPool("pol_single", "google", "antigravity-ultra-20x")
	checkPool("pol_empty", "", "")

	// 确认废弃表已移除。
	for _, tbl := range []string{"quota_groups", "quota_group_accounts", "cycles"} {
		var name string
		err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name)
		if err == nil {
			t.Fatalf("table %s should be dropped in v6", tbl)
		}
	}
}
