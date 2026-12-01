package antigravity

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tokshare/internal/collect"
	"tokshare/internal/model"
)

// 编译期契约检查
var (
	_ collect.Collector     = (*Collector)(nil)
	_ collect.AccountSource = (*CLIAccountSource)(nil)
	_ collect.AccountSource = (*AppAccountSource)(nil)
	_ collect.SwitchLog     = (*CLISwitchLog)(nil)
)

func TestCollectorFixturesDupStepCheckpointAndNoModel(t *testing.T) {
	ctx := context.Background()
	c := NewCLICollector("testdata")

	srcs, err := c.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 只发现 transcript.jsonl，绝不读取 transcript_full.jsonl
	if len(srcs) != 2 {
		t.Fatalf("want 2 transcript.jsonl sources, got %d: %+v", len(srcs), srcs)
	}
	for _, s := range srcs {
		if filepath.Base(s.Path) != "transcript.jsonl" {
			t.Fatalf("unexpected source %s", s.Path)
		}
	}

	events := make(map[string]collect.RawEvent)
	var parseErrs int
	for _, src := range srcs {
		if err := c.Read(ctx, src, collect.Cursor{}, func(b collect.Batch) error {
			parseErrs += b.ParseErrors
			for _, ev := range b.Events {
				events[ev.Event.EventID] = ev
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}

	if parseErrs != 1 {
		t.Fatalf("want 1 parse error, got %d", parseErrs)
	}
	if len(events) != 4 {
		t.Fatalf("want 4 unique events, got %d", len(events))
	}

	// 1. 重复 step_index=1 必须取后出现的值（in=2267, cache=50776, out=1160）
	e1 := events["antigravity-cli:sess-synth-01:1"]
	if e1.Event.Input != 2267 || e1.Event.CacheRead != 50776 || e1.Event.Output != 1160 || e1.Event.Reasoning != 0 {
		t.Fatalf("dup step should take later value, got %+v", e1.Event.Tokens)
	}
	if e1.Event.Model != "gemini-4-neon-high" || e1.Event.ModelInferred {
		t.Fatalf("unexpected model: %q inferred=%v", e1.Event.Model, e1.Event.ModelInferred)
	}
	// SessionStart 取最早的 USER_INPUT 时间
	wantStart, _ := time.Parse(time.RFC3339, "2026-12-01T01:00:00Z")
	if e1.SessionStart != wantStart.UnixMilli() {
		t.Fatalf("session start=%d want=%d", e1.SessionStart, wantStart.UnixMilli())
	}

	// 2. CHECKPOINT 归入同会话最近的模型并标记 ModelInferred=true
	e2 := events["antigravity-cli:sess-synth-01:2"]
	if e2.Event.Model != "gemini-4-neon-high" || !e2.Event.ModelInferred {
		t.Fatalf("checkpoint should infer last model, got model=%q inferred=%v", e2.Event.Model, e2.Event.ModelInferred)
	}

	// 3. 整会话无模型时留空且不标记 ModelInferred
	eNoModel := events["antigravity-cli:sess-synth-nomodel:1"]
	if eNoModel.Event.Model != "" || eNoModel.Event.ModelInferred || eNoModel.Event.Output != 44 {
		t.Fatalf("no-model session unexpected: %+v", eNoModel.Event)
	}

	// 4. App 采集器共享解析，但 Client 与 EventID 前缀为 antigravity-app
	app := NewAppCollector("testdata")
	var appIDs []string
	appSrcs, err := app.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range appSrcs {
		_ = app.Read(ctx, src, collect.Cursor{}, func(b collect.Batch) error {
			for _, ev := range b.Events {
				if ev.Event.Client != model.ClientAntigravityApp {
					t.Fatalf("want antigravity-app client, got %s", ev.Event.Client)
				}
				appIDs = append(appIDs, ev.Event.EventID)
			}
			return nil
		})
	}
	if len(appIDs) != 4 {
		t.Fatalf("app want 4 events, got %d", len(appIDs))
	}
}

func TestIncrementalPartialLineAndTruncateReplace(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	tp := filepath.Join(root, "brain", "sess-inc", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(tp), 0o700); err != nil {
		t.Fatal(err)
	}

	line1 := `{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-01T01:00:00Z","model":"gemini-4-neon-high","input_tokens":10,"cache_read_tokens":20,"output_tokens":5}` + "\n"
	partial := `{"step_index":2,"type":"CHECKPOINT","created_at":"2026-12-01T01:00:05Z","input_tokens":30,"cache_read_tokens":40`
	if err := os.WriteFile(tp, []byte(line1+partial), 0o600); err != nil {
		t.Fatal(err)
	}

	c := NewCLICollector(root)
	srcs, _ := c.Discover(ctx)
	var cur collect.Cursor
	var got []collect.RawEvent
	if err := c.Read(ctx, srcs[0], cur, func(b collect.Batch) error {
		got = append(got, b.Events...)
		cur = b.Cursor
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || cur.Offset != int64(len(line1)) {
		t.Fatalf("partial line should wait: got=%d off=%d", len(got), cur.Offset)
	}

	// 补完第 2 行（CHECKPOINT 应从游标 State 延续 LastModel）
	f, _ := os.OpenFile(tp, os.O_WRONLY|os.O_APPEND, 0o600)
	_, _ = f.WriteString(`,"output_tokens":15}` + "\n")
	f.Close()

	got = nil
	srcs, _ = c.Discover(ctx)
	if err := c.Read(ctx, srcs[0], cur, func(b collect.Batch) error {
		got = append(got, b.Events...)
		cur = b.Cursor
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Event.Model != "gemini-4-neon-high" || !got[0].Event.ModelInferred {
		t.Fatalf("incremental checkpoint should preserve last model via cursor state: %+v", got)
	}

	// 截断并替换为新内容 -> 从头重读
	newLine := `{"step_index":9,"type":"PLANNER_RESPONSE","created_at":"2026-12-01T02:00:00Z","model":"gemini-4-carbon-medium","input_tokens":1,"cache_read_tokens":2,"output_tokens":3}` + "\n"
	if err := os.WriteFile(tp, []byte(newLine), 0o600); err != nil {
		t.Fatal(err)
	}
	got = nil
	srcs, _ = c.Discover(ctx)
	if err := c.Read(ctx, srcs[0], cur, func(b collect.Batch) error {
		got = append(got, b.Events...)
		cur = b.Cursor
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Event.EventID != "antigravity-cli:sess-inc:9" {
		t.Fatalf("truncated replacement failed: %+v", got)
	}
}

func TestCLISwitchLogAndAccountSources(t *testing.T) {
	ctx := context.Background()
	sw := NewCLISwitchLog("testdata")
	sw.loc = time.UTC

	list, err := sw.Switches(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	// 两条连续 alice 应折叠为 1 条：alice -> bob -> nil(logout) -> carol
	if len(list) != 4 {
		t.Fatalf("want 4 switches, got %d: %+v", len(list), list)
	}
	if list[0].Account == nil || list[0].Account.Key != "login|google|alice@example.com|" {
		t.Fatalf("sw[0]=%+v", list[0])
	}
	// 跨年校验：2026-12-31 -> 2027-01-01
	if time.UnixMilli(list[1].At).UTC().Year() != 2027 || list[1].Account.Key != "login|google|bob@example.com|" {
		t.Fatalf("year rollover failed: sw[1]=%+v (%s)", list[1], time.UnixMilli(list[1].At).UTC())
	}
	if list[2].Account != nil {
		t.Fatalf("empty email should represent logout nil, got %+v", list[2].Account)
	}
	if list[3].Account == nil || list[3].Account.Key != "login|google|carol@example.com|" {
		t.Fatalf("sw[3]=%+v", list[3])
	}

	// since 过滤
	filtered, err := sw.Switches(ctx, list[1].At)
	if err != nil || len(filtered) != 3 {
		t.Fatalf("since filter want 3, got %d err=%v", len(filtered), err)
	}

	cliAcc := NewCLIAccountSource("testdata")
	cliAcc.sw.loc = time.UTC
	cur, err := cliAcc.Current(ctx)
	if err != nil || cur == nil || cur.Key != "login|google|carol@example.com|" {
		t.Fatalf("cli current=%+v err=%v", cur, err)
	}

	appAcc := NewAppAccountSource("testdata")
	if got, err := appAcc.Current(ctx); err != nil || got != nil {
		t.Fatalf("app account source should return nil, got %+v err=%v", got, err)
	}
}

func TestCLISwitchLogLogoutLineAndCache(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	logDir := filepath.Join(root, "log")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}

	log1 := filepath.Join(logDir, "cli-20261201_100000.log")
	content1 := "I1201 10:00:01.000000 10 server_oauth.go:221] applyAuthResult: email=alice@example.com, authMethod=consumer, quotaProject=\n" +
		"I1201 10:05:00.000000 10 server_oauth.go:192] Logging out current user\n"
	if err := os.WriteFile(log1, []byte(content1), 0o600); err != nil {
		t.Fatal(err)
	}

	sw := NewCLISwitchLog(root)
	sw.loc = time.UTC
	accSrc := NewCLIAccountSourceWithLog(sw)

	list, err := sw.Switches(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Account == nil || list[0].Account.Key != "login|google|alice@example.com|" || list[1].Account != nil {
		t.Fatalf("want [alice, logout(nil)], got %+v", list)
	}
	if got := sw.parseCount.Load(); got != 1 {
		t.Fatalf("first scan should parse 1 file, got %d", got)
	}

	// 复用同一缓存调用 Current（末尾是 Logging out current user，应返回 nil，且不得重扫文件）
	cur, err := accSrc.Current(ctx)
	if err != nil || cur != nil {
		t.Fatalf("after logout Current should be nil, got %+v err=%v", cur, err)
	}
	if got := sw.parseCount.Load(); got != 1 {
		t.Fatalf("cached poll should parse 0 additional files, total=%d", got)
	}

	// 再新增一个日志文件，应只解析这 1 个新文件
	log2 := filepath.Join(logDir, "cli-20261201_101000.log")
	content2 := "I1201 10:10:01.000000 12 server_oauth.go:221] applyAuthResult: email=bob@example.com, authMethod=consumer, quotaProject=\n"
	if err := os.WriteFile(log2, []byte(content2), 0o600); err != nil {
		t.Fatal(err)
	}
	cur, err = accSrc.Current(ctx)
	if err != nil || cur == nil || cur.Key != "login|google|bob@example.com|" {
		t.Fatalf("want bob after new log, got %+v err=%v", cur, err)
	}
	if got := sw.parseCount.Load(); got != 2 {
		t.Fatalf("adding 1 log should only parse that 1 file, total=%d", got)
	}
}
