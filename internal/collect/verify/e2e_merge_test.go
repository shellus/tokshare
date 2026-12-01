package verify_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"tokshare/internal/agent"
	"tokshare/internal/collect"
	"tokshare/internal/collect/antigravity"
	"tokshare/internal/collect/claudecode"
	"tokshare/internal/collect/codex"
	"tokshare/internal/collect/verify"
	"tokshare/internal/config"
	"tokshare/internal/cycles"
	"tokshare/internal/model"
	"tokshare/internal/pricing"
	"tokshare/internal/server"
	"tokshare/internal/sqlitedb"
)

// TestEndToEndMergeOrderIndependence 验证同一 event_id、同一 parser_version 在
// 「一次到达 = 分两批增量到达 = 逆序到达」三种路径下，经由 采集器 -> 本地库 -> 服务端
// 最终落库的全部 token 分量完全一致。
func TestEndToEndMergeOrderIndependence(t *testing.T) {
	ctx := context.Background()

	// Antigravity 同 step_index 重复：后值降低 input，提高 cache_read 与 output
	agyLine1 := `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T01:00:05Z","model":"gemini-4-neon-high","input_tokens":3672,"cache_read_tokens":49345,"output_tokens":696}` + "\n"
	agyLine2 := `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T01:00:05Z","model":"gemini-4-neon-high","input_tokens":2267,"cache_read_tokens":50776,"output_tokens":1160}` + "\n"
	wantAgy := model.Tokens{Input: 2267, CacheRead: 50776, Output: 1160}

	// Claude Code 流式中间值 -> 终值
	claudeLine1 := `{"type":"assistant","uuid":"u1","timestamp":"2026-12-01T01:00:00Z","sessionId":"cs1","version":"2.1.0","message":{"id":"msg_e2e_01","model":"claude-opus-5-5","usage":{"input_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"output_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":842},"output_tokens_details":{"thinking_tokens":553}}}}` + "\n"
	claudeLine2 := `{"type":"assistant","uuid":"u2","timestamp":"2026-12-01T01:00:00Z","sessionId":"cs1","version":"2.1.0","message":{"id":"msg_e2e_01","model":"claude-opus-5-5","usage":{"input_tokens":2,"cache_read_input_tokens":447572,"cache_creation_input_tokens":842,"output_tokens":661,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":842},"output_tokens_details":{"thinking_tokens":553}}}}` + "\n"
	wantClaude := model.Tokens{Input: 2, CacheRead: 447572, CacheWrite1h: 842, Output: 661, Reasoning: 553}

	type scenario struct {
		name     string
		client   model.Client
		relPath  string
		lineA    string
		lineB    string
		eventID  string
		wantTok  model.Tokens
		newColFn func(root string) collect.Collector
	}

	cases := []scenario{
		{
			name:     "antigravity_dup_step",
			client:   model.ClientAntigravityCLI,
			relPath:  filepath.Join("brain", "sess-e2e", ".system_generated", "logs", "transcript.jsonl"),
			lineA:    agyLine1,
			lineB:    agyLine2,
			eventID:  "antigravity-cli:sess-e2e:1",
			wantTok:  wantAgy,
			newColFn: func(r string) collect.Collector { return antigravity.NewCLICollector(r) },
		},
		{
			name:     "claude_intermediate",
			client:   model.ClientClaudeCode,
			relPath:  filepath.Join("projects", "proj-e2e", "cs1.jsonl"),
			lineA:    claudeLine1,
			lineB:    claudeLine2,
			eventID:  "msg_e2e_01",
			wantTok:  wantClaude,
			newColFn: func(r string) collect.Collector { return claudecode.NewCollector(r) },
		},
	}

	for _, sc := range cases {
		t.Run(sc.name, func(t *testing.T) {
			modes := []string{"once", "two_batches", "reverse"}
			localResults := make(map[string]model.Tokens)
			serverResults := make(map[string]model.Tokens)

			for _, mode := range modes {
				srvDir := t.TempDir()
				cfgMgr := server.NewMemoryConfigManager(server.ServerConfig{
					DataDir:      srvDir,
					SelfRegister: true,
					Listen:       "127.0.0.1:0",
				})
				now := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC)
				srv, err := server.New(server.Options{
					Config: cfgMgr,
					Now:    func() time.Time { return now },
				})
				if err != nil {
					t.Fatalf("%s server.New: %v", mode, err)
				}
				ts := httptest.NewServer(srv)

				// 创建个人空间并登录拿会话 Cookie
				userKey, cookie := createAndLoginUser(t, ts.URL)

				dataRoot := t.TempDir()
				filePath := filepath.Join(dataRoot, sc.relPath)
				if err := os.MkdirAll(filepath.Dir(filePath), 0o700); err != nil {
					t.Fatal(err)
				}

				stateDir := t.TempDir()
				dbPath := filepath.Join(stateDir, "state.db")
				store, err := agent.OpenStore(dbPath, filepath.Join(stateDir, "state.db.bak"))
				if err != nil {
					t.Fatal(err)
				}

				target := config.Target{Server: ts.URL, Key: userKey}
				cfg := &config.Config{
					Version: 1,
					HostID:  "host-" + mode,
					Targets: []config.Target{target},
					Update:  config.Update{Policy: "off", Channel: "stable"},
				}
				ag, err := agent.New(cfg, store, agent.Deps{
					Collectors: []collect.Collector{sc.newColFn(dataRoot)},
					FollowsSwitch: map[model.Client]bool{
						sc.client: collect.PolicyOf(sc.client).FollowsAccountSwitch,
					},
					AgentVersion: "0.1.0-test",
				}, agent.Options{
					HTTPClient: ts.Client(),
					Now:        func() time.Time { return now },
				})
				if err != nil {
					t.Fatal(err)
				}

				scanAndSync := func() {
					if _, err := ag.ScanOnce(ctx); err != nil {
						t.Fatalf("%s ScanOnce: %v", mode, err)
					}
					if _, err := ag.SyncTargetOnce(ctx, target); err != nil {
						t.Fatalf("%s SyncTargetOnce: %v", mode, err)
					}
				}

				switch mode {
				case "once":
					if err := os.WriteFile(filePath, []byte(sc.lineA+sc.lineB), 0o600); err != nil {
						t.Fatal(err)
					}
					scanAndSync()
				case "two_batches":
					if err := os.WriteFile(filePath, []byte(sc.lineA), 0o600); err != nil {
						t.Fatal(err)
					}
					scanAndSync()
					f, err := os.OpenFile(filePath, os.O_WRONLY|os.O_APPEND, 0o600)
					if err != nil {
						t.Fatal(err)
					}
					_, _ = f.WriteString(sc.lineB)
					f.Close()
					scanAndSync()
				case "reverse":
					if err := os.WriteFile(filePath, []byte(sc.lineB), 0o600); err != nil {
						t.Fatal(err)
					}
					scanAndSync()
					f, err := os.OpenFile(filePath, os.O_WRONLY|os.O_APPEND, 0o600)
					if err != nil {
						t.Fatal(err)
					}
					_, _ = f.WriteString(sc.lineA)
					f.Close()
					scanAndSync()
				}

				localResults[mode] = readLocalStoreTokens(t, dbPath, sc.eventID)
				serverResults[mode] = queryServerEventTokens(t, ts.URL, cookie, sc.eventID)

				store.Close()
				ts.Close()
				srv.Close()
			}

			for _, mode := range modes {
				if localResults[mode] != sc.wantTok {
					t.Errorf("%s local[%s]=%+v, want %+v", sc.name, mode, localResults[mode], sc.wantTok)
				}
				if serverResults[mode] != sc.wantTok {
					t.Errorf("%s server[%s]=%+v, want %+v", sc.name, mode, serverResults[mode], sc.wantTok)
				}
			}
			if localResults["once"] != localResults["two_batches"] || localResults["once"] != localResults["reverse"] {
				t.Errorf("%s local store results diverged across arrival orders: %+v", sc.name, localResults)
			}
			if serverResults["once"] != serverResults["two_batches"] || serverResults["once"] != serverResults["reverse"] {
				t.Errorf("%s server results diverged across arrival orders: %+v", sc.name, serverResults)
			}
		})
	}
}

func createAndLoginUser(t *testing.T, baseURL string) (string, *http.Cookie) {
	t.Helper()
	resp, err := http.Post(baseURL+"/api/v1/users", "application/json", bytes.NewBufferString(`{"name":"Tester"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("create user status %d", resp.StatusCode)
	}
	var created struct {
		Key string `json:"key"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil || created.Key == "" {
		t.Fatalf("decode user key: %+v err=%v", created, err)
	}

	body, _ := json.Marshal(map[string]string{"key": created.Key})
	resp2, err := http.Post(baseURL+"/api/v1/session", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("login status %d", resp2.StatusCode)
	}
	for _, c := range resp2.Cookies() {
		if c.Value != "" {
			return created.Key, c
		}
	}
	t.Fatal("missing session cookie")
	return "", nil
}

func readLocalStoreTokens(t *testing.T, dbPath, eventID string) model.Tokens {
	t.Helper()
	db, err := sqlitedb.OpenReadOnly(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var tok model.Tokens
	if err := db.QueryRow(`SELECT input, cache_read, cache_write_5m, cache_write_1h, output, reasoning FROM events WHERE event_id = ?`, eventID).
		Scan(&tok.Input, &tok.CacheRead, &tok.CacheWrite5m, &tok.CacheWrite1h, &tok.Output, &tok.Reasoning); err != nil {
		t.Fatalf("read local store event %s: %v", eventID, err)
	}
	return tok
}

func queryServerEventTokens(t *testing.T, baseURL string, cookie *http.Cookie, eventID string) model.Tokens {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/v1/me/events", nil)
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me/events status %d", resp.StatusCode)
	}
	var page struct {
		Total  int64 `json:"total"`
		Events []struct {
			EventID      string `json:"event_id"`
			Input        int64  `json:"input"`
			CacheRead    int64  `json:"cache_read"`
			CacheWrite5m int64  `json:"cache_write_5m"`
			CacheWrite1h int64  `json:"cache_write_1h"`
			Output       int64  `json:"output"`
			Reasoning    int64  `json:"reasoning"`
		} `json:"events"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		t.Fatal(err)
	}
	for _, e := range page.Events {
		if e.EventID == eventID {
			return model.Tokens{
				Input:        e.Input,
				CacheRead:    e.CacheRead,
				CacheWrite5m: e.CacheWrite5m,
				CacheWrite1h: e.CacheWrite1h,
				Output:       e.Output,
				Reasoning:    e.Reasoning,
			}
		}
	}
	t.Fatalf("event %s not found on server (total=%d)", eventID, page.Total)
	return model.Tokens{}
}

// TestRealModelPoolAndPricingAudit 仅在 TOKSHARE_VERIFY_REAL=1 时运行，
// 用本机真实 transcript 出现过的全部模型名核对池归属与内置计价归一结果（只输出模型名与条数）。
func TestRealModelPoolAndPricingAudit(t *testing.T) {
	if os.Getenv("TOKSHARE_VERIFY_REAL") == "" {
		t.Skip("set TOKSHARE_VERIFY_REAL=1 to run read-only model/pool/pricing audit")
	}
	ctx := context.Background()
	rules := cycles.DefaultPoolRules()
	cat := pricing.Default()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	realPools := []string{"gemini-5h", "gemini-weekly", "3p-5h", "3p-weekly", "codex-5h", "codex-weekly", "five_hour", "seven_day"}

	collectors := []collect.Collector{
		antigravity.NewCLICollector(""),
		antigravity.NewAppCollector(""),
		codex.NewCollector(""),
		claudecode.NewCollector(""),
	}
	for _, c := range collectors {
		events, _, _, _, _, err := verify.CollectAll(ctx, c)
		if err != nil {
			t.Fatalf("%s CollectAll: %v", c.Client(), err)
		}
		counts := make(map[string]int)
		for _, ev := range events {
			counts[ev.Model]++
		}
		models := make([]string, 0, len(counts))
		for m := range counts {
			models = append(models, m)
		}
		sort.Strings(models)
		for _, m := range models {
			var matched []string
			for _, qp := range realPools {
				if cycles.MatchModelToPool(rules, "", c.Client(), m, qp) {
					matched = append(matched, qp)
				}
			}
			norm := pricing.NormalizeModel(m)
			entry, priced, _ := cat.Lookup(m, now)
			pricedTo := pricing.UnpricedLabel
			if priced && entry != nil {
				pricedTo = entry.Model
			}
			displayModel := m
			if displayModel == "" {
				displayModel = "<empty>"
			}
			poolStr := "<unmatched>"
			if len(matched) > 0 {
				poolStr = strings.Join(matched, ",")
			}
			t.Logf("client=%-15s model=%-24s count=%5d pools=[%s] norm=%-20s price=%s",
				c.Client(), displayModel, counts[m], poolStr, norm, pricedTo)
		}
	}
}
