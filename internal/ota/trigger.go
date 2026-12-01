package ota

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net/http"
	"sync"
	"time"

	"tokshare/internal/config"
)

const (
	DefaultCheckInterval = 6 * time.Hour
	DefaultMaxJitter     = 10 * time.Minute
)

// AgentUpdaterOptions 配置 agent 侧的 OTA 自动触发器。
type AgentUpdaterOptions struct {
	Layout         config.Layout
	CurrentVersion string
	Policy         string // auto / notify / off
	Channel        string // stable / beta
	Sources        []Source
	PublicKeys     []ed25519.PublicKey // 为空时回退 DefaultPublicKeys()
	HTTPClient     *http.Client
	CheckInterval  time.Duration // 默认 6 小时
	MaxJitter      time.Duration // 默认 10 分钟（0~MaxJitter 随机延迟）
	SkipSelfCheck  bool
	// OnRestart 在新版替换完成后被调用，通常由 agent 触发优雅停机并以 ExitCodeRestartForUpgrade 退出。
	OnRestart func(newVersion string)
	// OnNotify 在 notify 策略下发现可用新版本时调用。
	OnNotify func(newVersion string)
	Logf     func(format string, args ...any)
}

// AgentUpdater 供 internal/agent 接线使用，统一处理：
// 1. 心跳响应携带的 latest_version（0~10 分钟随机延迟）
// 2. 服务端返回 426（立即触发，无随机延迟）
// 3. 无心跳时每 6 小时自查
// 4. 策略 auto / notify / off 与通道 stable / beta（支持运行期热更新）
type AgentUpdater struct {
	opts      AgentUpdaterOptions
	pubKeys   []ed25519.PublicKey
	triggerCh chan triggerEvent

	mu        sync.Mutex
	policy    string
	channel   string
	sources   []Source
	scheduled bool
	lastCheck time.Time
}

type triggerEvent struct {
	immediate bool
	reason    string
}

func NewAgentUpdater(opts AgentUpdaterOptions) *AgentUpdater {
	if opts.CurrentVersion == "" {
		opts.CurrentVersion = Version
	}
	if opts.Policy == "" {
		opts.Policy = "auto"
	}
	if opts.Channel == "" {
		opts.Channel = "stable"
	}
	if opts.CheckInterval <= 0 {
		opts.CheckInterval = DefaultCheckInterval
	}
	if opts.MaxJitter < 0 {
		opts.MaxJitter = 0
	} else if opts.MaxJitter == 0 {
		opts.MaxJitter = DefaultMaxJitter
	}
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	keys := opts.PublicKeys
	if len(keys) == 0 {
		keys = DefaultPublicKeys()
	}
	return &AgentUpdater{
		opts:      opts,
		pubKeys:   keys,
		policy:    opts.Policy,
		channel:   opts.Channel,
		sources:   append([]Source(nil), opts.Sources...),
		triggerCh: make(chan triggerEvent, 4),
	}
}

// UpdateConfig 在 config.yaml 变更时动态更新 OTA 策略、通道与下载源列表，无需重启 agent。
func (u *AgentUpdater) UpdateConfig(policy, channel string, sources []Source) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if policy != "" {
		u.policy = policy
	}
	if channel != "" {
		u.channel = channel
	}
	if sources != nil {
		u.sources = append([]Source(nil), sources...)
	}
}

func (u *AgentUpdater) snapshotConfig() (policy, channel string, sources []Source) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.policy, u.channel, append([]Source(nil), u.sources...)
}

// Run 启动后台 6 小时自查与异步升级循环，直到 ctx 取消。
// 即使启动时 policy 为 off 也保持监听，以便运行期改回 auto/notify 后立即生效。
func (u *AgentUpdater) Run(ctx context.Context) {
	if len(u.pubKeys) == 0 {
		<-ctx.Done()
		return
	}

	ticker := time.NewTicker(u.opts.CheckInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			u.mu.Lock()
			policy := u.policy
			recent := time.Since(u.lastCheck) < u.opts.CheckInterval/2
			u.mu.Unlock()
			if policy == "off" || recent {
				continue
			}
			u.handleTrigger(ctx, triggerEvent{immediate: false, reason: "periodic"})
		case ev := <-u.triggerCh:
			u.handleTrigger(ctx, ev)
		}
	}
}

// OnHeartbeat 供 agent 收到 IngestResponse 后调用。
func (u *AgentUpdater) OnHeartbeat(latestVersions map[string]string) {
	if len(u.pubKeys) == 0 {
		return
	}
	policy, channel, _ := u.snapshotConfig()
	if policy == "off" {
		return
	}
	cand := latestVersions[channel]
	if cand == "" || !VersionGreater(cand, u.opts.CurrentVersion) {
		return
	}
	st, err := LoadState(u.opts.Layout)
	if err == nil && st.IsBlacklisted(cand) {
		return
	}
	u.enqueue(false, "heartbeat:"+cand)
}

// OnProtocolUpgradeRequired 供 agent 收到服务端 HTTP 426 时调用。
// 遵循“服务端不能强制更改本机策略”：policy == off 时仅记录状态不升级；auto 时立即升级。
func (u *AgentUpdater) OnProtocolUpgradeRequired() {
	if len(u.pubKeys) == 0 {
		return
	}
	policy, _, _ := u.snapshotConfig()
	if policy == "off" {
		st, err := LoadState(u.opts.Layout)
		if err == nil {
			st.LastStatus = "upgrade_required:policy_off"
			_ = SaveState(u.opts.Layout, st)
		}
		return
	}
	u.enqueue(true, "http_426")
}

// Status 返回本机最近升级状态，供 Heartbeat.UpdateStatus 上报。
func (u *AgentUpdater) Status() string {
	return UpdateStatus(u.opts.Layout)
}

// MarkHealthy 在 agent 完成打开状态库、读配置与首轮扫描后调用。
func (u *AgentUpdater) MarkHealthy() error {
	return MarkHealthy(u.opts.Layout, u.opts.CurrentVersion)
}

func (u *AgentUpdater) enqueue(immediate bool, reason string) {
	u.mu.Lock()
	if u.scheduled && !immediate {
		u.mu.Unlock()
		return
	}
	u.scheduled = true
	u.mu.Unlock()

	select {
	case u.triggerCh <- triggerEvent{immediate: immediate, reason: reason}:
	default:
	}
}

func (u *AgentUpdater) handleTrigger(ctx context.Context, ev triggerEvent) {
	defer func() {
		u.mu.Lock()
		u.scheduled = false
		u.lastCheck = time.Now()
		u.mu.Unlock()
	}()

	if !ev.immediate && u.opts.MaxJitter > 0 {
		delay := cryptoJitter(u.opts.MaxJitter)
		if delay > 0 && !sleepCtx(ctx, delay) {
			return
		}
	}

	policy, channel, sources := u.snapshotConfig()
	if policy == "off" {
		return
	}

	st, err := LoadState(u.opts.Layout)
	if err != nil {
		st = &UpdateState{}
	}
	fetchOpts := FetchOptions{
		Sources:        sources,
		PublicKeys:     u.pubKeys,
		CurrentVersion: u.opts.CurrentVersion,
		Channel:        channel,
		State:          st,
		HTTPClient:     u.opts.HTTPClient,
		SkipSelfCheck:  u.opts.SkipSelfCheck,
	}

	if policy == "notify" {
		m, _, _, err := CheckManifest(ctx, fetchOpts)
		if err != nil {
			if !errors.Is(err, ErrVersionNotNewer) {
				u.opts.Logf("ota: 检查更新失败 (%s): %v", ev.reason, err)
			}
			return
		}
		st.AvailableVer = m.Version
		st.LastStatus = "available:" + m.Version
		st.LastCheckAt = time.Now().UTC().UnixMilli()
		_ = SaveState(u.opts.Layout, st)
		if u.opts.OnNotify != nil {
			u.opts.OnNotify(m.Version)
		}
		return
	}

	// policy == auto
	newVer, err := CheckAndApply(ctx, u.opts.Layout, fetchOpts)
	if err != nil {
		u.opts.Logf("ota: 自动升级失败 (%s): %v", ev.reason, err)
		return
	}
	if newVer == "" {
		return
	}
	u.opts.Logf("ota: 已替换至 %s，准备重启", newVer)
	if u.opts.OnRestart != nil {
		u.opts.OnRestart(newVer)
	}
}

func cryptoJitter(maxDur time.Duration) time.Duration {
	if maxDur <= 0 {
		return 0
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0
	}
	n := binary.LittleEndian.Uint64(buf[:])
	return time.Duration(n % uint64(maxDur))
}
