import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MantineProvider } from '@mantine/core';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { SessionResponse } from '../api/types';
import { GITHUB_REPO_URL } from '../utils/installCmd';
import AuthPage from './AuthPage';
import HomePage from './HomePage';

let mockSession: SessionResponse | null = { type: 'none', site_admin: false };
let mockLoading = false;
let mockReducedMotion = false;

vi.mock('../context/SessionContext', () => ({
  useSession: () => ({
    session: mockSession,
    health: { ok: true, version: '0.1.5', self_register: true },
    meProfile: null,
    myPools: [],
    loading: mockLoading,
    refreshSession: vi.fn().mockResolvedValue(mockSession),
    refreshPersonalMeta: vi.fn().mockResolvedValue(undefined),
    logout: vi.fn().mockResolvedValue(undefined),
  }),
}));

beforeEach(() => {
  (globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  mockSession = { type: 'none', site_admin: false };
  mockLoading = false;
  mockReducedMotion = false;

  Object.defineProperty(window, 'matchMedia', {
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: query === '(prefers-reduced-motion: reduce)' ? mockReducedMotion : false,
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
  vi.useRealTimers();
  vi.restoreAllMocks();
});

async function renderRoutes(initialPath = '/'): Promise<HTMLDivElement> {
  container = document.createElement('div');
  document.body.appendChild(container);
  root = createRoot(container);
  await act(async () => {
    root!.render(
      <MantineProvider>
        <MemoryRouter initialEntries={[initialPath]}>
          <Routes>
            <Route path="/" element={<HomePage />} />
            <Route path="/login" element={<AuthPage defaultTab="login" />} />
            <Route path="/me" element={<div data-testid="dashboard-sentinel">控制台</div>} />
          </Routes>
        </MemoryRouter>
      </MantineProvider>,
    );
  });
  return container;
}

describe('HomePage brochure & auth state switching', () => {
  it('renders product brochure copy in fixed order without pricing or real install commands when logged out', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch');
    const el = await renderRoutes('/');

    const text = el.textContent || '';
    expect(text).toContain('tokshare');
    expect(text).toContain('每一份 AI 额度，都看得见');

    // Hero live demo synthetic initial frame
    expect(el.querySelector('[data-testid="demo-total-pct"]')?.textContent).toBe('62%');
    expect(text).toContain('Claude Max');
    expect(text).toContain('5h 周期');
    expect(text).toContain('阿杰');
    expect(text).toContain('31%');
    expect(text).toContain('小林');
    expect(text).toContain('18%');
    expect(text).toContain('我');
    expect(text).toContain('13%');

    // Four alternating scenes in fixed order
    const titles = Array.from(el.querySelectorAll('.hp-scene-title')).map((n) => n.textContent?.trim());
    expect(titles).toEqual([
      '共用一个订阅，账算得清',
      '一个人用，也值得装',
      '装上就忘了它',
      '分享什么，你说了算',
    ]);

    // Fixed dark brochure: no theme toggle button on homepage
    expect(el.querySelector('[aria-label*="主题"]')).toBeNull();

    // Closing three blocks
    expect(text).toContain('开源 · 可审计 · 可自己部署');
    expect(text).toContain('客户端代码全部公开，想用自己的服务器也行');
    expect(text).toContain('用户中心一键复制');
    expect(text).toContain('粘贴到终端');
    expect(text).toContain('看板开始出数据');
    expect(text).toContain('Windows');
    expect(text).toContain('macOS');
    expect(text).toContain('Linux');

    // Entry buttons when logged out
    const startLinks = Array.from(el.querySelectorAll('a')).filter((a) =>
      a.textContent?.includes('开始使用'),
    );
    expect(startLinks.length).toBeGreaterThanOrEqual(2);
    for (const link of startLinks) {
      expect(link.getAttribute('href')).toBe('/login');
    }
    expect(text).not.toContain('进入控制台');

    // GitHub links derive from repository URL constant
    const githubLinks = Array.from(el.querySelectorAll(`a[href="${GITHUB_REPO_URL}"]`));
    expect(githubLinks.length).toBeGreaterThanOrEqual(3);

    // No pricing / free / paid claims and no real copyable install commands
    expect(text).not.toMatch(/免费|收费|定价|curl\s+-fsSL|install\.sh|install\.ps1|tokshare\s+install/);

    // Pure frontend demo never calls fetch
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('allows logged-in users to view homepage without redirect and switches CTA to 进入控制台', async () => {
    mockSession = {
      type: 'user',
      site_admin: false,
      user: { id: 'u1', name: '阿杰', username: 'ajie', has_password: true, created_at: 1 },
    };

    const el = await renderRoutes('/');

    expect(el.querySelector('[data-testid="dashboard-sentinel"]')).toBeNull();
    expect(el.querySelector('[data-testid="live-quota-demo"]')).not.toBeNull();

    const consoleLinks = Array.from(el.querySelectorAll('a')).filter((a) =>
      a.textContent?.includes('进入控制台'),
    );
    expect(consoleLinks.length).toBeGreaterThanOrEqual(2);
    for (const link of consoleLinks) {
      expect(link.getAttribute('href')).toBe('/me');
    }
    expect(el.textContent).not.toContain('开始使用');
  });

  it('freezes live demo at 62% when prefers-reduced-motion is enabled', async () => {
    vi.useFakeTimers();
    mockReducedMotion = true;

    const el = await renderRoutes('/');
    expect(el.querySelector('[data-testid="demo-total-pct"]')?.textContent).toBe('62%');

    await act(async () => {
      vi.advanceTimersByTime(10000);
    });
    expect(el.querySelector('[data-testid="demo-total-pct"]')?.textContent).toBe('62%');
  });

  it('renders login form on /login when logged out and redirects to /me when logged in', async () => {
    const elOut = await renderRoutes('/login');
    expect(elOut.textContent).toContain('登录');
    expect(elOut.textContent).toContain('注册');
    expect(elOut.querySelector('[data-testid="dashboard-sentinel"]')).toBeNull();

    await act(async () => {
      root!.unmount();
    });
    root = null;
    container!.remove();
    container = null;

    mockSession = {
      type: 'user',
      site_admin: false,
      user: { id: 'u1', name: '阿杰', username: 'ajie', has_password: true, created_at: 1 },
    };
    const elIn = await renderRoutes('/login');
    expect(elIn.querySelector('[data-testid="dashboard-sentinel"]')).not.toBeNull();
  });
});
