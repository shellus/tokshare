// Package claudecode 实现 Claude Code 采集器与账号来源。
package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"tokshare/internal/collect"
	"tokshare/internal/collect/jsonl"
	"tokshare/internal/model"
)

const (
	// ParserVersion 在解析输出语义变更时递增。
	ParserVersion = 1

	// FollowsAccountSwitch 与 SessionProvesAccount 暴露给归属模块。
	// gvm 实测 Claude Code 2.1.333 在 OAuth 与 settings.json env 切换时旧会话立即跟随新账号；
	// API 模式下 statusLine hook 继承环境变量可证明会话账号。
	FollowsAccountSwitch = true
	SessionProvesAccount = true

	maxBatchEvents = 500
)

// DefaultDir 返回 Claude Code 默认数据目录：优先 CLAUDE_CONFIG_DIR，否则 ~/.claude。
func DefaultDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); env != "" {
		return filepath.Abs(env)
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".claude"), nil
}

// Collector 实现 Claude Code projects/**/*.jsonl 采集。
type Collector struct {
	root string
}

// NewCollector 构造 Claude Code 采集器；root 为空时使用默认目录。
func NewCollector(root string) *Collector {
	return &Collector{root: root}
}

func (c *Collector) Client() model.Client          { return model.ClientClaudeCode }
func (c *Collector) ParserVersion() int            { return ParserVersion }
func (c *Collector) Policy() collect.AccountPolicy { return collect.PolicyOf(model.ClientClaudeCode) }

func (c *Collector) resolveRoot() (string, error) {
	if c.root != "" {
		return c.root, nil
	}
	return DefaultDir()
}

// Discover 发现 projects/**/*.jsonl（包含主会话与 subagents/*.jsonl）。
func (c *Collector) Discover(ctx context.Context) ([]collect.Source, error) {
	root, err := c.resolveRoot()
	if err != nil {
		return nil, err
	}
	projDir := filepath.Join(root, "projects")
	if _, err := os.Stat(projDir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	var sources []collect.Source
	err = filepath.WalkDir(projDir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		sources = append(sources, collect.Source{
			Path:    p,
			Size:    fi.Size(),
			ModTime: fi.ModTime().UnixMilli(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].Path < sources[j].Path })
	return sources, nil
}

type cursorState struct {
	PrefixHash   string `json:"p,omitempty"`
	SessionID    string `json:"sid,omitempty"`
	SessionStart int64  `json:"ss,omitempty"`
}

type claudeLine struct {
	Type      string         `json:"type"`
	UUID      string         `json:"uuid"`
	Timestamp string         `json:"timestamp"`
	SessionID string         `json:"sessionId"`
	Version   string         `json:"version"`
	Message   *claudeMessage `json:"message"`
}

type claudeMessage struct {
	ID    string       `json:"id"`
	Model string       `json:"model"`
	Usage *claudeUsage `json:"usage"`
}

type claudeUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheCreation            *struct {
		Ephemeral5m int64 `json:"ephemeral_5m_input_tokens"`
		Ephemeral1h int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
	OutputTokensDetails *struct {
		ThinkingTokens int64 `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

// Read 从游标增量读取单个 Claude Code 会话 JSONL。
// 同批次内相同 event_id 按分量取较大值合并；跨批次/跨文件由本地库与服务端按同规则全局合并。
func (c *Collector) Read(ctx context.Context, src collect.Source, cur collect.Cursor, emit func(collect.Batch) error) error {
	var st cursorState
	if len(cur.State) > 0 {
		_ = json.Unmarshal(cur.State, &st)
	}

	f, hdr, skip, err := jsonl.OpenAndSeek(src, cur, st.PrefixHash)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if hdr.Reset {
		st = cursorState{}
	}

	if skip {
		if f != nil {
			f.Close()
		}
		return nil
	}
	if f == nil {
		rawState, _ := json.Marshal(st)
		return emit(collect.Batch{
			Cursor: collect.Cursor{Path: hdr.Path, Size: hdr.Size, ModTime: hdr.ModTime, Offset: 0, State: rawState},
		})
	}
	defer f.Close()

	fallbackSID := strings.TrimSuffix(filepath.Base(src.Path), filepath.Ext(src.Path))

	var events []collect.RawEvent
	eventIndex := make(map[string]int)
	var parseErrs int
	lastEmittedOffset := hdr.Offset

	flush := func(offset int64) error {
		st.PrefixHash = jsonl.PrefixHashAt(f, offset)
		rawState, _ := json.Marshal(st)
		b := collect.Batch{
			Events:      events,
			ParseErrors: parseErrs,
			Cursor: collect.Cursor{
				Path:    hdr.Path,
				Size:    hdr.Size,
				ModTime: hdr.ModTime,
				Offset:  offset,
				State:   rawState,
			},
		}
		if err := emit(b); err != nil {
			return err
		}
		events = nil
		eventIndex = make(map[string]int)
		parseErrs = 0
		lastEmittedOffset = offset
		return nil
	}

	finalOffset, err := jsonl.ScanLines(ctx, f, hdr.Offset, func(line []byte, nextOffset int64) error {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			return nil
		}
		var row claudeLine
		if uerr := json.Unmarshal(trimmed, &row); uerr != nil {
			parseErrs++
			return nil
		}
		if sid := strings.TrimSpace(row.SessionID); sid != "" {
			st.SessionID = sid
		}
		ts := parseTimestamp(row.Timestamp)
		if ts > 0 && (st.SessionStart == 0 || ts < st.SessionStart) {
			st.SessionStart = ts
		}
		if row.Message == nil || row.Message.Usage == nil {
			return nil
		}

		u := row.Message.Usage
		var cw5m, cw1h int64
		if u.CacheCreation != nil && (u.CacheCreation.Ephemeral5m > 0 || u.CacheCreation.Ephemeral1h > 0) {
			cw5m = nonNeg(u.CacheCreation.Ephemeral5m)
			cw1h = nonNeg(u.CacheCreation.Ephemeral1h)
		} else if u.CacheCreationInputTokens > 0 {
			cw5m = nonNeg(u.CacheCreationInputTokens)
		}
		var thinking int64
		if u.OutputTokensDetails != nil {
			thinking = nonNeg(u.OutputTokensDetails.ThinkingTokens)
		}
		tok := model.Tokens{
			Input:        nonNeg(u.InputTokens),
			CacheRead:    nonNeg(u.CacheReadInputTokens),
			CacheWrite5m: cw5m,
			CacheWrite1h: cw1h,
			Output:       nonNeg(u.OutputTokens),
			Reasoning:    thinking,
		}
		modelName := strings.TrimSpace(row.Message.Model)
		// 跳过 <synthetic> 全 0 占位行与全 0 无效行
		if modelName == "<synthetic>" && tok.Total() == 0 {
			return nil
		}
		if tok.Total() == 0 && tok.Reasoning == 0 {
			return nil
		}

		eventID := strings.TrimSpace(row.Message.ID)
		if eventID == "" {
			eventID = strings.TrimSpace(row.UUID)
		}
		if eventID == "" {
			parseErrs++
			return nil
		}

		sid := st.SessionID
		if sid == "" {
			sid = fallbackSID
		}
		ev := collect.RawEvent{
			Event: model.Event{
				EventID:       eventID,
				TS:            ts,
				Client:        model.ClientClaudeCode,
				ClientVersion: strings.TrimSpace(row.Version),
				ParserVersion: ParserVersion,
				Confidence:    model.ConfidenceUnknown,
				Model:         modelName,
				Session:       model.SessionHash(sid),
				Tokens:        tok,
			},
			SessionID:    sid,
			SessionStart: st.SessionStart,
			SourcePath:   src.Path,
		}

		if idx, exists := eventIndex[eventID]; exists {
			prev := events[idx]
			prev.Event.Tokens = prev.Event.Tokens.Max(ev.Event.Tokens)
			if prev.Event.TS == 0 && ev.Event.TS > 0 {
				prev.Event.TS = ev.Event.TS
			}
			if ev.Event.Model != "" && ev.Event.Model != "<synthetic>" {
				prev.Event.Model = ev.Event.Model
			}
			events[idx] = prev
		} else {
			eventIndex[eventID] = len(events)
			events = append(events, ev)
		}

		if len(events) >= maxBatchEvents {
			return flush(nextOffset)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(events) > 0 || parseErrs > 0 || finalOffset != lastEmittedOffset || hdr.Reset {
		return flush(finalOffset)
	}
	return nil
}

func parseTimestamp(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.UTC().UnixMilli()
}

func nonNeg(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}
