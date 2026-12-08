// Package config 是客户端配置与目录布局的唯一入口（服务端配置在 internal/server）。
package config

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// Home 返回 tokshare 目录：TOKSHARE_HOME，默认 ~/.tokshare。
func Home() (string, error) {
	if h := os.Getenv("TOKSHARE_HOME"); h != "" {
		return filepath.Abs(h)
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(u, ".tokshare"), nil
}

// Layout 是固定目录布局。hook 始终调用 Bin 下的程序，升级不改第三方配置。
type Layout struct{ Root string }

func (l Layout) Config() string   { return filepath.Join(l.Root, "config.yaml") }
func (l Layout) StateDB() string  { return filepath.Join(l.Root, "state.db") }
func (l Layout) StateBak() string { return filepath.Join(l.Root, "state.db.bak") }
func (l Layout) Spool() string    { return filepath.Join(l.Root, "spool") }
func (l Layout) Bin() string      { return filepath.Join(l.Root, "bin") }
func (l Layout) Install() string  { return filepath.Join(l.Root, "install") } // 第三方配置备份
func (l Layout) Update() string   { return filepath.Join(l.Root, "update") }  // OTA 状态、健康标记、黑名单
func (l Layout) Log() string      { return filepath.Join(l.Root, "agent.log") }

// PluginStatus 是 Antigravity App 插件写出的状态文件，agent 读取后随诊断上报。
func (l Layout) PluginStatus() string { return filepath.Join(l.Root, "plugin-status.json") }

type Target struct {
	Server string `yaml:"server"`
	Key    string `yaml:"key"`
}

// UpdatePolicy 取值 auto / notify / off。
type Update struct {
	Policy  string `yaml:"policy"`
	Channel string `yaml:"channel"` // stable / beta
}

// QuotaProbe 控制 Antigravity CLI 无界面额度探针。Enabled 为 nil 时默认开启。
type QuotaProbe struct {
	Enabled *bool `yaml:"enabled,omitempty"`
}

type Config struct {
	Version    int               `yaml:"version"`
	HostID     string            `yaml:"host_id"`
	Targets    []Target          `yaml:"targets"`
	DataDir    map[string]string `yaml:"data_dir,omitempty"` // 客户端 -> 数据目录覆盖
	Update     Update            `yaml:"update"`
	QuotaProbe QuotaProbe        `yaml:"quota_probe,omitempty"`
}

// QuotaProbeEnabled 返回是否启用 Antigravity CLI 额度探针（默认开启）。
func (c *Config) QuotaProbeEnabled() bool {
	if c == nil || c.QuotaProbe.Enabled == nil {
		return true
	}
	return *c.QuotaProbe.Enabled
}

// Load 读取配置；不存在时返回带新 host_id 的默认配置与 os.ErrNotExist，由调用方决定是否 Save。
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return nil, err
		}
		return &Config{Version: 1, HostID: hex.EncodeToString(id), Update: Update{"auto", "stable"}}, os.ErrNotExist
	}
	if err != nil {
		return nil, err
	}
	var c Config
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err := d.Decode(&c); err != nil {
		return nil, fmt.Errorf("config.yaml: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return nil, errors.New("config.yaml: 只允许单个文档")
	}
	return &c, c.validate()
}

func (c *Config) validate() error {
	if c.Version != 1 {
		return fmt.Errorf("config.yaml: 不支持的 version %d", c.Version)
	}
	if c.HostID == "" {
		return errors.New("config.yaml: 缺少 host_id")
	}
	switch c.Update.Policy {
	case "auto", "notify", "off":
	default:
		return errors.New("config.yaml: update.policy 必须为 auto/notify/off")
	}
	switch c.Update.Channel {
	case "stable", "beta":
	default:
		return errors.New("config.yaml: update.channel 必须为 stable/beta")
	}
	return nil
}

// Save 以同目录临时文件 + rename 原子写入，权限 0600。
func Save(path string, c *Config) error {
	if err := c.validate(); err != nil {
		return err
	}
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, b, 0o600)
}

// WriteFileAtomic 供配置与第三方配置写入共用。
func WriteFileAtomic(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tokshare-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
