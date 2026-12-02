import type { ClientType, ProviderType, UsageSummary } from '../api/types';
import { clientLabel, formatInt, providerLabel } from './format';

export type AccountKindNormalized = 'login' | 'api' | 'unknown';

export interface ParsedAccountKey {
  kind: AccountKindNormalized;
  provider: string;
  label: string;
  workspace: string;
}

export interface AccountDisplaySource {
  key?: string;
  account_key?: string;
  label?: string;
  account_label?: string;
  provider?: string;
  kind?: string;
  clients?: string[];
  quota_pools?: string[];
  plan_tier?: string;
  last_used_at?: number;
  last_seen?: number;
  recent_usage?: UsageSummary;
}

export interface AccountDisplayMeta {
  accountKey: string;
  provider: string;
  kind: AccountKindNormalized;
  baseLabel: string;
  workspace: string;
  showWorkspace: boolean;
  clients: string[];
  quotaPools: string[];
  planTier: string;
  lastUsedAt: number;
  lastSeen: number;
  recentUsage?: UsageSummary;
}

export type AccountMetaMap = Record<string, AccountDisplayMeta>;

export interface ResolvedAccountDisplay {
  isUnknown: boolean;
  accountKey: string;
  provider: string;
  providerText: string;
  kind: AccountKindNormalized;
  kindText: string;
  clients: string[];
  clientTexts: string[];
  quotaPools: string[];
  identifier: string;
  baseLabel: string;
  workspace: string;
  showWorkspace: boolean;
  planTier: string;
  plainText: string;
}

export interface AccountShareWarning {
  reason: 'api' | 'no_quota_pool';
  title: string;
  message: string;
}

function stripDefaultPrefix(raw: string | undefined | null): string {
  const key = (raw || '').trim();
  return key.startsWith('default:') ? key.slice('default:'.length).trim() : key;
}

function normalizeProvider(raw: string | undefined | null): string {
  return (raw || '').trim().toLowerCase();
}

function normalizeKind(raw: string | undefined | null): AccountKindNormalized {
  const k = (raw || '').trim().toLowerCase();
  if (k === 'login' || k === 'api') return k;
  return 'unknown';
}

function isInternalAccountKey(val: string): boolean {
  return val.startsWith('login|') || val.startsWith('api|') || val.startsWith('default:');
}

function uniqueSorted(items: (string | undefined | null)[]): string[] {
  const set = new Set<string>();
  for (const item of items) {
    const trimmed = (item || '').trim();
    if (trimmed) set.add(trimmed);
  }
  return Array.from(set).sort();
}

export function accountKindLabel(kind: AccountKindNormalized | string | undefined | null): string {
  switch (normalizeKind(kind)) {
    case 'login':
      return '登录账号';
    case 'api':
      return 'API';
    default:
      return '';
  }
}

export function accountProviderText(provider: string | undefined | null): string {
  const norm = normalizeProvider(provider);
  if (!norm) return '';
  const text = providerLabel(norm);
  return text === '—' ? norm : text;
}

/**
 * 解析内部 account_key，绝不直接向用户暴露 `login|google|...|...` 或 `api|...|...` 原串。
 */
export function parseAccountKey(rawKey: string | undefined | null): ParsedAccountKey {
  const cleanKey = stripDefaultPrefix(rawKey);
  if (!cleanKey || cleanKey === 'unknown') {
    return { kind: 'unknown', provider: '', label: '未知账号', workspace: '' };
  }
  const parts = cleanKey.split('|');

  if (parts[0] === 'login' && parts.length >= 3) {
    const provider = normalizeProvider(parts[1]);
    const email = (parts[2] || '').trim();
    const workspace = parts.slice(3).join('|').trim();
    return {
      kind: 'login',
      provider,
      label: email || '登录账号',
      workspace,
    };
  }

  if (parts[0] === 'api' && parts.length >= 2) {
    const baseUrl = (parts[1] || '').trim();
    const maskedKey = parts.slice(2).join('|').trim();
    const label = maskedKey ? `${baseUrl} ${maskedKey}`.trim() : baseUrl || 'API 账号';
    return {
      kind: 'api',
      provider: '',
      label,
      workspace: maskedKey,
    };
  }

  return { kind: 'unknown', provider: '', label: cleanKey, workspace: '' };
}

/**
 * 为一组账号构建结构化展示元数据映射（cleanKey -> AccountDisplayMeta）。
 * - 合并同一账号来自多个来源（账号列表、共享记录、总览汇总）的厂商、类型、客户端、额度池等信息；
 * - 仅在「同一厂商 + 同一显示标签」存在多个不同工作空间时附加工作空间区分，
 *   不同厂商（如 Google vs OpenAI）同邮箱不再附加无意义的“默认工作空间”后缀。
 */
export function buildAccountMetaMap(accounts: AccountDisplaySource[]): AccountMetaMap {
  const merged = new Map<
    string,
    {
      provider: string;
      kind: AccountKindNormalized;
      baseLabel: string;
      workspace: string;
      clients: Set<string>;
      quotaPools: Set<string>;
      planTier: string;
      lastUsedAt: number;
      lastSeen: number;
      recentUsage?: UsageSummary;
    }
  >();

  for (const item of accounts) {
    if (!item) continue;
    const rawKey = stripDefaultPrefix(item.account_key ?? item.key);
    if (!rawKey || rawKey === 'unknown') continue;

    const parsed = parseAccountKey(rawKey);
    const rawLabel = (item.label ?? item.account_label ?? '').trim();
    const cleanLabel = rawLabel && !isInternalAccountKey(rawLabel) ? rawLabel : parsed.label;
    const provider = normalizeProvider(item.provider) || parsed.provider;
    const kind = normalizeKind(item.kind) !== 'unknown' ? normalizeKind(item.kind) : parsed.kind;

    let entry = merged.get(rawKey);
    if (!entry) {
      entry = {
        provider,
        kind,
        baseLabel: cleanLabel,
        workspace: parsed.workspace,
        clients: new Set<string>(),
        quotaPools: new Set<string>(),
        planTier: (item.plan_tier || '').trim(),
        lastUsedAt: item.last_used_at || 0,
        lastSeen: item.last_seen || 0,
        recentUsage: item.recent_usage,
      };
      merged.set(rawKey, entry);
    } else {
      if (!entry.provider && provider) entry.provider = provider;
      if (entry.kind === 'unknown' && kind !== 'unknown') entry.kind = kind;
      if ((!entry.baseLabel || entry.baseLabel === '未知账号') && cleanLabel) {
        entry.baseLabel = cleanLabel;
      }
      if (!entry.planTier && item.plan_tier) entry.planTier = item.plan_tier.trim();
      if ((item.last_used_at || 0) > entry.lastUsedAt) entry.lastUsedAt = item.last_used_at || 0;
      if ((item.last_seen || 0) > entry.lastSeen) entry.lastSeen = item.last_seen || 0;
      if (!entry.recentUsage && item.recent_usage) entry.recentUsage = item.recent_usage;
    }

    for (const c of item.clients || []) {
      const trimmed = (c || '').trim();
      if (trimmed) entry.clients.add(trimmed);
    }
    for (const p of item.quota_pools || []) {
      const trimmed = (p || '').trim();
      if (trimmed) entry.quotaPools.add(trimmed);
    }
  }

  // 仅统计同厂商、同类型、同标签的不同 account_key 数量，用于区分同厂商多工作空间
  const duplicateCounts = new Map<string, number>();
  for (const entry of merged.values()) {
    if (entry.kind !== 'login') continue;
    const sig = `${entry.provider}|${entry.baseLabel.toLowerCase()}`;
    duplicateCounts.set(sig, (duplicateCounts.get(sig) || 0) + 1);
  }

  const out: AccountMetaMap = {};
  for (const [cleanKey, entry] of merged.entries()) {
    const sig = `${entry.provider}|${entry.baseLabel.toLowerCase()}`;
    const showWorkspace = entry.kind === 'login' && (duplicateCounts.get(sig) || 0) > 1;
    out[cleanKey] = {
      accountKey: cleanKey,
      provider: entry.provider,
      kind: entry.kind,
      baseLabel: entry.baseLabel,
      workspace: entry.workspace,
      showWorkspace,
      clients: Array.from(entry.clients).sort(),
      quotaPools: Array.from(entry.quotaPools).sort(),
      planTier: entry.planTier,
      lastUsedAt: entry.lastUsedAt,
      lastSeen: entry.lastSeen,
      recentUsage: entry.recentUsage,
    };
  }
  return out;
}

/**
 * 解析账号的完整展示信息（厂商、类型、客户端、额度池、标识与统一纯文本）。
 * 所有页面的账号组件与下拉文本均通过本函数生成，避免各页自行拼接。
 */
export function resolveAccountDisplay(
  input: string | AccountDisplaySource | undefined | null,
  metaMap?: AccountMetaMap,
  fallbackLabel?: string | null,
): ResolvedAccountDisplay {
  const source: AccountDisplaySource =
    typeof input === 'string' || input === undefined || input === null
      ? { account_key: input || '' }
      : input;

  const rawKey = stripDefaultPrefix(source.account_key ?? source.key);
  const inlineLabel = (source.label ?? source.account_label ?? fallbackLabel ?? '').trim();

  if (!rawKey || rawKey === 'unknown') {
    if (inlineLabel && inlineLabel !== 'unknown' && !isInternalAccountKey(inlineLabel)) {
      const provider = normalizeProvider(source.provider);
      const kind = normalizeKind(source.kind);
      const clients = uniqueSorted(source.clients || []);
      const clientTexts = clients.map((c) => clientLabel(c));
      const providerText = accountProviderText(provider);
      const kindText = accountKindLabel(kind);
      const parts = [providerText, kindText, clientTexts.join(' / '), inlineLabel].filter(Boolean);
      return {
        isUnknown: false,
        accountKey: '',
        provider,
        providerText,
        kind,
        kindText,
        clients,
        clientTexts,
        quotaPools: uniqueSorted(source.quota_pools || []),
        identifier: inlineLabel,
        baseLabel: inlineLabel,
        workspace: '',
        showWorkspace: false,
        planTier: (source.plan_tier || '').trim(),
        plainText: parts.join(' · '),
      };
    }
    return {
      isUnknown: true,
      accountKey: '',
      provider: '',
      providerText: '',
      kind: 'unknown',
      kindText: '',
      clients: [],
      clientTexts: [],
      quotaPools: [],
      identifier: '未知账号',
      baseLabel: '未知账号',
      workspace: '',
      showWorkspace: false,
      planTier: '',
      plainText: '未知账号',
    };
  }

  const meta = metaMap?.[rawKey];
  const parsed = parseAccountKey(rawKey);

  const provider = normalizeProvider(source.provider) || meta?.provider || parsed.provider;
  const sourceKind = normalizeKind(source.kind);
  const kind: AccountKindNormalized =
    sourceKind !== 'unknown'
      ? sourceKind
      : meta && meta.kind !== 'unknown'
        ? meta.kind
        : parsed.kind;

  const cleanInline =
    inlineLabel && inlineLabel !== 'unknown' && !isInternalAccountKey(inlineLabel)
      ? inlineLabel
      : '';
  const baseLabel = meta?.baseLabel || cleanInline || parsed.label;
  const workspace = meta?.workspace ?? parsed.workspace;
  const showWorkspace = Boolean(meta?.showWorkspace);

  const identifier =
    showWorkspace && kind === 'login'
      ? `${baseLabel} (${workspace || '默认工作空间'})`
      : baseLabel;

  const clients = uniqueSorted([...(meta?.clients || []), ...(source.clients || [])]);
  const clientTexts = clients.map((c) => clientLabel(c));
  const quotaPools = uniqueSorted([...(meta?.quotaPools || []), ...(source.quota_pools || [])]);
  const planTier = (source.plan_tier || meta?.planTier || '').trim();

  const providerText = accountProviderText(provider);
  const kindText = accountKindLabel(kind);

  const parts = [providerText, kindText, clientTexts.join(' / '), identifier].filter(Boolean);

  return {
    isUnknown: false,
    accountKey: rawKey,
    provider,
    providerText,
    kind,
    kindText,
    clients,
    clientTexts,
    quotaPools,
    identifier,
    baseLabel,
    workspace,
    showWorkspace,
    planTier,
    plainText: parts.join(' · ') || identifier,
  };
}

/**
 * 构建 account_key -> 统一展示纯文本映射，用于下拉选项、筛选搜索与纯文本提示。
 */
export function buildAccountDisplayMap(
  accounts: AccountDisplaySource[],
): Record<string, string> {
  const metaMap = buildAccountMetaMap(accounts);
  const out: Record<string, string> = {};
  for (const key of Object.keys(metaMap)) {
    out[key] = resolveAccountDisplay(key, metaMap).plainText;
  }
  return out;
}

function isMetaMap(
  map: Record<string, string> | AccountMetaMap | undefined,
): map is AccountMetaMap {
  if (!map) return false;
  for (const key of Object.keys(map)) {
    const val = (map as Record<string, unknown>)[key];
    return typeof val === 'object' && val !== null;
  }
  return false;
}

/**
 * 获取面向用户的统一账号展示纯文本（包含厂商、类型、客户端与邮箱/API 标识），
 * 保证不出现 `login|...|...|...` / `api|...|...` 内部格式。
 */
export function formatAccountDisplay(
  accountKeyOrSource: string | AccountDisplaySource | undefined | null,
  displayOrMetaMap?: Record<string, string> | AccountMetaMap,
  fallbackLabel?: string | null,
): string {
  if (
    typeof accountKeyOrSource === 'string' &&
    displayOrMetaMap &&
    !isMetaMap(displayOrMetaMap)
  ) {
    const raw = accountKeyOrSource.trim();
    const cleanKey = stripDefaultPrefix(raw);
    if (raw && displayOrMetaMap[raw]) return displayOrMetaMap[raw];
    if (cleanKey && displayOrMetaMap[cleanKey]) return displayOrMetaMap[cleanKey];
  }
  const metaMap = isMetaMap(displayOrMetaMap) ? displayOrMetaMap : undefined;
  return resolveAccountDisplay(accountKeyOrSource, metaMap, fallbackLabel).plainText;
}

/**
 * 判断一个额度组 ID 是否对应单账号默认额度组（而非管理员手动合并的命名额度组）。
 */
export function isAccountQuotaGroupId(
  quotaGroupId: string | undefined | null,
  metaMap?: AccountMetaMap,
): boolean {
  const raw = (quotaGroupId || '').trim();
  if (!raw) return false;
  if (raw.startsWith('default:') || raw.startsWith('login|') || raw.startsWith('api|')) {
    return true;
  }
  return Boolean(metaMap && metaMap[raw]);
}

/**
 * 共享账号前的风险提示：API 类账号或无官方额度池的账号不参与官方周期份额，只计入用量。
 * 仅提示、不禁止共享，防止车友误将 API 账号当作官方订阅账号共享进拼车池。
 */
export function getAccountShareWarning(
  account: Pick<AccountDisplaySource, 'kind' | 'quota_pools'> | null | undefined,
): AccountShareWarning | null {
  if (!account) return null;
  const kind = normalizeKind(account.kind);
  const pools = uniqueSorted(account.quota_pools || []);
  if (kind === 'api') {
    return {
      reason: 'api',
      title: '这是一个 API 账号，没有官方额度池',
      message:
        '它不参与官方周期份额计算，共享到拼车池后只计入总览用量与非官方自然窗口统计。请确认你确实要共享此 API 账号。',
    };
  }
  if (pools.length === 0) {
    return {
      reason: 'no_quota_pool',
      title: '该账号暂未采集到官方额度池',
      message:
        '没有任何官方额度池的账号不参与官方周期份额，只计入用量；若这是刚接入的登录账号，在 24 小时内收到 7 天限额观测后会自动前移共享起点。',
    };
  }
  return null;
}

/**
 * 格式化模型名：按 docs/dev-spec/api.md，空模型名展示为“未知模型”。
 */
export function formatModelName(model: string | undefined | null): string {
  const trimmed = (model || '').trim();
  return trimmed || '未知模型';
}

const CLIENT_PROVIDER_MAP: Record<ClientType, Exclude<ProviderType, ''>> = {
  'antigravity-cli': 'google',
  'antigravity-app': 'google',
  codex: 'openai',
  'claude-code': 'anthropic',
};

const API_CAPABLE_CLIENTS = new Set<ClientType>(['codex', 'claude-code']);

/**
 * 返回客户端对应的唯一提供方（与服务端 model.Client.Provider() 保持一致）。
 */
export function clientProvider(client: string | undefined | null): ProviderType {
  const key = (client || '').trim() as ClientType;
  return CLIENT_PROVIDER_MAP[key] || '';
}

/**
 * 返回客户端是否支持 API 类型账号（与服务端 model.Client.SupportsAPI() 保持一致）。
 */
export function clientSupportsApi(client: string | undefined | null): boolean {
  const key = (client || '').trim() as ClientType;
  return API_CAPABLE_CLIENTS.has(key);
}

/**
 * 判断账号是否可用于指定客户端的手动归属（与服务端 model.Client.AcceptsAccount 保持一致）。
 */
export function isAccountCompatibleWithClient(
  client: string | undefined | null,
  account: Pick<AccountDisplaySource, 'provider' | 'kind' | 'key' | 'account_key'>,
): boolean {
  const expectedProvider = clientProvider(client);
  if (!expectedProvider) return false;
  const parsed = parseAccountKey(account.account_key ?? account.key);
  const provider = normalizeProvider(account.provider) || parsed.provider;
  if (provider !== expectedProvider) return false;
  const rawKind = normalizeKind(account.kind);
  const kind = rawKind !== 'unknown' ? rawKind : parsed.kind;
  if (kind === 'api' && !clientSupportsApi(client)) return false;
  return kind === 'login' || kind === 'api';
}

/**
 * 过滤出可用于指定客户端手动归属的账号列表。
 */
export function filterAccountsForClient<
  T extends Pick<AccountDisplaySource, 'provider' | 'kind' | 'key' | 'account_key'>,
>(client: string | undefined | null, accounts: T[]): T[] {
  return accounts.filter((a) => isAccountCompatibleWithClient(client, a));
}

export interface NoCompatibleAccountHint {
  title: string;
  message: string;
}

/**
 * 当所选客户端没有任何厂商匹配的账号时，向用户说明原因与出路。
 */
export function getNoCompatibleAccountHint(
  client: string | undefined | null,
): NoCompatibleAccountHint {
  switch ((client || '').trim()) {
    case 'antigravity-app':
      return {
        title: '当前没有可用的 Google 登录账号',
        message:
          'Antigravity App 仅支持指定给 Google 登录账号。升级到 v0.1.5+ 并重启 Antigravity App 后，插件会自动识别登录账号；若已通过 Antigravity CLI 上报过 Google 登录账号，也可在此直接指定。',
      };
    case 'antigravity-cli':
      return {
        title: '当前没有可用的 Google 登录账号',
        message:
          'Antigravity CLI 仅支持指定给 Google 登录账号。请确认已登录并运行一次交互式 Antigravity CLI，待客户端通过 statusLine 上报 Google 账号后再进行指定。',
      };
    case 'codex':
      return {
        title: '当前没有可用的 OpenAI 账号',
        message:
          'Codex 仅支持指定给 OpenAI 登录账号或 OpenAI API 账号。请等待客户端识别并上报至少一个 OpenAI 账号后再进行指定。',
      };
    case 'claude-code':
      return {
        title: '当前没有可用的 Anthropic 账号',
        message:
          'Claude Code 仅支持指定给 Anthropic 登录账号或 Anthropic API 账号。请等待客户端识别并上报至少一个 Anthropic 账号后再进行指定。',
      };
    default:
      return {
        title: '当前没有与该客户端厂商匹配的账号',
        message: '请等待客户端上报与所选客户端同厂商的账号后再进行手动指定。',
      };
  }
}

/**
 * 构造个人页关于“存量厂商不匹配 manual 指定已失效”的提示文案；无失效项时返回 null。
 */
export function formatInvalidAssignmentsNotice(
  invalidAssignmentsCount: number | undefined | null,
  invalidManualEventsCount?: number | undefined | null,
): string | null {
  const rules = Math.max(0, Math.round(invalidAssignmentsCount || 0));
  const events = Math.max(0, Math.round(invalidManualEventsCount || 0));
  if (rules > 0) {
    if (events > 0) {
      return `有 ${formatInt(rules)} 条指定因厂商不匹配已失效，可重新指定（涉及 ${formatInt(events)} 条事件已按未知账号处理，不进入拼车池）。`;
    }
    return `有 ${formatInt(rules)} 条指定因厂商不匹配已失效，可重新指定或删除旧规则。`;
  }
  if (events > 0) {
    return `有 ${formatInt(events)} 条指定因厂商不匹配已失效，可重新指定（相关事件已按未知账号处理，不进入拼车池）。`;
  }
  return null;
}
