import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MantineProvider } from '@mantine/core';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../api/client';
import type { SessionResponse } from '../api/types';
import { AppShellLayout } from './AppShellLayout';
import WorkspaceShell from './WorkspaceShell';
import JoinPoolPage from '../pages/JoinPoolPage';

let mockSession: SessionResponse | null = null;

vi.mock('../context/SessionContext', () => ({
  useSession: () => ({
    session: mockSession,
    health: { ok: true, version: '0.1.9', self_register: true },
    meProfile: {
      id: 'usr_1',
      name: '阿杰',
      created_at: 1,
      host_count: 1,
      pool_count: 0,
      unshared_new_accounts_count: 0,
      unknown_events_count: 0,
    },
    myPools: [],
    loading: false,
    refreshSession: vi.fn().mockResolvedValue(mockSession),
    refreshPersonalMeta: vi.fn().mockResolvedValue(undefined),
    logout: vi.fn().mockResolvedValue(undefined),
  }),
}));

beforeEach(() => {
  (globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  mockSession = {
    type: 'user',
    site_admin: false,
    user: { id: 'usr_1', name: '阿杰', username: 'ajie', has_password: true, created_at: 1 },
  };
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

async function mount(node: JSX.Element): Promise<HTMLDivElement> {
  container = document.createElement('div');
  document.body.appendChild(container);
  root = createRoot(container);
  await act(async () => {
    root!.render(<MantineProvider>{node}</MantineProvider>);
  });
  await act(async () => {
    await Promise.resolve();
  });
  return container;
}

describe('Top-left tokshare brand links always navigate to homepage /', () => {
  it('links WorkspaceShell brand-btn to / for logged-in users', async () => {
    const el = await mount(
      <MemoryRouter initialEntries={['/me']}>
        <Routes>
          <Route element={<WorkspaceShell />}>
            <Route path="/me" element={<div>个人概览</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );

    const brandLink = el.querySelector('header a.brand-btn');
    expect(brandLink).not.toBeNull();
    expect(brandLink?.textContent).toContain('tokshare');
    expect(brandLink?.getAttribute('href')).toBe('/');
  });

  it('links JoinPoolPage brand-btn to / even when logged in', async () => {
    vi.spyOn(api, 'getInviteInfo').mockResolvedValue({
      pool_name: '测试拼车池',
      member_count: 3,
    });

    const el = await mount(
      <MemoryRouter initialEntries={['/join/ABCD1234EFGH']}>
        <Routes>
          <Route path="/join/:poolKey" element={<JoinPoolPage />} />
        </Routes>
      </MemoryRouter>,
    );

    const brandLink = el.querySelector('header a.brand-btn');
    expect(brandLink).not.toBeNull();
    expect(brandLink?.textContent).toContain('tokshare');
    expect(brandLink?.getAttribute('href')).toBe('/');
  });

  it('links AppShellLayout brand-btn to /', async () => {
    const el = await mount(
      <MemoryRouter initialEntries={['/site-admin']}>
        <AppShellLayout
          spaceLabel="站点管理"
          sectionTitle="站点管理"
          navItems={[{ to: '/site-admin', label: '概览', icon: null, end: true }]}
          onLogout={vi.fn()}
        >
          <div>内容</div>
        </AppShellLayout>
      </MemoryRouter>,
    );

    const brandLink = el.querySelector('header a.brand-btn');
    expect(brandLink).not.toBeNull();
    expect(brandLink?.textContent).toContain('tokshare');
    expect(brandLink?.getAttribute('href')).toBe('/');
  });
});
