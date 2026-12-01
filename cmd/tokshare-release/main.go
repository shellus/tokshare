// tokshare-release 是供 CI 与发布流程使用的清单生成与 Ed25519 签名小工具。
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"tokshare/internal/config"
	"tokshare/internal/ota"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("用法: tokshare-release <keygen|manifest|verify>")
	}
	switch args[0] {
	case "keygen":
		return runKeygen(args[1:])
	case "manifest":
		return runManifest(args[1:])
	case "verify":
		return runVerify(args[1:])
	default:
		return fmt.Errorf("未知子命令 %q（应为 keygen / manifest / verify）", args[0])
	}
}

func runKeygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	fmt.Printf("KEY_ID=%s\n", ota.KeyID(pub))
	fmt.Printf("PUBLIC_KEY_HEX=%s\n", hex.EncodeToString(pub))
	fmt.Printf("PRIVATE_KEY_SEED_HEX=%s\n", hex.EncodeToString(priv.Seed()))
	return nil
}

func runManifest(args []string) error {
	fs := flag.NewFlagSet("manifest", flag.ContinueOnError)
	version := fs.String("version", "", "发布版本号（如 v1.0.0 或 v1.0.0-beta.1）")
	channel := fs.String("channel", "", "发布通道（stable/beta，默认按版本后缀推导）")
	dir := fs.String("dir", "", "包含发布压缩包的目录")
	out := fs.String("out", "", "输出签名清单文件路径")
	notes := fs.String("notes", "", "可选发布说明")
	minProto := fs.Int("min-protocol", 1, "最低兼容协议版本")
	keyEnv := fs.String("key-env", "TOKSHARE_OTA_PRIVATE_KEY", "读取主私钥的环境变量名")
	backupKeyEnv := fs.String("backup-key-env", "TOKSHARE_OTA_BACKUP_PRIVATE_KEY", "读取备私钥的可选环境变量名")
	keyFile := fs.String("key-file", "", "从文件读取主私钥（优先于 --key-env）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *version == "" || *dir == "" || *out == "" {
		return errors.New("必须指定 --version、--dir 与 --out")
	}

	var privKeys []ed25519.PrivateKey
	var rawPrimary string
	if *keyFile != "" {
		b, err := os.ReadFile(*keyFile)
		if err != nil {
			return fmt.Errorf("读取私钥文件失败: %w", err)
		}
		rawPrimary = string(b)
	} else {
		rawPrimary = os.Getenv(*keyEnv)
	}
	if strings.TrimSpace(rawPrimary) == "" {
		return fmt.Errorf("缺少签名私钥（请设置环境变量 %s 或提供 --key-file），已跳过签名并终止发布", *keyEnv)
	}
	primary, err := ota.ParsePrivateKey(rawPrimary)
	if err != nil {
		return fmt.Errorf("主私钥无效: %w", err)
	}
	privKeys = append(privKeys, primary)

	if *backupKeyEnv != "" {
		if rawBackup := strings.TrimSpace(os.Getenv(*backupKeyEnv)); rawBackup != "" {
			bk, err := ota.ParsePrivateKey(rawBackup)
			if err != nil {
				return fmt.Errorf("备私钥无效: %w", err)
			}
			privKeys = append(privKeys, bk)
		}
	}

	m, err := ota.BuildManifestFromDir(*version, *channel, *dir, *notes, *minProto)
	if err != nil {
		return err
	}
	signed, err := ota.SignManifest(m, privKeys...)
	if err != nil {
		return err
	}
	if err := config.WriteFileAtomic(*out, signed, 0o644); err != nil {
		return err
	}
	fmt.Printf("已生成并签名清单 %s（version=%s channel=%s artifacts=%d sigs=%d）\n",
		*out, m.Version, m.Channel, len(m.Artifacts), len(privKeys))
	return nil
}

func runVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	manifestPath := fs.String("manifest", "", "签名清单文件路径")
	dir := fs.String("dir", "", "可选产物目录，传入时同时校验全部产物大小与 SHA-256")
	pubSpec := fs.String("pubkey", "", "公钥（hex/base64 或文件路径，多把可用逗号分隔）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *manifestPath == "" || *pubSpec == "" {
		return errors.New("必须指定 --manifest 与 --pubkey")
	}

	var pubKeys []ed25519.PublicKey
	for _, item := range strings.Split(*pubSpec, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		raw := item
		if b, err := os.ReadFile(item); err == nil {
			raw = string(b)
		}
		k, err := ota.ParsePublicKey(raw)
		if err != nil {
			return fmt.Errorf("公钥 %q 无效: %w", item, err)
		}
		pubKeys = append(pubKeys, k)
	}

	rawManifest, err := os.ReadFile(*manifestPath)
	if err != nil {
		return err
	}
	m, err := ota.VerifyDirAgainstManifest(rawManifest, *dir, pubKeys)
	if err != nil {
		return err
	}
	fmt.Printf("校验通过：version=%s channel=%s artifacts=%d\n", m.Version, m.Channel, len(m.Artifacts))
	return nil
}
