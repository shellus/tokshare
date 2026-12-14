import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, SegmentedControl, Select } from '@mantine/core';
import { AlertTriangle, ChevronDown, ChevronRight, RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type { Cycle, CyclesResult, QuotaGroup } from '../../api/types';
import { AccountDisplay, ProviderBadge } from '../../components/AccountDisplay';
import { CycleShareBar } from '../../components/CycleShareBar';
import { QuotaValueSummary } from '../../components/QuotaValueSummary';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import {
  type AccountMetaMap,
  formatAccountDisplay,
  formatModelName,
  isAccountQuotaGroupId,
} from '../../utils/accountLabel';
import {
  cycleStatusLabel,
  formatDateTime,
  formatInt,
  formatPercent,
  formatRelativeTime,
  formatShareRatio,
  formatTokens,
  formatUSD,
  getTzOffsetMinutes,
  incompleteReasonLabel,
  kStatusLabel,
  providerLabel,
  resolveTimeRange,
  tokensTotal,
} from '../../utils/format';
import { getMemberColor } from '../../utils/memberColors';
import { usePoolOutlet } from './PoolLayout';
import { quotaPoolLabel } from '../../utils/quotaPool';

const DEFAULT_CAVEAT = '若有人从始至终漏报固定比例，K 会被同比压低，未上报缺口 G 无法发现。';

const POOL_CYCLES_SCHEMA = {
  defaults: {
    range: '7d',
    quota_group_id: '',
    quota_pool: '',
    status: '',
  },
  validate: {
    range: (v: string) => (['24h', '7d', '30d', 'all'].includes(v) ? v : null),
    status: (v: string) => (['active', 'ended', 'early_reset', 'conflict'].includes(v) ? v : null),
  },
};

export default function PoolCyclesPage() {
  const { poolId, poolInfo, accountMetaMap, refreshTick } = usePoolOutlet();
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState(
    `tokshare:pool:${poolId}:cycles:v1`,
    POOL_CYCLES_SCHEMA,
  );

  const [cyclesData, setCyclesData] = useState<CyclesResult | null>(null);
  const [groups, setGroups] = useState<QuotaGroup[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [expandedRows, setExpandedRows] = useState<Record<string, boolean>>({});

  const fetchData = useCallback(
    async (silent = false) => {
      if (silent) setRefreshing(true);
      else setLoading(true);
      setError(null);

      const { from, to } = resolveTimeRange(filters.range);
      const [grpRes, cycRes] = await Promise.allSettled([
        api.getPoolQuotaGroups(poolId),
        api.getPoolCycles(poolId, {
          from,
          to,
          quota_group_id: filters.quota_group_id || undefined,
          quota_pool: filters.quota_pool || undefined,
          tz_offset: getTzOffsetMinutes(),
        }),
      ]);

      if (grpRes.status === 'fulfilled') {
        setGroups(grpRes.value.quota_groups || []);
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
    [poolId, filters.range, filters.quota_group_id, filters.quota_pool],
  );

  useEffect(() => {
    void fetchData(false);
  }, [fetchData]);

  useEffect(() => {
    if (refreshTick > 0) void fetchData(true);
  }, [refreshTick, fetchData]);

  const visibleCycles = useMemo(() => {
    if (!cyclesData) return [];
    return (cyclesData.cycles || []).filter((c) => {
      if (filters.status && c.status !== filters.status) return false;
      return true;
    });
  }, [cyclesData, filters.status]);

  const poolNamesInCycles = useMemo(() => {
    const s = new Set<string>();
    for (const c of cyclesData?.cycles || []) {
      if (c.quota_pool) s.add(c.quota_pool);
    }
    return Array.from(s).sort();
  }, [cyclesData]);

  const toggleExpand = (key: string) => {
    setExpandedRows((prev) => ({ ...prev, [key]: !prev[key] }));
  };

  const caveats = cyclesData?.caveats?.length ? cyclesData.caveats : [DEFAULT_CAVEAT];

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">{poolInfo.name} · 周期与份额</h1>
          <p className="page-subtitle">
            按官方重置窗口归并额度组观测，区分「官方已用 %」「成员份额（纯色）」与「未上报缺口估算（斜纹）」。
          </p>
        </div>
        <Button
          variant="default"
          loading={refreshing}
          leftSection={<RefreshCw size={15} />}
          onClick={() => void fetchData(true)}
        >
          刷新
        </Button>
      </div>

      {/* Honest K limitation caveat required by cycles.md */}
      <div className="notice-bar">
        <div>
          <strong className="text-strong">算法与误差说明：</strong>
          {caveats.join(' ')} 样本少于 5 个完整周期时不估算缺口；估算缺口低于应有用量 10% 时按噪声归零；未定价与未匹配模型均直接列出，不按 0 美元静默计入。社区实测参考美元按主力模型口径估算，统计覆盖率受模型计价权重、缓存策略、隐藏后台开销与未接入设备影响，仅作参考。
        </div>
      </div>

      {/* Filter Bar */}
      <div className="filter-bar">
        <div>
          <span className="filter-field-label">时间范围</span>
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
        </div>

        <Select
          label="额度组"
          data={[
            { value: '', label: '全部额度组' },
            ...groups.map((g) => ({
              value: g.id,
              label: g.is_default
                ? formatAccountDisplay(g.id, accountMetaMap, g.name)
                : `${g.name}${g.provider ? ` (${providerLabel(g.provider)})` : ''}`,
            })),
          ]}
          value={filters.quota_group_id}
          onChange={(v) => setFilters({ quota_group_id: v ?? '' })}
          style={{ width: 220, maxWidth: '100%' }}
          allowDeselect={false}
        />

        <Select
          label="额度池"
          data={[
            { value: '', label: '全部额度池' },
            ...poolNamesInCycles.map((p) => ({ value: p, label: quotaPoolLabel(p) })),
          ]}
          value={filters.quota_pool}
          onChange={(v) => setFilters({ quota_pool: v ?? '' })}
          style={{ width: 165, maxWidth: '100%' }}
          allowDeselect={false}
        />

        <Select
          label="周期状态"
          data={[
            { value: '', label: '全部状态' },
            { value: 'active', label: '进行中' },
            { value: 'ended', label: '已结束' },
            { value: 'early_reset', label: '提前重置' },
            { value: 'conflict', label: '观测冲突' },
          ]}
          value={filters.status}
          onChange={(v) => setFilters({ status: v ?? '' })}
          style={{ width: 145, maxWidth: '100%' }}
          allowDeselect={false}
        />

        {hasActiveFilters && (
          <Button variant="subtle" color="gray" leftSection={<X size={15} />} onClick={clearFilters}>
            清除筛选
          </Button>
        )}
      </div>

      {/* 501 / Error handling */}
      {error !== null && <ErrorState error={error} onRetry={() => void fetchData(false)} />}

      {loading && !cyclesData ? (
        <PanelSkeleton rows={7} />
      ) : cyclesData ? (
        <div className="page-stack">
          {visibleCycles.length === 0 ? (
            <EmptyState
              title="当前筛选条件下暂无官方周期"
              description="当池内共享账号上报官方配额观测且已用大于 0% 时，服务端将按额度组自动归并周期。"
            />
          ) : (
            visibleCycles.map((cyc) => (
              <CycleDetailPanel
                key={cyc.id}
                cycle={cyc}
                accountMetaMap={accountMetaMap}
                expandedRows={expandedRows}
                onToggleExpand={toggleExpand}
              />
            ))
          )}

          {/* Global unmatched models */}
          {cyclesData.unmatched_models && cyclesData.unmatched_models.length > 0 && (
            <section className="panel">
              <div className="panel-header">
                <h2 className="panel-title">未匹配额度池的模型（全池汇总）</h2>
                <span className="status-pill delayed">不静默丢弃</span>
              </div>
              <div className="desktop-only-table data-table-wrap">
                <table className="data-table">
                  <thead>
                    <tr>
                      <th>模型</th>
                      <th>归一模型名</th>
                      <th className="right">事件数</th>
                      <th className="right">总 Token</th>
                      <th className="right">折算费用</th>
                    </tr>
                  </thead>
                  <tbody>
                    {cyclesData.unmatched_models.map((m, idx) => (
                      <tr key={`${m.model}-${idx}`}>
                        <td className={m.model ? 'mono' : undefined}>{formatModelName(m.model)}</td>
                        <td className="mono text-caption">{m.normalized_model || '—'}</td>
                        <td className="right">{formatInt(m.event_count)}</td>
                        <td className="right">{formatTokens(tokensTotal(m.tokens))}</td>
                        <td className="right">{m.usd ? formatUSD(m.usd, true) : '未定价'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              <div className="mobile-only-cards" style={{ padding: 12 }}>
                <div className="mobile-stack-list tabular-nums">
                  {cyclesData.unmatched_models.map((m, idx) => (
                    <div key={`${m.model}-${idx}`} className="mobile-stack-item">
                      <div className="mobile-stack-head">
                        <span className={`table-primary text-break${m.model ? ' mono' : ''}`}>
                          {formatModelName(m.model)}
                        </span>
                        <span className="mono">{m.usd ? formatUSD(m.usd, true) : '未定价'}</span>
                      </div>
                      <div className="mobile-kv-grid">
                        <div>
                          <span className="mobile-kv-label">Token:</span>
                          <span className="mono">{formatTokens(tokensTotal(m.tokens))}</span>
                        </div>
                        <div>
                          <span className="mobile-kv-label">事件:</span>
                          <span className="mono">{formatInt(m.event_count)}</span> 条
                        </div>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            </section>
          )}

          {/* Natural Windows */}
          {cyclesData.natural_windows && cyclesData.natural_windows.length > 0 && (
            <section className="panel">
              <div className="panel-header">
                <div className="action-row">
                  <h2 className="panel-title">无官方观测的额度组 / 账号</h2>
                  <span className="status-pill delayed">非官方周期</span>
                </div>
                <span className="text-caption">按自然窗口汇总已上报用量，不代表官方重置窗口</span>
              </div>

              <div className="desktop-only-table data-table-wrap">
                <table className="data-table">
                  <thead>
                    <tr>
                      <th>额度组 / 账号</th>
                      <th>窗口</th>
                      <th>时间范围（本地）</th>
                      <th>成员分布</th>
                      <th className="right">总 Token</th>
                      <th className="right">折算费用</th>
                    </tr>
                  </thead>
                  <tbody>
                    {cyclesData.natural_windows.map((w, idx) => {
                      const isAccGroup = isAccountQuotaGroupId(w.quota_group_id, accountMetaMap);
                      return (
                        <tr key={`${w.quota_group_id || 'pool'}-${w.kind}-${idx}`}>
                          <td>
                            {isAccGroup && w.quota_group_id ? (
                              <AccountDisplay
                                account={{
                                  account_key: w.quota_group_id,
                                  label: w.quota_group_name,
                                }}
                                metaMap={accountMetaMap}
                              />
                            ) : (
                              <span className="table-primary">{w.quota_group_name || '全池'}</span>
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
                          <td>
                            {(w.members || []).length > 0
                              ? (w.members || [])
                                  .map((m) => `${m.nickname} ${formatShareRatio(m.share)}`)
                                  .join(' · ')
                              : '—'}
                          </td>
                          <td className="right">{formatTokens(tokensTotal(w.tokens))}</td>
                          <td className="right text-strong">{formatUSD(w.reported_usd, true)}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>

              <div className="mobile-only-cards" style={{ padding: 12 }}>
                <div className="mobile-stack-list tabular-nums">
                  {cyclesData.natural_windows.map((w, idx) => {
                    const isAccGroup = isAccountQuotaGroupId(w.quota_group_id, accountMetaMap);
                    return (
                      <div key={`${w.quota_group_id || 'pool'}-${w.kind}-${idx}`} className="mobile-stack-item">
                        <div className="mobile-stack-head">
                          {isAccGroup && w.quota_group_id ? (
                            <AccountDisplay
                              account={{
                                account_key: w.quota_group_id,
                                label: w.quota_group_name,
                              }}
                              metaMap={accountMetaMap}
                            />
                          ) : (
                            <span className="table-primary text-break">
                              {w.quota_group_name || '全池'}
                            </span>
                          )}
                          <span className="status-pill neutral">{w.label} · 非官方周期</span>
                        </div>
                        <div className="mobile-kv-grid">
                          <div>
                            <span className="mobile-kv-label">折算费用:</span>
                            <strong className="mono">{formatUSD(w.reported_usd, true)}</strong>
                          </div>
                          <div>
                            <span className="mobile-kv-label">总 Token:</span>
                            <span className="mono">{formatTokens(tokensTotal(w.tokens))}</span>
                          </div>
                        </div>
                        {(w.members || []).length > 0 && (
                          <div className="text-caption">
                            成员：
                            {(w.members || [])
                              .map((m) => `${m.nickname} ${formatShareRatio(m.share)}`)
                              .join(' · ')}
                          </div>
                        )}
                        <div className="text-caption mono">
                          {formatDateTime(w.starts_at)} ~ {formatDateTime(w.ends_at)}
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>
            </section>
          )}
        </div>
      ) : null}
    </div>
  );
}

function CycleDetailPanel({
  cycle,
  accountMetaMap,
  expandedRows,
  onToggleExpand,
}: {
  cycle: Cycle;
  accountMetaMap: AccountMetaMap;
  expandedRows: Record<string, boolean>;
  onToggleExpand: (key: string) => void;
}) {
  const members = cycle.members || [];
  const suspicious = cycle.suspicious_intervals || [];
  const conflicts = cycle.conflict_observations || [];
  const unpriced = cycle.unpriced_models || [];
  const unmatched = cycle.unmatched_models || [];
  const incompleteReasons = cycle.incomplete_reasons || [];

  const isSingleAccountGroup = isAccountQuotaGroupId(cycle.quota_group_id, accountMetaMap);

  return (
    <section className="panel">
      {/* Cycle Header */}
      <div className="panel-header">
        <div className="action-row">
          {isSingleAccountGroup ? (
            <AccountDisplay
              account={{
                account_key: cycle.quota_group_id,
                label: cycle.quota_group_name,
                provider: cycle.provider,
              }}
              metaMap={accountMetaMap}
              layout="inline"
            />
          ) : (
            <>
              {cycle.provider && <ProviderBadge provider={cycle.provider} />}
              <h2 className="panel-title">{cycle.quota_group_name}</h2>
            </>
          )}
          <span className="status-pill neutral" title={cycle.quota_pool}>{quotaPoolLabel(cycle.quota_pool)}</span>
          {(cycle.quota_tier_label || cycle.plan_tier) && (
            <span
              className="status-pill accent"
              title={
                cycle.quota_tier_label && cycle.plan_tier && cycle.plan_tier !== cycle.quota_tier_label
                  ? `观测档位：${cycle.plan_tier}`
                  : undefined
              }
            >
              {cycle.quota_tier_label || cycle.plan_tier}
            </span>
          )}
          <span
            className={`status-pill ${
              cycle.status === 'active'
                ? 'online'
                : cycle.status === 'conflict'
                  ? 'offline'
                  : cycle.status === 'early_reset'
                    ? 'delayed'
                    : 'neutral'
            }`}
          >
            {cycleStatusLabel(cycle.status)}
          </span>
          <span className={`status-pill ${cycle.complete ? 'online' : 'delayed'}`}>
            {cycle.complete ? '覆盖完整' : '覆盖不完整'}
          </span>
          <span className="status-pill neutral">{kStatusLabel(cycle.k_status, cycle.k_sample_count)}</span>
          {cycle.unknown_window && (
            <span className="status-pill delayed">{cycle.unknown_window_label || '未知窗口'}</span>
          )}
        </div>
        <div className="text-caption mono">
          <div>
            窗口：{formatDateTime(cycle.starts_at)} ~ {formatDateTime(cycle.ends_at)}
          </div>
          <div>
            重置：{formatDateTime(cycle.reset_at)}（{formatRelativeTime(cycle.reset_at)}）
            {cycle.last_observed_at ? ` · 最近观测 ${formatRelativeTime(cycle.last_observed_at)}` : ''}
          </div>
        </div>
      </div>

      <div className="panel-body-stack">
        <CycleShareBar cycle={cycle} mode="pool" />

        <QuotaValueSummary cycle={cycle} />

        {!cycle.complete && incompleteReasons.length > 0 && (
          <div className="notice-bar warn">
            <div>
              <strong className="text-strong">覆盖不完整原因（不参与 K 校准）：</strong>
              {incompleteReasons.map((r) => incompleteReasonLabel(r)).join('；')}
            </div>
          </div>
        )}

        {cycle.before_earliest_price && (
          <div className="notice-bar">
            本周期包含早于价格表最早生效日的事件，已按最早已知价格折算。
          </div>
        )}

        {/* Member Share Breakdown */}
        {members.length > 0 && (
          <div>
            <div className="section-label">成员份额明细（点击成员行可按账号展开）</div>

            <div className="desktop-only-table data-table-wrap data-table-framed">
              <table className="data-table">
                <thead>
                  <tr>
                    <th>成员</th>
                    <th className="right">份额</th>
                    {cycle.quota_weighted && <th className="right">额度等值</th>}
                    <th className="right">{cycle.quota_weighted ? '列表价美元' : '折算美元'}</th>
                    <th className="right">总 Token</th>
                    <th className="right">事件</th>
                    <th className="right">未定价事件</th>
                  </tr>
                </thead>
                <tbody>
                  {members.map((m) => {
                    const rowKey = `${cycle.id}:${m.user_id}`;
                    const hasAccounts = (m.accounts?.length ?? 0) > 0;
                    const expanded = Boolean(expandedRows[rowKey]);
                    const color = getMemberColor(m.user_id);
                    return (
                      <React.Fragment key={m.user_id}>
                        <tr
                          className={hasAccounts ? 'clickable' : undefined}
                          onClick={hasAccounts ? () => onToggleExpand(rowKey) : undefined}
                        >
                          <td>
                            <div className="action-row table-primary">
                              {hasAccounts ? (
                                expanded ? (
                                  <ChevronDown size={15} style={{ color: 'var(--text-muted)' }} />
                                ) : (
                                  <ChevronRight size={15} style={{ color: 'var(--text-muted)' }} />
                                )
                              ) : (
                                <span style={{ width: 15 }} />
                              )}
                              <span className="member-swatch" style={{ background: color }} />
                              <span>{m.nickname}</span>
                              {hasAccounts && (
                                <span className="text-caption" style={{ fontWeight: 400 }}>
                                  ({m.accounts!.length} 账号)
                                </span>
                              )}
                            </div>
                          </td>
                          <td className="right text-strong">{formatShareRatio(m.share)}</td>
                          {cycle.quota_weighted && (
                            <td className="right">{formatUSD(m.quota_usd ?? m.usd, true)}</td>
                          )}
                          <td className="right">{formatUSD(m.usd, true)}</td>
                          <td className="right">{formatTokens(tokensTotal(m.tokens))}</td>
                          <td className="right">{formatInt(m.event_count)}</td>
                          <td className="right">
                            {m.unpriced_count ? (
                              <span className="status-pill delayed">{formatInt(m.unpriced_count)}</span>
                            ) : (
                              '0'
                            )}
                          </td>
                        </tr>
                        {expanded &&
                          m.accounts?.map((acc) => (
                            <tr key={`${m.user_id}:${acc.account_key}`} className="row-inset">
                              <td style={{ paddingLeft: 44 }}>
                                <AccountDisplay
                                  account={acc.account_key}
                                  metaMap={accountMetaMap}
                                  layout="inline"
                                />
                              </td>
                              <td className="right text-caption">账号明细</td>
                              {cycle.quota_weighted && (
                                <td className="right">{formatUSD(acc.quota_usd ?? acc.usd, true)}</td>
                              )}
                              <td className="right">{formatUSD(acc.usd, true)}</td>
                              <td className="right">{formatTokens(tokensTotal(acc.tokens))}</td>
                              <td className="right">{formatInt(acc.event_count)}</td>
                              <td className="right">
                                {acc.unpriced_count ? formatInt(acc.unpriced_count) : '0'}
                              </td>
                            </tr>
                          ))}
                      </React.Fragment>
                    );
                  })}

                  {cycle.k_status === 'calibrated' && cycle.gap_usd > 0 && (
                    <tr className="row-inset">
                      <td>
                        <div className="action-row table-primary" style={{ paddingLeft: 23 }}>
                          <span className="member-swatch gap-hatch" />
                          <span>未上报缺口（估算）</span>
                        </div>
                      </td>
                      <td className="right text-strong">{formatShareRatio(cycle.gap_share)}</td>
                      {cycle.quota_weighted && (
                        <td className="right">{formatUSD(cycle.gap_usd, true)}</td>
                      )}
                      <td className="right">{cycle.quota_weighted ? '—' : formatUSD(cycle.gap_usd, true)}</td>
                      <td className="right text-muted">—</td>
                      <td className="right text-muted">—</td>
                      <td className="right text-muted">—</td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>

            <div className="mobile-only-cards">
              <div className="mobile-stack-list tabular-nums">
                {members.map((m) => {
                  const rowKey = `${cycle.id}:${m.user_id}`;
                  const hasAccounts = (m.accounts?.length ?? 0) > 0;
                  const expanded = Boolean(expandedRows[rowKey]);
                  const color = getMemberColor(m.user_id);
                  return (
                    <div key={m.user_id} className="mobile-stack-item">
                      <div
                        className="mobile-stack-head"
                        style={{ cursor: hasAccounts ? 'pointer' : 'default' }}
                        onClick={hasAccounts ? () => onToggleExpand(rowKey) : undefined}
                      >
                        <div className="action-row table-primary">
                          {hasAccounts &&
                            (expanded ? (
                              <ChevronDown size={15} style={{ color: 'var(--text-muted)' }} />
                            ) : (
                              <ChevronRight size={15} style={{ color: 'var(--text-muted)' }} />
                            ))}
                          <span className="member-swatch" style={{ background: color }} />
                          <span>{m.nickname}</span>
                          {hasAccounts && (
                            <span className="text-caption" style={{ fontWeight: 400 }}>
                              ({m.accounts!.length} 账号)
                            </span>
                          )}
                        </div>
                        <div className="mono text-strong">
                          {formatShareRatio(m.share)}{' '}
                          <span className="text-secondary" style={{ fontWeight: 500 }}>
                            {formatUSD(m.usd, true)}
                          </span>
                        </div>
                      </div>
                      <div className="mobile-kv-grid">
                        {cycle.quota_weighted && (
                          <div>
                            <span className="mobile-kv-label">额度等值:</span>
                            <span className="mono">{formatUSD(m.quota_usd ?? m.usd, true)}</span>
                          </div>
                        )}
                        <div>
                          <span className="mobile-kv-label">Token:</span>
                          <span className="mono">{formatTokens(tokensTotal(m.tokens))}</span>
                        </div>
                        <div>
                          <span className="mobile-kv-label">事件:</span>
                          <span className="mono">{formatInt(m.event_count)}</span>
                          {m.unpriced_count ? ` (${formatInt(m.unpriced_count)} 未定价)` : ''}
                        </div>
                      </div>
                      {expanded &&
                        m.accounts?.map((acc) => (
                          <div key={`${m.user_id}:${acc.account_key}`} className="inset-box">
                            <AccountDisplay
                              account={acc.account_key}
                              metaMap={accountMetaMap}
                            />
                            <div className="text-caption mono" style={{ marginTop: 4 }}>
                              {formatUSD(acc.usd, true)} · {formatTokens(tokensTotal(acc.tokens))} Token ·{' '}
                              {formatInt(acc.event_count)} 条
                            </div>
                          </div>
                        ))}
                    </div>
                  );
                })}

                {cycle.k_status === 'calibrated' && cycle.gap_usd > 0 && (
                  <div className="mobile-stack-item inset">
                    <div className="mobile-stack-head">
                      <div className="action-row table-primary">
                        <span className="member-swatch gap-hatch" />
                        <span>未上报缺口（估算）</span>
                      </div>
                      <div className="mono text-strong">
                        {formatShareRatio(cycle.gap_share)}{' '}
                        <span className="text-secondary" style={{ fontWeight: 500 }}>
                          {formatUSD(cycle.gap_usd, true)}
                        </span>
                      </div>
                    </div>
                  </div>
                )}
              </div>
            </div>
          </div>
        )}

        {/* Suspicious Intervals */}
        {suspicious.length > 0 && (
          <div>
            <div className="section-label action-row text-danger">
              <AlertTriangle size={16} />
              <span>可疑区间（无人上报的消耗，共 {suspicious.length} 段）</span>
            </div>

            <div className="desktop-only-table data-table-wrap data-table-danger">
              <table className="data-table">
                <thead>
                  <tr>
                    <th>观测区间（本地）</th>
                    <th className="right">官方已用跃升</th>
                    <th>排查窗口（前 -15m / 后 +2m）</th>
                    <th>当时离线主机</th>
                  </tr>
                </thead>
                <tbody>
                  {suspicious.map((si, idx) => (
                    <tr key={idx}>
                      <td className="nowrap mono">
                        {formatDateTime(si.from)} ~ {formatDateTime(si.to)}
                      </td>
                      <td className="right nowrap text-strong text-danger">
                        {formatPercent(si.from_used * 100, 1)} → {formatPercent(si.to_used * 100, 1)} (+
                        {formatPercent(si.delta_used * 100, 1)})
                      </td>
                      <td className="nowrap mono text-caption">
                        {formatDateTime(si.window_from)} ~ {formatDateTime(si.window_to)}
                      </td>
                      <td>
                        {si.offline_hosts && si.offline_hosts.length > 0 ? (
                          <div className="action-row">
                            {si.offline_hosts.map((oh) => (
                              <span key={oh.host_id} className="status-pill offline">
                                {oh.nickname || oh.user_id}/{oh.hostname || oh.host_id}（心跳{' '}
                                {formatDateTime(oh.last_heartbeat)}）
                              </span>
                            ))}
                          </div>
                        ) : (
                          <span className="text-caption">
                            当时无已知离线主机（可能存在未安装客户端或未共享的账号）
                          </span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            <div className="mobile-only-cards">
              <div className="mobile-stack-list danger tabular-nums">
                {suspicious.map((si, idx) => (
                  <div key={idx} className="mobile-stack-item">
                    <div className="mobile-stack-head">
                      <span className="mono text-strong text-danger">
                        {formatPercent(si.from_used * 100, 1)} → {formatPercent(si.to_used * 100, 1)} (+
                        {formatPercent(si.delta_used * 100, 1)})
                      </span>
                    </div>
                    <div className="text-secondary mono">
                      观测：{formatDateTime(si.from)} ~ {formatDateTime(si.to)}
                    </div>
                    <div className="text-caption mono">
                      排查窗：{formatDateTime(si.window_from)} ~ {formatDateTime(si.window_to)}
                    </div>
                    <div>
                      {si.offline_hosts && si.offline_hosts.length > 0 ? (
                        <div className="action-row">
                          {si.offline_hosts.map((oh) => (
                            <span key={oh.host_id} className="status-pill offline">
                              {oh.nickname || oh.user_id}/{oh.hostname || oh.host_id}
                            </span>
                          ))}
                        </div>
                      ) : (
                        <span className="text-caption">
                          当时无已知离线主机（可能未安装客户端或未共享）
                        </span>
                      )}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </div>
        )}

        {/* Conflict Observations */}
        {cycle.conflict && conflicts.length > 0 && (
          <div>
            <div className="section-label text-danger">观测冲突明细</div>
            {cycle.conflict_hint && (
              <div className="text-secondary" style={{ marginBottom: 8 }}>
                {cycle.conflict_hint}（仅提示，系统不自动改动额度组）
              </div>
            )}

            <div className="desktop-only-table data-table-wrap data-table-danger">
              <table className="data-table">
                <thead>
                  <tr>
                    <th>账号</th>
                    <th>主机</th>
                    <th className="right">上报已用</th>
                    <th>上报重置时间</th>
                    <th>观测时间</th>
                  </tr>
                </thead>
                <tbody>
                  {conflicts.map((co, idx) => (
                    <tr key={idx}>
                      <td>
                        <AccountDisplay
                          account={co.account_key}
                          metaMap={accountMetaMap}
                          layout="inline"
                        />
                      </td>
                      <td className="mono">{co.host_id}</td>
                      <td className="right">{formatPercent(co.used_fraction * 100, 1)}</td>
                      <td className="nowrap mono text-strong">{formatDateTime(co.reset_at)}</td>
                      <td className="nowrap mono text-caption">
                        {formatDateTime(co.observed_at)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            <div className="mobile-only-cards">
              <div className="mobile-stack-list danger tabular-nums">
                {conflicts.map((co, idx) => (
                  <div key={idx} className="mobile-stack-item">
                    <div className="mobile-stack-head">
                      <AccountDisplay
                        account={co.account_key}
                        metaMap={accountMetaMap}
                      />
                      <span className="mono text-strong">{formatPercent(co.used_fraction * 100, 1)}</span>
                    </div>
                    <div className="mobile-kv-grid">
                      <div>
                        <span className="mobile-kv-label">重置:</span>
                        <strong className="mono">{formatDateTime(co.reset_at)}</strong>
                      </div>
                      <div>
                        <span className="mobile-kv-label">主机:</span>
                        <span className="mono">{co.host_id}</span>
                      </div>
                    </div>
                    <div className="text-caption mono">观测于 {formatDateTime(co.observed_at)}</div>
                  </div>
                ))}
              </div>
            </div>
          </div>
        )}

        {/* Post-exhaustion usage */}
        {cycle.post_exhaustion && (
          <div>
            <div className="section-label">
              额度耗尽后用量（≥99.5% 至重置期间，不计入份额，可能走 AI 点数或其他额度）
            </div>
            <div className="notice-bar">
              <div className="tabular-nums">
                时段：<span className="mono">{formatDateTime(cycle.post_exhaustion.from)} ~ {formatDateTime(cycle.post_exhaustion.to)}</span> · 合计{' '}
                <strong className="mono text-strong">{formatTokens(tokensTotal(cycle.post_exhaustion.tokens))}</strong> Token · 折算{' '}
                <strong className="mono text-strong">{formatUSD(cycle.post_exhaustion.usd, true)}</strong>（
                <span className="mono">{formatInt(cycle.post_exhaustion.event_count)}</span> 条事件）
                {cycle.post_exhaustion.members && cycle.post_exhaustion.members.length > 0 && (
                  <span>
                    {' '}
                    · 成员：
                    {cycle.post_exhaustion.members
                      .map((m) => `${m.nickname} ${formatUSD(m.usd, true)}`)
                      .join('、')}
                  </span>
                )}
              </div>
            </div>
          </div>
        )}

        {/* Unpriced & Unmatched models */}
        {(unpriced.length > 0 || unmatched.length > 0) && (
          <div className="form-grid">
            {unpriced.length > 0 && (
              <div className="inset-box form-stack" style={{ gap: 8 }}>
                <div className="text-strong text-secondary">
                  本周期未定价模型（{unpriced.length}，不按 $0 计）
                </div>
                {unpriced.map((m, i) => (
                  <div key={i} className="setting-row text-caption">
                    <span className={`text-break${m.model ? ' mono' : ''}`}>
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
                  本周期未匹配额度池模型（{unmatched.length}）
                </div>
                {unmatched.map((m, i) => (
                  <div key={i} className="setting-row text-caption">
                    <span className={`text-break${m.model ? ' mono' : ''}`}>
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
}
