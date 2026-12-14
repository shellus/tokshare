import type { AppliedQuotaWeight, Cycle } from '../api/types';
import { getMemberColor } from './memberColors';

export function formatAppliedWeights(weights?: AppliedQuotaWeight[]): string {
  if (!weights || weights.length === 0) return '';
  return weights
    .map((w) => {
      const wStr = Number.isInteger(w.weight) ? `${w.weight}×` : `${w.weight.toFixed(1)}×`;
      return `${w.model} ${wStr}`;
    })
    .join('、');
}

export interface ShareBarSegment {
  key: string;
  kind: 'member' | 'gap';
  label: string;
  userId?: string;
  share: number; // 0..1
  widthPct: number; // 0..100
  usd: number;
  quotaUsd?: number;
  color?: string;
}

export interface ShareBarComputation {
  segments: ShareBarSegment[];
  hasData: boolean;
  gapEstimated: boolean;
  gapShare: number;
  gapUsd: number;
  totalSharePct: number;
  basisNote: string;
}

/**
 * 根据 Cycle 计算份额条分段（成员纯色块 + 未上报缺口斜纹块）。
 * 严格遵循 docs/dev-spec/cycles.md 的口径与诚实标注原则。
 */
export function computeCycleShareBar(
  cycle: Pick<
    Cycle,
    | 'members'
    | 'reported_usd'
    | 'quota_usd'
    | 'quota_weighted'
    | 'applied_weights'
    | 'gap_usd'
    | 'gap_share'
    | 'k_status'
    | 'k_sample_count'
    | 'gap_noise_suppressed'
    | 'unknown_window'
  >,
): ShareBarComputation {
  if (cycle.unknown_window) {
    return {
      segments: [],
      hasData: false,
      gapEstimated: false,
      gapShare: 0,
      gapUsd: 0,
      totalSharePct: 0,
      basisNote: '未知窗口长度，不计算成员份额与缺口。',
    };
  }

  const members = (cycle.members || []).filter((m) => m.share > 0 || m.usd > 0 || m.event_count > 0);
  const gapEstimated = cycle.k_status === 'calibrated';
  const rawGapShare = gapEstimated && cycle.gap_share > 0 ? Math.min(1, Math.max(0, cycle.gap_share)) : 0;

  // 若 share 已由服务端提供则直接使用，否则按额度等值（未加权时为 reported_usd）+ gap_usd 回退计算
  const totalProvidedShare =
    members.reduce((sum, m) => sum + Math.max(0, m.share || 0), 0) + rawGapShare;
  const reportedBase = cycle.quota_weighted && cycle.quota_usd !== undefined ? cycle.quota_usd : cycle.reported_usd || 0;
  const fallbackDenom = reportedBase + (gapEstimated ? Math.max(0, cycle.gap_usd || 0) : 0);

  const segments: ShareBarSegment[] = [];

  for (const m of members) {
    let share = Math.max(0, m.share || 0);
    const memberBase = cycle.quota_weighted && m.quota_usd !== undefined ? m.quota_usd : m.usd || 0;
    if (totalProvidedShare <= 0 && fallbackDenom > 0) {
      share = Math.max(0, memberBase) / fallbackDenom;
    }
    if (share <= 0) continue;
    segments.push({
      key: `member:${m.user_id}`,
      kind: 'member',
      label: m.nickname || m.user_id,
      userId: m.user_id,
      share,
      widthPct: 0,
      usd: m.usd || 0,
      quotaUsd: cycle.quota_weighted ? m.quota_usd : undefined,
      color: getMemberColor(m.user_id),
    });
  }

  let effectiveGapShare = rawGapShare;
  if (totalProvidedShare <= 0 && gapEstimated && fallbackDenom > 0 && cycle.gap_usd > 0) {
    effectiveGapShare = cycle.gap_usd / fallbackDenom;
  }

  if (effectiveGapShare > 0) {
    segments.push({
      key: 'gap',
      kind: 'gap',
      label: '未上报（估算）',
      share: effectiveGapShare,
      widthPct: 0,
      usd: cycle.gap_usd || 0,
    });
  }

  const sumShare = segments.reduce((acc, s) => acc + s.share, 0);
  if (sumShare > 0) {
    for (const seg of segments) {
      seg.widthPct = (seg.share / sumShare) * 100;
    }
  }

  let basisNote = '';
  if (cycle.k_status === 'insufficient_samples') {
    basisNote = `样本不足（${cycle.k_sample_count}/5），暂不估算未上报缺口；当前份额仅按已上报用量计算。`;
  } else if (cycle.k_status === 'calibrated' && cycle.gap_noise_suppressed) {
    basisNote = '估算缺口低于应有用量的 10%，按噪声归零显示。';
  } else if (cycle.k_status === 'calibrated' && effectiveGapShare > 0) {
    basisNote = '份额分母含已上报折算美元与估算未上报缺口（斜纹段）。';
  } else if (cycle.k_status === 'calibrated') {
    basisNote = '已按 K 校准核对，当前无明显未上报缺口。';
  } else {
    basisNote = '当前未启用 K 校准，份额仅按已上报用量计算。';
  }

  return {
    segments,
    hasData: segments.length > 0,
    gapEstimated,
    gapShare: effectiveGapShare,
    gapUsd: gapEstimated ? Math.max(0, cycle.gap_usd || 0) : 0,
    totalSharePct: sumShare > 0 ? 100 : 0,
    basisNote,
  };
}
