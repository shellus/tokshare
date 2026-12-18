// Strict TypeScript definitions aligned with docs/plans/v1.1-accounts.md,
// docs/dev-spec/api.md, internal/server/*, internal/cycles/types.go, and internal/pricing/pricing.go.

export type ClientType = 'antigravity-cli' | 'antigravity-app' | 'codex' | 'claude-code';
export type ProviderType = 'google' | 'openai' | 'anthropic' | '';
export type AccountKind = 'login' | 'api';
export type ConfidenceType = 'unknown' | 'manual' | 'inferred' | 'exact';
export type OnlineStatus = 'online' | 'delayed' | 'offline';

export interface ApiErrorBody {
  code: string;
  message: string;
}

export interface HealthResponse {
  status: string;
  server_time: number;
  self_register: boolean;
}

export interface UserSummary {
  id: string;
  name: string;
  username: string | null;
  has_password: boolean;
  created_at: number;
}

export interface SessionResponse {
  type: 'none' | 'user';
  user?: UserSummary;
  site_admin?: boolean;
}

export interface MeProfile {
  id: string;
  name: string;
  username?: string | null;
  has_password?: boolean;
  created_at: number;
  host_count: number;
  pool_count: number;
  unshared_new_accounts_count: number;
  unknown_events_count: number;
  invalid_assignments_count?: number;
  invalid_manual_events_count?: number;
}

export interface MeKeyResponse {
  key: string;
  key_formatted: string;
}

export interface RotateKeyResponse {
  key: string;
  key_formatted: string;
}

export interface UpdateCredentialsPayload {
  username?: string;
  password?: string;
  current_password?: string;
}

export interface CreatePoolResponse {
  id: string;
  name: string;
  provider: ProviderType;
  quota_tier?: string;
  quota_tier_label?: string;
  key: string;
  key_formatted: string;
  invite_path?: string;
  is_owner?: boolean;
  owner_user_id?: string;
  created_at: number;
}

export interface InviteInfoResponse {
  pool_name: string;
  provider?: ProviderType;
  quota_tier?: string;
  quota_tier_label?: string;
  member_count: number;
}

export interface UsageSummary {
  events: number;
  input: number;
  cache_read: number;
  cache_write_5m: number;
  cache_write_1h: number;
  output: number;
  reasoning: number;
  total_tokens: number;
  cost_usd: number | null;
  unpriced_events: number;
  unpriced_tokens: number;
}

export interface TimeSeriesPoint extends UsageSummary {
  ts: number;
}

export interface PersonalHostBreakdown {
  host_id: string;
  hostname: string;
  usage: UsageSummary;
}

export interface ClientBreakdown {
  client: string;
  usage: UsageSummary;
}

export interface PersonalAccountBreakdown {
  account_id: number | null;
  account_key: string;
  label: string;
  provider: string;
  kind: string;
  clients?: string[];
  usage: UsageSummary;
}

export interface ModelBreakdown {
  model: string;
  usage: UsageSummary;
}

export interface PersonalOverviewResponse {
  bucket: 'hour' | 'day';
  summary: UsageSummary;
  series: TimeSeriesPoint[];
  by_host: PersonalHostBreakdown[];
  by_client: ClientBreakdown[];
  by_account: PersonalAccountBreakdown[];
  by_model: ModelBreakdown[];
}

export interface PersonalEvent {
  event_id: string;
  ts: number;
  effective_ts: number;
  clock_offset: number;
  host_id: string;
  hostname: string;
  client: ClientType;
  client_version?: string;
  parser_version: number;
  account_id: number | null;
  account_key: string;
  account_label: string;
  provider?: string;
  kind?: string;
  account_confidence: ConfidenceType;
  model: string;
  model_inferred: boolean;
  session?: string;
  input: number;
  cache_read: number;
  cache_write_5m: number;
  cache_write_1h: number;
  output: number;
  reasoning: number;
  total_tokens: number;
  cost_usd: number | null;
  priced: boolean;
}

export interface PersonalEventsResponse {
  total: number;
  limit: number;
  offset: number;
  events: PersonalEvent[];
}

export interface PersonalHost {
  host_id: string;
  hostname: string;
  os: string;
  arch: string;
  agent_version: string;
  channel: string;
  first_seen: number;
  last_heartbeat: number;
  last_event_at: number;
  online_status: OnlineStatus;
  clock_offset: number;
  clock_skew_warning: boolean;
  rejected_count: number;
  corrected_count: number;
  update_status: string;
  parse_errors: Record<string, number>;
  pending: number;
  backfilling: boolean;
  diagnostics?: HostDiagnostics | null;
  diagnostics_at?: number;
}

// 只读诊断快照（agent 随心跳上报，仅本人与站点管理员可见），字段与 internal/protocol.Diagnostics 一致。
export type FindingLevel = 'error' | 'warn' | 'info';

export interface DiagnosticFinding {
  code: string;
  level: FindingLevel;
  message: string;
  action?: string;
  auto_fix?: boolean;
}

export interface PluginCallDiag {
  endpoint: string;
  at: number;
  http_status?: number;
  error?: string;
  fields?: string[];
  account: boolean;
  observations: number;
  /** 额度接口返回的分组池名与窗口原值 */
  buckets?: string[];
}

export interface PluginStatusDiag {
  version: string;
  pid: number;
  started_at: number;
  updated_at: number;
  last_record_at: number;
  account?: string;
  plan_tier?: string;
  calls: PluginCallDiag[] | null;
  env_missing?: boolean;
  exit_reason?: string;
}

export interface HostDiagnostics {
  collected_at: number;
  agent_version: string;
  clock_offset_ms: number;
  plugin?: PluginStatusDiag | null;
  integrations: { target: string; ok: boolean; reason?: string }[] | null;
  quota_probe?: {
    enabled: boolean;
    last_attempt_at: number;
    last_success_at: number;
    last_result?: string;
    last_error?: string;
    consecutive_failures: number;
  } | null;
  clients: {
    client: string;
    events: number;
    last_event_at: number;
    parse_errors: number;
    recent_24h: number;
    recent_24h_unknown: number;
    current_account?: string;
  }[] | null;
  findings: DiagnosticFinding[] | null;
}

export interface SiteAdminHost {
  user_id: string;
  username?: string | null;
  user_name: string;
  host_id: string;
  hostname: string;
  os: string;
  arch: string;
  agent_version: string;
  channel: string;
  first_seen: number;
  last_heartbeat: number;
  last_event_at: number;
  online_status: OnlineStatus;
  update_status: string;
  pending: number;
  diagnostics: HostDiagnostics | null;
  diagnostics_at: number;
}

export interface ActiveShareRef {
  share_id: number;
  pool_id: string;
  pool_name: string;
  pool_provider?: string;
  pool_quota_tier?: string;
  pool_quota_tier_label?: string;
  valid_from: number;
  start_resolved: boolean;
}

export interface PersonalAccount {
  id: number;
  key: string;
  provider: string;
  kind: AccountKind;
  label: string;
  plan_tier: string;
  quota_tier?: string;
  effective_quota_tier?: string;
  quota_tier_source?: 'pool' | 'manual' | 'auto' | '';
  first_seen: number;
  last_seen: number;
  last_used_at?: number;
  clients?: string[];
  quota_pools?: string[];
  recent_usage?: UsageSummary;
  ever_shared: boolean;
  active_shares: ActiveShareRef[];
}

export interface PatchMeAccountResponse {
  id: number;
  key: string;
  provider: string;
  kind: AccountKind;
  label: string;
  plan_tier: string;
  quota_tier: string;
  effective_quota_tier: string;
  quota_tier_source: 'manual' | 'auto' | '';
}

export interface PersonalObservation {
  id: number;
  account_id: number;
  account_key: string;
  host_id: string;
  client: ClientType;
  quota_pool: string;
  used_fraction: number;
  reset_at: number;
  window_minutes: number;
  observed_at: number;
  effective_observed_at: number;
  disabled: boolean;
  plan_tier: string;
}

export interface AccountAssignment {
  id: number;
  host_id: string;
  client: ClientType;
  valid_from: number;
  valid_to: number;
  account_id: number;
  account_key?: string;
  account_label: string;
  provider?: string;
  kind?: string;
  created_at: number;
  valid?: boolean;
  invalid_reason?: string;
}

export interface CreateAssignmentResponse {
  assignment: AccountAssignment;
  updated_events: number;
}

export interface MePoolMembership {
  pool_id: string;
  pool_name: string;
  provider?: ProviderType;
  quota_tier?: string;
  quota_tier_label?: string;
  nickname: string;
  joined_at: number;
  left_at: number | null;
  active: boolean;
  active_share_count: number;
  is_owner?: boolean;
}

export interface JoinPoolResponse {
  pool_id: string;
  pool_name: string;
  nickname: string;
  joined_at: number;
}

export interface MeShare {
  id: number;
  pool_id: string;
  pool_name: string;
  account_id: number;
  account_key: string;
  account_label: string;
  provider?: string;
  kind?: string;
  created_at: number;
  valid_from: number;
  valid_to: number | null;
  active: boolean;
  start_resolved: boolean;
}

// --- Pool Read APIs ---

export interface IncompleteMarker {
  id: number;
  reason: string;
  min_ts: number;
  max_ts: number;
  recorded_at: number;
}

export interface PoolInfo {
  id: string;
  name: string;
  provider: ProviderType;
  quota_tier?: string;
  quota_tier_label?: string;
  created_at: number;
  member_count: number;
  active_share_count: number;
  has_incomplete_markers: boolean;
  incomplete_markers: IncompleteMarker[];
  key?: string;
  key_formatted?: string;
  invite_path?: string;
  is_owner: boolean;
  owner_user_id?: string;
}

export interface MemberBreakdown {
  user_id: string;
  nickname: string;
  usage: UsageSummary;
}

export interface PoolHostBreakdown {
  user_id: string;
  nickname: string;
  host_id: string;
  hostname: string;
  usage: UsageSummary;
}

export interface PoolAccountBreakdown {
  account_key: string;
  label: string;
  provider: string;
  kind: string;
  clients?: string[];
  usage: UsageSummary;
}

export interface PoolOverviewResponse {
  bucket: 'hour' | 'day';
  summary: UsageSummary;
  series: TimeSeriesPoint[];
  by_member: MemberBreakdown[];
  by_host: PoolHostBreakdown[];
  by_client: ClientBreakdown[];
  by_account: PoolAccountBreakdown[];
  by_model: ModelBreakdown[];
}

export interface PoolEvent {
  event_id: string;
  ts: number;
  effective_ts: number;
  clock_offset: number;
  user_id: string;
  nickname: string;
  host_id: string;
  hostname: string;
  client: ClientType;
  client_version?: string;
  parser_version: number;
  account_key: string;
  account_label: string;
  provider?: string;
  kind?: string;
  account_confidence: ConfidenceType;
  model: string;
  model_inferred: boolean;
  session?: string;
  input: number;
  cache_read: number;
  cache_write_5m: number;
  cache_write_1h: number;
  output: number;
  reasoning: number;
  total_tokens: number;
  cost_usd: number | null;
  priced: boolean;
}

export interface PoolEventsResponse {
  total: number;
  limit: number;
  offset: number;
  events: PoolEvent[];
}

export interface PoolMember {
  user_id: string;
  nickname: string;
  joined_at: number;
  left_at: number | null;
  active: boolean;
  active_share_count: number;
  last_shared_event_at: number;
  usage: UsageSummary;
}

export interface PoolHost {
  user_id: string;
  nickname: string;
  host_id: string;
  hostname: string;
  os: string;
  arch: string;
  agent_version: string;
  channel: string;
  update_status: string;
  last_heartbeat: number;
  last_shared_event_at: number;
  online_status: OnlineStatus;
  clock_offset: number;
  clock_skew_warning: boolean;
  duplicate_host: boolean;
}

export interface SharerRef {
  user_id: string;
  nickname: string;
}

export interface PoolAccount {
  account_key: string;
  provider: string;
  kind: AccountKind;
  label: string;
  plan_tier: string;
  quota_tier?: string;
  effective_quota_tier?: string;
  quota_tier_source?: 'pool' | 'manual' | 'auto' | '';
  clients?: string[];
  quota_pools?: string[];
  last_used_at?: number;
  active_sharers: SharerRef[];
  usage: UsageSummary;
}

export interface PoolShare {
  id: number;
  user_id: string;
  nickname: string;
  account_key: string;
  account_label: string;
  provider: string;
  kind: string;
  clients?: string[];
  quota_pools?: string[];
  created_at: number;
  valid_from: number;
  valid_to: number | null;
  active: boolean;
  start_resolved: boolean;
}

// --- Cycles Types (exact match to internal/cycles/types.go JSON tags) ---

export type CycleStatus = 'active' | 'ended' | 'early_reset' | 'conflict';
export type KStatus = 'calibrated' | 'insufficient_samples' | 'unavailable';
export type IncompleteReason =
  | 'member_joined'
  | 'share_started'
  | 'share_stopped'
  | 'rejected_events'
  | 'unpriced_model'
  | 'host_offline_unbackfilled'
  | 'member_destroyed'
  | 'conflict';

export interface TokensBreakdown {
  input: number;
  cache_read: number;
  cache_write_5m: number;
  cache_write_1h: number;
  output: number;
  reasoning: number;
}

export interface CycleAccountUsage {
  account_key: string;
  tokens: TokensBreakdown;
  usd: number;
  quota_usd?: number;
  event_count: number;
  unpriced_count?: number;
}

export interface CycleMemberUsage {
  user_id: string;
  nickname: string;
  tokens: TokensBreakdown;
  usd: number;
  quota_usd?: number;
  share: number;
  event_count: number;
  unpriced_count?: number;
  accounts?: CycleAccountUsage[];
}

export interface AppliedQuotaWeight {
  model: string;
  weight: number;
}

export interface CycleModelUsage {
  model: string;
  normalized_model: string;
  account_key?: string;
  tokens: TokensBreakdown;
  usd?: number;
  event_count: number;
}

export interface PostExhaustionUsage {
  intervals?: { from: number; to: number }[];
  from: number;
  to: number;
  tokens: TokensBreakdown;
  usd: number;
  event_count: number;
  members?: CycleMemberUsage[];
}

export interface ConflictObservation {
  account_key: string;
  host_id: string;
  user_id?: string;
  reset_at: number;
  used_fraction: number;
  observed_at: number;
}

export interface OfflineHostSummary {
  host_id: string;
  hostname: string;
  user_id: string;
  nickname?: string;
  last_heartbeat: number;
}

export interface SuspiciousInterval {
  from: number;
  to: number;
  window_from: number;
  window_to: number;
  from_used: number;
  to_used: number;
  delta_used: number;
  offline_hosts?: OfflineHostSummary[];
}

export interface KCalibration {
  quota_pool: string;
  plan_tier?: string;
  status: KStatus;
  k?: number;
  sample_count: number;
  window_size: number;
}

export interface QuotaRefSource {
  label: string;
  url: string;
}

export interface QuotaTierSpec {
  id: string;
  provider: string;
  clients: string[];
  label: string;
  short_label: string;
  note?: string;
}

export interface QuotaRefEntry {
  tier_id: string;
  provider: string;
  clients: string[];
  quota_pool: string;
  window: string;
  value_usd: number;
  range_min_usd?: number;
  range_max_usd?: number;
  as_of: string;
  note?: string;
  sources?: QuotaRefSource[];
}

export interface QuotaRefCatalog {
  updated_at: string;
  tiers: QuotaTierSpec[];
  entries: QuotaRefEntry[];
}

export type CoverageStatus = 'low' | 'normal' | 'over_100' | 'used_too_small';

export interface CycleQuotaValue {
  tier_id: string;
  tier_label: string;
  tier_source: 'pool' | 'manual' | 'auto' | string;
  total_usd: number;
  used_usd: number;
  range_min_usd?: number;
  range_max_usd?: number;
  as_of: string;
  note?: string;
  sources?: QuotaRefSource[];
  coverage_shown: boolean;
  coverage_ratio?: number;
  coverage_percent?: number;
  coverage_status: CoverageStatus;
}

export interface Cycle {
  id: string;
  account_key?: string;
  account_label?: string;
  provider?: string;
  quota_pool: string;
  plan_tier?: string;
  quota_tier?: string;
  quota_tier_label?: string;
  quota_tier_source?: 'pool' | 'manual' | 'auto' | '';
  quota_value?: CycleQuotaValue;
  window_minutes?: number;
  unknown_window?: boolean;
  unknown_window_label?: string;
  starts_at: number;
  ends_at: number;
  reset_at: number;
  status: CycleStatus;
  early_reset?: boolean;
  early_reset_at?: number;
  conflict?: boolean;
  conflict_hint?: string;
  conflict_observations?: ConflictObservation[];
  used_fraction: number;
  used_percent: number;
  drop_times?: number[];
  exhausted_at?: number;
  observation_count: number;
  last_observed_at?: number;

  reported_usd: number;
  quota_usd?: number;
  quota_weighted?: boolean;
  applied_weights?: AppliedQuotaWeight[];
  tokens: TokensBreakdown;
  event_count: number;
  before_earliest_price?: boolean;
  members?: CycleMemberUsage[];

  k_status: KStatus;
  k?: number;
  k_sample_count: number;
  expected_usd?: number;
  gap_usd: number;
  raw_gap_usd?: number;
  gap_noise_suppressed?: boolean;
  gap_share: number;

  complete: boolean;
  incomplete_reasons?: IncompleteReason[];

  post_exhaustion?: PostExhaustionUsage;
  suspicious_intervals?: SuspiciousInterval[];
  unpriced_models?: CycleModelUsage[];
  unmatched_models?: CycleModelUsage[];
}

export interface NaturalWindow {
  kind: 'today' | 'last_5h' | 'last_7d' | string;
  label: string;
  unofficial: boolean;
  unofficial_label: string;
  account_key?: string;
  account_label?: string;
  starts_at: number;
  ends_at: number;
  reported_usd: number;
  quota_usd?: number;
  quota_weighted?: boolean;
  applied_weights?: AppliedQuotaWeight[];
  tokens: TokensBreakdown;
  event_count: number;
  members?: CycleMemberUsage[];
  unpriced_models?: CycleModelUsage[];
}

export interface CyclesResult {
  generated_at: number;
  cycles: Cycle[];
  natural_windows?: NaturalWindow[];
  unmatched_models?: CycleModelUsage[];
  calibrations?: KCalibration[];
  caveats?: string[];
}

// --- Pricing & Site Admin ---

export interface PricingRates {
  input: number;
  cache_read: number;
  cache_write_5m: number;
  cache_write_1h: number;
  output: number;
}

export interface PricingLongContextTier {
  threshold_tokens: number;
  rates: PricingRates;
}

export interface PricingEntry {
  model: string;
  provider?: string;
  scope: 'builtin' | 'site' | 'pool' | string;
  effective_from: number;
  rates: PricingRates;
  long_context?: PricingLongContextTier;
  source_url?: string;
  note?: string;
}

export interface PriceRule {
  id: number;
  model_pattern: string;
  provider: string;
  effective_from: number;
  input_per_mtok: number;
  cache_read_per_mtok: number;
  cache_write_5m_per_mtok: number;
  cache_write_1h_per_mtok: number;
  output_per_mtok: number;
  long_context_threshold: number;
  long_input_per_mtok: number;
  long_cache_read_per_mtok: number;
  long_cache_write_5m_per_mtok: number;
  long_cache_write_1h_per_mtok: number;
  long_output_per_mtok: number;
  source_url: string;
  note: string;
  scope: string;
  updated_at: number;
}

export type PriceRulePayload = Omit<PriceRule, 'id' | 'scope' | 'updated_at'>;

export interface SiteAdminOverview {
  users_total: number;
  users_disabled: number;
  pools_total: number;
  pools_disabled: number;
  hosts_total: number;
  events_total: number;
  self_register: boolean;
}

export interface SiteAdminUser {
  id: string;
  name: string;
  username?: string | null;
  created_at: number;
  disabled_at: number | null;
  host_count: number;
  event_count: number;
}

export interface SiteAdminPool {
  id: string;
  name: string;
  provider?: string;
  quota_tier?: string;
  created_at: number;
  disabled_at: number | null;
  member_count: number;
}
