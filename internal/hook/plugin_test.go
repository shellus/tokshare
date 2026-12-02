package hook

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tokshare/internal/collect"
	"tokshare/internal/model"
)

func TestAppPluginRunner_PollOnceAndSpool(t *testing.T) {
	var gotCodeiumCSRF, gotAgyCSRF string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCodeiumCSRF = r.Header.Get("X-Codeium-Csrf-Token")
		gotAgyCSRF = r.Header.Get("X-Antigravity-Csrf-Token")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case lsEndpointQuotaSummary:
			_, _ = w.Write([]byte(`{
				"groups": [
					{"bucketId": "gemini-5h", "window": "5h", "remainingFraction": 0.4, "resetTime": "2026-12-01T15:00:00Z"},
					{"bucketId": "gemini-weekly", "window": "weekly", "remainingFraction": 0.75, "resetTime": "2026-12-07T00:00:00Z"}
				]
			}`))
		case lsEndpointUserStatus:
			_, _ = w.Write([]byte(`{
				"userStatus": {
					"email": "app-user@example.invalid",
					"planInfo": {"planName": "pro"}
				}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	sp := NewSpool(t.TempDir())
	envMap := map[string]string{
		"ANTIGRAVITY_LS_ADDRESS": strings.TrimPrefix(srv.URL, "http://"),
		"ANTIGRAVITY_CSRF_TOKEN": "synth-csrf-token",
	}
	runner := NewAppPluginRunner(AppPluginOptions{
		Spool:  sp,
		Getenv: func(k string) string { return envMap[k] },
	})

	rec, err := runner.PollOnce(context.Background())
	if err != nil {
		t.Fatalf("PollOnce failed: %v", err)
	}
	if gotCodeiumCSRF != "synth-csrf-token" || gotAgyCSRF != "synth-csrf-token" {
		t.Fatalf("expected both CSRF headers, got codeium=%q agy=%q", gotCodeiumCSRF, gotAgyCSRF)
	}
	if rec == nil || rec.Account == nil || rec.Account.Label != "app-user@example.invalid" {
		t.Fatalf("unexpected account: %+v", rec)
	}
	if len(rec.Observations) != 2 {
		t.Fatalf("expected 2 observations, got %d", len(rec.Observations))
	}

	var drained collect.Batch
	if err := sp.Drain(func(b collect.Batch) error {
		drained = b
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(drained.Observations) != 2 || drained.Observations[0].Obs.Client != model.ClientAntigravityApp {
		t.Fatalf("unexpected drained observations: %+v", drained.Observations)
	}
	if drained.Observations[0].Obs.AccountRef != rec.Account.Key {
		t.Fatalf("observation should inherit email account from GetUserStatus, got %q", drained.Observations[0].Obs.AccountRef)
	}
	if len(drained.Sessions) != 0 {
		t.Fatalf("plugin record without session_id must not emit Sessions, got %+v", drained.Sessions)
	}
	if len(drained.Accounts) != 1 || drained.Accounts[0].Client != model.ClientAntigravityApp || drained.Accounts[0].Account.Key != rec.Account.Key {
		t.Fatalf("plugin record without session_id must emit ClientAccount, got %+v", drained.Accounts)
	}
}

func TestAppPluginRunner_AccountOnlyNoObservationsAndTLSFallback(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Antigravity-Csrf-Token") != "synth-tls-csrf" {
			http.Error(w, "missing csrf", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == lsEndpointUserStatus {
			_, _ = w.Write([]byte(`{
				"userStatus": {
					"email": "tls-app@example.invalid",
					"planStatus": {"planInfo": {"planName": "Ultra"}}
				}
			}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	sp := NewSpool(t.TempDir())
	envMap := map[string]string{
		// 无 scheme，验证先尝试 HTTP 失败后自动回退自签名 HTTPS。
		"ANTIGRAVITY_LS_ADDRESS": strings.TrimPrefix(srv.URL, "https://"),
		"ANTIGRAVITY_CSRF_TOKEN": "synth-tls-csrf",
	}
	runner := NewAppPluginRunner(AppPluginOptions{
		Spool:  sp,
		Getenv: func(k string) string { return envMap[k] },
	})

	rec, err := runner.PollOnce(context.Background())
	if err != nil || rec == nil {
		t.Fatalf("PollOnce TLS fallback failed: rec=%+v err=%v", rec, err)
	}
	if rec.Account == nil || rec.Account.Key != "login|google|tls-app@example.invalid|" || rec.Account.PlanTier != "Ultra" {
		t.Fatalf("unexpected account: %+v", rec.Account)
	}
	if len(rec.Observations) != 0 {
		t.Fatalf("expected 0 observations when quota summary is 404, got %d", len(rec.Observations))
	}

	var drained collect.Batch
	if err := sp.Drain(func(b collect.Batch) error {
		drained = b
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(drained.Observations) != 0 || len(drained.Sessions) != 0 {
		t.Fatalf("expected only ClientAccount, got obs=%d sessions=%d", len(drained.Observations), len(drained.Sessions))
	}
	if len(drained.Accounts) != 1 || drained.Accounts[0].Client != model.ClientAntigravityApp || drained.Accounts[0].Account.Key != rec.Account.Key {
		t.Fatalf("unexpected drained accounts: %+v", drained.Accounts)
	}
}

func TestAppPluginRunner_RejectsNonLoopback(t *testing.T) {
	runner := NewAppPluginRunner(AppPluginOptions{
		Getenv: func(k string) string {
			if k == "ANTIGRAVITY_LS_ADDRESS" {
				return "https://example.invalid:8443"
			}
			if k == "ANTIGRAVITY_CSRF_TOKEN" {
				return "synth-csrf"
			}
			return ""
		},
	})
	if _, err := runner.PollOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "环回") {
		t.Fatalf("non-loopback address must be rejected, got err=%v", err)
	}
}
