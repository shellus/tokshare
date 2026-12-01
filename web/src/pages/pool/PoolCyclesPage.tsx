import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, SegmentedControl, Select } from '@mantine/core';
import { AlertTriangle, ChevronDown, ChevronRight, RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type { Cycle, CyclesResult, QuotaGroup } from '../../api/types';
import { CycleShareBar } from '../../components/CycleShareBar';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import { formatAccountDisplay, formatModelName } from '../../utils/accountLabel';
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
  const { poolId, poolInfo, accountDisplayMap, refreshTick } = usePoolOutlet();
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
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">{poolInfo.name} · 周期与份额</h1>
          <p className="page-subtitle">
            按官方重置窗口归并额度组观测，区分「官方已用 %」「成员份额（纯色）」与「未上报缺口估算（斜纹）」。
          </p>
        </div>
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

      {/* Honest K limitation caveat required by cycles.md */}
      <div className="notice-bar" style={{ fontSize: 12.5 }}>
        <div>
          <strong>算法与误差说明：</strong>
          {caveats.join(' ')} 样本少于 5 个完整周期时不估算缺口；估算缺口低于应有用量 10% 时按噪声归零；未定价与未匹配模型均直接列出，不按 0 美元静默计入。
        </div>
      </div>

      {/* Filter Bar */}
      <div className="filter-bar">
        <div style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
          <span style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>时间范围</span>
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
        </div>

        <Select
          label="额度组"
          data={[
            { value: '', label: '全部额度组' },
            ...groups.map((g) => ({
              value: g.id,
              label: g.is_default
                ? formatAccountDisplay(g.id, accountDisplayMap, g.name)
                : g.name,
            })),
          ]}
          value={filters.quota_group_id}
          onChange={(v) => setFilters({ quota_group_id: v ?? '' })}
          style={{ width: 170 }}
          allowDeselect={false}
        />

        <Select
          label="额度池"
          data={[
            { value: '', label: '全部额度池' },
            ...poolNamesInCycles.map((p) => ({ value: p, label: p })),
          ]}
          value={filters.quota_pool}
          onChange={(v) => setFilters({ quota_pool: v ?? '' })}
          style={{ width: 145 }}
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
          style={{ width: 125 }}
          allowDeselect={false}
        />

        {hasActiveFilters && (
          <Button
            size="xs"
            variant="subtle"
            color="gray"
            leftSection={<X size={13} />}
            onClick={clearFilters}
          >
            清除筛选
          </Button>
        )}
      </div>

      {/* 501 / Error handling */}
      {error !== null && <ErrorState error={error} onRetry={() => void fetchData(false)} />}

      {loading && !cyclesData ? (
        <PanelSkeleton rows={7} />
      ) : cyclesData ? (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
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
                accountDisplayMap={accountDisplayMap}
                expandedRows={expandedRows}
                onToggleExpand={toggleExpand}
              />
            ))
          )}

          {/* Global unmatched models */}
          {cyclesData.unmatched_models && cyclesData.unmatched_models.length > 0 && (
            <section className="panel">
              <div className="panel-header">
                <span style={{ fontWeight: 600, fontSize: 14 }}>未匹配额度池的模型（全池汇总）</span>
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
                  <tbody className="tabular-nums">
                    {cyclesData.unmatched_models.map((m, idx) => (
                      <tr key={`${m.model}-${idx}`}>
                        <td className={m.model ? 'mono' : undefined} style={{ fontSize: 12 }}>
                          {formatModelName(m.model)}
                        </td>
                        <td className="mono" style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                          {m.normalized_model || '—'}
                        </td>
                        <td className="right">{formatInt(m.event_count)}</td>
                        <td className="right">{formatTokens(tokensTotal(m.tokens))}</td>
                        <td className="right">{m.usd ? formatUSD(m.usd, true) : '未定价'}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              <div className="mobile-only-cards" style={{ padding: 10 }}>
                <div className="mobile-stack-list tabular-nums">
                  {cyclesData.unmatched_models.map((m, idx) => (
                    <div key={`${m.model}-${idx}`} className="mobile-stack-item">
                      <div className="mobile-stack-head">
                        <span className={m.model ? 'mono' : undefined} style={{ fontWeight: 600 }}>
                          {formatModelName(m.model)}
                        </span>
                        <span>{m.usd ? formatUSD(m.usd, true) : '未定价'}</span>
                      </div>
                      <div className="mobile-kv-grid">
                        <div>
                          <span className="mobile-kv-label">Token:</span>
                          {formatTokens(tokensTotal(m.tokens))}
                        </div>
                        <div>
                          <span className="mobile-kv-label">事件:</span>
                          {formatInt(m.event_count)} 条
                        </div>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            </section>
          )}

          {/* Natural Windows (unofficial fallback when no observations exist) */}
          {cyclesData.natural_windows && cyclesData.natural_windows.length > 0 && (
            <section className="panel">
              <div className="panel-header">
                <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                  <span style={{ fontWeight: 600, fontSize: 14 }}>无官方观测的额度组 / 账号</span>
                  <span className="status-pill delayed">非官方周期</span>
                </div>
                <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                  按自然窗口汇总已上报用量，不代表官方重置窗口
                </span>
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
                  <tbody className="tabular-nums">
                    {cyclesData.natural_windows.map((w, idx) => {
                      const groupTitle = w.quota_group_id
                        ? formatAccountDisplay(w.quota_group_id, accountDisplayMap, w.quota_group_name)
                        : w.quota_group_name || '全池';
                      return (
                        <tr key={`${w.quota_group_id || 'pool'}-${w.kind}-${idx}`}>
                          <td style={{ fontWeight: 500 }}>{groupTitle}</td>
                          <td>
                            {w.label}{' '}
                            <span className="status-pill neutral">
                              {w.unofficial_label || '非官方周期'}
                            </span>
                          </td>
                          <td style={{ fontSize: 12, color: 'var(--text-muted)', whiteSpace: 'nowrap' }}>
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
                          <td className="right">{formatUSD(w.reported_usd, true)}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>

              <div className="mobile-only-cards" style={{ padding: 10 }}>
                <div className="mobile-stack-list tabular-nums">
                  {cyclesData.natural_windows.map((w, idx) => {
                    const groupTitle = w.quota_group_id
                      ? formatAccountDisplay(w.quota_group_id, accountDisplayMap, w.quota_group_name)
                      : w.quota_group_name || '全池';
                    return (
                      <div key={`${w.quota_group_id || 'pool'}-${w.kind}-${idx}`} className="mobile-stack-item">
                        <div className="mobile-stack-head">
                          <span style={{ fontWeight: 600, wordBreak: 'break-all' }}>{groupTitle}</span>
                          <span className="status-pill neutral">{w.label} · 非官方周期</span>
                        </div>
                        <div className="mobile-kv-grid">
                          <div>
                            <span className="mobile-kv-label">折算费用:</span>
                            <strong>{formatUSD(w.reported_usd, true)}</strong>
                          </div>
                          <div>
                            <span className="mobile-kv-label">总 Token:</span>
                            {formatTokens(tokensTotal(w.tokens))}
                          </div>
                        </div>
                        {(w.members || []).length > 0 && (
                          <div style={{ fontSize: 12, color: 'var(--text-secondary)' }}>
                            成员：
                            {(w.members || [])
                              .map((m) => `${m.nickname} ${formatShareRatio(m.share)}`)
                              .join(' · ')}
                          </div>
                        )}
                        <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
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
  accountDisplayMap,
  expandedRows,
  onToggleExpand,
}: {
  cycle: Cycle;
  accountDisplayMap: Record<string, string>;
  expandedRows: Record<string, boolean>;
  onToggleExpand: (key: string) => void;
}) {
  const members = cycle.members || [];
  const suspicious = cycle.suspicious_intervals || [];
  const conflicts = cycle.conflict_observations || [];
  const unpriced = cycle.unpriced_models || [];
  const unmatched = cycle.unmatched_models || [];
  const incompleteReasons = cycle.incomplete_reasons || [];

  const cycleGroupTitle = formatAccountDisplay(
    cycle.quota_group_id,
    accountDisplayMap,
    cycle.quota_group_name,
  );

  return (
    <section className="panel">
      {/* Cycle Header */}
      <div className="panel-header">
        <div style={{ display: 'flex', alignItems: 'center', gap: 7, flexWrap: 'wrap' }}>
          <span style={{ fontWeight: 700, fontSize: 14.5 }}>{cycleGroupTitle}</span>
          <span className="status-pill neutral mono">{cycle.quota_pool}</span>
          {cycle.provider && (
            <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>{providerLabel(cycle.provider)}</span>
          )}
          {cycle.plan_tier && <span className="status-pill accent">{cycle.plan_tier}</span>}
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
        <div style={{ fontSize: 12, color: 'var(--text-muted)' }} className="tabular-nums">
          <div>
            窗口：{formatDateTime(cycle.starts_at)} ~ {formatDateTime(cycle.ends_at)}
          </div>
          <div>
            重置：{formatDateTime(cycle.reset_at)}（{formatRelativeTime(cycle.reset_at)}）
            {cycle.last_observed_at ? ` · 最近观测 ${formatRelativeTime(cycle.last_observed_at)}` : ''}
          </div>
        </div>
      </div>

      <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
        {/* Official % + Share & Diagonal-Hatched Gap Bar */}
        <CycleShareBar cycle={cycle} mode="pool" />

        {/* Incomplete reasons */}
        {!cycle.complete && incompleteReasons.length > 0 && (
          <div className="notice-bar warn" style={{ fontSize: 12.5 }}>
            <div>
              <strong>覆盖不完整原因（不参与 K 校准）：</strong>
              {incompleteReasons.map((r) => incompleteReasonLabel(r)).join('；')}
            </div>
          </div>
        )}

        {cycle.before_earliest_price && (
          <div className="notice-bar" style={{ fontSize: 12.5 }}>
            本周期包含早于价格表最早生效日的事件，已按最早已知价格折算。
          </div>
        )}

        {/* Member Share Breakdown: Desktop Table + Mobile Stacked Rows */}
        {members.length > 0 && (
          <div>
            <div style={{ fontSize: 12.5, fontWeight: 600, marginBottom: 6, color: 'var(--text-secondary)' }}>
              成员份额明细（点击成员行可按账号展开）
            </div>

            {/* Desktop Table */}
            <div
              className="desktop-only-table data-table-wrap"
              style={{ border: '1px solid var(--border-subtle)', borderRadius: 5 }}
            >
              <table className="data-table">
                <thead>
                  <tr>
                    <th>成员</th>
                    <th className="right">份额</th>
                    <th className="right">折算美元</th>
                    <th className="right">总 Token</th>
                    <th className="right">事件</th>
                    <th className="right">未定价事件</th>
                  </tr>
                </thead>
                <tbody className="tabular-nums">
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
                            <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontWeight: 600 }}>
                              {hasAccounts ? (
                                expanded ? (
                                  <ChevronDown size={14} style={{ color: 'var(--text-muted)' }} />
                                ) : (
                                  <ChevronRight size={14} style={{ color: 'var(--text-muted)' }} />
                                )
                              ) : (
                                <span style={{ width: 14 }} />
                              )}
                              <span
                                style={{
                                  width: 9,
                                  height: 9,
                                  borderRadius: 2,
                                  background: color,
                                  display: 'inline-block',
                                }}
                              />
                              <span>{m.nickname}</span>
                              {hasAccounts && (
                                <span style={{ fontSize: 11, fontWeight: 400, color: 'var(--text-muted)' }}>
                                  ({m.accounts!.length} 账号)
                                </span>
                              )}
                            </div>
                          </td>
                          <td className="right" style={{ fontWeight: 600 }}>
                            {formatShareRatio(m.share)}
                          </td>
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
                            <tr key={`${m.user_id}:${acc.account_key}`} style={{ background: 'var(--bg-inset)' }}>
                              <td style={{ paddingLeft: 34 }}>
                                <span style={{ fontSize: 12.5, color: 'var(--text-secondary)' }}>
                                  {formatAccountDisplay(acc.account_key, accountDisplayMap)}
                                </span>
                              </td>
                              <td className="right" style={{ color: 'var(--text-muted)', fontSize: 12 }}>
                                账号明细
                              </td>
                              <td className="right" style={{ fontSize: 12.5 }}>
                                {formatUSD(acc.usd, true)}
                              </td>
                              <td className="right" style={{ fontSize: 12.5 }}>
                                {formatTokens(tokensTotal(acc.tokens))}
                              </td>
                              <td className="right" style={{ fontSize: 12.5 }}>
                                {formatInt(acc.event_count)}
                              </td>
                              <td className="right" style={{ fontSize: 12.5 }}>
                                {acc.unpriced_count ? formatInt(acc.unpriced_count) : '0'}
                              </td>
                            </tr>
                          ))}
                      </React.Fragment>
                    );
                  })}

                  {cycle.k_status === 'calibrated' && cycle.gap_usd > 0 && (
                    <tr style={{ background: 'var(--bg-inset)' }}>
                      <td>
                        <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6, paddingLeft: 20 }}>
                          <span
                            className="gap-hatch"
                            style={{ width: 10, height: 10, borderRadius: 2, display: 'inline-block' }}
                          />
                          <span style={{ fontWeight: 600 }}>未上报缺口（估算）</span>
                        </div>
                      </td>
                      <td className="right" style={{ fontWeight: 600 }}>
                        {formatShareRatio(cycle.gap_share)}
                      </td>
                      <td className="right">{formatUSD(cycle.gap_usd, true)}</td>
                      <td className="right" style={{ color: 'var(--text-muted)' }}>—</td>
                      <td className="right" style={{ color: 'var(--text-muted)' }}>—</td>
                      <td className="right" style={{ color: 'var(--text-muted)' }}>—</td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>

            {/* Mobile Stacked Rows (390px: zero clipping, all numbers visible immediately) */}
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
                        <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontWeight: 600 }}>
                          {hasAccounts &&
                            (expanded ? (
                              <ChevronDown size={14} style={{ color: 'var(--text-muted)' }} />
                            ) : (
                              <ChevronRight size={14} style={{ color: 'var(--text-muted)' }} />
                            ))}
                          <span
                            style={{
                              width: 9,
                              height: 9,
                              borderRadius: 2,
                              background: color,
                              display: 'inline-block',
                            }}
                          />
                          <span>{m.nickname}</span>
                          {hasAccounts && (
                            <span style={{ fontSize: 11, fontWeight: 400, color: 'var(--text-muted)' }}>
                              ({m.accounts!.length} 账号)
                            </span>
                          )}
                        </div>
                        <div style={{ fontWeight: 700 }}>
                          {formatShareRatio(m.share)}{' '}
                          <span style={{ fontWeight: 500, color: 'var(--text-secondary)' }}>
                            {formatUSD(m.usd, true)}
                          </span>
                        </div>
                      </div>
                      <div className="mobile-kv-grid">
                        <div>
                          <span className="mobile-kv-label">Token:</span>
                          {formatTokens(tokensTotal(m.tokens))}
                        </div>
                        <div>
                          <span className="mobile-kv-label">事件:</span>
                          {formatInt(m.event_count)}
                          {m.unpriced_count ? ` (${formatInt(m.unpriced_count)} 未定价)` : ''}
                        </div>
                      </div>
                      {expanded &&
                        m.accounts?.map((acc) => (
                          <div
                            key={`${m.user_id}:${acc.account_key}`}
                            style={{
                              marginTop: 4,
                              padding: '6px 8px',
                              borderRadius: 4,
                              background: 'var(--bg-inset)',
                              border: '1px solid var(--border-subtle)',
                              fontSize: 12,
                            }}
                          >
                            <div style={{ fontWeight: 500, wordBreak: 'break-all' }}>
                              {formatAccountDisplay(acc.account_key, accountDisplayMap)}
                            </div>
                            <div style={{ color: 'var(--text-secondary)', marginTop: 2 }}>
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
                      <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontWeight: 600 }}>
                        <span
                          className="gap-hatch"
                          style={{ width: 10, height: 10, borderRadius: 2, display: 'inline-block' }}
                        />
                        <span>未上报缺口（估算）</span>
                      </div>
                      <div style={{ fontWeight: 700 }}>
                        {formatShareRatio(cycle.gap_share)}{' '}
                        <span style={{ fontWeight: 500, color: 'var(--text-secondary)' }}>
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

        {/* Suspicious Intervals: Desktop Table + Mobile Stacked Rows */}
        {suspicious.length > 0 && (
          <div>
            <div
              style={{
                fontSize: 12.5,
                fontWeight: 600,
                color: 'var(--status-offline)',
                marginBottom: 6,
                display: 'flex',
                alignItems: 'center',
                gap: 6,
              }}
            >
              <AlertTriangle size={14} />
              可疑区间（无人上报的消耗，共 {suspicious.length} 段）
            </div>

            <div
              className="desktop-only-table data-table-wrap"
              style={{ border: '1px solid var(--status-offline-border)', borderRadius: 5 }}
            >
              <table className="data-table">
                <thead>
                  <tr>
                    <th>观测区间（本地）</th>
                    <th className="right">官方已用跃升</th>
                    <th>排查窗口（前 -15m / 后 +2m）</th>
                    <th>当时离线主机</th>
                  </tr>
                </thead>
                <tbody className="tabular-nums">
                  {suspicious.map((si, idx) => (
                    <tr key={idx}>
                      <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                        {formatDateTime(si.from)} ~ {formatDateTime(si.to)}
                      </td>
                      <td
                        className="right"
                        style={{ whiteSpace: 'nowrap', fontWeight: 600, color: 'var(--status-offline)' }}
                      >
                        {formatPercent(si.from_used * 100, 1)} → {formatPercent(si.to_used * 100, 1)} (+
                        {formatPercent(si.delta_used * 100, 1)})
                      </td>
                      <td style={{ whiteSpace: 'nowrap', fontSize: 12, color: 'var(--text-muted)' }}>
                        {formatDateTime(si.window_from)} ~ {formatDateTime(si.window_to)}
                      </td>
                      <td>
                        {si.offline_hosts && si.offline_hosts.length > 0 ? (
                          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
                            {si.offline_hosts.map((oh) => (
                              <span key={oh.host_id} className="status-pill offline">
                                {oh.nickname || oh.user_id}/{oh.hostname || oh.host_id}（心跳{' '}
                                {formatDateTime(oh.last_heartbeat)}）
                              </span>
                            ))}
                          </div>
                        ) : (
                          <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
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
                      <span style={{ fontWeight: 700, color: 'var(--status-offline)' }}>
                        {formatPercent(si.from_used * 100, 1)} → {formatPercent(si.to_used * 100, 1)} (+
                        {formatPercent(si.delta_used * 100, 1)})
                      </span>
                    </div>
                    <div style={{ fontSize: 12, color: 'var(--text-primary)' }}>
                      观测：{formatDateTime(si.from)} ~ {formatDateTime(si.to)}
                    </div>
                    <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                      排查窗：{formatDateTime(si.window_from)} ~ {formatDateTime(si.window_to)}
                    </div>
                    <div>
                      {si.offline_hosts && si.offline_hosts.length > 0 ? (
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
                          {si.offline_hosts.map((oh) => (
                            <span key={oh.host_id} className="status-pill offline">
                              {oh.nickname || oh.user_id}/{oh.hostname || oh.host_id}
                            </span>
                          ))}
                        </div>
                      ) : (
                        <span style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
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

        {/* Conflict Observations: Desktop Table + Mobile Stacked Rows */}
        {cycle.conflict && conflicts.length > 0 && (
          <div>
            <div style={{ fontSize: 12.5, fontWeight: 600, color: 'var(--status-offline)', marginBottom: 4 }}>
              观测冲突明细
            </div>
            {cycle.conflict_hint && (
              <div style={{ fontSize: 12.5, color: 'var(--text-secondary)', marginBottom: 6 }}>
                {cycle.conflict_hint}（仅提示，系统不自动改动额度组）
              </div>
            )}

            <div
              className="desktop-only-table data-table-wrap"
              style={{ border: '1px solid var(--status-offline-border)', borderRadius: 5 }}
            >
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
                <tbody className="tabular-nums">
                  {conflicts.map((co, idx) => (
                    <tr key={idx}>
                      <td style={{ fontWeight: 500 }}>
                        {formatAccountDisplay(co.account_key, accountDisplayMap)}
                      </td>
                      <td className="mono" style={{ fontSize: 12 }}>{co.host_id}</td>
                      <td className="right">{formatPercent(co.used_fraction * 100, 1)}</td>
                      <td style={{ whiteSpace: 'nowrap', fontWeight: 600 }}>{formatDateTime(co.reset_at)}</td>
                      <td style={{ whiteSpace: 'nowrap', fontSize: 12, color: 'var(--text-muted)' }}>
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
                      <span style={{ fontWeight: 600, wordBreak: 'break-all' }}>
                        {formatAccountDisplay(co.account_key, accountDisplayMap)}
                      </span>
                      <span style={{ fontWeight: 700 }}>{formatPercent(co.used_fraction * 100, 1)}</span>
                    </div>
                    <div className="mobile-kv-grid">
                      <div>
                        <span className="mobile-kv-label">重置:</span>
                        <strong>{formatDateTime(co.reset_at)}</strong>
                      </div>
                      <div>
                        <span className="mobile-kv-label">主机:</span>
                        <span className="mono">{co.host_id}</span>
                      </div>
                    </div>
                    <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                      观测于 {formatDateTime(co.observed_at)}
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </div>
        )}

        {/* Post-exhaustion usage (>= 99.5%) */}
        {cycle.post_exhaustion && (
          <div>
            <div style={{ fontSize: 12.5, fontWeight: 600, color: 'var(--text-secondary)', marginBottom: 6 }}>
              额度耗尽后用量（≥99.5% 至重置期间，不计入份额，可能走 AI 点数或其他额度）
            </div>
            <div className="notice-bar" style={{ fontSize: 12.5 }}>
              <div className="tabular-nums">
                时段：{formatDateTime(cycle.post_exhaustion.from)} ~ {formatDateTime(cycle.post_exhaustion.to)} · 合计{' '}
                <strong>{formatTokens(tokensTotal(cycle.post_exhaustion.tokens))}</strong> Token · 折算{' '}
                <strong>{formatUSD(cycle.post_exhaustion.usd, true)}</strong>（
                {formatInt(cycle.post_exhaustion.event_count)} 条事件）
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
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(240px, 1fr))', gap: 10 }}>
            {unpriced.length > 0 && (
              <div style={{ border: '1px solid var(--border-subtle)', borderRadius: 5, padding: 10 }}>
                <div style={{ fontSize: 12.5, fontWeight: 600, marginBottom: 6 }}>
                  本周期未定价模型（{unpriced.length}，不按 $0 计）
                </div>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12 }} className="tabular-nums">
                  {unpriced.map((m, i) => (
                    <div key={i} style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                      <span className={m.model ? 'mono' : undefined} style={{ wordBreak: 'break-all' }}>
                        {formatModelName(m.model)}
                      </span>
                      <span style={{ color: 'var(--text-muted)', whiteSpace: 'nowrap' }}>
                        {formatTokens(tokensTotal(m.tokens))} ({formatInt(m.event_count)} 条)
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            )}

            {unmatched.length > 0 && (
              <div style={{ border: '1px solid var(--border-subtle)', borderRadius: 5, padding: 10 }}>
                <div style={{ fontSize: 12.5, fontWeight: 600, marginBottom: 6 }}>
                  本周期未匹配额度池模型（{unmatched.length}）
                </div>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12 }} className="tabular-nums">
                  {unmatched.map((m, i) => (
                    <div key={i} style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                      <span className={m.model ? 'mono' : undefined} style={{ wordBreak: 'break-all' }}>
                        {formatModelName(m.model)}
                      </span>
                      <span style={{ color: 'var(--text-muted)', whiteSpace: 'nowrap' }}>
                        {formatTokens(tokensTotal(m.tokens))} ({formatInt(m.event_count)} 条)
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}
      </div>
    </section>
  );
}
