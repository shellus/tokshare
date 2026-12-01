package claudecode

import (
	"context"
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

func TestCollectorFixturesIntermediateCrossFileAndFallback(t *testing.T) {
	ctx := context.Background()
	c := NewCollector("testdata")

	srcs, err := c.Discover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(srcs) != 2 {
		t.Fatalf("want 2 sources (main + subagent), got %d", len(srcs))
	}

	global := make(map[string]model.Event)
	var rawBatchCount, parseErrs int
	for _, src := range srcs {
		if err := c.Read(ctx, src, collect.Cursor{}, func(b collect.Batch) error {
			parseErrs += b.ParseErrors
			for _, re := range b.Events {
				rawBatchCount++
				if prev, ok := global[re.Event.EventID]; ok {
					prev.Tokens = prev.Tokens.Max(re.Event.Tokens)
					global[re.Event.EventID] = prev
				} else {
					global[re.Event.EventID] = re.Event
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}

	if parseErrs != 1 {
		t.Fatalf("want 1 parse error, got %d", parseErrs)
	}
	// sess-01 批次内去重产出 2 条 (msg_synth_01, u-04-fallback)，subagent 产出 2 条 (msg_synth_01, msg_synth_02)
	if rawBatchCount != 4 {
		t.Fatalf("want 4 batch events before cross-file dedup, got %d", rawBatchCount)
	}
	// 全局去重后应剩 3 条唯一事件，<synthetic> 全 0 已跳过
	if len(global) != 3 {
		t.Fatalf("want 3 unique events globally, got %d", len(global))
	}

	e1 := global["msg_synth_01"]
	if e1.Tokens != (model.Tokens{Input: 2, CacheRead: 447572, CacheWrite1h: 842, Output: 661, Reasoning: 553}) {
		t.Fatalf("intermediate->final merge failed: %+v", e1.Tokens)
	}

	// 缺失 message.id 回退 uuid，且缺失 cache_creation 子对象时回退至 cache_write_5m
	eFallback := global["u-04-fallback"]
	if eFallback.Tokens != (model.Tokens{Input: 100, CacheRead: 50, CacheWrite5m: 200, Output: 80}) {
		t.Fatalf("uuid/cache fallback failed: %+v", eFallback.Tokens)
	}

	// 5m + 1h 拆分
	e2 := global["msg_synth_02"]
	if e2.Tokens != (model.Tokens{Input: 30, CacheRead: 1000, CacheWrite5m: 200, CacheWrite1h: 100, Output: 120}) {
		t.Fatalf("5m/1h split failed: %+v", e2.Tokens)
	}
}

func TestAccountSourceOAuthAndSettingsEnv(t *testing.T) {
	ctx := context.Background()

	// 1. 默认布局：<home>/.claude + <home>/.claude.json (oauthAccount)
	home := t.TempDir()
	claudeDir := filepath.Join(home, ".claude")
	_ = os.MkdirAll(claudeDir, 0o700)
	_ = os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{
		"oauthAccount": {
			"emailAddress": "User@Example.COM",
			"organizationUuid": "org-synth-01",
			"organizationRateLimitTier": "default_claude_pro"
		}
	}`), 0o600)
	// settings.json 仅有代理 env（无 ANTHROPIC_*），应走 OAuth
	_ = os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(`{"env":{"HTTP_PROXY":"http://127.0.0.1:8080"}}`), 0o600)

	acc, err := NewAccountSource(claudeDir).Current(ctx)
	if err != nil || acc == nil {
		t.Fatalf("oauth err=%v acc=%+v", err, acc)
	}
	if acc.Key != "login|anthropic|user@example.com|org-synth-01" || acc.PlanTier != "default_claude_pro" {
		t.Fatalf("unexpected oauth acc: %+v", acc)
	}

	// 2. settings.json 含 ANTHROPIC_API_KEY + ANTHROPIC_BASE_URL 时优先于 OAuth
	rawKey := "sk-ant-synthetic-test-key-0001"
	_ = os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(`{
		"env": {
			"ANTHROPIC_BASE_URL": "https://api.example.com/anthropic/",
			"ANTHROPIC_API_KEY": "`+rawKey+`"
		}
	}`), 0o600)
	acc2, err := NewAccountSource(claudeDir).Current(ctx)
	want2 := model.APIAccount(model.ProviderAnthropic, "https://api.example.com/anthropic", rawKey)
	if err != nil || acc2 == nil || acc2.Key != want2.Key {
		t.Fatalf("api env acc=%+v want=%+v err=%v", acc2, want2, err)
	}

	// 3. 自定义 CLAUDE_CONFIG_DIR（显式传 root 与通过环境变量解析）：均读 <custom>/.claude.json
	custom := t.TempDir()
	_ = os.WriteFile(filepath.Join(custom, ".claude.json"), []byte(`{
		"oauthAccount": {"emailAddress": "custom@example.com", "organizationUuid": "org-02"}
	}`), 0o600)
	acc3, err := NewAccountSource(custom).Current(ctx)
	if err != nil || acc3 == nil || acc3.Key != "login|anthropic|custom@example.com|org-02" {
		t.Fatalf("custom dir oauth acc=%+v err=%v", acc3, err)
	}

	t.Setenv("CLAUDE_CONFIG_DIR", custom)
	accEnv, err := NewAccountSource("").Current(ctx)
	if err != nil || accEnv == nil || accEnv.Key != "login|anthropic|custom@example.com|org-02" {
		t.Fatalf("CLAUDE_CONFIG_DIR env oauth acc=%+v err=%v", accEnv, err)
	}
}
