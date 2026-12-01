package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tokshare/internal/agent"
	"tokshare/internal/collect"
	"tokshare/internal/config"
	"tokshare/internal/model"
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
