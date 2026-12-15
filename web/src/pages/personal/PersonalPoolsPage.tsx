import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Modal, Select, TextInput } from '@mantine/core';
import { Link } from 'react-router-dom';
import { ArrowRight, Link2, Plus, RefreshCw, Users, X } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type { CreatePoolResponse, MePoolMembership, QuotaRefCatalog } from '../../api/types';
import { ProviderBadge } from '../../components/AccountDisplay';
import { CopyButton, EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import { formatDateTime, formatKeyDisplay } from '../../utils/format';
import { tiersForProvider } from '../../utils/quotaValue';
import { usePersonalOutlet } from './PersonalLayout';

const PROVIDER_OPTIONS = [
  { value: 'google', label: 'Google（Antigravity）' },
  { value: 'anthropic', label: 'Anthropic（Claude Code）' },
  { value: 'openai', label: 'OpenAI（Codex）' },
];

export default function PersonalPoolsPage() {
  const { session, health, meProfile, refreshPersonalMeta } = useSession();
  const { refreshTick } = usePersonalOutlet();

  const [pools, setPools] = useState<MePoolMembership[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [notice, setNotice] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);

  const defaultNick = meProfile?.name || session?.user?.name || session?.user?.username || '';

  // Create pool form
  const [createName, setCreateName] = useState('');
  const [createNick, setCreateNick] = useState(defaultNick);
  const [createProvider, setCreateProvider] = useState('google');
  const [createTier, setCreateTier] = useState('');
  const [quotaRefs, setQuotaRefs] = useState<QuotaRefCatalog | null>(null);
  const [createBusy, setCreateBusy] = useState(false);
  const [createdPool, setCreatedPool] = useState<CreatePoolResponse | null>(null);

  // Join pool form
  const [joinPoolKey, setJoinPoolKey] = useState('');
  const [joinNick, setJoinNick] = useState(defaultNick);
  const [joinBusy, setJoinBusy] = useState(false);

  // Leave modal
  const [leaveTarget, setLeaveTarget] = useState<MePoolMembership | null>(null);
  const [leaveBusy, setLeaveBusy] = useState(false);

  useEffect(() => {
    if (defaultNick) {
      setCreateNick((prev) => prev || defaultNick);
      setJoinNick((prev) => prev || defaultNick);
    }
  }, [defaultNick]);

  const fetchPools = useCallback(async (silent = false) => {
    if (silent) setRefreshing(true);
    else setLoading(true);
    setError(null);
    try {
      const [res, refs] = await Promise.all([
        api.getMePools(),
        api.getQuotaRefs().catch(() => null),
      ]);
      setPools(res.pools || []);
      if (refs) setQuotaRefs(refs);
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void fetchPools(false);
  }, [fetchPools]);

  useEffect(() => {
    if (refreshTick > 0) void fetchPools(true);
  }, [refreshTick, fetchPools]);

  const providerTiers = useMemo(
    () => tiersForProvider(quotaRefs, createProvider),
    [quotaRefs, createProvider],
  );

  const handleCreatePool = async (e: React.FormEvent) => {
    e.preventDefault();
    setNotice(null);
    if (!createName.trim()) {
      setNotice({ kind: 'error', text: '请填写拼车池名称（1～64 字符）' });
      return;
    }
    if (!createNick.trim()) {
      setNotice({ kind: 'error', text: '请填写你在池内的昵称（1～64 字符）' });
      return;
    }
    if (!createProvider) {
      setNotice({ kind: 'error', text: '请选择拼车池对应的厂商' });
      return;
    }
    setCreateBusy(true);
    try {
      const res = await api.createPool(
        createName.trim(),
        createNick.trim(),
        createProvider,
        createTier || undefined,
      );
      setCreatedPool(res);
      setCreateName('');
      setCreateTier('');
      await Promise.all([fetchPools(true), refreshPersonalMeta()]);
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '创建拼车池失败' });
    } finally {
      setCreateBusy(false);
    }
  };

  const handleJoinPool = async (e: React.FormEvent) => {
    e.preventDefault();
    setNotice(null);
    if (!joinPoolKey.trim() || !joinNick.trim()) {
      setNotice({ kind: 'error', text: '请填写拼车 KEY 与池内昵称' });
      return;
    }
    setJoinBusy(true);
    try {
      const res = await api.joinPool(joinPoolKey.trim(), joinNick.trim());
      setJoinPoolKey('');
      setNotice({
        kind: 'info',
        text: `已加入拼车池「${res.pool_name}」，接下来可在「共享」页选择要共享的账号。`,
      });
      await Promise.all([fetchPools(true), refreshPersonalMeta()]);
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
      setNotice({
        kind: 'info',
        text: `已退出拼车池「${leaveTarget.pool_name}」，所有进行中的共享已停止，历史记录保留。`,
      });
      setLeaveTarget(null);
      await Promise.all([fetchPools(true), refreshPersonalMeta()]);
    } catch (err) {
      setNotice({
        kind: 'error',
        text: err instanceof ApiError ? err.message : '退出拼车池失败',
      });
      setLeaveTarget(null);
    } finally {
      setLeaveBusy(false);
    }
  };

  const selfRegisterAllowed = health ? health.self_register : true;
  const activeCount = pools.filter((p) => p.active).length;

  const createdInviteUrl = createdPool
    ? `${window.location.origin}${createdPool.invite_path || `/join/${encodeURIComponent(createdPool.key_formatted || formatKeyDisplay(createdPool.key))}`}`
    : '';

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">拼车池</h1>
          <p className="page-subtitle">
            一个拼车池对应一家厂商的一份官方订阅额度。创建拼车池或用拼车 KEY 加入即可与车友按用量分摊。
          </p>
        </div>
        <Button
          variant="default"
          loading={refreshing}
          leftSection={<RefreshCw size={15} />}
          onClick={() => void fetchPools(true)}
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
            className="notice-close-btn"
          >
            <X size={16} />
          </button>
        </div>
      )}

      {/* Created pool quick-share receipt */}
      {createdPool && (
        <section className="panel panel-warn">
          <div className="panel-header panel-header-warn">
            <h2 className="panel-title">拼车池「{createdPool.name}」已创建</h2>
            <div className="action-row">
              <Button
                component={Link}
                to={`/pools/${encodeURIComponent(createdPool.id)}`}
                rightSection={<ArrowRight size={15} />}
              >
                进入拼车池
              </Button>
              <Button variant="default" onClick={() => setCreatedPool(null)}>
                关闭
              </Button>
            </div>
          </div>
          <div className="panel-body-stack">
            <div className="text-secondary">
              你已成为本池池管理员并自动加入。邀请链接与拼车 KEY 随时可在池内的「邀请」页查看。
            </div>
            <div className="form-grid">
              <div>
                <div className="section-label">邀请链接（发给车友直接加入）</div>
                <div className="action-row">
                  <code className="code-block" style={{ flex: 1 }}>
                    {createdInviteUrl}
                  </code>
                  <CopyButton value={createdInviteUrl} label="复制链接" />
                </div>
              </div>
              <div>
                <div className="section-label">拼车 KEY</div>
                <div className="action-row">
                  <code className="key-display">
                    {createdPool.key_formatted || formatKeyDisplay(createdPool.key)}
                  </code>
                  <CopyButton
                    value={createdPool.key_formatted || formatKeyDisplay(createdPool.key)}
                    label="复制 KEY"
                  />
                </div>
              </div>
            </div>
          </div>
        </section>
      )}

      {/* Create & Join side-by-side */}
      <div className="two-col-grid">
        <section className="panel">
          <div className="panel-header">
            <div className="action-row">
              <Plus size={18} style={{ color: 'var(--accent-text)' }} />
              <h2 className="panel-title">创建拼车池</h2>
            </div>
            <span className="text-caption">创建者即为池管理员</span>
          </div>
          <div className="panel-body">
            {!selfRegisterAllowed ? (
              <div className="notice-bar warn">
                站点管理员当前已关闭自助创建，如需建池请联系管理员。
              </div>
            ) : (
              <form className="form-stack" onSubmit={handleCreatePool}>
                <TextInput
                  label="拼车池名称"
                  placeholder="例如：研发小组拼车池"
                  value={createName}
                  onChange={(e) => setCreateName(e.currentTarget.value)}
                  maxLength={64}
                />
                <Select
                  label="厂商"
                  description="创建后不可更改；仅接受该厂商的登录账号共享进池"
                  data={PROVIDER_OPTIONS}
                  value={createProvider}
                  allowDeselect={false}
                  onChange={(v) => {
                    setCreateProvider(v || 'google');
                    setCreateTier('');
                  }}
                />
                <Select
                  label="套餐档位（可选）"
                  description="决定这份额度的参考总额与覆盖率，也可稍后在池管理页设置"
                  value={createTier}
                  allowDeselect={false}
                  data={[
                    { value: '', label: '暂不设置（稍后设置）' },
                    ...providerTiers.map((t) => ({ value: t.id, label: t.label })),
                  ]}
                  onChange={(v) => setCreateTier(v ?? '')}
                />
                <TextInput
                  label="我在池内的昵称"
                  description="池内唯一，将展示在成员与份额表中"
                  placeholder="例如：Alice"
                  value={createNick}
                  onChange={(e) => setCreateNick(e.currentTarget.value)}
                  maxLength={64}
                />
                <div>
                  <Button type="submit" size="md" loading={createBusy} leftSection={<Plus size={16} />}>
                    创建并加入
                  </Button>
                </div>
              </form>
            )}
          </div>
        </section>

        <section className="panel">
          <div className="panel-header">
            <div className="action-row">
              <Users size={18} style={{ color: 'var(--accent-text)' }} />
              <h2 className="panel-title">用拼车 KEY 加入</h2>
            </div>
            <span className="text-caption">也可直接打开邀请链接</span>
          </div>
          <div className="panel-body">
            <form className="form-stack" onSubmit={handleJoinPool}>
              <TextInput
                label="拼车 KEY"
                placeholder="XXXX-XXXX-XXXX"
                value={joinPoolKey}
                onChange={(e) => setJoinPoolKey(e.currentTarget.value)}
                styles={{ input: { fontFamily: 'var(--font-mono)', textTransform: 'uppercase' } }}
              />
              <TextInput
                label="我在池内的昵称"
                description="池内唯一（1～64 字符）"
                placeholder="例如：Alice"
                value={joinNick}
                onChange={(e) => setJoinNick(e.currentTarget.value)}
                maxLength={64}
              />
              <div>
                <Button type="submit" size="md" variant="default" loading={joinBusy}>
                  加入拼车池
                </Button>
              </div>
            </form>
          </div>
        </section>
      </div>

      {/* Joined pools list */}
      {error ? (
        <ErrorState error={error} onRetry={() => void fetchPools(false)} />
      ) : loading ? (
        <PanelSkeleton rows={5} />
      ) : pools.length === 0 ? (
        <EmptyState
          title="尚未加入任何拼车池"
          description="自用无需建池；如需与车友共享配额统计，可在上方创建新拼车池或输入车友的拼车 KEY 加入。"
        />
      ) : (
        <section className="panel">
          <div className="panel-header">
            <h2 className="panel-title">我的拼车池（{activeCount} 个活跃）</h2>
            <Button component={Link} to="/me/shares" variant="default">
              管理账号共享
            </Button>
          </div>

          <div className="desktop-only-table data-table-wrap">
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
                    <td>
                      <div className="action-row" style={{ gap: 6 }}>
                        <span className="table-primary">{p.pool_name}</span>
                        {p.provider && <ProviderBadge provider={p.provider} />}
                        {p.quota_tier_label && (
                          <span className="status-pill neutral">{p.quota_tier_label}</span>
                        )}
                        {p.is_owner && <span className="status-pill accent">池管理员</span>}
                      </div>
                    </td>
                    <td>{p.nickname}</td>
                    <td>
                      <span className={`status-pill ${p.active ? 'online' : 'neutral'}`}>
                        {p.active ? '活跃成员' : '已退出'}
                      </span>
                    </td>
                    <td className="right">{p.active_share_count}</td>
                    <td className="nowrap">
                      <div>入：{formatDateTime(p.joined_at)}</div>
                      {p.left_at && <div className="table-meta">退：{formatDateTime(p.left_at)}</div>}
                    </td>
                    <td className="right nowrap">
                      {p.active && (
                        <div className="action-row" style={{ justifyContent: 'flex-end' }}>
                          <Button
                            component={Link}
                            to={`/pools/${encodeURIComponent(p.pool_id)}`}
                            variant="default"
                            rightSection={<ArrowRight size={14} />}
                          >
                            进入
                          </Button>
                          <Button
                            component={Link}
                            to={`/pools/${encodeURIComponent(p.pool_id)}/invite`}
                            variant="subtle"
                            leftSection={<Link2 size={14} />}
                          >
                            邀请
                          </Button>
                          {p.is_owner ? (
                            <Button
                              component={Link}
                              to={`/pools/${encodeURIComponent(p.pool_id)}/admin`}
                              variant="subtle"
                              color="gray"
                            >
                              管理
                            </Button>
                          ) : (
                            <Button
                              variant="subtle"
                              color="red"
                              onClick={() => setLeaveTarget(p)}
                            >
                              退出
                            </Button>
                          )}
                        </div>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          <div className="mobile-only-cards" style={{ padding: 12 }}>
            <div className="mobile-stack-list tabular-nums">
              {pools.map((p) => (
                <div key={p.pool_id} className="mobile-stack-item">
                  <div className="mobile-stack-head">
                    <div className="action-row" style={{ gap: 6 }}>
                      <span className="table-primary">{p.pool_name}</span>
                      {p.provider && <ProviderBadge provider={p.provider} />}
                      {p.quota_tier_label && (
                        <span className="status-pill neutral">{p.quota_tier_label}</span>
                      )}
                      {p.is_owner && <span className="status-pill accent">池管理员</span>}
                    </div>
                    <span className={`status-pill ${p.active ? 'online' : 'neutral'}`}>
                      {p.active ? '活跃成员' : '已退出'}
                    </span>
                  </div>
                  <div className="mobile-kv-grid">
                    <div>
                      <span className="mobile-kv-label">昵称:</span>
                      {p.nickname}
                    </div>
                    <div>
                      <span className="mobile-kv-label">共享中:</span>
                      <span className="mono">{p.active_share_count}</span> 个账号
                    </div>
                  </div>
                  <div className="text-caption">
                    加入：{formatDateTime(p.joined_at)}
                    {p.left_at ? ` · 退出：${formatDateTime(p.left_at)}` : ''}
                  </div>
                  {p.active && (
                    <div className="action-row" style={{ marginTop: 4 }}>
                      <Button
                        component={Link}
                        to={`/pools/${encodeURIComponent(p.pool_id)}`}
                        variant="default"
                        rightSection={<ArrowRight size={14} />}
                      >
                        进入
                      </Button>
                      <Button
                        component={Link}
                        to={`/pools/${encodeURIComponent(p.pool_id)}/invite`}
                        variant="subtle"
                      >
                        邀请
                      </Button>
                      {!p.is_owner && (
                        <Button variant="subtle" color="red" onClick={() => setLeaveTarget(p)}>
                          退出
                        </Button>
                      )}
                    </div>
                  )}
                </div>
              ))}
            </div>
          </div>
        </section>
      )}

      {/* Leave Pool Modal */}
      <Modal
        opened={!!leaveTarget}
        onClose={() => setLeaveTarget(null)}
        title="确认退出拼车池"
        size="sm"
      >
        <div className="form-stack">
          <div className="text-secondary">
            确定退出拼车池 <strong className="text-strong">{leaveTarget?.pool_name}</strong>？退出后你的全部进行中共享将立即停止，新用量不再进入该池；此前已共享时段的历史数据保留在池中。
          </div>
          <div className="action-row" style={{ justifyContent: 'flex-end' }}>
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
