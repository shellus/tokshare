import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MantineProvider } from '@mantine/core';
import { MemoryRouter, Outlet, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api/client';
import type { AccountAssignment, MeProfile, PersonalAccount, PersonalHost } from '../../api/types';
import PersonalAccountsPage from './PersonalAccountsPage';

let mockMeProfile: MeProfile | null = null;

vi.mock('../../context/SessionContext', () => ({
  useSession: () => ({
    session: {
      type: 'user',
      user: { id: 'usr_1', name: 'Alice', username: 'alice', has_password: true, created_at: 1 },
    },
    meProfile: mockMeProfile,
    refreshPersonalMeta: vi.fn().mockResolvedValue(undefined),
  }),
}));

beforeEach(() => {
  (globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  });
  if (typeof globalThis.ResizeObserver === 'undefined') {
    globalThis.ResizeObserver = class ResizeObserver {
      observe() {}
      unobserve() {}
      disconnect() {}
    };
  }
  if (!Element.prototype.scrollIntoView) {
    Element.prototype.scrollIntoView = vi.fn();
  }
});

let container: HTMLDivElement | null = null;
let root: Root | null = null;

afterEach(async () => {
  if (root) {
    await act(async () => {
      root!.unmount();
    });
    root = null;
  }
  if (container) {
    container.remove();
    container = null;
  }
  mockMeProfile = null;
  vi.restoreAllMocks();
});

async function renderAccountsPage(): Promise<HTMLDivElement> {
  container = document.createElement('div');
  document.body.appendChild(container);
  root = createRoot(container);
  await act(async () => {
    root!.render(
      <MantineProvider>
        <MemoryRouter initialEntries={['/me/accounts']}>
          <Routes>
            <Route element={<Outlet context={{ refreshTick: 0 }} />}>
              <Route path="/me/accounts" element={<PersonalAccountsPage />} />
            </Route>
          </Routes>
        </MemoryRouter>
      </MantineProvider>,
    );
  });
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
  return container;
}

function getInputByLabel(rootEl: HTMLElement, labelText: string): HTMLInputElement {
  const labels = Array.from(rootEl.querySelectorAll('label'));
  const target = labels.find((l) => l.textContent?.trim() === labelText);
  if (!target) throw new Error(`label not found: ${labelText}`);
  const id = target.getAttribute('for');
  const input = id ? (document.getElementById(id) as HTMLInputElement | null) : null;
  if (!input) throw new Error(`input not found for label: ${labelText}`);
  return input;
}

async function selectMantineOption(rootEl: HTMLElement, labelText: string, optionText: string) {
  const input = getInputByLabel(rootEl, labelText);
  await act(async () => {
    input.click();
  });
  const options = Array.from(document.querySelectorAll('[role="option"]'));
  const match = options.find((el) => el.textContent?.includes(optionText));
  if (!match) {
    throw new Error(
      `option "${optionText}" not found under "${labelText}". Available: ${options.map((o) => o.textContent).join(' | ')}`,
    );
  }
  await act(async () => {
    (match as HTMLElement).click();
  });
}

describe('PersonalAccountsPage manual assignment filtering & invalid notices', () => {
  const now = Date.now();
  const host: PersonalHost = {
    host_id: 'host-1',
    hostname: 'dev-box',
    os: 'linux',
    arch: 'amd64',
    agent_version: '0.1.5',
    channel: 'stable',
    first_seen: now - 86400_000,
    last_heartbeat: now - 5_000,
    last_event_at: now - 10_000,
    online_status: 'online',
    clock_offset: 0,
    clock_skew_warning: false,
    rejected_count: 0,
    corrected_count: 0,
    update_status: 'ok',
    parse_errors: {},
    pending: 0,
    backfilling: false,
  };

  const openAIAPI: PersonalAccount = {
    id: 10,
    key: 'api|https://router.example.invalid/v1|',
    provider: 'openai',
    kind: 'api',
    label: 'https://router.example.invalid/v1',
    plan_tier: '',
    first_seen: now - 86400_000,
    last_seen: now - 10_000,
    last_used_at: now - 10_000,
    clients: ['codex'],
    quota_pools: [],
    ever_shared: true,
    active_shares: [],
  };

  const googleLogin: PersonalAccount = {
    id: 20,
    key: 'login|google|alice@example.invalid|',
    provider: 'google',
    kind: 'login',
    label: 'alice@example.invalid',
    plan_tier: 'ultra',
    first_seen: now - 86400_000,
    last_seen: now - 10_000,
    last_used_at: now - 10_000,
    clients: ['antigravity-cli'],
    quota_pools: ['gemini-5h', 'gemini-weekly'],
    ever_shared: false,
    active_shares: [],
  };

  const anthropicAPI: PersonalAccount = {
    id: 30,
    key: 'api|https://anth.example.invalid/v1|sk-a-1234abcd',
    provider: 'anthropic',
    kind: 'api',
    label: 'https://anth.example.invalid/v1 sk-a-1234abcd',
    plan_tier: '',
    first_seen: now - 86400_000,
    last_seen: now - 10_000,
    last_used_at: now - 10_000,
    clients: ['claude-code'],
    quota_pools: [],
    ever_shared: false,
    active_shares: [],
  };

  it('shows invalid assignment notice, disables account select when no provider-matching account exists, and explains Antigravity App v0.1.5+ path', async () => {
    mockMeProfile = {
      id: 'usr_1',
      name: 'Alice',
      created_at: now - 86400_000,
      host_count: 1,
      pool_count: 1,
      unshared_new_accounts_count: 0,
      unknown_events_count: 4257,
      invalid_assignments_count: 1,
      invalid_manual_events_count: 3370,
    };
    const invalidRule: AccountAssignment = {
      id: 99,
      host_id: 'host-1',
      client: 'antigravity-app',
      valid_from: now - 7 * 86400_000,
      valid_to: now,
      account_id: openAIAPI.id,
      account_key: openAIAPI.key,
      account_label: openAIAPI.label,
      provider: 'openai',
      kind: 'api',
      created_at: now - 3600_000,
      valid: false,
      invalid_reason: 'provider_mismatch',
    };

    vi.spyOn(api, 'getMeAccounts').mockResolvedValue({ accounts: [openAIAPI] });
    vi.spyOn(api, 'getMeHosts').mockResolvedValue({ hosts: [host] });
    vi.spyOn(api, 'getMeAssignments').mockResolvedValue({ assignments: [invalidRule] });

    const el = await renderAccountsPage();

    // 1. 个人页提示失效条数
    const notice = el.querySelector('[data-testid="invalid-assignments-notice"]');
    expect(notice).not.toBeNull();
    expect(notice!.textContent).toContain('有 1 条指定因厂商不匹配已失效，可重新指定');
    expect(notice!.textContent).toContain('3,370');

    // 2. 既有规则列表保留原记录并标示“已失效 · 厂商不匹配”
    const invalidBadge = el.querySelector('[data-testid="assignment-invalid-badge"]');
    expect(invalidBadge).not.toBeNull();
    expect(invalidBadge!.textContent).toContain('已失效 · 厂商不匹配');

    // 3. 切换到 Antigravity App：用户只有 OpenAI API 账号 -> 下拉禁用、提交禁用，并给出 v0.1.5+ 指引
    await selectMantineOption(el, '客户端', 'Antigravity App');

    const accountInput = getInputByLabel(el, '指定给账号');
    expect(accountInput.disabled).toBe(true);
    const submitBtn = el.querySelector('button[type="submit"]') as HTMLButtonElement | null;
    expect(submitBtn?.disabled).toBe(true);

    const hint = el.querySelector('[data-testid="no-compatible-account-hint"]');
    expect(hint).not.toBeNull();
    expect(hint!.textContent).toContain('v0.1.5+');
    expect(hint!.textContent).toContain('重启 Antigravity App');

    // 4. 切换到 Codex：OpenAI API 账号自动成为可选账号并恢复提交可用
    await selectMantineOption(el, '客户端', 'Codex');

    expect(getInputByLabel(el, '指定给账号').disabled).toBe(false);
    expect(getInputByLabel(el, '指定给账号').value).toContain('https://router.example.invalid/v1');
    expect(el.querySelector('[data-testid="no-compatible-account-hint"]')).toBeNull();
    expect((el.querySelector('button[type="submit"]') as HTMLButtonElement | null)?.disabled).toBe(false);
  });

  it('filters account dropdown options to only matching provider accounts for each client', async () => {
    mockMeProfile = {
      id: 'usr_1',
      name: 'Alice',
      created_at: now - 86400_000,
      host_count: 1,
      pool_count: 0,
      unshared_new_accounts_count: 0,
      unknown_events_count: 5,
      invalid_assignments_count: 0,
      invalid_manual_events_count: 0,
    };

    vi.spyOn(api, 'getMeAccounts').mockResolvedValue({
      accounts: [openAIAPI, googleLogin, anthropicAPI],
    });
    vi.spyOn(api, 'getMeHosts').mockResolvedValue({ hosts: [host] });
    vi.spyOn(api, 'getMeAssignments').mockResolvedValue({ assignments: [] });

    const el = await renderAccountsPage();

    // 默认客户端 claude-code -> 只应列出 Anthropic 账号
    const accInput = getInputByLabel(el, '指定给账号');
    await act(async () => {
      accInput.click();
    });
    const claudeOptions = Array.from(document.querySelectorAll('[role="option"]')).map((o) => o.textContent || '');
    expect(claudeOptions.some((t) => t.includes('anth.example.invalid'))).toBe(true);
    expect(claudeOptions.some((t) => t.includes('alice@example.invalid'))).toBe(false);
    expect(claudeOptions.some((t) => t.includes('router.example.invalid'))).toBe(false);

    // 切换到 Antigravity App -> 只应列出 Google 登录账号，不含 OpenAI API 与 Anthropic API
    await selectMantineOption(el, '客户端', 'Antigravity App');
    expect(getInputByLabel(el, '指定给账号').value).toContain('alice@example.invalid');
    await act(async () => {
      getInputByLabel(el, '指定给账号').click();
    });
    const appOptions = Array.from(document.querySelectorAll('[role="option"]')).map((o) => o.textContent || '');
    expect(appOptions.some((t) => t.includes('alice@example.invalid'))).toBe(true);
    expect(appOptions.some((t) => t.includes('router.example.invalid'))).toBe(false);
    expect(appOptions.some((t) => t.includes('anth.example.invalid'))).toBe(false);
  });

  it('shows 随拼车池：<档位> for actively shared accounts instead of manual tier selector', async () => {
    mockMeProfile = {
      id: 'usr_1',
      name: 'Alice',
      created_at: now - 86400_000,
      host_count: 1,
      pool_count: 1,
      unshared_new_accounts_count: 0,
      unknown_events_count: 0,
      invalid_assignments_count: 0,
      invalid_manual_events_count: 0,
    };
    const sharedGoogle: PersonalAccount = {
      ...googleLogin,
      id: 21,
      key: 'login|google|shared@example.invalid|',
      label: 'shared@example.invalid',
      quota_tier: 'antigravity-ultra-20x',
      quota_tier_source: 'pool',
      ever_shared: true,
      active_shares: [
        {
          share_id: 501,
          pool_id: 'pol_1',
          pool_name: '示例拼车池',
          pool_quota_tier: 'antigravity-ultra-20x',
          pool_quota_tier_label: 'Ultra 20x',
          valid_from: now - 3600_000,
          start_resolved: true,
        },
      ],
    };

    vi.spyOn(api, 'getMeAccounts').mockResolvedValue({
      accounts: [sharedGoogle, googleLogin],
    });
    vi.spyOn(api, 'getMeHosts').mockResolvedValue({ hosts: [host] });
    vi.spyOn(api, 'getMeAssignments').mockResolvedValue({ assignments: [] });

    const el = await renderAccountsPage();
    expect(el.textContent).toContain('随拼车池：Ultra 20x');
    expect(el.textContent).toContain('示例拼车池');
  });
});
