package ota

import (
	"fmt"
	"strconv"
	"strings"
)

// SemVer 是简化的 SemVer 2.0.0 版本结构（允许可选前缀 v）。
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease []string
}

// ParseVersion 解析语义化版本（如 "v1.2.3" 或 "1.2.3-beta.1"）。
func ParseVersion(raw string) (SemVer, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return SemVer{}, fmt.Errorf("无效版本: %q", raw)
	}
	// 忽略 build metadata (+...)，SemVer 规范中不参与比较。
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		preStr := s[idx+1:]
		s = s[:idx]
		if preStr == "" {
			return SemVer{}, fmt.Errorf("无效预发布版本: %q", raw)
		}
		pre = strings.Split(preStr, ".")
		for _, p := range pre {
			if p == "" {
				return SemVer{}, fmt.Errorf("无效预发布版本: %q", raw)
			}
		}
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return SemVer{}, fmt.Errorf("无效版本: %q", raw)
	}
	nums := make([]int, 3)
	for i, p := range parts {
		if p == "" || (len(p) > 1 && p[0] == '0') {
			return SemVer{}, fmt.Errorf("无效版本: %q", raw)
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return SemVer{}, fmt.Errorf("无效版本: %q", raw)
		}
		nums[i] = n
	}
	return SemVer{Major: nums[0], Minor: nums[1], Patch: nums[2], Prerelease: pre}, nil
}

// CompareVersion 比较 a 与 b：a > b 返回 1，a == b 返回 0，a < b 返回 -1。
func CompareVersion(a, b string) (int, error) {
	va, err := ParseVersion(a)
	if err != nil {
		return 0, err
	}
	vb, err := ParseVersion(b)
	if err != nil {
		return 0, err
	}
	return compareSemVer(va, vb), nil
}

// VersionGreater 仅当 candidate 与 current 均为合法版本且 candidate 严格大于 current 时返回 true。
func VersionGreater(candidate, current string) bool {
	cmp, err := CompareVersion(candidate, current)
	return err == nil && cmp > 0
}

// ChannelFromVersion 根据是否含预发布后缀推导通道：含预发布为 beta，否则 stable。
func ChannelFromVersion(ver string) string {
	v, err := ParseVersion(ver)
	if err != nil {
		return "stable"
	}
	if len(v.Prerelease) > 0 {
		return "beta"
	}
	return "stable"
}

func compareSemVer(a, b SemVer) int {
	if a.Major != b.Major {
		return cmpInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmpInt(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmpInt(a.Patch, b.Patch)
	}
	if len(a.Prerelease) == 0 && len(b.Prerelease) == 0 {
		return 0
	}
	if len(a.Prerelease) == 0 {
		return 1
	}
	if len(b.Prerelease) == 0 {
		return -1
	}
	n := min(len(a.Prerelease), len(b.Prerelease))
	for i := 0; i < n; i++ {
		ai, aErr := strconv.Atoi(a.Prerelease[i])
		bi, bErr := strconv.Atoi(b.Prerelease[i])
		switch {
		case aErr == nil && bErr == nil:
			if ai != bi {
				return cmpInt(ai, bi)
			}
		case aErr == nil:
			return -1
		case bErr == nil:
			return 1
		default:
			if a.Prerelease[i] != b.Prerelease[i] {
				if a.Prerelease[i] < b.Prerelease[i] {
					return -1
				}
				return 1
			}
		}
	}
	return cmpInt(len(a.Prerelease), len(b.Prerelease))
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
