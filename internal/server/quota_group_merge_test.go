package server

import (
	"net/http"
	"testing"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
	"tokshare/internal/server/poolread"
)

func TestMergeQuotaGroupReusesExistingAndCleansEmpty(t *testing.T) {
	srv, clk := newTestServer(t)

	_, ownerKey := createUserHelper(t, srv, "owner", "198.51.100.31")
	poolID, _ := createPoolHelper(t, srv, ownerKey, "合并测试池", "Owner", "198.51.100.32")

	accA := model.LoginAccount(model.ProviderGoogle, "acc-a@example.invalid", "")
	accB := model.LoginAccount(model.ProviderGoogle, "acc-b@example.invalid", "")
	accC := model.LoginAccount(model.ProviderGoogle, "acc-c@example.invalid", "")
	accD := model.LoginAccount(model.ProviderGoogle, "acc-d@example.invalid", "")

	now := clk.Now()
	ingestHelper(t, srv, ownerKey, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now.UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "host1"},
		Accounts:  []model.Account{accA, accB, accC, accD},
	})
	for _, a := range []model.Account{accA, accB, accC, accD} {
		id := getTestAccountID(t, srv, ownerKey, a.Key)
		createTestShare(t, srv, ownerKey, poolID, id)
	}

	getCustomGroups := func() []poolread.QuotaGroup {
		rec := doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/quota-groups", nil,
			map[string]string{"Authorization": "Bearer " + ownerKey}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("get quota groups failed: %d %s", rec.Code, rec.Body.String())
		}
		resp := mustDecode[struct {
			QuotaGroups []poolread.QuotaGroup `json:"quota_groups"`
		}](t, rec)
		var out []poolread.QuotaGroup
		for _, g := range resp.QuotaGroups {
			if !g.IsDefault {
				out = append(out, g)
			}
		}
		return out
	}

	// 1. 创建初始组 {A, B}
	rec := doReq(t, srv, http.MethodPost, "/api/v1/pools/"+poolID+"/admin/quota-groups/merge", map[string]any{
		"name":         "家庭组 1",
		"account_keys": []string{accA.Key, accB.Key},
	}, map[string]string{"Authorization": "Bearer " + ownerKey}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("initial merge failed: %d %s", rec.Code, rec.Body.String())
	}
	g1 := mustDecode[poolread.QuotaGroup](t, rec)

	// 2. 往已有组追加 C（effective_at = 0）：应复用原组 ID，且不留下空组。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools/"+poolID+"/admin/quota-groups/merge", map[string]any{
		"name":         "家庭组 1",
		"account_keys": []string{accA.Key, accB.Key, accC.Key},
	}, map[string]string{"Authorization": "Bearer " + ownerKey}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("append merge failed: %d %s", rec.Code, rec.Body.String())
	}
	g1After := mustDecode[poolread.QuotaGroup](t, rec)
	if g1After.ID != g1.ID {
		t.Fatalf("expected append to reuse group ID %s, got %s", g1.ID, g1After.ID)
	}
	custom := getCustomGroups()
	if len(custom) != 1 || len(custom[0].Accounts) != 3 {
		t.Fatalf("expected 1 custom group with 3 accounts, got %+v", custom)
	}

	// 3. 带 effective_at > 0 追加 D：应复用原组 ID，A/B/C 保持 valid_from=0，D 的 valid_from=effAt。
	clk.Advance(time.Hour)
	effAt := clk.Now().UnixMilli()
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools/"+poolID+"/admin/quota-groups/merge", map[string]any{
		"name":         "家庭组 1（扩编）",
		"account_keys": []string{accA.Key, accB.Key, accC.Key, accD.Key},
		"effective_at": effAt,
	}, map[string]string{"Authorization": "Bearer " + ownerKey}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("append with effective_at failed: %d %s", rec.Code, rec.Body.String())
	}
	g1Eff := mustDecode[poolread.QuotaGroup](t, rec)
	if g1Eff.ID != g1.ID || g1Eff.Name != "家庭组 1（扩编）" {
		t.Fatalf("expected reused group %s with updated name, got %+v", g1.ID, g1Eff)
	}
	vfByAcc := map[string]int64{}
	for _, a := range g1Eff.Accounts {
		vfByAcc[a.AccountKey] = a.ValidFrom
	}
	if vfByAcc[accA.Key] != 0 || vfByAcc[accB.Key] != 0 || vfByAcc[accC.Key] != 0 || vfByAcc[accD.Key] != effAt {
		t.Fatalf("unexpected valid_from after append with effective_at: %+v", vfByAcc)
	}

	// 4. 从 4 人组里拆出 {C, D} 组建新组 -> 原组仍剩 {A, B}，新组为 {C, D}；再将两组全员合并回一组 -> 空组自动删除。
	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools/"+poolID+"/admin/quota-groups/merge", map[string]any{
		"name":         "家庭组 2",
		"account_keys": []string{accC.Key, accD.Key},
	}, map[string]string{"Authorization": "Bearer " + ownerKey}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("split-into-new-group merge failed: %d %s", rec.Code, rec.Body.String())
	}
	g2 := mustDecode[poolread.QuotaGroup](t, rec)
	if g2.ID == g1.ID {
		t.Fatalf("partial subset merge should create a new group, not reuse %s", g1.ID)
	}
	custom = getCustomGroups()
	if len(custom) != 2 {
		t.Fatalf("expected 2 custom groups, got %d", len(custom))
	}

	rec = doReq(t, srv, http.MethodPost, "/api/v1/pools/"+poolID+"/admin/quota-groups/merge", map[string]any{
		"name":         "家庭组 2",
		"account_keys": []string{accA.Key, accB.Key, accC.Key, accD.Key},
	}, map[string]string{"Authorization": "Bearer " + ownerKey}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("re-merge two groups failed: %d %s", rec.Code, rec.Body.String())
	}
	gMerged := mustDecode[poolread.QuotaGroup](t, rec)
	if gMerged.ID != g2.ID {
		t.Fatalf("expected matching-name group %s to be reused, got %s", g2.ID, gMerged.ID)
	}
	custom = getCustomGroups()
	if len(custom) != 1 || custom[0].ID != g2.ID || len(custom[0].Accounts) != 4 {
		t.Fatalf("expected empty absorbed group deleted and 1 group with 4 accounts remaining, got %+v", custom)
	}
}
