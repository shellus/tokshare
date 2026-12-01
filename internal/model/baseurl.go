package model

import (
	"net/url"
	"strings"
)

// NormalizeBaseURL 去掉用户信息、查询串、片段和末尾斜杠，主机名小写。无法解析时返回空。
func NormalizeBaseURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + strings.TrimRight(u.EscapedPath(), "/")
}
