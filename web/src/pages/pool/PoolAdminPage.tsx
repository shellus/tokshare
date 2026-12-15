import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Modal, Select, TextInput } from '@mantine/core';
import { Link, useNavigate } from 'react-router-dom';
import { RefreshCw, X } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type { PoolMember, QuotaRefCatalog, RotateKeyResponse } from '../../api/types';
import { ProviderBadge } from '../../components/AccountDisplay';
import { CopyButton, EmptyState, PanelSkeleton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import { formatDateTime } from '../../utils/format';
import { tiersForProvider } from '../../utils/quotaValue';
import { usePoolOutlet } from './PoolLayout';

export default function PoolAdminPage() {
  const { poolId, poolInfo, triggerRefresh } = usePoolOutlet();
  const { session, refreshPersonalMeta } = useSession();
  const navigate = useNavigate();

  const [members, setMembers] = useState<PoolMember[]>([]);
  const [quotaRefs, setQuotaRefs] = useState<QuotaRefCatalog | null>(null);
  const [loading, setLoading] = useState(true);
  const [notice, setNotice] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);

  // Rename & quota tier
  const [poolName, setPoolName] = useState(poolInfo.name);
  const [poolTier, setPoolTier] = useState(poolInfo.quota_tier || '');
  const [saveBusy, setSaveBusy] = useState(false);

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

  useEffect(() => {
    setPoolTier(poolInfo.quota_tier || '');
  }, [poolInfo.quota_tier]);

  const loadData = useCallback(async () => {
    if (!poolInfo.is_owner) {
      setLoading(false);
      return;
    }
    setLoading(true);
    try {
      const [memRes, refRes] = await Promise.all([
        api.getPoolMembers(poolId),
        api.getQuotaRefs().catch(() => null),
      ]);
      setMembers(memRes.members || []);
      if (refRes) setQuotaRefs(refRes);
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '加载池管理数据失败' });
    } finally {
      setLoading(false);
    }
  }, [poolId, poolInfo.is_owner]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const providerTiers = useMemo(
    () => tiersForProvider(quotaRefs, poolInfo.provider || ''),
    [quotaRefs, poolInfo.provider],
  );

  if (!poolInfo.is_owner) {
    return (
      <EmptyState
        title="仅池管理员可管理此拼车池"
        description="修改池名、套餐档位、移出成员、轮换拼车 KEY 与销毁拼车池均由池管理员操作。"
        action={
          <Button component={Link} to={`/pools/${encodeURIComponent(poolId)}`} size="md">
            返回拼车池概览
          </Button>
        }
      />
    );
  }

  const handleSaveSettings = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!poolName.trim()) {
      setNotice({ kind: 'error', text: '池名称不能为空' });
      return;
    }
    setSaveBusy(true);
    setNotice(null);
    try {
      await api.updatePoolAdmin(poolId, {
        name: poolName.trim(),
        quota_tier: poolTier,
      });
      triggerRefresh();
      setNotice({ kind: 'info', text: '拼车池设置已保存。' });
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '更新拼车池设置失败' });
    } finally {
      setSaveBusy(false);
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

  const activeMembers = members.filter((m) => m.active);
  const ownerUserId = poolInfo.owner_user_id || session?.user?.id;

  return (
    <div className="page-stack-narrow">
      <div className="page-header">
        <div>
          <h1 className="page-title">{poolInfo.name} · 池管理</h1>
          <p className="page-subtitle">
            你是本池的池管理员，可修改池名与套餐档位、移出成员、轮换拼车 KEY 或销毁拼车池。
          </p>
        </div>
        <span className="status-pill accent">池管理员</span>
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

          {/* 1. Basic Settings (Name, Provider, Quota Tier) */}
          <section className="panel">
            <div className="panel-header">
              <h2 className="panel-title">基本设置与套餐档位</h2>
              {poolInfo.provider && <ProviderBadge provider={poolInfo.provider} />}
            </div>
            <form className="panel-body form-stack" onSubmit={handleSaveSettings}>
              <TextInput
                label="拼车池名称（1～64 字符）"
                value={poolName}
                onChange={(e) => setPoolName(e.currentTarget.value)}
                maxLength={64}
              />
              {providerTiers.length > 0 && (
                <Select
                  label="套餐档位"
                  description="决定本拼车池各额度池的社区参考总额与统计覆盖率；共享进池的账号统一以此档位为准。"
                  value={poolTier}
                  allowDeselect={false}
                  data={[
                    { value: '', label: '未设置（尝试按观测档位自动识别）' },
                    ...providerTiers.map((t) => ({ value: t.id, label: t.label })),
                  ]}
                  onChange={(v) => setPoolTier(v ?? '')}
                />
              )}
              <div>
                <Button type="submit" loading={saveBusy}>
                  保存设置
                </Button>
              </div>
            </form>
          </section>

          {/* 2. Active Members */}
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
                              {isOwnerMember && <span className="status-pill accent">池管理员</span>}
                            </div>
                          </td>
                          <td className="nowrap mono">{formatDateTime(m.joined_at)}</td>
                          <td className="right">{m.active_share_count}</td>
                          <td className="right">
                            {isOwnerMember ? (
                              <span className="text-caption">不可移出池管理员</span>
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

          {/* 3. Rotate Pool KEY */}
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

          {/* 4. Destroy Pool */}
          <section className="panel panel-danger">
            <div className="panel-header">
              <h2 className="panel-title panel-title-danger">销毁拼车池</h2>
            </div>
            <div className="panel-body setting-row">
              <div className="setting-desc">
                永久删除此拼车池及其共享关系配置，不可恢复。池管理员无法直接退出池，如需解散请销毁本池；各成员用户名下的数据不受任何影响。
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
            此操作不可撤销。各成员用户名下的数据不会被删除，但本池及共享关系配置将永久消失。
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
