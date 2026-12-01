import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, SegmentedControl } from '@mantine/core';
import { RefreshCw } from 'lucide-react';
import { api } from '../../api/client';
import type { CyclesResult, PersonalAccount, PersonalObservation } from '../../api/types';
import { CycleShareBar } from '../../components/CycleShareBar';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import {
  buildAccountDisplayMap,
  formatAccountDisplay,
  formatModelName,
} from '../../utils/accountLabel';
import {
  clientLabel,
  cycleStatusLabel,
  formatDateTime,
  formatInt,
  formatPercent,
  formatRelativeTime,
  formatTokens,
  formatUSD,
  getTzOffsetMinutes,
  providerLabel,
  resolveTimeRange,
  tokensTotal,
} from '../../utils/format';
import { usePersonalOutlet } from './PersonalLayout';

const CYCLES_SCHEMA = {
  defaults: {
    range: '7d',
  },
  validate: {
    range: (v: string) => (['24h', '7d', '30d', 'all'].includes(v) ? v : null),
  },
};

export default function PersonalCyclesPage() {
  const { refreshTick } = usePersonalOutlet();
  const { filters, setFilters } = useUrlFilterState('tokshare:me:cycles:v1', CYCLES_SCHEMA);

  const [cyclesData, setCyclesData] = useState<CyclesResult | null>(null);
  const [accounts, setAccounts] = useState<PersonalAccount[]>([]);
  const [observations, setObservations] = useState<PersonalObservation[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const fetchData = useCallback(
    async (silent = false) => {
      if (silent) setRefreshing(true);
      else setLoading(true);
      setError(null);

      const { from, to } = resolveTimeRange(filters.range);
      const [accRes, obsRes, cycRes] = await Promise.allSettled([
        api.getMeAccounts(),
        api.getMeObservations({ from, to, limit: 100 }),
        api.getMeCycles({ from, to, tz_offset: getTzOffsetMinutes() }),
      ]);

      if (accRes.status === 'fulfilled') {
        setAccounts(accRes.value.accounts || []);
      }
      if (obsRes.status === 'fulfilled') {
        setObservations(obsRes.value.observations || []);
      }

      if (cycRes.status === 'fulfilled') {
        setCyclesData(cycRes.value);
      } else {
        setCyclesData(null);
        setError(cycRes.reason);
      }

      setLoading(false);
      setRefreshing(false);
    },
    [filters.range],
  );

  useEffect(() => {
    void fetchData(false);
  }, [fetchData]);

  useEffect(() => {
    if (refreshTick > 0) void fetchData(true);
  }, [refreshTick, fetchData]);

  const accountDisplayMap = useMemo(() => buildAccountDisplayMap(accounts), [accounts]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">个人配额周期</h1>
          <p className="page-subtitle">
            个人空间周期仅展示官方已用百分比与本人用量，不计算多人份额与未上报缺口。
          </p>
        </div>
        <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
          <SegmentedControl
            size="xs"
            value={filters.range}
            onChange={(v) => setFilters({ range: v })}
            data={[
              { label: '24 小时', value: '24h' },
              { label: '7 天', value: '7d' },
              { label: '30 天', value: '30d' },
              { label: '全部', value: 'all' },
            ]}
          />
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

      {error !== null && <ErrorState error={error} onRetry={() => void fetchData(false)} />}

      {loading && !cyclesData ? (
        <PanelSkeleton rows={5} />
      ) : cyclesData ? (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          {cyclesData.cycles.length === 0 &&
          (!cyclesData.natural_windows || cyclesData.natural_windows.length === 0) ? (
            <EmptyState
              title="当前时间范围内暂无官方周期"
              description="客户端通过 statusLine 或插件采集到官方配额观测后，会在此自动归并展示。"
            />
          ) : (
            <>
              {cyclesData.cycles.map((cyc) => {
                const groupLabel = formatAccountDisplay(
                  cyc.quota_group_id,
                  accountDisplayMap,
                  cyc.quota_group_name,
                );
                const unpriced = cyc.unpriced_models || [];
                const unmatched = cyc.unmatched_models || [];
                return (
                  <section key={cyc.id} className="panel">
                    <div className="panel-header">
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                        <span style={{ fontWeight: 600, fontSize: 14 }}>{groupLabel}</span>
                        <span className="status-pill neutral mono">{cyc.quota_pool}</span>
                        {cyc.provider && (
                          <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                            {providerLabel(cyc.provider)}
                          </span>
                        )}
                        {cyc.plan_tier && <span className="status-pill accent">{cyc.plan_tier}</span>}
                        <span
                          className={`status-pill ${
                            cyc.status === 'active'
                              ? 'online'
                              : cyc.status === 'conflict'
                                ? 'offline'
                                : cyc.status === 'early_reset'
                                  ? 'delayed'
                                  : 'neutral'
                          }`}
                        >
                          {cycleStatusLabel(cyc.status)}
                        </span>
                        {cyc.unknown_window && (
                          <span className="status-pill delayed">
                            {cyc.unknown_window_label || '未知窗口'}
                          </span>
                        )}
                      </div>
                      <div style={{ fontSize: 12, color: 'var(--text-muted)' }} className="tabular-nums">
                        {formatDateTime(cyc.starts_at)} ~ {formatDateTime(cyc.ends_at)} · 重置于{' '}
                        {formatRelativeTime(cyc.reset_at)}
                      </div>
                    </div>

                    <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                      <CycleShareBar cycle={cyc} mode="personal" />

                      <div
                        style={{
                          display: 'flex',
                          flexWrap: 'wrap',
                          gap: '6px 20px',
                          fontSize: 13,
                          color: 'var(--text-secondary)',
                          paddingTop: 8,
                          borderTop: '1px solid var(--border-subtle)',
                        }}
                        className="tabular-nums"
                      >
                        <span>
                          本人折算美元：
                          <strong style={{ color: 'var(--text-primary)' }}>
                            {formatUSD(cyc.reported_usd, true)}
                          </strong>
                        </span>
                        <span>
                          本人总 Token：
                          <strong style={{ color: 'var(--text-primary)' }}>
                            {formatTokens(tokensTotal(cyc.tokens))}
                          </strong>
                        </span>
                        <span>事件数：{formatInt(cyc.event_count)}</span>
                        {cyc.before_earliest_price && (
                          <span className="status-pill delayed">
                            含早于最早价格表日期的事件（按最早已知价折算）
                          </span>
                        )}
                      </div>

                      {cyc.post_exhaustion && (
                        <div className="notice-bar warn" style={{ fontSize: 12.5 }}>
                          <span>
                            额度耗尽后用量（≥99.5% 之后）：
                            {formatTokens(tokensTotal(cyc.post_exhaustion.tokens))} Token，折算{' '}
                            {formatUSD(cyc.post_exhaustion.usd, true)}（
                            {formatInt(cyc.post_exhaustion.event_count)} 条事件）
                          </span>
                        </div>
                      )}

                      {(unpriced.length > 0 || unmatched.length > 0) && (
                        <div
                          style={{
                            display: 'grid',
                            gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))',
                            gap: 8,
                            fontSize: 12,
                          }}
                          className="tabular-nums"
                        >
                          {unpriced.length > 0 && (
                            <div style={{ border: '1px solid var(--border-subtle)', borderRadius: 5, padding: 8 }}>
                              <div style={{ fontWeight: 600, marginBottom: 4 }}>
                                未定价模型（{unpriced.length}，不按 $0 计）
                              </div>
                              {unpriced.map((m, i) => (
                                <div key={i} style={{ display: 'flex', justifyContent: 'space-between', gap: 6 }}>
                                  <span className={m.model ? 'mono' : undefined}>{formatModelName(m.model)}</span>
                                  <span style={{ color: 'var(--text-muted)' }}>
                                    {formatTokens(tokensTotal(m.tokens))} ({formatInt(m.event_count)} 条)
                                  </span>
                                </div>
                              ))}
                            </div>
                          )}
                          {unmatched.length > 0 && (
                            <div style={{ border: '1px solid var(--border-subtle)', borderRadius: 5, padding: 8 }}>
                              <div style={{ fontWeight: 600, marginBottom: 4 }}>
                                未匹配额度池模型（{unmatched.length}）
                              </div>
                              {unmatched.map((m, i) => (
                                <div key={i} style={{ display: 'flex', justifyContent: 'space-between', gap: 6 }}>
                                  <span className={m.model ? 'mono' : undefined}>{formatModelName(m.model)}</span>
                                  <span style={{ color: 'var(--text-muted)' }}>
                                    {formatTokens(tokensTotal(m.tokens))} ({formatInt(m.event_count)} 条)
                                  </span>
                                </div>
                              ))}
                            </div>
                          )}
                        </div>
                      )}
                    </div>
                  </section>
                );
              })}

              {/* Natural Windows */}
              {cyclesData.natural_windows && cyclesData.natural_windows.length > 0 && (
                <section className="panel">
                  <div className="panel-header">
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                      <span style={{ fontWeight: 600, fontSize: 14 }}>无配额观测账号统计</span>
                      <span className="status-pill delayed">非官方周期</span>
                    </div>
                    <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                      按自然窗口统计本人用量
                    </span>
                  </div>

                  <div className="desktop-only-table data-table-wrap">
                    <table className="data-table">
                      <thead>
                        <tr>
                          <th>账号</th>
                          <th>窗口</th>
                          <th>时间范围</th>
                          <th className="right">事件</th>
                          <th className="right">总 Token</th>
                          <th className="right">折算费用</th>
                        </tr>
                      </thead>
                      <tbody className="tabular-nums">
                        {cyclesData.natural_windows.map((w, idx) => (
                          <tr key={`${w.quota_group_id || 'all'}-${w.kind}-${idx}`}>
                            <td>
                              {w.quota_group_id
                                ? formatAccountDisplay(w.quota_group_id, accountDisplayMap, w.quota_group_name)
                                : w.quota_group_name || '全部'}
                            </td>
                            <td>
                              {w.label}{' '}
                              <span className="status-pill neutral">
                                {w.unofficial_label || '非官方周期'}
                              </span>
                            </td>
                            <td style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                              {formatDateTime(w.starts_at)} ~ {formatDateTime(w.ends_at)}
                            </td>
                            <td className="right">{formatInt(w.event_count)}</td>
                            <td className="right">{formatTokens(tokensTotal(w.tokens))}</td>
                            <td className="right">{formatUSD(w.reported_usd, true)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>

                  <div className="mobile-only-cards" style={{ padding: 10 }}>
                    <div className="mobile-stack-list tabular-nums">
                      {cyclesData.natural_windows.map((w, idx) => (
                        <div key={`${w.quota_group_id || 'all'}-${w.kind}-${idx}`} className="mobile-stack-item">
                          <div className="mobile-stack-head">
                            <span style={{ fontWeight: 600 }}>
                              {w.quota_group_id
                                ? formatAccountDisplay(w.quota_group_id, accountDisplayMap, w.quota_group_name)
                                : w.quota_group_name || '全部'}
                            </span>
                            <span className="status-pill neutral">{w.label} · 非官方周期</span>
                          </div>
                          <div className="mobile-kv-grid">
                            <div>
                              <span className="mobile-kv-label">费用:</span>
                              <strong>{formatUSD(w.reported_usd, true)}</strong>
                            </div>
                            <div>
                              <span className="mobile-kv-label">Token:</span>
                              {formatTokens(tokensTotal(w.tokens))} ({formatInt(w.event_count)} 条)
                            </div>
                          </div>
                        </div>
                      ))}
                    </div>
                  </div>
                </section>
              )}
            </>
          )}
        </div>
      ) : null}

      {/* Latest raw quota observations */}
      <section className="panel">
        <div className="panel-header">
          <span style={{ fontWeight: 600, fontSize: 14 }}>最近配额观测记录</span>
          <span style={{ fontSize: 12, color: 'var(--text-muted)' }} className="tabular-nums">
            共 {observations.length} 条
          </span>
        </div>
        {observations.length === 0 ? (
          <div style={{ padding: 18, textAlign: 'center', fontSize: 13, color: 'var(--text-muted)' }}>
            当前时间范围内暂无配额观测记录
          </div>
        ) : (
          <>
            <div className="desktop-only-table data-table-wrap">
              <table className="data-table">
                <thead>
                  <tr>
                    <th>观测时间（本地）</th>
                    <th>账号</th>
                    <th>客户端</th>
                    <th>额度池</th>
                    <th className="right">官方已用</th>
                    <th>重置时间</th>
                    <th>档位</th>
                  </tr>
                </thead>
                <tbody className="tabular-nums">
                  {observations.slice(0, 30).map((ob) => (
                    <tr key={ob.id}>
                      <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                        {formatDateTime(ob.effective_observed_at, true)}
                      </td>
                      <td style={{ fontWeight: 500 }}>
                        {formatAccountDisplay(ob.account_key, accountDisplayMap)}
                      </td>
                      <td>{clientLabel(ob.client)}</td>
                      <td className="mono" style={{ fontSize: 12 }}>
                        {ob.quota_pool}
                      </td>
                      <td className="right" style={{ fontWeight: 600 }}>
                        {formatPercent(ob.used_fraction * 100, 1)}
                      </td>
                      <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                        {formatDateTime(ob.reset_at)}
                      </td>
                      <td>{ob.plan_tier || '—'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            <div className="mobile-only-cards" style={{ padding: 10 }}>
              <div className="mobile-stack-list tabular-nums">
                {observations.slice(0, 20).map((ob) => (
                  <div key={ob.id} className="mobile-stack-item">
                    <div className="mobile-stack-head">
                      <span style={{ fontWeight: 600 }}>
                        {formatAccountDisplay(ob.account_key, accountDisplayMap)}
                      </span>
                      <span style={{ fontWeight: 700 }}>{formatPercent(ob.used_fraction * 100, 1)}</span>
                    </div>
                    <div className="mobile-kv-grid">
                      <div>
                        <span className="mobile-kv-label">额度池:</span>
                        <span className="mono">{ob.quota_pool}</span>
                      </div>
                      <div>
                        <span className="mobile-kv-label">重置:</span>
                        {formatDateTime(ob.reset_at)}
                      </div>
                      <div>
                        <span className="mobile-kv-label">观测:</span>
                        {formatRelativeTime(ob.effective_observed_at)}
                      </div>
                      <div>
                        <span className="mobile-kv-label">客户端:</span>
                        {clientLabel(ob.client)}
                      </div>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </>
        )}
      </section>
    </div>
  );
}
