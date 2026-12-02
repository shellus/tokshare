package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"tokshare/internal/model"
)

const (
	// DefaultProbeActiveWindow 判定 Antigravity CLI 近期活跃的窗口（最近 N 分钟内有新事件）。
	DefaultProbeActiveWindow = 20 * time.Minute
	// DefaultProbeStaleThreshold 判定配额观测过期的阈值（最近 M 分钟内无观测才触发探针）。
	DefaultProbeStaleThreshold = 15 * time.Minute
	// DefaultProbeMinInterval 探针成功后的最小冷却间隔（频率上限）。
	DefaultProbeMinInterval = 15 * time.Minute
	// DefaultProbeTimeout 单次探针最长等待时间，超时即终止进程及其子进程。
	DefaultProbeTimeout = 30 * time.Second
	// DefaultProbePollInterval 探针运行期间检查 spool 新观测的轮询间隔。
	DefaultProbePollInterval = 500 * time.Millisecond
	// DefaultProbeSettleDelay 收到首个配额观测后短暂等待同批多池写入完毕再结束进程。
	DefaultProbeSettleDelay = 500 * time.Millisecond
	// DefaultProbeInitialBackoff 失败/超时/找不到 agy 的初始退避时长。
	DefaultProbeInitialBackoff = 5 * time.Minute
	// DefaultProbeMaxBackoff 连续失败的退避上限。
	DefaultProbeMaxBackoff = 2 * time.Hour

	metaKeyQuotaProbeState = "quota_probe_state"

	ProbeResultOK          = "ok"
	ProbeResultTimeout     = "timeout"
	ProbeResultAgyNotFound = "agy_not_found"
	ProbeResultExited      = "exited"
	ProbeResultError       = "error"
)

// PTYRunOptions 描述在无头伪终端中启动 agy 的参数。
type PTYRunOptions struct {
	BinPath string   // 可执行文件路径（为空时使用 LookPath 结果）
	Dir     string   // 工作目录（为空时使用 os.TempDir()）
	Env     []string // 环境变量（为空时继承 os.Environ()）
}

// PTYRunner 抽象跨平台无头伪终端执行器，便于单测替换为假实现。
// Run 必须在 ctx 取消时立即终止目标进程及其全部子进程再返回。
type PTYRunner interface {
	LookPath() (string, error)
	Run(ctx context.Context, opts PTYRunOptions) error
}

type osPTYRunner struct {
	binary string
}

// DefaultPTYRunner 返回跨平台（Linux/macOS PTY、Windows ConPTY）默认执行器，沿用 PATH 中的 agy。
func DefaultPTYRunner() PTYRunner {
	return &osPTYRunner{binary: "agy"}
}

func (r *osPTYRunner) LookPath() (string, error) {
	bin := r.binary
	if bin == "" {
		bin = "agy"
	}
	return exec.LookPath(bin)
}

func (r *osPTYRunner) Run(ctx context.Context, opts PTYRunOptions) error {
	binPath := opts.BinPath
	if binPath == "" {
		var err error
		binPath, err = r.LookPath()
		if err != nil {
			return err
		}
	}
	return runInPTY(ctx, binPath, opts.Dir, opts.Env)
}

// QuotaProbeOptions 控制额度探针的调度窗口、超时与退避参数；零值取默认常量。
type QuotaProbeOptions struct {
	ActiveWindow   time.Duration
	StaleThreshold time.Duration
	MinInterval    time.Duration
	Timeout        time.Duration
	PollInterval   time.Duration
	SettleDelay    time.Duration
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	WorkDir        string // 可选工作目录，为空时使用 os.TempDir()
}

func (o QuotaProbeOptions) withDefaults() QuotaProbeOptions {
	out := o
	if out.ActiveWindow <= 0 {
		out.ActiveWindow = DefaultProbeActiveWindow
	}
	if out.StaleThreshold <= 0 {
		out.StaleThreshold = DefaultProbeStaleThreshold
	}
	if out.MinInterval <= 0 {
		out.MinInterval = DefaultProbeMinInterval
	}
	if out.Timeout <= 0 {
		out.Timeout = DefaultProbeTimeout
	}
	if out.PollInterval <= 0 {
		out.PollInterval = DefaultProbePollInterval
	}
	if out.SettleDelay < 0 {
		out.SettleDelay = 0
	} else if out.SettleDelay == 0 {
		out.SettleDelay = DefaultProbeSettleDelay
	}
	if out.InitialBackoff <= 0 {
		out.InitialBackoff = DefaultProbeInitialBackoff
	}
	if out.MaxBackoff <= 0 {
		out.MaxBackoff = DefaultProbeMaxBackoff
	}
	if out.MaxBackoff < out.InitialBackoff {
		out.MaxBackoff = out.InitialBackoff
	}
	return out
}

// QuotaProbeStatus 记录 Antigravity CLI 额度探针最近一次探测时间与结果，持久化于 state.db meta 表。
type QuotaProbeStatus struct {
	LastAttemptAt       int64  `json:"last_attempt_at,omitempty"`
	LastSuccessAt       int64  `json:"last_success_at,omitempty"`
	LastResult          string `json:"last_result,omitempty"`
	LastError           string `json:"last_error,omitempty"`
	LastObsCount        int    `json:"last_obs_count,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures,omitempty"`
	NextAllowedAt       int64  `json:"next_allowed_at,omitempty"`
}

// GetQuotaProbeStatus 从本地状态库读取最近一次额度探针状态。
func (s *Store) GetQuotaProbeStatus(ctx context.Context) (QuotaProbeStatus, error) {
	raw, ok, err := s.GetMeta(ctx, metaKeyQuotaProbeState)
	if err != nil || !ok || raw == "" {
		return QuotaProbeStatus{}, err
	}
	var st QuotaProbeStatus
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return QuotaProbeStatus{}, err
	}
	return st, nil
}

// SetQuotaProbeStatus 将额度探针状态持久化到本地状态库。
func (s *Store) SetQuotaProbeStatus(ctx context.Context, st QuotaProbeStatus) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.SetMeta(ctx, metaKeyQuotaProbeState, string(b))
}

// LatestClientEvent 返回指定客户端最新一条未删除事件的时间戳与账号键。
func (s *Store) LatestClientEvent(ctx context.Context, client model.Client) (ts int64, accountRef string, err error) {
	err = s.db.QueryRowContext(ctx, `
SELECT ts, account_ref FROM events
WHERE client = ? AND deleted = 0
ORDER BY ts DESC, event_id DESC LIMIT 1`, string(client)).Scan(&ts, &accountRef)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return ts, accountRef, err
}

// LatestObservationAt 返回指定账号（accountRef 非空）或指定客户端最新一条已归属配额观测的时间戳。
func (s *Store) LatestObservationAt(ctx context.Context, client model.Client, accountRef string) (int64, error) {
	var at int64
	var err error
	if accountRef != "" {
		err = s.db.QueryRowContext(ctx, `
SELECT COALESCE(MAX(observed_at), 0) FROM observations
WHERE account_ref = ?`, accountRef).Scan(&at)
	} else {
		err = s.db.QueryRowContext(ctx, `
SELECT COALESCE(MAX(observed_at), 0) FROM observations
WHERE client = ? AND account_ref != ''`, string(client)).Scan(&at)
	}
	return at, err
}

// CountAttributedObservationsSince 统计自 sinceMS（含）以来指定客户端产生的已归属配额观测条数。
func (s *Store) CountAttributedObservationsSince(ctx context.Context, client model.Client, sinceMS int64) (int, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM observations
WHERE client = ? AND observed_at >= ? AND account_ref != ''`, string(client), sinceMS).Scan(&cnt)
	return cnt, err
}

// maybeStartQuotaProbe 在满足全部条件时异步启动一次额度探针（同一时间最多运行一个）。
func (a *Agent) maybeStartQuotaProbe(ctx context.Context) bool {
	if !a.shouldProbeQuota(ctx) {
		return false
	}

	a.probeMu.Lock()
	if a.probeRunning {
		a.probeMu.Unlock()
		return false
	}
	a.probeRunning = true
	a.probeMu.Unlock()

	a.workersWG.Add(1)
	go func() {
		defer a.workersWG.Done()
		defer func() {
			a.probeMu.Lock()
			a.probeRunning = false
			a.probeMu.Unlock()
		}()
		_, _ = a.executeQuotaProbe(ctx)
	}()
	return true
}

// shouldProbeQuota 判断当前是否应该触发一次 Antigravity CLI 额度探针。
func (a *Agent) shouldProbeQuota(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	if !a.currentConfig().QuotaProbeEnabled() {
		return false
	}
	if a.deps.StatusLineReady == nil {
		return false
	}
	if ok, _ := a.deps.StatusLineReady(); !ok {
		return false
	}

	a.probeMu.Lock()
	running := a.probeRunning
	a.probeMu.Unlock()
	if running {
		return false
	}

	nowMS := a.opts.Now().UnixMilli()
	pOpts := a.opts.QuotaProbe.withDefaults()

	// 1. 检查 Antigravity CLI 近期活跃度（最近 N 分钟内有新事件）。
	lastEventTS, accountRef, err := a.store.LatestClientEvent(ctx, model.ClientAntigravityCLI)
	if err != nil || lastEventTS <= 0 {
		return false
	}
	if nowMS-lastEventTS > pOpts.ActiveWindow.Milliseconds() {
		return false
	}

	// 2. 读取上次探针状态；若外部正常交互已产出更新的观测，自动解除历史失败退避。
	st, err := a.store.GetQuotaProbeStatus(ctx)
	if err != nil {
		return false
	}
	lastObsAt, err := a.store.LatestObservationAt(ctx, model.ClientAntigravityCLI, accountRef)
	if err != nil {
		return false
	}
	if st.ConsecutiveFailures > 0 && lastObsAt > st.LastAttemptAt {
		st.ConsecutiveFailures = 0
		st.NextAllowedAt = 0
		_ = a.store.SetQuotaProbeStatus(ctx, st)
	}

	// 3. 账号最近 M 分钟已有配额观测则不探。
	if lastObsAt > 0 && nowMS-lastObsAt < pOpts.StaleThreshold.Milliseconds() {
		return false
	}

	// 4. 频率上限与失败退避检查。
	if st.NextAllowedAt > 0 && nowMS < st.NextAllowedAt {
		return false
	}

	return true
}

// ProbeQuotaOnce 立即同步执行一次 Antigravity CLI 额度探针（供 CLI 手动验证或单测使用）。
// 仍严格要求 install 已接入 statusLine 且保证同一时间最多一个探针。
func (a *Agent) ProbeQuotaOnce(ctx context.Context) (QuotaProbeStatus, error) {
	if a.deps.StatusLineReady == nil {
		return QuotaProbeStatus{}, errors.New("未启用 Antigravity CLI statusLine 接入检查")
	}
	if ok, reason := a.deps.StatusLineReady(); !ok {
		return QuotaProbeStatus{}, fmt.Errorf("Antigravity CLI statusLine 未就绪: %s", reason)
	}

	a.probeMu.Lock()
	if a.probeRunning {
		a.probeMu.Unlock()
		return QuotaProbeStatus{}, errors.New("已有额度探针正在运行")
	}
	a.probeRunning = true
	a.probeMu.Unlock()
	defer func() {
		a.probeMu.Lock()
		a.probeRunning = false
		a.probeMu.Unlock()
	}()

	return a.executeQuotaProbe(ctx)
}

func (a *Agent) executeQuotaProbe(ctx context.Context) (QuotaProbeStatus, error) {
	pOpts := a.opts.QuotaProbe.withDefaults()
	runner := a.deps.QuotaProbeRunner
	if runner == nil {
		runner = DefaultPTYRunner()
	}

	prev, _ := a.store.GetQuotaProbeStatus(ctx)
	startMS := a.opts.Now().UnixMilli()

	// 1. 在 PATH 中查找 agy，找不到则安静放弃并退避。
	binPath, err := runner.LookPath()
	if err != nil {
		st := recordProbeFailure(prev, startMS, a.opts.Now().UnixMilli(), ProbeResultAgyNotFound, "PATH 中未找到 agy", pOpts)
		_ = a.store.SetQuotaProbeStatus(ctx, st)
		a.opts.Logger.Debug("额度探针跳过：未找到 agy", "err", err)
		return st, err
	}

	probeCtx, cancel := context.WithTimeout(ctx, pOpts.Timeout)
	defer cancel()

	workDir := pOpts.WorkDir
	if workDir == "" {
		workDir = os.TempDir()
	}
	procDone := make(chan error, 1)
	go func() {
		procDone <- runner.Run(probeCtx, PTYRunOptions{
			BinPath: binPath,
			Dir:     workDir,
			Env:     os.Environ(),
		})
	}()

	ticker := time.NewTicker(pOpts.PollInterval)
	defer ticker.Stop()

	checkObs := func() int {
		_, _ = a.drainSpoolNow(ctx)
		cnt, cerr := a.store.CountAttributedObservationsSince(ctx, model.ClientAntigravityCLI, startMS)
		if cerr != nil {
			return 0
		}
		return cnt
	}

	finishOK := func(obsCount int) (QuotaProbeStatus, error) {
		nowMS := a.opts.Now().UnixMilli()
		st := QuotaProbeStatus{
			LastAttemptAt:       startMS,
			LastSuccessAt:       nowMS,
			LastResult:          ProbeResultOK,
			LastError:           "",
			LastObsCount:        obsCount,
			ConsecutiveFailures: 0,
			NextAllowedAt:       nowMS + pOpts.MinInterval.Milliseconds(),
		}
		_ = a.store.SetQuotaProbeStatus(ctx, st)
		return st, nil
	}

	finishTimeout := func() (QuotaProbeStatus, error) {
		st := recordProbeFailure(prev, startMS, a.opts.Now().UnixMilli(), ProbeResultTimeout, "超时未收到 statusLine 配额观测", pOpts)
		_ = a.store.SetQuotaProbeStatus(ctx, st)
		a.opts.Logger.Debug("额度探针超时，已结束进程并退避", "failures", st.ConsecutiveFailures)
		return st, context.DeadlineExceeded
	}

	for {
		select {
		case runErr := <-procDone:
			// 进程退出：再排空一次 spool，若已有观测仍记为成功。
			if cnt := checkObs(); cnt > 0 {
				return finishOK(cnt)
			}
			if ctx.Err() != nil {
				return prev, ctx.Err()
			}
			// 探针超时与执行器返回竞态时，一律以探针超时为准，不依赖 select 顺序。
			if errors.Is(probeCtx.Err(), context.DeadlineExceeded) {
				return finishTimeout()
			}
			result := ProbeResultExited
			errMsg := "agy 在产生 statusLine 观测前已退出"
			if runErr != nil {
				errMsg = runErr.Error()
			}
			st := recordProbeFailure(prev, startMS, a.opts.Now().UnixMilli(), result, errMsg, pOpts)
			_ = a.store.SetQuotaProbeStatus(ctx, st)
			a.opts.Logger.Debug("额度探针进程提前退出", "err", runErr)
			return st, runErr

		case <-ticker.C:
			if cnt := checkObs(); cnt > 0 {
				// 收到观测后短暂等待同批多池写入完毕，立即取消上下文终止 agy 及其子进程。
				if pOpts.SettleDelay > 0 {
					settle := time.NewTimer(pOpts.SettleDelay)
					select {
					case <-settle.C:
					case <-procDone:
						settle.Stop()
						if finalCnt := checkObs(); finalCnt > cnt {
							cnt = finalCnt
						}
						return finishOK(cnt)
					case <-probeCtx.Done():
						settle.Stop()
					}
				}
				cancel()
				<-procDone
				if finalCnt := checkObs(); finalCnt > cnt {
					cnt = finalCnt
				}
				return finishOK(cnt)
			}

		case <-probeCtx.Done():
			cancel()
			<-procDone
			// agent 正在优雅关闭时，不记为探针失败、不累加退避。
			if ctx.Err() != nil {
				return prev, ctx.Err()
			}
			if cnt := checkObs(); cnt > 0 {
				return finishOK(cnt)
			}
			return finishTimeout()
		}
	}
}

func recordProbeFailure(prev QuotaProbeStatus, attemptMS, nowMS int64, result, errMsg string, opts QuotaProbeOptions) QuotaProbeStatus {
	failures := prev.ConsecutiveFailures + 1
	backoff := probeBackoff(failures, opts.InitialBackoff, opts.MaxBackoff)
	return QuotaProbeStatus{
		LastAttemptAt:       attemptMS,
		LastSuccessAt:       prev.LastSuccessAt,
		LastResult:          result,
		LastError:           errMsg,
		LastObsCount:        0,
		ConsecutiveFailures: failures,
		NextAllowedAt:       nowMS + backoff.Milliseconds(),
	}
}

func probeBackoff(consecutiveFailures int, initial, maxBackoff time.Duration) time.Duration {
	if consecutiveFailures <= 1 {
		return initial
	}
	d := initial
	for i := 1; i < consecutiveFailures; i++ {
		if d >= maxBackoff/2 {
			return maxBackoff
		}
		d *= 2
	}
	if d > maxBackoff {
		return maxBackoff
	}
	return d
}
