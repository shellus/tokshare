import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, SegmentedControl } from '@mantine/core';
import { RefreshCw } from 'lucide-react';
import { api } from '../../api/client';
import type { CyclesResult, PersonalAccount, PersonalObservation } from '../../api/types';
import { AccountDisplay } from '../../components/AccountDisplay';
import { CycleShareBar } from '../../components/CycleShareBar';
import { QuotaValueSummary } from '../../components/QuotaValueSummary';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import {
  buildAccountMetaMap,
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
  resolveTimeRange,
  tokensTotal,
} from '../../utils/format';
import { usePersonalOutlet } from './PersonalLayout';
import { quotaPoolLabel } from '../../utils/quotaPool';
import { formatAppliedWeights } from '../../utils/shareBar';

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

  const accountMetaMap = useMemo(() => buildAccountMetaMap(accounts), [accounts]);

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">个人配额周期</h1>
          <p className="page-subtitle">
            展示本人各账号的官方已用百分比与用量，不计算多人份额与未上报缺口。
          </p>
        </div>
        <div className="action-row">
          <SegmentedControl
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
            variant="default"
            loading={refreshing}
            leftSection={<RefreshCw size={15} />}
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
        <div className="page-stack">
          {cyclesData.cycles.length === 0 &&
          (!cyclesData.natural_windows || cyclesData.natural_windows.length === 0) ? (
            <EmptyState
              title="当前时间范围内暂无官方周期"
              description="客户端通过 statusLine 或插件采集到官方配额观测后，会在此自动归并展示。"
            />
          ) : (
            <>
              {cyclesData.cycles.map((cyc) => {
                const unpriced = cyc.unpriced_models || [];
                const unmatched = cyc.unmatched_models || [];
                return (
                  <section key={cyc.id} className="panel">
                    <div className="panel-header">
                      <div className="action-row">
                        <AccountDisplay
                          account={{
                            account_key: cyc.account_key,
                            label: cyc.account_label,
                            provider: cyc.provider,
                          }}
                          metaMap={accountMetaMap}
                          layout="inline"
                        />
                        <span className="status-pill neutral" title={cyc.quota_pool}>{quotaPoolLabel(cyc.quota_pool)}</span>
                        {(cyc.quota_tier_label || cyc.plan_tier) && (
                          <span
                            className="status-pill accent"
                            title={
                              cyc.quota_tier_label && cyc.plan_tier && cyc.plan_tier !== cyc.quota_tier_label
                                ? `观测档位：${cyc.plan_tier}`
                                : undefined
                            }
                          >
                            {cyc.quota_tier_label || cyc.plan_tier}
                          </span>
                        )}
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
                        {cyc.drop_times?.map((ts) => (
                          <span key={ts} className="status-pill neutral">已用比例回落 · {formatDateTime(ts)}</span>
                        ))}
                        {cyc.unknown_window && (
                          <span className="status-pill delayed">
                            {cyc.unknown_window_label || '未知窗口'}
                          </span>
                        )}
                      </div>
                      <div className="text-caption mono">
                        {formatDateTime(cyc.starts_at)} ~ {formatDateTime(cyc.ends_at)} · 重置于{' '}
                        {formatRelativeTime(cyc.reset_at)}
                      </div>
                    </div>

                    <div className="panel-body-stack">
                      <CycleShareBar cycle={cyc} mode="personal" />

                      <QuotaValueSummary cycle={cyc} />

                      <div className="setting-row-divider action-row text-secondary tabular-nums" style={{ gap: '8px 24px' }}>
                        <span>
                          {cyc.quota_weighted ? '本人列表价美元：' : '本人折算美元：'}
                          <strong className="mono text-strong">
                            {formatUSD(cyc.reported_usd, true)}
                          </strong>
                        </span>
                        {cyc.quota_weighted && cyc.quota_usd !== undefined && (
                          <span
                            title={`含模型额度权重（${formatAppliedWeights(cyc.applied_weights)}），统计覆盖率按额度等值计算`}
                          >
                            额度等值：
                            <strong className="mono text-strong">
                              {formatUSD(cyc.quota_usd, true)}
                            </strong>
                            <span className="text-caption">
                              （{formatAppliedWeights(cyc.applied_weights)}，用于统计覆盖率）
                            </span>
                          </span>
                        )}
                        <span>
                          本人总 Token：
                          <strong className="mono text-strong">
                            {formatTokens(tokensTotal(cyc.tokens))}
                          </strong>
                        </span>
                        <span>
                          事件数：<span className="mono">{formatInt(cyc.event_count)}</span>
                        </span>
                        {cyc.before_earliest_price && (
                          <span className="status-pill delayed">
                            含早于最早价格表日期的事件（按最早已知价折算）
                          </span>
                        )}
                      </div>

                      {cyc.post_exhaustion && (
                        <div className="notice-bar warn">
                          <span>
                            额度耗尽后用量（≥99.5% 至恢复或重置）：
                            <span className="mono">{formatTokens(tokensTotal(cyc.post_exhaustion.tokens))}</span> Token，折算{' '}
                            <span className="mono">{formatUSD(cyc.post_exhaustion.usd, true)}</span>（
                            <span className="mono">{formatInt(cyc.post_exhaustion.event_count)}</span> 条事件）
                          </span>
                        </div>
                      )}

                      {(unpriced.length > 0 || unmatched.length > 0) && (
                        <div className="form-grid">
                          {unpriced.length > 0 && (
                            <div className="inset-box form-stack" style={{ gap: 8 }}>
                              <div className="text-strong text-secondary">
                                未定价模型（{unpriced.length}，不按 $0 计）
                              </div>
                              {unpriced.map((m, i) => (
                                <div key={i} className="setting-row text-caption">
                                  <span className={m.model ? 'mono text-break' : undefined}>
                                    {formatModelName(m.model)}
                                  </span>
                                  <span className="mono nowrap">
                                    {formatTokens(tokensTotal(m.tokens))} ({formatInt(m.event_count)} 条)
                                  </span>
                                </div>
                              ))}
                            </div>
                          )}
                          {unmatched.length > 0 && (
                            <div className="inset-box form-stack" style={{ gap: 8 }}>
                              <div className="text-strong text-secondary">
                                未匹配额度池模型（{unmatched.length}）
                              </div>
                              {unmatched.map((m, i) => (
                                <div key={i} className="setting-row text-caption">
                                  <span className={m.model ? 'mono text-break' : undefined}>
                                    {formatModelName(m.model)}
                                  </span>
                                  <span className="mono nowrap">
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
                    <div className="action-row">
                      <h2 className="panel-title">无配额观测账号统计</h2>
                      <span className="status-pill delayed">非官方周期</span>
                    </div>
                    <span className="text-caption">按自然窗口统计本人用量</span>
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
                      <tbody>
                        {cyclesData.natural_windows.map((w, idx) => (
                          <tr key={`${w.account_key || 'all'}-${w.kind}-${idx}`}>
                            <td>
                              {w.account_key ? (
                                <AccountDisplay
                                  account={{
                                    account_key: w.account_key,
                                    label: w.account_label,
                                  }}
                                  metaMap={accountMetaMap}
                                />
                              ) : (
                                <span className="table-primary">{w.account_label || '全部'}</span>
                              )}
                            </td>
                            <td>
                              {w.label}{' '}
                              <span className="status-pill neutral">
                                {w.unofficial_label || '非官方周期'}
                              </span>
                            </td>
                            <td className="mono text-caption nowrap">
                              {formatDateTime(w.starts_at)} ~ {formatDateTime(w.ends_at)}
                            </td>
                            <td className="right">{formatInt(w.event_count)}</td>
                            <td className="right">{formatTokens(tokensTotal(w.tokens))}</td>
                            <td className="right text-strong">{formatUSD(w.reported_usd, true)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>

                  <div className="mobile-only-cards" style={{ padding: 12 }}>
                    <div className="mobile-stack-list tabular-nums">
                      {cyclesData.natural_windows.map((w, idx) => (
                        <div key={`${w.account_key || 'all'}-${w.kind}-${idx}`} className="mobile-stack-item">
                          <div className="mobile-stack-head">
                            {w.account_key ? (
                              <AccountDisplay
                                account={{
                                  account_key: w.account_key,
                                  label: w.account_label,
                                }}
                                metaMap={accountMetaMap}
                              />
                            ) : (
                              <span className="table-primary text-break">{w.account_label || '全部'}</span>
                            )}
                            <span className="status-pill neutral">{w.label} · 非官方周期</span>
                          </div>
                          <div className="mobile-kv-grid">
                            <div>
                              <span className="mobile-kv-label">费用:</span>
                              <strong className="mono">{formatUSD(w.reported_usd, true)}</strong>
                            </div>
                            <div>
                              <span className="mobile-kv-label">Token:</span>
                              <span className="mono">
                                {formatTokens(tokensTotal(w.tokens))} ({formatInt(w.event_count)} 条)
                              </span>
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
          <h2 className="panel-title">最近配额观测记录</h2>
          <span className="text-caption mono">共 {observations.length} 条</span>
        </div>
        {observations.length === 0 ? (
          <div className="panel-empty">当前时间范围内暂无配额观测记录</div>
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
                <tbody>
                  {observations.slice(0, 30).map((ob) => (
                    <tr key={ob.id}>
                      <td className="nowrap mono">{formatDateTime(ob.effective_observed_at, true)}</td>
                      <td>
                        <AccountDisplay
                          account={{
                            account_key: ob.account_key,
                            clients: ob.client ? [ob.client] : undefined,
                          }}
                          metaMap={accountMetaMap}
                          layout="inline"
                        />
                      </td>
                      <td>{clientLabel(ob.client)}</td>
                      <td title={ob.quota_pool}>{quotaPoolLabel(ob.quota_pool)}</td>
                      <td className="right text-strong">
                        {formatPercent(ob.used_fraction * 100, 1)}
                      </td>
                      <td className="nowrap mono">{formatDateTime(ob.reset_at)}</td>
                      <td>{ob.plan_tier || '—'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            <div className="mobile-only-cards" style={{ padding: 12 }}>
              <div className="mobile-stack-list tabular-nums">
                {observations.slice(0, 20).map((ob) => (
                  <div key={ob.id} className="mobile-stack-item">
                    <div className="mobile-stack-head">
                      <AccountDisplay
                        account={{
                          account_key: ob.account_key,
                          clients: ob.client ? [ob.client] : undefined,
                        }}
                        metaMap={accountMetaMap}
                      />
                      <span className="mono text-strong">{formatPercent(ob.used_fraction * 100, 1)}</span>
                    </div>
                    <div className="mobile-kv-grid">
                      <div>
                        <span className="mobile-kv-label">额度池:</span>
                        <span title={ob.quota_pool}>{quotaPoolLabel(ob.quota_pool)}</span>
                      </div>
                      <div>
                        <span className="mobile-kv-label">重置:</span>
                        <span className="mono">{formatDateTime(ob.reset_at)}</span>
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
