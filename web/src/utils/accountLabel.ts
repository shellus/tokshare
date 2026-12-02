import type { UsageSummary } from '../api/types';
import { clientLabel, providerLabel } from './format';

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
