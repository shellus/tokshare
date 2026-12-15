// Package pricing 实现内置官方 API 列表价、模型名归一、按时刻取价与站点覆盖计价（纯函数）。
package pricing

import (
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tokshare/internal/model"
)

// UnpricedLabel 是查不到定价时的展示文案。
const UnpricedLabel = "未定价"

// Scope 区分价格来源；优先级 pool > site > builtin。
type Scope string

const (
	ScopeBuiltin Scope = "builtin"
	ScopeSite    Scope = "site"
	ScopePool    Scope = "pool" // v1 预留
)

func (s Scope) rank() int {
	switch s {
	case ScopePool:
		return 3
	case ScopeSite:
		return 2
	case ScopeBuiltin:
		return 1
	default:
		return 0
	}
}

// Rates 表示每 100 万 token 的美元单价。Reasoning 已含于 Output，不单独计价。
type Rates struct {
	Input        float64 `json:"input"`
	CacheRead    float64 `json:"cache_read"`
	CacheWrite5m float64 `json:"cache_write_5m"`
	CacheWrite1h float64 `json:"cache_write_1h"`
	Output       float64 `json:"output"`
}

// LongContextTier 表示单次请求总输入（input + cache_read + cache_write_5m + cache_write_1h）
// 严格超过 ThresholdTokens 时适用的单价。
type LongContextTier struct {
	ThresholdTokens int64 `json:"threshold_tokens"`
	Rates           Rates `json:"rates"`
}

// Entry 是一条价格表记录，可直接与服务端 prices 表互转。
type Entry struct {
	Model         string           `json:"model"`                  // 模型名或带 * 的模式
	Provider      model.Provider   `json:"provider,omitempty"`     // 提供方
	Scope         Scope            `json:"scope"`                  // builtin / site / pool
	EffectiveFrom int64            `json:"effective_from"`         // 生效时间（UTC 毫秒）
	Rates         Rates            `json:"rates"`                  // 标准单价（USD / 1M tokens）
	LongContext   *LongContextTier `json:"long_context,omitempty"` // 长上下文阶梯（可选）
	SourceURL     string           `json:"source_url,omitempty"`   // 官方来源链接
	Note          string           `json:"note,omitempty"`         // 备注
}

// Result 是一次计价结果。
type Result struct {
	NormalizedModel string  `json:"normalized_model"`
	Priced          bool    `json:"priced"`
	UnpricedLabel   string  `json:"unpriced_label,omitempty"`
	USD             float64 `json:"usd"`
	BeforeEarliest  bool    `json:"before_earliest,omitempty"`
	LongContext     bool    `json:"long_context,omitempty"`
	Entry           *Entry  `json:"entry,omitempty"`
}

// EffectiveDate 返回指定 UTC 日期 00:00:00 的毫秒时间戳。
func EffectiveDate(year int, month time.Month, day int) int64 {
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC).UnixMilli()
}

// Catalog 持有合并后的只读价格表，可安全并发查询。
type Catalog struct {
	entries    []compiledEntry
	candCache  sync.Map // rawModel string -> cachedModelMatch
	cacheCount atomic.Int32
}

const maxModelCacheEntries = 4096

type cachedModelMatch struct {
	norm       string
	candidates []pricedCandidate
}

type compiledEntry struct {
	entry     Entry
	rawKey    string // strings.ToLower(strings.TrimSpace(entry.Model))
	normKey   string // NormalizeModel(entry.Model)（非通配模式）
	isPattern bool
	prefixLen int
}

var defaultCatalog = New(nil)

// Default 返回仅含内置官方列表价的默认价格表。
func Default() *Catalog {
	return defaultCatalog
}

// New 以内置官方列表价为底，叠加站点（或池）覆盖条目生成新价格表。
// 未填 Scope 的覆盖条目默认视为 ScopeSite。
func New(overrides []Entry) *Catalog {
	all := make([]Entry, 0, len(builtinEntries)+len(overrides))
	all = append(all, builtinEntries...)
	for _, e := range overrides {
		if e.Scope == "" {
			e.Scope = ScopeSite
		}
		all = append(all, e)
	}
	return NewCustom(all)
}

// NewCustom 完全按调用方提供的条目构造价格表（不自动附带内置价）。
func NewCustom(entries []Entry) *Catalog {
	compiled := make([]compiledEntry, 0, len(entries))
	for _, e := range entries {
		raw := strings.ToLower(strings.TrimSpace(e.Model))
		if raw == "" {
			continue
		}
		if e.Scope == "" {
			e.Scope = ScopeSite
		}
		ce := compiledEntry{
			entry:  cloneEntry(e),
			rawKey: raw,
		}
		if strings.ContainsAny(raw, "*?[") {
			ce.isPattern = true
			ce.prefixLen = len(strings.TrimRight(raw, "*"))
		} else {
			ce.normKey = NormalizeModel(raw)
		}
		compiled = append(compiled, ce)
	}
	// 排序保证查询与导出顺序完全确定。
	sort.SliceStable(compiled, func(i, j int) bool {
		a, b := compiled[i].entry, compiled[j].entry
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		if a.EffectiveFrom != b.EffectiveFrom {
			return a.EffectiveFrom < b.EffectiveFrom
		}
		return a.Scope.rank() < b.Scope.rank()
	})
	return &Catalog{entries: compiled}
}

// Entries 返回价格表中全部条目的拷贝。
func (c *Catalog) Entries() []Entry {
	if c == nil {
		return nil
	}
	out := make([]Entry, len(c.entries))
	for i, ce := range c.entries {
		out[i] = cloneEntry(ce.entry)
	}
	return out
}

func (c *Catalog) resolveModel(rawModel string) cachedModelMatch {
	if cached, ok := c.candCache.Load(rawModel); ok {
		return cached.(cachedModelMatch)
	}
	raw := strings.ToLower(strings.TrimSpace(rawModel))
	norm := NormalizeModel(rawModel)
	if raw == "" && norm == "" {
		m := cachedModelMatch{norm: norm}
		if c.cacheCount.Load() < maxModelCacheEntries {
			if _, loaded := c.candCache.LoadOrStore(rawModel, m); !loaded {
				c.cacheCount.Add(1)
			}
		}
		return m
	}

	// 按匹配精度收集候选：精确原始名 > 精确归一名 > 最长前缀通配模式。
	var exactCandidates []pricedCandidate
	var patternMatches []compiledEntry
	for _, ce := range c.entries {
		if !ce.isPattern {
			if ce.rawKey == raw {
				exactCandidates = append(exactCandidates, pricedCandidate{entry: ce.entry, exactRaw: true})
			} else if norm != "" && ce.normKey == norm {
				exactCandidates = append(exactCandidates, pricedCandidate{entry: ce.entry, exactRaw: false})
			}
			continue
		}
		if matchPattern(ce.rawKey, raw) || (norm != "" && matchPattern(ce.rawKey, norm)) {
			patternMatches = append(patternMatches, ce)
		}
	}

	var candidates []pricedCandidate
	if len(exactCandidates) > 0 {
		candidates = exactCandidates
	} else if len(patternMatches) > 0 {
		bestPrefix := -1
		for _, pm := range patternMatches {
			if pm.prefixLen > bestPrefix {
				bestPrefix = pm.prefixLen
			}
		}
		for _, pm := range patternMatches {
			if pm.prefixLen == bestPrefix {
				candidates = append(candidates, pricedCandidate{entry: pm.entry})
			}
		}
	}

	m := cachedModelMatch{norm: norm, candidates: candidates}
	if c.cacheCount.Load() < maxModelCacheEntries {
		if _, loaded := c.candCache.LoadOrStore(rawModel, m); !loaded {
			c.cacheCount.Add(1)
		}
	}
	return m
}

// Lookup 按模型名和事件时刻（UTC 毫秒）查找生效价格。
// 若事件早于该模型最早生效日期，返回最早已知价格且 beforeEarliest=true。
// 查不到返回 (nil, false, false)。
func (c *Catalog) Lookup(rawModel string, at int64) (entry *Entry, found bool, beforeEarliest bool) {
	if c == nil {
		return nil, false, false
	}
	m := c.resolveModel(rawModel)
	if len(m.candidates) == 0 {
		return nil, false, false
	}
	picked, before := pickCandidate(m.candidates, at)
	cp := entryAt(picked, at)
	return &cp, true, before
}

// Calculate 按事件时刻生效的单价折算美元。
// Reasoning 已含于 Output，不重复计价；查不到返回 Priced=false 且 UnpricedLabel="未定价"。
func (c *Catalog) Calculate(rawModel string, at int64, tokens model.Tokens) Result {
	if c == nil {
		return Result{
			NormalizedModel: NormalizeModel(rawModel),
			Priced:          false,
			UnpricedLabel:   UnpricedLabel,
		}
	}
	m := c.resolveModel(rawModel)
	if len(m.candidates) == 0 {
		return Result{
			NormalizedModel: m.norm,
			Priced:          false,
			UnpricedLabel:   UnpricedLabel,
		}
	}
	picked, before := pickCandidate(m.candidates, at)
	entry := entryAt(picked, at)

	rates := entry.Rates
	longCtx := false
	promptTokens := tokens.Input + tokens.CacheRead + tokens.CacheWrite5m + tokens.CacheWrite1h
	if entry.LongContext != nil && entry.LongContext.ThresholdTokens > 0 && promptTokens > entry.LongContext.ThresholdTokens {
		rates = entry.LongContext.Rates
		longCtx = true
	}

	usd := (float64(tokens.Input)*rates.Input +
		float64(tokens.CacheRead)*rates.CacheRead +
		float64(tokens.CacheWrite5m)*rates.CacheWrite5m +
		float64(tokens.CacheWrite1h)*rates.CacheWrite1h +
		float64(tokens.Output)*rates.Output) / 1_000_000

	return Result{
		NormalizedModel: m.norm,
		Priced:          true,
		USD:             usd,
		BeforeEarliest:  before,
		LongContext:     longCtx,
		Entry:           &entry,
	}
}

type pricedCandidate struct {
	entry    Entry
	exactRaw bool
}

func pickCandidate(candidates []pricedCandidate, at int64) (Entry, bool) {
	betterEffective := func(a, b pricedCandidate) bool {
		if a.entry.Scope.rank() != b.entry.Scope.rank() {
			return a.entry.Scope.rank() > b.entry.Scope.rank()
		}
		if a.exactRaw != b.exactRaw {
			return a.exactRaw
		}
		return a.entry.EffectiveFrom >= b.entry.EffectiveFrom
	}

	// 1. 存在 EffectiveFrom <= at 的条目时，按 作用域 > 精确原始名 > 最新生效日 选取。
	var best pricedCandidate
	hasEffective := false
	for _, c := range candidates {
		if c.entry.EffectiveFrom > at {
			continue
		}
		if !hasEffective || betterEffective(c, best) {
			best = c
			hasEffective = true
		}
	}
	if hasEffective {
		return best.entry, false
	}

	// 2. 早于所有条目的生效日期：取最早生效日；同日按 作用域 > 精确原始名 选取。
	best = candidates[0]
	for _, c := range candidates[1:] {
		if c.entry.EffectiveFrom < best.entry.EffectiveFrom ||
			(c.entry.EffectiveFrom == best.entry.EffectiveFrom && betterEffective(c, best)) {
			best = c
		}
	}
	return best.entry, true
}

func matchPattern(pattern, value string) bool {
	if value == "" {
		return false
	}
	ok, err := path.Match(pattern, value)
	return err == nil && ok
}

func entryAt(picked Entry, at int64) Entry {
	e := cloneEntry(picked)
	if e.Scope == ScopeBuiltin && e.Model == "deepseek-flash" {
		t := time.UnixMilli(at).UTC()
		h := t.Hour()
		if t.Weekday() >= time.Monday && t.Weekday() <= time.Friday && ((h >= 1 && h < 4) || (h >= 6 && h < 10)) {
			e.Rates.Input *= 2
			e.Rates.CacheRead *= 2
			e.Rates.Output *= 2
		}
	}
	return e
}

func cloneEntry(e Entry) Entry {
	if e.LongContext != nil {
		lc := *e.LongContext
		e.LongContext = &lc
	}
	return e
}

var (
	reParenSuffix      = regexp.MustCompile(`\s*\([^)]*\)\s*$`)
	reVertexVersion    = regexp.MustCompile(`@\d{6,8}$`)
	reISODateSuffix    = regexp.MustCompile(`-20\d{2}-\d{2}-\d{2}$`)
	reCompactDate      = regexp.MustCompile(`-20\d{6}$`)
	rePreviewDate      = regexp.MustCompile(`-(?:preview|exp)(?:-\d{2}-\d{2})?$`)
	reClaudeDotVersion = regexp.MustCompile(`^(claude-(?:opus|sonnet|haiku|fable|mythos)-\d+)\.(\d+)(.*)$`)
	reClaudeInverted   = regexp.MustCompile(`^claude-(\d+)[.-](\d+)-(opus|sonnet|haiku|fable|mythos)(.*)$`)
	reClaudeInverted1  = regexp.MustCompile(`^claude-(\d+)-(opus|sonnet|haiku|fable|mythos)(.*)$`)
	reMultiHyphen      = regexp.MustCompile(`-{2,}`)
)

var providerPrefixes = []string{
	"publishers/google/models/",
	"publishers/anthropic/models/",
	"models/",
	"global.anthropic.",
	"us.anthropic.",
	"eu.anthropic.",
	"apac.anthropic.",
	"anthropic.",
	"anthropic/",
	"openai/",
	"google/",
}

// 可剥离的末尾思考档位、模式和别名后缀（不含 mini/nano/pro/lite/flash/codex 等模型规格）。
var stripSuffixes = []string{
	"-thinking",
	"-nothinking",
	"-no-thinking",
	"-xhigh",
	"-high",
	"-medium",
	"-med",
	"-low",
	"-minimal",
	"-max",
	"-none",
	"-fast",
	"-standard",
	"-default",
	"-tiered",
	"-latest",
	"-preview",
	"-exp",
	"-chat",
}

// NormalizeModel 将各客户端原始模型名（含 Antigravity 思考档位、展示名、云平台前缀、日期快照）
// 归一为官方模型 ID，便于查价与规则匹配。
func NormalizeModel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}

	// 1. 反复去掉末尾括号里的思考/档位标签，如 "Gemini 4 Argon (Medium)"、"Claude Opus 4.6 (Thinking)"。
	for {
		next := reParenSuffix.ReplaceAllString(s, "")
		if next == s {
			break
		}
		s = strings.TrimSpace(next)
	}

	s = strings.ToLower(s)

	// 2. 去掉常见云平台/API 路径前缀。
	for _, p := range providerPrefixes {
		if strings.HasPrefix(s, p) {
			s = strings.TrimPrefix(s, p)
			break
		}
	}

	// 3. 去掉 Vertex `@YYYYMMDD` 后缀。
	s = reVertexVersion.ReplaceAllString(s, "")

	// 4. 空白与下划线统一转连字符。
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.Join(strings.Fields(s), "-")
	s = reMultiHyphen.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")

	// 5. 反复去掉日期快照、preview-MM-DD、以及思考/档位后缀。
	for {
		prev := s
		s = reISODateSuffix.ReplaceAllString(s, "")
		s = reCompactDate.ReplaceAllString(s, "")
		s = rePreviewDate.ReplaceAllString(s, "")
		for _, suf := range stripSuffixes {
			if strings.HasSuffix(s, suf) && len(s) > len(suf) {
				s = strings.TrimSuffix(s, suf)
			}
		}
		s = strings.Trim(s, "-")
		if s == prev {
			break
		}
	}

	// 6. 归一 Claude 模型名顺序与版本号（"claude-4-5-sonnet" / "claude-opus-4.6" -> "claude-sonnet-4-5" / "claude-opus-4-6"）。
	if m := reClaudeInverted.FindStringSubmatch(s); m != nil {
		s = "claude-" + m[3] + "-" + m[1] + "-" + m[2] + m[4]
	} else if m := reClaudeInverted1.FindStringSubmatch(s); m != nil {
		s = "claude-" + m[2] + "-" + m[1] + m[3]
	}
	if m := reClaudeDotVersion.FindStringSubmatch(s); m != nil {
		s = m[1] + "-" + m[2] + m[3]
	}

	return s
}
