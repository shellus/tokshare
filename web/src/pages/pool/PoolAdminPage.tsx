import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Button,
  Checkbox,
  Modal,
  MultiSelect,
  PasswordInput,
  TextInput,
} from '@mantine/core';
import { useNavigate } from 'react-router-dom';
import { Lock, ShieldCheck, Unlock } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type {
  PoolAccount,
  PoolMember,
  QuotaGroup,
  RotateAdminCodeResponse,
  RotateKeyResponse,
} from '../../api/types';
import { CopyButton, PanelSkeleton } from '../../components/States';
import { formatAccountDisplay } from '../../utils/accountLabel';
import { formatDateTime, providerLabel } from '../../utils/format';
import { usePoolOutlet } from './PoolLayout';

export default function PoolAdminPage() {
  const { poolId, poolInfo, accountDisplayMap, triggerRefresh } = usePoolOutlet();
  const navigate = useNavigate();

  const [checkingSession, setCheckingSession] = useState(true);
  const [unlocked, setUnlocked] = useState(false);
  const [adminCodeInput, setAdminCodeInput] = useState('');
  const [unlockBusy, setUnlockBusy] = useState(false);

  const [members, setMembers] = useState<PoolMember[]>([]);
  const [accounts, setAccounts] = useState<PoolAccount[]>([]);
  const [groups, setGroups] = useState<QuotaGroup[]>([]);
  const [loading, setLoading] = useState(false);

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

  // Rotations
  const [rotatedKey, setRotatedKey] = useState<RotateKeyResponse | null>(null);
  const [rotatedAdmin, setRotatedAdmin] = useState<RotateAdminCodeResponse | null>(null);
  const [savedSecret, setSavedSecret] = useState(false);
  const [rotateBusy, setRotateBusy] = useState<'key' | 'admin' | null>(null);

  // Destroy
  const [destroyOpen, setDestroyOpen] = useState(false);
  const [destroyText, setDestroyText] = useState('');
  const [destroyBusy, setDestroyBusy] = useState(false);

  useEffect(() => {
    setPoolName(poolInfo.name);
  }, [poolInfo.name]);

  // 严格通过 GET /api/v1/pools/{id}/admin/session 探测池管理会话状态，不使用 sessionStorage
  useEffect(() => {
    let active = true;
    setCheckingSession(true);
    api
      .checkPoolAdminSession(poolId)
      .then((res) => {
        if (active) setUnlocked(Boolean(res?.authenticated));
      })
      .catch(() => {
        if (active) setUnlocked(false);
      })
      .finally(() => {
        if (active) setCheckingSession(false);
      });
    return () => {
      active = false;
    };
  }, [poolId]);

  const loadData = useCallback(async () => {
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
    } catch {
      // ignore
    } finally {
      setLoading(false);
    }
  }, [poolId]);

  useEffect(() => {
    if (unlocked) {
      void loadData();
    }
  }, [unlocked, loadData]);

  const handleAdminError = (err: unknown, fallback: string) => {
    if (err instanceof ApiError) {
      if (err.isForbidden || err.isUnauthorized) {
        setUnlocked(false);
      }
      setNotice({ kind: 'error', text: err.message });
    } else {
      setNotice({ kind: 'error', text: fallback });
    }
  };

  const handleUnlock = async (e: React.FormEvent) => {
    e.preventDefault();
    setNotice(null);
    if (!adminCodeInput.trim()) {
      setNotice({ kind: 'error', text: '请输入 16 位池管理码' });
      return;
    }
    setUnlockBusy(true);
    try {
      await api.loginPoolAdmin(poolId, adminCodeInput.trim());
      setAdminCodeInput('');
      setUnlocked(true);
    } catch (err) {
      handleAdminError(err, '验证池管理码失败');
    } finally {
      setUnlockBusy(false);
    }
  };

  const handleLock = async () => {
    try {
      await api.logoutPoolAdmin(poolId);
    } catch {
      // ignore
    }
    setUnlocked(false);
    setNotice({ kind: 'info', text: '已锁定池管理会话。' });
  };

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
      handleAdminError(err, '更新池名称失败');
    } finally {
      setRenameBusy(false);
    }
  };

  const loginAccounts = useMemo(() => accounts.filter((a) => a.kind === 'login'), [accounts]);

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
      handleAdminError(err, '合并额度组失败');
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
      handleAdminError(err, '拆分额度组失败');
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
      handleAdminError(err, '移出成员失败');
    } finally {
      setRemoveBusy(false);
    }
  };

  const handleRotatePoolKey = async () => {
    setRotateBusy('key');
    setNotice(null);
    try {
      const res = await api.rotatePoolKey(poolId);
      setRotatedKey(res);
      setRotatedAdmin(null);
      setSavedSecret(false);
    } catch (err) {
      handleAdminError(err, '轮换拼车 KEY 失败');
    } finally {
      setRotateBusy(null);
    }
  };

  const handleRotateAdminCode = async () => {
    setRotateBusy('admin');
    setNotice(null);
    try {
      const res = await api.rotatePoolAdminCode(poolId);
      setRotatedAdmin(res);
      setRotatedKey(null);
      setSavedSecret(false);
    } catch (err) {
      handleAdminError(err, '轮换管理码失败');
    } finally {
      setRotateBusy(null);
    }
  };

  const handleDestroy = async () => {
    setDestroyBusy(true);
    setNotice(null);
    try {
      await api.destroyPool(poolId);
      setUnlocked(false);
      navigate('/');
    } catch (err) {
      handleAdminError(err, '销毁拼车池失败');
      setDestroyBusy(false);
    }
  };

  const customGroups = groups.filter((g) => !g.is_default);
  const activeMembers = members.filter((m) => m.active);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14, maxWidth: 880 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">{poolInfo.name} · 池管理</h1>
          <p className="page-subtitle">
            改名、合并/拆分额度组、移出成员、轮换 KEY 与销毁池均需验证 16 位池管理码。
          </p>
        </div>
        {unlocked && (
          <Button
            size="xs"
            variant="default"
            leftSection={<Lock size={13} />}
            onClick={handleLock}
          >
            锁定管理会话
          </Button>
        )}
      </div>

      {notice && (
        <div className={`notice-bar ${notice.kind === 'error' ? 'error' : 'info'}`}>
          {notice.text}
        </div>
      )}

      {checkingSession ? (
        <PanelSkeleton rows={4} />
      ) : !unlocked ? (
        <section className="panel" style={{ maxWidth: 480 }}>
          <div className="panel-header">
            <div style={{ display: 'flex', alignItems: 'center', gap: 7 }}>
              <ShieldCheck size={15} style={{ color: 'var(--accent-text)' }} />
              <span style={{ fontWeight: 600, fontSize: 14 }}>验证池管理码</span>
            </div>
          </div>
          <form className="panel-body" onSubmit={handleUnlock} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
            <PasswordInput
              label="16 位池管理码"
              description="忽略大小写与连字符，如 XXXX-XXXX-XXXX-XXXX"
              placeholder="XXXX-XXXX-XXXX-XXXX"
              value={adminCodeInput}
              onChange={(e) => setAdminCodeInput(e.currentTarget.value)}
              styles={{ input: { fontFamily: 'var(--font-mono)' } }}
            />
            <Button type="submit" loading={unlockBusy} leftSection={<Unlock size={13} />}>
              解锁管理权限
            </Button>
          </form>
        </section>
      ) : loading ? (
        <PanelSkeleton rows={6} />
      ) : (
        <>
          {/* One-time rotated secret display */}
          {(rotatedKey || rotatedAdmin) && (
            <section className="panel" style={{ borderColor: 'var(--status-delayed-border)' }}>
              <div className="panel-header" style={{ background: 'var(--status-delayed-bg)' }}>
                <span style={{ fontWeight: 600 }}>
                  {rotatedKey ? '新拼车 KEY 已生成（仅显示一次）' : '新池管理码已生成（仅显示一次）'}
                </span>
                <span className="status-pill delayed">请立即保存</span>
              </div>
              <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
                  <code className="code-block mono" style={{ fontSize: 16, fontWeight: 700, padding: '6px 12px' }}>
                    {rotatedKey ? rotatedKey.key_formatted : rotatedAdmin?.admin_code_formatted}
                  </code>
                  <CopyButton
                    value={rotatedKey ? rotatedKey.key_formatted : rotatedAdmin?.admin_code_formatted || ''}
                    label="复制"
                  />
                </div>
                <div style={{ fontSize: 12.5, color: 'var(--text-secondary)' }}>
                  {rotatedKey
                    ? '旧拼车 KEY 及对应只读访客会话已失效；已加入池的成员不受影响。'
                    : '旧管理码及其他管理会话已失效，当前浏览器管理会话已自动刷新。'}
                </div>
                <Checkbox
                  checked={savedSecret}
                  onChange={(e) => setSavedSecret(e.currentTarget.checked)}
                  label="我已妥善保存，知晓关闭后无法再次查看"
                />
                <div>
                  <Button
                    size="xs"
                    variant="default"
                    disabled={!savedSecret}
                    onClick={() => {
                      setRotatedKey(null);
                      setRotatedAdmin(null);
                      setSavedSecret(false);
                    }}
                  >
                    确认关闭
                  </Button>
                </div>
              </div>
            </section>
          )}

          {/* 1. Rename Pool */}
          <section className="panel">
            <div className="panel-header">
              <span style={{ fontWeight: 600, fontSize: 14 }}>重命名拼车池</span>
            </div>
            <form className="panel-body" onSubmit={handleRename} style={{ display: 'flex', gap: 10, alignItems: 'flex-end', flexWrap: 'wrap' }}>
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
              <span style={{ fontWeight: 600, fontSize: 14 }}>额度组合并与拆分</span>
              <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                仅支持合并同提供方的登录账号（如 Google 家庭组）；合并默认对全部历史生效，拆分默认从当前时刻生效
              </span>
            </div>
            <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
              <form onSubmit={handleMerge} style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))', gap: 10 }}>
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
                      label: `${formatAccountDisplay(a.account_key, accountDisplayMap, a.label)} (${providerLabel(a.provider)})`,
                    }))}
                    value={selectedKeys}
                    onChange={setSelectedKeys}
                    searchable
                  />
                </div>
                <div style={{ display: 'flex', gap: 12, alignItems: 'flex-end', flexWrap: 'wrap' }}>
                  <Checkbox
                    checked={mergeEffectiveMode === 'all'}
                    onChange={(e) => setMergeEffectiveMode(e.currentTarget.checked ? 'all' : 'custom')}
                    label="对全部历史生效（默认）"
                  />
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
                  <div style={{ fontSize: 12.5, fontWeight: 600, marginBottom: 6 }}>
                    已合并的额度组（{customGroups.length}）
                  </div>
                  <div className="desktop-only-table data-table-wrap" style={{ border: '1px solid var(--border-subtle)', borderRadius: 5 }}>
                    <table className="data-table">
                      <thead>
                        <tr>
                          <th>额度组</th>
                          <th>提供方</th>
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
                                <td style={{ fontWeight: 600 }}>{g.name}</td>
                                <td>{providerLabel(g.provider)}</td>
                                <td style={{ fontWeight: 500 }}>
                                  {formatAccountDisplay(a.account_key, accountDisplayMap, a.label)}
                                </td>
                                <td style={{ whiteSpace: 'nowrap', fontSize: 12 }}>
                                  {a.valid_from > 0 ? formatDateTime(a.valid_from) : '全部历史'} ~{' '}
                                  {a.valid_to ? formatDateTime(a.valid_to) : '至今'}
                                </td>
                                <td className="right">
                                  {activeAcc ? (
                                    <Button
                                      size="xs"
                                      variant="subtle"
                                      color="red"
                                      loading={splitBusyKey === busyKey}
                                      onClick={() => void handleSplit(g.id, a.account_key)}
                                    >
                                      从此拆出
                                    </Button>
                                  ) : (
                                    <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>已拆出</span>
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
                                <span style={{ fontWeight: 600 }}>{g.name}</span>
                                <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                                  {providerLabel(g.provider)}
                                </span>
                              </div>
                              <div style={{ fontWeight: 500, wordBreak: 'break-all' }}>
                                {formatAccountDisplay(a.account_key, accountDisplayMap, a.label)}
                              </div>
                              <div className="mobile-stack-head">
                                <span style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                                  {a.valid_from > 0 ? formatDateTime(a.valid_from) : '全部历史'} ~{' '}
                                  {a.valid_to ? formatDateTime(a.valid_to) : '至今'}
                                </span>
                                {activeAcc ? (
                                  <Button
                                    size="xs"
                                    variant="subtle"
                                    color="red"
                                    loading={splitBusyKey === busyKey}
                                    onClick={() => void handleSplit(g.id, a.account_key)}
                                  >
                                    拆出
                                  </Button>
                                ) : (
                                  <span style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>已拆出</span>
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

          {/* 3. Remove Member */}
          <section className="panel">
            <div className="panel-header">
              <span style={{ fontWeight: 600, fontSize: 14 }}>活跃成员管理（{activeMembers.length}）</span>
            </div>
            {activeMembers.length === 0 ? (
              <div style={{ padding: 16, fontSize: 13, color: 'var(--text-muted)' }}>当前无活跃成员</div>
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
                    {activeMembers.map((m) => (
                      <tr key={m.user_id}>
                        <td style={{ fontWeight: 600 }}>{m.nickname}</td>
                        <td style={{ fontSize: 12.5 }}>{formatDateTime(m.joined_at)}</td>
                        <td className="right">{m.active_share_count}</td>
                        <td className="right">
                          <Button
                            size="xs"
                            variant="subtle"
                            color="red"
                            onClick={() => setRemoveTarget(m)}
                          >
                            移出成员
                          </Button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </section>

          {/* 4. Rotate Keys */}
          <section className="panel">
            <div className="panel-header">
              <span style={{ fontWeight: 600, fontSize: 14 }}>凭证轮换</span>
            </div>
            <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
                <div style={{ fontSize: 13, color: 'var(--text-secondary)', maxWidth: 540 }}>
                  <strong>轮换拼车 KEY：</strong>旧拼车 KEY 失效，已加入成员与历史数据不受影响。
                </div>
                <Button variant="default" loading={rotateBusy === 'key'} onClick={handleRotatePoolKey}>
                  轮换拼车 KEY
                </Button>
              </div>
              <div
                style={{
                  display: 'flex',
                  justifyContent: 'space-between',
                  alignItems: 'center',
                  gap: 12,
                  flexWrap: 'wrap',
                  paddingTop: 10,
                  borderTop: '1px solid var(--border-subtle)',
                }}
              >
                <div style={{ fontSize: 13, color: 'var(--text-secondary)', maxWidth: 540 }}>
                  <strong>轮换池管理码：</strong>旧管理码及其他管理会话失效，当前会话保持有效。
                </div>
                <Button variant="default" loading={rotateBusy === 'admin'} onClick={handleRotateAdminCode}>
                  轮换管理码
                </Button>
              </div>
            </div>
          </section>

          {/* 5. Destroy Pool */}
          <section className="panel" style={{ borderColor: 'var(--status-offline-border)' }}>
            <div className="panel-header">
              <span style={{ fontWeight: 600, fontSize: 14, color: 'var(--status-offline)' }}>销毁拼车池</span>
            </div>
            <div className="panel-body" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
              <div style={{ fontSize: 13, color: 'var(--text-secondary)', maxWidth: 540 }}>
                永久删除此拼车池及其额度组与共享关系配置，不可恢复。各成员个人空间中的数据不受任何影响。
              </div>
              <Button color="red" variant="light" onClick={() => { setDestroyText(''); setDestroyOpen(true); }}>
                销毁拼车池
              </Button>
            </div>
          </section>
        </>
      )}

      <Modal
        opened={!!removeTarget}
        onClose={() => setRemoveTarget(null)}
        title="确认移出成员"
        size="sm"
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12, fontSize: 13 }}>
          <div>
            确定将 <strong>{removeTarget?.nickname}</strong> 移出本池？其所有进行中的共享会立即结束，历史共享数据保留。
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <Button variant="default" onClick={() => setRemoveTarget(null)}>
              取消
            </Button>
            <Button color="red" loading={removeBusy} onClick={handleRemoveMember}>
              确认移出
            </Button>
          </div>
        </div>
      </Modal>

      <Modal
        opened={destroyOpen}
        onClose={() => setDestroyOpen(false)}
        title="永久销毁拼车池"
        size="sm"
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12, fontSize: 13 }}>
          <div className="notice-bar error">
            此操作不可撤销。各成员个人空间的数据不会被删除，但本池及额度组配置将永久消失。
          </div>
          <TextInput
            label='请输入 "DESTROY" 以确认销毁'
            value={destroyText}
            onChange={(e) => setDestroyText(e.currentTarget.value)}
            placeholder="DESTROY"
          />
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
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
