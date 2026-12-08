package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"tokshare/internal/config"
	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

const (
	maxObsPerBatch     = 200
	maxClockRTTMS      = 30_000
	maxErrBodyReadSize = 4096
)

// SyncResult 描述单次目标上报尝试的结果。
type SyncResult struct {
	StatusCode            int
	SentEvents            int
	SentObs               int
	Accepted              int
	Rejected              int  // 永久拒绝条数（已隔离）
	RetryableEventRejects int  // 暂时拒绝的事件条数（未隔离，保留重试）
	RetryableObsRejects   int  // 暂时拒绝的观测条数（未隔离，保留重试）
	HitCap                bool // 本批达到条数或字节上限，说明可能还有存量待补录
	ClockOffsetMS         int64
	RetryAfter            time.Duration
	UpgradeNeeded         bool
	BootID                string // 服务端启动标识，旧服务端为空
}

// targetWorker 独立负责单个目标的上报、心跳、退避与对账。
type targetWorker struct {
	agent    *Agent
	targetID string
	target   config.Target
	cancel   context.CancelFunc
	wakeCh   chan struct{}

	lastSentAt          time.Time
	nextRetryAt         time.Time
	eventPausedUntil    time.Time // 事件限流暂停截止时间（期间心跳与观测照常发送）
	lastReconcileAt     time.Time
	lastBootID          string // 最近一次对账成功时的服务端启动标识
	consecutiveFailures int
	quotaFailures       int
	reconciledOnce      bool
	drainingBackfill    bool
}

func newTargetWorker(a *Agent, tid string, t config.Target, cancel context.CancelFunc) *targetWorker {
	return &targetWorker{
		agent:    a,
		targetID: tid,
		target:   t,
		cancel:   cancel,
		wakeCh:   make(chan struct{}, 1),
	}
}

func (w *targetWorker) wake() {
	select {
	case w.wakeCh <- struct{}{}:
	default:
	}
}

func (w *targetWorker) run(ctx context.Context) {
	// 启动时立即尝试首次同步与对账。
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-w.wakeCh:
			w.resetTimer(timer, w.computeDelay(ctx))
		case <-timer.C:
			delay := w.step(ctx)
			w.resetTimer(timer, delay)
		}
	}
}

func (w *targetWorker) resetTimer(timer *time.Timer, d time.Duration) {
	if d < 0 {
		d = 0
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(d)
}

func (w *targetWorker) computeDelay(ctx context.Context) time.Duration {
	now := w.agent.opts.Now()
	if !w.nextRetryAt.IsZero() && now.Before(w.nextRetryAt) {
		return w.nextRetryAt.Sub(now)
	}
	pendingEv, pendingObs, _, err := w.agent.store.PendingBreakdownForTarget(ctx, w.targetID)
	if err != nil {
		return w.agent.opts.UploadMinInterval
	}
	if w.lastSentAt.IsZero() {
		return 0
	}

	eventsPaused := !w.eventPausedUntil.IsZero() && now.Before(w.eventPausedUntil)
	elapsed := now.Sub(w.lastSentAt)

	canSendNow := pendingObs > 0 || (pendingEv > 0 && !eventsPaused)
	if canSendNow {
		if w.drainingBackfill && !eventsPaused {
			if elapsed >= w.agent.opts.BackfillBatchDelay {
				return 0
			}
			return w.agent.opts.BackfillBatchDelay - elapsed
		}
		if elapsed >= w.agent.opts.UploadMinInterval {
			return 0
		}
		return w.agent.opts.UploadMinInterval - elapsed
	}

	// 无立即可发数据（或仅剩处于限流暂停期的事件）时：
	// 心跳照常按 HeartbeatInterval 发送，并在事件限流到期或 6 小时对账到期时及时唤醒。
	wait := w.agent.opts.HeartbeatInterval - elapsed
	if wait < 0 {
		wait = 0
	}
	if pendingEv > 0 && eventsPaused {
		if unpause := w.eventPausedUntil.Sub(now); unpause < wait {
			wait = unpause
		}
	}
	if w.reconciledOnce && !w.lastReconcileAt.IsZero() {
		if recWait := w.agent.opts.ReconcileInterval - now.Sub(w.lastReconcileAt); recWait < wait {
			wait = recWait
		}
	}
	if wait < 0 {
		return 0
	}
	return wait
}

func (w *targetWorker) step(ctx context.Context) time.Duration {
	now := w.agent.opts.Now()
	if !w.nextRetryAt.IsZero() && now.Before(w.nextRetryAt) {
		return w.nextRetryAt.Sub(now)
	}

	eventsPaused := !w.eventPausedUntil.IsZero() && now.Before(w.eventPausedUntil)
	wasFailing := w.consecutiveFailures > 0
	res, err := w.agent.syncTarget(ctx, w.targetID, w.target, w.consecutiveFailures, !eventsPaused)
	if err != nil {
		// 携带事件的批次收到 429：仅暂停事件上报（等待有上限），心跳与配额观测不中断。
		if res.StatusCode == http.StatusTooManyRequests && res.SentEvents > 0 {
			w.quotaFailures++
			w.drainingBackfill = false
			wait := res.RetryAfter
			if wait <= 0 {
				wait = w.agent.computeRateLimitBackoff(w.quotaFailures)
			}
			nowAfter := w.agent.opts.Now()
			w.eventPausedUntil = nowAfter.Add(wait)
			_ = w.agent.store.RecordTargetError(
				ctx, w.targetID, w.target.Server, err.Error(),
				nowAfter.UnixMilli(), w.eventPausedUntil.UnixMilli(), w.quotaFailures,
			)
			if ctx.Err() == nil {
				w.agent.opts.Logger.Warn("事件上报触发 429 限流，暂停事件并继续心跳与观测",
					"server", w.target.Server, "err", err, "pause_events_for", wait)
			}
			// 若本批含尚未送达的观测，或尚未发送过心跳，短暂间隔后立即发一轮纯心跳+观测。
			if res.SentObs > 0 || w.lastSentAt.IsZero() {
				w.nextRetryAt = nowAfter.Add(w.agent.opts.InitialBackoff)
				return w.agent.opts.InitialBackoff
			}
			return w.computeDelay(ctx)
		}

		w.consecutiveFailures++
		w.drainingBackfill = false
		delay := res.RetryAfter
		if delay <= 0 {
			delay = w.agent.computeBackoff(w.consecutiveFailures)
		}
		w.nextRetryAt = w.agent.opts.Now().Add(delay)
		_ = w.agent.store.RecordTargetError(
			ctx, w.targetID, w.target.Server, err.Error(),
			w.agent.opts.Now().UnixMilli(), w.nextRetryAt.UnixMilli(), w.consecutiveFailures,
		)
		if ctx.Err() == nil {
			w.agent.opts.Logger.Warn("目标上报失败", "server", w.target.Server, "err", err, "retry_in", delay)
		}
		return delay
	}

	// 成功响应（200 OK）。
	w.consecutiveFailures = 0
	w.nextRetryAt = time.Time{}
	nowAfter := w.agent.opts.Now()
	w.lastSentAt = nowAfter

	if res.RetryableEventRejects > 0 {
		// 部分收下 + 其余事件暂时拒绝（如每日配额）：不隔离、暂停事件至上限内，心跳与观测照常。
		w.quotaFailures++
		wait := res.RetryAfter
		if wait <= 0 {
			wait = w.agent.computeRateLimitBackoff(w.quotaFailures)
		}
		w.eventPausedUntil = nowAfter.Add(wait)
		w.drainingBackfill = false
		if ctx.Err() == nil {
			w.agent.opts.Logger.Warn("部分事件暂时被拒，暂停事件并继续心跳与观测",
				"server", w.target.Server, "retryable_events", res.RetryableEventRejects, "pause_events_for", wait)
		}
	} else if res.SentEvents > 0 {
		// 事件批次全部未触发限流，解除事件暂停。
		w.quotaFailures = 0
		w.eventPausedUntil = time.Time{}
		w.drainingBackfill = res.HitCap
	} else {
		// 纯心跳/观测请求：保持事件暂停状态不变，仅在观测达到批次上限时继续补发观测。
		w.drainingBackfill = res.HitCap
	}

	// 启动首次连接成功、故障恢复后、服务端重启过或距上次对账满 6 小时 -> 立即对账。
	// 服务端停机可能短于心跳间隔而不产生失败（例如快速回滚到旧备份），须靠启动标识识别。
	needReconcile := !w.reconciledOnce || wasFailing ||
		(res.BootID != "" && res.BootID != w.lastBootID) ||
		w.lastReconcileAt.IsZero() ||
		nowAfter.Sub(w.lastReconcileAt) >= w.agent.opts.ReconcileInterval

	if needReconcile {
		mismatched, rErr := w.agent.ReconcileTargetOnce(ctx, w.target)
		if rErr != nil {
			w.agent.opts.Logger.Warn("目标对账失败", "server", w.target.Server, "err", rErr)
		} else {
			w.reconciledOnce = true
			w.lastBootID = res.BootID
			w.lastReconcileAt = w.agent.opts.Now()
			if mismatched > 0 && (w.eventPausedUntil.IsZero() || !w.agent.opts.Now().Before(w.eventPausedUntil)) {
				// 对账发现服务端缺数据且当前未限流，立即开启补发。
				w.drainingBackfill = true
				return 0
			}
		}
	}

	return w.computeDelay(ctx)
}

// SyncTargetOnce 对单个目标执行一次上报或心跳（不含后台退避循环）。
func (a *Agent) SyncTargetOnce(ctx context.Context, target config.Target) (SyncResult, error) {
	tid := TargetID(target.Server, target.Key)
	res, err := a.syncTarget(ctx, tid, target, 0, true)
	if err != nil {
		delay := res.RetryAfter
		if delay <= 0 {
			delay = a.computeBackoff(1)
		}
		nowMS := a.opts.Now().UnixMilli()
		_ = a.store.RecordTargetError(ctx, tid, target.Server, err.Error(), nowMS, nowMS+delay.Milliseconds(), 1)
		return res, err
	}
	return res, nil
}

func (a *Agent) syncTarget(ctx context.Context, targetID string, target config.Target, prevFailures int, includeEvents bool) (SyncResult, error) {
	var result SyncResult

	pendingEvCount, pendingObsCount, hasPreInstall, err := a.store.PendingBreakdownForTarget(ctx, targetID)
	if err != nil {
		return result, err
	}
	pendingTotal := pendingEvCount + pendingObsCount

	// 优先为观测留出额度，避免海量历史事件补录饿死配额观测；限流暂停事件期间仅发送观测与心跳。
	var pendingEvents []PendingEvent
	var pendingObs []PendingObs
	if pendingObsCount > 0 {
		obsLimit := maxObsPerBatch
		if !includeEvents || obsLimit > protocol.MaxItems {
			obsLimit = protocol.MaxItems
		}
		_, pendingObs, err = a.store.PendingForTarget(ctx, targetID, 0, obsLimit)
		if err != nil {
			return result, err
		}
	}
	if includeEvents && pendingEvCount > 0 {
		evLimit := protocol.MaxItems - len(pendingObs)
		if evLimit > 0 {
			pendingEvents, _, err = a.store.PendingForTarget(ctx, targetID, evLimit, 0)
			if err != nil {
				return result, err
			}
		}
	}

	t0 := a.opts.Now().UnixMilli()
	_, gzBody, sentEvents, sentObs, hitCap, err := a.buildIngestPayload(ctx, pendingEvents, pendingObs, pendingTotal, hasPreInstall, t0)
	if err != nil {
		return result, err
	}
	result.SentEvents = len(sentEvents)
	result.SentObs = len(sentObs)
	if includeEvents {
		result.HitCap = hitCap || int64(len(sentEvents)+len(sentObs)) < pendingTotal
	} else {
		result.HitCap = hitCap || int64(len(sentObs)) < pendingObsCount
	}

	endpoint := strings.TrimRight(strings.TrimSpace(target.Server), "/") + "/api/v1/ingest"

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(gzBody))
	if err != nil {
		return result, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+target.Key)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Content-Encoding", "gzip")
	httpReq.Header.Set("User-Agent", "tokshare/"+a.deps.AgentVersion)

	resp, err := a.opts.HTTPClient.Do(httpReq)
	if err != nil {
		result.RetryAfter = a.computeBackoff(prevFailures + 1)
		return result, fmt.Errorf("网络错误: %w", err)
	}
	defer resp.Body.Close()
	t1 := a.opts.Now().UnixMilli()
	result.StatusCode = resp.StatusCode

	if resp.StatusCode != http.StatusOK {
		return a.handleHTTPFailure(ctx, target.Server, resp, prevFailures, result)
	}

	var ingestResp protocol.IngestResponse
	if err := json.NewDecoder(resp.Body).Decode(&ingestResp); err != nil {
		result.RetryAfter = a.computeBackoff(prevFailures + 1)
		return result, fmt.Errorf("解析响应失败: %w", err)
	}

	result.Accepted = ingestResp.Accepted
	result.BootID = ingestResp.BootID
	for _, r := range ingestResp.Rejected {
		if r.Retryable {
			switch r.Kind {
			case "event":
				result.RetryableEventRejects++
			case "observation":
				result.RetryableObsRejects++
			}
		} else {
			result.Rejected++
		}
	}
	if result.RetryableEventRejects > 0 || result.RetryableObsRejects > 0 {
		if d, ok := parseRetryAfter(resp.Header.Get("Retry-After"), a.opts.Now()); ok {
			result.RetryAfter = a.clampRateLimitWait(d)
		}
	}

	// 估算时钟偏差（NTP 中点法）。
	clockOffset := a.clockOffset.Load()
	rtt := t1 - t0
	if ingestResp.ServerTime > 0 && rtt >= 0 && rtt < maxClockRTTMS {
		clockOffset = (t0 + rtt/2) - ingestResp.ServerTime
		a.SetClockOffsetMS(ctx, clockOffset)
	}
	result.ClockOffsetMS = clockOffset

	cfg := a.currentConfig()
	latestVer := ""
	if len(ingestResp.LatestVersion) > 0 {
		latestVer = ingestResp.LatestVersion[cfg.Update.Channel]
		if a.deps.Updater != nil {
			a.deps.Updater.OnHeartbeatVersion(ctx, target.Server, ingestResp.LatestVersion)
		}
	}

	ackedInBatch := len(sentEvents) + len(sentObs) - result.RetryableEventRejects - result.RetryableObsRejects
	if ackedInBatch < 0 {
		ackedInBatch = 0
	}
	remainingAfter := pendingTotal - int64(ackedInBatch)
	backfilling := remainingAfter > 0 || (hasPreInstall && len(sentEvents) > 0)

	if err := a.store.RecordIngestResult(
		ctx, targetID, target.Server,
		sentEvents, sentObs, ingestResp.Rejected,
		t1, clockOffset, latestVer, backfilling,
	); err != nil {
		return result, err
	}

	return result, nil
}

// ReconcileTargetOnce 对指定目标提交全部已确认事件的按日合计，并对服务端返回的不一致日期清除事件与观测确认以便重发。
func (a *Agent) ReconcileTargetOnce(ctx context.Context, target config.Target) (int, error) {
	tid := TargetID(target.Server, target.Key)
	days, err := a.store.ReconcileDays(ctx, tid)
	if err != nil {
		return 0, err
	}
	cfg := a.currentConfig()
	req := protocol.ReconcileRequest{
		Protocol: protocol.Version,
		HostID:   cfg.HostID,
		Days:     days,
	}
	rawBody, err := json.Marshal(req)
	if err != nil {
		return 0, err
	}

	endpoint := strings.TrimRight(strings.TrimSpace(target.Server), "/") + "/api/v1/reconcile"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return 0, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+target.Key)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "tokshare/"+a.deps.AgentVersion)

	resp, err := a.opts.HTTPClient.Do(httpReq)
	if err != nil {
		return 0, fmt.Errorf("对账网络错误: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUpgradeRequired {
		if a.deps.Updater != nil {
			a.deps.Updater.OnUpgradeRequired(ctx, target.Server)
		}
		return 0, errors.New("协议版本过旧 (426)")
	}
	if resp.StatusCode != http.StatusOK {
		msg := readServerError(resp.Body)
		return 0, fmt.Errorf("对账 HTTP %d: %s", resp.StatusCode, msg)
	}

	var recResp protocol.ReconcileResponse
	if err := json.NewDecoder(resp.Body).Decode(&recResp); err != nil {
		return 0, fmt.Errorf("解析对账响应失败: %w", err)
	}

	if len(recResp.Mismatched) > 0 {
		if _, err := a.store.ResetAcksForDays(ctx, tid, recResp.Mismatched); err != nil {
			return 0, err
		}
	}
	_ = a.store.RecordTargetReconcile(ctx, tid, target.Server, a.opts.Now().UnixMilli())
	return len(recResp.Mismatched), nil
}

func (a *Agent) buildIngestPayload(
	ctx context.Context,
	allEvents []PendingEvent,
	allObs []PendingObs,
	pendingTotal int64,
	hasPreInstall bool,
	sentAtMS int64,
) (protocol.IngestRequest, []byte, []PendingEvent, []PendingObs, bool, error) {
	cfg := a.currentConfig()
	parseErrs, err := a.store.ParseErrorsMap(ctx)
	if err != nil {
		return protocol.IngestRequest{}, nil, nil, nil, false, err
	}
	updateStatus := ""
	if a.deps.Updater != nil {
		updateStatus = a.deps.Updater.UpdateStatus()
	}
	goos, goarch := a.hostPlatform()
	diagnostics := a.currentDiagnostics(ctx)

	makeReq := func(evs []PendingEvent, obs []PendingObs) (protocol.IngestRequest, []byte, int, error) {
		keySet := make(map[string]struct{})
		evSlice := make([]model.Event, len(evs))
		for i, pe := range evs {
			evSlice[i] = pe.Event
			if pe.Event.AccountRef != "" {
				keySet[pe.Event.AccountRef] = struct{}{}
			}
		}
		obsSlice := make([]model.Observation, len(obs))
		for i, po := range obs {
			obsSlice[i] = po.Obs
			if po.Obs.AccountRef != "" {
				keySet[po.Obs.AccountRef] = struct{}{}
			}
		}
		keys := make([]string, 0, len(keySet))
		for k := range keySet {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		accounts, err := a.store.LoadAccountsByKeys(ctx, keys)
		if err != nil {
			return protocol.IngestRequest{}, nil, 0, err
		}

		req := protocol.IngestRequest{
			Protocol: protocol.Version,
			SentAt:   sentAtMS,
			Heartbeat: protocol.Heartbeat{
				HostID:       cfg.HostID,
				Hostname:     a.hostname,
				OS:           goos,
				Arch:         goarch,
				AgentVersion: a.deps.AgentVersion,
				Channel:      cfg.Update.Channel,
				UpdateStatus: updateStatus,
				ParseErrors:  parseErrs,
				Pending:      pendingTotal,
				Backfilling:  hasPreInstall || pendingTotal > int64(len(evs)+len(obs)),
				Diagnostics:  diagnostics,
			},
			Accounts:     accounts,
			Events:       evSlice,
			Observations: obsSlice,
		}
		raw, err := json.Marshal(req)
		if err != nil {
			return protocol.IngestRequest{}, nil, 0, err
		}
		gz, err := gzipBytes(raw)
		if err != nil {
			return protocol.IngestRequest{}, nil, 0, err
		}
		return req, gz, len(raw), nil
	}

	// 确保总条数不超过 protocol.MaxItems。
	evs := allEvents
	obs := allObs
	hitCap := len(evs)+len(obs) >= protocol.MaxItems
	if len(evs)+len(obs) > protocol.MaxItems {
		if len(obs) > protocol.MaxItems {
			obs = obs[:protocol.MaxItems]
			evs = nil
		} else {
			evs = evs[:protocol.MaxItems-len(obs)]
		}
	}

	req, gz, rawLen, err := makeReq(evs, obs)
	if err != nil {
		return protocol.IngestRequest{}, nil, nil, nil, false, err
	}
	if rawLen <= protocol.MaxBodyBytes && len(gz) <= protocol.MaxBodyBytes {
		return req, gz, evs, obs, hitCap, nil
	}

	// 超过 1 MiB（gzip 前或后）：二分裁剪条数直到同时满足 rawLen <= MaxBodyBytes 且 len(gz) <= MaxBodyBytes。
	hitCap = true
	total := len(evs) + len(obs)
	lo, hi := 1, total
	var bestReq protocol.IngestRequest
	var bestGZ []byte
	var bestEvs []PendingEvent
	var bestObs []PendingObs
	found := false

	for lo <= hi {
		mid := lo + (hi-lo)/2
		var candEvs []PendingEvent
		var candObs []PendingObs
		// 优先保留事件，再放观测（若全为观测则裁剪观测）。
		if mid <= len(evs) {
			candEvs = evs[:mid]
		} else {
			candEvs = evs
			candObs = obs[:mid-len(evs)]
		}
		r, g, rLen, err := makeReq(candEvs, candObs)
		if err != nil {
			return protocol.IngestRequest{}, nil, nil, nil, false, err
		}
		if rLen <= protocol.MaxBodyBytes && len(g) <= protocol.MaxBodyBytes {
			found = true
			bestReq, bestGZ, bestEvs, bestObs = r, g, candEvs, candObs
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if !found {
		return protocol.IngestRequest{}, nil, nil, nil, false, fmt.Errorf("单条上报记录超过 %d 字节上限", protocol.MaxBodyBytes)
	}
	return bestReq, bestGZ, bestEvs, bestObs, hitCap, nil
}

func (a *Agent) handleHTTPFailure(ctx context.Context, server string, resp *http.Response, prevFailures int, result SyncResult) (SyncResult, error) {
	errMsg := readServerError(resp.Body)
	switch {
	case resp.StatusCode == http.StatusUpgradeRequired: // 426
		result.UpgradeNeeded = true
		result.RetryAfter = a.opts.MaxBackoff
		if a.deps.Updater != nil {
			a.deps.Updater.OnUpgradeRequired(ctx, server)
		}
		return result, fmt.Errorf("HTTP 426 协议版本过旧: %s", errMsg)

	case resp.StatusCode == http.StatusTooManyRequests: // 429：遵守 Retry-After 但受 MaxRateLimitWait 上限约束
		if d, ok := parseRetryAfter(resp.Header.Get("Retry-After"), a.opts.Now()); ok {
			result.RetryAfter = a.clampRateLimitWait(d)
		} else {
			result.RetryAfter = a.computeRateLimitBackoff(prevFailures + 1)
		}
		return result, fmt.Errorf("HTTP 429 限流: %s", errMsg)

	case resp.StatusCode >= 400 && resp.StatusCode < 500: // 鉴权失败或反代 4xx：不永久停止，每 10 分钟重试
		result.RetryAfter = a.opts.AuthRetryInterval
		return result, fmt.Errorf("HTTP %d: %s", resp.StatusCode, errMsg)

	default: // 5xx 等服务端故障：指数退避上限 5 分钟
		result.RetryAfter = a.computeBackoff(prevFailures + 1)
		return result, fmt.Errorf("HTTP %d: %s", resp.StatusCode, errMsg)
	}
}

func (a *Agent) clampRateLimitWait(d time.Duration) time.Duration {
	if d < a.opts.InitialBackoff {
		d = a.opts.InitialBackoff
	}
	if d > a.opts.MaxRateLimitWait {
		d = a.opts.MaxRateLimitWait
	}
	return d
}

func (a *Agent) computeRateLimitBackoff(failures int) time.Duration {
	if failures <= 1 {
		return a.clampRateLimitWait(a.opts.InitialBackoff)
	}
	shift := failures - 1
	if shift > 20 {
		return a.opts.MaxRateLimitWait
	}
	d := time.Duration(float64(a.opts.InitialBackoff) * math.Pow(2, float64(shift)))
	if d <= 0 || d > a.opts.MaxRateLimitWait {
		return a.opts.MaxRateLimitWait
	}
	return d
}

func (a *Agent) computeBackoff(failures int) time.Duration {
	if failures <= 1 {
		return a.opts.InitialBackoff
	}
	shift := failures - 1
	if shift > 20 {
		return a.opts.MaxBackoff
	}
	d := time.Duration(float64(a.opts.InitialBackoff) * math.Pow(2, float64(shift)))
	if d > a.opts.MaxBackoff || d <= 0 {
		return a.opts.MaxBackoff
	}
	return d
}

func parseRetryAfter(hdr string, now time.Time) (time.Duration, bool) {
	hdr = strings.TrimSpace(hdr)
	if hdr == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(hdr); err == nil {
		if secs < 0 {
			secs = 0
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(hdr); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

func readServerError(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, maxErrBodyReadSize))
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return "无详细信息"
	}
	var pe protocol.Error
	if err := json.Unmarshal(b, &pe); err == nil && (pe.Code != "" || pe.Message != "") {
		if pe.Code != "" && pe.Message != "" {
			return pe.Code + ": " + pe.Message
		}
		if pe.Message != "" {
			return pe.Message
		}
		return pe.Code
	}
	s := string(b)
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func gzipBytes(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
