package hook

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestJSONFieldPaths_NamesOnly(t *testing.T) {
	body := []byte(`{"userStatus":{"email":"secret@example.invalid","planStatus":{"planInfo":{"planName":"Pro"}}},"buckets":[{"id":"x","remaining":0.5}]}`)
	got := JSONFieldPaths(body, 4, 100)
	want := []string{
		"buckets", "buckets[].id", "buckets[].remaining",
		"userStatus", "userStatus.email", "userStatus.planStatus", "userStatus.planStatus.planInfo",
		"userStatus.planStatus.planInfo.planName",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	for _, p := range got {
		if strings.Contains(p, "secret") || strings.Contains(p, "Pro") {
			t.Fatalf("field paths must not contain values: %v", got)
		}
	}
	if JSONFieldPaths([]byte("not json"), 4, 10) != nil {
		t.Fatal("invalid JSON should yield nil")
	}
	if n := len(JSONFieldPaths(body, 4, 3)); n != 3 {
		t.Fatalf("maxFields not honoured: %d", n)
	}
}

func TestAppPluginRunner_WritesStatusAndDetectsBinaryReplace(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "RetrieveUserQuotaSummary") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"userStatus":{"email":"user@example.invalid","planInfo":{"planName":"Pro"}}}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	bin := filepath.Join(dir, "tokshare")
	if err := os.WriteFile(bin, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	statusPath := filepath.Join(dir, "plugin-status.json")
	env := map[string]string{
		"ANTIGRAVITY_LS_ADDRESS": srv.URL,
		"ANTIGRAVITY_CSRF_TOKEN": "csrf",
	}
	runner := NewAppPluginRunner(AppPluginOptions{
		Spool:       NewSpool(filepath.Join(dir, "spool")),
		StatusPath:  statusPath,
		Version:     "v9.9.9",
		WatchBinary: bin,
		Getenv:      func(k string) string { return env[k] },
	})
	if _, err := runner.PollOnce(context.Background()); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}

	st, err := ReadPluginStatus(statusPath)
	if err != nil || st == nil {
		t.Fatalf("status not written: %v", err)
	}
	if st.Version != "v9.9.9" || st.PID != os.Getpid() || st.Account != "user@example.invalid" || st.LastRecordAt == 0 {
		t.Fatalf("unexpected status %+v", st)
	}
	if len(st.Calls) != 2 || st.Calls[0].HTTPStatus != 404 || st.Calls[0].Error == "" || !st.Calls[1].Account {
		t.Fatalf("unexpected calls %+v", st.Calls)
	}

	if runner.BinaryReplaced() {
		t.Fatal("binary not yet replaced")
	}
	later := time.Now().Add(time.Minute)
	if err := os.WriteFile(bin, []byte("v2-longer"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(bin, later, later)
	if !runner.BinaryReplaced() {
		t.Fatal("replacement should be detected")
	}
	if err := runner.tick(context.Background()); !errors.Is(err, ErrBinaryReplaced) {
		t.Fatalf("tick should exit with ErrBinaryReplaced, got %v", err)
	}
	st, _ = ReadPluginStatus(statusPath)
	if st == nil || st.ExitReason != "binary_replaced" {
		t.Fatalf("exit reason not recorded: %+v", st)
	}

	// 替换过程中文件暂时不存在，不算替换。
	_ = os.Remove(bin)
	if runner.BinaryReplaced() {
		t.Fatal("missing binary must not count as replaced")
	}
}
