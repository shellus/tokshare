import { useCallback, useEffect, useState } from 'react';
import { Button } from '@mantine/core';
import { Link } from 'react-router-dom';
import { RefreshCw, Settings } from 'lucide-react';
import { api } from '../../api/client';
import type { PoolAccount, QuotaGroup } from '../../api/types';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { formatAccountDisplay } from '../../utils/accountLabel';
import {
  formatDateTime,
  formatInt,
  formatTokens,
  formatUsageCost,
  providerLabel,
} from '../../utils/format';
import { getMemberColor } from '../../utils/memberColors';
import { usePoolOutlet } from './PoolLayout';

export default function PoolAccountsPage() {
  const { poolId, poolInfo, accountDisplayMap, refreshTick } = usePoolOutlet();

  const [groups, setGroups] = useState<QuotaGroup[]>([]);
  const [accounts, setAccounts] = useState<PoolAccount[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const fetchData = useCallback(
    async (silent = false) => {
      if (silent) setRefreshing(true);
      else setLoading(true);
      setError(null);
      try {
        const [grpRes, accRes] = await Promise.all([
          api.getPoolQuotaGroups(poolId),
          api.getPoolAccounts(poolId),
        ]);
        setGroups(grpRes.quota_groups || []);
        setAccounts(accRes.accounts || []);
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
                        <th>提供方</th>
                        <th>包含账号及生效时段</th>
                      </tr>
                    </thead>
                    <tbody className="tabular-nums">
                      {groups.map((g) => (
                        <tr key={g.id}>
                          <td className="table-primary">
                            {g.is_default
                              ? formatAccountDisplay(g.id, accountDisplayMap, g.name)
                              : g.name}
                          </td>
                          <td>
                            <span className={`status-pill ${g.is_default ? 'neutral' : 'accent'}`}>
                              {g.is_default ? '默认单账号' : '手动合并组'}
                            </span>
                          </td>
                          <td>{providerLabel(g.provider)}</td>
                          <td>
                            <div className="form-stack" style={{ gap: 6 }}>
                              {g.accounts.map((a, idx) => (
                                <div key={`${a.account_key}-${idx}`}>
                                  <span className="table-primary">
                                    {formatAccountDisplay(a.account_key, accountDisplayMap, a.label)}
                                  </span>
                                  <span className="text-caption mono" style={{ marginLeft: 10 }}>
                                    生效：{a.valid_from > 0 ? formatDateTime(a.valid_from) : '全部历史'} ~{' '}
                                    {a.valid_to ? formatDateTime(a.valid_to) : '至今'}
                                  </span>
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
                          <span className="table-primary text-break">
                            {g.is_default
                              ? formatAccountDisplay(g.id, accountDisplayMap, g.name)
                              : g.name}
                          </span>
                          <span className={`status-pill ${g.is_default ? 'neutral' : 'accent'}`}>
                            {g.is_default ? '默认单账号' : '手动合并组'}
                          </span>
                        </div>
                        <div className="text-caption">提供方：{providerLabel(g.provider)}</div>
                        {g.accounts.map((a, idx) => (
                          <div key={`${a.account_key}-${idx}`} className="text-secondary">
                            <span className="table-primary text-break">
                              {formatAccountDisplay(a.account_key, accountDisplayMap, a.label)}
                            </span>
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
                      <th>提供方 / 类型</th>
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
                      const groupTitle = a.quota_group_id.startsWith('default:')
                        ? formatAccountDisplay(a.quota_group_id, accountDisplayMap, a.quota_group_name)
                        : a.quota_group_name;
                      return (
                        <tr key={a.account_key}>
                          <td className="table-primary">
                            {formatAccountDisplay(a.account_key, accountDisplayMap, a.label)}
                          </td>
                          <td className="nowrap">
                            {providerLabel(a.provider)} · {a.kind === 'api' ? 'API' : '登录'}
                            {a.plan_tier ? ` (${a.plan_tier})` : ''}
                          </td>
                          <td>{groupTitle}</td>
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
                    const groupTitle = a.quota_group_id.startsWith('default:')
                      ? formatAccountDisplay(a.quota_group_id, accountDisplayMap, a.quota_group_name)
                      : a.quota_group_name;
                    return (
                      <div key={a.account_key} className="mobile-stack-item">
                        <div className="mobile-stack-head">
                          <span className="table-primary text-break">
                            {formatAccountDisplay(a.account_key, accountDisplayMap, a.label)}
                          </span>
                          <strong className="mono">{c.text}</strong>
                        </div>
                        <div className="mobile-kv-grid">
                          <div>
                            <span className="mobile-kv-label">额度组:</span>
                            {groupTitle}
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
