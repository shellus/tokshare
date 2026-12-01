// Package codex 实现 Codex 采集器与账号来源。
package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	// gvm 实测 Codex 0.172.0 在 API Key 与 ChatGPT OAuth 模式下旧会话均不跟随外部 auth.json 切换。
	FollowsAccountSwitch = false
	SessionProvesAccount = false

	maxBatchItems = 500
	// legacyForkReplayWindowMS 是旧版 Codex (0.145.0) legacy fork 批量回放父历史的时间戳窗口（2 秒）。
	// gvm 实测 267 条复制历史全部落在 session_meta 后 3ms-60ms，而首个真实新轮次在 25s 后。
	legacyForkReplayWindowMS int64 = 2000
)

// DefaultDir 返回 Codex 默认数据目录：优先 CODEX_HOME，否则 ~/.codex。
func DefaultDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("CODEX_HOME")); env != "" {
		return filepath.Abs(env)
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".codex"), nil
}

// Collector 实现 Codex sessions 与 archived_sessions 的 JSONL 采集。
type Collector struct {
	root string
}

// NewCollector 构造 Codex 采集器；root 为空时使用默认目录。
func NewCollector(root string) *Collector {
	return &Collector{root: root}
}

func (c *Collector) Client() model.Client          { return model.ClientCodex }
func (c *Collector) ParserVersion() int            { return ParserVersion }
func (c *Collector) Policy() collect.AccountPolicy { return collect.PolicyOf(model.ClientCodex) }

func (c *Collector) resolveRoot() (string, error) {
	if c.root != "" {
		return c.root, nil
	}
	return DefaultDir()
}

// Discover 发现 sessions/**/*.jsonl 与 archived_sessions/**/*.jsonl。
func (c *Collector) Discover(ctx context.Context) ([]collect.Source, error) {
	root, err := c.resolveRoot()
	if err != nil {
		return nil, err
	}
	var sources []collect.Source
	for _, sub := range []string{"sessions", "archived_sessions"} {
		dir := filepath.Join(root, sub)
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			continue
		}
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, werr error) error {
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
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].Path < sources[j].Path })
	return sources, nil
}

type rawTokenUsage struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	CacheWriteInputTokens int64 `json:"cache_write_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
}

type cursorState struct {
	PrefixHash       string        `json:"p,omitempty"`
	SessionID        string        `json:"sid,omitempty"`
	SessionStart     int64         `json:"ss,omitempty"`
	ClientVersion    string        `json:"cv,omitempty"`
	ModelProvider    string        `json:"mp,omitempty"`
	ForkedFromID     string        `json:"ff,omitempty"`
	HasHistoryBase   bool          `json:"hb,omitempty"`
	LegacyReplayDone bool          `json:"lrd,omitempty"`
	CurrentModel     string        `json:"m,omitempty"`
	HasPrevTotal     bool          `json:"hp,omitempty"`
	PrevTotal        rawTokenUsage `json:"pt,omitempty"`
}

type codexLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type sessionMetaPayload struct {
	ID            string          `json:"id"`
	SessionID     string          `json:"session_id"`
	Timestamp     string          `json:"timestamp"`
	CLIVersion    string          `json:"cli_version"`
	ModelProvider string          `json:"model_provider"`
	ForkedFromID  string          `json:"forked_from_id"`
	HistoryBase   json.RawMessage `json:"history_base"`
}

type turnContextPayload struct {
	Model string `json:"model"`
}

type eventMsgPayload struct {
	Type       string          `json:"type"`
	Info       *tokenCountInfo `json:"info"`
	RateLimits *rateLimitsInfo `json:"rate_limits"`
}

type tokenCountInfo struct {
	TotalTokenUsage *rawTokenUsage `json:"total_token_usage"`
	LastTokenUsage  *rawTokenUsage `json:"last_token_usage"`
}

type rateLimitsInfo struct {
	LimitID   string           `json:"limit_id"`
	PlanType  string           `json:"plan_type"`
	Primary   *rateLimitWindow `json:"primary"`
	Secondary *rateLimitWindow `json:"secondary"`
}

type rateLimitWindow struct {
	UsedPercent   *float64 `json:"used_percent"`
	WindowMinutes int      `json:"window_minutes"`
	ResetsAt      int64    `json:"resets_at"`
}

// Read 从游标增量读取单个 Codex session JSONL 文件。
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

	// 预先按需加载 config.toml 供自定义 model_provider 反查 API base_url
	root, _ := c.resolveRoot()
	var cfgCache *codexConfig
	var cfgLoaded bool
	lookupProviderAccount := func(provider string) *model.Account {
		provider = strings.TrimSpace(provider)
		if provider == "" || strings.EqualFold(provider, "openai") {
			return nil
		}
		if !cfgLoaded && root != "" {
			cfgCache = parseConfigTOML(filepath.Join(root, "config.toml"))
			cfgLoaded = true
		}
		if cfgCache == nil {
			return nil
		}
		if p, ok := cfgCache.Providers[provider]; ok {
			if base := model.NormalizeBaseURL(p.BaseURL); base != "" {
				a := model.APIAccount(model.ProviderOpenAI, base, "")
				return &a
			}
		}
		return nil
	}

	fallbackSID := strings.TrimSuffix(filepath.Base(src.Path), filepath.Ext(src.Path))

	var events []collect.RawEvent
	var observations []collect.RawObservation
	var parseErrs int
	lastEmittedOffset := hdr.Offset

	flush := func(offset int64) error {
		st.PrefixHash = jsonl.PrefixHashAt(f, offset)
		rawState, _ := json.Marshal(st)
		b := collect.Batch{
			Events:       events,
			Observations: observations,
			ParseErrors:  parseErrs,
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
		observations = nil
		parseErrs = 0
		lastEmittedOffset = offset
		return nil
	}

	finalOffset, err := jsonl.ScanLines(ctx, f, hdr.Offset, func(line []byte, nextOffset int64) error {
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			return nil
		}
		var row codexLine
		if uerr := json.Unmarshal(trimmed, &row); uerr != nil {
			parseErrs++
			return nil
		}
		ts := parseTimestamp(row.Timestamp)
		switch row.Type {
		case "session_meta":
			var meta sessionMetaPayload
			if uerr := json.Unmarshal(row.Payload, &meta); uerr != nil {
				parseErrs++
				return nil
			}
			if sid := firstNonEmpty(meta.ID, meta.SessionID); sid != "" {
				st.SessionID = sid
			}
			metaTS := parseTimestamp(meta.Timestamp)
			if metaTS == 0 {
				metaTS = ts
			}
			if metaTS > 0 {
				st.SessionStart = metaTS
			}
			if meta.CLIVersion != "" {
				st.ClientVersion = meta.CLIVersion
			}
			if meta.ModelProvider != "" {
				st.ModelProvider = meta.ModelProvider
			}
			if meta.ForkedFromID != "" {
				st.ForkedFromID = meta.ForkedFromID
			}
			if len(bytes.TrimSpace(meta.HistoryBase)) > 0 && string(bytes.TrimSpace(meta.HistoryBase)) != "null" {
				st.HasHistoryBase = true
			}
		case "turn_context":
			var tc turnContextPayload
			if uerr := json.Unmarshal(row.Payload, &tc); uerr != nil {
				parseErrs++
				return nil
			}
			if m := strings.TrimSpace(tc.Model); m != "" {
				st.CurrentModel = m
			}
		case "event_msg":
			var em eventMsgPayload
			if uerr := json.Unmarshal(row.Payload, &em); uerr != nil {
				parseErrs++
				return nil
			}
			if em.Type != "token_count" {
				return nil
			}
			sid := st.SessionID
			if sid == "" {
				sid = fallbackSID
			}
			if st.SessionStart == 0 && ts > 0 {
				st.SessionStart = ts
			}

			// 旧版 Codex (0.145.0) legacy fork（forked_from_id 非空且无 history_base）：
			// 会复制父会话全部历史 token_count 并将时间戳改写为 fork 创建瞬间（实测 3ms-60ms 内）。
			// 不依赖父会话文件是否存在，跳过 session_meta 起 2 秒内的初始回放前缀（仅推进累计基线，不产事件与旧观测）。
			if st.ForkedFromID != "" && !st.HasHistoryBase && !st.LegacyReplayDone && st.SessionStart > 0 && ts > 0 {
				if ts <= st.SessionStart+legacyForkReplayWindowMS {
					if em.Info != nil && em.Info.TotalTokenUsage != nil {
						st.HasPrevTotal = true
						st.PrevTotal = *em.Info.TotalTokenUsage
					}
					return nil
				}
				st.LegacyReplayDone = true
			}

			// 配额观测（info 为空的行也可能携带 rate_limits）
			if em.RateLimits != nil {
				observations = appendRateLimits(observations, em.RateLimits, sid, st.SessionStart, ts)
			}

			// 用量事件
			if em.Info == nil || em.Info.TotalTokenUsage == nil {
				return nil
			}
			tot := *em.Info.TotalTokenUsage
			last := em.Info.LastTokenUsage

			var delta rawTokenUsage
			if !st.HasPrevTotal {
				// 新版 history_base / 恢复会话首条累计值继承父会话，改用 last_token_usage
				if last != nil && last.TotalTokens > 0 && tot.TotalTokens > last.TotalTokens {
					delta = *last
				} else {
					delta = tot
				}
				st.HasPrevTotal = true
				st.PrevTotal = tot
			} else if tot.TotalTokens == st.PrevTotal.TotalTokens {
				// 累计值未变的重复行跳过
				return nil
			} else if tot.TotalTokens < st.PrevTotal.TotalTokens ||
				tot.InputTokens < st.PrevTotal.InputTokens ||
				tot.OutputTokens < st.PrevTotal.OutputTokens {
				// 累计重置，改用 last_token_usage
				if last != nil {
					delta = *last
				} else {
					delta = tot
				}
				st.PrevTotal = tot
			} else {
				delta = rawTokenUsage{
					InputTokens:           nonNeg(tot.InputTokens - st.PrevTotal.InputTokens),
					CachedInputTokens:     nonNeg(tot.CachedInputTokens - st.PrevTotal.CachedInputTokens),
					CacheWriteInputTokens: nonNeg(tot.CacheWriteInputTokens - st.PrevTotal.CacheWriteInputTokens),
					OutputTokens:          nonNeg(tot.OutputTokens - st.PrevTotal.OutputTokens),
					ReasoningOutputTokens: nonNeg(tot.ReasoningOutputTokens - st.PrevTotal.ReasoningOutputTokens),
					TotalTokens:           nonNeg(tot.TotalTokens - st.PrevTotal.TotalTokens),
				}
				st.PrevTotal = tot
			}

			cached := nonNeg(delta.CachedInputTokens)
			cacheWrite := nonNeg(delta.CacheWriteInputTokens)
			plainIn := nonNeg(delta.InputTokens - cached - cacheWrite)
			tok := model.Tokens{
				Input:        plainIn,
				CacheRead:    cached,
				CacheWrite5m: cacheWrite,
				Output:       nonNeg(delta.OutputTokens),
				Reasoning:    nonNeg(delta.ReasoningOutputTokens),
			}
			if tok.Total() == 0 {
				return nil
			}

			var accHint *model.Account
			if a := lookupProviderAccount(st.ModelProvider); a != nil {
				accHint = a
			}

			events = append(events, collect.RawEvent{
				Event: model.Event{
					EventID:       fmt.Sprintf("codex:%s:%d:%d", sid, tot.TotalTokens, ts),
					TS:            ts,
					Client:        model.ClientCodex,
					ClientVersion: st.ClientVersion,
					ParserVersion: ParserVersion,
					Confidence:    model.ConfidenceUnknown,
					Model:         st.CurrentModel,
					Session:       model.SessionHash(sid),
					Tokens:        tok,
				},
				SessionID:    sid,
				SessionStart: st.SessionStart,
				AccountHint:  accHint,
				SourcePath:   src.Path,
			})
		}

		if len(events)+len(observations) >= maxBatchItems {
			return flush(nextOffset)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(events) > 0 || len(observations) > 0 || parseErrs > 0 || finalOffset != lastEmittedOffset || hdr.Reset {
		return flush(finalOffset)
	}
	return nil
}

func appendRateLimits(dst []collect.RawObservation, rl *rateLimitsInfo, sid string, sessionStart, ts int64) []collect.RawObservation {
	limitID := strings.TrimSpace(rl.LimitID)
	if limitID == "" {
		limitID = "codex"
	}
	planTier := strings.TrimSpace(rl.PlanType)
	addWin := func(w *rateLimitWindow, slot string) {
		if w == nil || w.UsedPercent == nil {
			return
		}
		dst = append(dst, collect.RawObservation{
			Obs: model.Observation{
				QuotaPool:    formatCodexPool(limitID, w.WindowMinutes, slot),
				UsedFraction: *w.UsedPercent / 100.0,
				ResetAt:      epochToMillis(w.ResetsAt),
				WindowMin:    w.WindowMinutes,
				ObservedAt:   ts,
				Client:       model.ClientCodex,
				PlanTier:     planTier,
			},
			SessionID:    sid,
			SessionStart: sessionStart,
			// Codex rate_limits 不带账号，交由归属模块按切换规则决定或丢弃
			Account: nil,
		})
	}
	addWin(rl.Primary, "primary")
	addWin(rl.Secondary, "secondary")
	return dst
}

func formatCodexPool(limitID string, windowMin int, slot string) string {
	switch windowMin {
	case 300:
		return limitID + "-5h"
	case 10080:
		return limitID + "-weekly"
	default:
		if windowMin > 0 {
			return fmt.Sprintf("%s-%dm", limitID, windowMin)
		}
		return limitID + "-" + slot
	}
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

func epochToMillis(v int64) int64 {
	if v <= 0 {
		return 0
	}
	if v >= 1_000_000_000_000 {
		return v
	}
	return v * 1000
}

func nonNeg(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
