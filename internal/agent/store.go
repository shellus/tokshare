// Package agent 实现客户端本地状态库、10 秒扫描循环、账号归属调度、多目标上报、历史补录、对账与解析更正。
package agent

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"tokshare/internal/attribution"
	"tokshare/internal/collect"
	"tokshare/internal/model"
	"tokshare/internal/protocol"
	"tokshare/internal/sqlitedb"
)

var migrations = []string{
	`
CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE accounts (
    key       TEXT PRIMARY KEY,
    provider  TEXT NOT NULL,
    kind      TEXT NOT NULL,
    label     TEXT NOT NULL,
    plan_tier TEXT NOT NULL DEFAULT ''
);

CREATE TABLE events (
    event_id       TEXT PRIMARY KEY,
    ts             INTEGER NOT NULL,
    utc_day        TEXT NOT NULL,
    client         TEXT NOT NULL,
    client_version TEXT NOT NULL DEFAULT '',
    parser_version INTEGER NOT NULL,
    clock_offset   INTEGER NOT NULL DEFAULT 0,
    deleted        INTEGER NOT NULL DEFAULT 0,
    account_ref    TEXT NOT NULL DEFAULT '',
    confidence     TEXT NOT NULL DEFAULT 'unknown',
    model          TEXT NOT NULL DEFAULT '',
    model_inferred INTEGER NOT NULL DEFAULT 0,
    session_hash   TEXT NOT NULL DEFAULT '',
    raw_session_id TEXT NOT NULL DEFAULT '',
    session_start  INTEGER NOT NULL DEFAULT 0,
    source_path    TEXT NOT NULL DEFAULT '',
    input          INTEGER NOT NULL DEFAULT 0,
    cache_read     INTEGER NOT NULL DEFAULT 0,
    cache_write_5m INTEGER NOT NULL DEFAULT 0,
    cache_write_1h INTEGER NOT NULL DEFAULT 0,
    output         INTEGER NOT NULL DEFAULT 0,
    reasoning      INTEGER NOT NULL DEFAULT 0,
    rev            INTEGER NOT NULL DEFAULT 1,
    corrected      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_events_ts ON events(ts DESC, event_id ASC);
CREATE INDEX idx_events_day_client ON events(utc_day, client);
CREATE INDEX idx_events_client_source ON events(client, source_path);
CREATE INDEX idx_events_client_conf ON events(client, confidence);

CREATE TABLE observations (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    obs_key        TEXT NOT NULL UNIQUE,
    account_ref    TEXT NOT NULL DEFAULT '',
    quota_pool     TEXT NOT NULL,
    used_fraction  REAL NOT NULL,
    reset_at       INTEGER NOT NULL,
    window_min     INTEGER NOT NULL DEFAULT 0,
    observed_at    INTEGER NOT NULL,
    clock_offset   INTEGER NOT NULL DEFAULT 0,
    client         TEXT NOT NULL,
    disabled       INTEGER NOT NULL DEFAULT 0,
    plan_tier      TEXT NOT NULL DEFAULT '',
    raw_session_id TEXT NOT NULL DEFAULT '',
    session_start  INTEGER NOT NULL DEFAULT 0,
    rev            INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX idx_obs_observed_at ON observations(observed_at DESC, id ASC);
CREATE INDEX idx_obs_unknown ON observations(client, account_ref);

CREATE TABLE cursors (
    client   TEXT NOT NULL,
    path     TEXT NOT NULL,
    size     INTEGER NOT NULL,
    mod_time INTEGER NOT NULL,
    offset   INTEGER NOT NULL,
    state    BLOB,
    PRIMARY KEY (client, path)
);

CREATE TABLE account_timeline (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    client      TEXT NOT NULL,
    at          INTEGER NOT NULL,
    account_key TEXT NOT NULL,
    source      TEXT NOT NULL,
    UNIQUE(client, at, account_key, source)
);
CREATE INDEX idx_timeline_client_at ON account_timeline(client, at ASC);

CREATE TABLE session_accounts (
    client      TEXT NOT NULL,
    session_id  TEXT NOT NULL,
    at          INTEGER NOT NULL,
    account_key TEXT NOT NULL,
    PRIMARY KEY (client, session_id, at, account_key)
);

CREATE TABLE manual_rules (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    client      TEXT NOT NULL,
    from_ts     INTEGER NOT NULL,
    to_ts       INTEGER NOT NULL,
    account_key TEXT NOT NULL
);
CREATE INDEX idx_manual_client ON manual_rules(client);

CREATE TABLE parse_errors (
    client TEXT PRIMARY KEY,
    count  INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE target_state (
    target_id            TEXT PRIMARY KEY,
    server               TEXT NOT NULL,
    last_success_at      INTEGER NOT NULL DEFAULT 0,
    last_error           TEXT NOT NULL DEFAULT '',
    last_error_at        INTEGER NOT NULL DEFAULT 0,
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    next_retry_at        INTEGER NOT NULL DEFAULT 0,
    last_reconcile_at    INTEGER NOT NULL DEFAULT 0,
    backfilling          INTEGER NOT NULL DEFAULT 0,
    rejected_count       INTEGER NOT NULL DEFAULT 0,
    clock_offset_ms      INTEGER NOT NULL DEFAULT 0,
    latest_version       TEXT NOT NULL DEFAULT ''
);

CREATE TABLE target_event_acks (
    target_id     TEXT NOT NULL,
    event_id      TEXT NOT NULL,
    acked_rev     INTEGER NOT NULL,
    rejected      INTEGER NOT NULL DEFAULT 0,
    reject_reason TEXT NOT NULL DEFAULT '',
    acked_at      INTEGER NOT NULL,
    PRIMARY KEY (target_id, event_id)
);
CREATE INDEX idx_target_event_acks_target_rej ON target_event_acks(target_id, rejected);

CREATE TABLE target_obs_acks (
    target_id     TEXT NOT NULL,
    obs_id        INTEGER NOT NULL,
    acked_rev     INTEGER NOT NULL,
    rejected      INTEGER NOT NULL DEFAULT 0,
    reject_reason TEXT NOT NULL DEFAULT '',
    acked_at      INTEGER NOT NULL,
    PRIMARY KEY (target_id, obs_id)
);
`,
}

// TargetID 为目标生成稳定的本地键（规范化服务器地址 + KEY 哈希前 16 位）。
// 切换个人 KEY 时自然开启独立确认状态，避免漏补或跨空间混淆。
func TargetID(server, key string) string {
	norm := strings.TrimRight(strings.TrimSpace(server), "/")
	sum := sha256.Sum256([]byte(key))
	return norm + "|" + hex.EncodeToString(sum[:])[:16]
}

// Store 封装本地 SQLite 状态库。
type Store struct {
	db      *sql.DB
	path    string
	Rebuilt bool // 打开时若因库损坏而重建则为 true
}

// OpenStore 以读写模式打开并迁移本地状态库。
// 若检测到数据库损坏，自动删除损坏文件并重建空库（Rebuilt=true），以便触发全量重扫。
// 若数据库版本高于当前程序支持的版本，直接返回错误而不重建。
func OpenStore(dbPath, backupPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, err
	}
	db, err := openAndMigrate(dbPath, backupPath)
	if err == nil {
		return &Store{db: db, path: dbPath}, nil
	}
	if !isCorruptError(err) {
		return nil, err
	}

	// 数据库损坏：清理损坏文件及 WAL/SHM 后重建。
	_ = os.Remove(dbPath)
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	db, err = openAndMigrate(dbPath, backupPath)
	if err != nil {
		return nil, fmt.Errorf("重建状态库失败: %w", err)
	}
	return &Store{db: db, path: dbPath, Rebuilt: true}, nil
}

// OpenStoreReadOnly 以只读方式打开状态库，供 status / doctor 使用。
func OpenStoreReadOnly(dbPath string) (*Store, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return nil, err
	}
	db, err := sqlitedb.OpenReadOnly(dbPath)
	if err != nil {
		return nil, err
	}
	return &Store{db: db, path: dbPath}, nil
}

func openAndMigrate(dbPath, backupPath string) (*sql.DB, error) {
	db, err := sqlitedb.Open(dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	var check string
	if err := db.QueryRow("PRAGMA quick_check").Scan(&check); err != nil {
		db.Close()
		return nil, fmt.Errorf("quick_check: %w", err)
	}
	if check != "ok" {
		db.Close()
		return nil, fmt.Errorf("quick_check malformed: %s", check)
	}
	if err := sqlitedb.Migrate(db, migrations, backupPath); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func isCorruptError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "高于程序支持") {
		return false
	}
	for _, kw := range []string{
		"not a database",
		"malformed",
		"corrupt",
		"quick_check",
		"sqlite_corrupt",
		"sqlite_notadb",
		"file is encrypted",
		"disk image",
	} {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// QuickCheck 返回 SQLite PRAGMA quick_check 结果。
func (s *Store) QuickCheck(ctx context.Context) (string, error) {
	var res string
	err := s.db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&res)
	return res, err
}

func (s *Store) GetMeta(ctx context.Context, key string) (string, bool, error) {
	var val string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = ?", key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return val, true, nil
}

func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value,
	)
	return err
}

func (s *Store) GetMetaInt64(ctx context.Context, key string) (int64, bool, error) {
	v, ok, err := s.GetMeta(ctx, key)
	if err != nil || !ok {
		return 0, ok, err
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return n, true, err
}

func (s *Store) SetMetaInt64(ctx context.Context, key string, val int64) error {
	return s.SetMeta(ctx, key, strconv.FormatInt(val, 10))
}

// EnsureInstalledAt 在首次初始化时写入 installed_at，已有则返回旧值。
func (s *Store) EnsureInstalledAt(ctx context.Context, nowMS int64) (int64, error) {
	if v, ok, err := s.GetMetaInt64(ctx, "installed_at"); err != nil {
		return 0, err
	} else if ok && v > 0 {
		return v, nil
	}
	if err := s.SetMetaInt64(ctx, "installed_at", nowMS); err != nil {
		return 0, err
	}
	return nowMS, nil
}

func (s *Store) UpsertAccount(ctx context.Context, a model.Account) error {
	if a.Key == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO accounts(key, provider, kind, label, plan_tier) VALUES(?, ?, ?, ?, ?)
ON CONFLICT(key) DO UPDATE SET
    provider  = CASE WHEN excluded.provider  != '' THEN excluded.provider  ELSE accounts.provider  END,
    kind      = CASE WHEN excluded.kind      != '' THEN excluded.kind      ELSE accounts.kind      END,
    label     = CASE WHEN excluded.label     != '' THEN excluded.label     ELSE accounts.label     END,
    plan_tier = CASE WHEN excluded.plan_tier != '' THEN excluded.plan_tier ELSE accounts.plan_tier END
`, a.Key, string(a.Provider), string(a.Kind), a.Label, a.PlanTier)
	return err
}

func upsertAccountTx(ctx context.Context, tx *sql.Tx, a model.Account) error {
	if a.Key == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
INSERT INTO accounts(key, provider, kind, label, plan_tier) VALUES(?, ?, ?, ?, ?)
ON CONFLICT(key) DO UPDATE SET
    provider  = CASE WHEN excluded.provider  != '' THEN excluded.provider  ELSE accounts.provider  END,
    kind      = CASE WHEN excluded.kind      != '' THEN excluded.kind      ELSE accounts.kind      END,
    label     = CASE WHEN excluded.label     != '' THEN excluded.label     ELSE accounts.label     END,
    plan_tier = CASE WHEN excluded.plan_tier != '' THEN excluded.plan_tier ELSE accounts.plan_tier END
`, a.Key, string(a.Provider), string(a.Kind), a.Label, a.PlanTier)
	return err
}

func (s *Store) GetCursor(ctx context.Context, client model.Client, path string) (collect.Cursor, bool, error) {
	var cur collect.Cursor
	cur.Path = path
	err := s.db.QueryRowContext(ctx,
		`SELECT size, mod_time, offset, state FROM cursors WHERE client = ? AND path = ?`,
		string(client), path,
	).Scan(&cur.Size, &cur.ModTime, &cur.Offset, &cur.State)
	if errors.Is(err, sql.ErrNoRows) {
		return collect.Cursor{Path: path}, false, nil
	}
	if err != nil {
		return collect.Cursor{}, false, err
	}
	return cur, true, nil
}

// AppendTimelineEntries 写入新时间线条目（去重），返回实际新增条数。
func (s *Store) AppendTimelineEntries(ctx context.Context, entries []attribution.TimelineEntry) (int, error) {
	if len(entries) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	added := 0
	for _, e := range entries {
		res, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO account_timeline(client, at, account_key, source) VALUES(?, ?, ?, ?)`,
			string(e.Client), e.At, e.AccountKey, string(e.Source),
		)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		added += int(n)
	}
	return added, tx.Commit()
}

// LastPollAccount 返回客户端最近一次非 gap/plugin 时间线记录的账号（用于 AccountSource 轮询停机对比）。
// 排除 SourcePlugin，避免 AppAccountSource 占位实现返回 nil 时误把插件写入的账号覆盖为登出。
func (s *Store) LastPollAccount(ctx context.Context, client model.Client) (key string, ok bool, err error) {
	err = s.db.QueryRowContext(ctx, `
SELECT account_key FROM account_timeline
WHERE client = ? AND source NOT IN (?, ?)
ORDER BY at DESC, id DESC LIMIT 1`,
		string(client), string(attribution.SourceGap), string(attribution.SourcePlugin),
	).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return key, true, nil
}

// AddManualRule 记录一条本机 manual 规则（幂等去重，例如安装时“最近 7 天是否一直用当前账号”确认）。
func (s *Store) AddManualRule(ctx context.Context, rule attribution.ManualRule) error {
	_, err := s.AddManualRuleIfAbsent(ctx, rule)
	return err
}

// AddManualRuleIfAbsent 仅在不存在完全相同的 (client, from_ts, to_ts, account_key) 时写入，返回是否新增。
func (s *Store) AddManualRuleIfAbsent(ctx context.Context, rule attribution.ManualRule) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM manual_rules WHERE client = ? AND from_ts = ? AND to_ts = ? AND account_key = ? LIMIT 1`,
		string(rule.Client), rule.FromTS, rule.ToTS, rule.AccountKey,
	).Scan(&exists)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO manual_rules(client, from_ts, to_ts, account_key) VALUES(?, ?, ?, ?)`,
		string(rule.Client), rule.FromTS, rule.ToTS, rule.AccountKey,
	)
	return err == nil, err
}

// LoadAttributionState 加载当前归属解析所需的完整快照。
func (s *Store) LoadAttributionState(ctx context.Context, followsSwitch map[model.Client]bool) (attribution.State, error) {
	installedAt, _, err := s.GetMetaInt64(ctx, "installed_at")
	if err != nil {
		return attribution.State{}, err
	}
	st := attribution.State{
		InstalledAt:              installedAt,
		FollowsSwitch:            followsSwitch,
		ExtraPostInstallAccounts: make(map[model.Client][]string),
	}

	// session_accounts
	rows, err := s.db.QueryContext(ctx, `SELECT client, session_id, at, account_key FROM session_accounts ORDER BY at ASC`)
	if err != nil {
		return attribution.State{}, err
	}
	for rows.Next() {
		var clientStr, sid, key string
		var at int64
		if err := rows.Scan(&clientStr, &sid, &at, &key); err != nil {
			rows.Close()
			return attribution.State{}, err
		}
		st.SessionAccounts = append(st.SessionAccounts, collect.SessionAccount{
			Client:    model.Client(clientStr),
			SessionID: sid,
			At:        at,
			Account:   model.Account{Key: key},
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return attribution.State{}, err
	}

	// account_timeline
	rows, err = s.db.QueryContext(ctx, `SELECT client, at, account_key, source FROM account_timeline ORDER BY at ASC, id ASC`)
	if err != nil {
		return attribution.State{}, err
	}
	for rows.Next() {
		var clientStr, key, src string
		var at int64
		if err := rows.Scan(&clientStr, &at, &key, &src); err != nil {
			rows.Close()
			return attribution.State{}, err
		}
		st.Timeline = append(st.Timeline, attribution.TimelineEntry{
			Client:     model.Client(clientStr),
			At:         at,
			AccountKey: key,
			Source:     attribution.TimelineSource(src),
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return attribution.State{}, err
	}

	// manual_rules
	rows, err = s.db.QueryContext(ctx, `SELECT client, from_ts, to_ts, account_key FROM manual_rules ORDER BY id ASC`)
	if err != nil {
		return attribution.State{}, err
	}
	for rows.Next() {
		var clientStr, key string
		var fromTS, toTS int64
		if err := rows.Scan(&clientStr, &fromTS, &toTS, &key); err != nil {
			rows.Close()
			return attribution.State{}, err
		}
		st.ManualRules = append(st.ManualRules, attribution.ManualRule{
			Client:     model.Client(clientStr),
			FromTS:     fromTS,
			ToTS:       toTS,
			AccountKey: key,
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return attribution.State{}, err
	}

	// 安装后通过 AccountHint 等方式出现在事件中的明确账号，也要计入规则 4 的“安装后见过的账号集合”。
	if installedAt > 0 {
		rows, err = s.db.QueryContext(ctx, `
SELECT DISTINCT client, account_ref FROM events
WHERE ts >= ? AND account_ref != '' AND confidence = ? AND deleted = 0`,
			installedAt, string(model.ConfidenceExact),
		)
		if err != nil {
			return attribution.State{}, err
		}
		for rows.Next() {
			var c, key string
			if err := rows.Scan(&c, &key); err != nil {
				rows.Close()
				return attribution.State{}, err
			}
			st.ExtraPostInstallAccounts[model.Client(c)] = append(st.ExtraPostInstallAccounts[model.Client(c)], key)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return attribution.State{}, err
		}
	}

	return st, nil
}

// BatchResult 记录单次 Batch 事务写入的统计结果。
type BatchResult struct {
	EventsUpserted  int
	EventsCorrected int
	ObsInserted     int
	SessionsAdded   int
	TimelineAdded   int
}

// ApplyBatch 在单个事务内写入事件、观测、会话账号证据、客户端级账号观测、解析失败数并推进游标。
func (s *Store) ApplyBatch(
	ctx context.Context,
	client model.Client,
	batch collect.Batch,
	resolver *attribution.Resolver,
	clockOffset int64,
	followsSwitch map[model.Client]bool,
	downtimeThresholdMS int64,
) (BatchResult, error) {
	var res BatchResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()

	// 1. 先保存本批携带的账号定义、会话账号证据与客户端级账号观测（如 App 插件轮询）。
	for _, sa := range batch.Sessions {
		if err := upsertAccountTx(ctx, tx, sa.Account); err != nil {
			return res, err
		}
		if sa.SessionID != "" && sa.Account.Key != "" {
			r, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO session_accounts(client, session_id, at, account_key) VALUES(?, ?, ?, ?)`,
				string(sa.Client), sa.SessionID, sa.At, sa.Account.Key,
			)
			if err != nil {
				return res, err
			}
			n, _ := r.RowsAffected()
			res.SessionsAdded += int(n)
		}
	}
	if len(batch.Accounts) > 0 {
		added, err := applyClientAccountsTx(ctx, tx, client, batch.Accounts, downtimeThresholdMS)
		if err != nil {
			return res, err
		}
		res.TimelineAdded += added
	}
	for _, re := range batch.Events {
		if re.AccountHint != nil {
			if err := upsertAccountTx(ctx, tx, *re.AccountHint); err != nil {
				return res, err
			}
		}
	}
	for _, ro := range batch.Observations {
		if ro.Account != nil {
			if err := upsertAccountTx(ctx, tx, *ro.Account); err != nil {
				return res, err
			}
		}
	}

	// 若本批自带新的 session_accounts 或时间线条目，用临时增量解析器覆盖（无需跳出事务），保证同批事件与观测立即可用。
	activeResolver := resolver
	if (len(batch.Sessions) > 0 || res.TimelineAdded > 0) && resolver != nil {
		st, err := loadAttributionStateTx(ctx, tx, followsSwitch)
		if err != nil {
			return res, err
		}
		activeResolver = attribution.NewResolver(st)
	}

	// 2. 写入或合并事件。
	for _, raw := range batch.Events {
		ev := raw.Event
		if ev.EventID == "" {
			continue
		}
		if ev.Client == "" {
			ev.Client = client
		}
		if ev.Session == "" && raw.SessionID != "" {
			ev.Session = model.SessionHash(raw.SessionID)
		}
		if ev.ClockOffset == 0 {
			ev.ClockOffset = clockOffset
		}
		if activeResolver != nil {
			accKey, conf := activeResolver.ResolveEvent(raw)
			ev.AccountRef = accKey
			ev.Confidence = conf
		} else if ev.Confidence == "" {
			ev.Confidence = model.ConfidenceUnknown
		}

		changed, corrected, err := upsertEventTx(ctx, tx, ev, raw.SessionID, raw.SessionStart, raw.SourcePath)
		if err != nil {
			return res, err
		}
		if changed {
			res.EventsUpserted++
		}
		if corrected {
			res.EventsCorrected++
		}
	}

	// 3. 写入观测。
	for _, raw := range batch.Observations {
		obs := raw.Obs
		if obs.Client == "" {
			obs.Client = client
		}
		if obs.ClockOffset == 0 {
			obs.ClockOffset = clockOffset
		}
		var accKey string
		if activeResolver != nil {
			var dec attribution.ObsDecision
			accKey, dec = activeResolver.ResolveObservation(raw)
			if dec == attribution.ObsDiscard {
				continue
			}
		} else if raw.Account != nil {
			accKey = raw.Account.Key
		}
		obs.AccountRef = accKey

		explicitAcc := ""
		if raw.Account != nil {
			explicitAcc = raw.Account.Key
		}
		obsKey := fmt.Sprintf("%s|%s|%d|%d|%s|%s", obs.Client, obs.QuotaPool, obs.ObservedAt, obs.ResetAt, raw.SessionID, explicitAcc)

		r, err := tx.ExecContext(ctx, `
INSERT INTO observations(
    obs_key, account_ref, quota_pool, used_fraction, reset_at, window_min,
    observed_at, clock_offset, client, disabled, plan_tier, raw_session_id, session_start, rev
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)
ON CONFLICT(obs_key) DO UPDATE SET
    account_ref = CASE WHEN observations.account_ref = '' AND excluded.account_ref != '' THEN excluded.account_ref ELSE observations.account_ref END,
    rev         = CASE WHEN observations.account_ref = '' AND excluded.account_ref != '' THEN observations.rev + 1 ELSE observations.rev END
`,
			obsKey, obs.AccountRef, obs.QuotaPool, obs.UsedFraction, obs.ResetAt, obs.WindowMin,
			obs.ObservedAt, obs.ClockOffset, string(obs.Client), boolToInt(obs.Disabled), obs.PlanTier,
			raw.SessionID, raw.SessionStart,
		)
		if err != nil {
			return res, err
		}
		n, _ := r.RowsAffected()
		res.ObsInserted += int(n)
	}

	// 4. 累计解析失败计数。
	if batch.ParseErrors > 0 {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO parse_errors(client, count) VALUES(?, ?)
ON CONFLICT(client) DO UPDATE SET count = parse_errors.count + excluded.count`,
			string(client), batch.ParseErrors,
		); err != nil {
			return res, err
		}
	}

	// 5. 推进游标（同一事务内）。
	if batch.Cursor.Path != "" {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO cursors(client, path, size, mod_time, offset, state) VALUES(?, ?, ?, ?, ?, ?)
ON CONFLICT(client, path) DO UPDATE SET
    size     = excluded.size,
    mod_time = excluded.mod_time,
    offset   = excluded.offset,
    state    = excluded.state`,
			string(client), batch.Cursor.Path, batch.Cursor.Size, batch.Cursor.ModTime, batch.Cursor.Offset, batch.Cursor.State,
		); err != nil {
			return res, err
		}
	}

	if err := tx.Commit(); err != nil {
		return res, err
	}
	return res, nil
}

// applyClientAccountsTx 将客户端级账号观测（如 App sidecar 插件轮询）按时间顺序写入 account_timeline，
// 并按与 AccountSource 轮询同等的停机间隔规则处理账号切换与未知缺口。
func applyClientAccountsTx(
	ctx context.Context,
	tx *sql.Tx,
	defaultClient model.Client,
	accounts []collect.ClientAccount,
	downtimeThresholdMS int64,
) (int, error) {
	if downtimeThresholdMS <= 0 {
		downtimeThresholdMS = DefaultDowntimeThreshold.Milliseconds()
	}

	sorted := make([]collect.ClientAccount, len(accounts))
	copy(sorted, accounts)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At < sorted[j].At })

	type clientState struct {
		hasPrev       bool
		prevAt        int64
		prevKey       string
		lastObsAt     int64
		origLastObsAt int64
	}
	states := make(map[model.Client]*clientState)

	loadState := func(c model.Client) (*clientState, error) {
		if st, ok := states[c]; ok {
			return st, nil
		}
		st := &clientState{}
		err := tx.QueryRowContext(ctx, `
SELECT at, account_key FROM account_timeline
WHERE client = ? AND source != ?
ORDER BY at DESC, id DESC LIMIT 1`,
			string(c), string(attribution.SourceGap),
		).Scan(&st.prevAt, &st.prevKey)
		if err == nil {
			st.hasPrev = true
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}

		var rawLast string
		err = tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, "last_plugin_account_at:"+string(c)).Scan(&rawLast)
		if err == nil {
			if n, perr := strconv.ParseInt(rawLast, 10, 64); perr == nil {
				st.lastObsAt = n
				st.origLastObsAt = n
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if st.lastObsAt == 0 && st.hasPrev {
			st.lastObsAt = st.prevAt
		}
		states[c] = st
		return st, nil
	}

	added := 0
	for _, ca := range sorted {
		if ca.Account.Key == "" || ca.At <= 0 {
			continue
		}
		c := ca.Client
		if c == "" {
			c = defaultClient
		}
		if c == "" {
			continue
		}
		if err := upsertAccountTx(ctx, tx, ca.Account); err != nil {
			return added, err
		}
		st, err := loadState(c)
		if err != nil {
			return added, err
		}

		if !st.hasPrev || ca.At >= st.prevAt {
			acc := ca.Account
			planned := attribution.PlanPluginUpdate(c, st.lastObsAt, ca.At, downtimeThresholdMS, st.prevKey, st.hasPrev, &acc)
			for _, e := range planned {
				r, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO account_timeline(client, at, account_key, source) VALUES(?, ?, ?, ?)`,
					string(e.Client), e.At, e.AccountKey, string(e.Source),
				)
				if err != nil {
					return added, err
				}
				n, _ := r.RowsAffected()
				added += int(n)
			}
			st.hasPrev = true
			st.prevKey = ca.Account.Key
			st.prevAt = ca.At
			if ca.At > st.lastObsAt {
				st.lastObsAt = ca.At
			}
		} else {
			// 罕见乱序晚到观测：不回退最新状态，仅按原始时刻补充时间线。
			r, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO account_timeline(client, at, account_key, source) VALUES(?, ?, ?, ?)`,
				string(c), ca.At, ca.Account.Key, string(attribution.SourcePlugin),
			)
			if err != nil {
				return added, err
			}
			n, _ := r.RowsAffected()
			added += int(n)
		}
	}

	for c, st := range states {
		if st.lastObsAt > st.origLastObsAt {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
				"last_plugin_account_at:"+string(c), strconv.FormatInt(st.lastObsAt, 10),
			); err != nil {
				return added, err
			}
		}
	}
	return added, nil
}

func loadAttributionStateTx(ctx context.Context, tx *sql.Tx, followsSwitch map[model.Client]bool) (attribution.State, error) {
	var installedAt int64
	var v string
	if err := tx.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = 'installed_at'").Scan(&v); err == nil {
		installedAt, _ = strconv.ParseInt(v, 10, 64)
	}
	st := attribution.State{
		InstalledAt:              installedAt,
		FollowsSwitch:            followsSwitch,
		ExtraPostInstallAccounts: make(map[model.Client][]string),
	}

	rows, err := tx.QueryContext(ctx, `SELECT client, session_id, at, account_key FROM session_accounts ORDER BY at ASC`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var c, sid, key string
		var at int64
		if err := rows.Scan(&c, &sid, &at, &key); err != nil {
			rows.Close()
			return st, err
		}
		st.SessionAccounts = append(st.SessionAccounts, collect.SessionAccount{
			Client: model.Client(c), SessionID: sid, At: at, Account: model.Account{Key: key},
		})
	}
	rows.Close()

	rows, err = tx.QueryContext(ctx, `SELECT client, at, account_key, source FROM account_timeline ORDER BY at ASC, id ASC`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var c, key, src string
		var at int64
		if err := rows.Scan(&c, &at, &key, &src); err != nil {
			rows.Close()
			return st, err
		}
		st.Timeline = append(st.Timeline, attribution.TimelineEntry{
			Client: model.Client(c), At: at, AccountKey: key, Source: attribution.TimelineSource(src),
		})
	}
	rows.Close()

	rows, err = tx.QueryContext(ctx, `SELECT client, from_ts, to_ts, account_key FROM manual_rules ORDER BY id ASC`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var c, key string
		var fromTS, toTS int64
		if err := rows.Scan(&c, &fromTS, &toTS, &key); err != nil {
			rows.Close()
			return st, err
		}
		st.ManualRules = append(st.ManualRules, attribution.ManualRule{
			Client: model.Client(c), FromTS: fromTS, ToTS: toTS, AccountKey: key,
		})
	}
	rows.Close()
	return st, nil
}

// upsertEventTx 按规范合并事件：
// - 不存在：插入（rev=1）
// - parser_version 更高：整条覆盖（保留已有的 clock_offset 与更高可信度归属）；内容变化则 rev+1、corrected=1
// - parser_version 相同：token 按分量取较大值，归属只允许严格提升；有变化则 rev+1
// - parser_version 更低：忽略
func upsertEventTx(ctx context.Context, tx *sql.Tx, ev model.Event, rawSessionID string, sessionStart int64, sourcePath string) (changed bool, corrected bool, err error) {
	var (
		oldTS         int64
		oldClientVer  string
		oldParserVer  int
		oldClockOff   int64
		oldDeleted    int
		oldAccRef     string
		oldConfStr    string
		oldModel      string
		oldModelInf   int
		oldSession    string
		oldRawSID     string
		oldSessStart  int64
		oldSourcePath string
		oldTok        model.Tokens
		oldRev        int64
		oldCorrected  int
	)
	err = tx.QueryRowContext(ctx, `
SELECT ts, client_version, parser_version, clock_offset, deleted,
       account_ref, confidence, model, model_inferred, session_hash,
       raw_session_id, session_start, source_path,
       input, cache_read, cache_write_5m, cache_write_1h, output, reasoning,
       rev, corrected
FROM events WHERE event_id = ?`, ev.EventID).Scan(
		&oldTS, &oldClientVer, &oldParserVer, &oldClockOff, &oldDeleted,
		&oldAccRef, &oldConfStr, &oldModel, &oldModelInf, &oldSession,
		&oldRawSID, &oldSessStart, &oldSourcePath,
		&oldTok.Input, &oldTok.CacheRead, &oldTok.CacheWrite5m, &oldTok.CacheWrite1h, &oldTok.Output, &oldTok.Reasoning,
		&oldRev, &oldCorrected,
	)
	if errors.Is(err, sql.ErrNoRows) {
		utcDay := utcDayString(ev.TS)
		_, err = tx.ExecContext(ctx, `
INSERT INTO events(
    event_id, ts, utc_day, client, client_version, parser_version, clock_offset, deleted,
    account_ref, confidence, model, model_inferred, session_hash,
    raw_session_id, session_start, source_path,
    input, cache_read, cache_write_5m, cache_write_1h, output, reasoning, rev, corrected
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, 0)`,
			ev.EventID, ev.TS, utcDay, string(ev.Client), ev.ClientVersion, ev.ParserVersion, ev.ClockOffset, boolToInt(ev.Deleted),
			ev.AccountRef, string(ev.Confidence), ev.Model, boolToInt(ev.ModelInferred), ev.Session,
			rawSessionID, sessionStart, sourcePath,
			ev.Input, ev.CacheRead, ev.CacheWrite5m, ev.CacheWrite1h, ev.Output, ev.Reasoning,
		)
		return err == nil, false, err
	}
	if err != nil {
		return false, false, err
	}

	oldConf := model.Confidence(oldConfStr)
	// 更低的 parser_version 忽略。
	if ev.ParserVersion < oldParserVer {
		return false, false, nil
	}

	// 采集时的时钟偏差保留原值（不因补报或重扫改写）。
	clockOff := oldClockOff
	if clockOff == 0 && ev.ClockOffset != 0 {
		clockOff = ev.ClockOffset
	}
	if rawSessionID == "" {
		rawSessionID = oldRawSID
	}
	if sessionStart == 0 {
		sessionStart = oldSessStart
	}
	if sourcePath == "" {
		sourcePath = oldSourcePath
	}

	if ev.ParserVersion > oldParserVer {
		// 版本更高：整条覆盖。归属若旧值更高则保留旧值。
		accRef, conf := ev.AccountRef, ev.Confidence
		if oldAccRef != "" && !attribution.CanUpgrade(oldAccRef, oldConf, accRef, conf) && oldConf.Rank() > conf.Rank() {
			accRef, conf = oldAccRef, oldConf
		}
		if ev.Session == "" {
			ev.Session = oldSession
		}
		dataChanged := ev.TS != oldTS ||
			boolToInt(ev.Deleted) != oldDeleted ||
			accRef != oldAccRef ||
			conf != oldConf ||
			ev.Model != oldModel ||
			boolToInt(ev.ModelInferred) != oldModelInf ||
			ev.Tokens != oldTok

		newRev := oldRev
		newCorrected := oldCorrected
		if dataChanged {
			newRev++
			newCorrected = 1
		}
		_, err = tx.ExecContext(ctx, `
UPDATE events SET
    ts = ?, utc_day = ?, client_version = ?, parser_version = ?, clock_offset = ?, deleted = ?,
    account_ref = ?, confidence = ?, model = ?, model_inferred = ?, session_hash = ?,
    raw_session_id = ?, session_start = ?, source_path = ?,
    input = ?, cache_read = ?, cache_write_5m = ?, cache_write_1h = ?, output = ?, reasoning = ?,
    rev = ?, corrected = ?
WHERE event_id = ?`,
			ev.TS, utcDayString(ev.TS), ev.ClientVersion, ev.ParserVersion, clockOff, boolToInt(ev.Deleted),
			accRef, string(conf), ev.Model, boolToInt(ev.ModelInferred), ev.Session,
			rawSessionID, sessionStart, sourcePath,
			ev.Input, ev.CacheRead, ev.CacheWrite5m, ev.CacheWrite1h, ev.Output, ev.Reasoning,
			newRev, newCorrected, ev.EventID,
		)
		return dataChanged, dataChanged, err
	}

	// parser_version 相同：按 model.Tokens.Max 整条取舍，归属只允许严格提升。
	mergedTok := oldTok.Max(ev.Tokens)
	accRef, conf := oldAccRef, oldConf
	if attribution.CanUpgrade(oldAccRef, oldConf, ev.AccountRef, ev.Confidence) {
		accRef, conf = ev.AccountRef, ev.Confidence
	}
	newModel, newModelInf := oldModel, oldModelInf
	if (oldModel == "" && ev.Model != "") || (oldModelInf == 1 && !ev.ModelInferred && ev.Model != "") {
		newModel = ev.Model
		newModelInf = boolToInt(ev.ModelInferred)
	}
	newTS := oldTS
	if newTS == 0 && ev.TS > 0 {
		newTS = ev.TS
	}
	newSession := oldSession
	if newSession == "" {
		newSession = ev.Session
	}
	newClientVer := oldClientVer
	if newClientVer == "" {
		newClientVer = ev.ClientVersion
	}

	dataChanged := mergedTok != oldTok ||
		accRef != oldAccRef ||
		conf != oldConf ||
		newModel != oldModel ||
		newModelInf != oldModelInf ||
		newTS != oldTS ||
		newSession != oldSession

	if !dataChanged {
		return false, false, nil
	}

	_, err = tx.ExecContext(ctx, `
UPDATE events SET
    ts = ?, utc_day = ?, client_version = ?, clock_offset = ?,
    account_ref = ?, confidence = ?, model = ?, model_inferred = ?, session_hash = ?,
    raw_session_id = ?, session_start = ?, source_path = ?,
    input = ?, cache_read = ?, cache_write_5m = ?, cache_write_1h = ?, output = ?, reasoning = ?,
    rev = rev + 1
WHERE event_id = ?`,
		newTS, utcDayString(newTS), newClientVer, clockOff,
		accRef, string(conf), newModel, newModelInf, newSession,
		rawSessionID, sessionStart, sourcePath,
		mergedTok.Input, mergedTok.CacheRead, mergedTok.CacheWrite5m, mergedTok.CacheWrite1h, mergedTok.Output, mergedTok.Reasoning,
		ev.EventID,
	)
	return err == nil, false, err
}

// MarkMissingEventsDeleted 在 parser_version 升级全量重扫完成后，
// 将仍存在的源文件中不再出现的旧版本事件标为 deleted=1（源文件已不存在的事件不动）。
func (s *Store) MarkMissingEventsDeleted(
	ctx context.Context,
	client model.Client,
	newParserVersion int,
	existingSources map[string]struct{},
	seenEventIDs map[string]struct{},
) (int, error) {
	if len(existingSources) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
SELECT event_id, source_path FROM events
WHERE client = ? AND deleted = 0 AND parser_version < ? AND source_path != ''`,
		string(client), newParserVersion,
	)
	if err != nil {
		return 0, err
	}
	var toDelete []string
	for rows.Next() {
		var eid, sp string
		if err := rows.Scan(&eid, &sp); err != nil {
			rows.Close()
			return 0, err
		}
		if _, srcExists := existingSources[sp]; !srcExists {
			// 源文件已不存在的事件不动。
			continue
		}
		if _, seen := seenEventIDs[eid]; !seen {
			toDelete = append(toDelete, eid)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	for _, eid := range toDelete {
		if _, err := tx.ExecContext(ctx, `
UPDATE events SET deleted = 1, parser_version = ?, rev = rev + 1, corrected = 1
WHERE event_id = ?`, newParserVersion, eid); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(toDelete), nil
}

// ReattributePending 重新评估尚未达到 exact 的本地事件与未知观测，
// 若归属可提升则更新并递增 rev，使各目标自动补发更新。
func (s *Store) ReattributePending(ctx context.Context, client model.Client, resolver *attribution.Resolver) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	type evRow struct {
		id           string
		ts           int64
		accRef       string
		conf         model.Confidence
		rawSessionID string
		sessionStart int64
	}
	rows, err := tx.QueryContext(ctx, `
SELECT event_id, ts, account_ref, confidence, raw_session_id, session_start
FROM events
WHERE client = ? AND deleted = 0 AND confidence != ?`,
		string(client), string(model.ConfidenceExact),
	)
	if err != nil {
		return 0, err
	}
	var candidates []evRow
	for rows.Next() {
		var r evRow
		var confStr string
		if err := rows.Scan(&r.id, &r.ts, &r.accRef, &confStr, &r.rawSessionID, &r.sessionStart); err != nil {
			rows.Close()
			return 0, err
		}
		r.conf = model.Confidence(confStr)
		candidates = append(candidates, r)
	}
	rows.Close()

	updated := 0
	for _, r := range candidates {
		newKey, newConf := resolver.ResolveEvent(collect.RawEvent{
			Event:        model.Event{EventID: r.id, Client: client, TS: r.ts},
			SessionID:    r.rawSessionID,
			SessionStart: r.sessionStart,
		})
		if attribution.CanUpgrade(r.accRef, r.conf, newKey, newConf) {
			if _, err := tx.ExecContext(ctx, `
UPDATE events SET account_ref = ?, confidence = ?, rev = rev + 1
WHERE event_id = ?`, newKey, string(newConf), r.id); err != nil {
				return 0, err
			}
			updated++
		}
	}

	// 同时尝试归属之前暂存的未知配额观测。
	type obsRow struct {
		id           int64
		observedAt   int64
		rawSessionID string
		sessionStart int64
	}
	orows, err := tx.QueryContext(ctx, `
SELECT id, observed_at, raw_session_id, session_start
FROM observations
WHERE client = ? AND account_ref = ''`, string(client))
	if err != nil {
		return 0, err
	}
	var obsCandidates []obsRow
	for orows.Next() {
		var o obsRow
		if err := orows.Scan(&o.id, &o.observedAt, &o.rawSessionID, &o.sessionStart); err != nil {
			orows.Close()
			return 0, err
		}
		obsCandidates = append(obsCandidates, o)
	}
	orows.Close()

	for _, o := range obsCandidates {
		newKey, dec := resolver.ResolveObservation(collect.RawObservation{
			Obs:          model.Observation{Client: client, ObservedAt: o.observedAt},
			SessionID:    o.rawSessionID,
			SessionStart: o.sessionStart,
		})
		switch dec {
		case attribution.ObsResolved:
			if _, err := tx.ExecContext(ctx, `UPDATE observations SET account_ref = ?, rev = rev + 1 WHERE id = ?`, newKey, o.id); err != nil {
				return 0, err
			}
			updated++
		case attribution.ObsDiscard:
			if _, err := tx.ExecContext(ctx, `DELETE FROM observations WHERE id = ?`, o.id); err != nil {
				return 0, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return updated, nil
}

// PendingEvent 表示一条待上报事件及其当前版本号。
type PendingEvent struct {
	Event model.Event
	Rev   int64
}

// PendingObs 表示一条待上报观测及其主键与版本号。
type PendingObs struct {
	ID  int64
	Obs model.Observation
	Rev int64
}

// PendingForTarget 按“实时优先、历史新到旧”（ts DESC）取出待发送到指定目标的事件与观测。
func (s *Store) PendingForTarget(ctx context.Context, targetID string, maxEvents, maxObs int) ([]PendingEvent, []PendingObs, error) {
	var events []PendingEvent
	if maxEvents > 0 {
		rows, err := s.db.QueryContext(ctx, `
SELECT e.event_id, e.ts, e.client, e.client_version, e.parser_version, e.clock_offset, e.deleted,
       e.account_ref, e.confidence, e.model, e.model_inferred, e.session_hash,
       e.input, e.cache_read, e.cache_write_5m, e.cache_write_1h, e.output, e.reasoning, e.rev
FROM events e
LEFT JOIN target_event_acks a ON a.target_id = ? AND a.event_id = e.event_id
WHERE a.event_id IS NULL OR a.acked_rev < e.rev
ORDER BY e.ts DESC, e.event_id ASC
LIMIT ?`, targetID, maxEvents)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var pe PendingEvent
			var clientStr, confStr string
			var delInt, modelInfInt int
			if err := rows.Scan(
				&pe.Event.EventID, &pe.Event.TS, &clientStr, &pe.Event.ClientVersion, &pe.Event.ParserVersion,
				&pe.Event.ClockOffset, &delInt, &pe.Event.AccountRef, &confStr, &pe.Event.Model, &modelInfInt,
				&pe.Event.Session, &pe.Event.Input, &pe.Event.CacheRead, &pe.Event.CacheWrite5m,
				&pe.Event.CacheWrite1h, &pe.Event.Output, &pe.Event.Reasoning, &pe.Rev,
			); err != nil {
				rows.Close()
				return nil, nil, err
			}
			pe.Event.Client = model.Client(clientStr)
			pe.Event.Confidence = model.Confidence(confStr)
			pe.Event.Deleted = delInt != 0
			pe.Event.ModelInferred = modelInfInt != 0
			events = append(events, pe)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}

	var obs []PendingObs
	if maxObs > 0 {
		rows, err := s.db.QueryContext(ctx, `
SELECT o.id, o.account_ref, o.quota_pool, o.used_fraction, o.reset_at, o.window_min,
       o.observed_at, o.clock_offset, o.client, o.disabled, o.plan_tier, o.rev
FROM observations o
LEFT JOIN target_obs_acks a ON a.target_id = ? AND a.obs_id = o.id
WHERE o.account_ref != '' AND (a.obs_id IS NULL OR a.acked_rev < o.rev)
ORDER BY o.observed_at DESC, o.id ASC
LIMIT ?`, targetID, maxObs)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var po PendingObs
			var clientStr string
			var disInt int
			if err := rows.Scan(
				&po.ID, &po.Obs.AccountRef, &po.Obs.QuotaPool, &po.Obs.UsedFraction, &po.Obs.ResetAt,
				&po.Obs.WindowMin, &po.Obs.ObservedAt, &po.Obs.ClockOffset, &clientStr, &disInt, &po.Obs.PlanTier, &po.Rev,
			); err != nil {
				rows.Close()
				return nil, nil, err
			}
			po.Obs.Client = model.Client(clientStr)
			po.Obs.Disabled = disInt != 0
			obs = append(obs, po)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	return events, obs, nil
}

// PendingBreakdownForTarget 分别返回该目标当前未确认的事件数、观测数，以及是否包含安装前历史待补录。
func (s *Store) PendingBreakdownForTarget(ctx context.Context, targetID string) (pendingEvents, pendingObs int64, hasPreInstall bool, err error) {
	if err = s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM events e
LEFT JOIN target_event_acks a ON a.target_id = ? AND a.event_id = e.event_id
WHERE a.event_id IS NULL OR a.acked_rev < e.rev`, targetID).Scan(&pendingEvents); err != nil {
		return 0, 0, false, err
	}
	if err = s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM observations o
LEFT JOIN target_obs_acks a ON a.target_id = ? AND a.obs_id = o.id
WHERE o.account_ref != '' AND (a.obs_id IS NULL OR a.acked_rev < o.rev)`, targetID).Scan(&pendingObs); err != nil {
		return 0, 0, false, err
	}
	installedAt, _, err := s.GetMetaInt64(ctx, "installed_at")
	if err != nil {
		return 0, 0, false, err
	}
	if installedAt > 0 && pendingEvents > 0 {
		var oldCnt int64
		if err = s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM events e
LEFT JOIN target_event_acks a ON a.target_id = ? AND a.event_id = e.event_id
WHERE (a.event_id IS NULL OR a.acked_rev < e.rev) AND e.ts < ?`, targetID, installedAt).Scan(&oldCnt); err != nil {
			return 0, 0, false, err
		}
		hasPreInstall = oldCnt > 0
	}
	return pendingEvents, pendingObs, hasPreInstall, nil
}

// PendingCountForTarget 返回该目标当前未确认的事件与观测总数，以及是否包含安装前历史待补录。
func (s *Store) PendingCountForTarget(ctx context.Context, targetID string) (pending int64, hasPreInstall bool, err error) {
	evCnt, obsCnt, pre, err := s.PendingBreakdownForTarget(ctx, targetID)
	if err != nil {
		return 0, false, err
	}
	return evCnt + obsCnt, pre, nil
}

// LoadAccountsByKeys 按 key 批量加载账号元数据，供 IngestRequest.Accounts 使用。
func (s *Store) LoadAccountsByKeys(ctx context.Context, keys []string) ([]model.Account, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	placeholders := strings.Repeat("?,", len(keys))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT key, provider, kind, label, plan_tier FROM accounts WHERE key IN (`+placeholders+`) ORDER BY key ASC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Account
	for rows.Next() {
		var a model.Account
		var p, k string
		if err := rows.Scan(&a.Key, &p, &k, &a.Label, &a.PlanTier); err != nil {
			return nil, err
		}
		a.Provider = model.Provider(p)
		a.Kind = model.AccountKind(k)
		out = append(out, a)
	}
	return out, rows.Err()
}

// RecordIngestResult 记录一次成功响应（200 OK）的逐条确认、永久拒绝隔离与可重试拒绝保留。
// Retryable=true 的拒绝项不写入 ack 表，保持未确认状态等待后续重试，且不计入 rejected_count。
func (s *Store) RecordIngestResult(
	ctx context.Context,
	targetID, server string,
	sentEvents []PendingEvent,
	sentObs []PendingObs,
	rejected []protocol.Reject,
	nowMS int64,
	clockOffsetMS int64,
	latestVersion string,
	backfilling bool,
) error {
	evReject := make(map[int]string)
	evRetryable := make(map[int]bool)
	obsReject := make(map[int]string)
	obsRetryable := make(map[int]bool)
	for _, r := range rejected {
		switch r.Kind {
		case "event":
			if r.Index >= 0 && r.Index < len(sentEvents) {
				if r.Retryable {
					evRetryable[r.Index] = true
				} else {
					evReject[r.Index] = r.Reason
				}
			}
		case "observation":
			if r.Index >= 0 && r.Index < len(sentObs) {
				if r.Retryable {
					obsRetryable[r.Index] = true
				} else {
					obsReject[r.Index] = r.Reason
				}
			}
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for i, pe := range sentEvents {
		if evRetryable[i] {
			continue
		}
		reason, isRej := evReject[i]
		if _, err := tx.ExecContext(ctx, `
INSERT INTO target_event_acks(target_id, event_id, acked_rev, rejected, reject_reason, acked_at)
VALUES(?, ?, ?, ?, ?, ?)
ON CONFLICT(target_id, event_id) DO UPDATE SET
    acked_rev     = excluded.acked_rev,
    rejected      = excluded.rejected,
    reject_reason = excluded.reject_reason,
    acked_at      = excluded.acked_at`,
			targetID, pe.Event.EventID, pe.Rev, boolToInt(isRej), reason, nowMS,
		); err != nil {
			return err
		}
	}
	for i, po := range sentObs {
		if obsRetryable[i] {
			continue
		}
		reason, isRej := obsReject[i]
		if _, err := tx.ExecContext(ctx, `
INSERT INTO target_obs_acks(target_id, obs_id, acked_rev, rejected, reject_reason, acked_at)
VALUES(?, ?, ?, ?, ?, ?)
ON CONFLICT(target_id, obs_id) DO UPDATE SET
    acked_rev     = excluded.acked_rev,
    rejected      = excluded.rejected,
    reject_reason = excluded.reject_reason,
    acked_at      = excluded.acked_at`,
			targetID, po.ID, po.Rev, boolToInt(isRej), reason, nowMS,
		); err != nil {
			return err
		}
	}

	// 统计该目标当前总被拒数（事件 + 观测）。
	var rejEv, rejObs int64
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM target_event_acks WHERE target_id = ? AND rejected = 1`, targetID).Scan(&rejEv)
	_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM target_obs_acks WHERE target_id = ? AND rejected = 1`, targetID).Scan(&rejObs)

	if _, err := tx.ExecContext(ctx, `
INSERT INTO target_state(
    target_id, server, last_success_at, last_error, last_error_at,
    consecutive_failures, next_retry_at, backfilling, rejected_count, clock_offset_ms, latest_version
) VALUES(?, ?, ?, '', 0, 0, 0, ?, ?, ?, ?)
ON CONFLICT(target_id) DO UPDATE SET
    server               = excluded.server,
    last_success_at      = excluded.last_success_at,
    last_error           = '',
    consecutive_failures = 0,
    next_retry_at        = 0,
    backfilling          = excluded.backfilling,
    rejected_count       = excluded.rejected_count,
    clock_offset_ms      = excluded.clock_offset_ms,
    latest_version       = CASE WHEN excluded.latest_version != '' THEN excluded.latest_version ELSE target_state.latest_version END`,
		targetID, server, nowMS, boolToInt(backfilling), rejEv+rejObs, clockOffsetMS, latestVersion,
	); err != nil {
		return err
	}

	return tx.Commit()
}

// RecordTargetError 记录目标的最近一次上报错误与下次重试时间。
func (s *Store) RecordTargetError(ctx context.Context, targetID, server, errMsg string, nowMS, nextRetryAt int64, failures int) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO target_state(target_id, server, last_error, last_error_at, consecutive_failures, next_retry_at)
VALUES(?, ?, ?, ?, ?, ?)
ON CONFLICT(target_id) DO UPDATE SET
    server               = excluded.server,
    last_error           = excluded.last_error,
    last_error_at        = excluded.last_error_at,
    consecutive_failures = excluded.consecutive_failures,
    next_retry_at        = excluded.next_retry_at`,
		targetID, server, errMsg, nowMS, failures, nextRetryAt,
	)
	return err
}

// RecordTargetReconcile 记录最近一次对账完成时间。
func (s *Store) RecordTargetReconcile(ctx context.Context, targetID, server string, nowMS int64) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO target_state(target_id, server, last_reconcile_at) VALUES(?, ?, ?)
ON CONFLICT(target_id) DO UPDATE SET
    server            = excluded.server,
    last_reconcile_at = excluded.last_reconcile_at`,
		targetID, server, nowMS,
	)
	return err
}

// ReconcileDays 计算该目标已确认（非拒绝、未删除）事件按 UTC 日与客户端的合计。
func (s *Store) ReconcileDays(ctx context.Context, targetID string) ([]protocol.DayTotal, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT e.utc_day, e.client,
       COUNT(*) AS cnt,
       SUM(e.input + e.cache_read + e.cache_write_5m + e.cache_write_1h + e.output) AS toks
FROM events e
INNER JOIN target_event_acks a ON a.target_id = ? AND a.event_id = e.event_id
WHERE e.deleted = 0 AND a.rejected = 0 AND a.acked_rev = e.rev
GROUP BY e.utc_day, e.client
ORDER BY e.utc_day DESC, e.client ASC`, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []protocol.DayTotal
	for rows.Next() {
		var d protocol.DayTotal
		var c string
		if err := rows.Scan(&d.Day, &c, &d.Count, &d.Tokens); err != nil {
			return nil, err
		}
		d.Client = model.Client(c)
		out = append(out, d)
	}
	return out, rows.Err()
}

// ResetAcksForDays 清除指定目标在若干 (day, client) 上的非拒绝事件确认记录，
// 同时清除这些 UTC 日期内的非拒绝配额观测确认记录，确保服务端回滚丢失的观测也能一并重发（服务端按唯一键去重）。
func (s *Store) ResetAcksForDays(ctx context.Context, targetID string, days []protocol.DayClient) (int64, error) {
	if len(days) == 0 {
		return 0, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var total int64
	uniqueDays := make(map[string]struct{}, len(days))
	for _, dc := range days {
		uniqueDays[dc.Day] = struct{}{}
		res, err := tx.ExecContext(ctx, `
DELETE FROM target_event_acks
WHERE target_id = ? AND rejected = 0
  AND event_id IN (SELECT event_id FROM events WHERE utc_day = ? AND client = ?)`,
			targetID, dc.Day, string(dc.Client),
		)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		total += n
	}

	// 同日期的配额观测也重置确认状态，避免服务端从旧备份恢复后历史周期官方已用百分比永久偏低。
	for day := range uniqueDays {
		t, err := time.Parse("2006-01-02", day)
		if err != nil {
			continue
		}
		startMS := t.UTC().UnixMilli()
		endMS := t.UTC().Add(24 * time.Hour).UnixMilli()
		res, err := tx.ExecContext(ctx, `
DELETE FROM target_obs_acks
WHERE target_id = ? AND rejected = 0
  AND obs_id IN (SELECT id FROM observations WHERE observed_at >= ? AND observed_at < ?)`,
			targetID, startMS, endMS,
		)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		total += n
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return total, nil
}

// ParseErrorsMap 返回各客户端累计解析失败数。
func (s *Store) ParseErrorsMap(ctx context.Context) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT client, count FROM parse_errors WHERE count > 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int64)
	for rows.Next() {
		var c string
		var n int64
		if err := rows.Scan(&c, &n); err != nil {
			return nil, err
		}
		out[c] = n
	}
	return out, rows.Err()
}

func utcDayString(tsMS int64) string {
	return time.UnixMilli(tsMS).UTC().Format("2006-01-02")
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
