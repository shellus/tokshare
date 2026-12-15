package server

// migrations 按顺序由 sqlitedb.Migrate 执行；每条迁移在独立事务中完成并递增 user_version。
var migrations = []string{
	`
CREATE TABLE users (
	id TEXT PRIMARY KEY,
	key_hash TEXT NOT NULL UNIQUE,
	name TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	disabled_at INTEGER
);

CREATE TABLE pools (
	id TEXT PRIMARY KEY,
	key_hash TEXT NOT NULL UNIQUE,
	admin_hash TEXT NOT NULL,
	name TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	disabled_at INTEGER
);

CREATE TABLE pool_members (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	pool_id TEXT NOT NULL REFERENCES pools(id) ON DELETE CASCADE,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	nickname TEXT NOT NULL,
	joined_at INTEGER NOT NULL,
	left_at INTEGER,
	UNIQUE(pool_id, user_id),
	UNIQUE(pool_id, nickname)
);
CREATE INDEX idx_pool_members_user ON pool_members(user_id, left_at);

CREATE TABLE accounts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	account_key TEXT NOT NULL,
	provider TEXT NOT NULL,
	kind TEXT NOT NULL,
	label TEXT NOT NULL,
	plan_tier TEXT NOT NULL DEFAULT '',
	first_seen INTEGER NOT NULL,
	last_seen INTEGER NOT NULL,
	UNIQUE(user_id, account_key)
);

CREATE TABLE shares (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	pool_id TEXT NOT NULL REFERENCES pools(id) ON DELETE CASCADE,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	valid_from INTEGER NOT NULL,
	valid_to INTEGER,
	start_resolved INTEGER NOT NULL DEFAULT 1
);
CREATE INDEX idx_shares_pool_lookup ON shares(pool_id, user_id, account_id, valid_from, valid_to);
CREATE INDEX idx_shares_user_pending ON shares(user_id, account_id, start_resolved);

CREATE TABLE hosts (
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL,
	hostname TEXT NOT NULL DEFAULT '',
	os TEXT NOT NULL DEFAULT '',
	arch TEXT NOT NULL DEFAULT '',
	agent_version TEXT NOT NULL DEFAULT '',
	channel TEXT NOT NULL DEFAULT '',
	first_seen INTEGER NOT NULL,
	last_heartbeat INTEGER NOT NULL,
	last_event_at INTEGER NOT NULL DEFAULT 0,
	clock_offset INTEGER NOT NULL DEFAULT 0,
	rejected_count INTEGER NOT NULL DEFAULT 0,
	corrected_count INTEGER NOT NULL DEFAULT 0,
	update_status TEXT NOT NULL DEFAULT '',
	parse_errors_json TEXT NOT NULL DEFAULT '{}',
	pending INTEGER NOT NULL DEFAULT 0,
	backfilling INTEGER NOT NULL DEFAULT 0,
	backfill_quota_remaining INTEGER NOT NULL DEFAULT 2000000,
	PRIMARY KEY (user_id, host_id)
);

CREATE TABLE account_assignments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL,
	client TEXT NOT NULL,
	valid_from INTEGER NOT NULL,
	valid_to INTEGER NOT NULL,
	account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL
);
CREATE INDEX idx_account_assignments_match ON account_assignments(user_id, host_id, client, valid_from, valid_to);

CREATE TABLE quota_groups (
	id TEXT PRIMARY KEY,
	pool_id TEXT NOT NULL REFERENCES pools(id) ON DELETE CASCADE,
	provider TEXT NOT NULL,
	name TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE INDEX idx_quota_groups_pool ON quota_groups(pool_id);

CREATE TABLE quota_group_accounts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	group_id TEXT NOT NULL REFERENCES quota_groups(id) ON DELETE CASCADE,
	account_key TEXT NOT NULL,
	valid_from INTEGER NOT NULL,
	valid_to INTEGER
);
CREATE INDEX idx_quota_group_accounts_group ON quota_group_accounts(group_id, account_key);

CREATE TABLE events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL,
	event_id TEXT NOT NULL,
	ts INTEGER NOT NULL,
	clock_offset INTEGER NOT NULL DEFAULT 0,
	effective_ts INTEGER NOT NULL,
	received_at INTEGER NOT NULL,
	client TEXT NOT NULL,
	client_version TEXT NOT NULL DEFAULT '',
	parser_version INTEGER NOT NULL,
	deleted INTEGER NOT NULL DEFAULT 0,
	account_id INTEGER REFERENCES accounts(id) ON DELETE SET NULL,
	account_confidence TEXT NOT NULL,
	model TEXT NOT NULL,
	model_inferred INTEGER NOT NULL DEFAULT 0,
	session TEXT NOT NULL DEFAULT '',
	input_tokens INTEGER NOT NULL DEFAULT 0,
	cache_read_tokens INTEGER NOT NULL DEFAULT 0,
	cache_write_5m_tokens INTEGER NOT NULL DEFAULT 0,
	cache_write_1h_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	reasoning_tokens INTEGER NOT NULL DEFAULT 0,
	UNIQUE(user_id, event_id)
);
CREATE INDEX idx_events_user_eff_ts ON events(user_id, effective_ts);
CREATE INDEX idx_events_user_account_eff_ts ON events(user_id, account_id, effective_ts);
CREATE INDEX idx_events_reconcile ON events(user_id, host_id, client, ts);

CREATE TABLE quota_observations (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL,
	account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
	quota_pool TEXT NOT NULL,
	used_fraction REAL NOT NULL,
	reset_at INTEGER NOT NULL,
	window_minutes INTEGER NOT NULL DEFAULT 0,
	observed_at INTEGER NOT NULL,
	clock_offset INTEGER NOT NULL DEFAULT 0,
	effective_observed_at INTEGER NOT NULL,
	client TEXT NOT NULL,
	disabled INTEGER NOT NULL DEFAULT 0,
	plan_tier TEXT NOT NULL DEFAULT '',
	received_at INTEGER NOT NULL,
	UNIQUE(user_id, host_id, account_id, quota_pool, observed_at)
);
CREATE INDEX idx_obs_user_account_eff ON quota_observations(user_id, account_id, effective_observed_at);

CREATE TABLE cycles (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	pool_id TEXT NOT NULL REFERENCES pools(id) ON DELETE CASCADE,
	quota_group TEXT NOT NULL,
	quota_pool TEXT NOT NULL,
	reset_at INTEGER NOT NULL,
	starts_at INTEGER NOT NULL,
	status TEXT NOT NULL,
	payload_json TEXT NOT NULL DEFAULT '{}',
	updated_at INTEGER NOT NULL
);
CREATE INDEX idx_cycles_pool ON cycles(pool_id, quota_group, quota_pool);

CREATE TABLE prices (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	model_pattern TEXT NOT NULL,
	effective_from INTEGER NOT NULL,
	input_per_mtok REAL NOT NULL,
	cache_read_per_mtok REAL NOT NULL,
	cache_write_5m_per_mtok REAL NOT NULL,
	cache_write_1h_per_mtok REAL NOT NULL,
	output_per_mtok REAL NOT NULL,
	long_context_threshold INTEGER NOT NULL DEFAULT 0,
	long_input_per_mtok REAL NOT NULL DEFAULT 0,
	long_cache_read_per_mtok REAL NOT NULL DEFAULT 0,
	long_cache_write_5m_per_mtok REAL NOT NULL DEFAULT 0,
	long_cache_write_1h_per_mtok REAL NOT NULL DEFAULT 0,
	long_output_per_mtok REAL NOT NULL DEFAULT 0,
	source_url TEXT NOT NULL DEFAULT '',
	scope TEXT NOT NULL DEFAULT 'site',
	pool_id TEXT,
	updated_at INTEGER NOT NULL
);
CREATE INDEX idx_prices_scope_eff ON prices(scope, effective_from);

CREATE TABLE sessions (
	token_hash TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	subject_id TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE INDEX idx_sessions_subject ON sessions(kind, subject_id);

CREATE TABLE daily_ingest_counters (
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	day TEXT NOT NULL,
	count INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (user_id, day)
);

CREATE TABLE pool_incomplete_markers (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	pool_id TEXT NOT NULL REFERENCES pools(id) ON DELETE CASCADE,
	reason TEXT NOT NULL,
	min_ts INTEGER NOT NULL,
	max_ts INTEGER NOT NULL,
	recorded_at INTEGER NOT NULL
);
CREATE INDEX idx_pool_incomplete_pool ON pool_incomplete_markers(pool_id);
`,
	`
CREATE TABLE rejected_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	host_id TEXT NOT NULL,
	event_id TEXT NOT NULL,
	account_id INTEGER REFERENCES accounts(id) ON DELETE SET NULL,
	account_key TEXT NOT NULL DEFAULT '',
	event_ts INTEGER NOT NULL,
	reason TEXT NOT NULL,
	rejected_at INTEGER NOT NULL,
	UNIQUE(user_id, host_id, event_id)
);
CREATE INDEX idx_rejected_events_lookup ON rejected_events(user_id, host_id, event_ts);
CREATE INDEX idx_rejected_events_event ON rejected_events(user_id, event_id);

ALTER TABLE prices ADD COLUMN provider TEXT NOT NULL DEFAULT '';
ALTER TABLE prices ADD COLUMN note TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE users ADD COLUMN username TEXT;
ALTER TABLE users ADD COLUMN password_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN key_plain TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX idx_users_username_lower ON users(lower(username)) WHERE username IS NOT NULL;

ALTER TABLE pools ADD COLUMN key_plain TEXT NOT NULL DEFAULT '';
ALTER TABLE pools ADD COLUMN owner_user_id TEXT REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE pools DROP COLUMN admin_hash;
CREATE INDEX idx_pools_owner ON pools(owner_user_id);

DELETE FROM sessions WHERE kind IN ('pool', 'pool_admin');
`,
	`
ALTER TABLE accounts ADD COLUMN quota_tier TEXT NOT NULL DEFAULT '';
`,
	`
ALTER TABLE hosts ADD COLUMN diagnostics_json TEXT NOT NULL DEFAULT '';
ALTER TABLE hosts ADD COLUMN diagnostics_at INTEGER NOT NULL DEFAULT 0;
`,
	`
ALTER TABLE pools ADD COLUMN provider TEXT NOT NULL DEFAULT '';
ALTER TABLE pools ADD COLUMN quota_tier TEXT NOT NULL DEFAULT '';

-- 1. 回填存量拼车池厂商：优先取原合并额度组的 provider，其次取池内登录账号共享（活跃优先）的 provider。
UPDATE pools
SET provider = COALESCE(
	NULLIF((
		SELECT qg.provider
		FROM quota_groups qg
		WHERE qg.pool_id = pools.id AND qg.provider != ''
		ORDER BY qg.created_at ASC, qg.id ASC
		LIMIT 1
	), ''),
	NULLIF((
		SELECT a.provider
		FROM shares s
		JOIN accounts a ON a.id = s.account_id
		WHERE s.pool_id = pools.id AND a.kind = 'login' AND a.provider != ''
		ORDER BY (s.valid_to IS NULL) DESC, s.id ASC
		LIMIT 1
	), ''),
	''
)
WHERE provider = '';

-- 2. 回填存量拼车池套餐档位：优先取原合并额度组内仍在组账号的手动档位，其次取池内登录账号共享（活跃优先）的手动档位。
UPDATE pools
SET quota_tier = COALESCE(
	NULLIF((
		SELECT a.quota_tier
		FROM quota_groups qg
		JOIN quota_group_accounts qga ON qga.group_id = qg.id
		JOIN accounts a ON a.account_key = qga.account_key
		WHERE qg.pool_id = pools.id
			AND qga.valid_to IS NULL
			AND a.quota_tier != ''
			AND (pools.provider = '' OR a.provider = pools.provider)
		ORDER BY qga.id DESC, a.id DESC
		LIMIT 1
	), ''),
	NULLIF((
		SELECT a.quota_tier
		FROM shares s
		JOIN accounts a ON a.id = s.account_id
		WHERE s.pool_id = pools.id
			AND a.kind = 'login'
			AND a.quota_tier != ''
			AND (pools.provider = '' OR a.provider = pools.provider)
		ORDER BY (s.valid_to IS NULL) DESC, s.id DESC
		LIMIT 1
	), ''),
	''
)
WHERE quota_tier = '';

-- 3. 兜底清理极端存量中同一 account_id 的重复活跃共享（保留最新一条），再建立唯一约束。
UPDATE shares
SET valid_to = created_at
WHERE valid_to IS NULL
	AND id NOT IN (
		SELECT MAX(id) FROM shares WHERE valid_to IS NULL GROUP BY account_id
	);

CREATE UNIQUE INDEX idx_shares_active_account ON shares(account_id) WHERE valid_to IS NULL;

-- 4. 移除已废弃的额度组表与未使用的 cycles 缓存表。
DROP TABLE IF EXISTS quota_group_accounts;
DROP TABLE IF EXISTS quota_groups;
DROP TABLE IF EXISTS cycles;
`,
}
