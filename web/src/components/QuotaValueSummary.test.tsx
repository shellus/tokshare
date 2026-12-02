import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MantineProvider } from '@mantine/core';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Cycle } from '../api/types';
import { QuotaValueSummary } from './QuotaValueSummary';

let container: HTMLDivElement;
let root: Root;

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
  container = document.createElement('div');
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => {
    root.unmount();
  });
  container.remove();
});

function renderSummary(cycle: Cycle) {
  act(() => {
    root.render(
      <MantineProvider>
        <div data-slot="root">
          <QuotaValueSummary cycle={cycle} />
        </div>
      </MantineProvider>,
    );
  });
  return container.querySelector('[data-slot="root"]')?.textContent || '';
}

function makeCycle(partial: Partial<Cycle> = {}): Cycle {
  return {
    id: 'cyc-1',
    quota_group_id: 'login|google|alice@example.invalid|',
    quota_group_name: 'alice@example.invalid',
    provider: 'google',
    quota_pool: 'gemini-weekly',
    starts_at: 1764000000000,
    ends_at: 1764604800000,
    reset_at: 1764604800000,
    status: 'active',
    used_fraction: 0.5,
    used_percent: 50,
    observation_count: 5,
    reported_usd: 240,
    tokens: {
      input: 0,
      cache_read: 0,
      cache_write_5m: 0,
      cache_write_1h: 0,
      output: 24_000_000,
      reasoning: 0,
    },
    event_count: 10,
    k_status: 'unavailable',
    k_sample_count: 0,
    gap_usd: 0,
    gap_share: 0,
    complete: true,
    ...partial,
  };
}

describe('QuotaValueSummary', () => {
  it('renders nothing when cycle has no quota_value', () => {
    const text = renderSummary(makeCycle({ quota_value: undefined }));
    expect(text).toBe('');
  });

  it('renders reference USD, date, low coverage and family-group hint', () => {
    const text = renderSummary(
      makeCycle({
        quota_value: {
          tier_id: 'antigravity-ultra-20x',
          tier_label: 'Google AI Ultra 20x',
          tier_source: 'manual',
          total_usd: 2400,
          used_usd: 1200,
          range_min_usd: 1600,
          range_max_usd: 2200,
          as_of: '2026-12-02',
          coverage_shown: true,
          coverage_ratio: 0.2,
          coverage_percent: 20,
          coverage_status: 'low',
          sources: [{ label: 'ModelDial', url: 'https://modeldial.com' }],
        },
      }),
    );

    expect(text).toContain('已用约 $1,200');
    expect(text).toContain('总额约 $2,400');
    expect(text).toContain('社区实测参考，2026-12-02');
    expect(text).toContain('tokshare 统计到约 20% 的消耗');
    expect(text).toContain('其余可能来自家庭组成员或未安装客户端的设备');
  });

  it('hides coverage when used_fraction is too small', () => {
    const text = renderSummary(
      makeCycle({
        used_fraction: 0.02,
        used_percent: 2,
        quota_value: {
          tier_id: 'antigravity-pro',
          tier_label: 'Google AI Pro',
          tier_source: 'auto',
          total_usd: 120,
          used_usd: 2.4,
          as_of: '2026-12-02',
          coverage_shown: false,
          coverage_status: 'used_too_small',
        },
      }),
    );

    expect(text).toContain('总额约 $120');
    expect(text).not.toContain('tokshare 统计到约');
  });

  it('displays >100% coverage honestly with low-reference hint', () => {
    const text = renderSummary(
      makeCycle({
        quota_pool: '3p-weekly',
        reported_usd: 30,
        quota_value: {
          tier_id: 'antigravity-ultra-20x',
          tier_label: 'Google AI Ultra 20x',
          tier_source: 'manual',
          total_usd: 50,
          used_usd: 25,
          as_of: '2026-12-02',
          coverage_shown: true,
          coverage_ratio: 1.2,
          coverage_percent: 120,
          coverage_status: 'over_100',
        },
      }),
    );

    expect(text).toContain('tokshare 统计到约 120% 的消耗');
    expect(text).toContain('参考值可能偏低');
  });
});
