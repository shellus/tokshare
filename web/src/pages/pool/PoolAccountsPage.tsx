import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button } from '@mantine/core';
import { Link } from 'react-router-dom';
import { RefreshCw, Settings } from 'lucide-react';
import { api } from '../../api/client';
import type { PoolAccount, QuotaGroup, QuotaRefCatalog } from '../../api/types';
import { AccountDisplay, ProviderBadge } from '../../components/AccountDisplay';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { buildAccountMetaMap, isAccountQuotaGroupId } from '../../utils/accountLabel';
import {
  formatDateTime,
  formatInt,
  formatTokens,
  formatUsageCost,
} from '../../utils/format';
import { getMemberColor } from '../../utils/memberColors';
import { buildTierLabelMap } from '../../utils/quotaValue';
import { usePoolOutlet } from './PoolLayout';

export default function PoolAccountsPage() {
  const { poolId, poolInfo, accountMetaMap: poolMetaMap, refreshTick } = usePoolOutlet();

  const [groups, setGroups] = useState<QuotaGroup[]>([]);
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
        const [grpRes, accRes, refRes] = await Promise.all([
          api.getPoolQuotaGroups(poolId),
          api.getPoolAccounts(poolId),
          api.getQuotaRefs().catch(() => null),
        ]);
        setGroups(grpRes.quota_groups || []);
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

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">{poolInfo.name} · 账号与额度组</h1>
          <p className="page-subtitle">
            默认每个账号自成一个额度组；家庭组等共用同一份官方额度的同提供方登录账号，由本池所有者在「管理」中手动合并。
          </p>
        </div>
        <div className="action-row">
          {poolInfo.is_owner && (
            <Button
              component={Link}
              to={`${base}/admin`}
              variant="default"
              leftSection={<Settings size={15} />}
            >
              合并 / 拆分额度组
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
      ) : (
        <>
          {/* Quota Groups */}
          <section className="panel">
            <div className="panel-header">
              <h2 className="panel-title">额度组（{groups.length}）</h2>
              <span className="text-caption">周期与份额始终按额度组统计，不按单个账号统计</span>
            </div>
            {groups.length === 0 ? (
              <div className="panel-empty">暂无额度组</div>
            ) : (
              <>
                <div className="desktop-only-table data-table-wrap">
                  <table className="data-table">
                    <thead>
                      <tr>
                        <th>额度组名称</th>
                        <th>类型</th>
                        <th>包含账号及生效时段</th>
                      </tr>
                    </thead>
                    <tbody className="tabular-nums">
                      {groups.map((g) => (
                        <tr key={g.id}>
                          <td>
                            {g.is_default ? (
                              <AccountDisplay
                                account={{ account_key: g.id, label: g.name, provider: g.provider }}
                                metaMap={accountMetaMap}
                              />
                            ) : (
                              <div className="action-row">
                                <ProviderBadge provider={g.provider} />
                                <span className="table-primary">{g.name}</span>
                              </div>
                            )}
                          </td>
                          <td>
                            <span className={`status-pill ${g.is_default ? 'neutral' : 'accent'}`}>
                              {g.is_default ? '默认单账号' : '手动合并组'}
                            </span>
                          </td>
                          <td>
                            <div className="form-stack" style={{ gap: 8 }}>
                              {g.accounts.map((a, idx) => (
                                <div key={`${a.account_key}-${idx}`}>
                                  <AccountDisplay
                                    account={a}
                                    metaMap={accountMetaMap}
                                    layout="inline"
                                  />
                                  <div className="text-caption mono" style={{ marginTop: 2 }}>
                                    生效：{a.valid_from > 0 ? formatDateTime(a.valid_from) : '全部历史'} ~{' '}
                                    {a.valid_to ? formatDateTime(a.valid_to) : '至今'}
                                  </div>
                                </div>
                              ))}
                            </div>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>

                <div className="mobile-only-cards" style={{ padding: 12 }}>
                  <div className="mobile-stack-list tabular-nums">
                    {groups.map((g) => (
                      <div key={g.id} className="mobile-stack-item">
                        <div className="mobile-stack-head">
                          {g.is_default ? (
                            <AccountDisplay
                              account={{ account_key: g.id, label: g.name, provider: g.provider }}
                              metaMap={accountMetaMap}
                            />
                          ) : (
                            <div className="action-row">
                              <ProviderBadge provider={g.provider} />
                              <span className="table-primary text-break">{g.name}</span>
                            </div>
                          )}
                          <span className={`status-pill ${g.is_default ? 'neutral' : 'accent'}`}>
                            {g.is_default ? '默认单账号' : '手动合并组'}
                          </span>
                        </div>
                        {g.accounts.map((a, idx) => (
                          <div key={`${a.account_key}-${idx}`} className="text-secondary">
                            <AccountDisplay
                              account={a}
                              metaMap={accountMetaMap}
                              layout="inline"
                            />
                            <div className="text-caption mono">
                              {a.valid_from > 0 ? formatDateTime(a.valid_from) : '全部历史'} ~{' '}
                              {a.valid_to ? formatDateTime(a.valid_to) : '至今'}
                            </div>
                          </div>
                        ))}
                      </div>
                    ))}
                  </div>
                </div>
              </>
            )}
          </section>

          {/* Shared Accounts */}
          {accounts.length === 0 ? (
            <EmptyState
              title="池内暂无共享账号"
              description="当成员在「共享」页将某个账号共享到本池后，会在此展示。"
            />
          ) : (
            <section className="panel">
              <div className="panel-header">
                <h2 className="panel-title">共享账号汇总（{accounts.length}）</h2>
              </div>

              <div className="desktop-only-table data-table-wrap">
                <table className="data-table">
                  <thead>
                    <tr>
                      <th>账号</th>
                      <th>所属额度组</th>
                      <th>当前共享成员</th>
                      <th className="right">共享事件</th>
                      <th className="right">共享总 Token</th>
                      <th className="right">折算费用</th>
                    </tr>
                  </thead>
                  <tbody>
                    {accounts.map((a) => {
                      const c = formatUsageCost(a.usage);
                      const isDefaultGroup = isAccountQuotaGroupId(a.quota_group_id, accountMetaMap);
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
                                      a.quota_tier_source === 'auto'
                                        ? `按观测档位（${a.plan_tier || resolvedTierLabel}）自动识别`
                                        : `由账号所有者设置${a.plan_tier ? `（观测：${a.plan_tier}）` : ''}`
                                    }
                                  >
                                    {resolvedTierLabel}
                                  </span>
                                ) : undefined
                              }
                            />
                          </td>
                          <td>
                            {isDefaultGroup ? (
                              <span className="status-pill neutral">默认单账号</span>
                            ) : (
                              <span className="status-pill accent">{a.quota_group_name}</span>
                            )}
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
                    const isDefaultGroup = isAccountQuotaGroupId(a.quota_group_id, accountMetaMap);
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
                            <span className="mobile-kv-label">额度组:</span>
                            {isDefaultGroup ? '默认单账号' : a.quota_group_name}
                          </div>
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
        </>
      )}
    </div>
  );
}
