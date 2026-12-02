import { Button } from '@mantine/core';
import { ArrowRight } from 'lucide-react';
import { Link } from 'react-router-dom';
import type { Cycle } from '../api/types';
import type { AccountMetaMap } from '../utils/accountLabel';
import { isAccountQuotaGroupId } from '../utils/accountLabel';
import { formatPercent, formatRelativeTime } from '../utils/format';
import { quotaPoolLabel } from '../utils/quotaPool';
import { AccountDisplay, ProviderBadge } from './AccountDisplay';
import { QuotaValueSummary } from './QuotaValueSummary';

interface ActiveCyclesQuotaStripProps {
  cycles: Cycle[];
  cyclesLink: string;
  accountMetaMap?: AccountMetaMap;
  mode: 'personal' | 'pool';
}

/**
 * 概览页的活跃周期参考估值卡片带：仅展示当前进行中且有社区参考值的周期。
 */
export function ActiveCyclesQuotaStrip({
  cycles,
  cyclesLink,
  accountMetaMap,
  mode,
}: ActiveCyclesQuotaStripProps) {
  const now = Date.now();
  const active = cycles
    .filter((c) => {
      if (!c.quota_value) return false;
      if (c.status === 'active') return true;
      return c.status === 'conflict' && c.ends_at > now;
    })
    .slice(0, 4);

  if (active.length === 0) {
    return null;
  }

  return (
    <section className="panel">
      <div className="panel-header">
        <div>
          <h2 className="panel-title">当前活跃周期额度参考</h2>
          <span className="text-caption">
            按账号套餐档位与社区实测 API 等值参考折算，悬停日期可查看来源
          </span>
        </div>
        <Button component={Link} to={cyclesLink} variant="default" rightSection={<ArrowRight size={14} />}>
          全部周期
        </Button>
      </div>

      <div className="active-cycles-grid">
        {active.map((cyc) => {
          const usedPct = Math.min(100, Math.max(0, cyc.used_percent ?? cyc.used_fraction * 100));
          const barColor =
            usedPct >= 99.5
              ? 'var(--official-bar-danger)'
              : usedPct >= 80
                ? 'var(--official-bar-warn)'
                : 'var(--official-bar-bg)';
          const isSingleAccount =
            mode === 'personal' || isAccountQuotaGroupId(cyc.quota_group_id, accountMetaMap);

          return (
            <div key={cyc.id} className="active-cycle-card tabular-nums">
              <div className="active-cycle-card-head">
                <div className="action-row" style={{ gap: 6 }}>
                  {isSingleAccount ? (
                    <AccountDisplay
                      account={{
                        account_key: cyc.quota_group_id,
                        label: cyc.quota_group_name,
                        provider: cyc.provider,
                      }}
                      metaMap={accountMetaMap}
                      layout="inline"
                    />
                  ) : (
                    <>
                      {cyc.provider && <ProviderBadge provider={cyc.provider} />}
                      <span className="table-primary">{cyc.quota_group_name}</span>
                    </>
                  )}
                </div>
                <div className="action-row" style={{ gap: 6 }}>
                  <span className="status-pill neutral" title={cyc.quota_pool}>
                    {quotaPoolLabel(cyc.quota_pool)}
                  </span>
                  {cyc.quota_tier_label && (
                    <span className="status-pill accent">{cyc.quota_tier_label}</span>
                  )}
                  {cyc.status === 'conflict' && (
                    <span className="status-pill offline">观测冲突</span>
                  )}
                </div>
              </div>

              <div className="active-cycle-meter-row">
                <div className="official-meter-track" style={{ height: 8, flex: 1 }}>
                  <div
                    style={{
                      width: `${usedPct}%`,
                      height: '100%',
                      background: barColor,
                    }}
                  />
                </div>
                <span className="mono text-strong">{formatPercent(usedPct, 1)}</span>
                <span className="text-caption nowrap">重置于 {formatRelativeTime(cyc.reset_at)}</span>
              </div>

              <QuotaValueSummary cycle={cyc} compact />
            </div>
          );
        })}
      </div>
    </section>
  );
}
