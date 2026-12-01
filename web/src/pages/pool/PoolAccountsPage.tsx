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

  const base = `/pool/${encodeURIComponent(poolId)}`;

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">{poolInfo.name} · 账号与额度组</h1>
          <p className="page-subtitle">
            默认每个账号自成一个额度组；家庭组等共用同一份官方额度的同提供方登录账号，需由池管理员在「池管理」手动合并。
          </p>
        </div>
        <div style={{ display: 'flex', gap: 8 }}>
          <Button
            component={Link}
            to={`${base}/admin`}
            size="xs"
            variant="default"
            leftSection={<Settings size={13} />}
          >
            合并 / 拆分额度组
          </Button>
          <Button
            size="xs"
            variant="default"
            loading={refreshing}
            leftSection={<RefreshCw size={13} />}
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
              <span style={{ fontWeight: 600, fontSize: 14 }}>额度组（{groups.length}）</span>
              <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                周期与份额始终按额度组统计，不按单个账号统计
              </span>
            </div>
            {groups.length === 0 ? (
              <div style={{ padding: 20, textAlign: 'center', fontSize: 13, color: 'var(--text-muted)' }}>
                暂无额度组
              </div>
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
                          <td style={{ fontWeight: 600 }}>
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
                            <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                              {g.accounts.map((a, idx) => (
                                <div key={`${a.account_key}-${idx}`} style={{ fontSize: 12.5 }}>
                                  <span style={{ fontWeight: 500 }}>
                                    {formatAccountDisplay(a.account_key, accountDisplayMap, a.label)}
                                  </span>
                                  <span style={{ color: 'var(--text-muted)', marginLeft: 8, fontSize: 11.5 }}>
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

                <div className="mobile-only-cards" style={{ padding: 10 }}>
                  <div className="mobile-stack-list tabular-nums">
                    {groups.map((g) => (
                      <div key={g.id} className="mobile-stack-item">
                        <div className="mobile-stack-head">
                          <span style={{ fontWeight: 600, wordBreak: 'break-all' }}>
                            {g.is_default
                              ? formatAccountDisplay(g.id, accountDisplayMap, g.name)
                              : g.name}
                          </span>
                          <span className={`status-pill ${g.is_default ? 'neutral' : 'accent'}`}>
                            {g.is_default ? '默认单账号' : '手动合并组'}
                          </span>
                        </div>
                        <div style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                          提供方：{providerLabel(g.provider)}
                        </div>
                        {g.accounts.map((a, idx) => (
                          <div key={`${a.account_key}-${idx}`} style={{ fontSize: 12 }}>
                            <span style={{ fontWeight: 500, wordBreak: 'break-all' }}>
                              {formatAccountDisplay(a.account_key, accountDisplayMap, a.label)}
                            </span>
                            <span style={{ color: 'var(--text-muted)', marginLeft: 6, fontSize: 11.5 }}>
                              ({a.valid_from > 0 ? formatDateTime(a.valid_from) : '全部历史'} ~{' '}
                              {a.valid_to ? formatDateTime(a.valid_to) : '至今'})
                            </span>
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
              description="当成员在个人空间将某个账号共享到本池后，会在此展示。"
            />
          ) : (
            <section className="panel">
              <div className="panel-header">
                <span style={{ fontWeight: 600, fontSize: 14 }}>共享账号汇总（{accounts.length}）</span>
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
                  <tbody className="tabular-nums">
                    {accounts.map((a) => {
                      const c = formatUsageCost(a.usage);
                      const groupTitle = a.quota_group_id.startsWith('default:')
                        ? formatAccountDisplay(a.quota_group_id, accountDisplayMap, a.quota_group_name)
                        : a.quota_group_name;
                      return (
                        <tr key={a.account_key}>
                          <td style={{ fontWeight: 600 }}>
                            {formatAccountDisplay(a.account_key, accountDisplayMap, a.label)}
                          </td>
                          <td style={{ whiteSpace: 'nowrap' }}>
                            {providerLabel(a.provider)} · {a.kind === 'api' ? 'API' : '登录'}
                            {a.plan_tier ? ` (${a.plan_tier})` : ''}
                          </td>
                          <td>{groupTitle}</td>
                          <td>
                            {a.active_sharers.length > 0 ? (
                              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
                                {a.active_sharers.map((sh) => (
                                  <span key={sh.user_id} className="status-pill neutral">
                                    <span
                                      style={{
                                        width: 7,
                                        height: 7,
                                        borderRadius: 2,
                                        background: getMemberColor(sh.user_id),
                                      }}
                                    />
                                    {sh.nickname}
                                  </span>
                                ))}
                              </div>
                            ) : (
                              <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>已停止共享</span>
                            )}
                          </td>
                          <td className="right">{formatInt(a.usage.events)}</td>
                          <td className="right" style={{ fontWeight: 600 }}>
                            {formatTokens(a.usage.total_tokens)}
                          </td>
                          <td className="right">
                            <div>{c.text}</div>
                            {c.note && <div style={{ fontSize: 11, color: 'var(--text-muted)' }}>{c.note}</div>}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>

              <div className="mobile-only-cards" style={{ padding: 10 }}>
                <div className="mobile-stack-list tabular-nums">
                  {accounts.map((a) => {
                    const c = formatUsageCost(a.usage);
                    const groupTitle = a.quota_group_id.startsWith('default:')
                      ? formatAccountDisplay(a.quota_group_id, accountDisplayMap, a.quota_group_name)
                      : a.quota_group_name;
                    return (
                      <div key={a.account_key} className="mobile-stack-item">
                        <div className="mobile-stack-head">
                          <span style={{ fontWeight: 600, wordBreak: 'break-all' }}>
                            {formatAccountDisplay(a.account_key, accountDisplayMap, a.label)}
                          </span>
                          <strong>{c.text}</strong>
                        </div>
                        <div className="mobile-kv-grid">
                          <div>
                            <span className="mobile-kv-label">额度组:</span>
                            {groupTitle}
                          </div>
                          <div>
                            <span className="mobile-kv-label">Token:</span>
                            {formatTokens(a.usage.total_tokens)} ({formatInt(a.usage.events)} 条)
                          </div>
                        </div>
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
                          {a.active_sharers.map((sh) => (
                            <span key={sh.user_id} className="status-pill neutral">
                              <span
                                style={{
                                  width: 7,
                                  height: 7,
                                  borderRadius: 2,
                                  background: getMemberColor(sh.user_id),
                                }}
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
