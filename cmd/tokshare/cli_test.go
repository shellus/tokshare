package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tokshare/internal/agent"
	"tokshare/internal/collect"
	"tokshare/internal/config"
	"tokshare/internal/hook"
	"tokshare/internal/model"
	"tokshare/internal/ota"
	"tokshare/internal/protocol"
)

type stubCollector struct {
	client model.Client
	events []collect.RawEvent
	perrs  int
}

func (s *stubCollector) Client() model.Client { return s.client }
func (s *stubCollector) ParserVersion() int   { return 1 }
func (s *stubCollector) Discover(_ context.Context) ([]collect.Source, error) {
	return []collect.Source{{Path: "/synth/log.jsonl", Size: int64(len(s.events)), ModTime: 1000}}, nil
}
func (s *stubCollector) Read(_ context.Context, src collect.Source, cur collect.Cursor, emit func(collect.Batch) error) error {
	if cur.Offset >= int64(len(s.events)) && cur.Size == src.Size {
		return nil
	}
	return emit(collect.Batch{
		Events:      s.events,
		ParseErrors: s.perrs,
		Cursor:      collect.Cursor{Path: src.Path, Size: src.Size, ModTime: src.ModTime, Offset: int64(len(s.events))},
	})
}

func TestCLI_Target_Agent_Status_Doctor(t *testing.T) {
	t.Setenv("TOKSHARE_HOME", t.TempDir())

	// 1. 假服务端接收 ingest。
	var received int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/ingest" {
			http.NotFound(w, r)
			return
		}
		gr, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, "bad gzip", 400)
			return
		}
		defer gr.Close()
		var req protocol.IngestRequest
		if err := json.NewDecoder(gr).Decode(&req); err != nil {
			http.Error(w, "bad json", 400)
			return
		}
		received += len(req.Events)
		_ = json.NewEncoder(w).Encode(protocol.IngestResponse{
			ServerTime: time.Now().UnixMilli(),
			Accepted:   len(req.Events),
		})
	}))
	defer srv.Close()

	// 2. 测试 target add / list / duplicate / remove。
	var out, errOut bytes.Buffer
	if err := runTarget([]string{"list"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "暂无配置目标") {
		t.Fatalf("empty target list: %s", out.String())
	}

	out.Reset()
	if err := runTarget([]string{"add", "--server", srv.URL + "/", "--key", "SYNTH12345678"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "SYNTH12345678") {
		t.Fatalf("target add 输出不应明文打印完整 KEY: %s", out.String())
	}

	// 重复添加同一 server 应报错。
	if err := runTarget([]string{"add", "--server", srv.URL, "--key", "OTHERKEY1234"}, &out, &errOut); err == nil {
		t.Fatal("重复添加相同 server 应报错")
	}

	out.Reset()
	if err := runTarget([]string{"list"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), srv.URL) || strings.Contains(out.String(), "SYNTH12345678") {
		t.Fatalf("target list 应展示服务器且脱敏 KEY: %s", out.String())
	}

	// 3. 替换装配入口注入假采集器，执行 agent --once。
	origWire := agentDepsFunc
	defer func() { agentDepsFunc = origWire }()

	acc := model.LoginAccount(model.ProviderOpenAI, "dev@example.com", "org-1")
	nowMS := time.Now().UnixMilli()
	agentDepsFunc = func(_ config.Layout, _ *config.Config) agent.Deps {
		return agent.Deps{
			Collectors: []collect.Collector{
				&stubCollector{
					client: model.ClientCodex,
					perrs:  2,
					events: []collect.RawEvent{
						{
							Event: model.Event{
								EventID: "cli-e1", TS: nowMS, Client: model.ClientCodex, ParserVersion: 1,
								Model: "gpt-synth", Tokens: model.Tokens{Input: 100, Output: 50},
							},
							AccountHint: &acc,
							SourcePath:  "/synth/log.jsonl",
						},
						{
							Event: model.Event{
								EventID: "cli-e2", TS: nowMS + 1, Client: model.ClientCodex, ParserVersion: 1,
								Model: "gpt-synth", Tokens: model.Tokens{Input: 200, Output: 100},
							},
							SourcePath: "/synth/log.jsonl",
						},
					},
				},
			},
			AgentVersion: "v0.1.0-test",
		}
	}

	out.Reset()
	if err := runAgent([]string{"--once"}, &out, &errOut); err != nil {
		t.Fatalf("agent --once failed: %v", err)
	}
	if received != 2 {
		t.Fatalf("假服务端应收到 2 条事件，got %d", received)
	}

	// 4. 测试 status 与 doctor（文本与 JSON）。
	out.Reset()
	if err := runStatus(nil, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "codex") || !strings.Contains(out.String(), srv.URL) {
		t.Fatalf("status 输出缺少关键信息:\n%s", out.String())
	}

	out.Reset()
	if err := runDoctor(nil, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	docText := out.String()
	for _, want := range []string{"状态库完整性: ok", "事件=2", "解析失败=2", "Token 合计=450", "exact=1", "unknown=1", srv.URL} {
		if !strings.Contains(docText, want) {
			t.Fatalf("doctor 输出缺少 %q:\n%s", want, docText)
		}
	}

	out.Reset()
	if err := runDoctor([]string{"--json"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	var parsed statusOutput
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("doctor --json 解析失败: %v\n%s", err, out.String())
	}
	if !parsed.StateDBOK || parsed.Report == nil || parsed.Report.TotalEvents != 2 || parsed.Report.TotalTokens != 450 {
		t.Fatalf("doctor --json 内容异常: %+v", parsed)
	}

	// 5. 测试 target remove。
	out.Reset()
	if err := runTarget([]string{"remove", srv.URL}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runTarget([]string{"list"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "暂无配置目标") {
		t.Fatalf("remove 后应为空: %s", out.String())
	}
}

func TestCLI_WireDataDirOverridesSpoolAndRestartIdempotent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TOKSHARE_HOME", home)
	layout := config.Layout{Root: home}

	// 使用四端合成夹具目录配置 DataDir 覆盖项，绝不触碰真实用户目录
	cfg, err := config.Load(layout.Config())
	if err == nil {
		t.Fatal("expected initial config not exist")
	}
	cfg.DataDir = map[string]string{
		string(model.ClientAntigravityCLI): filepath.Join("..", "..", "internal", "collect", "antigravity", "testdata"),
		string(model.ClientAntigravityApp): filepath.Join("..", "..", "internal", "collect", "antigravity", "testdata"),
		string(model.ClientCodex):          filepath.Join("..", "..", "internal", "collect", "codex", "testdata"),
		string(model.ClientClaudeCode):     filepath.Join("..", "..", "internal", "collect", "claudecode", "testdata"),
	}
	if err := config.Save(layout.Config(), cfg); err != nil {
		t.Fatal(err)
	}

	// 写入两条合成 spool 记录：Antigravity CLI 会话 exact 证据 + Claude Code statusLine 观测
	sp := hook.NewSpool(layout.Spool())
	agyAcc := model.LoginAccount(model.ProviderGoogle, "spool-user@example.com", "")
	if err := sp.Append(&hook.Record{
		Client:    model.ClientAntigravityCLI,
		At:        time.Date(2026, 12, 1, 1, 0, 5, 0, time.UTC).UnixMilli(),
		SessionID: "sess-synth-01",
		Account:   &agyAcc,
		Observations: []model.Observation{{
			QuotaPool:    "gemini-5h",
			UsedFraction: 0.25,
			ResetAt:      time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC).UnixMilli(),
			ObservedAt:   time.Date(2026, 12, 1, 1, 0, 5, 0, time.UTC).UnixMilli(),
			Client:       model.ClientAntigravityCLI,
		}},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. 首次运行 agent --once（走真实 assembleAgentDeps）
	var out, errOut bytes.Buffer
	if err := runAgent([]string{"--once"}, &out, &errOut); err != nil {
		t.Fatalf("first agent --once failed: %v (%s)", err, errOut.String())
	}

	out.Reset()
	if err := runDoctor([]string{"--json"}, &out, &errOut); err != nil {
		t.Fatalf("doctor --json failed: %v", err)
	}
	var doc1 statusOutput
	if err := json.Unmarshal(out.Bytes(), &doc1); err != nil {
		t.Fatal(err)
	}
	if !doc1.StateDBOK || doc1.Report == nil {
		t.Fatalf("doctor report missing: %+v", doc1)
	}
	// 四端合成夹具事件数：agy-cli=4, agy-app=4, codex=6, claude-code=3 -> 合计 17；观测：codex=3 + spool agy-cli=1 -> 4
	byClient := make(map[model.Client]agent.ClientStats)
	for _, c := range doc1.Report.Clients {
		byClient[c.Client] = c
	}
	if byClient[model.ClientAntigravityCLI].Events != 4 ||
		byClient[model.ClientAntigravityApp].Events != 4 ||
		byClient[model.ClientCodex].Events != 6 ||
		byClient[model.ClientClaudeCode].Events != 3 {
		t.Fatalf("unexpected wired client counts: %+v", byClient)
	}
	// spool 的 session_account 应将 sess-synth-01 的 3 条事件提升为 exact
	if byClient[model.ClientAntigravityCLI].Distribution[model.ConfidenceExact] != 3 {
		t.Fatalf("spool session account should attribute sess-synth-01 as exact(3), got %+v", byClient[model.ClientAntigravityCLI].Distribution)
	}
	if doc1.Report.TotalObs != 4 {
		t.Fatalf("want 4 total observations (3 codex + 1 spool), got %d", doc1.Report.TotalObs)
	}

	// 2. 重启再运行一次 agent --once，合计必须完全不变（游标生效且无重复）
	out.Reset()
	if err := runAgent([]string{"--once"}, &out, &errOut); err != nil {
		t.Fatalf("second agent --once failed: %v", err)
	}
	out.Reset()
	if err := runDoctor([]string{"--json"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	var doc2 statusOutput
	if err := json.Unmarshal(out.Bytes(), &doc2); err != nil {
		t.Fatal(err)
	}
	if doc2.Report.TotalEvents != doc1.Report.TotalEvents ||
		doc2.Report.TotalTokens != doc1.Report.TotalTokens ||
		doc2.Report.TotalObs != doc1.Report.TotalObs {
		t.Fatalf("restart rescan changed totals: before=(%d,%d,%d) after=(%d,%d,%d)",
			doc1.Report.TotalEvents, doc1.Report.TotalTokens, doc1.Report.TotalObs,
			doc2.Report.TotalEvents, doc2.Report.TotalTokens, doc2.Report.TotalObs)
	}
}

// 验证 OTA 策略与通道从 config 读取并在 OnConfigChanged 后动态生效，且构造多目标 + GitHub 兜底源。
func TestOTAUpdaterAdapter_DynamicConfigReloadAndSources(t *testing.T) {
	layout := config.Layout{Root: t.TempDir()}
	cfg := &config.Config{
		Version: 1,
		HostID:  "h-ota-cfg",
		Targets: []config.Target{
			{Server: "https://s1.example.invalid", Key: "K1"},
			{Server: "https://s2.example.invalid", Key: "K2"},
		},
		Update: config.Update{Policy: "off", Channel: "stable"},
	}
	sources := buildOTASources(cfg, "owner/tokshare")
	if len(sources) != 3 {
		t.Fatalf("期望 2 个目标下载源 + 1 个 GitHub 兜底源，got %d", len(sources))
	}

	adapter := newOTAUpdaterAdapter(layout, cfg, nil)
	if err := adapter.MarkHealthy(); err != nil {
		t.Fatalf("MarkHealthy failed: %v", err)
	}
	hm, err := ota.LoadHealthMarker(layout)
	if err != nil || hm.Version != ota.Version {
		t.Fatalf("health marker mismatch: %+v err=%v want=%s", hm, err, ota.Version)
	}

	// 动态修改配置（policy off -> notify, channel stable -> beta, 新增目标）不报错且立即生效。
	cfg.Update.Policy = "notify"
	cfg.Update.Channel = "beta"
	cfg.Targets = append(cfg.Targets, config.Target{Server: "https://s3.example.invalid", Key: "K3"})
	adapter.OnConfigChanged(cfg)
	if got := buildOTASources(cfg, "owner/tokshare"); len(got) != 4 {
		t.Fatalf("期望 3 目标 + 1 GitHub 兜底 = 4，got %d", len(got))
	}
}

type stubProbeRunner struct {
	spool *hook.Spool
}

func (s *stubProbeRunner) LookPath() (string, error) { return "/synth/agy", nil }

func (s *stubProbeRunner) Run(ctx context.Context, _ agent.PTYRunOptions) error {
	acc := model.LoginAccount(model.ProviderGoogle, "cli-probe@example.com", "")
	now := time.Now().UTC().UnixMilli()
	_ = s.spool.Append(&hook.Record{
		Client:  model.ClientAntigravityCLI,
		At:      now,
		Account: &acc,
		Observations: []model.Observation{
			{QuotaPool: "gemini-5h", UsedFraction: 0.12, ResetAt: now + 3600_000, ObservedAt: now, Client: model.ClientAntigravityCLI},
			{QuotaPool: "gemini-weekly", UsedFraction: 0.04, ResetAt: now + 7*86400_000, ObservedAt: now, Client: model.ClientAntigravityCLI},
		},
	})
	<-ctx.Done()
	return ctx.Err()
}

func TestCLI_QuotaProbe_StatusAndDoctor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TOKSHARE_HOME", home)
	layout := config.Layout{Root: home}

	origWire := agentDepsFunc
	defer func() { agentDepsFunc = origWire }()

	agentDepsFunc = func(l config.Layout, _ *config.Config) agent.Deps {
		sp := hook.NewSpool(l.Spool())
		return agent.Deps{
			Spool:            sp,
			FollowsSwitch:    map[model.Client]bool{model.ClientAntigravityCLI: false},
			QuotaProbeRunner: &stubProbeRunner{spool: sp},
			StatusLineReady:  func() (bool, string) { return true, "" },
			AgentVersion:     "v0.1.0-test",
		}
	}

	// 1. 执行 agent --probe 触发一次探针
	var out, errOut bytes.Buffer
	if err := runAgent([]string{"--probe"}, &out, &errOut); err != nil {
		t.Fatalf("agent --probe failed: %v (%s)", err, errOut.String())
	}
	if !strings.Contains(out.String(), "结果=成功") || !strings.Contains(out.String(), "观测=2") {
		t.Fatalf("unexpected agent --probe output: %s", out.String())
	}

	// 2. status 与 doctor 均显示额度探针信息（含 JSON 字段）
	out.Reset()
	if err := runStatus(nil, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "额度探针:") {
		t.Fatalf("status output missing quota probe line:\n%s", out.String())
	}

	out.Reset()
	if err := runDoctor(nil, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	docStr := out.String()
	for _, want := range []string{"额度探针（Antigravity CLI）:", "配置=开启", "结果=成功", "观测=2"} {
		if !strings.Contains(docStr, want) {
			t.Fatalf("doctor output missing %q:\n%s", want, docStr)
		}
	}

	out.Reset()
	if err := runDoctor([]string{"--json"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	var parsed statusOutput
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.QuotaProbe == nil || !parsed.QuotaProbe.Enabled || parsed.QuotaProbe.Status == nil || parsed.QuotaProbe.Status.LastResult != agent.ProbeResultOK || parsed.QuotaProbe.Status.LastObsCount != 2 {
		t.Fatalf("unexpected doctor --json quota_probe: %+v", parsed.QuotaProbe)
	}

	// 3. 在 config.yaml 关闭 quota_probe.enabled 后，status 显示“已关闭”
	cfg, err := config.Load(layout.Config())
	if err != nil {
		t.Fatal(err)
	}
	disabled := false
	cfg.QuotaProbe.Enabled = &disabled
	if err := config.Save(layout.Config(), cfg); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runStatus(nil, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "额度探针: 已关闭") {
		t.Fatalf("expected disabled probe in status output:\n%s", out.String())
	}
}
