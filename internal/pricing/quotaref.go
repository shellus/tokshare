package pricing

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"

	"tokshare/internal/model"
)

//go:embed quota_refs.json
var quotaRefsRaw []byte

// QuotaRefSource 描述单条社区实测参考值的来源出处。
type QuotaRefSource struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// QuotaTierSpec 描述参考表中可选择的套餐档位定义。
type QuotaTierSpec struct {
	ID         string         `json:"id"`
	Provider   model.Provider `json:"provider"`
	Clients    []model.Client `json:"clients"`
	Label      string         `json:"label"`
	ShortLabel string         `json:"short_label"`
	Note       string         `json:"note,omitempty"`
}

// QuotaRefEntry 描述“套餐档位 × 额度池”对应的 API 等值美元社区实测参考值。
type QuotaRefEntry struct {
	TierID      string           `json:"tier_id"`
	Provider    model.Provider   `json:"provider"`
	Clients     []model.Client   `json:"clients"`
	QuotaPool   string           `json:"quota_pool"`
	Window      string           `json:"window"`
	ValueUSD    float64          `json:"value_usd"`
	RangeMinUSD float64          `json:"range_min_usd,omitempty"`
	RangeMaxUSD float64          `json:"range_max_usd,omitempty"`
	AsOf        string           `json:"as_of"`
	Note        string           `json:"note,omitempty"`
	Sources     []QuotaRefSource `json:"sources,omitempty"`
}

// QuotaRefCatalog 是内置额度参考值表的唯一数据源（前后端共用）。
type QuotaRefCatalog struct {
	UpdatedAt string          `json:"updated_at"`
	Tiers     []QuotaTierSpec `json:"tiers"`
	Entries   []QuotaRefEntry `json:"entries"`
}

type quotaRefLookupKey struct {
	tierID    string
	quotaPool string
}

var (
	defaultQuotaRefs QuotaRefCatalog
	quotaTierByID    map[string]QuotaTierSpec
	quotaEntryByKey  map[quotaRefLookupKey]QuotaRefEntry
)

func init() {
	if err := json.Unmarshal(quotaRefsRaw, &defaultQuotaRefs); err != nil {
		panic(fmt.Sprintf("pricing: parse embedded quota_refs.json: %v", err))
	}
	quotaTierByID = make(map[string]QuotaTierSpec, len(defaultQuotaRefs.Tiers))
	for _, t := range defaultQuotaRefs.Tiers {
		quotaTierByID[t.ID] = t
	}
	quotaEntryByKey = make(map[quotaRefLookupKey]QuotaRefEntry, len(defaultQuotaRefs.Entries))
	for _, e := range defaultQuotaRefs.Entries {
		k := quotaRefLookupKey{
			tierID:    strings.ToLower(strings.TrimSpace(e.TierID)),
			quotaPool: strings.ToLower(strings.TrimSpace(e.QuotaPool)),
		}
		quotaEntryByKey[k] = e
	}
}

func cloneQuotaTierSpec(t QuotaTierSpec) QuotaTierSpec {
	cp := t
	if len(t.Clients) > 0 {
		cp.Clients = append([]model.Client(nil), t.Clients...)
	}
	return cp
}

func cloneQuotaRefEntry(e QuotaRefEntry) QuotaRefEntry {
	cp := e
	if len(e.Clients) > 0 {
		cp.Clients = append([]model.Client(nil), e.Clients...)
	}
	if len(e.Sources) > 0 {
		cp.Sources = append([]QuotaRefSource(nil), e.Sources...)
	}
	return cp
}

// DefaultQuotaRefs 返回内置额度参考值表的深拷贝（供服务端接口与计算共用）。
func DefaultQuotaRefs() QuotaRefCatalog {
	out := QuotaRefCatalog{
		UpdatedAt: defaultQuotaRefs.UpdatedAt,
		Tiers:     make([]QuotaTierSpec, len(defaultQuotaRefs.Tiers)),
		Entries:   make([]QuotaRefEntry, len(defaultQuotaRefs.Entries)),
	}
	for i, t := range defaultQuotaRefs.Tiers {
		out.Tiers[i] = cloneQuotaTierSpec(t)
	}
	for i, e := range defaultQuotaRefs.Entries {
		out.Entries[i] = cloneQuotaRefEntry(e)
	}
	return out
}

// LookupQuotaTier 按档位 ID 查找内置套餐档位定义。
func LookupQuotaTier(tierID string) (QuotaTierSpec, bool) {
	id := strings.ToLower(strings.TrimSpace(tierID))
	if id == "" {
		return QuotaTierSpec{}, false
	}
	t, ok := quotaTierByID[id]
	if !ok {
		return QuotaTierSpec{}, false
	}
	return cloneQuotaTierSpec(t), true
}

// ValidQuotaTierForProvider 校验档位 ID 是否存在于参考表且与账号提供方匹配。
func ValidQuotaTierForProvider(provider model.Provider, tierID string) bool {
	t, ok := LookupQuotaTier(tierID)
	if !ok {
		return false
	}
	if provider != "" && t.Provider != provider {
		return false
	}
	return true
}

// LookupQuotaRef 按“档位 ID × 额度池”查找社区实测 API 等值美元参考值。
func LookupQuotaRef(tierID, quotaPool string) (QuotaRefEntry, bool) {
	k := quotaRefLookupKey{
		tierID:    strings.ToLower(strings.TrimSpace(tierID)),
		quotaPool: strings.ToLower(strings.TrimSpace(quotaPool)),
	}
	if k.tierID == "" || k.quotaPool == "" {
		return QuotaRefEntry{}, false
	}
	e, ok := quotaEntryByKey[k]
	if !ok {
		return QuotaRefEntry{}, false
	}
	return cloneQuotaRefEntry(e), true
}

// InferQuotaTier 尝试从客户端观测到的 plan_tier 推断参考表中的档位 ID（含曾用名同义映射）。
// 仅当观测值能唯一确定档位时才返回 true；例如 Google 的 "Google AI Ultra" 及裸 "Pro"
// （Antigravity App 与家庭组成员账号均可能上报裸 "Pro"，无法区分真实 Pro 与 Ultra 家庭组）、
// OpenAI 的 "pro"/"business"、Anthropic 的 "team" 无法区分具体子档位，绝不猜测。
func InferQuotaTier(provider model.Provider, observedPlanTier string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(observedPlanTier))
	if norm == "" {
		return "", false
	}
	// 压缩多余空白并将下划线/连字符归一为空格，便于匹配不同客户端上报格式。
	norm = strings.NewReplacer("_", " ", "-", " ").Replace(norm)
	norm = strings.Join(strings.Fields(norm), " ")

	switch provider {
	case model.ProviderGoogle:
		switch norm {
		case "ai pro", "google ai pro", "google one ai pro", "antigravity pro":
			return "antigravity-pro", true
		case "ultra 5x", "ai ultra 5x", "google ai ultra 5x", "google one ai ultra 5x", "antigravity ultra 5x":
			return "antigravity-ultra-5x", true
		case "ultra 20x", "ai ultra 20x", "google ai ultra 20x", "google one ai ultra 20x", "antigravity ultra 20x":
			return "antigravity-ultra-20x", true
		default:
			return "", false
		}

	case model.ProviderAnthropic:
		switch norm {
		case "pro", "claude pro", "default claude pro":
			return "claude-pro", true
		case "max", "claude max", "default claude max",
			"max 5x", "max5x", "claude max 5x", "default claude max 5x":
			return "claude-max", true
		case "ultra", "claude ultra", "default claude ultra",
			"max 20x", "max20x", "claude max 20x", "default claude max 20x":
			return "claude-ultra", true
		case "team standard", "claude team standard", "default claude team standard":
			return "claude-team-standard", true
		case "team premium", "claude team premium", "default claude team premium":
			return "claude-team-premium", true
		default:
			return "", false
		}

	case model.ProviderOpenAI:
		switch norm {
		case "plus", "chatgpt plus", "codex plus":
			return "codex-plus", true
		case "team", "chatgpt team", "business standard", "chatgpt business standard", "codex business standard":
			return "codex-business-standard", true
		case "prolite", "pro lite", "pro 100", "pro100", "pro 5x", "pro5x",
			"chatgpt pro 100", "chatgpt pro 5x", "codex pro 100", "codex prolite":
			return "codex-pro-100", true
		case "business premium", "chatgpt business premium", "codex business premium":
			return "codex-business-premium", true
		case "pro 200", "pro200", "pro 20x", "pro20x",
			"chatgpt pro 200", "chatgpt pro 20x", "codex pro 200":
			return "codex-pro-200", true
		case "pro 500", "pro500", "pro 50x", "pro50x",
			"chatgpt pro 500", "chatgpt pro 50x", "codex pro 500":
			return "codex-pro-500", true
		default:
			return "", false
		}

	default:
		return "", false
	}
}

// ResolveQuotaTier 解析账号的生效档位与来源（"manual" / "auto" / ""）。
// 手动设置的合法档位优先；否则仅当观测 plan_tier 能唯一确定档位时自动带出。
func ResolveQuotaTier(provider model.Provider, manualTier, observedPlanTier string) (tierID string, source string) {
	if id := strings.ToLower(strings.TrimSpace(manualTier)); id != "" {
		if ValidQuotaTierForProvider(provider, id) {
			return id, "manual"
		}
	}
	if inferred, ok := InferQuotaTier(provider, observedPlanTier); ok {
		return inferred, "auto"
	}
	return "", ""
}
