// Package ota 实现 Ed25519 签名清单验签、多源下载、替换重启、健康确认与自动回退，
// 以及 agent 侧触发器和服务端镜像同步/离线导入函数。
package ota

import (
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// 构建期可通过 -ldflags 注入版本号和主备公钥。
// 若未通过 -ldflags 注入，则回退读取嵌入的 keys/primary.pub 与 keys/backup.pub。
var (
	Version    = "0.0.0-dev"
	PrimaryKey = ""
	BackupKey  = ""
)

//go:embed keys/primary.pub
var embeddedPrimaryKey string

//go:embed keys/backup.pub
var embeddedBackupKey string

// DefaultPublicKeys 返回内置的主备 Ed25519 公钥（0、1 或 2 把）。
// 无有效公钥时返回空切片，客户端据此禁用自动升级。
func DefaultPublicKeys() []ed25519.PublicKey {
	var keys []ed25519.PublicKey
	add := func(raw string) {
		k, err := ParsePublicKey(raw)
		if err != nil || len(k) != ed25519.PublicKeySize {
			return
		}
		for _, existing := range keys {
			if existing.Equal(k) {
				return
			}
		}
		keys = append(keys, k)
	}

	if strings.TrimSpace(PrimaryKey) != "" {
		add(PrimaryKey)
	} else {
		add(embeddedPrimaryKey)
	}
	if strings.TrimSpace(BackupKey) != "" {
		add(BackupKey)
	} else {
		add(embeddedBackupKey)
	}
	return keys
}

// Enabled 报告当前构建是否配置了至少一把有效发布公钥。
func Enabled() bool {
	return len(DefaultPublicKeys()) > 0
}

// ParsePublicKey 解析文本形式的 Ed25519 公钥（支持 64 位十六进制或标准 base64，忽略注释行和空白）。
func ParsePublicKey(raw string) (ed25519.PublicKey, error) {
	s := stripKeyComments(raw)
	if s == "" {
		return nil, errors.New("空公钥")
	}
	b, err := decodeKeyBytes(s)
	if err != nil {
		return nil, fmt.Errorf("解析公钥失败: %w", err)
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("公钥长度非法: %d（应为 %d 字节）", len(b), ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(b), nil
}

// ParsePrivateKey 解析文本形式的 Ed25519 私钥（支持 32 字节 seed 或 64 字节完整私钥，hex 或 base64）。
func ParsePrivateKey(raw string) (ed25519.PrivateKey, error) {
	s := stripKeyComments(raw)
	if s == "" {
		return nil, errors.New("空私钥")
	}
	b, err := decodeKeyBytes(s)
	if err != nil {
		return nil, fmt.Errorf("解析私钥失败: %w", err)
	}
	switch len(b) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(b), nil
	default:
		return nil, fmt.Errorf("私钥长度非法: %d（应为 32 或 64 字节）", len(b))
	}
}

// KeyID 返回公钥指纹（SHA-256 前 8 位十六进制），仅用于日志与签名匹配提示。
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])[:8]
}

func stripKeyComments(raw string) string {
	var parts []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts = append(parts, line)
	}
	return strings.TrimSpace(strings.Join(parts, ""))
}

func decodeKeyBytes(s string) ([]byte, error) {
	if b, err := hex.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return nil, errors.New("既不是合法十六进制也不是合法 base64")
}
