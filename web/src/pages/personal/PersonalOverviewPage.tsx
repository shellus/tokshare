import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Pagination, SegmentedControl, Select } from '@mantine/core';
import { Link } from 'react-router-dom';
import { RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type {
  PersonalAccount,
  PersonalEventsResponse,
  PersonalHost,
  PersonalOverviewResponse,
} from '../../api/types';
import {
  EmptyState,
  ErrorState,
  KeywordFilterInput,
  PanelSkeleton,
} from '../../components/States';
import { TimeSeriesChart } from '../../components/TimeSeriesChart';
import { useSession } from '../../context/SessionContext';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import {
  clientLabel,
  confidenceLabel,
  formatDateTime,
  formatInt,
  formatTokens,
  formatUsageCost,
  formatUSD,
  getTzOffsetMinutes,
  providerLabel,
  resolveTimeRange,
} from '../../utils/format';
import {
  buildAccountDisplayMap,
  formatAccountDisplay,
  formatModelName,
} from '../../utils/accountLabel';
import { usePersonalOutlet } from './PersonalLayout';

const PAGE_SIZE = 50;

const OVERVIEW_SCHEMA = {
  defaults: {
    range: '7d',
    host_id: '',
    client: '',
    account_id: '',
    model: '',
    bucket: 'auto',
    tab: 'host',
    page: '1',
  },
  validate: {
    range: (v: string) => (['24h', '7d', '30d', 'all'].includes(v) ? v : null),
    bucket: (v: string) => (['auto', 'hour', 'day'].includes(v) ? v : null),
    tab: (v: string) => (['host', 'client', 'account', 'model', 'events'].includes(v) ? v : null),
    page: (v: string) => (/^[1-9]\d*$/.test(v) ? v : null),
  },
  resetOnFilterChange: { page: '1' },
};

export default function PersonalOverviewPage() {
  const { meProfile } = useSession();
  const { refreshTick } = usePersonalOutlet();
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState(
    'tokshare:me:overview:v1',
    OVERVIEW_SCHEMA,
  );

  const [overview, setOverview] = useState<PersonalOverviewResponse | null>(null);
  const [eventsPage, setEventsPage] = useState<PersonalEventsResponse | null>(null);
  const [hosts, setHosts] = useState<PersonalHost[]>([]);
  const [accounts, setAccounts] = useState<PersonalAccount[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const pageNum = Math.max(1, Number.parseInt(filters.page, 10) || 1);

  const fetchData = useCallback(
    async (silent = false) => {
      if (silent) {
        setRefreshing(true);
      } else {
        setLoading(true);
      }
      setError(null);
      try {
        const { from, to } = resolveTimeRange(filters.range);
        const commonParams = {
          from,
          to,
          host_id: filters.host_id || undefined,
          client: filters.client || undefined,
          account_id: filters.account_id || undefined,
          model: filters.model || undefined,
        };
        const [ov, hostsRes, accountsRes, evRes] = await Promise.all([
          api.getMeOverview({
            ...commonParams,
            bucket: filters.bucket,
            tz_offset: getTzOffsetMinutes(),
          }),
          api.getMeHosts(),
          api.getMeAccounts(),
          filters.tab === 'events'
            ? api.getMeEvents({
                ...commonParams,
                limit: PAGE_SIZE,
                offset: (pageNum - 1) * PAGE_SIZE,
              })
            : Promise.resolve(null),
        ]);
        setOverview(ov);
        setHosts(hostsRes.hosts || []);
        setAccounts(accountsRes.accounts || []);
        if (evRes) setEventsPage(evRes);
      } catch (err) {
        setError(err);
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [filters, pageNum],
  );

  useEffect(() => {
    void fetchData(false);
  }, [fetchData]);

  useEffect(() => {
    if (refreshTick > 0) {
      void fetchData(true);
    }
  }, [refreshTick, fetchData]);

  const hostOptions = useMemo(
    () => [
      { value: '', label: '全部主机' },
      ...hosts.map((h) => ({
        value: h.host_id,
        label: h.hostname || h.host_id,
      })),
    ],
    [hosts],
  );

  const accountDisplayMap = useMemo(() => buildAccountDisplayMap(accounts), [accounts]);

  const accountOptions = useMemo(
    () => [
      { value: '', label: '全部账号' },
      { value: 'unknown', label: '未知账号 (unknown)' },
      ...accounts.map((a) => ({
        value: String(a.id),
        label: formatAccountDisplay(a.key, accountDisplayMap, a.label),
      })),
    ],
    [accounts, accountDisplayMap],
  );

  const onlineHosts = hosts.filter((h) => h.online_status === 'online').length;
  const offlineHosts = hosts.filter((h) => h.online_status === 'offline').length;
  const costDisplay = formatUsageCost(overview?.summary);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">个人用量总览</h1>
          <p className="page-subtitle">汇总个人空间内所有机器与客户端的用量（含未共享账号与全部历史）</p>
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

      {/* Actionable honest notices */}
      {meProfile && meProfile.unshared_new_accounts_count > 0 && (
        <div className="notice-bar info">
          <span>
            发现 <strong>{meProfile.unshared_new_accounts_count}</strong> 个尚未共享过的新账号。新账号默认仅自己可见。
          </span>
          <Button component={Link} to="/me/shares" size="xs" variant="default">
            前往管理共享
          </Button>
        </div>
      )}

      {meProfile && meProfile.unknown_events_count > 0 && (
        <div className="notice-bar warn">
          <span>
            当前有 <strong className="tabular-nums">{formatInt(meProfile.unknown_events_count)}</strong>{' '}
            条事件归属为「未知账号」（未知账号用量不会进入拼车池）。
          </span>
          <Button component={Link} to="/me/accounts" size="xs" variant="default">
            前往手动指定
          </Button>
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
          label="主机"
          data={hostOptions}
          value={filters.host_id}
          onChange={(v) => setFilters({ host_id: v ?? '' })}
          style={{ width: 150 }}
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
          style={{ width: 145 }}
          allowDeselect={false}
        />

        <Select
          label="账号"
          data={accountOptions}
          value={filters.account_id}
          onChange={(v) => setFilters({ account_id: v ?? '' })}
          style={{ width: 175 }}
          allowDeselect={false}
          searchable
        />

        <KeywordFilterInput
          label="模型（回车确认）"
          placeholder="精确模型名"
          value={filters.model}
          onCommit={(v) => setFilters({ model: v })}
          width={165}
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
          style={{ width: 92 }}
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
          {/* KPI Strip */}
          <div className="kpi-strip">
            <div className="kpi-cell">
              <div className="kpi-label">总 Token</div>
              <div className="kpi-value">{formatTokens(overview.summary.total_tokens)}</div>
              <div className="kpi-sub">
                输入 {formatTokens(overview.summary.input)} · 缓存读 {formatTokens(overview.summary.cache_read)} · 输出{' '}
                {formatTokens(overview.summary.output)}
              </div>
            </div>
            <div className="kpi-cell">
              <div className="kpi-label">折算费用（按价格表动态算）</div>
              <div className="kpi-value">{costDisplay.text}</div>
              <div className="kpi-sub">
                {costDisplay.note || (overview.summary.events > 0 ? '全部事件已定价' : '暂无事件')}
              </div>
            </div>
            <div className="kpi-cell">
              <div className="kpi-label">事件数</div>
              <div className="kpi-value">{formatInt(overview.summary.events)}</div>
              <div className="kpi-sub">
                {overview.summary.reasoning > 0
                  ? `含思考 Token ${formatTokens(overview.summary.reasoning)}`
                  : '不含已删除更正事件'}
              </div>
            </div>
            <div className="kpi-cell" style={{ borderRight: 'none' }}>
              <div className="kpi-label">主机在线状态</div>
              <div className="kpi-value">
                {onlineHosts} / {hosts.length}
              </div>
              <div className="kpi-sub">
                {offlineHosts > 0 ? `${offlineHosts} 台离线` : '全部在线或延迟内'} · 已加入 {meProfile?.pool_count ?? 0}{' '}
                个池
              </div>
            </div>
          </div>

          {/* Time Series */}
          <TimeSeriesChart series={overview.series} bucket={overview.bucket} title="个人用量趋势" />

          {/* Breakdown & Events Panel */}
          <section className="panel">
            <div className="panel-header">
              <div style={{ overflowX: 'auto', maxWidth: '100%' }}>
                <SegmentedControl
                  size="xs"
                  value={filters.tab}
                  onChange={(v) => setFilters({ tab: v }, { skipReset: v !== 'events' })}
                  data={[
                    { label: `主机 (${overview.by_host.length})`, value: 'host' },
                    { label: `客户端 (${overview.by_client.length})`, value: 'client' },
                    { label: `账号 (${overview.by_account.length})`, value: 'account' },
                    { label: `模型 (${overview.by_model.length})`, value: 'model' },
                    { label: '明细', value: 'events' },
                  ]}
                />
              </div>
              {filters.tab !== 'events' && (
                <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>点击行可快速加入筛选</span>
              )}
            </div>

            {filters.tab === 'host' && (
              <>
                {overview.by_host.length === 0 ? (
                  <div style={{ padding: 20, textAlign: 'center', color: 'var(--text-muted)', fontSize: 13 }}>
                    当前区间暂无主机用量
                  </div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>主机</th>
                            <th className="right">事件</th>
                            <th className="right">输入</th>
                            <th className="right">缓存读</th>
                            <th className="right">输出</th>
                            <th className="right">总 Token</th>
                            <th className="right">折算费用</th>
                          </tr>
                        </thead>
                        <tbody className="tabular-nums">
                          {overview.by_host.map((item) => {
                            const c = formatUsageCost(item.usage);
                            return (
                              <tr
                                key={item.host_id}
                                className="clickable"
                                onClick={() => setFilters({ host_id: item.host_id })}
                              >
                                <td>
                                  <div style={{ fontWeight: 500 }}>{item.hostname || item.host_id}</div>
                                  <div className="mono" style={{ fontSize: 11, color: 'var(--text-muted)' }}>
                                    {item.host_id}
                                  </div>
                                </td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right">{formatTokens(item.usage.input)}</td>
                                <td className="right">{formatTokens(item.usage.cache_read)}</td>
                                <td className="right">{formatTokens(item.usage.output)}</td>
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
                            key={item.host_id}
                            className="mobile-stack-item"
                            style={{ cursor: 'pointer' }}
                            onClick={() => setFilters({ host_id: item.host_id })}
                          >
                            <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                              <strong style={{ fontSize: 13 }}>{item.hostname || item.host_id}</strong>
                              <span style={{ fontWeight: 600, fontSize: 13 }}>{c.text}</span>
                            </div>
                            <div className="mobile-kv-grid">
                              <div>总 Token：{formatTokens(item.usage.total_tokens)}</div>
                              <div>事件：{formatInt(item.usage.events)}</div>
                              <div>输入/输出：{formatTokens(item.usage.input)} / {formatTokens(item.usage.output)}</div>
                              <div>缓存读：{formatTokens(item.usage.cache_read)}</div>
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
                            <th className="right">输入</th>
                            <th className="right">缓存读</th>
                            <th className="right">输出</th>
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
                                <td className="right">{formatTokens(item.usage.input)}</td>
                                <td className="right">{formatTokens(item.usage.cache_read)}</td>
                                <td className="right">{formatTokens(item.usage.output)}</td>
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
                            {c.note && <div style={{ fontSize: 11, color: 'var(--text-muted)' }}>{c.note}</div>}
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
                    当前区间暂无账号用量
                  </div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>账号</th>
                            <th>提供方 / 类型</th>
                            <th className="right">事件</th>
                            <th className="right">总 Token</th>
                            <th className="right">折算费用</th>
                          </tr>
                        </thead>
                        <tbody className="tabular-nums">
                          {overview.by_account.map((item) => {
                            const c = formatUsageCost(item.usage);
                            const idVal = item.account_id === null ? 'unknown' : String(item.account_id);
                            return (
                              <tr
                                key={idVal}
                                className="clickable"
                                onClick={() => setFilters({ account_id: idVal })}
                              >
                                <td>
                                  <div style={{ fontWeight: 500 }}>
                                    {item.account_id === null
                                      ? '未知账号'
                                      : formatAccountDisplay(item.account_key, accountDisplayMap, item.label)}
                                  </div>
                                </td>
                                <td>
                                  {item.account_id === null ? (
                                    <span className="status-pill delayed">未归属</span>
                                  ) : (
                                    <span style={{ color: 'var(--text-secondary)', fontSize: 12.5 }}>
                                      {providerLabel(item.provider)} · {item.kind === 'api' ? 'API' : '登录'}
                                    </span>
                                  )}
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
                        const idVal = item.account_id === null ? 'unknown' : String(item.account_id);
                        return (
                          <div
                            key={idVal}
                            className="mobile-stack-item"
                            style={{ cursor: 'pointer' }}
                            onClick={() => setFilters({ account_id: idVal })}
                          >
                            <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, alignItems: 'baseline' }}>
                              <strong style={{ fontSize: 13, wordBreak: 'break-all' }}>
                                {item.account_id === null
                                  ? '未知账号'
                                  : formatAccountDisplay(item.account_key, accountDisplayMap, item.label)}
                              </strong>
                              <span style={{ fontWeight: 600, fontSize: 13, flexShrink: 0 }}>{c.text}</span>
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
                            <th className="right">输入</th>
                            <th className="right">缓存读</th>
                            <th className="right">输出</th>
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
                                <td className="right">{formatTokens(item.usage.input)}</td>
                                <td className="right">{formatTokens(item.usage.cache_read)}</td>
                                <td className="right">{formatTokens(item.usage.output)}</td>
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
                            {c.note && <div style={{ fontSize: 11, color: 'var(--text-muted)' }}>{c.note}</div>}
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
                    当前筛选条件下没有事件明细
                  </div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>时间（本地）</th>
                            <th>主机</th>
                            <th>客户端</th>
                            <th>账号</th>
                            <th>模型</th>
                            <th className="right">总 Token</th>
                            <th className="right">折算费用</th>
                          </tr>
                        </thead>
                        <tbody className="tabular-nums">
                          {eventsPage.events.map((ev) => (
                            <tr key={ev.event_id}>
                              <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                                {formatDateTime(ev.effective_ts, true)}
                              </td>
                              <td>{ev.hostname || ev.host_id}</td>
                              <td style={{ whiteSpace: 'nowrap' }}>{clientLabel(ev.client)}</td>
                              <td>
                                <span>
                                  {ev.account_id === null
                                    ? '未知账号'
                                    : formatAccountDisplay(ev.account_key, accountDisplayMap, ev.account_label)}
                                </span>{' '}
                                <span style={{ fontSize: 11, color: 'var(--text-muted)' }}>
                                  ({confidenceLabel(ev.account_confidence)})
                                </span>
                              </td>
                              <td className={ev.model ? 'mono' : undefined} style={{ fontSize: 12 }}>
                                {formatModelName(ev.model)}
                                {ev.model_inferred ? ' (推断)' : ''}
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
                        <div key={ev.event_id} className="mobile-stack-item">
                          <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8 }}>
                            <strong className={ev.model ? 'mono' : undefined} style={{ fontSize: 12.5, wordBreak: 'break-all' }}>
                              {formatModelName(ev.model)}
                            </strong>
                            <span style={{ fontWeight: 600, fontSize: 12.5, flexShrink: 0 }}>
                              {formatUSD(ev.cost_usd, ev.priced)}
                            </span>
                          </div>
                          <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                            {formatDateTime(ev.effective_ts, true)} · {ev.hostname || ev.host_id} · {clientLabel(ev.client)}
                          </div>
                          <div className="mobile-kv-grid">
                            <div>
                              账号：
                              {ev.account_id === null
                                ? '未知账号'
                                : formatAccountDisplay(ev.account_key, accountDisplayMap, ev.account_label)}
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
          title="尚未收到用量数据"
          description="安装客户端并配置此个人 KEY 后，机器会自动补录历史并实时上报。"
          action={
            <Button component={Link} to="/install" size="xs">
              查看安装指引
            </Button>
          }
        />
      )}
    </div>
  );
}
