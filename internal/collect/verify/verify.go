// Package verify 提供供 tokshare doctor 与自动化验证使用的本机只读统计和交叉核对函数：
// - 四客户端采集汇总与重跑幂等校验
// - Antigravity CLI transcript 与 conversations/*.db gen_metadata 吻合率核对
// - Claude Code 采集结果与全局去重结果核对
package verify

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"tokshare/internal/collect"
	"tokshare/internal/collect/antigravity"
	"tokshare/internal/collect/claudecode"
	"tokshare/internal/collect/codex"
	"tokshare/internal/model"
	"tokshare/internal/sqlitedb"
)

// ClientSummary 是单个客户端全量只读扫描后的统计摘要。
type ClientSummary struct {
	Client       model.Client   `json:"client"`
	Sources      int            `json:"sources"`
	RawEvents    int            `json:"raw_events"`
	UniqueEvents int            `json:"unique_events"`
	Observations int            `json:"observations"`
	ParseErrors  int            `json:"parse_errors"`
	Tokens       model.Tokens   `json:"tokens"`
	Account      *model.Account `json:"account,omitempty"`
	Switches     int            `json:"switches,omitempty"`
}

// AntigravityCheck 是 Antigravity CLI transcript 与 gen_metadata 的逐会话多重集核对结果。
type AntigravityCheck struct {
	Sessions              int     `json:"sessions"`
	DBsWithGenMetadata    int     `json:"dbs_with_gen_metadata"`
	TranscriptEvents      int     `json:"transcript_events"`
	GenMetadataRows       int     `json:"gen_metadata_rows"`
	MatchedRows           int     `json:"matched_rows"`
	TranscriptOnlyTotal   int     `json:"transcript_only_total"`
	TranscriptOnlyCheckpt int     `json:"transcript_only_checkpoint"`
	GenMetadataOnlyTotal  int     `json:"gen_metadata_only_total"`
	MatchRateTranscript   float64 `json:"match_rate_transcript"`
	MatchRateGenMetadata  float64 `json:"match_rate_gen_metadata"`
	ThinkingMatchesOutput int     `json:"thinking_matches_output"`
}

// ClaudeDedupCheck 是 Claude Code 原始日志与全局去重结果的核对报告。
type ClaudeDedupCheck struct {
	Files                 int   `json:"files"`
	RawUsageRows          int   `json:"raw_usage_rows"`
	SyntheticZeroRows     int   `json:"synthetic_zero_rows"`
	CollectorEvents       int   `json:"collector_events"`
	UniqueEvents          int   `json:"unique_events"`
	DuplicateRows         int   `json:"duplicate_rows"`
	CrossFileDupIDs       int   `json:"cross_file_dup_ids"`
	IntermediateDiffIDs   int   `json:"intermediate_diff_ids"`
	TotalTokensRaw        int64 `json:"total_tokens_raw"`
	TotalTokensDedup      int64 `json:"total_tokens_dedup"`
	CollectorMatchesDedup bool  `json:"collector_matches_dedup"`
}

// DoctorReport 汇总 tokshare doctor 所需的四端统计与核对结论。
type DoctorReport struct {
	Clients          []ClientSummary   `json:"clients"`
	AntigravityCheck *AntigravityCheck `json:"antigravity_check,omitempty"`
	ClaudeDedupCheck *ClaudeDedupCheck `json:"claude_dedup_check,omitempty"`
}

// RunDoctor 使用给定的各客户端数据目录覆盖项（可为 nil，缺省取各客户端默认目录）运行全量只读统计与核对。
func RunDoctor(ctx context.Context, dirs map[model.Client]string) (*DoctorReport, error) {
	dirOf := func(c model.Client) string {
		if dirs == nil {
			return ""
		}
		return dirs[c]
	}

	cliRoot := dirOf(model.ClientAntigravityCLI)
	appRoot := dirOf(model.ClientAntigravityApp)
	codexRoot := dirOf(model.ClientCodex)
	claudeRoot := dirOf(model.ClientClaudeCode)

	specs := []struct {
		c   collect.Collector
		acc collect.AccountSource
		sw  collect.SwitchLog
	}{
		{antigravity.NewCLICollector(cliRoot), antigravity.NewCLIAccountSource(cliRoot), antigravity.NewCLISwitchLog(cliRoot)},
		{antigravity.NewAppCollector(appRoot), antigravity.NewAppAccountSource(appRoot), nil},
		{codex.NewCollector(codexRoot), codex.NewAccountSource(codexRoot), nil},
		{claudecode.NewCollector(claudeRoot), claudecode.NewAccountSource(claudeRoot), nil},
	}

	rep := &DoctorReport{}
	for _, sp := range specs {
		sum, err := SummarizeCollector(ctx, sp.c, sp.acc, sp.sw)
		if err != nil {
			return nil, fmt.Errorf("%s 统计失败: %w", sp.c.Client(), err)
		}
		rep.Clients = append(rep.Clients, *sum)
	}

	agyChk, err := CheckAntigravityGenMetadata(ctx, cliRoot)
	if err != nil {
		return nil, fmt.Errorf("Antigravity gen_metadata 核对失败: %w", err)
	}
	rep.AntigravityCheck = agyChk

	claudeChk, err := CheckClaudeDedup(ctx, claudeRoot)
	if err != nil {
		return nil, fmt.Errorf("Claude 去重核对失败: %w", err)
	}
	rep.ClaudeDedupCheck = claudeChk
	return rep, nil
}

// CollectAll 全量运行单个采集器并返回按 event_id 全局合并后的事件表、观测切片与原始计数。
func CollectAll(ctx context.Context, c collect.Collector) (events map[string]model.Event, obs []collect.RawObservation, sources, rawEvents, parseErrs int, err error) {
	srcs, err := c.Discover(ctx)
	if err != nil {
		return nil, nil, 0, 0, 0, err
	}
	sources = len(srcs)
	events = make(map[string]model.Event)
	for _, src := range srcs {
		if err := c.Read(ctx, src, collect.Cursor{}, func(b collect.Batch) error {
			parseErrs += b.ParseErrors
			obs = append(obs, b.Observations...)
			for _, re := range b.Events {
				rawEvents++
				mergeEvent(events, re.Event)
			}
			return nil
		}); err != nil {
			return nil, nil, sources, rawEvents, parseErrs, err
		}
	}
	return events, obs, sources, rawEvents, parseErrs, nil
}

func mergeEvent(m map[string]model.Event, ev model.Event) {
	prev, exists := m[ev.EventID]
	if !exists {
		m[ev.EventID] = ev
		return
	}
	// 全客户端统一：同 event_id、同 parser_version 按 model.Tokens.Max 整条取舍（与到达顺序无关）
	prev.Tokens = prev.Tokens.Max(ev.Tokens)
	if prev.TS == 0 && ev.TS > 0 {
		prev.TS = ev.TS
	}
	if (prev.Model == "" && ev.Model != "") || (prev.ModelInferred && !ev.ModelInferred && ev.Model != "") || (prev.Model == "<synthetic>" && ev.Model != "" && ev.Model != "<synthetic>") {
		prev.Model = ev.Model
		prev.ModelInferred = ev.ModelInferred
	}
	m[ev.EventID] = prev
}

// SummarizeCollector 全量统计单个采集器的源文件数、事件数、token 合计、账号与切换记录。
func SummarizeCollector(ctx context.Context, c collect.Collector, accSrc collect.AccountSource, swLog collect.SwitchLog) (*ClientSummary, error) {
	events, obs, sources, rawEvents, parseErrs, err := CollectAll(ctx, c)
	if err != nil {
		return nil, err
	}
	var totals model.Tokens
	for _, ev := range events {
		totals.Input += ev.Input
		totals.CacheRead += ev.CacheRead
		totals.CacheWrite5m += ev.CacheWrite5m
		totals.CacheWrite1h += ev.CacheWrite1h
		totals.Output += ev.Output
		totals.Reasoning += ev.Reasoning
	}
	sum := &ClientSummary{
		Client:       c.Client(),
		Sources:      sources,
		RawEvents:    rawEvents,
		UniqueEvents: len(events),
		Observations: len(obs),
		ParseErrors:  parseErrs,
		Tokens:       totals,
	}
	if accSrc != nil {
		if acc, aerr := accSrc.Current(ctx); aerr == nil {
			sum.Account = acc
		}
	}
	if swLog != nil {
		if sws, serr := swLog.Switches(ctx, 0); serr == nil {
			sum.Switches = len(sws)
		}
	}
	return sum, nil
}

// VerifyIdempotent 连续全量运行两遍采集器，确认两次产出的去重事件集合与观测完全一致。
func VerifyIdempotent(ctx context.Context, c collect.Collector) (bool, error) {
	ev1, obs1, _, _, _, err := CollectAll(ctx, c)
	if err != nil {
		return false, err
	}
	ev2, obs2, _, _, _, err := CollectAll(ctx, c)
	if err != nil {
		return false, err
	}
	return reflect.DeepEqual(ev1, ev2) && reflect.DeepEqual(obs1, obs2), nil
}

type tokenTriplet struct {
	in, cache, out int64
}

// CheckAntigravityGenMetadata 将 Antigravity CLI 采集结果与 conversations/<会话>.db 的 gen_metadata 只读交叉核对。
func CheckAntigravityGenMetadata(ctx context.Context, root string) (*AntigravityCheck, error) {
	if root == "" {
		var err error
		root, err = antigravity.DefaultCLIDir()
		if err != nil {
			return nil, err
		}
	}
	c := antigravity.NewCLICollector(root)
	srcs, err := c.Discover(ctx)
	if err != nil {
		return nil, err
	}

	chk := &AntigravityCheck{Sessions: len(srcs)}
	convDir := filepath.Join(root, "conversations")

	for _, src := range srcs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// 单会话采集
		sessEvents := make(map[string]model.Event)
		var sid string
		if err := c.Read(ctx, src, collect.Cursor{}, func(b collect.Batch) error {
			for _, re := range b.Events {
				if sid == "" {
					sid = re.SessionID
				}
				sessEvents[re.Event.EventID] = re.Event
			}
			return nil
		}); err != nil {
			return nil, err
		}
		if sid == "" {
			// 从路径回退提取会话 ID
			sid = filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(src.Path))))
		}

		// 记录每个 token 三元组中 CHECKPOINT 的数量，便于解释 transcript-only 差异
		checkptTriplets := countCheckpointTriplets(src.Path)

		trBag := make(map[tokenTriplet]int)
		for _, ev := range sessEvents {
			trBag[tokenTriplet{ev.Input, ev.CacheRead, ev.Output}]++
		}
		chk.TranscriptEvents += len(sessEvents)

		gmBag := make(map[tokenTriplet]int)
		dbPath := filepath.Join(convDir, sid+".db")
		if _, statErr := os.Stat(dbPath); statErr == nil {
			rows, thinkOK, dberr := readGenMetadataDB(ctx, dbPath)
			if dberr == nil && len(rows) > 0 {
				chk.DBsWithGenMetadata++
				chk.GenMetadataRows += len(rows)
				chk.ThinkingMatchesOutput += thinkOK
				for _, r := range rows {
					gmBag[r]++
				}
			}
		}

		// 逐会话计算多重集交集与差集
		for k, trCnt := range trBag {
			gmCnt := gmBag[k]
			matched := min(trCnt, gmCnt)
			chk.MatchedRows += matched
			if trCnt > gmCnt {
				extra := trCnt - gmCnt
				chk.TranscriptOnlyTotal += extra
				if cp := checkptTriplets[k]; cp > 0 {
					chk.TranscriptOnlyCheckpt += min(extra, cp)
				}
			}
		}
		for k, gmCnt := range gmBag {
			trCnt := trBag[k]
			if gmCnt > trCnt {
				chk.GenMetadataOnlyTotal += gmCnt - trCnt
			}
		}
	}

	if chk.TranscriptEvents > 0 {
		chk.MatchRateTranscript = float64(chk.MatchedRows) / float64(chk.TranscriptEvents)
	}
	if chk.GenMetadataRows > 0 {
		chk.MatchRateGenMetadata = float64(chk.MatchedRows) / float64(chk.GenMetadataRows)
	}
	return chk, nil
}

func countCheckpointTriplets(path string) map[tokenTriplet]int {
	out := make(map[tokenTriplet]int)
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	byStep := make(map[int64]struct {
		isCP bool
		trip tokenTriplet
	})
	br := bufio.NewReader(f)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			var row struct {
				StepIndex *int64 `json:"step_index"`
				Type      string `json:"type"`
				In        int64  `json:"input_tokens"`
				Cache     int64  `json:"cache_read_tokens"`
				Out       *int64 `json:"output_tokens"`
			}
			if json.Unmarshal(bytes.TrimSpace(line), &row) == nil && row.StepIndex != nil && row.Out != nil {
				byStep[*row.StepIndex] = struct {
					isCP bool
					trip tokenTriplet
				}{
					isCP: row.Type == "CHECKPOINT",
					trip: tokenTriplet{row.In, row.Cache, *row.Out},
				}
			}
		}
		if errors.Is(err, io.EOF) || err != nil {
			break
		}
	}
	for _, v := range byStep {
		if v.isCP {
			out[v.trip]++
		}
	}
	return out
}

func readGenMetadataDB(ctx context.Context, dbPath string) ([]tokenTriplet, int, error) {
	db, err := sqlitedb.OpenReadOnly(dbPath)
	if err != nil {
		return nil, 0, err
	}
	defer db.Close()

	rows, err := db.QueryContext(ctx, "SELECT data FROM gen_metadata")
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []tokenTriplet
	var thinkMatch int
	for rows.Next() {
		var blob []byte
		if err := rows.Scan(&blob); err != nil {
			continue
		}
		trip, f9, f10, ok := decodeGenMetadataTokens(blob)
		if !ok {
			continue
		}
		out = append(out, trip)
		if f9+f10 == trip.out {
			thinkMatch++
		}
	}
	return out, thinkMatch, rows.Err()
}

// decodeGenMetadataTokens 解码 gen_metadata protobuf 中 field 1 -> field 4 的用量 varint。
// 字段编号经实机 3152 条记录核对：2=input, 3=output, 5=cache_read, 9=thinking, 10=visible_output。
func decodeGenMetadataTokens(blob []byte) (trip tokenTriplet, f9, f10 int64, ok bool) {
	top, err := decodeProtoFields(blob)
	if err != nil || len(top[1]) == 0 {
		return tokenTriplet{}, 0, 0, false
	}
	m1, err := decodeProtoFields(top[1][0].raw)
	if err != nil || len(m1[4]) == 0 {
		return tokenTriplet{}, 0, 0, false
	}
	u, err := decodeProtoFields(m1[4][0].raw)
	if err != nil {
		return tokenTriplet{}, 0, 0, false
	}
	getVarint := func(fn uint64) int64 {
		if vs := u[fn]; len(vs) > 0 && vs[0].wireType == 0 {
			return int64(vs[0].varint)
		}
		return 0
	}
	trip = tokenTriplet{
		in:    getVarint(2),
		cache: getVarint(5),
		out:   getVarint(3),
	}
	return trip, getVarint(9), getVarint(10), true
}

type protoVal struct {
	wireType uint64
	varint   uint64
	raw      []byte
}

func decodeProtoFields(buf []byte) (map[uint64][]protoVal, error) {
	fields := make(map[uint64][]protoVal)
	pos := 0
	for pos < len(buf) {
		tag, n := readVarint(buf[pos:])
		if n <= 0 {
			return nil, errors.New("truncated varint tag")
		}
		pos += n
		fn := tag >> 3
		wt := tag & 7
		switch wt {
		case 0:
			v, m := readVarint(buf[pos:])
			if m <= 0 {
				return nil, errors.New("truncated varint value")
			}
			pos += m
			fields[fn] = append(fields[fn], protoVal{wireType: 0, varint: v})
		case 1:
			if pos+8 > len(buf) {
				return nil, errors.New("truncated fixed64")
			}
			pos += 8
		case 2:
			ln, m := readVarint(buf[pos:])
			if m <= 0 || pos+m+int(ln) > len(buf) {
				return nil, errors.New("truncated bytes")
			}
			pos += m
			raw := buf[pos : pos+int(ln)]
			pos += int(ln)
			fields[fn] = append(fields[fn], protoVal{wireType: 2, raw: raw})
		case 5:
			if pos+4 > len(buf) {
				return nil, errors.New("truncated fixed32")
			}
			pos += 4
		default:
			return nil, fmt.Errorf("unsupported wire type %d", wt)
		}
	}
	return fields, nil
}

func readVarint(b []byte) (uint64, int) {
	var x uint64
	var s uint
	for i, c := range b {
		if i == 10 {
			return 0, -1
		}
		if c < 0x80 {
			return x | uint64(c)<<s, i + 1
		}
		x |= uint64(c&0x7f) << s
		s += 7
	}
	return 0, 0
}

// CheckClaudeDedup 独立扫描 Claude Code 原始日志做全局去重，并与 claudecode.Collector 输出交叉核对。
func CheckClaudeDedup(ctx context.Context, root string) (*ClaudeDedupCheck, error) {
	if root == "" {
		var err error
		root, err = claudecode.DefaultDir()
		if err != nil {
			return nil, err
		}
	}
	c := claudecode.NewCollector(root)
	collected, _, _, rawBatchEvents, _, err := CollectAll(ctx, c)
	if err != nil {
		return nil, err
	}

	chk := &ClaudeDedupCheck{
		CollectorEvents: rawBatchEvents,
	}

	projDir := filepath.Join(root, "projects")
	if _, err := os.Stat(projDir); errors.Is(err, os.ErrNotExist) {
		chk.CollectorMatchesDedup = len(collected) == 0
		return chk, nil
	}

	refDedup := make(map[string]model.Tokens)
	idFiles := make(map[string]map[string]struct{})
	idDistinct := make(map[string]map[model.Tokens]struct{})

	err = filepath.WalkDir(projDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		chk.Files++
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		br := bufio.NewReader(f)
		for {
			line, rerr := br.ReadBytes('\n')
			if len(line) > 0 && line[len(line)-1] == '\n' {
				var row struct {
					UUID    string `json:"uuid"`
					Message *struct {
						ID    string `json:"id"`
						Model string `json:"model"`
						Usage *struct {
							In            int64 `json:"input_tokens"`
							CacheRead     int64 `json:"cache_read_input_tokens"`
							CacheCreate   int64 `json:"cache_creation_input_tokens"`
							Out           int64 `json:"output_tokens"`
							CacheCreation *struct {
								E5m int64 `json:"ephemeral_5m_input_tokens"`
								E1h int64 `json:"ephemeral_1h_input_tokens"`
							} `json:"cache_creation"`
							OutDetails *struct {
								Thinking int64 `json:"thinking_tokens"`
							} `json:"output_tokens_details"`
						} `json:"usage"`
					} `json:"message"`
				}
				if json.Unmarshal(bytes.TrimSpace(line), &row) == nil && row.Message != nil && row.Message.Usage != nil {
					u := row.Message.Usage
					var cw5m, cw1h, think int64
					if u.CacheCreation != nil && (u.CacheCreation.E5m > 0 || u.CacheCreation.E1h > 0) {
						cw5m, cw1h = max(0, u.CacheCreation.E5m), max(0, u.CacheCreation.E1h)
					} else if u.CacheCreate > 0 {
						cw5m = u.CacheCreate
					}
					if u.OutDetails != nil {
						think = max(0, u.OutDetails.Thinking)
					}
					tok := model.Tokens{
						Input:        max(0, u.In),
						CacheRead:    max(0, u.CacheRead),
						CacheWrite5m: cw5m,
						CacheWrite1h: cw1h,
						Output:       max(0, u.Out),
						Reasoning:    think,
					}
					if strings.TrimSpace(row.Message.Model) == "<synthetic>" && tok.Total() == 0 {
						chk.SyntheticZeroRows++
						goto nextLine
					}
					if tok.Total() == 0 && tok.Reasoning == 0 {
						goto nextLine
					}
					id := strings.TrimSpace(row.Message.ID)
					if id == "" {
						id = strings.TrimSpace(row.UUID)
					}
					if id == "" {
						goto nextLine
					}
					chk.RawUsageRows++
					chk.TotalTokensRaw += tok.Total()

					if prev, ok := refDedup[id]; ok {
						refDedup[id] = prev.Max(tok)
					} else {
						refDedup[id] = tok
					}
					if idFiles[id] == nil {
						idFiles[id] = make(map[string]struct{})
					}
					idFiles[id][p] = struct{}{}
					if idDistinct[id] == nil {
						idDistinct[id] = make(map[model.Tokens]struct{})
					}
					idDistinct[id][tok] = struct{}{}
				}
			}
		nextLine:
			if errors.Is(rerr, io.EOF) || rerr != nil {
				break
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	chk.UniqueEvents = len(refDedup)
	chk.DuplicateRows = chk.RawUsageRows - chk.UniqueEvents
	for _, fs := range idFiles {
		if len(fs) > 1 {
			chk.CrossFileDupIDs++
		}
	}
	for _, ds := range idDistinct {
		if len(ds) > 1 {
			chk.IntermediateDiffIDs++
		}
	}
	for _, tok := range refDedup {
		chk.TotalTokensDedup += tok.Total()
	}

	// 校验采集器去重后结果与独立参考去重完全一致
	matches := len(collected) == len(refDedup)
	if matches {
		for id, tok := range refDedup {
			ev, ok := collected[id]
			if !ok || ev.Tokens != tok {
				matches = false
				break
			}
		}
	}
	chk.CollectorMatchesDedup = matches
	return chk, nil
}
