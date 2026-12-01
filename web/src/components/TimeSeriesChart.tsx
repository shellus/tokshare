import { useEffect, useMemo, useRef, useState } from 'react';
import { SegmentedControl } from '@mantine/core';
import type { TimeSeriesPoint } from '../api/types';
import { formatBucketLabel, formatInt, formatTokens, formatUSD } from '../utils/format';

interface TimeSeriesChartProps {
  series: TimeSeriesPoint[];
  bucket: 'hour' | 'day';
  title?: string;
}

export function TimeSeriesChart({
  series,
  bucket,
  title = '用量趋势',
}: TimeSeriesChartProps) {
  const [metric, setMetric] = useState<'tokens' | 'usd'>('tokens');
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const [containerWidth, setContainerWidth] = useState(960);

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const measure = () => {
      const next = Math.floor(el.getBoundingClientRect().width);
      if (next > 160) {
        setContainerWidth(next);
      }
    };
    measure();
    if (typeof ResizeObserver !== 'undefined') {
      const ro = new ResizeObserver(measure);
      ro.observe(el);
      return () => ro.disconnect();
    }
    window.addEventListener('resize', measure);
    return () => window.removeEventListener('resize', measure);
  }, []);

  const hasAnyPrice = useMemo(
    () => series.some((pt) => pt.cost_usd !== null && pt.cost_usd !== undefined),
    [series],
  );

  const values = useMemo(
    () =>
      series.map((pt) => {
        if (metric === 'usd') {
          return pt.cost_usd ?? 0;
        }
        return pt.total_tokens;
      }),
    [series, metric],
  );

  const maxVal = useMemo(() => {
    const m = values.reduce((acc, v) => (v > acc ? v : acc), 0);
    return m > 0 ? m : 1;
  }, [values]);

  const width = Math.max(280, containerWidth);
  const height = 196;
  const padL = 56;
  const padR = 14;
  const padT = 14;
  const padB = 28;
  const plotW = Math.max(120, width - padL - padR);
  const plotH = height - padT - padB;

  const yTicks = [0, 0.5, 1];
  const activePoint = hoverIdx !== null ? series[hoverIdx] : null;
  const maxXLabels = Math.max(3, Math.floor(plotW / 86));

  return (
    <div className="panel">
      <div className="panel-header">
        <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
          <span style={{ fontWeight: 600, fontSize: 14 }}>{title}</span>
          <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
            按{bucket === 'hour' ? '小时' : '天'}分桶（本地时区）
          </span>
          {metric === 'usd' && !hasAnyPrice && series.length > 0 && (
            <span className="status-pill neutral">当前区间暂无已定价事件</span>
          )}
        </div>
        <SegmentedControl
          size="xs"
          value={metric}
          onChange={(v) => setMetric(v as 'tokens' | 'usd')}
          data={[
            { label: 'Tokens', value: 'tokens' },
            { label: '估算费用 (USD)', value: 'usd' },
          ]}
        />
      </div>

      <div className="panel-body" style={{ paddingTop: 10, paddingBottom: 10 }}>
        {series.length === 0 ? (
          <div
            style={{
              height: 140,
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'center',
              color: 'var(--text-muted)',
              fontSize: 13,
            }}
          >
            当前筛选条件下暂无用量数据
          </div>
        ) : (
          <div ref={containerRef} style={{ position: 'relative', width: '100%' }}>
            <svg
              width="100%"
              height={height}
              viewBox={`0 0 ${width} ${height}`}
              style={{ display: 'block', width: '100%', height }}
              role="img"
              aria-label={title}
              onMouseLeave={() => setHoverIdx(null)}
            >
              {/* Horizontal grid lines */}
              {yTicks.map((ratio) => {
                const y = padT + plotH * (1 - ratio);
                const val = maxVal * ratio;
                const label = metric === 'usd' ? formatUSD(val, true) : formatTokens(val);
                return (
                  <g key={ratio}>
                    <line
                      x1={padL}
                      y1={y}
                      x2={width - padR}
                      y2={y}
                      stroke="var(--border-subtle)"
                      strokeWidth={1}
                      strokeDasharray={ratio === 0 ? undefined : '2 3'}
                    />
                    <text
                      x={padL - 8}
                      y={y + 4}
                      textAnchor="end"
                      fill="var(--text-muted)"
                      fontSize="11"
                      className="tabular-nums"
                    >
                      {label}
                    </text>
                  </g>
                );
              })}

              {/* Bars */}
              {series.map((pt, idx) => {
                const count = series.length;
                const slotW = plotW / Math.max(count, 1);
                // 少量数据点时限制单柱最大宽度为 44px，避免过胖
                const barW = Math.max(5, Math.min(44, slotW * 0.6));
                const x = padL + idx * slotW + (slotW - barW) / 2;
                const v = values[idx];
                const barH = Math.max(v > 0 ? 2 : 0, (v / maxVal) * plotH);
                const y = padT + plotH - barH;
                const isHovered = hoverIdx === idx;
                const unpricedOnly = metric === 'usd' && pt.cost_usd === null && pt.events > 0;

                const step = Math.max(1, Math.ceil(count / maxXLabels));
                const showLabel = idx === 0 || idx === count - 1 || idx % step === 0;

                return (
                  <g
                    key={pt.ts}
                    onMouseEnter={() => setHoverIdx(idx)}
                    style={{ cursor: 'default' }}
                  >
                    <rect
                      x={padL + idx * slotW}
                      y={padT}
                      width={slotW}
                      height={plotH}
                      fill={isHovered ? 'var(--bg-hover)' : 'transparent'}
                      opacity={isHovered ? 0.55 : 0}
                    />
                    {unpricedOnly ? (
                      <rect
                        x={x}
                        y={padT + plotH - 6}
                        width={barW}
                        height={6}
                        rx={1.5}
                        fill="var(--border-strong)"
                      />
                    ) : (
                      <rect
                        x={x}
                        y={y}
                        width={barW}
                        height={barH}
                        rx={1.5}
                        fill={isHovered ? 'var(--accent-hover)' : 'var(--accent)'}
                      />
                    )}
                    {showLabel && (
                      <text
                        x={padL + idx * slotW + slotW / 2}
                        y={height - 8}
                        textAnchor="middle"
                        fill="var(--text-muted)"
                        fontSize="11"
                        className="tabular-nums"
                      >
                        {formatBucketLabel(pt.ts, bucket)}
                      </text>
                    )}
                  </g>
                );
              })}
            </svg>

            {/* Compact readout strip below chart */}
            <div
              style={{
                marginTop: 6,
                paddingTop: 6,
                borderTop: '1px solid var(--border-subtle)',
                display: 'flex',
                flexWrap: 'wrap',
                gap: '6px 16px',
                fontSize: 12,
                color: 'var(--text-secondary)',
                minHeight: 24,
              }}
              className="tabular-nums"
            >
              {activePoint ? (
                <>
                  <span style={{ fontWeight: 600, color: 'var(--text-primary)' }}>
                    {formatBucketLabel(activePoint.ts, bucket)}
                  </span>
                  <span>总 Token：{formatTokens(activePoint.total_tokens)}</span>
                  <span>输入：{formatTokens(activePoint.input)}</span>
                  <span>缓存读：{formatTokens(activePoint.cache_read)}</span>
                  <span>
                    缓存写：{formatTokens(activePoint.cache_write_5m + activePoint.cache_write_1h)}
                  </span>
                  <span>
                    输出：{formatTokens(activePoint.output)}
                    {activePoint.reasoning > 0
                      ? `（含思考 ${formatTokens(activePoint.reasoning)}）`
                      : ''}
                  </span>
                  <span>事件：{formatInt(activePoint.events)}</span>
                  <span>
                    费用：
                    {activePoint.cost_usd !== null
                      ? formatUSD(activePoint.cost_usd, true)
                      : '未定价'}
                    {activePoint.unpriced_events > 0 && activePoint.cost_usd !== null
                      ? `（另 ${activePoint.unpriced_events} 条未定价）`
                      : ''}
                  </span>
                </>
              ) : (
                <span style={{ color: 'var(--text-muted)' }}>
                  悬停柱体查看该时段 Token 构成与估算费用；思考 Token 已含于输出，不重复计价。
                </span>
              )}
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
