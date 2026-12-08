package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"tokshare/internal/protocol"
)

func TestHeartbeatDiagnosticsVisibility(t *testing.T) {
	srv, clk := newTestServer(t)
	_, ownerKey := createUserHelper(t, srv, "Owner", "198.51.100.1")
	_, memberKey := createUserHelper(t, srv, "Member", "198.51.100.2")
	poolID, poolKey := createPoolHelper(t, srv, ownerKey, "DiagPool", "Owner", "198.51.100.1")
	memberAuth := map[string]string{"Authorization": "Bearer " + memberKey}
	ownerAuth := map[string]string{"Authorization": "Bearer " + ownerKey}

	rec := doReq(t, srv, http.MethodPost, "/api/v1/me/pools", map[string]string{"pool_key": poolKey, "nickname": "M"}, memberAuth, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("join pool failed: %d %s", rec.Code, rec.Body.String())
	}

	diag := &protocol.Diagnostics{
		CollectedAt:  clk.Now().UnixMilli(),
		AgentVersion: "v0.2.0",
		Plugin: &protocol.PluginStatus{Version: "v0.1.3", Calls: []protocol.PluginCall{
			{Endpoint: "GetUserStatus", HTTPStatus: 200, Fields: []string{"userStatus"}},
		}},
		Findings: []protocol.Finding{{Code: "app_plugin_outdated", Level: "warn", Message: "marker-finding"}},
	}
	ingest := func(d *protocol.Diagnostics) {
		t.Helper()
		rec := doReq(t, srv, http.MethodPost, "/api/v1/ingest", protocol.IngestRequest{
			Protocol: protocol.Version,
			SentAt:   clk.Now().UnixMilli(),
			Heartbeat: protocol.Heartbeat{
				HostID: "member-host", Hostname: "member-laptop", OS: "darwin", AgentVersion: "v0.2.0",
				Diagnostics: d,
			},
		}, memberAuth, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("ingest failed: %d %s", rec.Code, rec.Body.String())
		}
	}
	ingest(diag)

	// 本人可见。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/hosts", nil, memberAuth, nil)
	var me struct {
		Hosts []struct {
			HostID        string                `json:"host_id"`
			Diagnostics   *protocol.Diagnostics `json:"diagnostics"`
			DiagnosticsAt int64                 `json:"diagnostics_at"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil || len(me.Hosts) != 1 {
		t.Fatalf("me hosts: %d %s", rec.Code, rec.Body.String())
	}
	if me.Hosts[0].Diagnostics == nil || me.Hosts[0].Diagnostics.Plugin.Version != "v0.1.3" || me.Hosts[0].DiagnosticsAt == 0 {
		t.Fatalf("owner should see diagnostics: %+v", me.Hosts[0])
	}

	// 拼车池所有者经池接口看不到诊断。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/pools/"+poolID+"/hosts", nil, ownerAuth, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("pool hosts: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "marker-finding") || strings.Contains(rec.Body.String(), "diagnostics") {
		t.Fatalf("pool hosts must not expose diagnostics: %s", rec.Body.String())
	}

	// 站点管理员可见全站主机诊断；未登录站点管理返回 401。
	rec = doReq(t, srv, http.MethodGet, "/api/v1/site-admin/hosts", nil, nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("site-admin hosts without session should be 401, got %d", rec.Code)
	}
	login := doReq(t, srv, http.MethodPost, "/api/v1/site-admin/session", map[string]string{"password": "admin-pass-123"}, nil, nil)
	rec = doReq(t, srv, http.MethodGet, "/api/v1/site-admin/hosts", nil, nil, login.Result().Cookies())
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "marker-finding") || !strings.Contains(rec.Body.String(), "member-laptop") {
		t.Fatalf("site admin should see diagnostics: %d %s", rec.Code, rec.Body.String())
	}

	// 不带诊断的心跳保留上一份快照；超限快照被丢弃但心跳照常成功。
	ingest(nil)
	big := *diag
	big.Findings = []protocol.Finding{{Code: "x", Message: strings.Repeat("长", protocol.MaxDiagnosticsBytes)}}
	ingest(&big)
	rec = doReq(t, srv, http.MethodGet, "/api/v1/me/hosts", nil, memberAuth, nil)
	if !strings.Contains(rec.Body.String(), "marker-finding") {
		t.Fatalf("previous diagnostics should be kept: %s", rec.Body.String())
	}
}
