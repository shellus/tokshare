import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MantineProvider } from '@mantine/core';
import { MemoryRouter, Outlet, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../api/client';
import type { PersonalAccount } from '../api/types';
import { buildAccountMetaMap } from '../utils/accountLabel';
import { AccountDisplay } from './AccountDisplay';
import PersonalSharesPage from '../pages/personal/PersonalSharesPage';

vi.mock('../context/SessionContext', () => ({
  useSession: () => ({
    session: { type: 'user', user: { id: 'usr_1', name: 'Alice', username: 'alice', has_password: true, created_at: 1 } },
    meProfile: null,
    refreshPersonalMeta: vi.fn().mockResolvedValue(undefined),
  }),
}));

// jsdom polyfills required by Mantine Select / ScrollArea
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
  vi.restoreAllMocks();
});

async function renderIntoDom(element: JSX.Element): Promise<HTMLDivElement> {
  container = document.createElement('div');
  document.body.appendChild(container);
  root = createRoot(container);
  await act(async () => {
    root!.render(<MantineProvider>{element}</MantineProvider>);
  });
  return container;
}

describe('AccountDisplay component', () => {
  it('renders visually distinct provider badges and clients for same-email openai and google accounts', async () => {
    const accounts: PersonalAccount[] = [
      {
        id: 1,
        key: 'login|google|dual@example.invalid|',
        provider: 'google',
        kind: 'login',
        label: 'dual@example.invalid',
        plan_tier: 'ultra',
        first_seen: 1764000000000,
        last_seen: 1764575000000,
        last_used_at: 1764575000000,
        clients: ['antigravity-cli'],
        quota_pools: ['gemini-5h', 'gemini-weekly'],
        ever_shared: false,
        active_shares: [],
      },
      {
        id: 2,
        key: 'login|openai|dual@example.invalid|',
        provider: 'openai',
        kind: 'login',
        label: 'dual@example.invalid',
        plan_tier: 'plus',
        first_seen: 1764000000000,
        last_seen: 1764575000000,
        last_used_at: 1764575000000,
        clients: ['codex'],
        quota_pools: ['codex-5h', 'codex-weekly'],
        ever_shared: false,
        active_shares: [],
      },
    ];
    const metaMap = buildAccountMetaMap(accounts);

    const el = await renderIntoDom(
      <div>
        <div data-testid="acc-google">
          <AccountDisplay account={accounts[0]} metaMap={metaMap} showQuotaPools />
        </div>
        <div data-testid="acc-openai">
          <AccountDisplay account={accounts[1]} metaMap={metaMap} showQuotaPools />
        </div>
      </div>,
    );

    const gNode = el.querySelector('[data-testid="acc-google"]')!;
    const oNode = el.querySelector('[data-testid="acc-openai"]')!;

    expect(gNode.textContent).toContain('Google');
    expect(gNode.textContent).toContain('登录账号');
    expect(gNode.textContent).toContain('Antigravity CLI');
    expect(gNode.textContent).toContain('Gemini 5 小时限额');
    expect(gNode.textContent).toContain('dual@example.invalid');
    expect(gNode.querySelector('.provider-google')).not.toBeNull();

    expect(oNode.textContent).toContain('OpenAI');
    expect(oNode.textContent).toContain('登录账号');
    expect(oNode.textContent).toContain('Codex');
    expect(oNode.textContent).toContain('Codex 5 小时限额');
    expect(oNode.textContent).toContain('dual@example.invalid');
    expect(oNode.querySelector('.provider-openai')).not.toBeNull();

    // 视觉呈现与文案明显不同
    expect(gNode.innerHTML).not.toBe(oNode.innerHTML);
  });

  it('renders provider, API badge, client, and no-quota-pool indicator for API accounts', async () => {
    const apiAcc: PersonalAccount = {
      id: 3,
      key: 'api|https://relay.example.invalid/v1|sk-r-a1b2c3d4',
      provider: 'openai',
      kind: 'api',
      label: 'https://relay.example.invalid/v1 sk-r-a1b2c3d4',
      plan_tier: '',
      first_seen: 1764000000000,
      last_seen: 1764575000000,
      last_used_at: 1764575000000,
      clients: ['codex'],
      quota_pools: [],
      ever_shared: false,
      active_shares: [],
    };
    const metaMap = buildAccountMetaMap([apiAcc]);

    const el = await renderIntoDom(
      <AccountDisplay account={apiAcc} metaMap={metaMap} showQuotaPools />,
    );

    expect(el.textContent).toContain('OpenAI');
    expect(el.textContent).toContain('API');
    expect(el.textContent).toContain('Codex');
    expect(el.textContent).toContain('https://relay.example.invalid/v1 sk-r-a1b2c3d4');
    expect(el.textContent).toContain('无官方额度池');
    expect(el.querySelector('.provider-openai')).not.toBeNull();
    expect(el.querySelector('.kind-api')).not.toBeNull();
  });
});

describe('PersonalSharesPage API account share warning', () => {
  it('shows quota pools and recent usage for login account, and displays warning when API account is selected', async () => {
    const now = Date.now();
    const apiAcc: PersonalAccount = {
      id: 101,
      key: 'api|https://relay.example.invalid/v1|sk-p-a1b2c3d4',
      provider: 'openai',
      kind: 'api',
      label: 'https://relay.example.invalid/v1 sk-p-a1b2c3d4',
      plan_tier: '',
      first_seen: now - 3 * 86400_000,
      last_seen: now - 60_000,
      last_used_at: now - 5 * 60_000,
      clients: ['codex'],
      quota_pools: [],
      recent_usage: {
        events: 12,
        input: 100_000,
        cache_read: 200_000,
        cache_write_5m: 0,
        cache_write_1h: 0,
        output: 40_000,
        reasoning: 5_000,
        total_tokens: 340_000,
        cost_usd: 4.5,
        unpriced_events: 0,
        unpriced_tokens: 0,
      },
      ever_shared: false,
      active_shares: [],
    };
    const googleAcc: PersonalAccount = {
      id: 102,
      key: 'login|google|alice@example.invalid|',
      provider: 'google',
      kind: 'login',
      label: 'alice@example.invalid',
      plan_tier: 'ultra',
      first_seen: now - 5 * 86400_000,
      last_seen: now - 60_000,
      last_used_at: now - 2 * 60_000,
      clients: ['antigravity-cli'],
      quota_pools: ['gemini-5h', 'gemini-weekly'],
      recent_usage: {
        events: 24,
        input: 300_000,
        cache_read: 500_000,
        cache_write_5m: 0,
        cache_write_1h: 0,
        output: 200_000,
        reasoning: 10_000,
        total_tokens: 1_000_000,
        cost_usd: 12.8,
        unpriced_events: 0,
        unpriced_tokens: 0,
      },
      ever_shared: false,
      active_shares: [],
    };

    vi.spyOn(api, 'getMePools').mockResolvedValue({
      pools: [
        {
          pool_id: 'pol_1',
          pool_name: 'Antigravity 拼车池',
          nickname: 'Alice',
          joined_at: now - 86400_000,
          left_at: null,
          active: true,
          active_share_count: 0,
          is_owner: true,
        },
      ],
    });
    // 将 API 账号排在第一位，初始选中即触发 API 共享提示
    vi.spyOn(api, 'getMeAccounts').mockResolvedValue({
      accounts: [apiAcc, googleAcc],
    });
    vi.spyOn(api, 'getMeShares').mockResolvedValue({ shares: [] });

    const el = await renderIntoDom(
      <MemoryRouter initialEntries={['/me/shares']}>
        <Routes>
          <Route element={<Outlet context={{ refreshTick: 0 }} />}>
            <Route path="/me/shares" element={<PersonalSharesPage />} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    // 等待异步请求完成
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    const preview = el.querySelector('[data-testid="share-account-preview"]');
    expect(preview).not.toBeNull();
    expect(preview!.textContent).toContain('OpenAI');
    expect(preview!.textContent).toContain('API');
    expect(preview!.textContent).toContain('Codex');
    expect(preview!.textContent).toContain('340.0K Token');
    expect(preview!.textContent).toContain('$4.50');
    expect(preview!.textContent).toContain('无官方额度池');

    const warning = el.querySelector('[data-testid="share-account-warning"]');
    expect(warning).not.toBeNull();
    expect(warning!.textContent).toContain('这是一个 API 账号，没有官方额度池');
    expect(warning!.textContent).toContain('不参与官方周期份额');

    // 确认只提示不禁止：提交按钮仍可用
    const submitBtn = el.querySelector('button[type="submit"]') as HTMLButtonElement | null;
    expect(submitBtn).not.toBeNull();
    expect(submitBtn!.disabled).toBe(false);
    expect(submitBtn!.textContent).toContain('仍要共享此 API 账号');
  });

  it('shows localized quota pools and hides warning for a login account with quota pools', async () => {
    const now = Date.now();
    const googleAcc: PersonalAccount = {
      id: 102,
      key: 'login|google|alice@example.invalid|',
      provider: 'google',
      kind: 'login',
      label: 'alice@example.invalid',
      plan_tier: 'ultra',
      first_seen: now - 5 * 86400_000,
      last_seen: now - 60_000,
      last_used_at: now - 2 * 60_000,
      clients: ['antigravity-cli'],
      quota_pools: ['gemini-5h', 'gemini-weekly'],
      recent_usage: {
        events: 24,
        input: 300_000,
        cache_read: 500_000,
        cache_write_5m: 0,
        cache_write_1h: 0,
        output: 200_000,
        reasoning: 10_000,
        total_tokens: 1_000_000,
        cost_usd: 12.8,
        unpriced_events: 0,
        unpriced_tokens: 0,
      },
      ever_shared: false,
      active_shares: [],
    };

    vi.spyOn(api, 'getMePools').mockResolvedValue({
      pools: [
        {
          pool_id: 'pol_1',
          pool_name: 'Antigravity 拼车池',
          nickname: 'Alice',
          joined_at: now - 86400_000,
          left_at: null,
          active: true,
          active_share_count: 0,
          is_owner: true,
        },
      ],
    });
    vi.spyOn(api, 'getMeAccounts').mockResolvedValue({ accounts: [googleAcc] });
    vi.spyOn(api, 'getMeShares').mockResolvedValue({ shares: [] });

    const el = await renderIntoDom(
      <MemoryRouter initialEntries={['/me/shares']}>
        <Routes>
          <Route element={<Outlet context={{ refreshTick: 0 }} />}>
            <Route path="/me/shares" element={<PersonalSharesPage />} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });

    const preview = el.querySelector('[data-testid="share-account-preview"]');
    expect(preview).not.toBeNull();
    expect(preview!.textContent).toContain('Google');
    expect(preview!.textContent).toContain('登录账号');
    expect(preview!.textContent).toContain('Antigravity CLI');
    expect(preview!.textContent).toContain('Gemini 5 小时限额');
    expect(preview!.textContent).toContain('Gemini 周限额');
    expect(preview!.textContent).toContain('1.00M Token');
    expect(el.querySelector('[data-testid="share-account-warning"]')).toBeNull();
  });
});
