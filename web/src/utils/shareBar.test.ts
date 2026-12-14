import { describe, expect, it } from 'vitest';
import { computeCycleShareBar, formatAppliedWeights } from './shareBar';

const EMPTY_TOKENS = {
  input: 0,
  cache_read: 0,
  cache_write_5m: 0,
  cache_write_1h: 0,
  output: 0,
  reasoning: 0,
};

describe('computeCycleShareBar', () => {
  it('computes member segments + diagonal-hatched gap segment matching cycles.md example', () => {
    // cycles.md example: 18.2, 9.6, 1.1 reported (28.9), gap 6.8 => total 35.7
    const res = computeCycleShareBar({
      k_status: 'calibrated',
      k_sample_count: 10,
      reported_usd: 28.9,
      gap_usd: 6.8,
      gap_share: 6.8 / 35.7,
      members: [
        { user_id: 'u1', nickname: '甲', tokens: EMPTY_TOKENS, usd: 18.2, share: 18.2 / 35.7, event_count: 10 },
        { user_id: 'u2', nickname: '乙', tokens: EMPTY_TOKENS, usd: 9.6, share: 9.6 / 35.7, event_count: 8 },
        { user_id: 'u3', nickname: '丙', tokens: EMPTY_TOKENS, usd: 1.1, share: 1.1 / 35.7, event_count: 2 },
      ],
    });

    expect(res.hasData).toBe(true);
    expect(res.gapEstimated).toBe(true);
    expect(res.segments).toHaveLength(4);
    expect(res.segments[3].kind).toBe('gap');
    const sumWidth = res.segments.reduce((acc, s) => acc + s.widthPct, 0);
    expect(sumWidth).toBeCloseTo(100, 5);
    expect(res.segments[0].widthPct).toBeCloseTo(50.98, 1);
    expect(res.segments[3].widthPct).toBeCloseTo(19.05, 1);
  });

  it('omits gap segment and explains honestly when K has insufficient samples', () => {
    const res = computeCycleShareBar({
      k_status: 'insufficient_samples',
      k_sample_count: 3,
      reported_usd: 30,
      gap_usd: 5, // should be ignored when not calibrated
      gap_share: 0,
      members: [
        { user_id: 'u1', nickname: 'Alice', tokens: EMPTY_TOKENS, usd: 20, share: 2 / 3, event_count: 5 },
        { user_id: 'u2', nickname: 'Bob', tokens: EMPTY_TOKENS, usd: 10, share: 1 / 3, event_count: 3 },
      ],
    });

    expect(res.gapEstimated).toBe(false);
    expect(res.segments.every((s) => s.kind === 'member')).toBe(true);
    expect(res.basisNote).toContain('样本不足（3/5）');
  });

  it('notes noise suppression when gap_noise_suppressed is true', () => {
    const res = computeCycleShareBar({
      k_status: 'calibrated',
      k_sample_count: 8,
      reported_usd: 48,
      gap_usd: 0,
      gap_share: 0,
      gap_noise_suppressed: true,
      members: [
        { user_id: 'u1', nickname: 'Alice', tokens: EMPTY_TOKENS, usd: 48, share: 1, event_count: 12 },
      ],
    });

    expect(res.segments).toHaveLength(1);
    expect(res.basisNote).toContain('低于应有用量的 10%');
  });

  it('returns empty bar with honest note when window is unknown', () => {
    const res = computeCycleShareBar({
      unknown_window: true,
      k_status: 'unavailable',
      k_sample_count: 0,
      reported_usd: 10,
      gap_usd: 0,
      gap_share: 0,
      members: [],
    });

    expect(res.hasData).toBe(false);
    expect(res.segments).toHaveLength(0);
    expect(res.basisNote).toContain('未知窗口');
  });

  it('uses quota_usd while preserving list usd on quota-weighted cycles', () => {
    const res = computeCycleShareBar({
      k_status: 'insufficient_samples',
      k_sample_count: 2,
      reported_usd: 25,
      quota_usd: 45,
      quota_weighted: true,
      applied_weights: [{ model: 'gemini-4-carbon', weight: 3 }],
      gap_usd: 0,
      gap_share: 0,
      members: [
        { user_id: 'uA', nickname: 'Alice', tokens: EMPTY_TOKENS, usd: 10, quota_usd: 30, share: 0, event_count: 5 },
        { user_id: 'uB', nickname: 'Bob', tokens: EMPTY_TOKENS, usd: 15, quota_usd: 15, share: 0, event_count: 5 },
      ],
    });

    expect(res.segments).toHaveLength(2);
    expect(res.segments[0].usd).toBe(10);
    expect(res.segments[0].quotaUsd).toBe(30);
    expect(res.segments[0].share).toBeCloseTo(2 / 3, 4);
    expect(res.segments[1].usd).toBe(15);
    expect(res.segments[1].quotaUsd).toBe(15);
    expect(res.segments[1].share).toBeCloseTo(1 / 3, 4);
    expect(formatAppliedWeights([{ model: 'gemini-4-carbon', weight: 3 }])).toBe('gemini-4-carbon 3×');
  });
});
