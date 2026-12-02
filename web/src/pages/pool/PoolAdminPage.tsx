import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Button,
  Checkbox,
  Modal,
  MultiSelect,
  TextInput,
} from '@mantine/core';
import { Link, useNavigate } from 'react-router-dom';
import { RefreshCw, X } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type {
  PoolAccount,
  PoolMember,
  QuotaGroup,
  RotateKeyResponse,
} from '../../api/types';
import { AccountDisplay, AccountSelectOption, ProviderBadge } from '../../components/AccountDisplay';
import { CopyButton, EmptyState, PanelSkeleton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import { buildAccountMetaMap, formatAccountDisplay } from '../../utils/accountLabel';
import { formatDateTime } from '../../utils/format';
import { usePoolOutlet } from './PoolLayout';

export default function PoolAdminPage() {
  const { poolId, poolInfo, accountMetaMap: poolMetaMap, triggerRefresh } = usePoolOutlet();
  const { session, refreshPersonalMeta } = useSession();
  const navigate = useNavigate();

  const [members, setMembers] = useState<PoolMember[]>([]);
  const [accounts, setAccounts] = useState<PoolAccount[]>([]);
  const [groups, setGroups] = useState<QuotaGroup[]>([]);
  const [loading, setLoading] = useState(true);
  const [notice, setNotice] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);

  // Rename
  const [poolName, setPoolName] = useState(poolInfo.name);
  const [renameBusy, setRenameBusy] = useState(false);

  // Merge quota group
  const [groupName, setGroupName] = useState('');
  const [selectedKeys, setSelectedKeys] = useState<string[]>([]);
  const [mergeEffectiveMode, setMergeEffectiveMode] = useState<'all' | 'custom'>('all');
  const [mergeEffectiveAt, setMergeEffectiveAt] = useState('');
  const [mergeBusy, setMergeBusy] = useState(false);

  // Split
  const [splitBusyKey, setSplitBusyKey] = useState<string | null>(null);

  // Remove member
  const [removeTarget, setRemoveTarget] = useState<PoolMember | null>(null);
  const [removeBusy, setRemoveBusy] = useState(false);

  // Rotate pool KEY
  const [rotateConfirmOpen, setRotateConfirmOpen] = useState(false);
  const [rotateBusy, setRotateBusy] = useState(false);
  const [rotatedKey, setRotatedKey] = useState<RotateKeyResponse | null>(null);

  // Destroy
  const [destroyOpen, setDestroyOpen] = useState(false);
  const [destroyText, setDestroyText] = useState('');
  const [destroyBusy, setDestroyBusy] = useState(false);

  useEffect(() => {
    setPoolName(poolInfo.name);
  }, [poolInfo.name]);

  const loadData = useCallback(async () => {
    if (!poolInfo.is_owner) {
      setLoading(false);
      return;
    }
    setLoading(true);
    try {
      const [memRes, accRes, grpRes] = await Promise.all([
        api.getPoolMembers(poolId),
        api.getPoolAccounts(poolId),
        api.getPoolQuotaGroups(poolId),
      ]);
      setMembers(memRes.members || []);
      setAccounts(accRes.accounts || []);
      setGroups(grpRes.quota_groups || []);
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '加载池管理数据失败' });
    } finally {
      setLoading(false);
    }
  }, [poolId, poolInfo.is_owner]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const accountMetaMap = useMemo(
    () => ({ ...poolMetaMap, ...buildAccountMetaMap(accounts) }),
    [poolMetaMap, accounts],
  );
  const loginAccounts = useMemo(() => accounts.filter((a) => a.kind === 'login'), [accounts]);
  const loginAccountByKey = useMemo(() => {
    const map: Record<string, PoolAccount> = {};
    for (const a of loginAccounts) map[a.account_key] = a;
    return map;
  }, [loginAccounts]);

  if (!poolInfo.is_owner) {
    return (
      <EmptyState
        title="仅拼车池所有者可管理此池"
        description="拼车池不再使用管理码，改名、额度组合并拆分、移出成员、轮换拼车 KEY 与销毁池均由本池所有者直接操作。"
        action={
          <Button component={Link} to={`/pools/${encodeURIComponent(poolId)}`} size="md">
            返回拼车池概览
          </Button>
        }
      />
    );
  }

  const handleRename = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!poolName.trim()) {
      setNotice({ kind: 'error', text: '池名称不能为空' });
      return;
    }
    setRenameBusy(true);
    setNotice(null);
    try {
      await api.renamePool(poolId, poolName.trim());
      triggerRefresh();
      setNotice({ kind: 'info', text: '拼车池名称已更新。' });
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '更新池名称失败' });
    } finally {
      setRenameBusy(false);
    }
  };

  const handleMerge = async (e: React.FormEvent) => {
    e.preventDefault();
    setNotice(null);
    if (!groupName.trim()) {
      setNotice({ kind: 'error', text: '请填写额度组名称' });
      return;
    }
    if (selectedKeys.length < 2) {
      setNotice({ kind: 'error', text: '合并额度组至少选择 2 个同提供方的登录账号' });
      return;
    }
    let effectiveAt = 0;
    if (mergeEffectiveMode === 'custom') {
      const ts = new Date(mergeEffectiveAt).getTime();
      if (!Number.isFinite(ts) || ts <= 0) {
        setNotice({ kind: 'error', text: '请选择有效的生效时间' });
        return;
      }
      effectiveAt = ts;
    }
    setMergeBusy(true);
    try {
      await api.mergeQuotaGroup(poolId, {
        name: groupName.trim(),
        account_keys: selectedKeys,
        effective_at: effectiveAt,
      });
      setGroupName('');
      setSelectedKeys([]);
      setNotice({ kind: 'info', text: '额度组已合并，受影响周期将按新额度组统计。' });
      await loadData();
      triggerRefresh();
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '合并额度组失败' });
    } finally {
      setMergeBusy(false);
    }
  };

  const handleSplit = async (groupId: string, accountKey: string) => {
    setSplitBusyKey(`${groupId}:${accountKey}`);
    setNotice(null);
    try {
      await api.splitQuotaGroup(poolId, groupId, { account_key: accountKey });
      setNotice({ kind: 'info', text: '已从当前时刻起拆分该账号，历史归属保持不变。' });
      await loadData();
      triggerRefresh();
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '拆分额度组失败' });
    } finally {
      setSplitBusyKey(null);
    }
  };

  const handleRemoveMember = async () => {
    if (!removeTarget) return;
    setRemoveBusy(true);
    setNotice(null);
    try {
      await api.removePoolMember(poolId, removeTarget.user_id);
      setNotice({ kind: 'info', text: `已移出成员「${removeTarget.nickname}」，其历史共享数据保留。` });
      setRemoveTarget(null);
      await loadData();
      triggerRefresh();
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '移出成员失败' });
    } finally {
      setRemoveBusy(false);
    }
  };

  const handleRotatePoolKey = async () => {
    setRotateBusy(true);
    setNotice(null);
    try {
      const res = await api.rotatePoolKey(poolId);
      setRotatedKey(res);
      setRotateConfirmOpen(false);
      triggerRefresh();
      setNotice({ kind: 'info', text: '新拼车 KEY 已生效，旧邀请链接与旧拼车 KEY 已作废；已加入成员不受影响。' });
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '轮换拼车 KEY 失败' });
    } finally {
      setRotateBusy(false);
    }
  };

  const handleDestroy = async () => {
    setDestroyBusy(true);
    setNotice(null);
    try {
      await api.destroyPool(poolId);
      await refreshPersonalMeta();
      navigate('/me/pools', { replace: true });
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '销毁拼车池失败' });
      setDestroyBusy(false);
    }
  };

  const customGroups = groups.filter((g) => !g.is_default);
  const activeMembers = members.filter((m) => m.active);
  const ownerUserId = poolInfo.owner_user_id || session?.user?.id;

  return (
    <div className="page-stack-narrow">
      <div className="page-header">
        <div>
          <h1 className="page-title">{poolInfo.name} · 池管理</h1>
          <p className="page-subtitle">
            你是本池所有者，可直接重命名、合并/拆分额度组、移出成员、轮换邀请 KEY 或销毁本池。
          </p>
        </div>
        <span className="status-pill accent">所有者权限</span>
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

      {loading ? (
        <PanelSkeleton rows={6} />
      ) : (
        <>
          {/* Rotated pool KEY quick copy banner */}
          {rotatedKey && (
            <section className="panel panel-warn">
              <div className="panel-header panel-header-warn">
                <h2 className="panel-title">新拼车 KEY 已生效</h2>
                <Button variant="default" onClick={() => setRotatedKey(null)}>
                  关闭
                </Button>
              </div>
              <div className="panel-body-stack">
                <div className="action-row">
                  <code className="key-display">{rotatedKey.key_formatted}</code>
                  <CopyButton value={rotatedKey.key_formatted} label="复制新拼车 KEY" />
                  <CopyButton
                    value={`${window.location.origin}/join/${encodeURIComponent(rotatedKey.key_formatted)}`}
                    label="复制新邀请链接"
                  />
                </div>
                <div className="text-secondary">
                  旧拼车 KEY 及旧邀请链接已失效；已加入池的成员与历史共享数据不受影响。
                </div>
              </div>
            </section>
          )}

          {/* 1. Rename Pool */}
          <section className="panel">
            <div className="panel-header">
              <h2 className="panel-title">重命名拼车池</h2>
            </div>
            <form className="panel-body form-row" onSubmit={handleRename}>
              <TextInput
                label="拼车池名称（1～64 字符）"
                value={poolName}
                onChange={(e) => setPoolName(e.currentTarget.value)}
                maxLength={64}
                style={{ flex: 1, minWidth: 220 }}
              />
              <Button type="submit" loading={renameBusy}>
                保存名称
              </Button>
            </form>
          </section>

          {/* 2. Merge & Split Quota Groups */}
          <section className="panel">
            <div className="panel-header">
              <h2 className="panel-title">额度组合并与拆分</h2>
              <span className="text-caption">
                仅支持合并同提供方的登录账号（如 Google 家庭组）；合并默认对全部历史生效，拆分默认从当前时刻生效
              </span>
            </div>
            <div className="panel-body-stack">
              <form onSubmit={handleMerge} className="form-stack">
                <div className="form-grid">
                  <TextInput
                    label="新额度组名称"
                    placeholder="例如：Google 家庭组"
                    value={groupName}
                    onChange={(e) => setGroupName(e.currentTarget.value)}
                    maxLength={64}
                  />
                  <MultiSelect
                    label="选择要合并的登录账号（至少 2 个，同提供方）"
                    placeholder="选择账号"
                    data={loginAccounts.map((a) => ({
                      value: a.account_key,
                      label: formatAccountDisplay(a, accountMetaMap),
                    }))}
                    value={selectedKeys}
                    onChange={setSelectedKeys}
                    searchable
                    renderOption={({ option }) => {
                      const acc = loginAccountByKey[option.value];
                      return acc ? (
                        <AccountSelectOption account={acc} metaMap={accountMetaMap} />
                      ) : (
                        option.label
                      );
                    }}
                  />
                </div>
                <div className="form-row">
                  <div style={{ paddingBottom: 6 }}>
                    <Checkbox
                      checked={mergeEffectiveMode === 'all'}
                      onChange={(e) => setMergeEffectiveMode(e.currentTarget.checked ? 'all' : 'custom')}
                      label="对全部历史生效（默认）"
                    />
                  </div>
                  {mergeEffectiveMode === 'custom' && (
                    <TextInput
                      label="生效时间（本地）"
                      type="datetime-local"
                      value={mergeEffectiveAt}
                      onChange={(e) => setMergeEffectiveAt(e.currentTarget.value)}
                    />
                  )}
                  <Button type="submit" loading={mergeBusy}>
                    合并为额度组
                  </Button>
                </div>
              </form>

              {customGroups.length > 0 && (
                <div>
                  <div className="section-label">已合并的额度组（{customGroups.length}）</div>
                  <div className="desktop-only-table data-table-wrap data-table-framed">
                    <table className="data-table">
                      <thead>
                        <tr>
                          <th>额度组</th>
                          <th>成员账号</th>
                          <th>生效时段</th>
                          <th className="right">操作</th>
                        </tr>
                      </thead>
                      <tbody className="tabular-nums">
                        {customGroups.flatMap((g) =>
                          g.accounts.map((a, idx) => {
                            const activeAcc = a.valid_to === null;
                            const busyKey = `${g.id}:${a.account_key}`;
                            return (
                              <tr key={`${g.id}:${a.account_key}:${idx}`}>
                                <td>
                                  <div className="action-row">
                                    <ProviderBadge provider={g.provider} />
                                    <span className="table-primary">{g.name}</span>
                                  </div>
                                </td>
                                <td>
                                  <AccountDisplay account={a} metaMap={accountMetaMap} />
                                </td>
                                <td className="nowrap mono text-caption">
                                  {a.valid_from > 0 ? formatDateTime(a.valid_from) : '全部历史'} ~{' '}
                                  {a.valid_to ? formatDateTime(a.valid_to) : '至今'}
                                </td>
                                <td className="right">
                                  {activeAcc ? (
                                    <Button
                                      variant="subtle"
                                      color="red"
                                      loading={splitBusyKey === busyKey}
                                      onClick={() => void handleSplit(g.id, a.account_key)}
                                    >
                                      从此拆出
                                    </Button>
                                  ) : (
                                    <span className="text-caption">已拆出</span>
                                  )}
                                </td>
                              </tr>
                            );
                          }),
                        )}
                      </tbody>
                    </table>
                  </div>

                  <div className="mobile-only-cards">
                    <div className="mobile-stack-list tabular-nums">
                      {customGroups.flatMap((g) =>
                        g.accounts.map((a, idx) => {
                          const activeAcc = a.valid_to === null;
                          const busyKey = `${g.id}:${a.account_key}`;
                          return (
                            <div key={`${g.id}:${a.account_key}:${idx}`} className="mobile-stack-item">
                              <div className="mobile-stack-head">
                                <div className="action-row">
                                  <ProviderBadge provider={g.provider} />
                                  <span className="table-primary">{g.name}</span>
                                </div>
                              </div>
                              <AccountDisplay account={a} metaMap={accountMetaMap} />
                              <div className="mobile-stack-head">
                                <span className="text-caption mono">
                                  {a.valid_from > 0 ? formatDateTime(a.valid_from) : '全部历史'} ~{' '}
                                  {a.valid_to ? formatDateTime(a.valid_to) : '至今'}
                                </span>
                                {activeAcc ? (
                                  <Button
                                    variant="subtle"
                                    color="red"
                                    loading={splitBusyKey === busyKey}
                                    onClick={() => void handleSplit(g.id, a.account_key)}
                                  >
                                    拆出
                                  </Button>
                                ) : (
                                  <span className="text-caption">已拆出</span>
                                )}
                              </div>
                            </div>
                          );
                        }),
                      )}
                    </div>
                  </div>
                </div>
              )}
            </div>
          </section>

          {/* 3. Active Members */}
          <section className="panel">
            <div className="panel-header">
              <h2 className="panel-title">活跃成员管理（{activeMembers.length}）</h2>
            </div>
            {activeMembers.length === 0 ? (
              <div className="panel-empty">当前无活跃成员</div>
            ) : (
              <div className="data-table-wrap">
                <table className="data-table">
                  <thead>
                    <tr>
                      <th>成员昵称</th>
                      <th>加入时间</th>
                      <th className="right">共享中账号</th>
                      <th className="right">操作</th>
                    </tr>
                  </thead>
                  <tbody className="tabular-nums">
                    {activeMembers.map((m) => {
                      const isOwnerMember = m.user_id === ownerUserId;
                      return (
                        <tr key={m.user_id}>
                          <td>
                            <div className="action-row">
                              <span className="table-primary">{m.nickname}</span>
                              {isOwnerMember && <span className="status-pill accent">所有者</span>}
                            </div>
                          </td>
                          <td className="nowrap mono">{formatDateTime(m.joined_at)}</td>
                          <td className="right">{m.active_share_count}</td>
                          <td className="right">
                            {isOwnerMember ? (
                              <span className="text-caption">不可移出所有者</span>
                            ) : (
                              <Button
                                variant="subtle"
                                color="red"
                                onClick={() => setRemoveTarget(m)}
                              >
                                移出成员
                              </Button>
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </section>

          {/* 4. Rotate Pool KEY */}
          <section className="panel">
            <div className="panel-header">
              <h2 className="panel-title">轮换拼车 KEY</h2>
            </div>
            <div className="panel-body setting-row">
              <div className="setting-desc">
                若邀请链接已外泄，可立即轮换拼车 KEY。旧拼车 KEY 与旧邀请链接即刻失效，已加入本池的成员及历史数据不受影响。
              </div>
              <Button
                variant="default"
                leftSection={<RefreshCw size={15} />}
                onClick={() => setRotateConfirmOpen(true)}
              >
                轮换拼车 KEY
              </Button>
            </div>
          </section>

          {/* 5. Destroy Pool */}
          <section className="panel panel-danger">
            <div className="panel-header">
              <h2 className="panel-title panel-title-danger">销毁拼车池</h2>
            </div>
            <div className="panel-body setting-row">
              <div className="setting-desc">
                永久删除此拼车池及其额度组与共享关系配置，不可恢复。所有者无法直接退出池，如需解散请销毁本池；各成员个人空间中的数据不受任何影响。
              </div>
              <Button
                color="red"
                variant="light"
                onClick={() => {
                  setDestroyText('');
                  setDestroyOpen(true);
                }}
              >
                销毁拼车池
              </Button>
            </div>
          </section>
        </>
      )}

      {/* Rotate Key Confirm Modal */}
      <Modal
        opened={rotateConfirmOpen}
        onClose={() => setRotateConfirmOpen(false)}
        title="确认轮换拼车 KEY"
        size="sm"
      >
        <div className="form-stack">
          <div className="text-secondary">
            轮换后旧拼车 KEY 及旧邀请链接将立即失效，已加入成员不受影响。确定继续？
          </div>
          <div className="action-row" style={{ justifyContent: 'flex-end' }}>
            <Button variant="default" onClick={() => setRotateConfirmOpen(false)}>
              取消
            </Button>
            <Button loading={rotateBusy} onClick={handleRotatePoolKey}>
              确认轮换
            </Button>
          </div>
        </div>
      </Modal>

      {/* Remove Member Modal */}
      <Modal
        opened={!!removeTarget}
        onClose={() => setRemoveTarget(null)}
        title="确认移出成员"
        size="sm"
      >
        <div className="form-stack">
          <div className="text-secondary">
            确定将 <strong className="text-strong">{removeTarget?.nickname}</strong> 移出本池？其所有进行中的共享会立即结束，历史共享数据保留。
          </div>
          <div className="action-row" style={{ justifyContent: 'flex-end' }}>
            <Button variant="default" onClick={() => setRemoveTarget(null)}>
              取消
            </Button>
            <Button color="red" loading={removeBusy} onClick={handleRemoveMember}>
              确认移出
            </Button>
          </div>
        </div>
      </Modal>

      {/* Destroy Pool Modal */}
      <Modal
        opened={destroyOpen}
        onClose={() => setDestroyOpen(false)}
        title="永久销毁拼车池"
        size="md"
      >
        <div className="form-stack">
          <div className="notice-bar error">
            此操作不可撤销。各成员个人空间的数据不会被删除，但本池及额度组配置将永久消失。
          </div>
          <TextInput
            label='请输入 "DESTROY" 以确认销毁'
            value={destroyText}
            onChange={(e) => setDestroyText(e.currentTarget.value)}
            placeholder="DESTROY"
          />
          <div className="action-row" style={{ justifyContent: 'flex-end' }}>
            <Button variant="default" onClick={() => setDestroyOpen(false)}>
              取消
            </Button>
            <Button
              color="red"
              disabled={destroyText.trim() !== 'DESTROY'}
              loading={destroyBusy}
              onClick={handleDestroy}
            >
              永久销毁
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  );
}
