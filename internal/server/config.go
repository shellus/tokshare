package server

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

const (
	maxConfigFileBytes = 256 << 10 // 256 KiB
	bcryptMaxBytes     = 72
	bcryptCost         = 12
	defaultLockTimeout = 5 * time.Second
	defaultLockStale   = 30 * time.Second
)

var (
	bcryptHashRE  = regexp.MustCompile(`^\$2[aby]\$(0[4-9]|[12][0-9]|3[01])\$[./A-Za-z0-9]{53}$`)
	dangerousKeys = map[string]bool{
		"__proto__":   true,
		"constructor": true,
		"prototype":   true,
	}
)

// OTAConfig 是服务端 OTA 发布镜像同步配置。
type OTAConfig struct {
	SyncEnabled   bool
	GitHubRepo    string
	GitHubAPIBase string
	ProxyURL      string
	SyncInterval  time.Duration
	Channels      []string
}

// ServerConfig 是服务端运行时配置（只保存管理员密码 hash，不保存明文）。
type ServerConfig struct {
	Listen            string
	DataDir           string
	DownloadDir       string
	TrustedProxies    []netip.Prefix
	SelfRegister      bool
	AdminPasswordHash string
	OTA               OTAConfig
}

type rawServerConfig struct {
	Version        int            `yaml:"version"`
	Listen         string         `yaml:"listen"`
	DataDir        string         `yaml:"data_dir"`
	DownloadDir    string         `yaml:"download_dir"`
	TrustedProxies []string       `yaml:"trusted_proxies"`
	SelfRegister   *bool          `yaml:"self_register"`
	Admin          rawAdminConfig `yaml:"admin"`
	OTA            rawOTAConfig   `yaml:"ota"`
}

type rawAdminConfig struct {
	Password string `yaml:"password"`
}

type rawOTAConfig struct {
	SyncEnabled   bool     `yaml:"sync_enabled"`
	GitHubRepo    string   `yaml:"github_repo"`
	GitHubAPIBase string   `yaml:"github_api_base"`
	ProxyURL      string   `yaml:"proxy_url"`
	SyncInterval  string   `yaml:"sync_interval"`
	Channels      []string `yaml:"channels"`
}

// ConfigManager 管理 config.yaml 的加载、校验与原子写回，是服务端配置的唯一边界。
type ConfigManager struct {
	path        string
	baseDir     string
	lockTimeout time.Duration
	lockStale   time.Duration
	renameFn    func(oldpath, newpath string) error

	mu  sync.RWMutex
	cfg ServerConfig
}

// LoadConfig 读取并严格校验 config.yaml；若 admin.password 为明文则以 bcrypt cost 12 升级并原子回写。
func LoadConfig(path string) (*ConfigManager, error) {
	return loadConfigWithOptions(path, defaultLockTimeout, defaultLockStale, os.Rename)
}

func loadConfigWithOptions(path string, lockTimeout, lockStale time.Duration, renameFn func(string, string) error) (*ConfigManager, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("config: 解析路径失败: %w", err)
	}
	cm := &ConfigManager{
		path:        absPath,
		baseDir:     filepath.Dir(absPath),
		lockTimeout: lockTimeout,
		lockStale:   lockStale,
		renameFn:    renameFn,
	}

	raw, doc, cfg, needsUpgrade, err := cm.readAndValidate()
	if err != nil {
		return nil, err
	}
	if !needsUpgrade {
		cm.cfg = cfg
		return cm, nil
	}
	_ = raw
	_ = doc

	// 需要明文升级时获取跨进程锁并在锁内重读，确保并发首次加载只升级一次。
	unlock, err := cm.acquireLock()
	if err != nil {
		return nil, err
	}
	defer unlock()

	raw, doc, cfg, needsUpgrade, err = cm.readAndValidate()
	if err != nil {
		return nil, err
	}
	if !needsUpgrade {
		cm.cfg = cfg
		return cm, nil
	}

	hashBytes, err := bcrypt.GenerateFromPassword([]byte(raw.Admin.Password), bcryptCost)
	if err != nil {
		return nil, errors.New("config: 生成管理员密码 hash 失败")
	}
	hashStr := string(hashBytes)

	if err := setMappingScalarPath(doc, []string{"admin", "password"}, hashStr, "!!str"); err != nil {
		return nil, fmt.Errorf("config: 更新配置节点失败: %w", err)
	}
	if err := cm.writeDocAtomic(doc); err != nil {
		return nil, fmt.Errorf("config: 管理员密码升级写回失败: %w", err)
	}
	cfg.AdminPasswordHash = hashStr
	cm.cfg = cfg
	return cm, nil
}

// NewMemoryConfigManager 创建纯内存配置管理器（用于无需配置文件的测试）。
func NewMemoryConfigManager(cfg ServerConfig) *ConfigManager {
	return &ConfigManager{cfg: cfg}
}

// Current 返回当前配置的只读副本。
func (cm *ConfigManager) Current() ServerConfig {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	cp := cm.cfg
	if len(cm.cfg.TrustedProxies) > 0 {
		cp.TrustedProxies = append([]netip.Prefix(nil), cm.cfg.TrustedProxies...)
	}
	if len(cm.cfg.OTA.Channels) > 0 {
		cp.OTA.Channels = append([]string(nil), cm.cfg.OTA.Channels...)
	}
	return cp
}

// UpdateSelfRegister 更新自助创建开关；存在配置文件时在跨进程锁内通过 AST 原子写回。
func (cm *ConfigManager) UpdateSelfRegister(enabled bool) error {
	if cm.path == "" {
		cm.mu.Lock()
		cm.cfg.SelfRegister = enabled
		cm.mu.Unlock()
		return nil
	}

	unlock, err := cm.acquireLock()
	if err != nil {
		return err
	}
	defer unlock()

	_, doc, cfg, needsUpgrade, err := cm.readAndValidate()
	if err != nil {
		return err
	}
	if needsUpgrade {
		return errors.New("config: 管理员密码尚未升级，拒绝更新")
	}
	val := "false"
	if enabled {
		val = "true"
	}
	if err := setMappingScalarPath(doc, []string{"self_register"}, val, "!!bool"); err != nil {
		return fmt.Errorf("config: 更新 self_register 失败: %w", err)
	}
	if err := cm.writeDocAtomic(doc); err != nil {
		return fmt.Errorf("config: 写回配置失败: %w", err)
	}
	cfg.SelfRegister = enabled
	cm.mu.Lock()
	cm.cfg = cfg
	cm.mu.Unlock()
	return nil
}

// VerifyAdminPassword 校验站点管理员明文密码；拒绝超过 72 UTF-8 字节的输入以防 bcrypt 截断。
func VerifyAdminPassword(hash, password string) bool {
	if hash == "" || password == "" {
		return false
	}
	if len([]byte(password)) > bcryptMaxBytes {
		return false
	}
	norm, ok := normalizeBcryptHash(hash)
	if !ok {
		return false
	}
	return bcrypt.CompareHashAndPassword(norm, []byte(password)) == nil
}

func normalizeBcryptHash(hash string) ([]byte, bool) {
	if !bcryptHashRE.MatchString(hash) {
		return nil, false
	}
	// Go x/crypto/bcrypt 原生支持 $2a$ 与 $2b$；$2y$ 算法等价于 $2b$，仅在内存校验时转换，磁盘原样保留。
	if strings.HasPrefix(hash, "$2y$") {
		hash = "$2b$" + hash[4:]
	}
	b := []byte(hash)
	if _, err := bcrypt.Cost(b); err != nil {
		return nil, false
	}
	return b, true
}

func (cm *ConfigManager) readAndValidate() (*rawServerConfig, *yaml.Node, ServerConfig, bool, error) {
	info, err := os.Stat(cm.path)
	if err != nil {
		return nil, nil, ServerConfig{}, false, fmt.Errorf("config: 读取文件信息失败: %w", err)
	}
	if info.Size() > maxConfigFileBytes {
		return nil, nil, ServerConfig{}, false, fmt.Errorf("config: 文件超过最大限制 %d 字节", maxConfigFileBytes)
	}
	data, err := os.ReadFile(cm.path)
	if err != nil {
		return nil, nil, ServerConfig{}, false, fmt.Errorf("config: 读取文件失败: %w", err)
	}
	if len(data) > maxConfigFileBytes {
		return nil, nil, ServerConfig{}, false, fmt.Errorf("config: 文件超过最大限制 %d 字节", maxConfigFileBytes)
	}
	if !utf8.Valid(data) {
		return nil, nil, ServerConfig{}, false, errors.New("config: 必须为有效的 UTF-8 编码")
	}

	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil {
		return nil, nil, ServerConfig{}, false, errors.New("config: YAML 语法无效")
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, nil, ServerConfig{}, false, errors.New("config: 只允许单个 YAML 文档")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, ServerConfig{}, false, errors.New("config: 顶层必须为映射对象")
	}
	if err := validateYAMLNode(doc.Content[0]); err != nil {
		return nil, nil, ServerConfig{}, false, err
	}

	// 使用 KnownFields(true) 严格校验字段名，拒绝未知字段。
	var raw rawServerConfig
	strictDec := yaml.NewDecoder(bytes.NewReader(data))
	strictDec.KnownFields(true)
	if err := strictDec.Decode(&raw); err != nil {
		return nil, nil, ServerConfig{}, false, errors.New("config: 包含未知字段或类型不匹配")
	}

	cfg, needsUpgrade, err := cm.validateRaw(&raw)
	if err != nil {
		return nil, nil, ServerConfig{}, false, err
	}
	return &raw, &doc, cfg, needsUpgrade, nil
}

func validateYAMLNode(n *yaml.Node) error {
	if n == nil {
		return nil
	}
	if n.Anchor != "" {
		return errors.New("config: 不允许使用 YAML anchor")
	}
	if n.Kind == yaml.AliasNode {
		return errors.New("config: 不允许使用 YAML alias")
	}
	if n.Tag == "!!merge" {
		return errors.New("config: 不允许使用 YAML merge key")
	}
	switch n.Kind {
	case yaml.MappingNode:
		seen := make(map[string]bool, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			v := n.Content[i+1]
			if k.Kind != yaml.ScalarNode {
				return errors.New("config: 映射键必须为标量")
			}
			if k.Tag == "!!merge" || k.Value == "<<" {
				return errors.New("config: 不允许使用 YAML merge key")
			}
			if dangerousKeys[k.Value] {
				return errors.New("config: 包含禁止的键名")
			}
			if seen[k.Value] {
				return fmt.Errorf("config: 存在重复键 %q", k.Value)
			}
			seen[k.Value] = true
			if err := validateYAMLNode(k); err != nil {
				return err
			}
			if err := validateYAMLNode(v); err != nil {
				return err
			}
		}
	case yaml.SequenceNode, yaml.DocumentNode:
		for _, c := range n.Content {
			if err := validateYAMLNode(c); err != nil {
				return err
			}
		}
	}
	return nil
}

func (cm *ConfigManager) validateRaw(raw *rawServerConfig) (ServerConfig, bool, error) {
	if raw.Version != 1 {
		return ServerConfig{}, false, errors.New("config: version 必须为 1")
	}
	listen := strings.TrimSpace(raw.Listen)
	if listen == "" {
		return ServerConfig{}, false, errors.New("config: listen 不能为空")
	}
	dataDir := strings.TrimSpace(raw.DataDir)
	if dataDir == "" {
		return ServerConfig{}, false, errors.New("config: data_dir 不能为空")
	}
	if !filepath.IsAbs(dataDir) {
		dataDir = filepath.Join(cm.baseDir, dataDir)
	}
	downloadDir := strings.TrimSpace(raw.DownloadDir)
	if downloadDir == "" {
		downloadDir = filepath.Join(dataDir, "downloads")
	} else if !filepath.IsAbs(downloadDir) {
		downloadDir = filepath.Join(cm.baseDir, downloadDir)
	}

	proxies := make([]netip.Prefix, 0, len(raw.TrustedProxies))
	for _, entry := range raw.TrustedProxies {
		s := strings.TrimSpace(entry)
		if p, err := netip.ParsePrefix(s); err == nil {
			proxies = append(proxies, p)
			continue
		}
		if a, err := netip.ParseAddr(s); err == nil {
			a = a.Unmap()
			proxies = append(proxies, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		return ServerConfig{}, false, errors.New("config: trusted_proxies 包含无效的 IP 或 CIDR")
	}

	selfRegister := true
	if raw.SelfRegister != nil {
		selfRegister = *raw.SelfRegister
	}

	// 校验 admin.password，注意绝不在错误中输出密码或 hash 原文。
	pw := raw.Admin.Password
	var passwordHash string
	var needsUpgrade bool
	if pw != "" {
		if strings.HasPrefix(pw, "$2") {
			if _, ok := normalizeBcryptHash(pw); !ok {
				return ServerConfig{}, false, errors.New("config: admin.password 是无效的 bcrypt hash（仅支持完整的 $2a$/$2b$/$2y$）")
			}
			passwordHash = pw
		} else {
			if len([]byte(pw)) > bcryptMaxBytes {
				return ServerConfig{}, false, errors.New("config: admin.password 明文超过 72 字节上限")
			}
			needsUpgrade = true
		}
	}

	otaCfg, err := validateOTAConfig(raw.OTA)
	if err != nil {
		return ServerConfig{}, false, err
	}

	return ServerConfig{
		Listen:            listen,
		DataDir:           dataDir,
		DownloadDir:       downloadDir,
		TrustedProxies:    proxies,
		SelfRegister:      selfRegister,
		AdminPasswordHash: passwordHash,
		OTA:               otaCfg,
	}, needsUpgrade, nil
}

func validateOTAConfig(raw rawOTAConfig) (OTAConfig, error) {
	interval := time.Hour
	if s := strings.TrimSpace(raw.SyncInterval); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d < time.Minute {
			return OTAConfig{}, errors.New("config: ota.sync_interval 必须为有效时长且不少于 1m")
		}
		interval = d
	}

	channels := []string{"stable", "beta"}
	if len(raw.Channels) > 0 {
		seen := make(map[string]bool, len(raw.Channels))
		channels = make([]string, 0, len(raw.Channels))
		for _, ch := range raw.Channels {
			ch = strings.TrimSpace(ch)
			if ch != "stable" && ch != "beta" {
				return OTAConfig{}, errors.New("config: ota.channels 仅支持 stable 与 beta")
			}
			if !seen[ch] {
				seen[ch] = true
				channels = append(channels, ch)
			}
		}
	}

	repo := strings.TrimSpace(raw.GitHubRepo)
	if raw.SyncEnabled {
		parts := strings.Split(repo, "/")
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" || strings.ContainsAny(repo, " \t\r\n") {
			return OTAConfig{}, errors.New("config: 启用 ota.sync_enabled 时 ota.github_repo 必须为 owner/repo 格式")
		}
	}

	apiBase := strings.TrimSpace(raw.GitHubAPIBase)
	if apiBase != "" {
		u, err := url.Parse(apiBase)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return OTAConfig{}, errors.New("config: ota.github_api_base 必须为有效的 http/https URL")
		}
	}

	proxyURL := strings.TrimSpace(raw.ProxyURL)
	if proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil || u.Host == "" {
			return OTAConfig{}, errors.New("config: ota.proxy_url 格式无效")
		}
		switch u.Scheme {
		case "http", "https", "socks5", "socks5h":
		default:
			return OTAConfig{}, errors.New("config: ota.proxy_url 仅支持 http/https/socks5/socks5h 协议")
		}
	}

	return OTAConfig{
		SyncEnabled:   raw.SyncEnabled,
		GitHubRepo:    repo,
		GitHubAPIBase: apiBase,
		ProxyURL:      proxyURL,
		SyncInterval:  interval,
		Channels:      channels,
	}, nil
}

func setMappingScalarPath(doc *yaml.Node, path []string, value, tag string) error {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return errors.New("无效的 YAML 文档节点")
	}
	cur := doc.Content[0]
	for idx, key := range path {
		if cur.Kind != yaml.MappingNode {
			return errors.New("路径节点不是映射")
		}
		found := -1
		for i := 0; i+1 < len(cur.Content); i += 2 {
			if cur.Content[i].Value == key {
				found = i + 1
				break
			}
		}
		isLast := idx == len(path)-1
		if isLast {
			if found >= 0 {
				node := cur.Content[found]
				node.Kind = yaml.ScalarNode
				node.Tag = tag
				node.Value = value
				if tag == "!!str" {
					node.Style = yaml.DoubleQuotedStyle
				} else {
					node.Style = 0
				}
				return nil
			}
			kNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
			vNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value}
			if tag == "!!str" {
				vNode.Style = yaml.DoubleQuotedStyle
			}
			cur.Content = append(cur.Content, kNode, vNode)
			return nil
		}
		if found < 0 {
			kNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
			mNode := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			cur.Content = append(cur.Content, kNode, mNode)
			cur = mNode
		} else {
			cur = cur.Content[found]
		}
	}
	return nil
}

func (cm *ConfigManager) writeDocAtomic(doc *yaml.Node) error {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	dir := filepath.Dir(cm.path)
	rnd := make([]byte, 8)
	if _, err := rand.Read(rnd); err != nil {
		return err
	}
	tmpPath := filepath.Join(dir, ".config-"+hex.EncodeToString(rnd)+".tmp")
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	rename := cm.renameFn
	if rename == nil {
		rename = os.Rename
	}
	if err := rename(tmpPath, cm.path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (cm *ConfigManager) acquireLock() (func(), error) {
	lockPath := cm.path + ".lock"
	deadline := time.Now().Add(cm.lockTimeout)
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d %d\n", os.Getpid(), time.Now().UnixMilli())
			_ = f.Close()
			return func() {
				_ = os.Remove(lockPath)
			}, nil
		}
		// Windows 上锁文件处于待删除状态时，重新创建返回“拒绝访问”而非“已存在”，须等待重试。
		pendingDelete := runtime.GOOS == "windows" && errors.Is(err, os.ErrPermission)
		if !errors.Is(err, os.ErrExist) && (!pendingDelete || time.Now().After(deadline)) {
			return nil, fmt.Errorf("config: 无法获取配置锁: %w", err)
		}
		// 检查是否为失效/陈旧锁。
		if info, serr := os.Stat(lockPath); serr == nil {
			if time.Since(info.ModTime()) > cm.lockStale {
				_ = os.Remove(lockPath)
				continue
			}
		}
		if time.Now().After(deadline) {
			return nil, errors.New("config: 等待配置锁超时")
		}
		time.Sleep(25 * time.Millisecond)
	}
}
