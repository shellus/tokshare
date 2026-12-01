package ota

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

const ManifestSchemaVersion = 1

var (
	ErrNoPublicKeys     = errors.New("未配置发布公钥，已禁用升级")
	ErrInvalidSignature = errors.New("清单签名无效")
	ErrVersionNotNewer  = errors.New("候选版本不高于当前版本")
	ErrPlatformNotFound = errors.New("清单中无匹配的平台构建产物")
	ErrChannelMismatch  = errors.New("清单通道与本机配置不符")
	ErrHashMismatch     = errors.New("下载文件哈希校验不符")
	ErrSizeMismatch     = errors.New("下载文件大小校验不符")
	ErrBlacklisted      = errors.New("该版本已在本机黑名单中")
	ErrSelfCheckFailed  = errors.New("新版程序自检失败")
)

// SignedManifest 是对外分发的签名信封。
// Payload 是 ReleaseManifest 的原始 JSON 字节（base64 编码），签名针对原始字节计算，避免 JSON 重排破坏验签。
type SignedManifest struct {
	Payload    string      `json:"payload"`
	Signatures []Signature `json:"signatures"`
}

type Signature struct {
	KeyID string `json:"key_id"`
	Sig   string `json:"sig"`
}

// ReleaseManifest 是签名保护的发布清单正文。
type ReleaseManifest struct {
	SchemaVersion int               `json:"schema_version"`
	Version       string            `json:"version"`
	Channel       string            `json:"channel"` // stable / beta
	PublishedAt   int64             `json:"published_at"`
	MinProtocol   int               `json:"min_protocol,omitempty"`
	Notes         string            `json:"notes,omitempty"`
	Artifacts     []ReleaseArtifact `json:"artifacts"`
}

type ReleaseArtifact struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// ManifestFilename 返回某通道的清单文件名。
func ManifestFilename(channel string) string {
	return "manifest-" + channel + ".json"
}

// SignManifest 用一把或多把 Ed25519 私钥对清单签名，返回序列化的 SignedManifest JSON。
func SignManifest(m ReleaseManifest, privKeys ...ed25519.PrivateKey) ([]byte, error) {
	if len(privKeys) == 0 {
		return nil, errors.New("至少需要一把私钥")
	}
	if m.SchemaVersion == 0 {
		m.SchemaVersion = ManifestSchemaVersion
	}
	if err := validateManifest(&m); err != nil {
		return nil, err
	}
	payloadBytes, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	env := SignedManifest{
		Payload:    base64.StdEncoding.EncodeToString(payloadBytes),
		Signatures: make([]Signature, 0, len(privKeys)),
	}
	for _, priv := range privKeys {
		if len(priv) != ed25519.PrivateKeySize {
			return nil, errors.New("私钥长度非法")
		}
		pub := priv.Public().(ed25519.PublicKey)
		sig := ed25519.Sign(priv, payloadBytes)
		env.Signatures = append(env.Signatures, Signature{
			KeyID: KeyID(pub),
			Sig:   base64.StdEncoding.EncodeToString(sig),
		})
	}
	out, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// VerifySignedManifest 验证清单的 Ed25519 签名与字段合法性。
// 任一把 pubKeys 验证通过即接受（用于主备公钥轮换）。pubKeys 为空时返回 ErrNoPublicKeys。
func VerifySignedManifest(data []byte, pubKeys []ed25519.PublicKey) (*ReleaseManifest, error) {
	if len(pubKeys) == 0 {
		return nil, ErrNoPublicKeys
	}
	var env SignedManifest
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("清单格式错误: %w", err)
	}
	if env.Payload == "" || len(env.Signatures) == 0 {
		return nil, ErrInvalidSignature
	}
	payloadBytes, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil, fmt.Errorf("清单载荷解码失败: %w", err)
	}

	verified := false
	for _, s := range env.Signatures {
		sigBytes, err := base64.StdEncoding.DecodeString(s.Sig)
		if err != nil || len(sigBytes) != ed25519.SignatureSize {
			continue
		}
		for _, pub := range pubKeys {
			if len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, payloadBytes, sigBytes) {
				verified = true
				break
			}
		}
		if verified {
			break
		}
	}
	if !verified {
		return nil, ErrInvalidSignature
	}

	var m ReleaseManifest
	if err := json.Unmarshal(payloadBytes, &m); err != nil {
		return nil, fmt.Errorf("清单正文解析失败: %w", err)
	}
	if err := validateManifest(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

// SelectArtifact 检查通道、版本严格高于当前版本，并挑选匹配平台的产物。
func SelectArtifact(m *ReleaseManifest, currentVersion, channel, goos, goarch string) (*ReleaseArtifact, error) {
	if m == nil {
		return nil, errors.New("空清单")
	}
	if channel != "" && m.Channel != channel {
		return nil, fmt.Errorf("%w: 清单=%s 本机=%s", ErrChannelMismatch, m.Channel, channel)
	}
	if !VersionGreater(m.Version, currentVersion) {
		return nil, fmt.Errorf("%w: 候选=%s 当前=%s", ErrVersionNotNewer, m.Version, currentVersion)
	}
	for i := range m.Artifacts {
		a := &m.Artifacts[i]
		if a.OS == goos && a.Arch == goarch {
			return a, nil
		}
	}
	return nil, fmt.Errorf("%w: %s/%s", ErrPlatformNotFound, goos, goarch)
}

func validateManifest(m *ReleaseManifest) error {
	if m.SchemaVersion != ManifestSchemaVersion {
		return fmt.Errorf("不支持的清单 schema_version %d", m.SchemaVersion)
	}
	if _, err := ParseVersion(m.Version); err != nil {
		return fmt.Errorf("清单版本非法: %w", err)
	}
	if m.Channel != "stable" && m.Channel != "beta" {
		return fmt.Errorf("清单通道非法: %q", m.Channel)
	}
	if len(m.Artifacts) == 0 {
		return errors.New("清单不含任何产物")
	}
	for _, a := range m.Artifacts {
		if a.OS == "" || a.Arch == "" {
			return errors.New("产物缺少 os/arch")
		}
		if err := validateAssetFilename(a.File); err != nil {
			return err
		}
		if len(a.SHA256) != 64 {
			return fmt.Errorf("产物 %s 哈希长度非法", a.File)
		}
		if _, err := hex.DecodeString(a.SHA256); err != nil {
			return fmt.Errorf("产物 %s 哈希非法: %w", a.File, err)
		}
		if a.Size <= 0 {
			return fmt.Errorf("产物 %s 大小非法: %d", a.File, a.Size)
		}
	}
	return nil
}

func validateAssetFilename(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("非法文件名: %q", name)
	}
	if strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		return fmt.Errorf("文件名不得包含路径分隔符: %q", name)
	}
	return nil
}
