package poolread

import (
	"fmt"
	"strings"

	"tokshare/internal/model"
)

// ClientAccountMatchSQL 返回判断 (clientCol, providerCol, kindCol) 是否兼容的 SQL 布尔表达式。
// 唯一口径来源于 model.Clients、Client.Provider() 与 Client.SupportsAPI()，避免多处硬编码。
func ClientAccountMatchSQL(clientCol, providerCol, kindCol string) string {
	parts := make([]string, 0, len(model.Clients))
	for _, c := range model.Clients {
		p := c.Provider()
		if p == "" {
			continue
		}
		if c.SupportsAPI() {
			parts = append(parts, fmt.Sprintf(
				"(%s = '%s' AND COALESCE(%s, '') = '%s' AND COALESCE(%s, '') IN ('%s', '%s'))",
				clientCol, string(c), providerCol, string(p), kindCol,
				string(model.AccountLogin), string(model.AccountAPI),
			))
		} else {
			parts = append(parts, fmt.Sprintf(
				"(%s = '%s' AND COALESCE(%s, '') = '%s' AND COALESCE(%s, '') = '%s')",
				clientCol, string(c), providerCol, string(p), kindCol,
				string(model.AccountLogin),
			))
		}
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

// InvalidManualEventSQL 返回判断事件是否为“已失效的错配 manual 归属”的 SQL 布尔表达式。
// 依赖 accountAlias 已通过 JOIN / LEFT JOIN accounts 绑定到 eventAlias.account_id。
func InvalidManualEventSQL(eventAlias, accountAlias string) string {
	match := ClientAccountMatchSQL(eventAlias+".client", accountAlias+".provider", accountAlias+".kind")
	return fmt.Sprintf("(%s.account_id IS NOT NULL AND %s.account_confidence = '%s' AND NOT %s)",
		eventAlias, eventAlias, string(model.ConfidenceManual), match)
}

// ValidEventAttributionSQL 返回判断事件是否具有有效已知账号归属的 SQL 布尔表达式。
// 错配的 manual 事件会被视为无效（按 unknown 处理，不进入拼车池与已归属统计）。
func ValidEventAttributionSQL(eventAlias, accountAlias string) string {
	match := ClientAccountMatchSQL(eventAlias+".client", accountAlias+".provider", accountAlias+".kind")
	return fmt.Sprintf("(%s.account_id IS NOT NULL AND %s.account_confidence != '%s' AND (%s.account_confidence != '%s' OR %s))",
		eventAlias, eventAlias, string(model.ConfidenceUnknown), eventAlias, string(model.ConfidenceManual), match)
}

// EffectiveUnknownEventSQL 返回判断事件按有效归属口径是否为 unknown 的 SQL 布尔表达式。
// 与 ValidEventAttributionSQL 互为精确补集。
func EffectiveUnknownEventSQL(eventAlias, accountAlias string) string {
	return fmt.Sprintf("(%s.account_id IS NULL OR %s.account_confidence = '%s' OR %s)",
		eventAlias, eventAlias, string(model.ConfidenceUnknown), InvalidManualEventSQL(eventAlias, accountAlias))
}

// IsValidEventAttribution 是与 ValidEventAttributionSQL 完全等价的 Go 侧判定函数。
func IsValidEventAttribution(client model.Client, hasAccount bool, conf model.Confidence, provider model.Provider, kind model.AccountKind) bool {
	if !hasAccount || conf == model.ConfidenceUnknown {
		return false
	}
	if conf == model.ConfidenceManual {
		return client.AcceptsAccount(provider, kind)
	}
	return true
}

// AssignmentInvalidReason 返回手动指定规则的失效原因；有效时返回空字符串。
func AssignmentInvalidReason(client model.Client, provider model.Provider, kind model.AccountKind) string {
	want := client.Provider()
	if want == "" || want != provider {
		return "provider_mismatch"
	}
	if kind == model.AccountAPI && !client.SupportsAPI() {
		return "api_not_supported"
	}
	if kind != model.AccountLogin && kind != model.AccountAPI {
		return "invalid_account_kind"
	}
	return ""
}
