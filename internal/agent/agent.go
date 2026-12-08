package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"tokshare/internal/attribution"
	"tokshare/internal/collect"
	"tokshare/internal/config"
	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

const (
	DefaultScanInterval       = 10 * time.Second
	DefaultUploadMinInterval  = 15 * time.Second
	DefaultHeartbeatInterval  = 60 * time.Second
	DefaultBackfillBatchDelay = 1 * time.Second
	DefaultInitialBackoff     = 5 * time.Second
	DefaultMaxBackoff         = 5 * time.Minute
	DefaultMaxRateLimitWait   = 10 * time.Minute
	DefaultAuthRetryInterval  = 10 * time.Minute
	DefaultReconcileInterval  = 6 * time.Hour
	DefaultDowntimeThreshold  = 60 * time.Second
)

// UpdateNotifier 由 OTA 模块实现；心跳获知新版本或收到 426 时由 agent 回调。
type UpdateNotifier interface {
	OnHeartbeatVersion(ctx context.Context, targetServer string, latest map[string]string)
	OnUpgradeRequired(ctx context.Context, targetServer string)
	UpdateStatus() string
	MarkHealthy() error
}

// SpoolDrainer 消费本地 hook（statusLine/插件）落盘的脱敏观测与会话账号证据。
type SpoolDrainer interface {
	Drain(consume func(collect.Batch) error) error
}

// Deps 聚合所有外部依赖（采集器、账号源、切换日志、切换策略、spool、OTA 与额度探针回调），作为唯一装配点。
type Deps struct {
	Collectors       []collect.Collector
	AccountSources   []collect.AccountSource
	SwitchLogs       []collect.SwitchLog
	FollowsSwitch    map[model.Client]bool
	Spool            SpoolDrainer
	Updater          UpdateNotifier
	AgentVersion     string
	QuotaProbeRunner PTYRunner             // 无头伪终端执行器（为空时使用默认跨平台实现）
	StatusLineReady  func() (bool, string) // 检查 Antigravity CLI statusLine 是否已由 install 接入
	// Diagnostics 生成只读诊断快照随心跳上报（为空时不上报）；结果按 DiagnosticsInterval 缓存。
	Diagnostics func(ctx context.Context, now time.Time) (*protocol.Diagnostics, error)
}

// DiagnosticsInterval 是诊断快照的刷新间隔。
const DiagnosticsInterval = 5 * time.Minute

// Options 控制 agent 运行参数，测试可覆盖间隔、时钟与 HTTP 客户端。
type Options struct {
	ScanInterval           time.Duration
	UploadMinInterval      time.Duration
	HeartbeatInterval      time.Duration
	BackfillBatchDelay     time.Duration
	InitialBackoff         time.Duration
	MaxBackoff             time.Duration
	MaxRateLimitWait       time.Duration // 429 / 配额限流等待上限（事件暂停上限），默认 10m
	AuthRetryInterval      time.Duration
	ReconcileInterval      time.Duration
	DowntimeThreshold      time.Duration
	HTTPClient             *http.Client
	Now                    func() time.Time
	Logger                 *slog.Logger
	ConfigPath             string // 非空时，每轮扫描检测 config.yaml 变更并动态增删目标与更新 OTA 配置
	InitialAssignmentsPath string // 非空时，自动导入安装期“最近 7 天”确认的本地 manual 规则
	QuotaProbe             QuotaProbeOptions
}

func (o *Options) withDefaults() Options {
	out := *o
	if out.ScanInterval <= 0 {
		out.ScanInterval = DefaultScanInterval
	}
	if out.UploadMinInterval <= 0 {
		out.UploadMinInterval = DefaultUploadMinInterval
	}
	if out.HeartbeatInterval <= 0 {
		out.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if out.BackfillBatchDelay <= 0 {
		out.BackfillBatchDelay = DefaultBackfillBatchDelay
	}
	if out.InitialBackoff <= 0 {
		out.InitialBackoff = DefaultInitialBackoff
	}
	if out.MaxBackoff <= 0 {
		out.MaxBackoff = DefaultMaxBackoff
	}
	if out.MaxRateLimitWait <= 0 {
		out.MaxRateLimitWait = DefaultMaxRateLimitWait
	}
	if out.AuthRetryInterval <= 0 {
		out.AuthRetryInterval = DefaultAuthRetryInterval
	}
	if out.ReconcileInterval <= 0 {
		out.ReconcileInterval = DefaultReconcileInterval
	}
	if out.DowntimeThreshold <= 0 {
		out.DowntimeThreshold = DefaultDowntimeThreshold
	}
	if out.HTTPClient == nil {
		out.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	if out.Now == nil {
		out.Now = time.Now
	}
	if out.Logger == nil {
		out.Logger = slog.Default()
	}
	return out
}

// ScanSummary 汇总单轮本地扫描的结果。
type ScanSummary struct {
	EventsUpserted  int
	EventsCorrected int
	EventsDeleted   int
	ObsInserted     int
	Reattributed    int
	TimelineAdded   int
}

// Agent 管理本地扫描循环、归属更新与各目标独立上报。
type Agent struct {
	store *Store
	deps  Deps
	opts  Options

	cfgMu      sync.RWMutex
	cfg        *config.Config
	cfgModTime time.Time

	assignMu      sync.Mutex
	assignModTime time.Time

	spoolMu      sync.Mutex
	probeMu      sync.Mutex
	probeRunning bool

	hostname    string
	clockOffset atomic.Int64
	healthyOnce sync.Once

	workersMu sync.Mutex
	workers   map[string]*targetWorker
	runCtx    context.Context
	workersWG sync.WaitGroup

	diagMu sync.Mutex
	diagAt time.Time
	diag   *protocol.Diagnostics
}

// currentDiagnostics 返回缓存的诊断快照，过期时重新生成；生成失败时沿用上一份。
func (a *Agent) currentDiagnostics(ctx context.Context) *protocol.Diagnostics {
	if a.deps.Diagnostics == nil {
		return nil
	}
	a.diagMu.Lock()
	defer a.diagMu.Unlock()
	now := a.opts.Now()
	if !a.diagAt.IsZero() && now.Sub(a.diagAt) < DiagnosticsInterval {
		return a.diag
	}
	a.diagAt = now // 失败后同样按间隔重试，避免每次心跳都重复查询与记录日志
	d, err := a.deps.Diagnostics(ctx, now)
	if err != nil {
		a.opts.Logger.Warn("生成诊断快照失败", "err", err)
		return a.diag
	}
	a.diag = d
	return d
}

// New 创建 Agent 实例。调用方负责管理 Store 的生命周期（或调用 Close）。
func New(cfg *config.Config, store *Store, deps Deps, opts Options) (*Agent, error) {
	if cfg == nil {
		return nil, fmt.Errorf("agent: 缺少配置")
	}
	if store == nil {
		return nil, fmt.Errorf("agent: 缺少状态库")
	}
	o := opts.withDefaults()
	if deps.AgentVersion == "" {
		deps.AgentVersion = "dev"
	}
	if deps.FollowsSwitch == nil {
		deps.FollowsSwitch = map[model.Client]bool{}
	}

	host, _ := os.Hostname()
	if len(host) > 64 {
		host = host[:64]
	}

	a := &Agent{
		store:    store,
		deps:     deps,
		opts:     o,
		cfg:      cloneConfig(cfg),
		hostname: host,
		workers:  make(map[string]*targetWorker),
	}

	// 初始化 installed_at 与本地缓存的时钟偏差。
	ctx := context.Background()
	if _, err := store.EnsureInstalledAt(ctx, o.Now().UnixMilli()); err != nil {
		return nil, err
	}
	if off, ok, err := store.GetMetaInt64(ctx, "clock_offset_ms"); err == nil && ok {
		a.clockOffset.Store(off)
	}
	if o.ConfigPath != "" {
		if fi, err := os.Stat(o.ConfigPath); err == nil {
			a.cfgModTime = fi.ModTime()
		}
	}
	return a, nil
}

// Store 返回底层本地状态库。
func (a *Agent) Store() *Store { return a.store }

// ClockOffsetMS 返回当前估算的主机时钟偏差（毫秒，主机 - 服务器）。
func (a *Agent) ClockOffsetMS() int64 { return a.clockOffset.Load() }

// SetClockOffsetMS 更新主机时钟偏差并持久化。
func (a *Agent) SetClockOffsetMS(ctx context.Context, offsetMS int64) {
	a.clockOffset.Store(offsetMS)
	_ = a.store.SetMetaInt64(ctx, "clock_offset_ms", offsetMS)
}

// Run 前台运行采集与多目标上报循环，直到 ctx 取消。
func (a *Agent) Run(ctx context.Context) error {
	a.runCtx = ctx

	// 启动后立即完成首轮本地扫描，并写健康标记（不依赖联网）。
	if _, err := a.ScanOnce(ctx); err != nil && ctx.Err() == nil {
		a.opts.Logger.Warn("首轮扫描出现错误", "err", err)
	}
	a.markHealthyOnce()
	a.maybeStartQuotaProbe(ctx)

	// 启动全部已配置目标的独立上报协程。
	a.syncWorkers()

	// 若 OTA 触发器实现了 Run(ctx)，启动其 6 小时自查与异步升级循环。
	if runner, ok := a.deps.Updater.(interface{ Run(context.Context) }); ok {
		a.workersWG.Add(1)
		go func() {
			defer a.workersWG.Done()
			runner.Run(ctx)
		}()
	}

	ticker := time.NewTicker(a.opts.ScanInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			a.stopAllWorkers()
			a.workersWG.Wait()
			return ctx.Err()
		case <-ticker.C:
			a.maybeReloadConfig()
			sum, err := a.ScanOnce(ctx)
			if err != nil && ctx.Err() == nil {
				a.opts.Logger.Warn("扫描出现错误", "err", err)
			}
			if sum.EventsUpserted > 0 || sum.EventsDeleted > 0 || sum.ObsInserted > 0 || sum.Reattributed > 0 {
				a.wakeAllWorkers()
			}
			a.maybeStartQuotaProbe(ctx)
		}
	}
}

// RunOnce 执行单次扫描并对所有目标执行一轮同步（供 tokshare agent --once 使用）。
func (a *Agent) RunOnce(ctx context.Context) error {
	if _, err := a.ScanOnce(ctx); err != nil {
		return err
	}
	a.markHealthyOnce()

	targets := a.currentTargets()
	var firstErr error
	for _, t := range targets {
		if _, err := a.SyncTargetOnce(ctx, t); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ScanOnce 执行一轮完整的本地采集：
// 1. 收集切换日志与轮询当前账号（含 agent 停止期间切换判定）；
// 2. 检测各采集器 parser_version 升级并执行更正/删除重扫；
// 3. 发现并按“最新修改优先”增量读取源文件；
// 4. 若有新归属证据，重算并提升本地事件的账号归属。
func (a *Agent) ScanOnce(ctx context.Context) (ScanSummary, error) {
	var sum ScanSummary
	nowMS := a.opts.Now().UnixMilli()

	// 1. 更新账号时间线（切换日志 + 10 秒轮询 + 停机判定）。
	timelineChanged, changedClients, err := a.pollAccounts(ctx, nowMS)
	if err != nil {
		return sum, err
	}
	sum.TimelineAdded = timelineChanged

	// 1.2 导入安装期确认的“最近 7 天”本地 manual 规则（幂等，若新增则触发重算）。
	if importedClients, ierr := a.importInitialAssignments(ctx); ierr != nil {
		if ctx.Err() == nil {
			a.opts.Logger.Warn("导入安装期 7 天归属规则失败", "err", ierr)
		}
	} else {
		for _, c := range importedClients {
			changedClients[c] = true
		}
	}

	// 构建归属解析器快照。
	st, err := a.store.LoadAttributionState(ctx, a.deps.FollowsSwitch)
	if err != nil {
		return sum, err
	}
	resolver := attribution.NewResolver(st)

	// 1.5 消费本地 hook spool（statusLine / App 插件落盘的观测、会话账号与客户端账号），使本轮事件立即可用最新归属证据。
	var firstErr error
	if a.deps.Spool != nil {
		spoolAttributions, spoolErr := a.drainSpool(ctx, resolver, changedClients, &sum)
		if spoolErr != nil {
			if ctx.Err() == nil {
				a.opts.Logger.Warn("读取 hook spool 失败", "err", spoolErr)
			}
			firstErr = spoolErr
		}
		if spoolAttributions > 0 {
			if st2, lerr := a.store.LoadAttributionState(ctx, a.deps.FollowsSwitch); lerr == nil {
				resolver = attribution.NewResolver(st2)
			}
		}
	}

	// 2 & 3. 逐个采集器扫描。
	for _, col := range a.deps.Collectors {
		if ctx.Err() != nil {
			return sum, ctx.Err()
		}
		client := col.Client()
		curVer := int64(col.ParserVersion())
		metaKey := "parser_version:" + string(client)
		storedVer, hasStored, err := a.store.GetMetaInt64(ctx, metaKey)
		if err != nil {
			return sum, err
		}

		isUpgrade := hasStored && storedVer > 0 && curVer > storedVer
		cSum, sessionsAdded, scanErr := a.scanCollector(ctx, col, resolver, isUpgrade)
		sum.EventsUpserted += cSum.EventsUpserted
		sum.EventsCorrected += cSum.EventsCorrected
		sum.EventsDeleted += cSum.EventsDeleted
		sum.ObsInserted += cSum.ObsInserted
		if sessionsAdded > 0 {
			changedClients[client] = true
		}
		if scanErr != nil {
			if ctx.Err() == nil {
				a.opts.Logger.Warn("采集器扫描失败", "client", client, "err", scanErr)
			}
			if firstErr == nil {
				firstErr = scanErr
			}
			continue
		}
		if !hasStored || storedVer == 0 || isUpgrade {
			if err := a.store.SetMetaInt64(ctx, metaKey, curVer); err != nil {
				return sum, err
			}
		}
	}

	// 4. 若时间线或会话账号有新增，重算对应客户端尚未 exact 的事件与未知观测。
	if len(changedClients) > 0 {
		st, err := a.store.LoadAttributionState(ctx, a.deps.FollowsSwitch)
		if err != nil {
			return sum, err
		}
		resolver = attribution.NewResolver(st)
		for client := range changedClients {
			n, err := a.store.ReattributePending(ctx, client, resolver)
			if err != nil {
				return sum, err
			}
			sum.Reattributed += n
		}
	}

	return sum, firstErr
}

func (a *Agent) drainSpool(
	ctx context.Context,
	resolver *attribution.Resolver,
	changedClients map[model.Client]bool,
	sum *ScanSummary,
) (int, error) {
	a.spoolMu.Lock()
	defer a.spoolMu.Unlock()
	return a.drainSpoolLocked(ctx, resolver, changedClients, sum)
}

func (a *Agent) drainSpoolLocked(
	ctx context.Context,
	resolver *attribution.Resolver,
	changedClients map[model.Client]bool,
	sum *ScanSummary,
) (int, error) {
	totalAttributions := 0
	clockOff := a.clockOffset.Load()
	thresholdMS := a.opts.DowntimeThreshold.Milliseconds()

	err := a.deps.Spool.Drain(func(batch collect.Batch) error {
		byClient := make(map[model.Client]collect.Batch)
		for _, sa := range batch.Sessions {
			c := sa.Client
			if c == "" {
				continue
			}
			b := byClient[c]
			b.Sessions = append(b.Sessions, sa)
			byClient[c] = b
		}
		for _, ca := range batch.Accounts {
			c := ca.Client
			if c == "" {
				continue
			}
			b := byClient[c]
			b.Accounts = append(b.Accounts, ca)
			byClient[c] = b
		}
		for _, ro := range batch.Observations {
			c := ro.Obs.Client
			if c == "" {
				continue
			}
			b := byClient[c]
			b.Observations = append(b.Observations, ro)
			byClient[c] = b
		}

		// 若存在无法定位到具体客户端的解析失败数，单独记到 "hook" 键。
		parseErrs := batch.ParseErrors
		if len(byClient) == 0 && parseErrs > 0 {
			_, err := a.store.ApplyBatch(ctx, model.Client("hook"), collect.Batch{ParseErrors: parseErrs}, resolver, clockOff, a.deps.FollowsSwitch, thresholdMS)
			return err
		}

		clients := make([]model.Client, 0, len(byClient))
		for c := range byClient {
			clients = append(clients, c)
		}
		sort.Slice(clients, func(i, j int) bool { return clients[i] < clients[j] })

		for i, c := range clients {
			b := byClient[c]
			if i == 0 && parseErrs > 0 {
				b.ParseErrors = parseErrs
			}
			br, err := a.store.ApplyBatch(ctx, c, b, resolver, clockOff, a.deps.FollowsSwitch, thresholdMS)
			if err != nil {
				return err
			}
			sum.ObsInserted += br.ObsInserted
			sum.TimelineAdded += br.TimelineAdded
			if br.SessionsAdded > 0 || br.TimelineAdded > 0 {
				totalAttributions += br.SessionsAdded + br.TimelineAdded
				changedClients[c] = true
			}
		}
		return nil
	})
	return totalAttributions, err
}

// drainSpoolNow 立即排空 hook spool、必要时重算未 exact 归属并唤醒上报协程。
// 供额度探针与正常 statusLine 走同一入库入口，并经 spoolMu 与定时扫描互斥。
func (a *Agent) drainSpoolNow(ctx context.Context) (int, error) {
	if a.deps.Spool == nil {
		return 0, nil
	}
	a.spoolMu.Lock()
	defer a.spoolMu.Unlock()

	st, err := a.store.LoadAttributionState(ctx, a.deps.FollowsSwitch)
	if err != nil {
		return 0, err
	}
	resolver := attribution.NewResolver(st)
	changedClients := make(map[model.Client]bool)
	var sum ScanSummary
	if _, err := a.drainSpoolLocked(ctx, resolver, changedClients, &sum); err != nil {
		return sum.ObsInserted, err
	}
	if len(changedClients) > 0 {
		if st2, lerr := a.store.LoadAttributionState(ctx, a.deps.FollowsSwitch); lerr == nil {
			resolver2 := attribution.NewResolver(st2)
			for c := range changedClients {
				if n, rerr := a.store.ReattributePending(ctx, c, resolver2); rerr == nil {
					sum.Reattributed += n
				}
			}
		}
	}
	if sum.ObsInserted > 0 || sum.Reattributed > 0 {
		a.wakeAllWorkers()
	}
	return sum.ObsInserted, nil
}

// ReattributeAll 使用当前时间线、会话观测与 manual 规则重算全部客户端未 exact 的事件（如新增 manual 规则后调用）。
func (a *Agent) ReattributeAll(ctx context.Context) (int, error) {
	st, err := a.store.LoadAttributionState(ctx, a.deps.FollowsSwitch)
	if err != nil {
		return 0, err
	}
	resolver := attribution.NewResolver(st)
	total := 0
	for _, c := range model.Clients {
		n, err := a.store.ReattributePending(ctx, c, resolver)
		if err != nil {
			return total, err
		}
		total += n
	}
	if total > 0 {
		a.wakeAllWorkers()
	}
	return total, nil
}

func (a *Agent) pollAccounts(ctx context.Context, nowMS int64) (int, map[model.Client]bool, error) {
	lastActiveAt, _, err := a.store.GetMetaInt64(ctx, "last_active_at")
	if err != nil {
		return 0, nil, err
	}
	changedClients := make(map[model.Client]bool)
	totalAdded := 0

	// 1. 先采集客户端切换日志（如 Antigravity CLI 的 applyAuthResult）。
	switchesByClient := make(map[model.Client][]collect.AccountSwitch)
	for _, sl := range a.deps.SwitchLogs {
		c := sl.Client()
		sinceKey := "switch_log_since:" + string(c)
		since, _, err := a.store.GetMetaInt64(ctx, sinceKey)
		if err != nil {
			return totalAdded, changedClients, err
		}
		switches, err := sl.Switches(ctx, since)
		if err != nil {
			a.opts.Logger.Warn("读取切换日志失败", "client", c, "err", err)
			continue
		}
		switchesByClient[c] = switches
		if len(switches) == 0 {
			continue
		}
		var maxAt int64 = since
		var entries []attribution.TimelineEntry
		for _, sw := range switches {
			key := ""
			if sw.Account != nil {
				if err := a.store.UpsertAccount(ctx, *sw.Account); err != nil {
					return totalAdded, changedClients, err
				}
				key = sw.Account.Key
			}
			entries = append(entries, attribution.TimelineEntry{
				Client:     c,
				At:         sw.At,
				AccountKey: key,
				Source:     attribution.SourceSwitchLog,
			})
			if sw.At > maxAt {
				maxAt = sw.At
			}
		}
		added, err := a.store.AppendTimelineEntries(ctx, entries)
		if err != nil {
			return totalAdded, changedClients, err
		}
		if added > 0 {
			totalAdded += added
			changedClients[c] = true
		}
		if maxAt > since {
			_ = a.store.SetMetaInt64(ctx, sinceKey, maxAt)
		}
	}

	// 2. 轮询当前登录账号，结合停机阈值判断是否需要插入停机未知区间。
	thresholdMS := a.opts.DowntimeThreshold.Milliseconds()
	for _, src := range a.deps.AccountSources {
		c := src.Client()
		curr, err := src.Current(ctx)
		if err != nil {
			a.opts.Logger.Warn("查询当前账号失败", "client", c, "err", err)
			continue
		}
		if curr != nil && curr.Key != "" {
			if err := a.store.UpsertAccount(ctx, *curr); err != nil {
				return totalAdded, changedClients, err
			}
		}
		prevKey, hasPrev, err := a.store.LastPollAccount(ctx, c)
		if err != nil {
			return totalAdded, changedClients, err
		}
		planned := attribution.PlanPollUpdate(
			c, lastActiveAt, nowMS, thresholdMS,
			prevKey, hasPrev, curr, switchesByClient[c],
		)
		if len(planned) > 0 {
			added, err := a.store.AppendTimelineEntries(ctx, planned)
			if err != nil {
				return totalAdded, changedClients, err
			}
			if added > 0 {
				totalAdded += added
				changedClients[c] = true
			}
		}
	}

	if err := a.store.SetMetaInt64(ctx, "last_active_at", nowMS); err != nil {
		return totalAdded, changedClients, err
	}
	return totalAdded, changedClients, nil
}

func (a *Agent) scanCollector(
	ctx context.Context,
	col collect.Collector,
	resolver *attribution.Resolver,
	isUpgrade bool,
) (ScanSummary, int, error) {
	var sum ScanSummary
	client := col.Client()
	sources, err := col.Discover(ctx)
	if err != nil {
		return sum, 0, err
	}

	// 实时优先、历史新到旧：按文件修改时间从新到旧扫描。
	sort.SliceStable(sources, func(i, j int) bool {
		if sources[i].ModTime != sources[j].ModTime {
			return sources[i].ModTime > sources[j].ModTime
		}
		return sources[i].Path < sources[j].Path
	})

	existingSources := make(map[string]struct{}, len(sources))
	seenEventIDs := make(map[string]struct{})
	totalSessions := 0
	allOK := true
	var firstErr error
	clockOff := a.clockOffset.Load()

	for _, src := range sources {
		if ctx.Err() != nil {
			return sum, totalSessions, ctx.Err()
		}
		existingSources[src.Path] = struct{}{}

		var cur collect.Cursor
		if isUpgrade {
			// parser_version 升级：忽略旧游标，从头重扫全部仍存在的源文件。
			cur = collect.Cursor{Path: src.Path}
		} else {
			var hasCur bool
			cur, hasCur, err = a.store.GetCursor(ctx, client, src.Path)
			if err != nil {
				return sum, totalSessions, err
			}
			if hasCur && cur.Size == src.Size && cur.ModTime == src.ModTime && cur.Offset == src.Size {
				continue
			}
		}

		readErr := col.Read(ctx, src, cur, func(batch collect.Batch) error {
			for i := range batch.Events {
				if batch.Events[i].Event.Client == "" {
					batch.Events[i].Event.Client = client
				}
				if batch.Events[i].Event.ParserVersion == 0 {
					batch.Events[i].Event.ParserVersion = col.ParserVersion()
				}
				if batch.Events[i].SourcePath == "" {
					batch.Events[i].SourcePath = src.Path
				}
				if isUpgrade && batch.Events[i].Event.EventID != "" {
					seenEventIDs[batch.Events[i].Event.EventID] = struct{}{}
				}
			}
			if batch.Cursor.Path == "" {
				batch.Cursor.Path = src.Path
			}
			br, err := a.store.ApplyBatch(ctx, client, batch, resolver, clockOff, a.deps.FollowsSwitch, a.opts.DowntimeThreshold.Milliseconds())
			if err != nil {
				return err
			}
			sum.EventsUpserted += br.EventsUpserted
			sum.EventsCorrected += br.EventsCorrected
			sum.ObsInserted += br.ObsInserted
			totalSessions += br.SessionsAdded
			return nil
		})
		if readErr != nil {
			allOK = false
			if firstErr == nil {
				firstErr = readErr
			}
		}
	}

	if isUpgrade && allOK {
		deleted, err := a.store.MarkMissingEventsDeleted(ctx, client, col.ParserVersion(), existingSources, seenEventIDs)
		if err != nil {
			return sum, totalSessions, err
		}
		sum.EventsDeleted += deleted
		sum.EventsCorrected += deleted
	}

	return sum, totalSessions, firstErr
}

func (a *Agent) markHealthyOnce() {
	a.healthyOnce.Do(func() {
		if a.deps.Updater != nil {
			if err := a.deps.Updater.MarkHealthy(); err != nil {
				a.opts.Logger.Warn("写 OTA 健康标记失败", "err", err)
			}
		}
	})
}

func (a *Agent) currentConfig() *config.Config {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return cloneConfig(a.cfg)
}

func (a *Agent) currentTargets() []config.Target {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	out := make([]config.Target, len(a.cfg.Targets))
	copy(out, a.cfg.Targets)
	return out
}

func (a *Agent) maybeReloadConfig() {
	if a.opts.ConfigPath == "" {
		return
	}
	fi, err := os.Stat(a.opts.ConfigPath)
	if err != nil {
		return
	}
	a.cfgMu.RLock()
	unchanged := fi.ModTime().Equal(a.cfgModTime)
	a.cfgMu.RUnlock()
	if unchanged {
		return
	}
	newCfg, err := config.Load(a.opts.ConfigPath)
	if err != nil {
		a.opts.Logger.Warn("重载 config.yaml 失败", "err", err)
		return
	}
	a.cfgMu.Lock()
	a.cfg = newCfg
	a.cfgModTime = fi.ModTime()
	a.cfgMu.Unlock()
	a.syncWorkers()
	if syncer, ok := a.deps.Updater.(interface{ OnConfigChanged(*config.Config) }); ok {
		syncer.OnConfigChanged(cloneConfig(newCfg))
	}
}

type initialAssignmentRecord struct {
	HostID  string        `json:"host_id"`
	Client  model.Client  `json:"client"`
	From    int64         `json:"from"`
	To      int64         `json:"to"`
	Account model.Account `json:"account"`
}

func (a *Agent) importInitialAssignments(ctx context.Context) ([]model.Client, error) {
	path := a.opts.InitialAssignmentsPath
	if path == "" {
		return nil, nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	a.assignMu.Lock()
	unchanged := !a.assignModTime.IsZero() && fi.ModTime().Equal(a.assignModTime)
	a.assignMu.Unlock()
	if unchanged {
		return nil, nil
	}

	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var items []initialAssignmentRecord
	if err := json.Unmarshal(b, &items); err != nil {
		return nil, err
	}
	hostID := a.currentConfig().HostID
	var addedClients []model.Client
	seen := make(map[model.Client]bool)
	for _, item := range items {
		if item.Client == "" || item.Account.Key == "" || item.To <= item.From {
			continue
		}
		if item.HostID != "" && hostID != "" && item.HostID != hostID {
			continue
		}
		if err := a.store.UpsertAccount(ctx, item.Account); err != nil {
			return addedClients, err
		}
		added, err := a.store.AddManualRuleIfAbsent(ctx, attribution.ManualRule{
			Client:     item.Client,
			FromTS:     item.From,
			ToTS:       item.To,
			AccountKey: item.Account.Key,
		})
		if err != nil {
			return addedClients, err
		}
		if added && !seen[item.Client] {
			seen[item.Client] = true
			addedClients = append(addedClients, item.Client)
		}
	}
	a.assignMu.Lock()
	a.assignModTime = fi.ModTime()
	a.assignMu.Unlock()
	return addedClients, nil
}

func (a *Agent) syncWorkers() {
	if a.runCtx == nil {
		return
	}
	targets := a.currentTargets()
	desired := make(map[string]config.Target, len(targets))
	for _, t := range targets {
		desired[TargetID(t.Server, t.Key)] = t
	}

	a.workersMu.Lock()
	defer a.workersMu.Unlock()

	// 停止已移除的目标协程。
	for tid, w := range a.workers {
		if _, ok := desired[tid]; !ok {
			w.cancel()
			delete(a.workers, tid)
		}
	}
	// 启动新增目标协程。
	for tid, t := range desired {
		if _, ok := a.workers[tid]; ok {
			continue
		}
		wCtx, cancel := context.WithCancel(a.runCtx)
		w := newTargetWorker(a, tid, t, cancel)
		a.workers[tid] = w
		a.workersWG.Add(1)
		go func(worker *targetWorker, ctx context.Context) {
			defer a.workersWG.Done()
			worker.run(ctx)
		}(w, wCtx)
	}
}

func (a *Agent) stopAllWorkers() {
	a.workersMu.Lock()
	defer a.workersMu.Unlock()
	for tid, w := range a.workers {
		w.cancel()
		delete(a.workers, tid)
	}
}

func (a *Agent) wakeAllWorkers() {
	a.workersMu.Lock()
	defer a.workersMu.Unlock()
	for _, w := range a.workers {
		w.wake()
	}
}

func (a *Agent) hostPlatform() (string, string) {
	return runtime.GOOS, runtime.GOARCH
}

func cloneConfig(c *config.Config) *config.Config {
	cp := *c
	cp.Targets = append([]config.Target(nil), c.Targets...)
	if c.DataDir != nil {
		cp.DataDir = make(map[string]string, len(c.DataDir))
		for k, v := range c.DataDir {
			cp.DataDir[k] = v
		}
	}
	if c.QuotaProbe.Enabled != nil {
		v := *c.QuotaProbe.Enabled
		cp.QuotaProbe.Enabled = &v
	}
	return &cp
}
