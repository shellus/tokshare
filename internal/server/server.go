// Package server 实现 tokshare 服务端存储、鉴权、API、SSE 与池隔离边界。
package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"tokshare/internal/model"
	"tokshare/internal/ota"
	"tokshare/internal/pricing"
	"tokshare/internal/protocol"
	"tokshare/internal/server/poolread"
	"tokshare/internal/sqlitedb"
	"tokshare/web"
)

const (
	minSupportedProtocol = 1
	defaultDailyQuota    = 200_000
	defaultBackfillQuota = 2_000_000
)

// Pricer 是计价模块的装配点；由 internal/pricing 集成时注入。
type Pricer = poolread.Pricer

// PriceRule 是价格表条目。
type PriceRule = poolread.PriceRule

// PriceResult 是单条事件计价结果。
type PriceResult = poolread.PriceResult

// CycleInput 是经 PoolReader 过滤后传给周期计算模块的拼车池数据。
type CycleInput = poolread.CycleInput

// PersonalHostMeta 提供给个人空间周期计算的主机状态。
type PersonalHostMeta struct {
	HostID        string
	Hostname      string
	OS            string
	AgentVersion  string
	FirstSeen     int64
	LastHeartbeat int64
	LastEventAt   int64
	ClockOffset   int64
	Pending       int64
	Backfilling   bool
}

// PersonalAccountMeta 提供给个人空间周期计算的账号元数据。
type PersonalAccountMeta struct {
	Key      string
	Provider string
	Label    string
}

// PersonalCycleInput 是传给周期计算模块的个人空间数据。
type PersonalCycleInput struct {
	UserID         string
	UserName       string
	Hosts          []PersonalHostMeta
	Accounts       []PersonalAccountMeta
	Events         []PersonalEvent
	Observations   []PersonalObservation
	RejectedEvents []poolread.RejectedEvent
	Prices         []PriceRule
	From           int64
	To             int64
}

// CycleCalculator 是周期与份额模块的装配点；由 internal/cycles 集成时注入。
type CycleCalculator interface {
	ComputePoolCycles(ctx context.Context, in CycleInput) (any, error)
	ComputePersonalCycles(ctx context.Context, in PersonalCycleInput) (any, error)
}

// LatestVersionProvider 由 OTA 镜像同步模块提供，返回各通道最新客户端版本号。
type LatestVersionProvider interface {
	LatestVersions() map[string]string
}

// Options 配置 Server 实例及并行模块的装配点。
type Options struct {
	Config                *ConfigManager
	DBPath                string // 可选；为空时使用 <DataDir>/tokshare.db
	Now                   func() time.Time
	Pricer                Pricer
	Cycles                CycleCalculator
	LatestVersionProvider LatestVersionProvider
	OTAPublicKeys         []ed25519.PublicKey // 可选；默认使用 internal/ota 内置发布公钥
	WebFS                 fs.FS               // 可选；默认使用 web.DistFS 下的 dist
	DailyEventQuota       int64               // 默认 200_000
	HostBackfillQuota     int64               // 默认 2_000_000
	SSEKeepalive          time.Duration
	CycleCacheTTL         time.Duration // 周期缓存最大有效期，默认 30s
}

// Server 是 tokshare 服务端实例。
// WAL 模式下读写分离：db 为单写连接，readDB 为只读连接池，避免长查询阻塞 ingest。
type Server struct {
	cfgMgr        *ConfigManager
	db            *sql.DB
	readDB        *sql.DB
	poolRead      *poolread.Reader
	limiter       *RateLimiter
	sse           *SSEBroker
	now           func() time.Time
	pricer        Pricer
	cycles        CycleCalculator
	latestVer     LatestVersionProvider
	otaPubKeys    []ed25519.PublicKey
	webFS         fs.FS
	dailyQuota    int64
	backfillQuota int64
	sseKeepalive  time.Duration
	mux           *http.ServeMux
	bootID        string

	priceMu         sync.RWMutex
	cachedCatalog   *pricing.Catalog
	cachedOverrides []PriceRule
	cycleCache      *cycleCache
}

// New 打开并迁移数据库，构造完整的服务端 HTTP 处理器。
func New(opts Options) (*Server, error) {
	if opts.Config == nil {
		return nil, errors.New("server: 缺少配置")
	}
	cfg := opts.Config.Current()
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, err
	}
	if cfg.DownloadDir != "" {
		if err := os.MkdirAll(cfg.DownloadDir, 0o755); err != nil {
			return nil, err
		}
	}
	dbPath := opts.DBPath
	if dbPath == "" {
		dbPath = filepath.Join(cfg.DataDir, "tokshare.db")
	}
	db, err := sqlitedb.Open(dbPath)
	if err != nil {
		return nil, err
	}
	// 写连接单连接串行化写事务，避免并发写锁争用；读查询走独立 WAL 只读连接池。
	db.SetMaxOpenConns(1)

	backupPath := dbPath + ".bak"
	if err := sqlitedb.Migrate(db, migrations, backupPath); err != nil {
		_ = db.Close()
		return nil, err
	}

	readDB, err := sqlitedb.OpenReadOnly(dbPath)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	readDB.SetMaxOpenConns(8)
	readDB.SetMaxIdleConns(8)

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	webFS := opts.WebFS
	if webFS == nil {
		sub, err := fs.Sub(web.DistFS, "dist")
		if err != nil {
			_ = readDB.Close()
			_ = db.Close()
			return nil, err
		}
		webFS = sub
	}
	dailyQuota := opts.DailyEventQuota
	if dailyQuota <= 0 {
		dailyQuota = defaultDailyQuota
	}
	backfillQuota := opts.HostBackfillQuota
	if backfillQuota <= 0 {
		backfillQuota = defaultBackfillQuota
	}
	keepalive := opts.SSEKeepalive
	if keepalive <= 0 {
		keepalive = 25 * time.Second
	}

	otaPubKeys := opts.OTAPublicKeys
	if len(otaPubKeys) == 0 {
		otaPubKeys = ota.DefaultPublicKeys()
	}

	s := &Server{
		cfgMgr:        opts.Config,
		db:            db,
		readDB:        readDB,
		poolRead:      poolread.New(readDB),
		limiter:       NewRateLimiter(nowFn),
		sse:           NewSSEBroker(),
		now:           nowFn,
		pricer:        opts.Pricer,
		cycles:        opts.Cycles,
		latestVer:     opts.LatestVersionProvider,
		otaPubKeys:    otaPubKeys,
		webFS:         webFS,
		dailyQuota:    dailyQuota,
		backfillQuota: backfillQuota,
		sseKeepalive:  keepalive,
		mux:           http.NewServeMux(),
		bootID:        rand.Text(),
		cycleCache:    newCycleCache(opts.CycleCacheTTL),
	}
	if s.cycles == nil {
		s.cycles = builtinCycleCalculator{srv: s}
	}
	if s.latestVer == nil {
		s.latestVer = otaLatestVersionProvider{srv: s}
	}
	s.registerRoutes()
	return s, nil
}

// Close 关闭读写数据库连接。
func (s *Server) Close() error {
	var err1, err2 error
	if s.readDB != nil {
		err1 = s.readDB.Close()
	}
	if s.db != nil {
		err2 = s.db.Close()
	}
	if err1 != nil {
		return err1
	}
	return err2
}

// ServeHTTP 实现 http.Handler。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// PoolReader 返回拼车池唯一只读入口（供集成层或测试检查）。
func (s *Server) PoolReader() *poolread.Reader {
	return s.poolRead
}

func (s *Server) registerRoutes() {
	// 健康与公开只读接口
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/prices", s.handlePublicPrices)

	// 空间与池创建
	s.mux.HandleFunc("POST /api/v1/users", s.handleCreateUser)
	s.mux.HandleFunc("POST /api/v1/pools", s.handleCreatePool)

	// 会话
	s.mux.HandleFunc("POST /api/v1/session", s.handleCreateSession)
	s.mux.HandleFunc("GET /api/v1/session", s.handleGetSession)
	s.mux.HandleFunc("DELETE /api/v1/session", s.handleDeleteSession)

	// 客户端上报与对账
	s.mux.HandleFunc("POST /api/v1/ingest", s.handleIngest)
	s.mux.HandleFunc("POST /api/v1/reconcile", s.handleReconcile)

	// 个人空间
	s.mux.HandleFunc("GET /api/v1/me", s.handleGetMe)
	s.mux.HandleFunc("PATCH /api/v1/me", s.handlePatchMe)
	s.mux.HandleFunc("POST /api/v1/me/rotate-key", s.handleRotateMeKey)
	s.mux.HandleFunc("DELETE /api/v1/me", s.handleDeleteMe)
	s.mux.HandleFunc("GET /api/v1/me/overview", s.handleMeOverview)
	s.mux.HandleFunc("GET /api/v1/me/events", s.handleMeEvents)
	s.mux.HandleFunc("GET /api/v1/me/hosts", s.handleMeHosts)
	s.mux.HandleFunc("GET /api/v1/me/accounts", s.handleMeAccounts)
	s.mux.HandleFunc("GET /api/v1/me/observations", s.handleMeObservations)
	s.mux.HandleFunc("GET /api/v1/me/cycles", s.handleMeCycles)
	s.mux.HandleFunc("GET /api/v1/me/assignments", s.handleListAssignments)
	s.mux.HandleFunc("POST /api/v1/me/assignments", s.handleCreateAssignment)
	s.mux.HandleFunc("DELETE /api/v1/me/assignments/{id}", s.handleDeleteAssignment)
	s.mux.HandleFunc("GET /api/v1/me/pools", s.handleListMePools)
	s.mux.HandleFunc("POST /api/v1/me/pools", s.handleJoinPool)
	s.mux.HandleFunc("DELETE /api/v1/me/pools/{pool_id}", s.handleLeavePool)
	s.mux.HandleFunc("GET /api/v1/me/shares", s.handleListMeShares)
	s.mux.HandleFunc("POST /api/v1/me/shares", s.handleCreateShare)
	s.mux.HandleFunc("POST /api/v1/me/shares/{id}/stop", s.handleStopShare)
	s.mux.HandleFunc("DELETE /api/v1/me/shares/{id}", s.handleStopShare)

	// 拼车池只读（全部经由 poolread.Reader）
	s.mux.HandleFunc("GET /api/v1/pools/{id}", s.handlePoolInfo)
	s.mux.HandleFunc("GET /api/v1/pools/{id}/overview", s.handlePoolOverview)
	s.mux.HandleFunc("GET /api/v1/pools/{id}/events", s.handlePoolEvents)
	s.mux.HandleFunc("GET /api/v1/pools/{id}/members", s.handlePoolMembers)
	s.mux.HandleFunc("GET /api/v1/pools/{id}/hosts", s.handlePoolHosts)
	s.mux.HandleFunc("GET /api/v1/pools/{id}/accounts", s.handlePoolAccounts)
	s.mux.HandleFunc("GET /api/v1/pools/{id}/shares", s.handlePoolShares)
	s.mux.HandleFunc("GET /api/v1/pools/{id}/quota-groups", s.handlePoolQuotaGroups)
	s.mux.HandleFunc("GET /api/v1/pools/{id}/cycles", s.handlePoolCycles)

	// 拼车池管理
	s.mux.HandleFunc("POST /api/v1/pools/{id}/admin/session", s.handlePoolAdminCreateSession)
	s.mux.HandleFunc("GET /api/v1/pools/{id}/admin/session", s.handlePoolAdminGetSession)
	s.mux.HandleFunc("DELETE /api/v1/pools/{id}/admin/session", s.handlePoolAdminDeleteSession)
	s.mux.HandleFunc("PATCH /api/v1/pools/{id}/admin", s.handlePoolAdminRename)
	s.mux.HandleFunc("POST /api/v1/pools/{id}/admin/rotate-key", s.handlePoolAdminRotateKey)
	s.mux.HandleFunc("POST /api/v1/pools/{id}/admin/rotate-admin-code", s.handlePoolAdminRotateAdminCode)
	s.mux.HandleFunc("DELETE /api/v1/pools/{id}/admin/members/{user_id}", s.handlePoolAdminRemoveMember)
	s.mux.HandleFunc("POST /api/v1/pools/{id}/admin/quota-groups/merge", s.handlePoolAdminMergeQuotaGroup)
	s.mux.HandleFunc("POST /api/v1/pools/{id}/admin/quota-groups/{group_id}/split", s.handlePoolAdminSplitQuotaGroup)
	s.mux.HandleFunc("DELETE /api/v1/pools/{id}/admin", s.handlePoolAdminDestroy)

	// SSE
	s.mux.HandleFunc("GET /api/v1/stream", s.handleStream)

	// 站点管理
	s.mux.HandleFunc("POST /api/v1/site-admin/session", s.handleSiteAdminLogin)
	s.mux.HandleFunc("GET /api/v1/site-admin/session", s.handleSiteAdminSession)
	s.mux.HandleFunc("DELETE /api/v1/site-admin/session", s.handleSiteAdminLogout)
	s.mux.HandleFunc("GET /api/v1/site-admin/overview", s.handleSiteAdminOverview)
	s.mux.HandleFunc("GET /api/v1/site-admin/settings", s.handleSiteAdminGetSettings)
	s.mux.HandleFunc("PATCH /api/v1/site-admin/settings", s.handleSiteAdminPatchSettings)
	s.mux.HandleFunc("GET /api/v1/site-admin/users", s.handleSiteAdminListUsers)
	s.mux.HandleFunc("POST /api/v1/site-admin/users/{id}/disable", s.handleSiteAdminDisableUser)
	s.mux.HandleFunc("POST /api/v1/site-admin/users/{id}/enable", s.handleSiteAdminEnableUser)
	s.mux.HandleFunc("GET /api/v1/site-admin/pools", s.handleSiteAdminListPools)
	s.mux.HandleFunc("POST /api/v1/site-admin/pools/{id}/disable", s.handleSiteAdminDisablePool)
	s.mux.HandleFunc("POST /api/v1/site-admin/pools/{id}/enable", s.handleSiteAdminEnablePool)
	s.mux.HandleFunc("GET /api/v1/site-admin/prices", s.handleSiteAdminListPrices)
	s.mux.HandleFunc("POST /api/v1/site-admin/prices", s.handleSiteAdminCreatePrice)
	s.mux.HandleFunc("PUT /api/v1/site-admin/prices/{id}", s.handleSiteAdminUpdatePrice)
	s.mux.HandleFunc("DELETE /api/v1/site-admin/prices/{id}", s.handleSiteAdminDeletePrice)

	// 静态下载与内嵌网页 SPA
	s.mux.HandleFunc("GET /download/", s.handleDownload)
	s.mux.HandleFunc("/api/", s.handleAPINotFound)
	s.mux.HandleFunc("/", s.handleSPA)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, protocol.Error{Code: code, Message: msg})
}

func writeRateLimited(w http.ResponseWriter, retry time.Duration, msg string) {
	secs := int(retry.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeError(w, http.StatusTooManyRequests, "rate_limited", msg)
}

func decodeJSON(r *http.Request, dst any, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBytes))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func (s *Server) clientIP(r *http.Request) string {
	return ClientIP(r, s.cfgMgr.Current().TrustedProxies)
}

func (s *Server) checkOrigin(w http.ResponseWriter, r *http.Request, requireOrigin bool) bool {
	if !CheckOrigin(r, s.cfgMgr.Current().TrustedProxies, requireOrigin) {
		writeError(w, http.StatusForbidden, "invalid_origin", "请求来源 Origin 校验失败")
		return false
	}
	return true
}

func (s *Server) createSession(ctx context.Context, kind, subjectID string, ttl time.Duration) (string, error) {
	token, err := generateSessionToken()
	if err != nil {
		return "", err
	}
	now := s.now().UnixMilli()
	exp := now + ttl.Milliseconds()
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO sessions (token_hash, kind, subject_id, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?)
	`, HashSecret(token), kind, subjectID, now, exp)
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s *Server) lookupSession(ctx context.Context, r *http.Request, cookieName string) (kind, subjectID, tokenHash string, ok bool) {
	c, err := r.Cookie(cookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return "", "", "", false
	}
	th := HashSecret(c.Value)
	now := s.now().UnixMilli()
	err = s.readDB.QueryRowContext(ctx, `
		SELECT kind, subject_id FROM sessions
		WHERE token_hash = ? AND expires_at > ?
	`, th, now).Scan(&kind, &subjectID)
	if err != nil {
		return "", "", "", false
	}
	return kind, subjectID, th, true
}

func parseBearer(r *http.Request) (string, bool) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
		return "", false
	}
	tok := strings.TrimSpace(auth[7:])
	return tok, tok != ""
}

// authUserByBearer 用于 ingest、reconcile 及 CLI 访问个人接口。
// 误用拼车 KEY 时返回 401 pool_key_not_allowed 并明确提示。
func (s *Server) authUserByBearer(w http.ResponseWriter, r *http.Request) (string, bool) {
	ip := s.clientIP(r)
	if allowed, retry := s.limiter.AllowAuth(ip); !allowed {
		writeRateLimited(w, retry, "鉴权失败次数过多，请稍后重试")
		return "", false
	}
	rawKey, ok := parseBearer(r)
	if !ok {
		s.limiter.RecordAuthFailure(ip)
		writeError(w, http.StatusUnauthorized, "unauthorized", "缺少 Bearer 个人 KEY")
		return "", false
	}
	norm, err := model.NormalizeKey(rawKey)
	if err != nil {
		s.limiter.RecordAuthFailure(ip)
		writeError(w, http.StatusUnauthorized, "unauthorized", "个人 KEY 无效")
		return "", false
	}
	kh := HashSecret(norm)
	var userID string
	var disabledAt sql.NullInt64
	err = s.readDB.QueryRowContext(r.Context(), `
		SELECT id, disabled_at FROM users WHERE key_hash = ?
	`, kh).Scan(&userID, &disabledAt)
	if err == nil {
		if disabledAt.Valid {
			writeError(w, http.StatusForbidden, "disabled", "该个人空间已被站点管理员停用")
			return "", false
		}
		return userID, true
	}
	if !errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "internal_error", "鉴权查询失败")
		return "", false
	}

	// 检查是否误用了拼车 KEY。
	var poolID string
	if perr := s.readDB.QueryRowContext(r.Context(), `SELECT id FROM pools WHERE key_hash = ?`, kh).Scan(&poolID); perr == nil {
		s.limiter.RecordAuthFailure(ip)
		writeError(w, http.StatusUnauthorized, "pool_key_not_allowed", "不能使用拼车 KEY 上报，请改用个人 KEY")
		return "", false
	}

	s.limiter.RecordAuthFailure(ip)
	writeError(w, http.StatusUnauthorized, "unauthorized", "个人 KEY 无效")
	return "", false
}

// authPersonal 验证个人空间访问权限（支持 Cookie 会话或 Bearer 个人 KEY），并按规则校验写操作 Origin。
func (s *Server) authPersonal(w http.ResponseWriter, r *http.Request) (userID string, viaCookie bool, ok bool) {
	if _, hasBearer := parseBearer(r); hasBearer {
		if !s.checkOrigin(w, r, false) {
			return "", false, false
		}
		uid, valid := s.authUserByBearer(w, r)
		return uid, false, valid
	}
	if !s.checkOrigin(w, r, true) {
		return "", false, false
	}
	kind, subjectID, _, found := s.lookupSession(r.Context(), r, cookieSession)
	if !found || kind != "user" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "需要个人空间会话")
		return "", false, false
	}
	var disabledAt sql.NullInt64
	err := s.readDB.QueryRowContext(r.Context(), `SELECT disabled_at FROM users WHERE id = ?`, subjectID).Scan(&disabledAt)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusUnauthorized, "unauthorized", "个人空间不存在或已销毁")
		return "", false, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询空间状态失败")
		return "", false, false
	}
	if disabledAt.Valid {
		writeError(w, http.StatusForbidden, "disabled", "该个人空间已被站点管理员停用")
		return "", false, false
	}
	return subjectID, true, true
}

// authPoolRead 验证对指定拼车池的只读权限：该池的拼车会话，或已加入该池的活跃成员个人会话/Bearer。
func (s *Server) authPoolRead(w http.ResponseWriter, r *http.Request, poolID string) bool {
	// 先检查池本身是否存在且未停用。
	var poolDisabled sql.NullInt64
	err := s.readDB.QueryRowContext(r.Context(), `SELECT disabled_at FROM pools WHERE id = ?`, poolID).Scan(&poolDisabled)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "拼车池不存在")
		return false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池失败")
		return false
	}
	if poolDisabled.Valid {
		writeError(w, http.StatusForbidden, "disabled", "该拼车池已被站点管理员停用")
		return false
	}

	// 支持 Bearer 个人 KEY（必须是活跃成员）。
	if _, hasBearer := parseBearer(r); hasBearer {
		uid, valid := s.authUserByBearer(w, r)
		if !valid {
			return false
		}
		return s.requireActivePoolMember(w, r, poolID, uid)
	}

	kind, subjectID, _, found := s.lookupSession(r.Context(), r, cookieSession)
	if !found {
		writeError(w, http.StatusUnauthorized, "unauthorized", "需要拼车会话或已加入该池的个人会话")
		return false
	}
	if kind == "pool" {
		if subjectID != poolID {
			writeError(w, http.StatusForbidden, "forbidden", "当前拼车会话无权访问该拼车池")
			return false
		}
		return true
	}
	if kind == "user" {
		var userDisabled sql.NullInt64
		if err := s.readDB.QueryRowContext(r.Context(), `SELECT disabled_at FROM users WHERE id = ?`, subjectID).Scan(&userDisabled); err != nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "个人会话无效")
			return false
		}
		if userDisabled.Valid {
			writeError(w, http.StatusForbidden, "disabled", "该个人空间已被站点管理员停用")
			return false
		}
		return s.requireActivePoolMember(w, r, poolID, subjectID)
	}
	writeError(w, http.StatusUnauthorized, "unauthorized", "无效会话类型")
	return false
}

func (s *Server) requireActivePoolMember(w http.ResponseWriter, r *http.Request, poolID, userID string) bool {
	var exists int
	err := s.readDB.QueryRowContext(r.Context(), `
		SELECT 1 FROM pool_members WHERE pool_id = ? AND user_id = ? AND left_at IS NULL
	`, poolID, userID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusForbidden, "forbidden", "尚未加入该拼车池")
		return false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "校验池成员资格失败")
		return false
	}
	return true
}

// authPoolAdmin 验证拼车池管理码（Header X-Pool-Admin-Code 或绑定该池的 Cookie）。
func (s *Server) authPoolAdmin(w http.ResponseWriter, r *http.Request, poolID string) (viaCookie bool, ok bool) {
	if code := strings.TrimSpace(r.Header.Get("X-Pool-Admin-Code")); code != "" {
		if !s.checkOrigin(w, r, false) {
			return false, false
		}
		ip := s.clientIP(r)
		if allowed, retry := s.limiter.AllowAuth(ip); !allowed {
			writeRateLimited(w, retry, "鉴权失败次数过多，请稍后重试")
			return false, false
		}
		var adminHash string
		var disabledAt sql.NullInt64
		err := s.db.QueryRowContext(r.Context(), `SELECT admin_hash, disabled_at FROM pools WHERE id = ?`, poolID).Scan(&adminHash, &disabledAt)
		if errors.Is(err, sql.ErrNoRows) {
			s.limiter.RecordAuthFailure(ip)
			writeError(w, http.StatusNotFound, "not_found", "拼车池不存在")
			return false, false
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "校验管理码失败")
			return false, false
		}
		if disabledAt.Valid {
			writeError(w, http.StatusForbidden, "disabled", "该拼车池已被站点管理员停用")
			return false, false
		}
		norm, normErr := normalizeAdminCode(code)
		if normErr != nil || HashSecret(norm) != adminHash {
			s.limiter.RecordAuthFailure(ip)
			writeError(w, http.StatusForbidden, "forbidden", "池管理码错误")
			return false, false
		}
		return false, true
	}

	if !s.checkOrigin(w, r, true) {
		return false, false
	}
	kind, subjectID, _, found := s.lookupSession(r.Context(), r, cookiePoolAdmin)
	if !found || kind != "pool_admin" || subjectID != poolID {
		writeError(w, http.StatusForbidden, "forbidden", "需要该拼车池的管理权限")
		return false, false
	}
	var disabledAt sql.NullInt64
	err := s.db.QueryRowContext(r.Context(), `SELECT disabled_at FROM pools WHERE id = ?`, poolID).Scan(&disabledAt)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not_found", "拼车池不存在")
		return false, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "查询拼车池失败")
		return false, false
	}
	if disabledAt.Valid {
		writeError(w, http.StatusForbidden, "disabled", "该拼车池已被站点管理员停用")
		return false, false
	}
	return true, true
}

// authSiteAdmin 验证站点管理员会话 Cookie，并校验写操作 Origin。
func (s *Server) authSiteAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !s.checkOrigin(w, r, true) {
		return false
	}
	kind, _, _, found := s.lookupSession(r.Context(), r, cookieSiteAdmin)
	if !found || kind != "site_admin" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "需要站点管理员会话")
		return false
	}
	return true
}

func (s *Server) loadSitePrices(ctx context.Context) ([]PriceRule, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, model_pattern, provider, effective_from,
			input_per_mtok, cache_read_per_mtok, cache_write_5m_per_mtok, cache_write_1h_per_mtok, output_per_mtok,
			long_context_threshold, long_input_per_mtok, long_cache_read_per_mtok,
			long_cache_write_5m_per_mtok, long_cache_write_1h_per_mtok, long_output_per_mtok,
			source_url, note, scope, updated_at
		FROM prices
		WHERE scope = 'site'
		ORDER BY model_pattern ASC, effective_from DESC, id DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PriceRule, 0)
	for rows.Next() {
		var p PriceRule
		if err := rows.Scan(
			&p.ID, &p.ModelPattern, &p.Provider, &p.EffectiveFrom,
			&p.InputPerMTok, &p.CacheReadPerMTok, &p.CacheWrite5mPerMTok, &p.CacheWrite1hPerMTok, &p.OutputPerMTok,
			&p.LongContextThreshold, &p.LongInputPerMTok, &p.LongCacheReadPerMTok,
			&p.LongCacheW5mPerMTok, &p.LongCacheW1hPerMTok, &p.LongOutputPerMTok,
			&p.SourceURL, &p.Note, &p.Scope, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func isValidClient(c model.Client) bool {
	switch c {
	case model.ClientAntigravityCLI, model.ClientAntigravityApp, model.ClientCodex, model.ClientClaudeCode:
		return true
	}
	return false
}

func isValidProvider(p model.Provider) bool {
	switch p {
	case model.ProviderGoogle, model.ProviderOpenAI, model.ProviderAnthropic:
		return true
	}
	return false
}

func isValidAccountKind(k model.AccountKind) bool {
	return k == model.AccountLogin || k == model.AccountAPI
}

func isValidConfidence(c model.Confidence) bool {
	switch c {
	case model.ConfidenceUnknown, model.ConfidenceManual, model.ConfidenceInferred, model.ConfidenceExact:
		return true
	}
	return false
}

func parseInt64Query(r *http.Request, key string) int64 {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	if v == "" {
		return 0
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func parseIntQuery(r *http.Request, key string) int {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0
	}
	return n
}

func effectiveTS(ts, clockOffset int64) int64 {
	if poolread.ClockSkewWarning(clockOffset) {
		return ts - clockOffset
	}
	return ts
}
