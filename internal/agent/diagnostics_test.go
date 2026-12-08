package agent

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"tokshare/internal/config"
	"tokshare/internal/protocol"
)

func TestHeartbeatCarriesCachedDiagnostics(t *testing.T) {
	srv := newFakeServer("SYNTHKEY1234")
	defer srv.Close()

	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "state.db"), filepath.Join(dir, "state.db.bak"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(now.UnixMilli())
	var calls atomic.Int32
	var fail atomic.Bool
	deps := Deps{
		AgentVersion: "v9.9.9",
		Diagnostics: func(_ context.Context, at time.Time) (*protocol.Diagnostics, error) {
			calls.Add(1)
			if fail.Load() {
				return nil, errors.New("synthetic failure")
			}
			return &protocol.Diagnostics{CollectedAt: at.UnixMilli(), AgentVersion: "v9.9.9"}, nil
		},
	}
	target := config.Target{Server: srv.URL(), Key: "SYNTHKEY1234"}
	ag, err := New(newTestConfig(target), store, deps, fastOptions(func() time.Time { return time.UnixMilli(clock.Load()) }))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	lastDiag := func() *protocol.Diagnostics {
		srv.mu.Lock()
		defer srv.mu.Unlock()
		return srv.lastHeartbeat.Diagnostics
	}

	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatal(err)
	}
	d := lastDiag()
	if d == nil || d.CollectedAt != now.UnixMilli() {
		t.Fatalf("heartbeat should carry diagnostics, got %+v", d)
	}

	// 间隔内复用缓存，不重复生成。
	clock.Add(time.Minute.Milliseconds())
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || lastDiag().CollectedAt != now.UnixMilli() {
		t.Fatalf("diagnostics should be cached within interval: calls=%d", calls.Load())
	}

	// 过期后重新生成；失败时沿用上一份，且下一次心跳不立即重试。
	fail.Store(true)
	clock.Add(DiagnosticsInterval.Milliseconds())
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatal(err)
	}
	if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 || lastDiag() == nil || lastDiag().CollectedAt != now.UnixMilli() {
		t.Fatalf("failed refresh should keep previous snapshot and back off: calls=%d", calls.Load())
	}
}
