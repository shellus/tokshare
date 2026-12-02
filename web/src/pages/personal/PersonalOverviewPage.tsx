import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Pagination, SegmentedControl, Select } from '@mantine/core';
import { Link } from 'react-router-dom';
import { RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type {
  Cycle,
  PersonalAccount,
  PersonalEventsResponse,
  PersonalHost,
  PersonalOverviewResponse,
} from '../../api/types';
import { ActiveCyclesQuotaStrip } from '../../components/ActiveCyclesQuotaStrip';
import { AddMachinePanel } from '../../components/AddMachinePanel';
import { AccountDisplay, AccountSelectOption } from '../../components/AccountDisplay';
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
  resolveTimeRange,
} from '../../utils/format';
import {
  buildAccountMetaMap,
  formatAccountDisplay,
  formatInvalidAssignmentsNotice,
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
  const [activeCycles, setActiveCycles] = useState<Cycle[]>([]);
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
        const [ov, hostsRes, accountsRes, evRes, cycRes] = await Promise.all([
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
          api.getMeCycles({ tz_offset: getTzOffsetMinutes() }).catch(() => null),
        ]);
        setOverview(ov);
        setHosts(hostsRes.hosts || []);
        setAccounts(accountsRes.accounts || []);
        if (evRes) setEventsPage(evRes);
        if (cycRes) setActiveCycles(cycRes.cycles || []);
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

  const accountMetaMap = useMemo(
    () => buildAccountMetaMap([...accounts, ...(overview?.by_account || [])]),
    [accounts, overview?.by_account],
  );
  const accountById = useMemo(() => {
    const map: Record<string, PersonalAccount> = {};
    for (const a of accounts) map[String(a.id)] = a;
    return map;
  }, [accounts]);

  const accountOptions = useMemo(
    () => [
      { value: '', label: '全部账号' },
      { value: 'unknown', label: '未知账号 (unknown)' },
      ...accounts.map((a) => ({
        value: String(a.id),
        label: formatAccountDisplay(a, accountMetaMap),
      })),
    ],
    [accounts, accountMetaMap],
  );

  const onlineHosts = hosts.filter((h) => h.online_status === 'online').length;
  const offlineHosts = hosts.filter((h) => h.online_status === 'offline').length;
  const costDisplay = formatUsageCost(overview?.summary);
  const invalidAssignmentsNotice = formatInvalidAssignmentsNotice(
    meProfile?.invalid_assignments_count,
    meProfile?.invalid_manual_events_count,
  );

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">个人用量概览</h1>
          <p className="page-subtitle">汇总个人空间内所有机器与客户端的用量（含未共享账号与全部历史）</p>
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

      {/* Primary onboarding AddMachine panel when user has no hosts yet */}
      {!loading && !error && hosts.length === 0 && (
        <AddMachinePanel
          hosts={hosts}
          refreshTick={refreshTick}
          title="添加第一台机器开始统计"
          description="尚未检测到已上报的主机。命令已自动填入你的个人 KEY，直接复制并在终端粘贴执行即可。"
          onMachineOnline={() => void fetchData(true)}
        />
      )}

      {/* Actionable honest notices */}
      {meProfile && meProfile.unshared_new_accounts_count > 0 && (
        <div className="notice-bar info">
          <span>
            发现 <strong className="mono text-strong">{meProfile.unshared_new_accounts_count}</strong> 个尚未共享过的新账号。新账号默认仅自己可见。
          </span>
          <Button component={Link} to="/me/shares" variant="default">
            管理共享
          </Button>
        </div>
      )}

      {invalidAssignmentsNotice && (
        <div className="notice-bar warn" data-testid="invalid-assignments-notice">
          <span>{invalidAssignmentsNotice}</span>
          <Button component={Link} to="/me/accounts" variant="default">
            前往重新指定
          </Button>
        </div>
      )}

      {meProfile && meProfile.unknown_events_count > 0 && (
        <div className="notice-bar warn">
          <span>
            当前有 <strong className="mono text-strong">{formatInt(meProfile.unknown_events_count)}</strong>{' '}
            条事件归属为「未知账号」（未知账号用量不会进入拼车池）。
          </span>
          <Button component={Link} to="/me/accounts" variant="default">
            前往手动指定
          </Button>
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
          label="主机"
          data={hostOptions}
          value={filters.host_id}
          onChange={(v) => setFilters({ host_id: v ?? '' })}
          style={{ width: 170, maxWidth: '100%' }}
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
          style={{ width: 165, maxWidth: '100%' }}
          allowDeselect={false}
        />

        <Select
          label="账号"
          data={accountOptions}
          value={filters.account_id}
          onChange={(v) => setFilters({ account_id: v ?? '' })}
          style={{ width: 240, maxWidth: '100%' }}
          allowDeselect={false}
          searchable
          renderOption={({ option }) => {
            const acc = accountById[option.value];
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
          width={185}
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
          style={{ width: 110, maxWidth: '100%' }}
          allowDeselect={false}
        />

        {hasActiveFilters && (
          <Button
            variant="subtle"
            color="gray"
            leftSection={<X size={15} />}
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
              <div className="kpi-label">折算费用（动态计价）</div>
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
            <div className="kpi-cell">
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

          {/* Active Cycles Quota Reference Strip */}
          <ActiveCyclesQuotaStrip
            cycles={activeCycles}
            cyclesLink="/me/cycles"
            accountMetaMap={accountMetaMap}
            mode="personal"
          />

          {/* Time Series */}
          <TimeSeriesChart series={overview.series} bucket={overview.bucket} title="个人用量趋势" />

          {/* Breakdown & Events Panel */}
          <section className="panel">
            <div className="panel-header">
              <div style={{ overflowX: 'auto', maxWidth: '100%' }}>
                <SegmentedControl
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
                <span className="text-caption">点击行可快速加入筛选</span>
              )}
            </div>

            {filters.tab === 'host' && (
              <>
                {overview.by_host.length === 0 ? (
                  <div className="panel-empty">当前区间暂无主机用量</div>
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
                        <tbody>
                          {overview.by_host.map((item) => {
                            const c = formatUsageCost(item.usage);
                            return (
                              <tr
                                key={item.host_id}
                                className="clickable"
                                onClick={() => setFilters({ host_id: item.host_id })}
                              >
                                <td>
                                  <div className="table-primary">{item.hostname || item.host_id}</div>
                                  <div className="table-meta mono">{item.host_id}</div>
                                </td>
                                <td className="right">{formatInt(item.usage.events)}</td>
                                <td className="right">{formatTokens(item.usage.input)}</td>
                                <td className="right">{formatTokens(item.usage.cache_read)}</td>
                                <td className="right">{formatTokens(item.usage.output)}</td>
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
                              key={item.host_id}
                              className="mobile-stack-item clickable"
                              onClick={() => setFilters({ host_id: item.host_id })}
                            >
                              <div className="mobile-stack-head">
                                <span className="table-primary">{item.hostname || item.host_id}</span>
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
                                <div>
                                  <span className="mobile-kv-label">输入/输出:</span>
                                  <span className="mono">
                                    {formatTokens(item.usage.input)} / {formatTokens(item.usage.output)}
                                  </span>
                                </div>
                                <div>
                                  <span className="mobile-kv-label">缓存读:</span>
                                  <span className="mono">{formatTokens(item.usage.cache_read)}</span>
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
                            <th className="right">输入</th>
                            <th className="right">缓存读</th>
                            <th className="right">输出</th>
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
                                <td className="right">{formatTokens(item.usage.input)}</td>
                                <td className="right">{formatTokens(item.usage.cache_read)}</td>
                                <td className="right">{formatTokens(item.usage.output)}</td>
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

            {filters.tab === 'account' && (
              <>
                {overview.by_account.length === 0 ? (
                  <div className="panel-empty">当前区间暂无账号用量</div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>账号</th>
                            <th className="right">事件</th>
                            <th className="right">总 Token</th>
                            <th className="right">折算费用</th>
                          </tr>
                        </thead>
                        <tbody>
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
                                  <AccountDisplay
                                    account={item.account_id === null ? null : item}
                                    metaMap={accountMetaMap}
                                  />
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
                          const idVal = item.account_id === null ? 'unknown' : String(item.account_id);
                          return (
                            <div
                              key={idVal}
                              className="mobile-stack-item clickable"
                              onClick={() => setFilters({ account_id: idVal })}
                            >
                              <div className="mobile-stack-head">
                                <AccountDisplay
                                  account={item.account_id === null ? null : item}
                                  metaMap={accountMetaMap}
                                />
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
                            <th className="right">输入</th>
                            <th className="right">缓存读</th>
                            <th className="right">输出</th>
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
                                <td className="right">{formatTokens(item.usage.input)}</td>
                                <td className="right">{formatTokens(item.usage.cache_read)}</td>
                                <td className="right">{formatTokens(item.usage.output)}</td>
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

            {filters.tab === 'events' && (
              <div>
                {!eventsPage || eventsPage.events.length === 0 ? (
                  <div className="panel-empty">当前筛选条件下没有事件明细</div>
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
                        <tbody>
                          {eventsPage.events.map((ev) => (
                            <tr key={ev.event_id}>
                              <td className="nowrap mono">{formatDateTime(ev.effective_ts, true)}</td>
                              <td>{ev.hostname || ev.host_id}</td>
                              <td className="nowrap">{clientLabel(ev.client)}</td>
                              <td>
                                <AccountDisplay
                                  account={
                                    ev.account_id === null
                                      ? null
                                      : {
                                          account_key: ev.account_key,
                                          label: ev.account_label,
                                          provider: ev.provider,
                                          kind: ev.kind,
                                          clients: ev.client ? [ev.client] : undefined,
                                        }
                                  }
                                  metaMap={accountMetaMap}
                                  layout="inline"
                                  extraBadges={
                                    <span className="text-caption">
                                      ({confidenceLabel(ev.account_confidence)})
                                    </span>
                                  }
                                />
                              </td>
                              <td className={ev.model ? 'mono' : undefined}>
                                {formatModelName(ev.model)}
                                {ev.model_inferred ? ' (推断)' : ''}
                              </td>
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
                          <div key={ev.event_id} className="mobile-stack-item">
                            <div className="mobile-stack-head">
                              <span className={`table-primary text-break${ev.model ? ' mono' : ''}`}>
                                {formatModelName(ev.model)}
                              </span>
                              <span className="mono text-strong">{formatUSD(ev.cost_usd, ev.priced)}</span>
                            </div>
                            <div className="text-caption">
                              {formatDateTime(ev.effective_ts, true)} · {ev.hostname || ev.host_id} · {clientLabel(ev.client)}
                            </div>
                            <div className="mobile-kv-grid">
                              <div className="text-break">
                                <AccountDisplay
                                  account={
                                    ev.account_id === null
                                      ? null
                                      : {
                                          account_key: ev.account_key,
                                          label: ev.account_label,
                                          provider: ev.provider,
                                          kind: ev.kind,
                                          clients: ev.client ? [ev.client] : undefined,
                                        }
                                  }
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
          title="暂无用量数据"
          description="前往「安装客户端」在本机运行一行安装命令，客户端将自动上报并补录历史用量。"
          action={
            <Button component={Link} to="/me/install" size="md">
              安装客户端
            </Button>
          }
        />
      )}
    </div>
  );
}
