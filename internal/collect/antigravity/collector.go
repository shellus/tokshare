// Package antigravity 实现 Antigravity CLI 与 App 2.0 两个采集器、账号来源与 CLI 切换日志。
// CLI 与 App 共享同一份 transcript.jsonl 解析逻辑。
package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	// CLIFollowsAccountSwitch 与 CLISessionProvesAccount 暴露给归属模块。
	// 换账号跟随行为未实测（不改动真实账号登录态），采用不跟随的保守默认。
	CLIFollowsAccountSwitch = false
	CLISessionProvesAccount = true

	// AppFollowsAccountSwitch 与 AppSessionProvesAccount 暴露给归属模块。
	AppFollowsAccountSwitch = false
	AppSessionProvesAccount = false

	maxBatchEvents = 500
)

// DefaultCLIDir 返回 Antigravity CLI 默认数据目录（~/.gemini/antigravity-cli）。
func DefaultCLIDir() (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".gemini", "antigravity-cli"), nil
}

// DefaultAppDir 返回 Antigravity App 默认数据目录（~/.gemini/antigravity）。
func DefaultAppDir() (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".gemini", "antigravity"), nil
}

// Collector 实现 Antigravity CLI 或 App 的 transcript.jsonl 采集。
type Collector struct {
	client model.Client
	root   string
}

// NewCLICollector 构造 Antigravity CLI 采集器；root 为空时使用默认目录。
func NewCLICollector(root string) *Collector {
	return &Collector{client: model.ClientAntigravityCLI, root: root}
}

// NewAppCollector 构造 Antigravity App 采集器；root 为空时使用默认目录。
func NewAppCollector(root string) *Collector {
	return &Collector{client: model.ClientAntigravityApp, root: root}
}

func (c *Collector) Client() model.Client { return c.client }
func (c *Collector) ParserVersion() int   { return ParserVersion }

// Policy 返回该客户端的账号切换与会话自证规则。
func (c *Collector) Policy() collect.AccountPolicy { return collect.PolicyOf(c.client) }

func (c *Collector) resolveRoot() (string, error) {
	if c.root != "" {
		return c.root, nil
	}
	if c.client == model.ClientAntigravityApp {
		return DefaultAppDir()
	}
	return DefaultCLIDir()
}

// Discover 发现所有 brain/<session>/.system_generated/logs/transcript.jsonl，忽略 transcript_full.jsonl。
func (c *Collector) Discover(ctx context.Context) ([]collect.Source, error) {
	root, err := c.resolveRoot()
	if err != nil {
		return nil, err
	}
	brainDir := filepath.Join(root, "brain")
	entries, err := os.ReadDir(brainDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var sources []collect.Source
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(brainDir, e.Name(), ".system_generated", "logs", "transcript.jsonl")
		fi, err := os.Stat(p)
		if err != nil || fi.IsDir() {
			continue
		}
		sources = append(sources, collect.Source{
			Path:    p,
			Size:    fi.Size(),
			ModTime: fi.ModTime().UnixMilli(),
		})
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].Path < sources[j].Path })
	return sources, nil
}

type cursorState struct {
	PrefixHash   string `json:"p,omitempty"`
	SessionStart int64  `json:"ss,omitempty"`
	LastModel    string `json:"lm,omitempty"`
}

type transcriptRow struct {
	StepIndex       *int64 `json:"step_index"`
	Type            string `json:"type"`
	CreatedAt       string `json:"created_at"`
	Timestamp       string `json:"timestamp"`
	Model           string `json:"model"`
	InputTokens     *int64 `json:"input_tokens"`
	CacheReadTokens *int64 `json:"cache_read_tokens"`
	OutputTokens    *int64 `json:"output_tokens"`
}

// Read 从游标增量读取单个 transcript.jsonl，仅处理以换行结尾的完整行。
// 同 step_index 在同一批次重复出现时保留后出现的值。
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
		// 文件被截断为 0 字节，推进游标回 0
		rawState, _ := json.Marshal(st)
		return emit(collect.Batch{
			Cursor: collect.Cursor{
				Path:    hdr.Path,
				Size:    hdr.Size,
				ModTime: hdr.ModTime,
				Offset:  0,
				State:   rawState,
			},
		})
	}
	defer f.Close()

	sessionID := sessionIDFromTranscriptPath(src.Path)
	sessionHash := model.SessionHash(sessionID)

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
		var row transcriptRow
		if uerr := json.Unmarshal(trimmed, &row); uerr != nil {
			parseErrs++
			return nil
		}
		ts := parseTimestamp(row.CreatedAt)
		if ts == 0 {
			ts = parseTimestamp(row.Timestamp)
		}
		if ts > 0 && (st.SessionStart == 0 || ts < st.SessionStart) {
			st.SessionStart = ts
		}
		if row.OutputTokens == nil {
			return nil
		}
		if row.StepIndex == nil {
			parseErrs++
			return nil
		}

		modelName := strings.TrimSpace(row.Model)
		modelInferred := false
		if modelName != "" {
			st.LastModel = modelName
		} else if st.LastModel != "" {
			modelName = st.LastModel
			modelInferred = true
		}

		eventID := fmt.Sprintf("%s:%s:%d", c.client, sessionID, *row.StepIndex)
		ev := collect.RawEvent{
			Event: model.Event{
				EventID:       eventID,
				TS:            ts,
				Client:        c.client,
				ParserVersion: ParserVersion,
				Confidence:    model.ConfidenceUnknown,
				Model:         modelName,
				ModelInferred: modelInferred,
				Session:       sessionHash,
				Tokens: model.Tokens{
					Input:     nonNegPtr(row.InputTokens),
					CacheRead: nonNegPtr(row.CacheReadTokens),
					Output:    nonNegPtr(row.OutputTokens),
					// 实测思考 token 已含于 output_tokens，transcript 无独立字段。
					Reasoning: 0,
				},
			},
			SessionID:    sessionID,
			SessionStart: st.SessionStart,
			SourcePath:   src.Path,
		}

		// 同 step_index 重复时按 model.Tokens.Max 整条取舍，与本地库和服务端合并语义完全一致
		if idx, exists := eventIndex[eventID]; exists {
			prev := events[idx]
			prev.Event.Tokens = prev.Event.Tokens.Max(ev.Event.Tokens)
			if (prev.Event.Model == "" && ev.Event.Model != "") || (prev.Event.ModelInferred && !ev.Event.ModelInferred && ev.Event.Model != "") {
				prev.Event.Model = ev.Event.Model
				prev.Event.ModelInferred = ev.Event.ModelInferred
			}
			if prev.Event.TS == 0 && ev.Event.TS > 0 {
				prev.Event.TS = ev.Event.TS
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

// sessionIDFromTranscriptPath 从 .../brain/<session>/.system_generated/logs/transcript.jsonl 提取会话 ID。
func sessionIDFromTranscriptPath(path string) string {
	// logs -> .system_generated -> <session>
	dir := filepath.Dir(path)
	if filepath.Base(dir) == "logs" {
		parent := filepath.Dir(dir)
		if filepath.Base(parent) == ".system_generated" {
			return filepath.Base(filepath.Dir(parent))
		}
	}
	return filepath.Base(dir)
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

func nonNegPtr(p *int64) int64 {
	if p == nil || *p < 0 {
		return 0
	}
	return *p
}
