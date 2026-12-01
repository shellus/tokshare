package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"

	"tokshare/internal/model"
)

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

const (
	keyLen       = 12 // 60 bits
	adminCodeLen = 16 // 80 bits
	maxTextRunes = 64
)

func generateCrockford(n int) (string, error) {
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	var b strings.Builder
	b.Grow(n)
	for _, v := range raw {
		b.WriteByte(crockfordAlphabet[v&31])
	}
	return b.String(), nil
}

// GenerateKey 生成 12 位 Crockford Base32 大写 KEY。
func GenerateKey() (string, error) {
	return generateCrockford(keyLen)
}

// GenerateAdminCode 生成 16 位 Crockford Base32 大写池管理码。
func GenerateAdminCode() (string, error) {
	return generateCrockford(adminCodeLen)
}

// normalizeAdminCode 复用 model.NormalizeKey 的 Crockford 规则规范化 16 位池管理码。
func normalizeAdminCode(input string) (string, error) {
	s := strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, strings.TrimSpace(input))
	if len(s) != adminCodeLen {
		return "", errors.New("池管理码长度必须为 16 位")
	}
	head, err := model.NormalizeKey(s[:12])
	if err != nil {
		return "", err
	}
	tail, err := model.NormalizeKey(s[4:16])
	if err != nil {
		return "", err
	}
	return head + tail[8:], nil
}

// formatAdminCode 将 16 位池管理码格式化为 XXXX-XXXX-XXXX-XXXX。
func formatAdminCode(code string) string {
	norm, err := normalizeAdminCode(code)
	if err != nil {
		return code
	}
	return norm[0:4] + "-" + norm[4:8] + "-" + norm[8:12] + "-" + norm[12:16]
}

// HashSecret 对高熵 KEY / 管理码 / 会话令牌做 SHA-256 十六进制摘要。
func HashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func generateID(prefix string) (string, error) {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(raw), nil
}

func generateSessionToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func cleanText(s string, maxRunes int) (string, bool) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxRunes {
		return "", false
	}
	return s, true
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes])
}
