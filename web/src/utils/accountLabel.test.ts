import { describe, expect, it } from 'vitest';
import {
  buildAccountDisplayMap,
  buildAccountMetaMap,
  clientProvider,
  clientSupportsApi,
  filterAccountsForClient,
  formatAccountDisplay,
  formatInvalidAssignmentsNotice,
  formatModelName,
  getAccountShareWarning,
  getNoCompatibleAccountHint,
  isAccountCompatibleWithClient,
  parseAccountKey,
  resolveAccountDisplay,
} from './accountLabel';

describe('accountLabel & model display helpers', () => {
  it('never leaks raw internal login| or api| keys', () => {
    const p1 = parseAccountKey('login|google|alice@example.invalid|');
    expect(p1.provider).toBe('google');
    expect(p1.kind).toBe('login');
    expect(p1.label).toBe('alice@example.invalid');
    expect(p1.workspace).toBe('');

    const p2 = parseAccountKey('login|anthropic|alice@example.invalid|org-alpha');
    expect(p2.provider).toBe('anthropic');
    expect(p2.label).toBe('alice@example.invalid');
    expect(p2.workspace).toBe('org-alpha');

    const p3 = parseAccountKey('api|https://api.example.invalid|sk-a-1234abcd');
    expect(p3.kind).toBe('api');
    expect(p3.label).toBe('https://api.example.invalid sk-a-1234abcd');
  });

  it('clearly differentiates same-email accounts across openai and google providers', () => {
    const accounts = [
      {
        account_key: 'login|google|same@example.invalid|',
        provider: 'google',
        kind: 'login',
        label: 'same@example.invalid',
        clients: ['antigravity-cli'],
        quota_pools: ['gemini-5h', 'gemini-weekly'],
      },
      {
        account_key: 'login|openai|same@example.invalid|',
        provider: 'openai',
        kind: 'login',
        label: 'same@example.invalid',
        clients: ['codex'],
        quota_pools: ['codex-5h', 'codex-weekly'],
      },
    ];

    const metaMap = buildAccountMetaMap(accounts);
    const displayMap = buildAccountDisplayMap(accounts);

    const googleText = formatAccountDisplay(accounts[0], metaMap);
    const openaiText = formatAccountDisplay(accounts[1], metaMap);

    expect(googleText).not.toBe(openaiText);
    expect(googleText).toBe('Google · 登录账号 · Antigravity CLI · same@example.invalid');
    expect(openaiText).toBe('OpenAI · 登录账号 · Codex · same@example.invalid');
    // 不同厂商同邮箱不附加误导性的“默认工作空间”后缀
    expect(googleText).not.toContain('默认工作空间');
    expect(openaiText).not.toContain('默认工作空间');
    expect(displayMap['login|google|same@example.invalid|']).toBe(googleText);
    expect(displayMap['login|openai|same@example.invalid|']).toBe(openaiText);
  });

  it('disambiguates same-provider same-email accounts across different workspaces with suffix', () => {
    const metaMap = buildAccountMetaMap([
      {
        account_key: 'login|anthropic|alice@example.invalid|org-alpha',
        provider: 'anthropic',
        kind: 'login',
        label: 'alice@example.invalid',
        clients: ['claude-code'],
      },
      {
        account_key: 'login|anthropic|alice@example.invalid|org-beta',
        provider: 'anthropic',
        kind: 'login',
        label: 'alice@example.invalid',
        clients: ['claude-code'],
      },
      {
        account_key: 'login|google|bob@example.invalid|',
        provider: 'google',
        kind: 'login',
        label: 'bob@example.invalid',
      },
    ]);

    expect(formatAccountDisplay('login|anthropic|alice@example.invalid|org-alpha', metaMap)).toBe(
      'Anthropic · 登录账号 · Claude Code · alice@example.invalid (org-alpha)',
    );
    expect(formatAccountDisplay('login|anthropic|alice@example.invalid|org-beta', metaMap)).toBe(
      'Anthropic · 登录账号 · Claude Code · alice@example.invalid (org-beta)',
    );
    expect(formatAccountDisplay('login|google|bob@example.invalid|', metaMap)).toBe(
      'Google · 登录账号 · bob@example.invalid',
    );
  });

  it('displays provider, API badge label, client, and masked API identifier for API accounts', () => {
    const apiAccount = {
      account_key: 'api|https://relay.example.invalid/v1|sk-r-9876fedc',
      provider: 'openai',
      kind: 'api',
      label: 'https://relay.example.invalid/v1 sk-r-9876fedc',
      clients: ['codex'],
      quota_pools: [],
    };
    const metaMap = buildAccountMetaMap([apiAccount]);
    const resolved = resolveAccountDisplay(apiAccount.account_key, metaMap);

    expect(resolved.provider).toBe('openai');
    expect(resolved.providerText).toBe('OpenAI');
    expect(resolved.kind).toBe('api');
    expect(resolved.kindText).toBe('API');
    expect(resolved.clientTexts).toEqual(['Codex']);
    expect(resolved.plainText).toBe(
      'OpenAI · API · Codex · https://relay.example.invalid/v1 sk-r-9876fedc',
    );
    expect(resolved.plainText).not.toContain('api|');
  });

  it('returns clear share warning for API accounts and accounts without quota pools', () => {
    const apiWarn = getAccountShareWarning({ kind: 'api', quota_pools: [] });
    expect(apiWarn).not.toBeNull();
    expect(apiWarn?.reason).toBe('api');
    expect(apiWarn?.message).toContain('无法共享进拼车池');

    const noPoolLoginWarn = getAccountShareWarning({ kind: 'login', quota_pools: [] });
    expect(noPoolLoginWarn).not.toBeNull();
    expect(noPoolLoginWarn?.reason).toBe('no_quota_pool');
    expect(noPoolLoginWarn?.message).toContain('尚未上报官方额度池观测');

    const normalLoginWarn = getAccountShareWarning({
      kind: 'login',
      quota_pools: ['gemini-5h', 'gemini-weekly'],
    });
    expect(normalLoginWarn).toBeNull();
  });

  it('resolves default: prefixed quota group IDs cleanly', () => {
    const metaMap = buildAccountMetaMap([
      {
        account_key: 'login|google|alice@example.invalid|',
        provider: 'google',
        kind: 'login',
        label: 'alice@example.invalid',
        clients: ['antigravity-cli'],
      },
    ]);
    expect(formatAccountDisplay('default:login|google|alice@example.invalid|', metaMap)).toBe(
      'Google · 登录账号 · Antigravity CLI · alice@example.invalid',
    );
  });

  it('formats empty model strings as 未知模型', () => {
    expect(formatModelName('')).toBe('未知模型');
    expect(formatModelName('   ')).toBe('未知模型');
    expect(formatModelName('claude-sonnet-4-5')).toBe('claude-sonnet-4-5');
  });

  it('filters manual assignment accounts strictly by client provider and API support', () => {
    expect(clientProvider('antigravity-cli')).toBe('google');
    expect(clientProvider('antigravity-app')).toBe('google');
    expect(clientProvider('codex')).toBe('openai');
    expect(clientProvider('claude-code')).toBe('anthropic');
    expect(clientSupportsApi('antigravity-app')).toBe(false);
    expect(clientSupportsApi('antigravity-cli')).toBe(false);
    expect(clientSupportsApi('codex')).toBe(true);
    expect(clientSupportsApi('claude-code')).toBe(true);

    const accounts = [
      { id: 1, key: 'login|google|g@example.invalid|', provider: 'google', kind: 'login' as const },
      { id: 2, key: 'api|https://g-api.example.invalid/v1|', provider: 'google', kind: 'api' as const },
      { id: 3, key: 'login|openai|o@example.invalid|', provider: 'openai', kind: 'login' as const },
      { id: 4, key: 'api|https://router.example.invalid/v1|', provider: 'openai', kind: 'api' as const },
      { id: 5, key: 'login|anthropic|a@example.invalid|', provider: 'anthropic', kind: 'login' as const },
      { id: 6, key: 'api|https://anth.example.invalid/v1|', provider: 'anthropic', kind: 'api' as const },
    ];

    expect(filterAccountsForClient('antigravity-app', accounts).map((a) => a.id)).toEqual([1]);
    expect(filterAccountsForClient('antigravity-cli', accounts).map((a) => a.id)).toEqual([1]);
    expect(filterAccountsForClient('codex', accounts).map((a) => a.id)).toEqual([3, 4]);
    expect(filterAccountsForClient('claude-code', accounts).map((a) => a.id)).toEqual([5, 6]);
    expect(isAccountCompatibleWithClient('antigravity-app', accounts[3])).toBe(false);

    const appHint = getNoCompatibleAccountHint('antigravity-app');
    expect(appHint.message).toContain('v0.1.5+');
    expect(appHint.message).toContain('Antigravity App');

    expect(formatInvalidAssignmentsNotice(0, 0)).toBeNull();
    expect(formatInvalidAssignmentsNotice(1, 3370)).toContain('有 1 条指定因厂商不匹配已失效，可重新指定');
    expect(formatInvalidAssignmentsNotice(1, 3370)).toContain('3,370');
    expect(formatInvalidAssignmentsNotice(2, 0)).toContain('有 2 条指定因厂商不匹配已失效，可重新指定');
  });
});
