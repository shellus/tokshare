import type {
  AccountAssignment,
  ApiErrorBody,
  CreateAssignmentResponse,
  CreatePoolResponse,
  CyclesResult,
  HealthResponse,
  InviteInfoResponse,
  JoinPoolResponse,
  MeKeyResponse,
  MePoolMembership,
  MeProfile,
  MeShare,
  PatchMeAccountResponse,
  PersonalAccount,
  PersonalEventsResponse,
  PersonalHost,
  PersonalObservation,
  PersonalOverviewResponse,
  PoolAccount,
  PoolEventsResponse,
  PoolHost,
  PoolInfo,
  PoolMember,
  PoolOverviewResponse,
  PoolShare,
  PriceRule,
  PriceRulePayload,
  PricingEntry,
  QuotaGroup,
  QuotaRefCatalog,
  RotateKeyResponse,
  SessionResponse,
  SiteAdminHost,
  SiteAdminOverview,
  SiteAdminPool,
  SiteAdminUser,
  UpdateCredentialsPayload,
  UserSummary,
} from './types';

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly retryAfter?: number;

  constructor(status: number, code: string, message: string, retryAfter?: number) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.retryAfter = retryAfter;
  }

  get isNotImplemented(): boolean {
    return this.status === 501 || this.code === 'not_implemented';
  }

  get isUnauthorized(): boolean {
    return this.status === 401;
  }

  get isForbidden(): boolean {
    return this.status === 403;
  }

  get isNotFound(): boolean {
    return this.status === 404;
  }
}

export function buildQuery(params: Record<string, string | number | boolean | undefined | null>): string {
  const sp = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === '') continue;
    sp.set(k, String(v));
  }
  const s = sp.toString();
  return s ? `?${s}` : '';
}

async function request<T>(
  path: string,
  options: RequestInit = {},
): Promise<T> {
  const headers = new Headers(options.headers);
  if (options.body !== undefined && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json; charset=utf-8');
  }
  const resp = await fetch(path, {
    ...options,
    headers,
    credentials: 'same-origin',
  });

  if (resp.status === 204) {
    return undefined as T;
  }

  const contentType = resp.headers.get('content-type') || '';
  const isJson = contentType.includes('application/json');

  if (!resp.ok) {
    let code = `http_${resp.status}`;
    let message = `请求失败（HTTP ${resp.status}）`;
    if (isJson) {
      try {
        const body = (await resp.json()) as Partial<ApiErrorBody>;
        if (body.code) code = body.code;
        if (body.message) message = body.message;
      } catch {
        // ignore JSON parse errors
      }
    }
    const retryHeader = resp.headers.get('Retry-After');
    const retryAfter = retryHeader ? Number.parseInt(retryHeader, 10) : undefined;
    throw new ApiError(
      resp.status,
      code,
      message,
      Number.isFinite(retryAfter) ? retryAfter : undefined,
    );
  }

  if (!isJson) {
    return undefined as T;
  }
  return (await resp.json()) as T;
}

export const api = {
  // Public & Auth
  getHealth: () => request<HealthResponse>('/api/v1/health'),
  getPublicPrices: () => request<{ prices: PricingEntry[]; overrides: PriceRule[] }>('/api/v1/prices'),
  getQuotaRefs: () => request<QuotaRefCatalog>('/api/v1/quota-refs'),
  getInviteInfo: (poolKey: string) =>
    request<InviteInfoResponse>(`/api/v1/invites/${encodeURIComponent(poolKey)}`),
  register: (payload: { username: string; password: string; name?: string }) =>
    request<SessionResponse>('/api/v1/auth/register', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  loginWithPassword: (username: string, password: string) =>
    request<SessionResponse>('/api/v1/session', {
      method: 'POST',
      body: JSON.stringify({ username, password }),
    }),
  loginWithKey: (key: string) =>
    request<SessionResponse>('/api/v1/session', {
      method: 'POST',
      body: JSON.stringify({ key }),
    }),
  getSession: () => request<SessionResponse>('/api/v1/session'),
  logout: () => request<void>('/api/v1/session', { method: 'DELETE' }),

  // Personal Space (/api/v1/me/*)
  getMe: () => request<MeProfile>('/api/v1/me'),
  renameMe: (name: string) =>
    request<UserSummary>('/api/v1/me', {
      method: 'PATCH',
      body: JSON.stringify({ name }),
    }),
  getMeKey: () => request<MeKeyResponse>('/api/v1/me/key'),
  updateMeCredentials: (payload: UpdateCredentialsPayload) =>
    request<UserSummary>('/api/v1/me/credentials', {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),
  rotateMeKey: () =>
    request<RotateKeyResponse>('/api/v1/me/rotate-key', {
      method: 'POST',
    }),
  destroyMe: () =>
    request<void>('/api/v1/me', {
      method: 'DELETE',
      body: JSON.stringify({ confirm: true }),
    }),
  getMeOverview: (params: {
    from?: number;
    to?: number;
    host_id?: string;
    client?: string;
    account_id?: string;
    model?: string;
    bucket?: string;
    tz_offset?: number;
  }) => request<PersonalOverviewResponse>(`/api/v1/me/overview${buildQuery(params)}`),
  getMeEvents: (params: {
    from?: number;
    to?: number;
    host_id?: string;
    client?: string;
    account_id?: string;
    model?: string;
    limit?: number;
    offset?: number;
  }) => request<PersonalEventsResponse>(`/api/v1/me/events${buildQuery(params)}`),
  getMeHosts: () => request<{ hosts: PersonalHost[] }>('/api/v1/me/hosts'),
  getMeAccounts: () => request<{ accounts: PersonalAccount[] }>('/api/v1/me/accounts'),
  updateMeAccountQuotaTier: (accountId: number, quota_tier: string) =>
    request<PatchMeAccountResponse>(`/api/v1/me/accounts/${accountId}`, {
      method: 'PATCH',
      body: JSON.stringify({ quota_tier }),
    }),
  getMeObservations: (params: {
    account_id?: number;
    from?: number;
    to?: number;
    limit?: number;
  }) => request<{ observations: PersonalObservation[] }>(`/api/v1/me/observations${buildQuery(params)}`),
  getMeCycles: (params: { from?: number; to?: number; tz_offset?: number }) =>
    request<CyclesResult>(`/api/v1/me/cycles${buildQuery(params)}`),
  getMeAssignments: () =>
    request<{ assignments: AccountAssignment[] }>('/api/v1/me/assignments'),
  createMeAssignment: (payload: {
    host_id: string;
    client: string;
    valid_from: number;
    valid_to: number;
    account_id: number;
  }) =>
    request<CreateAssignmentResponse>('/api/v1/me/assignments', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteMeAssignment: (id: number) =>
    request<void>(`/api/v1/me/assignments/${id}`, { method: 'DELETE' }),
  getMePools: () => request<{ pools: MePoolMembership[] }>('/api/v1/me/pools'),
  createPool: (name: string, nickname: string) =>
    request<CreatePoolResponse>('/api/v1/pools', {
      method: 'POST',
      body: JSON.stringify({ name, nickname }),
    }),
  joinPool: (pool_key: string, nickname: string) =>
    request<JoinPoolResponse>('/api/v1/me/pools', {
      method: 'POST',
      body: JSON.stringify({ pool_key, nickname }),
    }),
  leavePool: (poolId: string) =>
    request<void>(`/api/v1/me/pools/${encodeURIComponent(poolId)}`, {
      method: 'DELETE',
    }),
  getMeShares: (params: { pool_id?: string; account_id?: number; active_only?: boolean }) =>
    request<{ shares: MeShare[] }>(`/api/v1/me/shares${buildQuery(params)}`),
  createMeShare: (pool_id: string, account_id: number) =>
    request<MeShare>('/api/v1/me/shares', {
      method: 'POST',
      body: JSON.stringify({ pool_id, account_id }),
    }),
  stopMeShare: (shareId: number) =>
    request<MeShare>(`/api/v1/me/shares/${shareId}/stop`, { method: 'POST' }),

  // Pool Read (/api/v1/pools/{id}/*)
  getPoolInfo: (poolId: string) =>
    request<PoolInfo>(`/api/v1/pools/${encodeURIComponent(poolId)}`),
  getPoolOverview: (
    poolId: string,
    params: {
      from?: number;
      to?: number;
      member_id?: string;
      host_id?: string;
      client?: string;
      account_key?: string;
      quota_group_id?: string;
      model?: string;
      bucket?: string;
      tz_offset?: number;
    },
  ) =>
    request<PoolOverviewResponse>(
      `/api/v1/pools/${encodeURIComponent(poolId)}/overview${buildQuery(params)}`,
    ),
  getPoolEvents: (
    poolId: string,
    params: {
      from?: number;
      to?: number;
      member_id?: string;
      host_id?: string;
      client?: string;
      account_key?: string;
      quota_group_id?: string;
      model?: string;
      limit?: number;
      offset?: number;
    },
  ) =>
    request<PoolEventsResponse>(
      `/api/v1/pools/${encodeURIComponent(poolId)}/events${buildQuery(params)}`,
    ),
  getPoolMembers: (poolId: string, params: { from?: number; to?: number } = {}) =>
    request<{ members: PoolMember[] }>(
      `/api/v1/pools/${encodeURIComponent(poolId)}/members${buildQuery(params)}`,
    ),
  getPoolHosts: (poolId: string) =>
    request<{ hosts: PoolHost[] }>(`/api/v1/pools/${encodeURIComponent(poolId)}/hosts`),
  getPoolAccounts: (poolId: string, params: { from?: number; to?: number } = {}) =>
    request<{ accounts: PoolAccount[] }>(
      `/api/v1/pools/${encodeURIComponent(poolId)}/accounts${buildQuery(params)}`,
    ),
  getPoolShares: (poolId: string) =>
    request<{ shares: PoolShare[] }>(`/api/v1/pools/${encodeURIComponent(poolId)}/shares`),
  getPoolQuotaGroups: (poolId: string) =>
    request<{ quota_groups: QuotaGroup[] }>(
      `/api/v1/pools/${encodeURIComponent(poolId)}/quota-groups`,
    ),
  getPoolCycles: (
    poolId: string,
    params: {
      from?: number;
      to?: number;
      quota_group_id?: string;
      quota_pool?: string;
      tz_offset?: number;
    },
  ) =>
    request<CyclesResult>(
      `/api/v1/pools/${encodeURIComponent(poolId)}/cycles${buildQuery(params)}`,
    ),

  // Pool Owner Admin (/api/v1/pools/{id}/admin/*)
  renamePool: (poolId: string, name: string) =>
    request<PoolInfo>(`/api/v1/pools/${encodeURIComponent(poolId)}/admin`, {
      method: 'PATCH',
      body: JSON.stringify({ name }),
    }),
  rotatePoolKey: (poolId: string) =>
    request<RotateKeyResponse>(`/api/v1/pools/${encodeURIComponent(poolId)}/admin/rotate-key`, {
      method: 'POST',
    }),
  removePoolMember: (poolId: string, userId: string) =>
    request<void>(
      `/api/v1/pools/${encodeURIComponent(poolId)}/admin/members/${encodeURIComponent(userId)}`,
      { method: 'DELETE' },
    ),
  mergeQuotaGroup: (
    poolId: string,
    payload: { name: string; account_keys: string[]; effective_at: number },
  ) =>
    request<QuotaGroup>(
      `/api/v1/pools/${encodeURIComponent(poolId)}/admin/quota-groups/merge`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
    ),
  splitQuotaGroup: (
    poolId: string,
    groupId: string,
    payload: { account_key: string; effective_at?: number },
  ) =>
    request<QuotaGroup>(
      `/api/v1/pools/${encodeURIComponent(poolId)}/admin/quota-groups/${encodeURIComponent(groupId)}/split`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
    ),
  destroyPool: (poolId: string) =>
    request<void>(`/api/v1/pools/${encodeURIComponent(poolId)}/admin`, {
      method: 'DELETE',
      body: JSON.stringify({ confirm: true }),
    }),

  // Site Admin (/api/v1/site-admin/*)
  loginSiteAdmin: (password: string) =>
    request<{ authenticated: boolean }>('/api/v1/site-admin/session', {
      method: 'POST',
      body: JSON.stringify({ password }),
    }),
  checkSiteAdminSession: () =>
    request<{ authenticated: boolean }>('/api/v1/site-admin/session'),
  logoutSiteAdmin: () =>
    request<void>('/api/v1/site-admin/session', { method: 'DELETE' }),
  getSiteAdminOverview: () =>
    request<SiteAdminOverview>('/api/v1/site-admin/overview'),
  getSiteAdminSettings: () =>
    request<{ self_register: boolean }>('/api/v1/site-admin/settings'),
  patchSiteAdminSettings: (self_register: boolean) =>
    request<{ self_register: boolean }>('/api/v1/site-admin/settings', {
      method: 'PATCH',
      body: JSON.stringify({ self_register }),
    }),
  getSiteAdminUsers: () =>
    request<{ users: SiteAdminUser[] }>('/api/v1/site-admin/users'),
  disableSiteAdminUser: (id: string) =>
    request<{ id: string; disabled: boolean; disabled_at: number | null }>(
      `/api/v1/site-admin/users/${encodeURIComponent(id)}/disable`,
      { method: 'POST' },
    ),
  enableSiteAdminUser: (id: string) =>
    request<{ id: string; disabled: boolean; disabled_at: number | null }>(
      `/api/v1/site-admin/users/${encodeURIComponent(id)}/enable`,
      { method: 'POST' },
    ),
  getSiteAdminHosts: () =>
    request<{ hosts: SiteAdminHost[] }>('/api/v1/site-admin/hosts'),
  getSiteAdminPools: () =>
    request<{ pools: SiteAdminPool[] }>('/api/v1/site-admin/pools'),
  disableSiteAdminPool: (id: string) =>
    request<{ id: string; disabled: boolean; disabled_at: number | null }>(
      `/api/v1/site-admin/pools/${encodeURIComponent(id)}/disable`,
      { method: 'POST' },
    ),
  enableSiteAdminPool: (id: string) =>
    request<{ id: string; disabled: boolean; disabled_at: number | null }>(
      `/api/v1/site-admin/pools/${encodeURIComponent(id)}/enable`,
      { method: 'POST' },
    ),
  getSiteAdminPrices: () =>
    request<{ prices: PriceRule[]; builtin: PricingEntry[] }>('/api/v1/site-admin/prices'),
  createSiteAdminPrice: (payload: PriceRulePayload) =>
    request<PriceRule>('/api/v1/site-admin/prices', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateSiteAdminPrice: (id: number, payload: PriceRulePayload) =>
    request<PriceRule>(`/api/v1/site-admin/prices/${id}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  deleteSiteAdminPrice: (id: number) =>
    request<void>(`/api/v1/site-admin/prices/${id}`, { method: 'DELETE' }),
};
