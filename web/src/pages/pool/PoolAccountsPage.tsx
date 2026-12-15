import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button } from '@mantine/core';
import { Link } from 'react-router-dom';
import { RefreshCw, Settings } from 'lucide-react';
import { api } from '../../api/client';
import type { PoolAccount, QuotaRefCatalog } from '../../api/types';
import { AccountDisplay, ProviderBadge } from '../../components/AccountDisplay';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { buildAccountMetaMap } from '../../utils/accountLabel';
import { formatInt, formatTokens, formatUsageCost } from '../../utils/format';
import { getMemberColor } from '../../utils/memberColors';
import { buildTierLabelMap } from '../../utils/quotaValue';
import { usePoolOutlet } from './PoolLayout';

export default function PoolAccountsPage() {
  const { poolId, poolInfo, accountMetaMap: poolMetaMap, refreshTick } = usePoolOutlet();

  const [accounts, setAccounts] = useState<PoolAccount[]>([]);
  const [quotaRefs, setQuotaRefs] = useState<QuotaRefCatalog | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const fetchData = useCallback(
    async (silent = false) => {
      if (silent) setRefreshing(true);
      else setLoading(true);
      setError(null);
      try {
        const [accRes, refRes] = await Promise.all([
          api.getPoolAccounts(poolId),
          api.getQuotaRefs().catch(() => null),
        ]);
        setAccounts(accRes.accounts || []);
        if (refRes) setQuotaRefs(refRes);
      } catch (err) {
        setError(err);
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [poolId],
  );

  useEffect(() => {
    void fetchData(false);
  }, [fetchData]);

  useEffect(() => {
    if (refreshTick > 0) void fetchData(true);
  }, [refreshTick, fetchData]);

  const accountMetaMap = useMemo(
    () => ({ ...poolMetaMap, ...buildAccountMetaMap(accounts) }),
    [poolMetaMap, accounts],
  );
  const tierLabelMap = useMemo(() => buildTierLabelMap(quotaRefs), [quotaRefs]);
  const base = `/pools/${encodeURIComponent(poolId)}`;
  const poolTierLabel = poolInfo.quota_tier
    ? poolInfo.quota_tier_label || tierLabelMap[poolInfo.quota_tier] || poolInfo.quota_tier
    : '';

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">{poolInfo.name} · 共享账号</h1>
          <p className="page-subtitle">
            所有共享进本池的同厂商登录账号共用同一份官方额度，套餐档位统一由池管理员设置。
          </p>
        </div>
        <div className="action-row">
          {poolInfo.provider && <ProviderBadge provider={poolInfo.provider} />}
          {poolTierLabel && <span className="status-pill accent">{poolTierLabel}</span>}
          {poolInfo.is_owner && (
            <Button
              component={Link}
              to={`${base}/admin`}
              variant="default"
              leftSection={<Settings size={15} />}
            >
              设置套餐档位
            </Button>
          )}
          <Button
            variant="default"
            loading={refreshing}
            leftSection={<RefreshCw size={15} />}
            onClick={() => void fetchData(true)}
          >
            刷新
          </Button>
        </div>
      </div>

      {error ? (
        <ErrorState error={error} onRetry={() => void fetchData(false)} />
      ) : loading ? (
        <PanelSkeleton rows={6} />
      ) : accounts.length === 0 ? (
        <EmptyState
          title="池内暂无共享账号"
          description="当成员在「共享」页将同厂商登录账号共享到本池后，会在此展示。"
        />
      ) : (
        <section className="panel">
          <div className="panel-header">
            <h2 className="panel-title">共享账号汇总（{accounts.length}）</h2>
            <span className="text-caption">周期与份额按本拼车池整体计算</span>
          </div>

          <div className="desktop-only-table data-table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>账号</th>
                  <th>当前共享成员</th>
                  <th className="right">共享事件</th>
                  <th className="right">共享总 Token</th>
                  <th className="right">折算费用</th>
                </tr>
              </thead>
              <tbody>
                {accounts.map((a) => {
                  const c = formatUsageCost(a.usage);
                  const resolvedTierLabel = a.effective_quota_tier
                    ? tierLabelMap[a.effective_quota_tier] || a.effective_quota_tier
                    : '';
                  return (
                    <tr key={a.account_key}>
                      <td>
                        <AccountDisplay
                          account={a}
                          metaMap={accountMetaMap}
                          showPlanTier={!resolvedTierLabel}
                          showQuotaPools
                          extraBadges={
                            resolvedTierLabel ? (
                              <span
                                className="status-pill accent"
                                title={
                                  a.quota_tier_source === 'pool'
                                    ? `随拼车池档位${a.plan_tier ? `（观测：${a.plan_tier}）` : ''}`
                                    : `按观测档位（${a.plan_tier || resolvedTierLabel}）自动识别`
                                }
                              >
                                {resolvedTierLabel}
                              </span>
                            ) : undefined
                          }
                        />
                      </td>
                      <td>
                        {a.active_sharers.length > 0 ? (
                          <div className="action-row">
                            {a.active_sharers.map((sh) => (
                              <span key={sh.user_id} className="status-pill neutral">
                                <span
                                  className="member-swatch"
                                  style={{ width: 8, height: 8, background: getMemberColor(sh.user_id) }}
                                />
                                {sh.nickname}
                              </span>
                            ))}
                          </div>
                        ) : (
                          <span className="text-caption">已停止共享</span>
                        )}
                      </td>
                      <td className="right">{formatInt(a.usage.events)}</td>
                      <td className="right text-strong">
                        {formatTokens(a.usage.total_tokens)}
                      </td>
                      <td className="right">
                        <div>{c.text}</div>
                        {c.note && <div className="table-meta">{c.note}</div>}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          <div className="mobile-only-cards" style={{ padding: 12 }}>
            <div className="mobile-stack-list tabular-nums">
              {accounts.map((a) => {
                const c = formatUsageCost(a.usage);
                const resolvedTierLabel = a.effective_quota_tier
                  ? tierLabelMap[a.effective_quota_tier] || a.effective_quota_tier
                  : '';
                return (
                  <div key={a.account_key} className="mobile-stack-item">
                    <div className="mobile-stack-head">
                      <AccountDisplay
                        account={a}
                        metaMap={accountMetaMap}
                        showPlanTier={!resolvedTierLabel}
                        showQuotaPools
                        extraBadges={
                          resolvedTierLabel ? (
                            <span className="status-pill accent">{resolvedTierLabel}</span>
                          ) : undefined
                        }
                      />
                      <strong className="mono">{c.text}</strong>
                    </div>
                    <div className="mobile-kv-grid">
                      <div>
                        <span className="mobile-kv-label">Token:</span>
                        <span className="mono">
                          {formatTokens(a.usage.total_tokens)} ({formatInt(a.usage.events)} 条)
                        </span>
                      </div>
                    </div>
                    <div className="action-row">
                      {a.active_sharers.map((sh) => (
                        <span key={sh.user_id} className="status-pill neutral">
                          <span
                            className="member-swatch"
                            style={{ width: 8, height: 8, background: getMemberColor(sh.user_id) }}
                          />
                          {sh.nickname}
                        </span>
                      ))}
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        </section>
      )}
    </div>
  );
}
