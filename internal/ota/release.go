package ota

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// BuildManifestFromDir 扫描 dir 下的 tokshare_<version>_<os>_<arch>.(tar.gz|zip) 产物并生成清单结构。
func BuildManifestFromDir(version, channel, dir, notes string, minProtocol int) (ReleaseManifest, error) {
	if _, err := ParseVersion(version); err != nil {
		return ReleaseManifest{}, err
	}
	if channel == "" {
		channel = ChannelFromVersion(version)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ReleaseManifest{}, err
	}
	prefix := "tokshare_" + version + "_"
	var artifacts []ReleaseArtifact
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		goos, goarch, ok := parseArtifactTarget(strings.TrimPrefix(name, prefix))
		if !ok {
			continue
		}
		hashHex, size, err := fileSHA256AndSize(filepath.Join(dir, name))
		if err != nil {
			return ReleaseManifest{}, err
		}
		artifacts = append(artifacts, ReleaseArtifact{
			OS:     goos,
			Arch:   goarch,
			File:   name,
			SHA256: hashHex,
			Size:   size,
		})
	}
	if len(artifacts) == 0 {
		return ReleaseManifest{}, fmt.Errorf("目录 %s 中未找到前缀为 %s 的发布包", dir, prefix)
	}
	sort.Slice(artifacts, func(i, j int) bool {
		if artifacts[i].OS != artifacts[j].OS {
			return artifacts[i].OS < artifacts[j].OS
		}
		return artifacts[i].Arch < artifacts[j].Arch
	})
	return ReleaseManifest{
		SchemaVersion: ManifestSchemaVersion,
		Version:       version,
		Channel:       channel,
		PublishedAt:   time.Now().UTC().UnixMilli(),
		MinProtocol:   minProtocol,
		Notes:         notes,
		Artifacts:     artifacts,
	}, nil
}

// VerifyDirAgainstManifest 校验签名清单并核对目录中全部产物的大小与 SHA-256。
func VerifyDirAgainstManifest(manifestBytes []byte, dir string, pubKeys []ed25519.PublicKey) (*ReleaseManifest, error) {
	m, err := VerifySignedManifest(manifestBytes, pubKeys)
	if err != nil {
		return nil, err
	}
	if dir == "" {
		return m, nil
	}
	for _, art := range m.Artifacts {
		hashHex, size, err := fileSHA256AndSize(filepath.Join(dir, art.File))
		if err != nil {
			return nil, fmt.Errorf("产物 %s: %w", art.File, err)
		}
		if size != art.Size {
			return nil, fmt.Errorf("产物 %s: %w (实际=%d 预期=%d)", art.File, ErrSizeMismatch, size, art.Size)
		}
		if !strings.EqualFold(hashHex, art.SHA256) {
			return nil, fmt.Errorf("产物 %s: %w", art.File, ErrHashMismatch)
		}
	}
	return m, nil
}

func parseArtifactTarget(rest string) (goos, goarch string, ok bool) {
	switch {
	case strings.HasSuffix(rest, ".tar.gz"):
		rest = strings.TrimSuffix(rest, ".tar.gz")
	case strings.HasSuffix(rest, ".zip"):
		rest = strings.TrimSuffix(rest, ".zip")
	default:
		return "", "", false
	}
	parts := strings.Split(rest, "_")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func fileSHA256AndSize(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	if n == 0 {
		return "", 0, errors.New("空文件")
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
