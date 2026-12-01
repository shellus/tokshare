package verify

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"tokshare/internal/collect"
	"tokshare/internal/collect/antigravity"
	"tokshare/internal/collect/claudecode"
	"tokshare/internal/collect/codex"
	"tokshare/internal/model"
	"tokshare/internal/sqlitedb"
)

func encodeVarintField(fn uint64, val int64) []byte {
	var out []byte
	out = binary.AppendUvarint(out, fn<<3)
	out = binary.AppendUvarint(out, uint64(val))
	return out
}

func encodeBytesField(fn uint64, payload []byte) []byte {
	var out []byte
	out = binary.AppendUvarint(out, (fn<<3)|2)
	out = binary.AppendUvarint(out, uint64(len(payload)))
	return append(out, payload...)
}

func buildSynthGenMetadataBlob(in, cache, out, think, vis int64) []byte {
	var usage []byte
	usage = append(usage, encodeVarintField(2, in)...)
	usage = append(usage, encodeVarintField(3, out)...)
	usage = append(usage, encodeVarintField(5, cache)...)
	usage = append(usage, encodeVarintField(9, think)...)
	usage = append(usage, encodeVarintField(10, vis)...)
	m1 := encodeBytesField(4, usage)
	return encodeBytesField(1, m1)
}

func TestSyntheticDoctorAndCrossChecks(t *testing.T) {
	ctx := context.Background()

	// 1. 构建合成 Antigravity CLI 目录（含 transcript.jsonl + 只读验证用 conversations/<sid>.db）
	agyRoot := t.TempDir()
	sid := "sess-verify-01"
	tp := filepath.Join(agyRoot, "brain", sid, ".system_generated", "logs", "transcript.jsonl")
	_ = os.MkdirAll(filepath.Dir(tp), 0o700)
	_ = os.WriteFile(tp, []byte(
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-01T01:00:00Z","model":"gemini-4-neon-high","input_tokens":1000,"cache_read_tokens":2000,"output_tokens":300}`+"\n"+
			`{"step_index":2,"type":"CHECKPOINT","created_at":"2026-12-01T01:00:10Z","input_tokens":500,"cache_read_tokens":2500,"output_tokens":100}`+"\n",
	), 0o600)

	dbPath := filepath.Join(agyRoot, "conversations", sid+".db")
	_ = os.MkdirAll(filepath.Dir(dbPath), 0o700)
	db, err := sqlitedb.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB, size INTEGER DEFAULT 0)`); err != nil {
		t.Fatal(err)
	}
	blob := buildSynthGenMetadataBlob(1000, 2000, 300, 200, 100)
	if _, err := db.Exec(`INSERT INTO gen_metadata(idx, data, size) VALUES(0, ?, ?)`, blob, len(blob)); err != nil {
		t.Fatal(err)
	}
	db.Close()

	// 2. 跑 RunDoctor（Antigravity CLI 用临时合成库，Codex/Claude 复用合成夹具）
	dirs := map[model.Client]string{
		model.ClientAntigravityCLI: agyRoot,
		model.ClientAntigravityApp: filepath.Join("..", "antigravity", "testdata"),
		model.ClientCodex:          filepath.Join("..", "codex", "testdata"),
		model.ClientClaudeCode:     filepath.Join("..", "claudecode", "testdata"),
	}
	rep, err := RunDoctor(ctx, dirs)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Clients) != 4 {
		t.Fatalf("want 4 client summaries, got %d", len(rep.Clients))
	}

	// Antigravity gen_metadata 核对：2 条 transcript 事件（1 条 PLANNER_RESPONSE + 1 条 CHECKPOINT）vs 1 条 gen_metadata
	ac := rep.AntigravityCheck
	if ac.TranscriptEvents != 2 || ac.GenMetadataRows != 1 || ac.MatchedRows != 1 || ac.TranscriptOnlyCheckpt != 1 || ac.ThinkingMatchesOutput != 1 {
		t.Fatalf("unexpected antigravity check: %+v", ac)
	}

	// Claude 去重核对：5 条有效原始行（主会话 3 + 子代理 2）-> 3 条唯一事件，1 个跨文件重复，1 个中间值变化，1 条 <synthetic> 跳过
	cc := rep.ClaudeDedupCheck
	if !cc.CollectorMatchesDedup || cc.RawUsageRows != 5 || cc.UniqueEvents != 3 || cc.CrossFileDupIDs != 1 || cc.IntermediateDiffIDs != 1 || cc.SyntheticZeroRows != 1 {
		t.Fatalf("unexpected claude dedup check: %+v", cc)
	}

	// 3. 四端重跑两遍幂等校验
	for _, c := range []collect.Collector{
		antigravity.NewCLICollector(dirs[model.ClientAntigravityCLI]),
		antigravity.NewAppCollector(dirs[model.ClientAntigravityApp]),
		codex.NewCollector(dirs[model.ClientCodex]),
		claudecode.NewCollector(dirs[model.ClientClaudeCode]),
	} {
		ok, err := VerifyIdempotent(ctx, c)
		if err != nil || !ok {
			t.Fatalf("%s idempotent check failed: ok=%v err=%v", c.Client(), ok, err)
		}
	}
}

// TestRealLocalData 仅在显式设置 TOKSHARE_VERIFY_REAL=1 时对本机真实数据执行只读全量验证。
// 严格只输出聚合计数与百分比，绝不输出任何邮箱、路径、域名、KEY 或对话内容。
func TestRealLocalData(t *testing.T) {
	if os.Getenv("TOKSHARE_VERIFY_REAL") == "" {
		t.Skip("set TOKSHARE_VERIFY_REAL=1 to run read-only verification against local machine data")
	}
	ctx := context.Background()
	rep, err := RunDoctor(ctx, nil)
	if err != nil {
		t.Fatalf("RunDoctor failed: %v", err)
	}
	for _, c := range rep.Clients {
		hasAcc := c.Account != nil
		accKind := ""
		if hasAcc {
			accKind = string(c.Account.Kind)
		}
		t.Logf("client=%s sources=%d raw_events=%d unique_events=%d obs=%d parse_errs=%d total_tokens=%d (in=%d cr=%d cw5m=%d cw1h=%d out=%d reason=%d) account_detected=%v kind=%s switches=%d",
			c.Client, c.Sources, c.RawEvents, c.UniqueEvents, c.Observations, c.ParseErrors,
			c.Tokens.Total(), c.Tokens.Input, c.Tokens.CacheRead, c.Tokens.CacheWrite5m, c.Tokens.CacheWrite1h, c.Tokens.Output, c.Tokens.Reasoning,
			hasAcc, accKind, c.Switches)
	}
	ac := rep.AntigravityCheck
	t.Logf("antigravity_gen_metadata: sessions=%d dbs=%d tr_events=%d gm_rows=%d matched=%d (tr=%.2f%% gm=%.2f%%) tr_only=%d (checkpoint=%d) gm_only=%d thinking_eq_output=%d/%d",
		ac.Sessions, ac.DBsWithGenMetadata, ac.TranscriptEvents, ac.GenMetadataRows, ac.MatchedRows,
		ac.MatchRateTranscript*100, ac.MatchRateGenMetadata*100, ac.TranscriptOnlyTotal, ac.TranscriptOnlyCheckpt, ac.GenMetadataOnlyTotal,
		ac.ThinkingMatchesOutput, ac.GenMetadataRows)

	cc := rep.ClaudeDedupCheck
	t.Logf("claude_dedup: files=%d raw_rows=%d synth_zero=%d collector_batch_events=%d unique_events=%d dup_rows=%d cross_file_ids=%d intermediate_diff_ids=%d raw_tokens=%d dedup_tokens=%d matches=%v",
		cc.Files, cc.RawUsageRows, cc.SyntheticZeroRows, cc.CollectorEvents, cc.UniqueEvents, cc.DuplicateRows,
		cc.CrossFileDupIDs, cc.IntermediateDiffIDs, cc.TotalTokensRaw, cc.TotalTokensDedup, cc.CollectorMatchesDedup)
	if !cc.CollectorMatchesDedup {
		t.Fatal("claude collector result did not match independent global dedup")
	}

	// 四端重跑两遍事件集合完全一致
	for _, c := range []collect.Collector{
		antigravity.NewCLICollector(""),
		antigravity.NewAppCollector(""),
		codex.NewCollector(""),
		claudecode.NewCollector(""),
	} {
		ok, err := VerifyIdempotent(ctx, c)
		if err != nil || !ok {
			t.Fatalf("%s real-data idempotent check failed: ok=%v err=%v", c.Client(), ok, err)
		}
		t.Logf("idempotent_2x client=%s ok=%v", c.Client(), ok)
	}
}
