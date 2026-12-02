package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

const (
	keyLen           = 12 // 60 bits
	maxTextRunes     = 64
	minPasswordBytes = 8
)

var usernameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,32}$`)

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

// HashSecret 对高熵 KEY / 会话令牌做 SHA-256 十六进制摘要。
func HashSecret(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func validateUsername(raw string) (string, bool) {
	u := strings.TrimSpace(raw)
	if !usernameRE.MatchString(u) {
		return "", false
	}
	return u, true
}

func isValidPassword(pw string) bool {
	n := len(pw)
	return n >= minPasswordBytes && n <= bcryptMaxBytes
}

func hashUserPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcryptCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func verifyUserPassword(hash, pw string) bool {
	return VerifyAdminPassword(hash, pw)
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
