export interface ParsedAccountKey {
  kind: 'login' | 'api' | 'unknown';
  provider: string;
  label: string;
  workspace: string;
}

/**
 * 解析内部 account_key，绝不直接向用户暴露 `login|google|...|...` 或 `api|...|...` 原串。
 */
export function parseAccountKey(rawKey: string | undefined | null): ParsedAccountKey {
  const key = (rawKey || '').trim();
  if (!key) {
    return { kind: 'unknown', provider: '', label: '未知账号', workspace: '' };
  }
  const cleanKey = key.startsWith('default:') ? key.slice('default:'.length) : key;
  const parts = cleanKey.split('|');

  if (parts[0] === 'login' && parts.length >= 3) {
    const provider = parts[1] || '';
    const email = parts[2] || '';
    const workspace = parts.slice(3).join('|').trim();
    return {
      kind: 'login',
      provider,
      label: email || '登录账号',
      workspace,
    };
  }

  if (parts[0] === 'api' && parts.length >= 2) {
    const baseUrl = parts[1] || '';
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

export interface AccountDisplaySource {
  key?: string;
  account_key?: string;
  label?: string;
}

/**
 * 为一组账号构建用户可见的展示名称映射（account_key -> displayLabel）：
 * - 始终以 label 为主，不展示内部 account_key 原串；
 * - 若同名（相同 label）存在多个不同工作空间/组织，则自动附加 `（<workspace>）` 区分。
 */
export function buildAccountDisplayMap(
  accounts: AccountDisplaySource[],
): Record<string, string> {
  const unique = new Map<string, { baseLabel: string; workspace: string }>();

  for (const item of accounts) {
    const rawKey = (item.account_key ?? item.key ?? '').trim();
    if (!rawKey) continue;
    const parsed = parseAccountKey(rawKey);
    const baseLabel = (item.label || '').trim() || parsed.label;
    unique.set(rawKey, { baseLabel, workspace: parsed.workspace });
  }

  // 统计同一 baseLabel 对应的不同 account_key 数量
  const labelCounts = new Map<string, number>();
  for (const { baseLabel } of unique.values()) {
    const norm = baseLabel.toLowerCase();
    labelCounts.set(norm, (labelCounts.get(norm) || 0) + 1);
  }

  const out: Record<string, string> = {};
  for (const [rawKey, { baseLabel, workspace }] of unique.entries()) {
    const hasDuplicateLabel = (labelCounts.get(baseLabel.toLowerCase()) || 0) > 1;
    if (hasDuplicateLabel && workspace) {
      out[rawKey] = `${baseLabel} (${workspace})`;
    } else if (hasDuplicateLabel) {
      out[rawKey] = `${baseLabel} (默认工作空间)`;
    } else {
      out[rawKey] = baseLabel;
    }
  }
  return out;
}

/**
 * 获取面向用户的账号展示文本，保证不出现 `login|...|...|...` / `api|...|...` 内部格式。
 */
export function formatAccountDisplay(
  accountKey: string | undefined | null,
  displayMap?: Record<string, string>,
  fallbackLabel?: string | null,
): string {
  const raw = (accountKey || '').trim();
  const cleanKey = raw.startsWith('default:') ? raw.slice('default:'.length) : raw;
  if (displayMap) {
    if (raw && displayMap[raw]) return displayMap[raw];
    if (cleanKey && displayMap[cleanKey]) return displayMap[cleanKey];
  }
  const fb = (fallbackLabel || '').trim();
  if (fb && !fb.startsWith('login|') && !fb.startsWith('api|') && !fb.startsWith('default:')) {
    return fb;
  }
  const parsed = parseAccountKey(cleanKey);
  return parsed.label;
}

/**
 * 格式化模型名：按 docs/dev-spec/api.md，空模型名展示为“未知模型”。
 */
export function formatModelName(model: string | undefined | null): string {
  const trimmed = (model || '').trim();
  return trimmed || '未知模型';
}
