package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode/utf8"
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

// FormatKey 将 KEY 或管理码格式化为每 4 位以连字符分隔的形式。
func FormatKey(raw string) string {
	var parts []string
	for i := 0; i < len(raw); i += 4 {
		end := i + 4
		if end > len(raw) {
			end = len(raw)
		}
		parts = append(parts, raw[i:end])
	}
	return strings.Join(parts, "-")
}

// NormalizeKey 清理空白与连字符，转大写，并做 Crockford 易混淆字符归一（I/L->1, O->0）。
func NormalizeKey(input string) string {
	var b strings.Builder
	b.Grow(len(input))
	for _, r := range strings.ToUpper(strings.TrimSpace(input)) {
		if r == '-' || r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			continue
		}
		switch r {
		case 'I', 'L':
			b.WriteByte('1')
		case 'O':
			b.WriteByte('0')
		default:
			if r <= 127 {
				b.WriteByte(byte(r))
			} else {
				return ""
			}
		}
	}
	return b.String()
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
