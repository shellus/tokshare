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
	var gotCSRF string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCSRF = r.Header.Get("X-Codeium-Csrf-Token")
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
	if gotCSRF != "synth-csrf-token" {
		t.Fatalf("expected CSRF header, got %q", gotCSRF)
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
