package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"tokshare/internal/collect"
	"tokshare/internal/model"
)

var (
	_ collect.Collector     = (*Collector)(nil)
	_ collect.AccountSource = (*AccountSource)(nil)
)

func TestCollectorFixturesResetForkAndRateLimits(t *testing.T) {
	ctx := context.Background()
	c := NewCollector("testdata")

	srcs, err := c.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(srcs) != 3 {
		t.Fatalf("want 3 sources (sessions + archived_sessions), got %d", len(srcs))
	}

	var events []collect.RawEvent
	var obs []collect.RawObservation
	var parseErrs int
	for _, src := range srcs {
		if err := c.Read(ctx, src, collect.Cursor{}, func(b collect.Batch) error {
			events = append(events, b.Events...)
			obs = append(obs, b.Observations...)
			parseErrs += b.ParseErrors
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}

	if parseErrs != 1 {
		t.Fatalf("want 1 parse error, got %d", parseErrs)
	}

	// 按 session 归类核对
	bySess := make(map[string][]collect.RawEvent)
	for _, e := range events {
		bySess[e.SessionID] = append(bySess[e.SessionID], e)
	}

	// 1. codex-sess-01: 首条 + 跳过重复 + 差分 + 重置 = 3 条
	s1 := bySess["codex-sess-01"]
	if len(s1) != 3 {
		t.Fatalf("codex-sess-01 want 3 events, got %d", len(s1))
	}
	// 首条: input=1000-400-100=500, cache_read=400, cache_write_5m=100, out=300, reasoning=120
	if s1[0].Event.Tokens != (model.Tokens{Input: 500, CacheRead: 400, CacheWrite5m: 100, Output: 300, Reasoning: 120}) {
		t.Fatalf("s1[0] tokens=%+v", s1[0].Event.Tokens)
	}
	if s1[0].Event.Total() != 1300 {
		t.Fatalf("s1[0] total=%d want 1300 (reasoning not double counted)", s1[0].Event.Total())
	}
	// 差分: in=600-400=200, cache_read=400, out=200, reasoning=80
	if s1[1].Event.Tokens != (model.Tokens{Input: 200, CacheRead: 400, Output: 200, Reasoning: 80}) {
		t.Fatalf("s1[1] tokens=%+v", s1[1].Event.Tokens)
	}
	// 累计重置: 改用 last_token_usage (in=400-100=300, cache_read=100, out=150, reasoning=50)
	if s1[2].Event.Tokens != (model.Tokens{Input: 300, CacheRead: 100, Output: 150, Reasoning: 50}) {
		t.Fatalf("s1[2] reset tokens=%+v", s1[2].Event.Tokens)
	}

	// 2. history_base fork: 首条不得把父会话 4.5M 计入，只计 last_token_usage (600)，第二条差分 (900)
	sHB := bySess["codex-fork-hb"]
	if len(sHB) != 2 {
		t.Fatalf("codex-fork-hb want 2 events, got %d", len(sHB))
	}
	if sHB[0].Event.Tokens != (model.Tokens{Input: 300, CacheRead: 200, Output: 100, Reasoning: 40}) {
		t.Fatalf("history_base first event should use last_token_usage, got %+v", sHB[0].Event.Tokens)
	}
	if sHB[1].Event.Tokens != (model.Tokens{Input: 200, CacheRead: 500, Output: 200, Reasoning: 50}) {
		t.Fatalf("history_base second event diff wrong, got %+v", sHB[1].Event.Tokens)
	}

	// 3. legacy forked_from_id (0.145.0)：父文件不存在，跳过 fork 瞬间 2s 内全部回放行（+5ms/+18ms/+42ms）及零分量刷新行，
	//    也不得产出回放行里的旧 rate_limits，只计 +25s 后的新轮次 (400)，并识别自定义 provider AccountHint
	sLeg := bySess["codex-fork-legacy"]
	if len(sLeg) != 1 {
		t.Fatalf("codex-fork-legacy want 1 event (all legacy replay & zero-last rows skipped), got %d", len(sLeg))
	}
	if sLeg[0].Event.Tokens != (model.Tokens{Input: 100, CacheRead: 200, Output: 100, Reasoning: 20}) {
		t.Fatalf("legacy fork tokens=%+v", sLeg[0].Event.Tokens)
	}
	if sLeg[0].AccountHint == nil || sLeg[0].AccountHint.Key != "api|https://proxy.example.com/v1|" {
		t.Fatalf("custom provider account hint=%+v", sLeg[0].AccountHint)
	}

	// 4. rate_limits 观测（仅 codex-sess-01 的 3 条，不含 legacy fork 回放的旧 rate_limits！）
	if len(obs) != 3 {
		t.Fatalf("want 3 observations (excluding legacy fork replay), got %d", len(obs))
	}
	if obs[0].Obs.QuotaPool != "codex-weekly" || obs[0].Obs.WindowMin != 10080 || math.Abs(obs[0].Obs.UsedFraction-0.125) > 1e-9 || obs[0].Account != nil {
		t.Fatalf("obs[0]=%+v", obs[0])
	}
	if obs[1].Obs.QuotaPool != "codex-5h" || obs[1].Obs.WindowMin != 300 {
		t.Fatalf("obs[1]=%+v", obs[1])
	}
	if obs[2].Obs.QuotaPool != "codex-weekly" || obs[2].Obs.WindowMin != 10080 {
		t.Fatalf("obs[2]=%+v", obs[2])
	}
}

func TestAccountSourceJWTAndAPI(t *testing.T) {
	ctx := context.Background()

	// 1. 合成 JWT id_token（仅测试用，无真实签名与凭据）
	dir := t.TempDir()
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	claimsBytes, _ := json.Marshal(map[string]any{
		"email": "Dev@Example.COM",
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "ws-synth-01",
			"chatgpt_plan_type":  "plus",
		},
	})
	jwt := hdr + "." + base64.RawURLEncoding.EncodeToString(claimsBytes) + ".sig"
	authBytes, _ := json.Marshal(map[string]any{
		"auth_mode": "chatgpt",
		"tokens": map[string]any{
			"id_token":   jwt,
			"account_id": "ws-fallback",
		},
	})
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), authBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	acc, err := NewAccountSource(dir).Current(ctx)
	if err != nil || acc == nil {
		t.Fatalf("jwt account err=%v acc=%+v", err, acc)
	}
	if acc.Key != "login|openai|dev@example.com|ws-synth-01" || acc.PlanTier != "plus" {
		t.Fatalf("unexpected jwt account: %+v", acc)
	}

	// 2. 自定义 provider 仅在 config.toml（KEY 在环境变量不可见时）
	dir2 := t.TempDir()
	toml := "model_provider = \"my_gw\"\n[model_providers.my_gw]\nbase_url = \"https://gw.example.com/v1/\"\n"
	if err := os.WriteFile(filepath.Join(dir2, "config.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	acc2, err := NewAccountSource(dir2).Current(ctx)
	if err != nil || acc2 == nil || acc2.Key != "api|https://gw.example.com/v1|" {
		t.Fatalf("custom provider account=%+v err=%v", acc2, err)
	}

	// 3. auth.json 含 OPENAI_API_KEY
	dir3 := t.TempDir()
	rawKey := "sk-proj-synthetic-1234567890"
	_ = os.WriteFile(filepath.Join(dir3, "auth.json"), []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"`+rawKey+`"}`), 0o600)
	acc3, err := NewAccountSource(dir3).Current(ctx)
	want3 := model.APIAccount(model.ProviderOpenAI, defaultOpenAIBaseURL, rawKey)
	if err != nil || acc3 == nil || acc3.Key != want3.Key {
		t.Fatalf("apikey account=%+v want=%+v err=%v", acc3, want3, err)
	}
}
