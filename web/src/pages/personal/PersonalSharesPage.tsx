import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Select, Switch } from '@mantine/core';
import { Link } from 'react-router-dom';
import { AlertTriangle, RefreshCw, Users, X } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type { MePoolMembership, MeShare, PersonalAccount } from '../../api/types';
import { AccountDisplay, AccountSelectOption } from '../../components/AccountDisplay';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import {
  formatDateTime,
  formatInt,
  formatRelativeTime,
  formatTokens,
  formatUsageCost,
  providerLabel,
} from '../../utils/format';
import {
  buildAccountMetaMap,
  formatAccountDisplay,
  getAccountShareWarning,
} from '../../utils/accountLabel';
import { quotaPoolLabel } from '../../utils/quotaPool';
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

  const activePools = useMemo(() => pools.filter((p) => p.active), [pools]);

  const accountMetaMap = useMemo(
    () => buildAccountMetaMap([...accounts, ...shares]),
    [accounts, shares],
  );

  const accountById = useMemo(() => {
    const map: Record<string, PersonalAccount> = {};
    for (const a of accounts) {
      map[String(a.id)] = a;
    }
    return map;
  }, [accounts]);

  const selectedPool = activePools.find((p) => p.pool_id === sharePoolId) ?? null;

  const eligibleAccounts = useMemo(() => {
    const poolProvider = selectedPool?.provider || '';
    return accounts.filter((a) => {
      if (a.kind !== 'login') return false;
      if (poolProvider && a.provider !== poolProvider) return false;
      return true;
    });
  }, [accounts, selectedPool]);

  useEffect(() => {
    setShareAccountId((prev) => {
      if (prev && eligibleAccounts.some((a) => String(a.id) === prev)) {
        return prev;
      }
      return eligibleAccounts[0] ? String(eligibleAccounts[0].id) : '';
    });
  }, [eligibleAccounts]);

  const selectedAccount = shareAccountId ? accountById[shareAccountId] ?? null : null;

  const isAlreadySharedToSelectedPool = useMemo(() => {
    if (!selectedAccount || !sharePoolId) return false;
    return selectedAccount.active_shares.some((s) => s.pool_id === sharePoolId);
  }, [selectedAccount, sharePoolId]);

  const sharedToOtherPool = useMemo(() => {
    if (!selectedAccount || !sharePoolId) return null;
    return selectedAccount.active_shares.find((s) => s.pool_id !== sharePoolId) ?? null;
  }, [selectedAccount, sharePoolId]);

  const shareWarning = useMemo(
    () => getAccountShareWarning(selectedAccount),
    [selectedAccount],
  );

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
      const displayLabel = formatAccountDisplay(res, accountMetaMap);
      setNotice({
        kind: 'info',
        text: `已开始将账号「${displayLabel}」共享到「${res.pool_name}」（起点：${formatDateTime(res.valid_from)}）`,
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

  const selectedCost = formatUsageCost(selectedAccount?.recent_usage);
  const selectedPools = selectedAccount?.quota_pools || [];

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">账号共享</h1>
          <p className="page-subtitle">
            按账号自主开关共享给指定拼车池；仅接受与拼车池同厂商的登录账号，一个账号同一时间最多共享给一个拼车池。起点自动前移至当前 7 天周期起点，停止共享后历史保留。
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
            <div className="panel-body-stack">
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
                <form onSubmit={handleStartShare} className="form-stack">
                  <div className="form-row">
                    <Select
                      label="目标拼车池"
                      data={activePools.map((p) => ({
                        value: p.pool_id,
                        label: p.provider
                          ? `${p.pool_name}（${providerLabel(p.provider)}）`
                          : p.pool_name,
                      }))}
                      value={sharePoolId}
                      onChange={(v) => setSharePoolId(v ?? '')}
                      style={{ width: 240, maxWidth: '100%' }}
                      allowDeselect={false}
                    />
                    <Select
                      label="要共享的登录账号"
                      placeholder={
                        selectedPool?.provider
                          ? `暂无可用的 ${providerLabel(selectedPool.provider)} 登录账号`
                          : '暂无可用登录账号'
                      }
                      data={eligibleAccounts.map((a) => ({
                        value: String(a.id),
                        label: formatAccountDisplay(a, accountMetaMap),
                      }))}
                      value={shareAccountId || null}
                      onChange={(v) => setShareAccountId(v ?? '')}
                      style={{ flex: 1, minWidth: 260, maxWidth: '100%' }}
                      allowDeselect={false}
                      disabled={eligibleAccounts.length === 0}
                      searchable
                      renderOption={({ option }) => {
                        const acc = accountById[option.value];
                        if (!acc) return option.label;
                        const already = Boolean(
                          sharePoolId && acc.active_shares.some((s) => s.pool_id === sharePoolId),
                        );
                        return (
                          <AccountSelectOption
                            account={acc}
                            metaMap={accountMetaMap}
                            showShareDetails
                            alreadySharedToPool={already}
                          />
                        );
                      }}
                    />
                    <Button
                      type="submit"
                      loading={shareBusy}
                      disabled={
                        !selectedAccount ||
                        isAlreadySharedToSelectedPool ||
                        Boolean(sharedToOtherPool)
                      }
                    >
                      {isAlreadySharedToSelectedPool
                        ? '已共享到此池'
                        : sharedToOtherPool
                          ? '已共享到其他池'
                          : '开始共享'}
                    </Button>
                  </div>

                  {eligibleAccounts.length === 0 && selectedPool && (
                    <div className="notice-bar warn">
                      当前没有可共享给「{selectedPool.pool_name}」的{' '}
                      {selectedPool.provider ? providerLabel(selectedPool.provider) : ''} 登录账号（API KEY 账号和其他厂商账号不能共享进此拼车池）。
                    </div>
                  )}

                  {sharedToOtherPool && (
                    <div className="notice-bar warn">
                      该账号当前已共享给「{sharedToOtherPool.pool_name}」。一个账号同一时间最多共享给一个拼车池，请先停止原共享后再共享到新池。
                    </div>
                  )}

                  {selectedAccount && (
                    <div
                      className={`share-account-preview${shareWarning ? ' is-warn' : ''}`}
                      data-testid="share-account-preview"
                    >
                      <div className="setting-row">
                        <AccountDisplay
                          account={selectedAccount}
                          metaMap={accountMetaMap}
                          layout="stacked"
                          showPlanTier
                        />
                        {isAlreadySharedToSelectedPool && selectedPool && (
                          <span className="status-pill online">
                            已共享到「{selectedPool.pool_name}」
                          </span>
                        )}
                      </div>

                      <div className="share-account-meta-grid tabular-nums">
                        <div className="share-meta-item">
                          <span className="share-meta-label">最近 7 天用量</span>
                          <span className="share-meta-value mono">
                            {selectedAccount.recent_usage && selectedAccount.recent_usage.events > 0 ? (
                              <>
                                {formatTokens(selectedAccount.recent_usage.total_tokens)} Token ·{' '}
                                {selectedCost.text}
                                <span className="text-caption" style={{ marginLeft: 6 }}>
                                  ({formatInt(selectedAccount.recent_usage.events)} 条)
                                </span>
                              </>
                            ) : (
                              <span className="text-muted">近 7 天暂无用量</span>
                            )}
                          </span>
                          {selectedCost.note && (
                            <span className="text-caption">{selectedCost.note}</span>
                          )}
                        </div>

                        <div className="share-meta-item">
                          <span className="share-meta-label">最近使用时间</span>
                          <span className="share-meta-value">
                            {selectedAccount.last_used_at && selectedAccount.last_used_at > 0 ? (
                              <>
                                {formatRelativeTime(selectedAccount.last_used_at)}
                                <span className="text-caption mono" style={{ marginLeft: 6 }}>
                                  {formatDateTime(selectedAccount.last_used_at)}
                                </span>
                              </>
                            ) : (
                              <span className="text-muted">
                                暂无使用记录
                                {selectedAccount.last_seen > 0
                                  ? `（最近发现 ${formatRelativeTime(selectedAccount.last_seen)}）`
                                  : ''}
                              </span>
                            )}
                          </span>
                        </div>

                        <div className="share-meta-item">
                          <span className="share-meta-label">对应额度池</span>
                          <div className="account-badges-row">
                            {selectedPools.length > 0 ? (
                              selectedPools.map((pool) => (
                                <span key={pool} className="account-chip pool" title={pool}>
                                  {quotaPoolLabel(pool)}
                                </span>
                              ))
                            ) : (
                              <span className="account-chip pool-none">
                                {selectedAccount.kind === 'api'
                                  ? '无官方额度池'
                                  : '暂未采集到额度池'}
                              </span>
                            )}
                          </div>
                        </div>
                      </div>

                      {shareWarning && (
                        <div
                          className="share-warn-banner"
                          role="alert"
                          data-testid="share-account-warning"
                        >
                          <AlertTriangle size={18} className="share-warn-icon" />
                          <div>
                            <div className="text-strong">{shareWarning.title}</div>
                            <div className="text-secondary" style={{ marginTop: 2 }}>
                              {shareWarning.message}
                            </div>
                          </div>
                        </div>
                      )}
                    </div>
                  )}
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
                          <td className="nowrap">
                            <Link
                              to={`/pools/${encodeURIComponent(s.pool_id)}`}
                              className="table-primary"
                              style={{ textDecoration: 'none' }}
                            >
                              {s.pool_name}
                            </Link>
                          </td>
                          <td>
                            <AccountDisplay
                              account={s}
                              metaMap={accountMetaMap}
                              showQuotaPools
                            />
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
                          <span className="text-secondary">池：{s.pool_name}</span>
                          <span className={`status-pill ${s.active ? 'online' : 'neutral'}`}>
                            {s.active ? '共享中' : '已停止'}
                          </span>
                        </div>
                        <AccountDisplay
                          account={s}
                          metaMap={accountMetaMap}
                          showQuotaPools
                        />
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
