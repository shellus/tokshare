package model

import (
	"fmt"
	"strings"
)

// crockfordAlphabet 是 Crockford Base32 字符集（不含 I、L、O、U）。
const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NormalizeKey 校验并规范化 12 位 Crockford Base32 KEY：
// 忽略大小写、连字符与空格，按 Crockford 规范将 I/L 归一为 1、O 归一为 0，拒绝 U 及其他非法字符。
func NormalizeKey(raw string) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	if len(s) != 12 {
		return "", fmt.Errorf("KEY 长度必须为 12 位（去掉连字符后当前为 %d 位）", len(s))
	}
	var b strings.Builder
	b.Grow(12)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case 'I', 'L':
			c = '1'
		case 'O':
			c = '0'
		}
		if !strings.ContainsRune(crockfordAlphabet, rune(c)) {
			return "", fmt.Errorf("KEY 包含非法字符 %q", s[i])
		}
		b.WriteByte(c)
	}
	return b.String(), nil
}

// FormatKey 把 12 位 KEY 格式化为 XXXX-XXXX-XXXX 供展示；无法规范化时原样返回。
func FormatKey(key string) string {
	k, err := NormalizeKey(key)
	if err != nil {
		return key
	}
	return k[0:4] + "-" + k[4:8] + "-" + k[8:12]
}
