import { describe, expect, it } from 'vitest';
import type { CycleQuotaValue, QuotaRefCatalog } from '../api/types';
import {
  ambiguousTierHint,
  buildTierLabelMap,
  coverageHintText,
  formatCoveragePercent,
  formatRefUSD,
  tiersForProvider,
} from './quotaValue';

describe('quotaValue formatting & helpers', () => {
  it('formats reference USD cleanly without false precision', () => {
    expect(formatRefUSD(2400)).toBe('$2,400');
    expect(formatRefUSD(1320.4)).toBe('$1,320');
    expect(formatRefUSD(600)).toBe('$600');
    expect(formatRefUSD(12.5)).toBe('$12.5');
    expect(formatRefUSD(5)).toBe('$5');
    expect(formatRefUSD(3.75)).toBe('$3.75');
    expect(formatRefUSD(0)).toBe('$0');
  });

  it('formats coverage percentages and preserves >100% distinction', () => {
    expect(formatCoveragePercent(20.4)).toBe('20%');
    expect(formatCoveragePercent(87.6)).toBe('88%');
    expect(formatCoveragePercent(100)).toBe('100%');
    expect(formatCoveragePercent(100.3)).toBe('100.3%');
    expect(formatCoveragePercent(118.2)).toBe('118%');
  });

  it('returns appropriate coverage hints for low, normal, over_100, and hidden', () => {
    const base: CycleQuotaValue = {
      tier_id: 'antigravity-ultra-20x',
      tier_label: 'Google AI Ultra 20x',
      tier_source: 'manual',
      total_usd: 2400,
      used_usd: 600,
      as_of: '2026-12-02',
      coverage_shown: true,
      coverage_ratio: 0.2,
      coverage_percent: 20,
      coverage_status: 'low',
    };
    expect(coverageHintText(base)).toContain('家庭组成员');
    expect(coverageHintText({ ...base, coverage_status: 'normal', coverage_percent: 88 })).toBeNull();
    expect(coverageHintText({ ...base, coverage_status: 'over_100', coverage_percent: 118 })).toContain('偏低');
    expect(coverageHintText({ ...base, coverage_shown: false, coverage_status: 'used_too_small' })).toBeNull();
  });

  it('filters catalog tiers by provider and detects ambiguous observed plan_tiers', () => {
    const catalog: QuotaRefCatalog = {
      updated_at: '2026-12-02',
      tiers: [
        {
          id: 'antigravity-pro',
          provider: 'google',
          clients: ['antigravity-cli', 'antigravity-app'],
          label: 'Google AI Pro',
          short_label: 'Pro',
        },
        {
          id: 'antigravity-ultra-20x',
          provider: 'google',
          clients: ['antigravity-cli', 'antigravity-app'],
          label: 'Google AI Ultra 20x',
          short_label: 'Ultra 20x',
        },
        {
          id: 'claude-max',
          provider: 'anthropic',
          clients: ['claude-code'],
          label: 'Claude Max',
          short_label: 'Max',
        },
        {
          id: 'codex-pro-100',
          provider: 'openai',
          clients: ['codex'],
          label: 'ChatGPT Pro 100',
          short_label: 'Pro 100',
        },
      ],
      entries: [],
    };
    expect(tiersForProvider(catalog, 'google')).toHaveLength(2);
    expect(tiersForProvider(catalog, 'anthropic')).toHaveLength(1);
    expect(tiersForProvider(catalog, 'openai')).toHaveLength(1);
    expect(buildTierLabelMap(catalog)['antigravity-ultra-20x']).toBe('Google AI Ultra 20x');

    expect(ambiguousTierHint('google', 'Google AI Ultra', '')).toContain('5x / 20x');
    expect(ambiguousTierHint('google', 'Google AI Ultra', 'antigravity-ultra-20x')).toBeNull();
    expect(ambiguousTierHint('google', 'Google AI Pro', 'antigravity-pro')).toBeNull();
    expect(ambiguousTierHint('openai', 'pro', '')).toContain('Pro 100 / 200 / 500');
    expect(ambiguousTierHint('openai', 'business', '')).toContain('Standard / Premium');
    expect(ambiguousTierHint('anthropic', 'team', '')).toContain('Standard / Premium');
    expect(ambiguousTierHint('anthropic', 'ultra', '')).toBeNull();
  });
});
