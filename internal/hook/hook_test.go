package hook

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tokshare/internal/collect"
	"tokshare/internal/model"
)

func TestParseAntigravityStatusLine(t *testing.T) {
	now := int64(1796106770000)

	// 启动 authenticating 阶段无 email 也无 quota -> 返回 nil, nil
	authStage := []byte(`{"product":"antigravity","agent_state":"authenticating","cwd":"/secret/path","conversation_title":"secret title"}`)
	rec, err := ParseAntigravityStatusLine(authStage, now)
	if err != nil || rec != nil {
		t.Fatalf("authenticating stage should produce nil record, got rec=%+v err=%v", rec, err)
	}

	// 正常带 4 池与 email 的合成载荷
	payload := []byte(`{
		"product": "antigravity",
		"conversation_id": "conv-synth-001",
		"cwd": "/private/workspace",
		"conversation_title": "private title",
		"transcript_path": "/private/transcript.jsonl",
		"email": "User@Example.COM",
		"plan_tier": "Pro",
		"quota": {
			"gemini-5h": {"remaining_fraction": 0.75, "reset_time": "2026-12-01T11:00:00Z", "reset_in_seconds": 3600},
			"gemini-weekly": {"remaining_fraction": 0.90, "reset_time": "2026-12-08T06:00:00Z"},
			"3p-5h": {"remaining_fraction": 0.50, "reset_in_seconds": 1800, "disabled": true},
			"amount-only": {"reset_in_seconds": 600}
		}
	}`)
	rec, err = ParseAntigravityStatusLine(payload, now)
	if err != nil || rec == nil {
		t.Fatalf("unexpected err=%v rec=%v", err, rec)
	}
	if rec.SessionID != "conv-synth-001" {
		t.Fatalf("session_id=%q", rec.SessionID)
	}
	if rec.Account == nil || rec.Account.Key != "login|google|user@example.com|" || rec.Account.PlanTier != "Pro" {
		t.Fatalf("account=%+v", rec.Account)
	}
	if len(rec.Observations) != 3 {
		t.Fatalf("want 3 observations, got %d", len(rec.Observations))
	}
	// 按池名排序：3p-5h, gemini-5h, gemini-weekly
	if rec.Observations[0].QuotaPool != "3p-5h" || !rec.Observations[0].Disabled || rec.Observations[0].ResetAt != now+1800*1000 {
		t.Fatalf("obs[0]=%+v", rec.Observations[0])
	}
	if rec.Observations[1].QuotaPool != "gemini-5h" || math.Abs(rec.Observations[1].UsedFraction-0.25) > 1e-9 {
		t.Fatalf("obs[1]=%+v", rec.Observations[1])
	}

	// 序列化后不得包含隐私字段
	raw, _ := json.Marshal(rec)
	s := string(raw)
	for _, forbidden := range []string{"/private", "private title", "transcript_path"} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("record leaked forbidden content %q: %s", forbidden, s)
		}
	}
}

func TestParseClaudeStatusLine(t *testing.T) {
	now := int64(1796106770000)

	// OAuth 订阅模式，首帧无 rate_limits 且无 API 环境变量 -> nil
	noEnv := func(string) string { return "" }
	firstFrame := []byte(`{"session_id":"sess-c1","cwd":"/secret/dir"}`)
	if rec, err := ParseClaudeStatusLine(firstFrame, noEnv, now); err != nil || rec != nil {
		t.Fatalf("want nil, got rec=%+v err=%v", rec, err)
	}

	// OAuth 订阅模式，有 rate_limits
	withRL := []byte(`{
		"session_id": "sess-c1",
		"session_name": "secret name",
		"rate_limits": {
			"five_hour": {"used_percentage": 23.5, "resets_at": 1738425600},
			"seven_day": {"used_percentage": 41.2, "resets_at": 1738857600}
		}
	}`)
	rec, err := ParseClaudeStatusLine(withRL, noEnv, now)
	if err != nil || rec == nil {
		t.Fatalf("err=%v rec=%v", err, rec)
	}
	if rec.Account != nil || len(rec.Observations) != 2 {
		t.Fatalf("unexpected rec=%+v", rec)
	}
	if rec.Observations[0].QuotaPool != "five_hour" || rec.Observations[0].WindowMin != 300 || rec.Observations[0].ResetAt != 1738425600000 {
		t.Fatalf("obs[0]=%+v", rec.Observations[0])
	}
	if math.Abs(rec.Observations[0].UsedFraction-0.235) > 1e-9 {
		t.Fatalf("used=%v", rec.Observations[0].UsedFraction)
	}

	// API 模式：环境变量就地脱敏，原始 KEY 绝不落盘
	secretKey := "sk-ant-synthetic-secret-key-99999"
	apiEnv := func(k string) string {
		switch k {
		case "ANTHROPIC_BASE_URL":
			return "https://u:p@API.Example.COM/v1/?token=abc"
		case "ANTHROPIC_API_KEY":
			return secretKey
		}
		return ""
	}
	rec, err = ParseClaudeStatusLine(firstFrame, apiEnv, now)
	if err != nil || rec == nil || rec.Account == nil {
		t.Fatalf("want API account, got rec=%+v err=%v", rec, err)
	}
	wantAcc := model.APIAccount(model.ProviderAnthropic, "https://api.example.com/v1", secretKey)
	if rec.Account.Key != wantAcc.Key {
		t.Fatalf("got key %q, want %q", rec.Account.Key, wantAcc.Key)
	}
	raw, _ := json.Marshal(rec)
	if strings.Contains(string(raw), secretKey) || strings.Contains(string(raw), "u:p@") {
		t.Fatalf("leaked secret in record: %s", raw)
	}
}

func TestParseAppPluginResponse(t *testing.T) {
	now := int64(1796106770000)

	// 1. GetUserStatus 按模型给 quotaInfo（无窗口与分组池名）：只提取账号，不产出可能误建周期的观测
	body := []byte(`{
		"userStatus": {
			"email": "app-user@example.com",
			"planInfo": {"planName": "Pro"},
			"cascadeModelConfigData": {
				"clientModelConfigs": [
					{"label": "Gemini 4", "model": "gemini-4-neon", "quotaInfo": {"remainingFraction": 0.8, "resetTime": "2026-12-01T15:00:00Z"}},
					{"label": "Empty", "model": "no-frac", "quotaInfo": {"resetTime": "2026-12-01T15:00:00Z"}}
				]
			}
		}
	}`)
	rec, err := ParseAppPluginResponse(body, now)
	if err != nil || rec == nil {
		t.Fatalf("err=%v rec=%v", err, rec)
	}
	if rec.Client != model.ClientAntigravityApp || rec.Account == nil || rec.Account.Key != "login|google|app-user@example.com|" {
		t.Fatalf("rec=%+v", rec)
	}
	if len(rec.Observations) != 0 {
		t.Fatalf("GetUserStatus per-model quotaInfo must not emit observations, got %+v", rec.Observations)
	}

	// 2. GetUserStatus 无 email 且仅有单模型 quotaInfo -> 返回 nil（无可用数据）
	noEmail := []byte(`{"userStatus":{"cascadeModelConfigData":{"clientModelConfigs":[{"model":"gemini-4-neon","quotaInfo":{"remainingFraction":0.5,"resetTime":"2026-12-01T15:00:00Z"}}]}}}`)
	if rec, err := ParseAppPluginResponse(noEmail, now); err != nil || rec != nil {
		t.Fatalf("want nil when no email and only per-model quotaInfo, got rec=%+v err=%v", rec, err)
	}

	// 3. RetrieveUserQuotaSummary 带明确分组 bucketId 与窗口 -> 正常产出观测；无窗口标识的分组丢弃
	summary := []byte(`{
		"email": "app-user@example.com",
		"groups": [
			{"bucketId": "gemini-5h", "window": "5h", "remainingFraction": 0.8, "resetTime": "2026-12-01T15:00:00Z"},
			{"bucketId": "3p-weekly", "remainingFraction": 0.4, "resetTime": "2026-12-08T00:00:00Z"},
			{"bucketId": "mystery-model", "remainingFraction": 0.5, "resetTime": "2026-12-01T15:00:00Z"}
		]
	}`)
	rec, err = ParseAppPluginResponse(summary, now)
	if err != nil || rec == nil {
		t.Fatalf("err=%v rec=%v", err, rec)
	}
	if len(rec.Observations) != 2 {
		t.Fatalf("want 2 windowed group observations, got %d: %+v", len(rec.Observations), rec.Observations)
	}
	if rec.Observations[0].QuotaPool != "gemini-5h" || rec.Observations[0].WindowMin != 300 || math.Abs(rec.Observations[0].UsedFraction-0.2) > 1e-9 {
		t.Fatalf("obs[0]=%+v", rec.Observations[0])
	}
	if rec.Observations[1].QuotaPool != "3p-weekly" || rec.Observations[1].WindowMin != 10080 || math.Abs(rec.Observations[1].UsedFraction-0.6) > 1e-9 {
		t.Fatalf("obs[1]=%+v", rec.Observations[1])
	}
}

func TestParseAppQuotaSummaryNestedBuckets(t *testing.T) {
	now := int64(1796106770000)
	// 当前 App 结构：response.groups[].buckets[]；窗口取自 window 枚举/时长或 bucketId，无法判定的丢弃。
	body := []byte(`{"response":{"description":"d","groups":[
		{"displayName":"Gemini","buckets":[
			{"bucketId":"gemini-5h","window":"QUOTA_WINDOW_FIVE_HOUR","remainingFraction":0.75,"resetTime":"2026-12-01T15:00:00Z"},
			{"bucketId":"gemini-weekly","window":"604800s","remainingFraction":0.5,"resetTime":"2026-12-08T00:00:00Z"}]},
		{"displayName":"Other","buckets":[
			{"bucketId":"3p-weekly","remainingFraction":1,"resetTime":"2026-12-08T00:00:00Z"},
			{"bucketId":"mystery","window":"monthly","remainingFraction":0.5}]}]}}`)
	rec, err := ParseAppPluginResponse(body, now)
	if err != nil || rec == nil {
		t.Fatalf("err=%v rec=%v", err, rec)
	}
	want := map[string]int{"gemini-5h": 300, "gemini-weekly": 10080, "3p-weekly": 10080}
	if len(rec.Observations) != len(want) {
		t.Fatalf("want %d observations, got %+v", len(want), rec.Observations)
	}
	for _, o := range rec.Observations {
		if want[o.QuotaPool] != o.WindowMin {
			t.Fatalf("pool %s window=%d", o.QuotaPool, o.WindowMin)
		}
		if o.QuotaPool == "gemini-5h" && math.Abs(o.UsedFraction-0.25) > 1e-9 {
			t.Fatalf("used=%v", o.UsedFraction)
		}
	}
	got := AppQuotaBuckets(body, 3)
	if len(got) != 3 || got[0] != "gemini-5h window=QUOTA_WINDOW_FIVE_HOUR" || got[2] != "3p-weekly" {
		t.Fatalf("buckets=%v", got)
	}
}

func TestSpoolAppendRotateDrainAndErrorRetention(t *testing.T) {
	dir := t.TempDir()
	sp := NewSpool(dir)
	sp.MaxBytes = 120 // 强制触发轮转
	sp.MaxFiles = 4

	now := int64(1796106770000)
	acc := model.LoginAccount(model.ProviderGoogle, "dev@example.com", "")
	for i := 0; i < 3; i++ {
		rec := &Record{
			Client:    model.ClientAntigravityCLI,
			At:        now + int64(i)*1000,
			SessionID: "sess-1",
			Account:   &acc,
			Observations: []model.Observation{{
				QuotaPool:    "gemini-5h",
				UsedFraction: 0.1 * float64(i+1),
				ResetAt:      now + 3600_000,
				ObservedAt:   now + int64(i)*1000,
				Client:       model.ClientAntigravityCLI,
			}},
		}
		if err := sp.Append(rec); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	// 在一个轮转文件尾部追加损坏行和半行，验证 ParseErrors 与半行跳过
	files, _ := sp.listRotated()
	if len(files) == 0 {
		t.Fatal("expected rotated spool files")
	}
	f, err := os.OpenFile(files[0], os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("{not valid json}\n{\"truncated\": true")
	f.Close()

	// consume 失败时不得删除文件
	errBoom := errors.New("db failed")
	if err := sp.Drain(func(collect.Batch) error { return errBoom }); !errors.Is(err, errBoom) {
		t.Fatalf("want errBoom, got %v", err)
	}
	afterFail, _ := sp.listRotated()
	if len(afterFail) == 0 {
		t.Fatal("files should be retained when consume fails")
	}

	// consume 成功后应返回所有观测、会话并清理文件
	var got collect.Batch
	if err := sp.Drain(func(b collect.Batch) error {
		got = b
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got.Observations) != 3 || len(got.Sessions) != 3 || got.ParseErrors != 1 {
		t.Fatalf("got obs=%d sessions=%d parseErrs=%d", len(got.Observations), len(got.Sessions), got.ParseErrors)
	}
	for _, o := range got.Observations {
		if o.Account == nil || o.Obs.AccountRef != acc.Key {
			t.Fatalf("missing account on obs: %+v", o)
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".jsonl" {
			t.Fatalf("expected spool cleaned, found %s", e.Name())
		}
	}
}
