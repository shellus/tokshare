import React, { useCallback, useEffect, useState } from 'react';
import { Button, Modal, Select, Switch, TextInput } from '@mantine/core';
import { Link } from 'react-router-dom';
import { ArrowRight, RefreshCw, X } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type { MePoolMembership, MeShare, PersonalAccount } from '../../api/types';
import { ErrorState, PanelSkeleton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import { formatDateTime } from '../../utils/format';
import {
  buildAccountDisplayMap,
  formatAccountDisplay,
} from '../../utils/accountLabel';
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

  // Join pool form
  const [joinPoolKey, setJoinPoolKey] = useState('');
  const [joinNickname, setJoinNickname] = useState('');
  const [joinBusy, setJoinBusy] = useState(false);
  const [notice, setNotice] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);

  // Create share form
  const [sharePoolId, setSharePoolId] = useState('');
  const [shareAccountId, setShareAccountId] = useState('');
  const [shareBusy, setShareBusy] = useState(false);

  // Stop / leave confirm
  const [leaveTarget, setLeaveTarget] = useState<MePoolMembership | null>(null);
  const [leaveBusy, setLeaveBusy] = useState(false);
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

  const handleJoinPool = async (e: React.FormEvent) => {
    e.preventDefault();
    setNotice(null);
    if (!joinPoolKey.trim() || !joinNickname.trim()) {
      setNotice({ kind: 'error', text: '请填写拼车 KEY 与池内昵称' });
      return;
    }
    setJoinBusy(true);
    try {
      const res = await api.joinPool(joinPoolKey.trim(), joinNickname.trim());
      setJoinPoolKey('');
      setJoinNickname('');
      setNotice({ kind: 'info', text: `已加入拼车池「${res.pool_name}」，下一步请在下方选择要共享的账号。` });
      await Promise.all([fetchData(true), refreshPersonalMeta()]);
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '加入拼车池失败' });
    } finally {
      setJoinBusy(false);
    }
  };

  const handleLeavePool = async () => {
    if (!leaveTarget) return;
    setLeaveBusy(true);
    setNotice(null);
    try {
      await api.leavePool(leaveTarget.pool_id);
      setNotice({ kind: 'info', text: `已退出拼车池「${leaveTarget.pool_name}」，所有进行中的共享已停止，历史共享记录保留。` });
      setLeaveTarget(null);
      await Promise.all([fetchData(true), refreshPersonalMeta()]);
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '退出拼车池失败' });
    } finally {
      setLeaveBusy(false);
    }
  };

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
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">拼车池与账号共享</h1>
          <p className="page-subtitle">
            在网页自助加入/退出池并按账号开关共享，无需改动各机器的客户端配置。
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

      {notice && (
        <div className={`notice-bar ${notice.kind === 'error' ? 'error' : 'info'}`}>
          <span>{notice.text}</span>
          <button
            type="button"
            onClick={() => setNotice(null)}
            aria-label="关闭提示"
            style={{ background: 'none', border: 'none', cursor: 'pointer', color: 'inherit' }}
          >
            <X size={14} />
          </button>
        </div>
      )}

      {error ? (
        <ErrorState error={error} onRetry={() => void fetchData(false)} />
      ) : loading ? (
        <PanelSkeleton rows={6} />
      ) : (
        <>
          {/* Joined pools + Join form */}
          <section className="panel">
            <div className="panel-header">
              <span style={{ fontWeight: 600, fontSize: 14 }}>已加入的拼车池（{activePools.length} 个活跃）</span>
            </div>
            <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
              <form
                onSubmit={handleJoinPool}
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  gap: 10,
                  alignItems: 'flex-end',
                }}
              >
                <TextInput
                  label="加入拼车池（输入拼车 KEY）"
                  placeholder="XXXX-XXXX-XXXX"
                  value={joinPoolKey}
                  onChange={(e) => setJoinPoolKey(e.currentTarget.value)}
                  style={{ width: 200 }}
                  styles={{ input: { fontFamily: 'var(--font-mono)', textTransform: 'uppercase' } }}
                />
                <TextInput
                  label="我在池内的昵称（池内唯一）"
                  placeholder="例如：Alice"
                  value={joinNickname}
                  onChange={(e) => setJoinNickname(e.currentTarget.value)}
                  maxLength={64}
                  style={{ width: 180 }}
                />
                <Button type="submit" loading={joinBusy}>
                  加入拼车池
                </Button>
              </form>

              {pools.length === 0 ? (
                <div style={{ fontSize: 13, color: 'var(--text-muted)' }}>
                  尚未加入任何拼车池。如需自用，保持当前状态即可。
                </div>
              ) : (
                <>
                  <div
                    className="data-table-wrap desktop-only-table"
                    style={{ border: '1px solid var(--border-subtle)', borderRadius: 5 }}
                  >
                    <table className="data-table">
                      <thead>
                        <tr>
                          <th>拼车池</th>
                          <th>我的昵称</th>
                          <th>状态</th>
                          <th className="right">共享中账号</th>
                          <th>加入 / 退出时间</th>
                          <th className="right">操作</th>
                        </tr>
                      </thead>
                      <tbody className="tabular-nums">
                        {pools.map((p) => (
                          <tr key={p.pool_id}>
                            <td style={{ fontWeight: 600 }}>{p.pool_name}</td>
                            <td>{p.nickname}</td>
                            <td>
                              <span className={`status-pill ${p.active ? 'online' : 'neutral'}`}>
                                {p.active ? '活跃成员' : '已退出'}
                              </span>
                            </td>
                            <td className="right">{p.active_share_count}</td>
                            <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                              <div>入：{formatDateTime(p.joined_at)}</div>
                              {p.left_at && (
                                <div style={{ color: 'var(--text-muted)' }}>退：{formatDateTime(p.left_at)}</div>
                              )}
                            </td>
                            <td className="right" style={{ whiteSpace: 'nowrap' }}>
                              <div style={{ display: 'inline-flex', gap: 6 }}>
                                {p.active && (
                                  <>
                                    <Button
                                      component={Link}
                                      to={`/pool/${encodeURIComponent(p.pool_id)}`}
                                      size="xs"
                                      variant="default"
                                      rightSection={<ArrowRight size={12} />}
                                    >
                                      进入池
                                    </Button>
                                    <Button
                                      size="xs"
                                      variant="subtle"
                                      color="red"
                                      onClick={() => setLeaveTarget(p)}
                                    >
                                      退出
                                    </Button>
                                  </>
                                )}
                              </div>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                  <div
                    className="mobile-only-cards mobile-stack-list tabular-nums"
                    style={{ border: '1px solid var(--border-subtle)', borderRadius: 5 }}
                  >
                    {pools.map((p) => (
                      <div key={p.pool_id} className="mobile-stack-item">
                        <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, alignItems: 'center' }}>
                          <strong style={{ fontSize: 13.5 }}>{p.pool_name}</strong>
                          <span className={`status-pill ${p.active ? 'online' : 'neutral'}`}>
                            {p.active ? '活跃成员' : '已退出'}
                          </span>
                        </div>
                        <div className="mobile-kv-grid">
                          <div>昵称：{p.nickname}</div>
                          <div>共享中：{p.active_share_count} 个账号</div>
                        </div>
                        <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                          加入：{formatDateTime(p.joined_at)}
                          {p.left_at ? ` · 退出：${formatDateTime(p.left_at)}` : ''}
                        </div>
                        {p.active && (
                          <div style={{ display: 'flex', gap: 8, marginTop: 4 }}>
                            <Button
                              component={Link}
                              to={`/pool/${encodeURIComponent(p.pool_id)}`}
                              size="xs"
                              variant="default"
                              rightSection={<ArrowRight size={12} />}
                            >
                              进入池
                            </Button>
                            <Button
                              size="xs"
                              variant="subtle"
                              color="red"
                              onClick={() => setLeaveTarget(p)}
                            >
                              退出
                            </Button>
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                </>
              )}
            </div>
          </section>

          {/* Start Share & History */}
          <section className="panel">
            <div className="panel-header">
              <span style={{ fontWeight: 600, fontSize: 14 }}>账号共享控制与记录</span>
              <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                登录账号起点自动前移至当前 7d 周期起点；停止共享后历史保留，新数据不再进池
              </span>
            </div>

            <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
              {activePools.length > 0 && accounts.length > 0 ? (
                <form
                  onSubmit={handleStartShare}
                  style={{ display: 'flex', flexWrap: 'wrap', gap: 10, alignItems: 'flex-end' }}
                >
                  <Select
                    label="目标拼车池"
                    data={activePools.map((p) => ({ value: p.pool_id, label: p.pool_name }))}
                    value={sharePoolId}
                    onChange={(v) => setSharePoolId(v ?? '')}
                    style={{ width: 200 }}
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
                    style={{ width: 260 }}
                    allowDeselect={false}
                    searchable
                  />
                  <Button type="submit" loading={shareBusy}>
                    开始共享
                  </Button>
                </form>
              ) : (
                <div style={{ fontSize: 13, color: 'var(--text-muted)' }}>
                  {activePools.length === 0
                    ? '先加入至少一个拼车池后，才能共享账号。'
                    : '尚未采集到任何账号，客户端上报后即可在此勾选共享。'}
                </div>
              )}

              {/* Share records filter */}
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 10, alignItems: 'center', paddingTop: 6, borderTop: '1px solid var(--border-subtle)' }}>
                <Select
                  placeholder="按拼车池筛选"
                  data={[
                    { value: '', label: '全部拼车池' },
                    ...pools.map((p) => ({ value: p.pool_id, label: p.pool_name })),
                  ]}
                  value={filters.pool_id}
                  onChange={(v) => setFilters({ pool_id: v ?? '' })}
                  style={{ width: 180 }}
                  allowDeselect={false}
                />
                <Switch
                  size="xs"
                  checked={filters.active_only === 'true'}
                  onChange={(e) => setFilters({ active_only: e.currentTarget.checked ? 'true' : '' })}
                  label="仅看进行中"
                />
                {hasActiveFilters && (
                  <Button size="xs" variant="subtle" color="gray" onClick={clearFilters}>
                    清除筛选
                  </Button>
                )}
              </div>

              {shares.length === 0 ? (
                <div style={{ fontSize: 13, color: 'var(--text-muted)' }}>暂无共享记录。</div>
              ) : (
                <>
                  <div
                    className="data-table-wrap desktop-only-table"
                    style={{ border: '1px solid var(--border-subtle)', borderRadius: 5 }}
                  >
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
                            <td style={{ fontWeight: 500 }}>{s.pool_name}</td>
                            <td>
                              <div style={{ fontWeight: 500 }}>
                                {formatAccountDisplay(s.account_key, accountDisplayMap, s.account_label)}
                              </div>
                            </td>
                            <td>
                              <span className={`status-pill ${s.active ? 'online' : 'neutral'}`}>
                                {s.active ? '共享中' : '已停止'}
                              </span>
                            </td>
                            <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                              <div>{formatDateTime(s.valid_from)}</div>
                              {!s.start_resolved && (
                                <div style={{ fontSize: 11, color: 'var(--status-delayed)' }}>
                                  待收到 7d 观测后前移起点
                                </div>
                              )}
                            </td>
                            <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                              {s.valid_to ? formatDateTime(s.valid_to) : '持续中'}
                            </td>
                            <td className="right">
                              {s.active && (
                                <Button
                                  size="xs"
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
                  <div
                    className="mobile-only-cards mobile-stack-list tabular-nums"
                    style={{ border: '1px solid var(--border-subtle)', borderRadius: 5 }}
                  >
                    {shares.map((s) => (
                      <div key={s.id} className="mobile-stack-item">
                        <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, alignItems: 'center' }}>
                          <strong style={{ fontSize: 13, wordBreak: 'break-all' }}>
                            {formatAccountDisplay(s.account_key, accountDisplayMap, s.account_label)}
                          </strong>
                          <span className={`status-pill ${s.active ? 'online' : 'neutral'}`} style={{ flexShrink: 0 }}>
                            {s.active ? '共享中' : '已停止'}
                          </span>
                        </div>
                        <div style={{ fontSize: 12, color: 'var(--text-secondary)' }}>池：{s.pool_name}</div>
                        <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                          {formatDateTime(s.valid_from)} ~ {s.valid_to ? formatDateTime(s.valid_to) : '持续中'}
                        </div>
                        {!s.start_resolved && (
                          <div style={{ fontSize: 11, color: 'var(--status-delayed)' }}>
                            待收到 7d 观测后前移起点
                          </div>
                        )}
                        {s.active && (
                          <div>
                            <Button
                              size="xs"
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
                </>
              )}
            </div>
          </section>
        </>
      )}

      {/* Leave Pool Modal */}
      <Modal
        opened={!!leaveTarget}
        onClose={() => setLeaveTarget(null)}
        title="确认退出拼车池"
        size="sm"
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12, fontSize: 13 }}>
          <div>
            确定退出拼车池 <strong>{leaveTarget?.pool_name}</strong>？退出后你的全部进行中共享将立即停止，新用量不再进入该池；此前已共享时段的历史数据保留在池中。
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <Button variant="default" onClick={() => setLeaveTarget(null)}>
              取消
            </Button>
            <Button color="red" loading={leaveBusy} onClick={handleLeavePool}>
              确认退出
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  );
}
