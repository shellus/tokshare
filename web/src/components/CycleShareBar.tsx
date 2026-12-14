import type { Cycle } from '../api/types';
import { formatPercent, formatShareRatio, formatUSD } from '../utils/format';
import { computeCycleShareBar, formatAppliedWeights } from '../utils/shareBar';

interface CycleShareBarProps {
  cycle: Cycle;
  mode: 'pool' | 'personal';
}

/**
 * 周期双层精密仪表条：
 * 1. 上层：官方已用百分比（刻度尺 + 中性/警示色填充）
 * 2. 下层（仅拼车池）：成员份额（固定分类纯色）+ 未上报缺口（45° 斜纹 + 边框），三者一眼可分
 */
export function CycleShareBar({ cycle, mode }: CycleShareBarProps) {
  const usedPct = Math.min(100, Math.max(0, cycle.used_percent ?? cycle.used_fraction * 100));
  const officialBarColor =
    usedPct >= 99.5
      ? 'var(--official-bar-danger)'
      : usedPct >= 80
        ? 'var(--official-bar-warn)'
        : 'var(--official-bar-bg)';

  const shareBar = mode === 'pool' ? computeCycleShareBar(cycle) : null;
  const weightedSummary = cycle.quota_weighted ? formatAppliedWeights(cycle.applied_weights) : '';

  return (
    <div className="cycle-bar-group">
      {/* Layer 1: Official quota meter */}
      <div>
        <div className="cycle-bar-head">
          <span className="text-secondary text-strong">官方已用额度</span>
          <div className="action-row tabular-nums">
            <span className="cycle-bar-pct">{formatPercent(usedPct, 1)}</span>
            <span className="text-caption">观测 {cycle.observation_count} 次</span>
          </div>
        </div>
        <div
          className="official-meter-track"
          role="meter"
          aria-label="官方已用额度百分比"
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Number(usedPct.toFixed(1))}
        >
          <div
            style={{
              width: `${usedPct}%`,
              height: '100%',
              background: officialBarColor,
              transition: 'width 180ms ease',
            }}
          />
          {[25, 50, 75].map((tick) => (
            <div
              key={tick}
              style={{
                position: 'absolute',
                left: `${tick}%`,
                top: 0,
                bottom: 0,
                width: 1,
                background: 'var(--bg-surface)',
                opacity: 0.65,
                pointerEvents: 'none',
              }}
            />
          ))}
        </div>
      </div>

      {/* Layer 2: Pool share & unreported gap (diagonal hatch) */}
      {mode === 'pool' && shareBar && (
        <div>
          <div className="cycle-bar-head">
            <span className="text-secondary text-strong">成员份额与未上报缺口</span>
            <span className="text-caption mono">
              {cycle.quota_weighted && cycle.quota_usd !== undefined
                ? `列表价 ${formatUSD(cycle.reported_usd, true)} · 额度等值 ${formatUSD(cycle.quota_usd, true)}`
                : `已上报 ${formatUSD(cycle.reported_usd, true)}`}
              {cycle.k_status === 'calibrated' && cycle.expected_usd !== undefined
                ? ` · 应有约 ${formatUSD(cycle.expected_usd, true)}`
                : ''}
              {shareBar.gapEstimated && shareBar.gapUsd > 0
                ? ` · 未上报估算 ${formatUSD(shareBar.gapUsd, true)}（${formatShareRatio(shareBar.gapShare)}）`
                : ''}
            </span>
          </div>

          <div className="share-meter-track" aria-label="成员份额与未上报缺口分布">
            {shareBar.hasData ? (
              shareBar.segments.map((seg) => (
                <div
                  key={seg.key}
                  title={
                    seg.kind === 'member' && seg.quotaUsd !== undefined
                      ? `${seg.label}：${formatShareRatio(seg.share)}（额度等值 ${formatUSD(seg.quotaUsd, true)}，列表价 ${formatUSD(seg.usd, true)}）`
                      : `${seg.label}：${formatShareRatio(seg.share)}（${formatUSD(seg.usd, true)}）`
                  }
                  className={seg.kind === 'gap' ? 'gap-hatch' : undefined}
                  style={{
                    width: `${seg.widthPct}%`,
                    minWidth: seg.widthPct > 0 ? 4 : 0,
                    height: '100%',
                    backgroundColor: seg.kind === 'member' ? seg.color : undefined,
                    borderWidth: seg.kind === 'gap' ? '0 0 0 1px' : 0,
                  }}
                />
              ))
            ) : (
              <div
                className="text-caption"
                style={{
                  width: '100%',
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'center',
                }}
              >
                暂无份额数据
              </div>
            )}
          </div>

          {/* Legend with fixed member colors + hatched gap swatch */}
          {shareBar.hasData && (
            <div className="share-legend tabular-nums">
              {shareBar.segments.map((seg) => (
                <div key={seg.key} className="share-legend-item">
                  <span
                    className={seg.kind === 'gap' ? 'member-swatch gap-hatch' : 'member-swatch'}
                    style={seg.kind === 'member' ? { backgroundColor: seg.color } : undefined}
                  />
                  <span className="text-strong">{seg.label}</span>
                  <span className="mono text-secondary">{formatShareRatio(seg.share)}</span>
                  <span className="mono text-caption">({formatUSD(seg.usd, true)})</span>
                </div>
              ))}
            </div>
          )}

          {/* Honest basis note */}
          {(shareBar.basisNote || cycle.quota_weighted) && (
            <div className="text-caption" style={{ marginTop: 8 }}>
              {shareBar.basisNote}
              {cycle.k_status === 'calibrated' && cycle.k ? (
                <span className="mono">
                  {' '}
                  · K = ${cycle.k.toFixed(4)}/1%（近 {cycle.k_sample_count} 周期 P75）
                </span>
              ) : null}
              {cycle.quota_weighted && (
                <div>
                  本周期含高额度权重模型（{weightedSummary || '按内置额度倍率'}）：份额与 K 校准按额度等值计算，旁注金额仍为 API 列表价，两者可能不成比例。
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
