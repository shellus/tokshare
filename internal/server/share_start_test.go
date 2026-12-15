package server

import (
	"net/http"
	"testing"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

func createTestShare(t *testing.T, srv *Server, userKey, poolID string, accID int64) (int64, int64, bool) {
	t.Helper()
	rec := doReq(t, srv, http.MethodPost, "/api/v1/me/shares", map[string]any{
		"pool_id":    poolID,
		"account_id": accID,
	}, map[string]string{"Authorization": "Bearer " + userKey}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create share failed: %d %s", rec.Code, rec.Body.String())
	}
	resp := mustDecode[struct {
		ID            int64 `json:"id"`
		ValidFrom     int64 `json:"valid_from"`
		StartResolved bool  `json:"start_resolved"`
	}](t, rec)
	return resp.ID, resp.ValidFrom, resp.StartResolved
}

func getTestAccountID(t *testing.T, srv *Server, userKey, accKey string) int64 {
	t.Helper()
	rec := doReq(t, srv, http.MethodGet, "/api/v1/me/accounts", nil,
		map[string]string{"Authorization": "Bearer " + userKey}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get accounts failed: %d %s", rec.Code, rec.Body.String())
	}
	resp := mustDecode[struct {
		Accounts []struct {
			ID  int64  `json:"id"`
			Key string `json:"key"`
		} `json:"accounts"`
	}](t, rec)
	for _, a := range resp.Accounts {
		if a.Key == accKey {
			return a.ID
		}
	}
	t.Fatalf("account %q not found", accKey)
	return 0
}

func joinPoolByBearer(t *testing.T, srv *Server, userKey, poolKey, nickname string) {
	t.Helper()
	rec := doReq(t, srv, http.MethodPost, "/api/v1/me/pools", map[string]string{
		"pool_key": poolKey,
		"nickname": nickname,
	}, map[string]string{"Authorization": "Bearer " + userKey}, nil)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("join pool failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestGroupShareStartAlignedOnMergeAndPeerObs(t *testing.T) {
	srv, clk := newTestServer(t)

	_, u1Key := createUserHelper(t, srv, "owner", "198.51.100.1")
	_, u2Key := createUserHelper(t, srv, "member", "198.51.100.2")
	poolID, poolKey := createPoolHelper(t, srv, u1Key, "家庭拼车池", "Owner", "198.51.100.3")
	joinPoolByBearer(t, srv, u2Key, poolKey, "Member")

	accA := model.LoginAccount(model.ProviderGoogle, "family-owner@example.invalid", "")
	accB := model.LoginAccount(model.ProviderGoogle, "family-member@example.invalid", "")

	now := clk.Now()
	cycleStart := now.Add(-3 * 24 * time.Hour).UnixMilli()
	resetAt := cycleStart + 7*24*time.Hour.Milliseconds()

	// 1. u1 上报 accA 的有效 7d 观测并共享到池。
	ingestHelper(t, srv, u1Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now.UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "host-a"},
		Accounts:  []model.Account{accA},
		Observations: []model.Observation{{
			AccountRef:   accA.Key,
			QuotaPool:    "gemini-weekly",
			UsedFraction: 0.25,
			ResetAt:      resetAt,
			WindowMin:    7 * 24 * 60,
			ObservedAt:   now.UnixMilli(),
			Client:       model.ClientAntigravityCLI,
		}},
	})
	accAID := getTestAccountID(t, srv, u1Key, accA.Key)
	_, vfA, resA := createTestShare(t, srv, u1Key, poolID, accAID)
	if !resA || vfA != cycleStart {
		t.Fatalf("owner share expected valid_from=%d resolved=true, got %d %v", cycleStart, vfA, resA)
	}

	// 2. u2 上报 accB（家庭组成员，无 7d 观测）在共享前（cycleStart + 1d）的一条事件并共享到池。
	evBeforeShare := cycleStart + 24*time.Hour.Milliseconds()
	ingestHelper(t, srv, u2Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now.UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h2", Hostname: "host-b"},
		Accounts:  []model.Account{accB},
		Events: []model.Event{{
			EventID:       "ev_before_share",
			TS:            evBeforeShare,
			Client:        model.ClientAntigravityApp,
			ParserVersion: 1,
			AccountRef:    accB.Key,
			Confidence:    model.ConfidenceExact,
			Model:         "gemini-4-neon",
			Tokens:        model.Tokens{Input: 10000, Output: 2000},
		}},
	})
	accBID := getTestAccountID(t, srv, u2Key, accB.Key)
	_, vfB, resB := createTestShare(t, srv, u2Key, poolID, accBID)
	if resB || vfB != now.UnixMilli() {
		t.Fatalf("member share without own 7d obs should stay pending at now=%d, got %d %v", now.UnixMilli(), vfB, resB)
	}

	// 3. 管理员 1 小时后把 accA 和 accB 合并进同一额度组 -> accB 的待定共享应自动前移到 cycleStart！
	clk.Advance(time.Hour)
	rec := doReq(t, srv, http.MethodPost, "/api/v1/pools/"+poolID+"/admin/quota-groups/merge", map[string]any{
		"name":         "家庭组",
		"account_keys": []string{accA.Key, accB.Key},
	}, map[string]string{"Authorization": "Bearer " + u1Key}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("merge failed: %d %s", rec.Code, rec.Body.String())
	}

	// 核对共享记录已前移并 resolved=true，且共享前的事件在池总览中可见。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/shares", nil,
		map[string]string{"Authorization": "Bearer " + u1Key}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get pool shares failed: %d %s", rec.Code, rec.Body.String())
	}
	sharesResp := mustDecode[struct {
		Shares []struct {
			AccountKey    string `json:"account_key"`
			ValidFrom     int64  `json:"valid_from"`
			StartResolved bool   `json:"start_resolved"`
		} `json:"shares"`
	}](t, rec)
	foundB := false
	for _, s := range sharesResp.Shares {
		if s.AccountKey == accB.Key {
			foundB = true
			if s.ValidFrom != cycleStart || !s.StartResolved {
				t.Fatalf("member share after merge expected valid_from=%d resolved=true, got %d %v", cycleStart, s.ValidFrom, s.StartResolved)
			}
		}
	}
	if !foundB {
		t.Fatalf("member share not found in pool shares")
	}

	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/events", nil,
		map[string]string{"Authorization": "Bearer " + u1Key}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("get pool events failed: %d %s", rec.Code, rec.Body.String())
	}
	evResp := mustDecode[struct {
		Total int64 `json:"total"`
	}](t, rec)
	if evResp.Total != 1 {
		t.Fatalf("expected pre-share event within 7d cycle to be included after group merge, got total=%d", evResp.Total)
	}
}

func TestShareStartAlignedImmediatelyForSameAccountKeyAndPeerIngest(t *testing.T) {
	srv, clk := newTestServer(t)

	_, u1Key := createUserHelper(t, srv, "user1", "198.51.100.11")
	_, u2Key := createUserHelper(t, srv, "user2", "198.51.100.12")
	_, u3Key := createUserHelper(t, srv, "user3", "198.51.100.13")
	poolID, poolKey := createPoolHelper(t, srv, u1Key, "共享池", "U1", "198.51.100.14")
	joinPoolByBearer(t, srv, u2Key, poolKey, "U2")
	joinPoolByBearer(t, srv, u3Key, poolKey, "U3")

	// 场景 A：u1 和 u2 共享同一 account_key；u1 有 7d 观测，u2 无 7d 观测 -> u2 创建共享时应立即对齐到周期起点。
	sharedAcc := model.LoginAccount(model.ProviderGoogle, "shared-acc@example.invalid", "")
	now := clk.Now()
	cycleStart := now.Add(-2 * 24 * time.Hour).UnixMilli()
	resetAt := cycleStart + 7*24*time.Hour.Milliseconds()

	ingestHelper(t, srv, u1Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now.UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "host1"},
		Accounts:  []model.Account{sharedAcc},
		Observations: []model.Observation{{
			AccountRef:   sharedAcc.Key,
			QuotaPool:    "gemini-weekly",
			UsedFraction: 0.4,
			ResetAt:      resetAt,
			WindowMin:    7 * 24 * 60,
			ObservedAt:   now.UnixMilli(),
			Client:       model.ClientAntigravityCLI,
		}},
	})
	acc1ID := getTestAccountID(t, srv, u1Key, sharedAcc.Key)
	createTestShare(t, srv, u1Key, poolID, acc1ID)

	ingestHelper(t, srv, u2Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now.UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h2", Hostname: "host2"},
		Accounts:  []model.Account{sharedAcc},
	})
	acc2ID := getTestAccountID(t, srv, u2Key, sharedAcc.Key)
	_, vf2, res2 := createTestShare(t, srv, u2Key, poolID, acc2ID)
	if !res2 || vf2 != cycleStart {
		t.Fatalf("second user sharing same account_key expected valid_from=%d resolved=true, got %d %v", cycleStart, vf2, res2)
	}

	// 场景 B：u1 和 u3 先共享（均无 7d 观测）并合并进新组，随后 2 小时内 u1 收到 7d 观测 -> 两人共享同时前移！
	accX := model.LoginAccount(model.ProviderGoogle, "group-x@example.invalid", "")
	accY := model.LoginAccount(model.ProviderGoogle, "group-y@example.invalid", "")
	ingestHelper(t, srv, u1Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now.UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "host1"},
		Accounts:  []model.Account{accX},
	})
	ingestHelper(t, srv, u3Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now.UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h3", Hostname: "host3"},
		Accounts:  []model.Account{accY},
	})
	accXID := getTestAccountID(t, srv, u1Key, accX.Key)
	accYID := getTestAccountID(t, srv, u3Key, accY.Key)
	_, vfX, resX := createTestShare(t, srv, u1Key, poolID, accXID)
	_, vfY, resY := createTestShare(t, srv, u3Key, poolID, accYID)
	if resX || resY || vfX != now.UnixMilli() || vfY != now.UnixMilli() {
		t.Fatalf("expected both pending initially, got X=(%d,%v) Y=(%d,%v)", vfX, resX, vfY, resY)
	}
	rec := doReq(t, srv, http.MethodPost, "/api/v1/pools/"+poolID+"/admin/quota-groups/merge", map[string]any{
		"name":         "待定组",
		"account_keys": []string{accX.Key, accY.Key},
	}, map[string]string{"Authorization": "Bearer " + u1Key}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("merge pending group failed: %d %s", rec.Code, rec.Body.String())
	}

	clk.Advance(2 * time.Hour)
	now2 := clk.Now()
	cycleStartXY := now2.Add(-4 * 24 * time.Hour).UnixMilli()
	resetAtXY := cycleStartXY + 7*24*time.Hour.Milliseconds()
	ingestHelper(t, srv, u1Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now2.UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "host1"},
		Accounts:  []model.Account{accX},
		Observations: []model.Observation{{
			AccountRef:   accX.Key,
			QuotaPool:    "gemini-weekly",
			UsedFraction: 0.3,
			ResetAt:      resetAtXY,
			WindowMin:    7 * 24 * 60,
			ObservedAt:   now2.UnixMilli(),
			Client:       model.ClientAntigravityCLI,
		}},
	})

	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/shares", nil,
		map[string]string{"Authorization": "Bearer " + u1Key}, nil)
	sharesResp := mustDecode[struct {
		Shares []struct {
			AccountKey    string `json:"account_key"`
			ValidFrom     int64  `json:"valid_from"`
			StartResolved bool   `json:"start_resolved"`
		} `json:"shares"`
	}](t, rec)
	for _, s := range sharesResp.Shares {
		if s.AccountKey == accX.Key || s.AccountKey == accY.Key {
			if s.ValidFrom != cycleStartXY || !s.StartResolved {
				t.Fatalf("share for %s expected valid_from=%d resolved=true, got %d %v", s.AccountKey, cycleStartXY, s.ValidFrom, s.StartResolved)
			}
		}
	}
}

func TestGroupShareStartRespectsIsolationAnd24hWindow(t *testing.T) {
	srv, clk := newTestServer(t)

	_, u1Key := createUserHelper(t, srv, "owner", "198.51.100.21")
	u2ID, u2Key := createUserHelper(t, srv, "member", "198.51.100.22")
	poolID, poolKey := createPoolHelper(t, srv, u1Key, "隔离池", "Owner", "198.51.100.23")
	joinPoolByBearer(t, srv, u2Key, poolKey, "Member")

	sharedAcc := model.LoginAccount(model.ProviderGoogle, "isolated-acc@example.invalid", "")
	now := clk.Now()
	cycleStart := now.Add(-3 * 24 * time.Hour).UnixMilli()
	resetAt := cycleStart + 7*24*time.Hour.Milliseconds()

	// u1 有 7d 观测，但尚未共享到 pool -> u2 共享同一 account_key 时不得读取 u1 未共享的观测！
	ingestHelper(t, srv, u1Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now.UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "host1"},
		Accounts:  []model.Account{sharedAcc},
		Observations: []model.Observation{{
			AccountRef:   sharedAcc.Key,
			QuotaPool:    "gemini-weekly",
			UsedFraction: 0.5,
			ResetAt:      resetAt,
			WindowMin:    7 * 24 * 60,
			ObservedAt:   now.UnixMilli(),
			Client:       model.ClientAntigravityCLI,
		}},
	})
	ingestHelper(t, srv, u2Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now.UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h2", Hostname: "host2"},
		Accounts:  []model.Account{sharedAcc},
	})
	acc2ID := getTestAccountID(t, srv, u2Key, sharedAcc.Key)
	tShare2 := now.UnixMilli()
	_, vf2, res2 := createTestShare(t, srv, u2Key, poolID, acc2ID)
	if res2 || vf2 != tShare2 {
		t.Fatalf("unshared peer obs must NOT resolve share start; got valid_from=%d resolved=%v", vf2, res2)
	}

	// 超过 24 小时后，即使 u1 共享并上报新 7d 观测，u2 的共享起点也不得前移。
	clk.Advance(25 * time.Hour)
	now2 := clk.Now()
	acc1ID := getTestAccountID(t, srv, u1Key, sharedAcc.Key)
	createTestShare(t, srv, u1Key, poolID, acc1ID)

	ingestHelper(t, srv, u1Key, protocol.IngestRequest{
		Protocol:  protocol.Version,
		SentAt:    now2.UnixMilli(),
		Heartbeat: protocol.Heartbeat{HostID: "h1", Hostname: "host1"},
		Accounts:  []model.Account{sharedAcc},
		Observations: []model.Observation{{
			AccountRef:   sharedAcc.Key,
			QuotaPool:    "gemini-weekly",
			UsedFraction: 0.6,
			ResetAt:      resetAt,
			WindowMin:    7 * 24 * 60,
			ObservedAt:   now2.UnixMilli(),
			Client:       model.ClientAntigravityCLI,
		}},
	})

	rec := doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/shares", nil,
		map[string]string{"Authorization": "Bearer " + u1Key}, nil)
	sharesResp := mustDecode[struct {
		Shares []struct {
			UserID        string `json:"user_id"`
			ValidFrom     int64  `json:"valid_from"`
			StartResolved bool   `json:"start_resolved"`
		} `json:"shares"`
	}](t, rec)
	for _, s := range sharesResp.Shares {
		if s.UserID == u2ID {
			if s.ValidFrom != tShare2 || !s.StartResolved {
				t.Fatalf("after 24h window share must stay at %d and resolved=true, got %d %v", tShare2, s.ValidFrom, s.StartResolved)
			}
		}
	}
}
