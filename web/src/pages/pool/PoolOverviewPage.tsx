import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Pagination, SegmentedControl, Select } from '@mantine/core';
import { Link } from 'react-router-dom';
import { ArrowRight, RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type {
  PoolAccount,
  PoolEventsResponse,
  PoolHost,
  PoolMember,
  PoolOverviewResponse,
  QuotaGroup,
} from '../../api/types';
import {
  EmptyState,
  ErrorState,
  KeywordFilterInput,
  PanelSkeleton,
} from '../../components/States';
import { TimeSeriesChart } from '../../components/TimeSeriesChart';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import {
  clientLabel,
  formatDateTime,
  formatInt,
  formatRelativeTime,
  formatShareRatio,
  formatTokens,
  formatUsageCost,
  formatUSD,
  getTzOffsetMinutes,
  incompleteReasonLabel,
  providerLabel,
  resolveTimeRange,
} from '../../utils/format';
import {
  formatAccountDisplay,
  formatModelName,
} from '../../utils/accountLabel';
import { getMemberColor } from '../../utils/memberColors';
import { usePoolOutlet } from './PoolLayout';

const PAGE_SIZE = 50;

const POOL_OVERVIEW_SCHEMA = {
  defaults: {
    range: '7d',
    member_id: '',
    host_id: '',
    client: '',
    account_key: '',
    quota_group_id: '',
    model: '',
    bucket: 'auto',
    tab: 'member',
    page: '1',
  },
  validate: {
    range: (v: string) => (['24h', '7d', '30d', 'all'].includes(v) ? v : null),
    bucket: (v: string) => (['auto', 'hour', 'day'].includes(v) ? v : null),
    tab: (v: string) =>
      ['member', 'host', 'client', 'account', 'model', 'events'].includes(v) ? v : null,
    page: (v: string) => (/^[1-9]\d*$/.test(v) ? v : null),
  },
  resetOnFilterChange: { page: '1' },
};

export default function PoolOverviewPage() {
  const { poolId, poolInfo, accountDisplayMap, refreshTick } = usePoolOutlet();
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState(
    `tokshare:pool:${poolId}:overview:v1`,
    POOL_OVERVIEW_SCHEMA,
  );

  const [overview, setOverview] = useState<PoolOverviewResponse | null>(null);
  const [eventsPage, setEventsPage] = useState<PoolEventsResponse | null>(null);
  const [members, setMembers] = useState<PoolMember[]>([]);
  const [hosts, setHosts] = useState<PoolHost[]>([]);
  const [accounts, setAccounts] = useState<PoolAccount[]>([]);
  const [groups, setGroups] = useState<QuotaGroup[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const pageNum = Math.max(1, Number.parseInt(filters.page, 10) || 1);

  const fetchData = useCallback(
    async (silent = false) => {
      if (silent) setRefreshing(true);
      else setLoading(true);
      setError(null);
      try {
        const { from, to } = resolveTimeRange(filters.range);
        const common = {
          from,
          to,
          member_id: filters.member_id || undefined,
          host_id: filters.host_id || undefined,
          client: filters.client || undefined,
          account_key: filters.account_key || undefined,
          quota_group_id: filters.quota_group_id || undefined,
          model: filters.model || undefined,
        };
        const [ov, memRes, hostRes, accRes, grpRes, evRes] = await Promise.all([
          api.getPoolOverview(poolId, {
            ...common,
            bucket: filters.bucket,
            tz_offset: getTzOffsetMinutes(),
          }),
          api.getPoolMembers(poolId),
          api.getPoolHosts(poolId),
          api.getPoolAccounts(poolId),
          api.getPoolQuotaGroups(poolId),
          filters.tab === 'events'
            ? api.getPoolEvents(poolId, {
                ...common,
                limit: PAGE_SIZE,
                offset: (pageNum - 1) * PAGE_SIZE,
              })
            : Promise.resolve(null),
        ]);
        setOverview(ov);
        setMembers(memRes.members || []);
        setHosts(hostRes.hosts || []);
        setAccounts(accRes.accounts || []);
        setGroups(grpRes.quota_groups || []);
        if (evRes) setEventsPage(evRes);
      } catch (err) {
        setError(err);
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [poolId, filters, pageNum],
  );

  useEffect(() => {
    void fetchData(false);
  }, [fetchData]);

  useEffect(() => {
    if (refreshTick > 0) void fetchData(true);
  }, [refreshTick, fetchData]);

  const offlineHosts = useMemo(() => hosts.filter((h) => h.online_status === 'offline'), [hosts]);
  const delayedHosts = useMemo(() => hosts.filter((h) => h.online_status === 'delayed'), [hosts]);
  const dupHosts = useMemo(() => hosts.filter((h) => h.duplicate_host), [hosts]);
  const onlineHostCount = hosts.filter((h) => h.online_status === 'online').length;
  const costDisplay = formatUsageCost(overview?.summary);
  const base = `/pool/${encodeURIComponent(poolId)}`;

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">{poolInfo.name} · 总览</h1>
          <p className="page-subtitle">
            仅展示成员主动共享给本池的账号与有效时段数据；成员占比与官方额度周期详见「周期与份额」。
          </p>
        </div>
        <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
          <Button
            component={Link}
            to={`${base}/cycles`}
            size="xs"
            rightSection={<ArrowRight size={13} />}
          >
            查看周期与份额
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

      {/* Offline / Delayed Hosts strip — answers "谁的客户端离线" at a glance */}
      {offlineHosts.length > 0 && (
        <div className="notice-bar error">
          <div>
            <strong>{offlineHosts.length} 台主机当前离线</strong>（超过 10 分钟无心跳）：
            {offlineHosts
              .map((h) => `${h.nickname}/${h.hostname || h.host_id}（心跳 ${formatRelativeTime(h.last_heartbeat)}）`)
              .join('、')}
          </div>
          <Button component={Link} to={`${base}/members?status=offline`} size="xs" variant="default">
            查看主机状态
          </Button>
        </div>
      )}

      {delayedHosts.length > 0 && offlineHosts.length === 0 && (
        <div className="notice-bar warn">
          <div>
            <strong>{delayedHosts.length} 台主机上报延迟</strong>（3～10 分钟无心跳）：
            {delayedHosts.map((h) => `${h.nickname}/${h.hostname || h.host_id}`).join('、')}
          </div>
          <Button component={Link} to={`${base}/members?status=delayed`} size="xs" variant="default">
            查看详情
          </Button>
        </div>
      )}

      {dupHosts.length > 0 && (
        <div className="notice-bar warn">
          <span>
            检测到同一 <code className="mono">host_id</code> 经多个个人空间进入本池（{dupHosts.length} 条记录），可能导致用量重复计数，请在「成员与主机」核查。
          </span>
        </div>
      )}

      {poolInfo.has_incomplete_markers && poolInfo.incomplete_markers.length > 0 && (
        <div className="notice-bar warn">
          <span>
            存在历史不完整周期标记：
            {poolInfo.incomplete_markers
              .map(
                (m) =>
                  `${incompleteReasonLabel(m.reason)}（影响时段 ${formatDateTime(m.min_ts)} ~ ${formatDateTime(m.max_ts)}）`,
              )
              .join('；')}
          </span>
        </div>
      )}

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
          label="成员"
          data={[
            { value: '', label: '全部成员' },
            ...members.map((m) => ({ value: m.user_id, label: m.nickname })),
          ]}
          value={filters.member_id}
          onChange={(v) => setFilters({ member_id: v ?? '' })}
          style={{ width: 118 }}
          allowDeselect={false}
        />

        <Select
          label="主机"
          data={[
            { value: '', label: '全部主机' },
            ...hosts.map((h) => ({
              value: h.host_id,
              label: `${h.nickname} / ${h.hostname || h.host_id}`,
            })),
          ]}
          value={filters.host_id}
          onChange={(v) => setFilters({ host_id: v ?? '' })}
          style={{ width: 145 }}
          allowDeselect={false}
        />

        <Select
          label="客户端"
          data={[
            { value: '', label: '全部客户端' },
            { value: 'antigravity-cli', label: 'Antigravity CLI' },
            { value: 'antigravity-app', label: 'Antigravity App' },
            { value: 'codex', label: 'Codex' },
            { value: 'claude-code', label: 'Claude Code' },
          ]}
          value={filters.client}
          onChange={(v) => setFilters({ client: v ?? '' })}
          style={{ width: 128 }}
          allowDeselect={false}
        />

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
          style={{ width: 138 }}
          allowDeselect={false}
        />

        <Select
          label="共享账号"
          data={[
            { value: '', label: '全部账号' },
            ...accounts.map((a) => ({
              value: a.account_key,
              label: formatAccountDisplay(a.account_key, accountDisplayMap, a.label),
            })),
          ]}
          value={filters.account_key}
          onChange={(v) => setFilters({ account_key: v ?? '' })}
          style={{ width: 148 }}
          allowDeselect={false}
          searchable
        />

        <KeywordFilterInput
          label="模型（回车确认）"
          placeholder="精确模型名"
          value={filters.model}
          onCommit={(v) => setFilters({ model: v })}
          width={140}
        />

        <Select
          label="分桶"
          data={[
            { value: 'auto', label: '自动' },
            { value: 'hour', label: '按小时' },
            { value: 'day', label: '按天' },
          ]}
          value={filters.bucket}
          onChange={(v) => setFilters({ bucket: v ?? 'auto' })}
          style={{ width: 82 }}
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

      {error ? (
        <ErrorState error={error} onRetry={() => void fetchData(false)} />
      ) : loading && !overview ? (
        <PanelSkeleton rows={6} />
      ) : overview ? (
        <>
          <div className="kpi-strip">
            <div className="kpi-cell">
              <div className="kpi-label">池共享总 Token</div>
              <div className="kpi-value">{formatTokens(overview.summary.total_tokens)}</div>
              <div className="kpi-sub">
                输入 {formatTokens(overview.summary.input)} · 缓存读 {formatTokens(overview.summary.cache_read)} · 输出{' '}
                {formatTokens(overview.summary.output)}
              </div>
            </div>
            <div className="kpi-cell">
              <div className="kpi-label">折算费用（动态计价）</div>
              <div className="kpi-value">{costDisplay.text}</div>
              <div className="kpi-sub">
                {costDisplay.note || (overview.summary.events > 0 ? '全部共享事件已定价' : '暂无共享事件')}
              </div>
            </div>
            <div className="kpi-cell">
              <div className="kpi-label">共享事件数</div>
              <div className="kpi-value">{formatInt(overview.summary.events)}</div>
              <div className="kpi-sub">
                活跃共享 {poolInfo.active_share_count} 段 · 成员 {poolInfo.member_count} 人
              </div>
            </div>
            <div className="kpi-cell" style={{ borderRight: 'none' }}>
              <div className="kpi-label">共享主机在线</div>
              <div className="kpi-value">
                {onlineHostCount} / {hosts.length}
              </div>
              <div className="kpi-sub">
                {offlineHosts.length > 0
                  ? `${offlineHosts.length} 台离线`
                  : delayedHosts.length > 0
                    ? `${delayedHosts.length} 台延迟`
                    : '全部心跳正常'}
              </div>
            </div>
          </div>

          <TimeSeriesChart series={overview.series} bucket={overview.bucket} title="拼车池共享用量趋势" />

          <section className="panel">
            <div className="panel-header">
              <div style={{ overflowX: 'auto', maxWidth: '100%' }}>
                <SegmentedControl
                  size="xs"
                  value={filters.tab}
                  onChange={(v) => setFilters({ tab: v }, { skipReset: v !== 'events' })}
                  data={[
                    { label: `成员 (${overview.by_member.length})`, value: 'member' },
                    { label: `主机 (${overview.by_host.length})`, value: 'host' },
                    { label: `客户端 (${overview.by_client.length})`, value: 'client' },
                    { label: `账号 (${overview.by_account.length})`, value: 'account' },
                    { label: `模型 (${overview.by_model.length})`, value: 'model' },
                    { label: '明细', value: 'events' },
                  ]}
                />
              </div>
              {filters.tab !== 'events' && (
                <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>点击行快速筛选</span>
              )}
            </div>

            {filters.tab === 'member' && (
              <>
                {overview.by_member.length === 0 ? (
                  <div style={{ padding: 20, textAlign: 'center', color: 'var(--text-muted)', fontSize: 13 }}>
                    当前区间暂无共享用量
                  </div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>成员</th>
                            <th>区间 Token 占比（非官方份额）</th>
                            <th className="right">事件</th>
                            <th className="right">总 Token</th>
                            <th className="right">折算费用</th>
                          </tr>
                        </thead>
                        <tbody className="tabular-nums">
                          {overview.by_member.map((item) => {
                            const ratio =
                              overview.summary.total_tokens > 0
                                ? item.usage.total_tokens / overview.summary.total_tokens
                                : 0;
                            const color = getMemberColor(item.user_id);
                            const c = formatUsageCost(item.usage);
                            return (
                              <tr
                                key={item.user_id}
                                className="clickable"
                                onClick={() => setFilters({ member_id: item.user_id })}
                              >
                                <td>
                                  <div style={{ display: 'inline-flex', alignItems: 'center', gap: 7, fontWeight: 600 }}>
                                    <span
                                      style={{
                                        width: 9,
                                        height: 9,
                                        borderRadius: 2,
                                        background: color,
                                        display: 'inline-block',
                                        flexShrink: 0,
                                      }}
                                    />
                                    {item.nickname}
                                  </div>
                                </td>
                                <td style={{ minWidth: 160 }}>
                                  <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                                    <div
                                      style={{
                                        flex: 1,
                                        height: 8,
                                        background: 'var(--bg-subtle)',
                                        borderRadius: 2,
                                        overflow: 'hidden',
                                      }}
                                    >
                                      <div
                                        style={{
                                          width: `${ratio * 100}%`,
                                          height: '100%',
                                          background: color,
                                        }}
                                      />
                                    </div>
                                    <span style={{ width: 44, textAlign: 'right', fontSize: 12, color: 'var(--text-secondary)' }}>
                                      {formatShareRatio(ratio)}
                                    </span>
                                  </div>
                                </td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right" style={{ fontWeight: 600 }}>
                                  {formatTokens(item.usage.total_tokens)}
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
                    <div className="mobile-only-cards mobile-stack-list tabular-nums">
                      {overview.by_member.map((item) => {
                        const ratio =
                          overview.summary.total_tokens > 0
                            ? item.usage.total_tokens / overview.summary.total_tokens
                            : 0;
                        const color = getMemberColor(item.user_id);
                        const c = formatUsageCost(item.usage);
                        return (
                          <div
                            key={item.user_id}
                            className="mobile-stack-item"
                            style={{ cursor: 'pointer' }}
                            onClick={() => setFilters({ member_id: item.user_id })}
                          >
                            <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, alignItems: 'center' }}>
                              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontWeight: 600, fontSize: 13 }}>
                                <span style={{ width: 8, height: 8, borderRadius: 2, background: color }} />
                                {item.nickname}
                              </span>
                              <span style={{ fontWeight: 600, fontSize: 13 }}>
                                {formatShareRatio(ratio)} · {c.text}
                              </span>
                            </div>
                            <div style={{ height: 6, background: 'var(--bg-subtle)', borderRadius: 2, overflow: 'hidden' }}>
                              <div style={{ width: `${ratio * 100}%`, height: '100%', background: color }} />
                            </div>
                            <div className="mobile-kv-grid">
                              <div>总 Token：{formatTokens(item.usage.total_tokens)}</div>
                              <div>事件：{formatInt(item.usage.events)}</div>
                            </div>
                            {c.note && <div style={{ fontSize: 11, color: 'var(--text-muted)' }}>{c.note}</div>}
                          </div>
                        );
                      })}
                    </div>
                  </>
                )}
              </>
            )}

            {filters.tab === 'host' && (
              <>
                {overview.by_host.length === 0 ? (
                  <div style={{ padding: 20, textAlign: 'center', color: 'var(--text-muted)', fontSize: 13 }}>
                    当前区间暂无共享主机用量
                  </div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>成员</th>
                            <th>主机</th>
                            <th className="right">事件</th>
                            <th className="right">总 Token</th>
                            <th className="right">折算费用</th>
                          </tr>
                        </thead>
                        <tbody className="tabular-nums">
                          {overview.by_host.map((item) => {
                            const c = formatUsageCost(item.usage);
                            return (
                              <tr
                                key={`${item.user_id}:${item.host_id}`}
                                className="clickable"
                                onClick={() => setFilters({ host_id: item.host_id })}
                              >
                                <td>
                                  <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                                    <span
                                      style={{
                                        width: 8,
                                        height: 8,
                                        borderRadius: 2,
                                        background: getMemberColor(item.user_id),
                                      }}
                                    />
                                    {item.nickname}
                                  </span>
                                </td>
                                <td>
                                  <div style={{ fontWeight: 500 }}>{item.hostname || item.host_id}</div>
                                  <div className="mono" style={{ fontSize: 11, color: 'var(--text-muted)' }}>
                                    {item.host_id}
                                  </div>
                                </td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right" style={{ fontWeight: 600 }}>
                                  {formatTokens(item.usage.total_tokens)}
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
                    <div className="mobile-only-cards mobile-stack-list tabular-nums">
                      {overview.by_host.map((item) => {
                        const c = formatUsageCost(item.usage);
                        return (
                          <div
                            key={`${item.user_id}:${item.host_id}`}
                            className="mobile-stack-item"
                            style={{ cursor: 'pointer' }}
                            onClick={() => setFilters({ host_id: item.host_id })}
                          >
                            <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                              <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontWeight: 600, fontSize: 13 }}>
                                <span style={{ width: 8, height: 8, borderRadius: 2, background: getMemberColor(item.user_id) }} />
                                {item.nickname} / {item.hostname || item.host_id}
                              </span>
                              <span style={{ fontWeight: 600, fontSize: 13 }}>{c.text}</span>
                            </div>
                            <div className="mobile-kv-grid">
                              <div>总 Token：{formatTokens(item.usage.total_tokens)}</div>
                              <div>事件：{formatInt(item.usage.events)}</div>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </>
                )}
              </>
            )}

            {filters.tab === 'client' && (
              <>
                {overview.by_client.length === 0 ? (
                  <div style={{ padding: 20, textAlign: 'center', color: 'var(--text-muted)', fontSize: 13 }}>
                    当前区间暂无客户端用量
                  </div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>客户端</th>
                            <th className="right">事件</th>
                            <th className="right">总 Token</th>
                            <th className="right">折算费用</th>
                          </tr>
                        </thead>
                        <tbody className="tabular-nums">
                          {overview.by_client.map((item) => {
                            const c = formatUsageCost(item.usage);
                            return (
                              <tr
                                key={item.client}
                                className="clickable"
                                onClick={() => setFilters({ client: item.client })}
                              >
                                <td style={{ fontWeight: 500 }}>{clientLabel(item.client)}</td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right" style={{ fontWeight: 600 }}>
                                  {formatTokens(item.usage.total_tokens)}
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
                    <div className="mobile-only-cards mobile-stack-list tabular-nums">
                      {overview.by_client.map((item) => {
                        const c = formatUsageCost(item.usage);
                        return (
                          <div
                            key={item.client}
                            className="mobile-stack-item"
                            style={{ cursor: 'pointer' }}
                            onClick={() => setFilters({ client: item.client })}
                          >
                            <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                              <strong style={{ fontSize: 13 }}>{clientLabel(item.client)}</strong>
                              <span style={{ fontWeight: 600, fontSize: 13 }}>{c.text}</span>
                            </div>
                            <div className="mobile-kv-grid">
                              <div>总 Token：{formatTokens(item.usage.total_tokens)}</div>
                              <div>事件：{formatInt(item.usage.events)}</div>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </>
                )}
              </>
            )}

            {filters.tab === 'account' && (
              <>
                {overview.by_account.length === 0 ? (
                  <div style={{ padding: 20, textAlign: 'center', color: 'var(--text-muted)', fontSize: 13 }}>
                    当前区间暂无共享账号用量
                  </div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>共享账号</th>
                            <th>提供方 / 类型</th>
                            <th className="right">事件</th>
                            <th className="right">总 Token</th>
                            <th className="right">折算费用</th>
                          </tr>
                        </thead>
                        <tbody className="tabular-nums">
                          {overview.by_account.map((item) => {
                            const c = formatUsageCost(item.usage);
                            return (
                              <tr
                                key={item.account_key}
                                className="clickable"
                                onClick={() => setFilters({ account_key: item.account_key })}
                              >
                                <td style={{ fontWeight: 500 }}>
                                  {formatAccountDisplay(item.account_key, accountDisplayMap, item.label)}
                                </td>
                                <td style={{ color: 'var(--text-secondary)', fontSize: 12.5 }}>
                                  {providerLabel(item.provider)} · {item.kind === 'api' ? 'API' : '登录'}
                                </td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right" style={{ fontWeight: 600 }}>
                                  {formatTokens(item.usage.total_tokens)}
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
                    <div className="mobile-only-cards mobile-stack-list tabular-nums">
                      {overview.by_account.map((item) => {
                        const c = formatUsageCost(item.usage);
                        return (
                          <div
                            key={item.account_key}
                            className="mobile-stack-item"
                            style={{ cursor: 'pointer' }}
                            onClick={() => setFilters({ account_key: item.account_key })}
                          >
                            <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                              <strong style={{ fontSize: 13, wordBreak: 'break-all' }}>
                                {formatAccountDisplay(item.account_key, accountDisplayMap, item.label)}
                              </strong>
                              <span style={{ fontWeight: 600, fontSize: 13, flexShrink: 0 }}>{c.text}</span>
                            </div>
                            <div className="mobile-kv-grid">
                              <div>总 Token：{formatTokens(item.usage.total_tokens)}</div>
                              <div>事件：{formatInt(item.usage.events)}</div>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </>
                )}
              </>
            )}

            {filters.tab === 'model' && (
              <>
                {overview.by_model.length === 0 ? (
                  <div style={{ padding: 20, textAlign: 'center', color: 'var(--text-muted)', fontSize: 13 }}>
                    当前区间暂无模型用量
                  </div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>模型</th>
                            <th className="right">事件</th>
                            <th className="right">总 Token</th>
                            <th className="right">折算费用</th>
                          </tr>
                        </thead>
                        <tbody className="tabular-nums">
                          {overview.by_model.map((item) => {
                            const c = formatUsageCost(item.usage);
                            return (
                              <tr
                                key={item.model || '__empty_model__'}
                                className={item.model ? 'clickable' : undefined}
                                onClick={item.model ? () => setFilters({ model: item.model }) : undefined}
                              >
                                <td className={item.model ? 'mono' : undefined} style={{ fontSize: 12.5 }}>
                                  {formatModelName(item.model)}
                                </td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right" style={{ fontWeight: 600 }}>
                                  {formatTokens(item.usage.total_tokens)}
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
                    <div className="mobile-only-cards mobile-stack-list tabular-nums">
                      {overview.by_model.map((item) => {
                        const c = formatUsageCost(item.usage);
                        return (
                          <div
                            key={item.model || '__empty_model__'}
                            className="mobile-stack-item"
                            style={{ cursor: item.model ? 'pointer' : undefined }}
                            onClick={item.model ? () => setFilters({ model: item.model }) : undefined}
                          >
                            <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                              <strong className={item.model ? 'mono' : undefined} style={{ fontSize: 12.5, wordBreak: 'break-all' }}>
                                {formatModelName(item.model)}
                              </strong>
                              <span style={{ fontWeight: 600, fontSize: 13, flexShrink: 0 }}>{c.text}</span>
                            </div>
                            <div className="mobile-kv-grid">
                              <div>总 Token：{formatTokens(item.usage.total_tokens)}</div>
                              <div>事件：{formatInt(item.usage.events)}</div>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </>
                )}
              </>
            )}

            {filters.tab === 'events' && (
              <div>
                {!eventsPage || eventsPage.events.length === 0 ? (
                  <div style={{ padding: 20, textAlign: 'center', color: 'var(--text-muted)', fontSize: 13 }}>
                    当前筛选条件下没有共享事件明细
                  </div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>时间（本地）</th>
                            <th>成员</th>
                            <th>主机</th>
                            <th>客户端</th>
                            <th>共享账号</th>
                            <th>模型</th>
                            <th className="right">总 Token</th>
                            <th className="right">折算费用</th>
                          </tr>
                        </thead>
                        <tbody className="tabular-nums">
                          {eventsPage.events.map((ev) => (
                            <tr key={`${ev.user_id}:${ev.event_id}`}>
                              <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                                {formatDateTime(ev.effective_ts, true)}
                              </td>
                              <td>
                                <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5 }}>
                                  <span
                                    style={{
                                      width: 7,
                                      height: 7,
                                      borderRadius: 2,
                                      background: getMemberColor(ev.user_id),
                                    }}
                                  />
                                  {ev.nickname}
                                </span>
                              </td>
                              <td>{ev.hostname || ev.host_id}</td>
                              <td style={{ whiteSpace: 'nowrap' }}>{clientLabel(ev.client)}</td>
                              <td>{formatAccountDisplay(ev.account_key, accountDisplayMap, ev.account_label)}</td>
                              <td className={ev.model ? 'mono' : undefined} style={{ fontSize: 12 }}>
                                {formatModelName(ev.model)}
                              </td>
                              <td className="right" style={{ fontWeight: 500 }}>
                                {formatTokens(ev.total_tokens)}
                              </td>
                              <td className="right">{formatUSD(ev.cost_usd, ev.priced)}</td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                    <div className="mobile-only-cards mobile-stack-list tabular-nums">
                      {eventsPage.events.map((ev) => (
                        <div key={`${ev.user_id}:${ev.event_id}`} className="mobile-stack-item">
                          <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                            <span style={{ display: 'inline-flex', alignItems: 'center', gap: 5, fontWeight: 600, fontSize: 12.5 }}>
                              <span style={{ width: 7, height: 7, borderRadius: 2, background: getMemberColor(ev.user_id) }} />
                              {ev.nickname} · {formatModelName(ev.model)}
                            </span>
                            <span style={{ fontWeight: 600, fontSize: 12.5, flexShrink: 0 }}>
                              {formatUSD(ev.cost_usd, ev.priced)}
                            </span>
                          </div>
                          <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                            {formatDateTime(ev.effective_ts, true)} · {ev.hostname || ev.host_id} · {clientLabel(ev.client)}
                          </div>
                          <div className="mobile-kv-grid">
                            <div style={{ wordBreak: 'break-all' }}>
                              账号：{formatAccountDisplay(ev.account_key, accountDisplayMap, ev.account_label)}
                            </div>
                            <div>Token：{formatTokens(ev.total_tokens)}</div>
                          </div>
                        </div>
                      ))}
                    </div>
                    {eventsPage.total > PAGE_SIZE && (
                      <div
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          justifyContent: 'space-between',
                          padding: '10px 14px',
                          borderTop: '1px solid var(--border-subtle)',
                          flexWrap: 'wrap',
                          gap: 8,
                        }}
                      >
                        <span style={{ fontSize: 12, color: 'var(--text-muted)' }} className="tabular-nums">
                          共 {formatInt(eventsPage.total)} 条，第 {pageNum} / {Math.ceil(eventsPage.total / PAGE_SIZE)} 页
                        </span>
                        <Pagination
                          size="xs"
                          value={pageNum}
                          total={Math.ceil(eventsPage.total / PAGE_SIZE)}
                          onChange={(p) => setFilters({ page: String(p) }, { skipReset: true })}
                        />
                      </div>
                    )}
                  </>
                )}
              </div>
            )}
          </section>
        </>
      ) : (
        <EmptyState
          title="拼车池暂无共享数据"
          description="成员加入并在个人空间的「共享」页勾选账号后，用量与周期将自动汇入此处。"
        />
      )}
    </div>
  );
}
