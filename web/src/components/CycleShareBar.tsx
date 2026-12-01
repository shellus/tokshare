import type { Cycle } from '../api/types';
import { formatPercent, formatShareRatio, formatUSD } from '../utils/format';
import { computeCycleShareBar } from '../utils/shareBar';

interface CycleShareBarProps {
  cycle: Cycle;
  mode: 'pool' | 'personal';
  memberColors?: Record<string, string>;
}

/**
 * 周期双层精密仪表条：
 * 1. 上层：官方已用百分比（刻度尺 + 中性/警示色填充）
 * 2. 下层（仅拼车池）：成员份额（固定分类纯色）+ 未上报缺口（45° 斜纹 + 边框），三者一眼可分
 */
export function CycleShareBar({ cycle, mode, memberColors }: CycleShareBarProps) {
  const usedPct = Math.min(100, Math.max(0, cycle.used_percent ?? cycle.used_fraction * 100));
  const officialBarColor =
    usedPct >= 99.5
      ? 'var(--official-bar-danger)'
      : usedPct >= 80
        ? 'var(--official-bar-warn)'
        : 'var(--official-bar-bg)';

  const shareBar = mode === 'pool' ? computeCycleShareBar(cycle, memberColors) : null;

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
      {/* Layer 1: Official quota meter */}
      <div>
        <div
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'baseline',
            marginBottom: 4,
            gap: 8,
            flexWrap: 'wrap',
          }}
        >
          <span style={{ fontSize: 12, fontWeight: 500, color: 'var(--text-secondary)' }}>
            官方已用额度
          </span>
          <div style={{ display: 'flex', alignItems: 'baseline', gap: 8 }} className="tabular-nums">
            <span style={{ fontSize: 16, fontWeight: 700, color: 'var(--text-primary)' }}>
              {formatPercent(usedPct, 1)}
            </span>
            <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
              观测 {cycle.observation_count} 次
            </span>
          </div>
        </div>
        <div
          style={{
            position: 'relative',
            height: 10,
            borderRadius: 3,
            background: 'var(--bg-subtle)',
            border: '1px solid var(--border-subtle)',
            overflow: 'hidden',
          }}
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
          <div
            style={{
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'baseline',
              marginBottom: 4,
              gap: 8,
              flexWrap: 'wrap',
            }}
          >
            <span style={{ fontSize: 12, fontWeight: 500, color: 'var(--text-secondary)' }}>
              成员份额与未上报缺口
            </span>
            <span style={{ fontSize: 12, color: 'var(--text-muted)' }} className="tabular-nums">
              已上报 {formatUSD(cycle.reported_usd, true)}
              {cycle.k_status === 'calibrated' && cycle.expected_usd !== undefined
                ? ` · 应有约 ${formatUSD(cycle.expected_usd, true)}`
                : ''}
              {shareBar.gapEstimated && shareBar.gapUsd > 0
                ? ` · 未上报估算 ${formatUSD(shareBar.gapUsd, true)}（${formatShareRatio(shareBar.gapShare)}）`
                : ''}
            </span>
          </div>

          <div
            style={{
              height: 18,
              borderRadius: 4,
              background: 'var(--bg-subtle)',
              border: '1px solid var(--border-subtle)',
              display: 'flex',
              overflow: 'hidden',
              gap: 1,
            }}
            aria-label="成员份额与未上报缺口分布"
          >
            {shareBar.hasData ? (
              shareBar.segments.map((seg) => (
                <div
                  key={seg.key}
                  title={`${seg.label}：${formatShareRatio(seg.share)}（${formatUSD(seg.usd, true)}）`}
                  className={seg.kind === 'gap' ? 'gap-hatch' : undefined}
                  style={{
                    width: `${seg.widthPct}%`,
                    minWidth: seg.widthPct > 0 ? 3 : 0,
                    height: '100%',
                    backgroundColor: seg.kind === 'member' ? seg.color : undefined,
                    borderWidth: seg.kind === 'gap' ? '0 0 0 1px' : 0,
                  }}
                />
              ))
            ) : (
              <div
                style={{
                  width: '100%',
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'center',
                  fontSize: 11,
                  color: 'var(--text-muted)',
                }}
              >
                暂无份额数据
              </div>
            )}
          </div>

          {/* Legend with fixed member colors + hatched gap swatch */}
          {shareBar.hasData && (
            <div
              style={{
                display: 'flex',
                flexWrap: 'wrap',
                gap: '6px 14px',
                marginTop: 7,
                fontSize: 12,
              }}
              className="tabular-nums"
            >
              {shareBar.segments.map((seg) => (
                <div key={seg.key} style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                  <span
                    className={seg.kind === 'gap' ? 'gap-hatch' : undefined}
                    style={{
                      width: 11,
                      height: 11,
                      borderRadius: 2,
                      display: 'inline-block',
                      flexShrink: 0,
                      backgroundColor: seg.kind === 'member' ? seg.color : undefined,
                    }}
                  />
                  <span style={{ color: 'var(--text-primary)', fontWeight: 500 }}>{seg.label}</span>
                  <span style={{ color: 'var(--text-secondary)' }}>
                    {formatShareRatio(seg.share)}
                  </span>
                  <span style={{ color: 'var(--text-muted)' }}>({formatUSD(seg.usd, true)})</span>
                </div>
              ))}
            </div>
          )}

          {/* Honest basis note */}
          {shareBar.basisNote && (
            <div style={{ fontSize: 12, color: 'var(--text-muted)', marginTop: 5 }}>
              {shareBar.basisNote}
              {cycle.k_status === 'calibrated' && cycle.k ? (
                <span className="tabular-nums">
                  {' '}
                  · K = ${cycle.k.toFixed(4)}/1%（近 {cycle.k_sample_count} 周期 P75）
                </span>
              ) : null}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
