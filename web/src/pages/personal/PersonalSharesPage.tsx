import React, { useCallback, useEffect, useState } from 'react';
import { Button, Select, Switch } from '@mantine/core';
import { Link } from 'react-router-dom';
import { RefreshCw, Users, X } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type { MePoolMembership, MeShare, PersonalAccount } from '../../api/types';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import { formatDateTime } from '../../utils/format';
import { buildAccountDisplayMap, formatAccountDisplay } from '../../utils/accountLabel';
import { usePersonalOutlet } from './PersonalLayout';

const SHARES_SCHEMA = {
  defaults: {
    pool_id: '',
    active_only: '',
  },
  validate: {
    active_only: (v: string) => (v === 'true' ? 'true' : null),
  },
};

export default function PersonalSharesPage() {
  const { refreshPersonalMeta } = useSession();
  const { refreshTick } = usePersonalOutlet();
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState(
    'tokshare:me:shares:v1',
    SHARES_SCHEMA,
  );

  const [pools, setPools] = useState<MePoolMembership[]>([]);
  const [accounts, setAccounts] = useState<PersonalAccount[]>([]);
  const [shares, setShares] = useState<MeShare[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [notice, setNotice] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);

  // Create share form
  const [sharePoolId, setSharePoolId] = useState('');
  const [shareAccountId, setShareAccountId] = useState('');
  const [shareBusy, setShareBusy] = useState(false);
  const [stoppingShareId, setStoppingShareId] = useState<number | null>(null);

  const fetchData = useCallback(
    async (silent = false) => {
      if (silent) setRefreshing(true);
      else setLoading(true);
      setError(null);
      try {
        const [poolsRes, accRes, sharesRes] = await Promise.all([
          api.getMePools(),
          api.getMeAccounts(),
          api.getMeShares({
            pool_id: filters.pool_id || undefined,
            active_only: filters.active_only === 'true' ? true : undefined,
          }),
        ]);
        const pList = poolsRes.pools || [];
        const aList = accRes.accounts || [];
        setPools(pList);
        setAccounts(aList);
        setShares(sharesRes.shares || []);
        const firstActivePool = pList.find((p) => p.active);
        setSharePoolId((prev) => prev || firstActivePool?.pool_id || '');
        setShareAccountId((prev) => prev || (aList[0] ? String(aList[0].id) : ''));
      } catch (err) {
        setError(err);
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [filters],
  );

  useEffect(() => {
    void fetchData(false);
  }, [fetchData]);

  useEffect(() => {
    if (refreshTick > 0) void fetchData(true);
  }, [refreshTick, fetchData]);

  const handleStartShare = async (e: React.FormEvent) => {
    e.preventDefault();
    setNotice(null);
    const aid = Number.parseInt(shareAccountId, 10);
    if (!sharePoolId || !Number.isFinite(aid) || aid <= 0) {
      setNotice({ kind: 'error', text: '请选择目标拼车池与要共享的账号' });
      return;
    }
    setShareBusy(true);
    try {
      const res = await api.createMeShare(sharePoolId, aid);
      setNotice({
        kind: 'info',
        text: `已开始将账号「${res.account_label}」共享到「${res.pool_name}」（起点：${formatDateTime(res.valid_from)}）`,
      });
      await Promise.all([fetchData(true), refreshPersonalMeta()]);
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '开始共享失败' });
    } finally {
      setShareBusy(false);
    }
  };

  const handleStopShare = async (shareId: number) => {
    setStoppingShareId(shareId);
    setNotice(null);
    try {
      await api.stopMeShare(shareId);
      setNotice({ kind: 'info', text: '已停止共享；此前已共享时段的数据仍保留在拼车池中。' });
      await Promise.all([fetchData(true), refreshPersonalMeta()]);
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '停止共享失败' });
    } finally {
      setStoppingShareId(null);
    }
  };

  const activePools = pools.filter((p) => p.active);
  const accountDisplayMap = buildAccountDisplayMap([
    ...accounts,
    ...shares.map((s) => ({ account_key: s.account_key, label: s.account_label })),
  ]);

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">账号共享</h1>
          <p className="page-subtitle">
            按账号自主开关共享给指定拼车池；登录账号起点自动前移至当前 7d 周期起点，停止共享后历史保留、新数据不再进池。
          </p>
        </div>
        <div className="action-row">
          <Button component={Link} to="/me/pools" variant="default" leftSection={<Users size={15} />}>
            管理拼车池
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

      {notice && (
        <div className={`notice-bar ${notice.kind === 'error' ? 'error' : 'info'}`}>
          <span>{notice.text}</span>
          <button
            type="button"
            onClick={() => setNotice(null)}
            aria-label="关闭提示"
            className="notice-close-btn"
          >
            <X size={16} />
          </button>
        </div>
      )}

      {error ? (
        <ErrorState error={error} onRetry={() => void fetchData(false)} />
      ) : loading ? (
        <PanelSkeleton rows={6} />
      ) : (
        <>
          {/* Start share form */}
          <section className="panel">
            <div className="panel-header">
              <h2 className="panel-title">新增账号共享</h2>
              <span className="text-caption">未勾选的账号及未知账号用量绝不进池</span>
            </div>
            <div className="panel-body">
              {activePools.length === 0 ? (
                <EmptyState
                  title="尚未加入任何拼车池"
                  description="创建或加入拼车池后，即可将指定的 AI 账号共享给车友。"
                  action={
                    <Button component={Link} to="/me/pools" size="md">
                      前往拼车池
                    </Button>
                  }
                />
              ) : accounts.length === 0 ? (
                <div className="text-muted">
                  尚未采集到任何 AI 账号，客户端上报后即可在此勾选共享。
                </div>
              ) : (
                <form onSubmit={handleStartShare} className="form-row">
                  <Select
                    label="目标拼车池"
                    data={activePools.map((p) => ({ value: p.pool_id, label: p.pool_name }))}
                    value={sharePoolId}
                    onChange={(v) => setSharePoolId(v ?? '')}
                    style={{ width: 220, maxWidth: '100%' }}
                    allowDeselect={false}
                  />
                  <Select
                    label="要共享的账号"
                    data={accounts.map((a) => ({
                      value: String(a.id),
                      label: formatAccountDisplay(a.key, accountDisplayMap, a.label),
                    }))}
                    value={shareAccountId}
                    onChange={(v) => setShareAccountId(v ?? '')}
                    style={{ width: 280, maxWidth: '100%' }}
                    allowDeselect={false}
                    searchable
                  />
                  <Button type="submit" loading={shareBusy}>
                    开始共享
                  </Button>
                </form>
              )}
            </div>
          </section>

          {/* Share records filter + table */}
          <div className="filter-bar">
            <Select
              label="按拼车池筛选"
              data={[
                { value: '', label: '全部拼车池' },
                ...pools.map((p) => ({ value: p.pool_id, label: p.pool_name })),
              ]}
              value={filters.pool_id}
              onChange={(v) => setFilters({ pool_id: v ?? '' })}
              style={{ width: 200, maxWidth: '100%' }}
              allowDeselect={false}
            />
            <div style={{ paddingBottom: 6 }}>
              <Switch
                checked={filters.active_only === 'true'}
                onChange={(e) => setFilters({ active_only: e.currentTarget.checked ? 'true' : '' })}
                label="仅看进行中"
              />
            </div>
            {hasActiveFilters && (
              <Button variant="subtle" color="gray" leftSection={<X size={15} />} onClick={clearFilters}>
                清除筛选
              </Button>
            )}
          </div>

          <section className="panel">
            <div className="panel-header">
              <h2 className="panel-title">共享记录（{shares.length}）</h2>
            </div>

            {shares.length === 0 ? (
              <div className="panel-empty">暂无共享记录。</div>
            ) : (
              <>
                <div className="desktop-only-table data-table-wrap">
                  <table className="data-table">
                    <thead>
                      <tr>
                        <th>拼车池</th>
                        <th>账号</th>
                        <th>状态</th>
                        <th>共享起点</th>
                        <th>共享终点</th>
                        <th className="right">操作</th>
                      </tr>
                    </thead>
                    <tbody className="tabular-nums">
                      {shares.map((s) => (
                        <tr key={s.id}>
                          <td>
                            <Link
                              to={`/pools/${encodeURIComponent(s.pool_id)}`}
                              className="table-primary"
                              style={{ textDecoration: 'none' }}
                            >
                              {s.pool_name}
                            </Link>
                          </td>
                          <td className="table-primary">
                            {formatAccountDisplay(s.account_key, accountDisplayMap, s.account_label)}
                          </td>
                          <td>
                            <span className={`status-pill ${s.active ? 'online' : 'neutral'}`}>
                              {s.active ? '共享中' : '已停止'}
                            </span>
                          </td>
                          <td className="nowrap">
                            <div>{formatDateTime(s.valid_from)}</div>
                            {!s.start_resolved && (
                              <div className="table-meta text-warn">待收到 7d 观测后前移起点</div>
                            )}
                          </td>
                          <td className="nowrap">
                            {s.valid_to ? formatDateTime(s.valid_to) : '持续中'}
                          </td>
                          <td className="right">
                            {s.active && (
                              <Button
                                variant="subtle"
                                color="red"
                                loading={stoppingShareId === s.id}
                                onClick={() => void handleStopShare(s.id)}
                              >
                                停止共享
                              </Button>
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>

                <div className="mobile-only-cards" style={{ padding: 12 }}>
                  <div className="mobile-stack-list tabular-nums">
                    {shares.map((s) => (
                      <div key={s.id} className="mobile-stack-item">
                        <div className="mobile-stack-head">
                          <span className="table-primary text-break">
                            {formatAccountDisplay(s.account_key, accountDisplayMap, s.account_label)}
                          </span>
                          <span className={`status-pill ${s.active ? 'online' : 'neutral'}`}>
                            {s.active ? '共享中' : '已停止'}
                          </span>
                        </div>
                        <div className="text-secondary">池：{s.pool_name}</div>
                        <div className="text-caption">
                          {formatDateTime(s.valid_from)} ~ {s.valid_to ? formatDateTime(s.valid_to) : '持续中'}
                        </div>
                        {!s.start_resolved && (
                          <div className="text-caption text-warn">待收到 7d 观测后前移起点</div>
                        )}
                        {s.active && (
                          <div>
                            <Button
                              variant="subtle"
                              color="red"
                              loading={stoppingShareId === s.id}
                              onClick={() => void handleStopShare(s.id)}
                            >
                              停止共享
                            </Button>
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                </div>
              </>
            )}
          </section>
        </>
      )}
    </div>
  );
}
