package agent

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"time"

	"tokshare/internal/collect"
	"tokshare/internal/model"
	"tokshare/internal/protocol"
)

type serverMode int

const (
	modeNormal serverMode = iota
	modeDown503
	modeAuth401
	modeProxy403
	modeUpgrade426
	modeRateLimit429
	modeRateLimit429EventsOnly // 仅对带事件的批次返回 429，纯心跳与观测放行（与真实服务端一致）
	modeDropAfterWrite
)

// fakeServer 是按 internal/protocol 实现的内存假服务端，支持故障注入。
type fakeServer struct {
	srv *httptest.Server

	mu            sync.Mutex
	expectedKey   string
	mode          serverMode
	dropOnce      bool // 仅丢弃下一次响应（写入后断开），随后恢复正常
	retryAfter    string
	bootID        string
	clockSkewMS   int64 // ServerTime = now + clockSkewMS
	latestVersion map[string]string
	rejectEvents  map[string]string // event_id -> reason
	rejectObsPool map[string]string // quota_pool -> reason

	useEventQuota       bool // 启用部分接收配额模式：超额事件返回 Reject{Retryable: true}
	eventQuotaRemaining int

	events       map[string]model.Event
	observations map[string]model.Observation // 按唯一键去重，模拟服务端 INSERT OR IGNORE
	accounts     map[string]model.Account

	ingestCalls        int
	heartbeatOnlyCalls int
	reconcileCalls     int
	batches            []protocol.IngestRequest
	rawBodies          [][]byte
	lastHeartbeat      protocol.Heartbeat
	maxRawBytes        int
	maxGzipBytes       int
	maxBatchItems      int
}

func newFakeServer(expectedKey string) *fakeServer {
	fs := &fakeServer{
		expectedKey:   expectedKey,
		events:        make(map[string]model.Event),
		observations:  make(map[string]model.Observation),
		accounts:      make(map[string]model.Account),
		rejectEvents:  make(map[string]string),
		rejectObsPool: make(map[string]string),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/ingest", fs.handleIngest)
	mux.HandleFunc("/api/v1/reconcile", fs.handleReconcile)
	fs.srv = httptest.NewServer(mux)
	return fs
}

func (fs *fakeServer) URL() string { return fs.srv.URL }
func (fs *fakeServer) Close()      { fs.srv.Close() }

func (fs *fakeServer) SetMode(m serverMode) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.mode = m
}

func (fs *fakeServer) SetDropAfterWriteOnce() {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.mode = modeDropAfterWrite
	fs.dropOnce = true
}

func (fs *fakeServer) SetRetryAfter(v string) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.retryAfter = v
}

func (fs *fakeServer) SetClockSkewMS(ms int64) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.clockSkewMS = ms
}

func (fs *fakeServer) SetLatestVersion(m map[string]string) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.latestVersion = m
}

func (fs *fakeServer) RejectEvent(eventID, reason string) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.rejectEvents[eventID] = reason
}

func (fs *fakeServer) ClearRejectEvent(eventID string) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	delete(fs.rejectEvents, eventID)
}

func (fs *fakeServer) RejectObsPool(pool, reason string) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.rejectObsPool[pool] = reason
}

// SetPartialEventQuota 启用/关闭“配额内部分收下，超额返回 Retryable=true”模式。
func (fs *fakeServer) SetPartialEventQuota(enabled bool, remaining int) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.useEventQuota = enabled
	fs.eventQuotaRemaining = remaining
}

// DeleteObservationsOnDay 模拟服务端回滚到旧备份丢失某日配额观测。
func (fs *fakeServer) DeleteObservationsOnDay(utcDay string) int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	n := 0
	for k, ob := range fs.observations {
		if time.UnixMilli(ob.ObservedAt).UTC().Format("2006-01-02") == utcDay {
			delete(fs.observations, k)
			n++
		}
	}
	return n
}

func (fs *fakeServer) HeartbeatOnlyCount() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.heartbeatOnlyCalls
}

func obsUniqueKey(ob model.Observation) string {
	return fmt.Sprintf("%s|%s|%d|%s", ob.AccountRef, ob.QuotaPool, ob.ObservedAt, ob.Client)
}

// DeleteEventsOnDay 模拟服务端回滚到旧备份丢失某日数据。
func (fs *fakeServer) DeleteEventsOnDay(utcDay string) int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	n := 0
	for id, ev := range fs.events {
		if time.UnixMilli(ev.TS).UTC().Format("2006-01-02") == utcDay {
			delete(fs.events, id)
			n++
		}
	}
	return n
}

func (fs *fakeServer) ActiveEventTotals() (count int, tokens int64) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	for _, ev := range fs.events {
		if ev.Deleted {
			continue
		}
		count++
		tokens += ev.Tokens.Total()
	}
	return count, tokens
}

func (fs *fakeServer) GetEvent(id string) (model.Event, bool) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	ev, ok := fs.events[id]
	return ev, ok
}

func (fs *fakeServer) ObsCount() int {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return len(fs.observations)
}

func (fs *fakeServer) Stats() (ingestCalls, reconcileCalls int) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return fs.ingestCalls, fs.reconcileCalls
}

func (fs *fakeServer) handleIngest(w http.ResponseWriter, r *http.Request) {
	fs.mu.Lock()
	fs.ingestCalls++
	mode := fs.mode
	dropOnce := fs.dropOnce
	retryAfter := fs.retryAfter
	expectedKey := fs.expectedKey
	clockSkew := fs.clockSkewMS
	latestVer := fs.latestVersion
	fs.mu.Unlock()

	switch mode {
	case modeDown503:
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(protocol.Error{Code: "unavailable", Message: "maintenance"})
		return
	case modeAuth401:
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(protocol.Error{Code: "invalid_key", Message: "个人 KEY 无效"})
		return
	case modeProxy403:
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("proxy denied"))
		return
	case modeUpgrade426:
		w.WriteHeader(http.StatusUpgradeRequired)
		_ = json.NewEncoder(w).Encode(protocol.Error{Code: "protocol_outdated", Message: "请升级客户端"})
		return
	case modeRateLimit429:
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(protocol.Error{Code: "daily_limit", Message: "达到每日上限"})
		return
	}

	if expectedKey != "" && r.Header.Get("Authorization") != "Bearer "+expectedKey {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(protocol.Error{Code: "invalid_key", Message: "unauthorized"})
		return
	}
	if r.Header.Get("Content-Encoding") != "gzip" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(protocol.Error{Code: "bad_encoding", Message: "expect gzip"})
		return
	}

	gzBytes, err := io.ReadAll(r.Body)
	if err != nil || len(gzBytes) > protocol.MaxBodyBytes {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	gr, err := gzip.NewReader(io.NopCloser(bytesReader(gzBytes)))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	raw, err := io.ReadAll(gr)
	gr.Close()
	if err != nil || len(raw) > protocol.MaxBodyBytes {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}

	var req protocol.IngestRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if len(req.Events)+len(req.Observations) > protocol.MaxItems {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	// 模拟真实服务端：modeRateLimit429EventsOnly 仅对携带事件的批次返回 429，纯心跳与观测放行。
	if mode == modeRateLimit429EventsOnly && len(req.Events) > 0 {
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(protocol.Error{Code: "daily_quota_exceeded", Message: "已达单空间每日事件上限，请次日继续上报"})
		return
	}

	var rejected []protocol.Reject
	accepted := 0

	fs.mu.Lock()
	if len(raw) > fs.maxRawBytes {
		fs.maxRawBytes = len(raw)
	}
	if len(gzBytes) > fs.maxGzipBytes {
		fs.maxGzipBytes = len(gzBytes)
	}
	if n := len(req.Events) + len(req.Observations); n > fs.maxBatchItems {
		fs.maxBatchItems = n
	}
	if len(req.Events) == 0 {
		fs.heartbeatOnlyCalls++
	}
	fs.batches = append(fs.batches, req)
	fs.rawBodies = append(fs.rawBodies, raw)
	fs.lastHeartbeat = req.Heartbeat
	for _, acc := range req.Accounts {
		fs.accounts[acc.Key] = acc
	}
	for i, ev := range req.Events {
		if reason, bad := fs.rejectEvents[ev.EventID]; bad {
			rejected = append(rejected, protocol.Reject{Kind: "event", Index: i, Reason: reason})
			continue
		}
		if fs.useEventQuota {
			if _, already := fs.events[ev.EventID]; !already {
				if fs.eventQuotaRemaining <= 0 {
					rejected = append(rejected, protocol.Reject{
						Kind:      "event",
						Index:     i,
						Reason:    "daily_quota_exceeded",
						Retryable: true,
					})
					continue
				}
				fs.eventQuotaRemaining--
			}
		}
		fs.applyEventLocked(ev)
		accepted++
	}
	for i, obs := range req.Observations {
		if reason, bad := fs.rejectObsPool[obs.QuotaPool]; bad {
			rejected = append(rejected, protocol.Reject{Kind: "observation", Index: i, Reason: reason})
			continue
		}
		k := obsUniqueKey(obs)
		if _, exists := fs.observations[k]; !exists {
			fs.observations[k] = obs
		}
		accepted++
	}
	if mode == modeDropAfterWrite && dropOnce {
		fs.mode = modeNormal
		fs.dropOnce = false
	}
	sendRetryAfter := retryAfter != "" && fs.useEventQuota
	fs.mu.Unlock()

	if mode == modeDropAfterWrite {
		// 服务端已入库，但响应在发送前连接中断。
		if hj, ok := w.(http.Hijacker); ok {
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close()
				return
			}
		}
		return
	}

	if sendRetryAfter {
		w.Header().Set("Retry-After", retryAfter)
	}
	fs.mu.Lock()
	bootID := fs.bootID
	fs.mu.Unlock()
	resp := protocol.IngestResponse{
		BootID:        bootID,
		ServerTime:    time.Now().UnixMilli() + clockSkew,
		LatestVersion: latestVer,
		Accepted:      accepted,
		Rejected:      rejected,
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (fs *fakeServer) applyEventLocked(in model.Event) {
	old, exists := fs.events[in.EventID]
	if !exists {
		fs.events[in.EventID] = in
		return
	}
	if in.ParserVersion < old.ParserVersion {
		return
	}
	if in.ParserVersion > old.ParserVersion {
		fs.events[in.EventID] = in
		return
	}
	// 同 parser_version：按 model.Tokens.Max 整条取舍，归属只提升。
	old.Tokens = old.Tokens.Max(in.Tokens)
	if in.AccountRef != "" && (old.AccountRef == "" || in.Confidence.Rank() > old.Confidence.Rank()) {
		old.AccountRef = in.AccountRef
		old.Confidence = in.Confidence
	}
	if in.Deleted {
		old.Deleted = true
	}
	fs.events[in.EventID] = old
}

func (fs *fakeServer) handleReconcile(w http.ResponseWriter, r *http.Request) {
	fs.mu.Lock()
	fs.reconcileCalls++
	mode := fs.mode
	expectedKey := fs.expectedKey
	clockSkew := fs.clockSkewMS
	fs.mu.Unlock()

	if mode == modeUpgrade426 {
		w.WriteHeader(http.StatusUpgradeRequired)
		return
	}
	if expectedKey != "" && r.Header.Get("Authorization") != "Bearer "+expectedKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	var body io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		gr, err := gzip.NewReader(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer gr.Close()
		body = gr
	}
	var req protocol.ReconcileRequest
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	type key struct {
		day    string
		client model.Client
	}
	type agg struct {
		count  int64
		tokens int64
	}
	serverAgg := make(map[key]agg)
	fs.mu.Lock()
	for _, ev := range fs.events {
		if ev.Deleted {
			continue
		}
		k := key{day: time.UnixMilli(ev.TS).UTC().Format("2006-01-02"), client: ev.Client}
		a := serverAgg[k]
		a.count++
		a.tokens += ev.Tokens.Total()
		serverAgg[k] = a
	}
	fs.mu.Unlock()

	clientAgg := make(map[key]agg)
	for _, d := range req.Days {
		clientAgg[key{day: d.Day, client: d.Client}] = agg{count: d.Count, tokens: d.Tokens}
	}

	allKeys := make(map[key]struct{})
	for k := range serverAgg {
		allKeys[k] = struct{}{}
	}
	for k := range clientAgg {
		allKeys[k] = struct{}{}
	}

	var mismatched []protocol.DayClient
	for k := range allKeys {
		if serverAgg[k] != clientAgg[k] {
			mismatched = append(mismatched, protocol.DayClient{Day: k.day, Client: k.client})
		}
	}
	sort.Slice(mismatched, func(i, j int) bool {
		if mismatched[i].Day != mismatched[j].Day {
			return mismatched[i].Day < mismatched[j].Day
		}
		return mismatched[i].Client < mismatched[j].Client
	})

	resp := protocol.ReconcileResponse{
		ServerTime: time.Now().UnixMilli() + clockSkew,
		Mismatched: mismatched,
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func bytesReader(b []byte) *byteSliceReader { return &byteSliceReader{b: b} }

type byteSliceReader struct {
	b []byte
	i int
}

func (r *byteSliceReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}

// --- 假采集器、假账号源、假切换日志与假 OTA 回调 ---

type fakeSourceData struct {
	path         string
	modTime      int64
	events       []collect.RawEvent
	observations []collect.RawObservation
	sessions     []collect.SessionAccount
	parseErrors  int
}

type fakeCollector struct {
	mu            sync.Mutex
	client        model.Client
	parserVersion int
	sources       map[string]*fakeSourceData
}

func newFakeCollector(client model.Client, parserVer int) *fakeCollector {
	return &fakeCollector{
		client:        client,
		parserVersion: parserVer,
		sources:       make(map[string]*fakeSourceData),
	}
}

func (f *fakeCollector) Client() model.Client { return f.client }

func (f *fakeCollector) ParserVersion() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.parserVersion
}

func (f *fakeCollector) SetParserVersion(v int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.parserVersion = v
}

func (f *fakeCollector) SetSource(src *fakeSourceData) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sources[src.path] = src
}

func (f *fakeCollector) RemoveSource(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sources, path)
}

func (f *fakeCollector) Discover(_ context.Context) ([]collect.Source, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []collect.Source
	for _, s := range f.sources {
		sz := int64(len(s.events) + len(s.observations) + len(s.sessions) + s.parseErrors)
		out = append(out, collect.Source{Path: s.path, Size: sz, ModTime: s.modTime})
	}
	return out, nil
}

func (f *fakeCollector) Read(_ context.Context, src collect.Source, cur collect.Cursor, emit func(collect.Batch) error) error {
	f.mu.Lock()
	s, ok := f.sources[src.Path]
	if !ok {
		f.mu.Unlock()
		return nil
	}
	// 增量按事件/观测数量切片；cur.Offset 为已读事件数，文件变小时从头重读。
	startEv := int(cur.Offset)
	if startEv > len(s.events) || startEv < 0 {
		startEv = 0
	}
	evs := append([]collect.RawEvent(nil), s.events[startEv:]...)
	var obs []collect.RawObservation
	var sess []collect.SessionAccount
	var perrs int
	if startEv == 0 {
		obs = append([]collect.RawObservation(nil), s.observations...)
		sess = append([]collect.SessionAccount(nil), s.sessions...)
		perrs = s.parseErrors
	}
	pv := f.parserVersion
	for i := range evs {
		evs[i].Event.ParserVersion = pv
		if evs[i].SourcePath == "" {
			evs[i].SourcePath = src.Path
		}
	}
	newCur := collect.Cursor{
		Path:    src.Path,
		Size:    src.Size,
		ModTime: src.ModTime,
		Offset:  int64(len(s.events)),
	}
	f.mu.Unlock()

	return emit(collect.Batch{
		Events:       evs,
		Observations: obs,
		Sessions:     sess,
		Cursor:       newCur,
		ParseErrors:  perrs,
	})
}

type fakeAccountSource struct {
	mu      sync.Mutex
	client  model.Client
	current *model.Account
}

func (f *fakeAccountSource) Client() model.Client { return f.client }
func (f *fakeAccountSource) Set(a *model.Account) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current = a
}
func (f *fakeAccountSource) Current(_ context.Context) (*model.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current, nil
}

type fakeSwitchLog struct {
	mu       sync.Mutex
	client   model.Client
	switches []collect.AccountSwitch
}

func (f *fakeSwitchLog) Client() model.Client { return f.client }
func (f *fakeSwitchLog) Add(sw collect.AccountSwitch) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.switches = append(f.switches, sw)
}
func (f *fakeSwitchLog) Switches(_ context.Context, since int64) ([]collect.AccountSwitch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []collect.AccountSwitch
	for _, sw := range f.switches {
		if sw.At > since {
			out = append(out, sw)
		}
	}
	return out, nil
}

type fakeUpdater struct {
	mu               sync.Mutex
	heartbeatServers []string
	heartbeatLatest  []map[string]string
	upgrade426       []string
	healthyCalled    int
	statusText       string
}

func (u *fakeUpdater) OnHeartbeatVersion(_ context.Context, targetServer string, latest map[string]string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.heartbeatServers = append(u.heartbeatServers, targetServer)
	cp := make(map[string]string, len(latest))
	for k, v := range latest {
		cp[k] = v
	}
	u.heartbeatLatest = append(u.heartbeatLatest, cp)
}

func (u *fakeUpdater) OnUpgradeRequired(_ context.Context, targetServer string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.upgrade426 = append(u.upgrade426, targetServer)
}

func (u *fakeUpdater) UpdateStatus() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.statusText
}

func (u *fakeUpdater) MarkHealthy() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.healthyCalled++
	return nil
}
