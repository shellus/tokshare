import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Pagination, SegmentedControl, Select } from '@mantine/core';
import { Link } from 'react-router-dom';
import { ArrowRight, RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type {
  Cycle,
  PoolAccount,
  PoolEventsResponse,
  PoolHost,
  PoolMember,
  PoolOverviewResponse,
  QuotaGroup,
} from '../../api/types';
import { ActiveCyclesQuotaStrip } from '../../components/ActiveCyclesQuotaStrip';
import { AccountDisplay, AccountSelectOption } from '../../components/AccountDisplay';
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
  buildAccountMetaMap,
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
  const { poolId, poolInfo, accountMetaMap: poolMetaMap, refreshTick } = usePoolOutlet();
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
  const [activeCycles, setActiveCycles] = useState<Cycle[]>([]);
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
        const [ov, memRes, hostRes, accRes, grpRes, evRes, cycRes] = await Promise.all([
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
          api.getPoolCycles(poolId, { tz_offset: getTzOffsetMinutes() }).catch(() => null),
        ]);
        setOverview(ov);
        setMembers(memRes.members || []);
        setHosts(hostRes.hosts || []);
        setAccounts(accRes.accounts || []);
        setGroups(grpRes.quota_groups || []);
        if (evRes) setEventsPage(evRes);
        if (cycRes) setActiveCycles(cycRes.cycles || []);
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

  const accountMetaMap = useMemo(
    () => ({
      ...poolMetaMap,
      ...buildAccountMetaMap([...accounts, ...(overview?.by_account || [])]),
    }),
    [poolMetaMap, accounts, overview?.by_account],
  );
  const accountByKey = useMemo(() => {
    const map: Record<string, PoolAccount> = {};
    for (const a of accounts) map[a.account_key] = a;
    return map;
  }, [accounts]);

  const offlineHosts = useMemo(() => hosts.filter((h) => h.online_status === 'offline'), [hosts]);
  const delayedHosts = useMemo(() => hosts.filter((h) => h.online_status === 'delayed'), [hosts]);
  const dupHosts = useMemo(() => hosts.filter((h) => h.duplicate_host), [hosts]);
  const onlineHostCount = hosts.filter((h) => h.online_status === 'online').length;
  const costDisplay = formatUsageCost(overview?.summary);
  const base = `/pools/${encodeURIComponent(poolId)}`;

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">{poolInfo.name} · 概览</h1>
          <p className="page-subtitle">
            仅展示成员主动共享给本池的账号与有效时段数据；官方额度周期与成员份额详见「周期」。
          </p>
        </div>
        <div className="action-row">
          <Button
            component={Link}
            to={`${base}/cycles`}
            rightSection={<ArrowRight size={15} />}
          >
            查看周期与份额
          </Button>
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

      {/* Offline / Delayed Hosts strip */}
      {offlineHosts.length > 0 && (
        <div className="notice-bar error">
          <div>
            <strong>{offlineHosts.length} 台主机当前离线</strong>（超过 10 分钟无心跳）：
            {offlineHosts
              .map((h) => `${h.nickname}/${h.hostname || h.host_id}（心跳 ${formatRelativeTime(h.last_heartbeat)}）`)
              .join('、')}
          </div>
          <Button component={Link} to={`${base}/members?status=offline`} variant="default">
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
          <Button component={Link} to={`${base}/members?status=delayed`} variant="default">
            查看详情
          </Button>
        </div>
      )}

      {dupHosts.length > 0 && (
        <div className="notice-bar warn">
          <span>
            检测到同一 <code className="mono">host_id</code> 经多个个人空间进入本池（{dupHosts.length} 条记录），可能导致用量重复计数，请在「成员」核查。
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
          label="成员"
          data={[
            { value: '', label: '全部成员' },
            ...members.map((m) => ({ value: m.user_id, label: m.nickname })),
          ]}
          value={filters.member_id}
          onChange={(v) => setFilters({ member_id: v ?? '' })}
          style={{ width: 145, maxWidth: '100%' }}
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
          style={{ width: 175, maxWidth: '100%' }}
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
          style={{ width: 155, maxWidth: '100%' }}
          allowDeselect={false}
        />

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
          style={{ width: 210, maxWidth: '100%' }}
          allowDeselect={false}
        />

        <Select
          label="共享账号"
          data={[
            { value: '', label: '全部账号' },
            ...accounts.map((a) => ({
              value: a.account_key,
              label: formatAccountDisplay(a, accountMetaMap),
            })),
          ]}
          value={filters.account_key}
          onChange={(v) => setFilters({ account_key: v ?? '' })}
          style={{ width: 240, maxWidth: '100%' }}
          allowDeselect={false}
          searchable
          renderOption={({ option }) => {
            const acc = accountByKey[option.value];
            return acc ? (
              <AccountSelectOption account={acc} metaMap={accountMetaMap} />
            ) : (
              option.label
            );
          }}
        />

        <KeywordFilterInput
          label="模型（回车确认）"
          placeholder="精确模型名"
          value={filters.model}
          onCommit={(v) => setFilters({ model: v })}
          width={175}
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
          style={{ width: 105, maxWidth: '100%' }}
          allowDeselect={false}
        />

        {hasActiveFilters && (
          <Button variant="subtle" color="gray" leftSection={<X size={15} />} onClick={clearFilters}>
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
            <div className="kpi-cell">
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

          <ActiveCyclesQuotaStrip
            cycles={activeCycles}
            cyclesLink={`${base}/cycles`}
            accountMetaMap={accountMetaMap}
            mode="pool"
          />

          <TimeSeriesChart series={overview.series} bucket={overview.bucket} title="拼车池共享用量趋势" />

          <section className="panel">
            <div className="panel-header">
              <div style={{ overflowX: 'auto', maxWidth: '100%' }}>
                <SegmentedControl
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
                <span className="text-caption">点击行快速筛选</span>
              )}
            </div>

            {filters.tab === 'member' && (
              <>
                {overview.by_member.length === 0 ? (
                  <div className="panel-empty">当前区间暂无共享用量</div>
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
                        <tbody>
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
                                  <div className="action-row table-primary">
                                    <span className="member-swatch" style={{ background: color }} />
                                    <span>{item.nickname}</span>
                                  </div>
                                </td>
                                <td style={{ minWidth: 180 }}>
                                  <div className="action-row">
                                    <div
                                      style={{
                                        flex: 1,
                                        height: 10,
                                        background: 'var(--bg-subtle)',
                                        borderRadius: 3,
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
                                    <span className="mono text-caption" style={{ width: 48, textAlign: 'right' }}>
                                      {formatShareRatio(ratio)}
                                    </span>
                                  </div>
                                </td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right text-strong">
                                  {formatTokens(item.usage.total_tokens)}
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
                              className="mobile-stack-item clickable"
                              onClick={() => setFilters({ member_id: item.user_id })}
                            >
                              <div className="mobile-stack-head">
                                <span className="action-row table-primary">
                                  <span className="member-swatch" style={{ background: color }} />
                                  <span>{item.nickname}</span>
                                </span>
                                <span className="mono text-strong">
                                  {formatShareRatio(ratio)} · {c.text}
                                </span>
                              </div>
                              <div
                                style={{
                                  height: 8,
                                  background: 'var(--bg-subtle)',
                                  borderRadius: 3,
                                  overflow: 'hidden',
                                }}
                              >
                                <div style={{ width: `${ratio * 100}%`, height: '100%', background: color }} />
                              </div>
                              <div className="mobile-kv-grid">
                                <div>
                                  <span className="mobile-kv-label">总 Token:</span>
                                  <span className="mono">{formatTokens(item.usage.total_tokens)}</span>
                                </div>
                                <div>
                                  <span className="mobile-kv-label">事件:</span>
                                  <span className="mono">{formatInt(item.usage.events)}</span>
                                </div>
                              </div>
                              {c.note && <div className="text-caption">{c.note}</div>}
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  </>
                )}
              </>
            )}

            {filters.tab === 'host' && (
              <>
                {overview.by_host.length === 0 ? (
                  <div className="panel-empty">当前区间暂无共享主机用量</div>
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
                        <tbody>
                          {overview.by_host.map((item) => {
                            const c = formatUsageCost(item.usage);
                            return (
                              <tr
                                key={`${item.user_id}:${item.host_id}`}
                                className="clickable"
                                onClick={() => setFilters({ host_id: item.host_id })}
                              >
                                <td>
                                  <span className="action-row table-primary">
                                    <span
                                      className="member-swatch"
                                      style={{ background: getMemberColor(item.user_id) }}
                                    />
                                    <span>{item.nickname}</span>
                                  </span>
                                </td>
                                <td>
                                  <div className="table-primary">{item.hostname || item.host_id}</div>
                                  <div className="table-meta mono">{item.host_id}</div>
                                </td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right text-strong">
                                  {formatTokens(item.usage.total_tokens)}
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
                        {overview.by_host.map((item) => {
                          const c = formatUsageCost(item.usage);
                          return (
                            <div
                              key={`${item.user_id}:${item.host_id}`}
                              className="mobile-stack-item clickable"
                              onClick={() => setFilters({ host_id: item.host_id })}
                            >
                              <div className="mobile-stack-head">
                                <span className="action-row table-primary">
                                  <span
                                    className="member-swatch"
                                    style={{ background: getMemberColor(item.user_id) }}
                                  />
                                  <span>{item.nickname} / {item.hostname || item.host_id}</span>
                                </span>
                                <span className="mono text-strong">{c.text}</span>
                              </div>
                              <div className="mobile-kv-grid">
                                <div>
                                  <span className="mobile-kv-label">总 Token:</span>
                                  <span className="mono">{formatTokens(item.usage.total_tokens)}</span>
                                </div>
                                <div>
                                  <span className="mobile-kv-label">事件:</span>
                                  <span className="mono">{formatInt(item.usage.events)}</span>
                                </div>
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  </>
                )}
              </>
            )}

            {filters.tab === 'client' && (
              <>
                {overview.by_client.length === 0 ? (
                  <div className="panel-empty">当前区间暂无客户端用量</div>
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
                        <tbody>
                          {overview.by_client.map((item) => {
                            const c = formatUsageCost(item.usage);
                            return (
                              <tr
                                key={item.client}
                                className="clickable"
                                onClick={() => setFilters({ client: item.client })}
                              >
                                <td className="table-primary">{clientLabel(item.client)}</td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right text-strong">
                                  {formatTokens(item.usage.total_tokens)}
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
                        {overview.by_client.map((item) => {
                          const c = formatUsageCost(item.usage);
                          return (
                            <div
                              key={item.client}
                              className="mobile-stack-item clickable"
                              onClick={() => setFilters({ client: item.client })}
                            >
                              <div className="mobile-stack-head">
                                <span className="table-primary">{clientLabel(item.client)}</span>
                                <span className="mono text-strong">{c.text}</span>
                              </div>
                              <div className="mobile-kv-grid">
                                <div>
                                  <span className="mobile-kv-label">总 Token:</span>
                                  <span className="mono">{formatTokens(item.usage.total_tokens)}</span>
                                </div>
                                <div>
                                  <span className="mobile-kv-label">事件:</span>
                                  <span className="mono">{formatInt(item.usage.events)}</span>
                                </div>
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  </>
                )}
              </>
            )}

            {filters.tab === 'account' && (
              <>
                {overview.by_account.length === 0 ? (
                  <div className="panel-empty">当前区间暂无共享账号用量</div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>共享账号</th>
                            <th className="right">事件</th>
                            <th className="right">总 Token</th>
                            <th className="right">折算费用</th>
                          </tr>
                        </thead>
                        <tbody>
                          {overview.by_account.map((item) => {
                            const c = formatUsageCost(item.usage);
                            return (
                              <tr
                                key={item.account_key}
                                className="clickable"
                                onClick={() => setFilters({ account_key: item.account_key })}
                              >
                                <td>
                                  <AccountDisplay account={item} metaMap={accountMetaMap} />
                                </td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right text-strong">
                                  {formatTokens(item.usage.total_tokens)}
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
                        {overview.by_account.map((item) => {
                          const c = formatUsageCost(item.usage);
                          return (
                            <div
                              key={item.account_key}
                              className="mobile-stack-item clickable"
                              onClick={() => setFilters({ account_key: item.account_key })}
                            >
                              <div className="mobile-stack-head">
                                <AccountDisplay account={item} metaMap={accountMetaMap} />
                                <span className="mono text-strong">{c.text}</span>
                              </div>
                              <div className="mobile-kv-grid">
                                <div>
                                  <span className="mobile-kv-label">总 Token:</span>
                                  <span className="mono">{formatTokens(item.usage.total_tokens)}</span>
                                </div>
                                <div>
                                  <span className="mobile-kv-label">事件:</span>
                                  <span className="mono">{formatInt(item.usage.events)}</span>
                                </div>
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  </>
                )}
              </>
            )}

            {filters.tab === 'model' && (
              <>
                {overview.by_model.length === 0 ? (
                  <div className="panel-empty">当前区间暂无模型用量</div>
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
                        <tbody>
                          {overview.by_model.map((item) => {
                            const c = formatUsageCost(item.usage);
                            return (
                              <tr
                                key={item.model || '__empty_model__'}
                                className={item.model ? 'clickable' : undefined}
                                onClick={item.model ? () => setFilters({ model: item.model }) : undefined}
                              >
                                <td className={item.model ? 'mono' : undefined}>
                                  {formatModelName(item.model)}
                                </td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right text-strong">
                                  {formatTokens(item.usage.total_tokens)}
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
                        {overview.by_model.map((item) => {
                          const c = formatUsageCost(item.usage);
                          return (
                            <div
                              key={item.model || '__empty_model__'}
                              className={`mobile-stack-item${item.model ? ' clickable' : ''}`}
                              onClick={item.model ? () => setFilters({ model: item.model }) : undefined}
                            >
                              <div className="mobile-stack-head">
                                <span className={`table-primary text-break${item.model ? ' mono' : ''}`}>
                                  {formatModelName(item.model)}
                                </span>
                                <span className="mono text-strong">{c.text}</span>
                              </div>
                              <div className="mobile-kv-grid">
                                <div>
                                  <span className="mobile-kv-label">总 Token:</span>
                                  <span className="mono">{formatTokens(item.usage.total_tokens)}</span>
                                </div>
                                <div>
                                  <span className="mobile-kv-label">事件:</span>
                                  <span className="mono">{formatInt(item.usage.events)}</span>
                                </div>
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    </div>
                  </>
                )}
              </>
            )}

            {filters.tab === 'events' && (
              <div>
                {!eventsPage || eventsPage.events.length === 0 ? (
                  <div className="panel-empty">当前筛选条件下没有共享事件明细</div>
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
                        <tbody>
                          {eventsPage.events.map((ev) => (
                            <tr key={`${ev.user_id}:${ev.event_id}`}>
                              <td className="nowrap mono">{formatDateTime(ev.effective_ts, true)}</td>
                              <td>
                                <span className="action-row">
                                  <span
                                    className="member-swatch"
                                    style={{ width: 8, height: 8, background: getMemberColor(ev.user_id) }}
                                  />
                                  <span>{ev.nickname}</span>
                                </span>
                              </td>
                              <td>{ev.hostname || ev.host_id}</td>
                              <td className="nowrap">{clientLabel(ev.client)}</td>
                              <td>
                                <AccountDisplay
                                  account={{
                                    account_key: ev.account_key,
                                    label: ev.account_label,
                                    provider: ev.provider,
                                    kind: ev.kind,
                                    clients: ev.client ? [ev.client] : undefined,
                                  }}
                                  metaMap={accountMetaMap}
                                  layout="inline"
                                />
                              </td>
                              <td className={ev.model ? 'mono' : undefined}>{formatModelName(ev.model)}</td>
                              <td className="right text-strong">{formatTokens(ev.total_tokens)}</td>
                              <td className="right">{formatUSD(ev.cost_usd, ev.priced)}</td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>

                    <div className="mobile-only-cards" style={{ padding: 12 }}>
                      <div className="mobile-stack-list tabular-nums">
                        {eventsPage.events.map((ev) => (
                          <div key={`${ev.user_id}:${ev.event_id}`} className="mobile-stack-item">
                            <div className="mobile-stack-head">
                              <span className="action-row table-primary">
                                <span
                                  className="member-swatch"
                                  style={{ width: 8, height: 8, background: getMemberColor(ev.user_id) }}
                                />
                                <span className="text-break">
                                  {ev.nickname} · {formatModelName(ev.model)}
                                </span>
                              </span>
                              <span className="mono text-strong">{formatUSD(ev.cost_usd, ev.priced)}</span>
                            </div>
                            <div className="text-caption">
                              {formatDateTime(ev.effective_ts, true)} · {ev.hostname || ev.host_id} · {clientLabel(ev.client)}
                            </div>
                            <div className="mobile-kv-grid">
                              <div className="text-break">
                                <AccountDisplay
                                  account={{
                                    account_key: ev.account_key,
                                    label: ev.account_label,
                                    provider: ev.provider,
                                    kind: ev.kind,
                                    clients: ev.client ? [ev.client] : undefined,
                                  }}
                                  metaMap={accountMetaMap}
                                  layout="inline"
                                />
                              </div>
                              <div>
                                <span className="mobile-kv-label">Token:</span>
                                <span className="mono">{formatTokens(ev.total_tokens)}</span>
                              </div>
                            </div>
                          </div>
                        ))}
                      </div>
                    </div>

                    {eventsPage.total > PAGE_SIZE && (
                      <div className="table-pagination-bar">
                        <span className="text-caption mono">
                          共 {formatInt(eventsPage.total)} 条，第 {pageNum} / {Math.ceil(eventsPage.total / PAGE_SIZE)} 页
                        </span>
                        <Pagination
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
          description="成员加入并在「共享」页勾选账号后，用量与周期将自动汇入此处。"
        />
      )}
    </div>
  );
}
