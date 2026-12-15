import { HoverCard } from '@mantine/core';
import { ExternalLink, Info } from 'lucide-react';
import type { Cycle } from '../api/types';
import { formatUSD } from '../utils/format';
import { quotaPoolLabel } from '../utils/quotaPool';
import {
  buildQuotaRefTitle,
  coverageHintText,
  formatCoveragePercent,
  formatRefUSD,
} from '../utils/quotaValue';

interface QuotaValueSummaryProps {
  cycle: Cycle;
  compact?: boolean;
}

/**
 * 周期社区实测美元参考估值与 tokshare 统计覆盖率展示条。
 * 无档位或参考表未收录该额度池时返回 null（不显示美元）。
 */
export function QuotaValueSummary({ cycle, compact = false }: QuotaValueSummaryProps) {
  const qv = cycle.quota_value;
  if (!qv || qv.total_usd <= 0) {
    return null;
  }

  const titleFallback = buildQuotaRefTitle(qv);
  const hint = coverageHintText(qv);
  const covPillClass =
    qv.coverage_status === 'normal'
      ? 'online'
      : qv.coverage_status === 'over_100'
        ? 'accent'
        : 'delayed';

  return (
    <div className={`quota-value-box tabular-nums${compact ? ' compact' : ''}`}>
      <div className="quota-value-main">
        <span className="quota-value-amounts">
          已用约 <strong className="mono text-strong">{formatRefUSD(qv.used_usd)}</strong>
          {' / '}
          总额约 <strong className="mono text-strong">{formatRefUSD(qv.total_usd)}</strong>
        </span>

        <HoverCard width={360} shadow="md" withArrow openDelay={120} closeDelay={220} position="top-start">
          <HoverCard.Target>
            <button
              type="button"
              className="quota-ref-trigger"
              title={titleFallback}
              aria-label={`社区实测参考来源说明，数据日期 ${qv.as_of}`}
            >
              <span>（社区实测参考，{qv.as_of}）</span>
              <Info size={13} aria-hidden="true" />
            </button>
          </HoverCard.Target>
          <HoverCard.Dropdown className="quota-ref-dropdown">
            <div className="quota-ref-popover">
              <div className="quota-ref-popover-head">
                <strong className="text-strong">
                  {qv.tier_label} · {quotaPoolLabel(cycle.quota_pool)}
                </strong>
                <span className="status-pill neutral">
                  {qv.tier_source === 'pool'
                    ? '随拼车池'
                    : qv.tier_source === 'auto'
                      ? '自动识别'
                      : '手动设置'}
                </span>
              </div>
              <div className="quota-ref-popover-row mono">
                理论参考总额：{formatRefUSD(qv.total_usd)}
                {qv.range_min_usd && qv.range_max_usd
                  ? `（实测常见可见 ${formatRefUSD(qv.range_min_usd)}–${formatRefUSD(qv.range_max_usd)}）`
                  : ''}
              </div>
              <div className="text-caption">
                数据日期：{qv.as_of} · 按公式「已用美元 = 官方已用 % × 理论参考总额」估算
              </div>
              {qv.note && <div className="text-secondary">{qv.note}</div>}
              {qv.sources && qv.sources.length > 0 && (
                <div className="quota-ref-sources">
                  <div className="text-caption text-strong">社区实测来源</div>
                  <ul>
                    {qv.sources.map((src, idx) => (
                      <li key={`${src.url}-${idx}`}>
                        <a href={src.url} target="_blank" rel="noopener noreferrer">
                          <span>{src.label}</span>
                          <ExternalLink size={11} aria-hidden="true" />
                        </a>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </div>
          </HoverCard.Dropdown>
        </HoverCard>
      </div>

      {qv.coverage_shown && qv.coverage_percent !== undefined && qv.coverage_percent !== null && (
        <div className="quota-coverage-row">
          <span
            className={`status-pill ${covPillClass}`}
            title={
              cycle.quota_weighted && cycle.quota_usd !== undefined
                ? `统计覆盖率 = 额度等值成本 (${formatUSD(cycle.quota_usd, true)}，列表价 ${formatUSD(cycle.reported_usd, true)}) ÷ 参考已用 (${formatRefUSD(qv.used_usd)})`
                : `统计覆盖率 = tokshare 统计计费成本 (${formatUSD(cycle.reported_usd, true)}) ÷ 参考已用 (${formatRefUSD(qv.used_usd)})`
            }
          >
            tokshare 统计到约 <strong className="mono">{formatCoveragePercent(qv.coverage_percent)}</strong> 的消耗
          </span>
          {hint && <span className="quota-coverage-hint">{hint}</span>}
        </div>
      )}
    </div>
  );
}
