import { useCallback, useEffect, useState } from 'react';
import { Button, SegmentedControl, Switch } from '@mantine/core';
import { RefreshCw } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import { buildMockPersonalCycles } from '../../api/mockCycles';
import type { CyclesResult, PersonalObservation } from '../../api/types';
import { CycleShareBar } from '../../components/CycleShareBar';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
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
  const [observations, setObservations] = useState<PersonalObservation[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [previewMock, setPreviewMock] = useState(false);

  const fetchData = useCallback(
    async (silent = false) => {
      if (silent) setRefreshing(true);
      else setLoading(true);
      setError(null);

      const { from, to } = resolveTimeRange(filters.range);
      const [obsRes, cycRes] = await Promise.allSettled([
        api.getMeObservations({ from, to, limit: 100 }),
        api.getMeCycles({ from, to, tz_offset: getTzOffsetMinutes() }),
      ]);

      if (obsRes.status === 'fulfilled') {
        setObservations(obsRes.value.observations || []);
      }

      if (cycRes.status === 'fulfilled') {
        setCyclesData(cycRes.value);
        setPreviewMock(false);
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

  const is501 = error instanceof ApiError && error.isNotImplemented;
  const effectiveData = cyclesData ?? (is501 && previewMock ? buildMockPersonalCycles() : null);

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

      {error !== null && (
        <ErrorState
          error={error}
          onRetry={() => void fetchData(false)}
          extraAction={
            is501 ? (
              <Switch
                size="xs"
                checked={previewMock}
                onChange={(e) => setPreviewMock(e.currentTarget.checked)}
                label="前端示例数据预览（非实时）"
              />
            ) : undefined
          }
        />
      )}

      {previewMock && is501 && (
        <div className="notice-bar warn">
          <span>当前展示的是前端内置示例数据，仅用于在服务端装配周期引擎前预览界面结构，非你的真实账户数据。</span>
        </div>
      )}

      {loading && !effectiveData ? (
        <PanelSkeleton rows={5} />
      ) : effectiveData ? (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          {effectiveData.cycles.length === 0 && (!effectiveData.natural_windows || effectiveData.natural_windows.length === 0) ? (
            <EmptyState
              title="当前时间范围内暂无官方周期"
              description="客户端通过 statusLine 或插件采集到官方配额观测后，会在此自动归并展示。"
            />
          ) : (
            <>
              {effectiveData.cycles.map((cyc) => (
                <section key={cyc.id} className="panel">
                  <div className="panel-header">
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                      <span style={{ fontWeight: 600, fontSize: 14 }}>{cyc.quota_group_name}</span>
                      <span className="status-pill neutral">{cyc.quota_pool}</span>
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
                        <span className="status-pill delayed">{cyc.unknown_window_label || '未知窗口'}</span>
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
                        本人折算美元：<strong style={{ color: 'var(--text-primary)' }}>{formatUSD(cyc.reported_usd, true)}</strong>
                      </span>
                      <span>
                        本人总 Token：<strong style={{ color: 'var(--text-primary)' }}>{formatTokens(tokensTotal(cyc.tokens))}</strong>
                      </span>
                      <span>事件数：{formatInt(cyc.event_count)}</span>
                      {cyc.before_earliest_price && (
                        <span className="status-pill delayed">含早于最早价格表日期的事件（按最早已知价折算）</span>
                      )}
                    </div>

                    {cyc.post_exhaustion && (
                      <div className="notice-bar warn" style={{ fontSize: 12.5 }}>
                        <span>
                          额度耗尽后用量（≥99.5% 之后）：{formatTokens(tokensTotal(cyc.post_exhaustion.tokens))} Token，折算{' '}
                          {formatUSD(cyc.post_exhaustion.usd, true)}（{formatInt(cyc.post_exhaustion.event_count)} 条事件）
                        </span>
                      </div>
                    )}
                  </div>
                </section>
              ))}

              {/* Natural Windows (when no observations exist) */}
              {effectiveData.natural_windows && effectiveData.natural_windows.length > 0 && (
                <section className="panel">
                  <div className="panel-header">
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                      <span style={{ fontWeight: 600, fontSize: 14 }}>无配额观测账号统计</span>
                      <span className="status-pill delayed">非官方周期</span>
                    </div>
                    <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                      该账号暂无官方配额观测，按自然时间窗口统计本人用量
                    </span>
                  </div>
                  <div className="data-table-wrap">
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
                        {effectiveData.natural_windows.map((w, idx) => (
                          <tr key={`${w.quota_group_id || 'all'}-${w.kind}-${idx}`}>
                            <td>{w.quota_group_name || '全部'}</td>
                            <td>
                              {w.label} <span className="status-pill neutral">{w.unofficial_label || '非官方周期'}</span>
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
                </section>
              )}
            </>
          )}
        </div>
      ) : null}

      {/* Latest raw quota observations (always works via real /api/v1/me/observations) */}
      <section className="panel">
        <div className="panel-header">
          <span style={{ fontWeight: 600, fontSize: 14 }}>最近配额观测记录（实时）</span>
          <span style={{ fontSize: 12, color: 'var(--text-muted)' }} className="tabular-nums">
            共 {observations.length} 条
          </span>
        </div>
        {observations.length === 0 ? (
          <div style={{ padding: 18, textAlign: 'center', fontSize: 13, color: 'var(--text-muted)' }}>
            当前时间范围内暂无配额观测记录
          </div>
        ) : (
          <div className="data-table-wrap">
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
                    <td className="mono" style={{ fontSize: 12 }}>
                      {ob.account_key}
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
        )}
      </section>
    </div>
  );
}
