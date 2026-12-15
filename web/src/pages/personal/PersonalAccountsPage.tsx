import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Select, TextInput } from '@mantine/core';
import { Link } from 'react-router-dom';
import { RefreshCw, Trash2 } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type {
  AccountAssignment,
  PersonalAccount,
  PersonalHost,
  QuotaRefCatalog,
} from '../../api/types';
import { AccountDisplay, AccountSelectOption } from '../../components/AccountDisplay';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import {
  clientLabel,
  formatDateTime,
  formatInt,
  formatRelativeTime,
  formatTokens,
  formatUsageCost,
} from '../../utils/format';
import {
  buildAccountMetaMap,
  filterAccountsForClient,
  formatAccountDisplay,
  formatInvalidAssignmentsNotice,
  getNoCompatibleAccountHint,
} from '../../utils/accountLabel';
import { quotaPoolLabel } from '../../utils/quotaPool';
import {
  ambiguousTierHint,
  buildTierLabelMap,
  tiersForProvider,
} from '../../utils/quotaValue';
import { usePersonalOutlet } from './PersonalLayout';

function toDatetimeLocalValue(ts: number): string {
  const d = new Date(ts);
  const pad = (n: number) => (n < 10 ? `0${n}` : String(n));
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export default function PersonalAccountsPage() {
  const { meProfile, refreshPersonalMeta } = useSession();
  const { refreshTick } = usePersonalOutlet();

  const [accounts, setAccounts] = useState<PersonalAccount[]>([]);
  const [hosts, setHosts] = useState<PersonalHost[]>([]);
  const [assignments, setAssignments] = useState<AccountAssignment[]>([]);
  const [quotaRefs, setQuotaRefs] = useState<QuotaRefCatalog | null>(null);
  const [savingTierId, setSavingTierId] = useState<number | null>(null);
  const [tierMsg, setTierMsg] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);

  // Unknown usage manual assignment form
  const [hostId, setHostId] = useState('');
  const [client, setClient] = useState('claude-code');
  const [accountId, setAccountId] = useState('');
  const [fromLocal, setFromLocal] = useState(() => toDatetimeLocalValue(Date.now() - 7 * 24 * 3600 * 1000));
  const [toLocal, setToLocal] = useState(() => toDatetimeLocalValue(Date.now()));
  const [submitting, setSubmitting] = useState(false);
  const [formMsg, setFormMsg] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);
  const [deletingId, setDeletingId] = useState<number | null>(null);

  const fetchData = useCallback(async (silent = false) => {
    if (silent) setRefreshing(true);
    else setLoading(true);
    setError(null);
    try {
      const [accRes, hostRes, assignRes, refRes] = await Promise.all([
        api.getMeAccounts(),
        api.getMeHosts(),
        api.getMeAssignments(),
        api.getQuotaRefs().catch(() => null),
      ]);
      const accs = accRes.accounts || [];
      const hsts = hostRes.hosts || [];
      setAccounts(accs);
      setHosts(hsts);
      setAssignments(assignRes.assignments || []);
      if (refRes) setQuotaRefs(refRes);
      setHostId((prev) => prev || hsts[0]?.host_id || '');
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void fetchData(false);
  }, [fetchData]);

  useEffect(() => {
    if (refreshTick > 0) void fetchData(true);
  }, [refreshTick, fetchData]);

  const handleAssignSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setFormMsg(null);
    const vf = new Date(fromLocal).getTime();
    const vt = new Date(toLocal).getTime();
    const aid = Number.parseInt(accountId, 10);

    if (!hostId || !client || !Number.isFinite(aid) || aid <= 0) {
      setFormMsg({ kind: 'error', text: '请选择主机、客户端和目标账号' });
      return;
    }
    if (!Number.isFinite(vf) || !Number.isFinite(vt) || vt <= vf) {
      setFormMsg({ kind: 'error', text: '结束时间必须晚于开始时间' });
      return;
    }

    setSubmitting(true);
    try {
      const res = await api.createMeAssignment({
        host_id: hostId,
        client,
        valid_from: vf,
        valid_to: vt,
        account_id: aid,
      });
      setFormMsg({
        kind: 'info',
        text: `规则已保存，已将 ${formatInt(res.updated_events)} 条未知用量事件标记为手动归属。`,
      });
      await Promise.all([fetchData(true), refreshPersonalMeta()]);
    } catch (err) {
      setFormMsg({
        kind: 'error',
        text: err instanceof ApiError ? err.message : '保存失败',
      });
    } finally {
      setSubmitting(false);
    }
  };

  const handleDeleteAssignment = async (id: number) => {
    setDeletingId(id);
    try {
      await api.deleteMeAssignment(id);
      await Promise.all([fetchData(true), refreshPersonalMeta()]);
    } catch (err) {
      setFormMsg({
        kind: 'error',
        text: err instanceof ApiError ? err.message : '删除规则失败',
      });
    } finally {
      setDeletingId(null);
    }
  };

  const handleQuotaTierChange = async (acc: PersonalAccount, nextTier: string) => {
    setTierMsg(null);
    setSavingTierId(acc.id);
    try {
      const updated = await api.updateMeAccountQuotaTier(acc.id, nextTier);
      setAccounts((prev) =>
        prev.map((item) =>
          item.id === acc.id
            ? {
                ...item,
                quota_tier: updated.quota_tier,
                effective_quota_tier: updated.effective_quota_tier,
                quota_tier_source: updated.quota_tier_source,
              }
            : item,
        ),
      );
      const label = updated.effective_quota_tier
        ? tierLabelMap[updated.effective_quota_tier] || updated.effective_quota_tier
        : '未设置';
      setTierMsg({
        kind: 'info',
        text: `已更新账号「${acc.label}」套餐档位为：${label}${updated.quota_tier_source === 'auto' ? '（自动识别）' : ''}。`,
      });
    } catch (err) {
      setTierMsg({
        kind: 'error',
        text: err instanceof ApiError ? err.message : '更新套餐档位失败',
      });
    } finally {
      setSavingTierId(null);
    }
  };

  const accountMetaMap = useMemo(() => buildAccountMetaMap(accounts), [accounts]);
  const tierLabelMap = useMemo(() => buildTierLabelMap(quotaRefs), [quotaRefs]);
  const accountById = useMemo(() => {
    const map: Record<string, PersonalAccount> = {};
    for (const a of accounts) map[String(a.id)] = a;
    return map;
  }, [accounts]);

  const compatibleAccounts = useMemo(
    () => filterAccountsForClient(client, accounts),
    [client, accounts],
  );
  const noCompatibleHint = useMemo(() => getNoCompatibleAccountHint(client), [client]);

  useEffect(() => {
    setAccountId((prev) => {
      if (prev && compatibleAccounts.some((a) => String(a.id) === prev)) {
        return prev;
      }
      return compatibleAccounts[0] ? String(compatibleAccounts[0].id) : '';
    });
  }, [compatibleAccounts]);

  const invalidRuleCount = useMemo(
    () =>
      Math.max(
        meProfile?.invalid_assignments_count ?? 0,
        assignments.filter((r) => r.valid === false).length,
      ),
    [meProfile?.invalid_assignments_count, assignments],
  );
  const invalidAssignmentsNotice = useMemo(
    () => formatInvalidAssignmentsNotice(invalidRuleCount, meProfile?.invalid_manual_events_count),
    [invalidRuleCount, meProfile?.invalid_manual_events_count],
  );

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">账号与未知用量指定</h1>
          <p className="page-subtitle">
            查看本机采集到的 AI 登录账号与脱敏 API 账号，并将无法自动识别的未知用量指定到正确账号。
          </p>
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

      {error ? (
        <ErrorState error={error} onRetry={() => void fetchData(false)} />
      ) : loading ? (
        <PanelSkeleton rows={6} />
      ) : (
        <>
          {/* Accounts List */}
          <section className="panel">
            <div className="panel-header">
              <div>
                <h2 className="panel-title">已发现账号（{accounts.length}）</h2>
                <span className="text-caption">
                  未共享的登录账号可手动选择套餐档位或自动识别；正在共享的账号以所在拼车池的套餐档位为准。
                </span>
              </div>
              <Button component={Link} to="/me/shares" variant="default">
                管理共享
              </Button>
            </div>

            {tierMsg && (
              <div style={{ padding: '12px 16px 0' }}>
                <div className={`notice-bar ${tierMsg.kind === 'error' ? 'error' : 'info'}`}>
                  {tierMsg.text}
                </div>
              </div>
            )}

            {accounts.length === 0 ? (
              <div className="panel-empty">尚未发现任何账号，等待客户端上报。</div>
            ) : (
              <>
                <div className="data-table-wrap desktop-only-table">
                  <table className="data-table">
                    <thead>
                      <tr>
                        <th>账号</th>
                        <th>套餐档位</th>
                        <th>对应额度池</th>
                        <th className="right">近 7 天用量</th>
                        <th>最近使用 / 发现</th>
                        <th>当前共享状态</th>
                      </tr>
                    </thead>
                    <tbody className="tabular-nums">
                      {accounts.map((a) => {
                        const recentCost = formatUsageCost(a.recent_usage);
                        const qPools = a.quota_pools || [];
                        const activeShare = a.active_shares[0];
                        const isShared = Boolean(activeShare);
                        const poolTierLabel = activeShare?.pool_quota_tier
                          ? activeShare.pool_quota_tier_label ||
                            tierLabelMap[activeShare.pool_quota_tier] ||
                            activeShare.pool_quota_tier
                          : '未设置';
                        const providerTiers =
                          a.kind === 'login' ? tiersForProvider(quotaRefs, a.provider) : [];
                        const autoDetected =
                          !isShared && a.quota_tier_source === 'auto' && a.effective_quota_tier;
                        const autoLabel = autoDetected
                          ? tierLabelMap[a.effective_quota_tier!] || a.effective_quota_tier!
                          : '';
                        const ambiguousHint = !isShared
                          ? ambiguousTierHint(a.provider, a.plan_tier, a.effective_quota_tier)
                          : null;
                        return (
                          <tr key={a.id}>
                            <td>
                              <AccountDisplay
                                account={a}
                                metaMap={accountMetaMap}
                                showPlanTier={providerTiers.length === 0}
                              />
                            </td>
                            <td>
                              {isShared ? (
                                <div className="tier-select-cell">
                                  <span className="status-pill accent">
                                    随拼车池：{poolTierLabel}
                                  </span>
                                  <div className="table-meta">
                                    由「{activeShare.pool_name}」池管理员设置
                                  </div>
                                </div>
                              ) : providerTiers.length > 0 ? (
                                <div className="tier-select-cell">
                                  <Select
                                    size="sm"
                                    aria-label={`账号 ${a.label} 套餐档位`}
                                    value={a.quota_tier || ''}
                                    disabled={savingTierId === a.id}
                                    allowDeselect={false}
                                    data={[
                                      {
                                        value: '',
                                        label: autoLabel ? `自动（${autoLabel}）` : '未设置',
                                      },
                                      ...providerTiers.map((t) => ({
                                        value: t.id,
                                        label: t.label,
                                      })),
                                    ]}
                                    onChange={(val) => void handleQuotaTierChange(a, val ?? '')}
                                  />
                                  {autoDetected && (
                                    <div className="table-meta">已按观测档位自动带出</div>
                                  )}
                                  {ambiguousHint && (
                                    <div className="table-meta text-warn">{ambiguousHint}</div>
                                  )}
                                  {a.quota_tier_source === 'manual' && a.plan_tier && (
                                    <div className="table-meta">观测：{a.plan_tier}</div>
                                  )}
                                </div>
                              ) : a.kind === 'login' ? (
                                <span className="text-caption">
                                  {a.plan_tier ? `${a.plan_tier} · 暂无参考表` : '暂无参考表'}
                                </span>
                              ) : (
                                <span className="text-muted">—</span>
                              )}
                            </td>
                            <td>
                              <div className="account-badges-row">
                                {qPools.length > 0 ? (
                                  qPools.map((pool) => (
                                    <span key={pool} className="account-chip pool" title={pool}>
                                      {quotaPoolLabel(pool)}
                                    </span>
                                  ))
                                ) : (
                                  <span className="account-chip pool-none">
                                    {a.kind === 'api' ? '无官方额度池' : '暂无观测'}
                                  </span>
                                )}
                              </div>
                            </td>
                            <td className="right nowrap">
                              {a.recent_usage && a.recent_usage.events > 0 ? (
                                <>
                                  <div className="text-strong">
                                    {formatTokens(a.recent_usage.total_tokens)}
                                  </div>
                                  <div className="table-meta">{recentCost.text}</div>
                                </>
                              ) : (
                                <span className="text-muted">—</span>
                              )}
                            </td>
                            <td className="nowrap">
                              <div>
                                {a.last_used_at && a.last_used_at > 0
                                  ? formatRelativeTime(a.last_used_at)
                                  : '暂无使用'}
                              </div>
                              <div className="table-meta mono">
                                首：{formatDateTime(a.first_seen)}
                              </div>
                            </td>
                            <td>
                              {a.active_shares.length > 0 ? (
                                <div className="action-row">
                                  {a.active_shares.map((s) => (
                                    <Link
                                      key={s.share_id}
                                      to={`/pools/${encodeURIComponent(s.pool_id)}`}
                                      className="status-pill accent"
                                    >
                                      {s.pool_name}
                                    </Link>
                                  ))}
                                </div>
                              ) : !a.ever_shared ? (
                                <span className="status-pill delayed">新发现 · 未共享</span>
                              ) : (
                                <span className="status-pill neutral">未共享</span>
                              )}
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>

                <div className="mobile-only-cards" style={{ padding: 12 }}>
                  <div className="mobile-stack-list tabular-nums">
                    {accounts.map((a) => {
                      const recentCost = formatUsageCost(a.recent_usage);
                      const activeShare = a.active_shares[0];
                      const isShared = Boolean(activeShare);
                      const poolTierLabel = activeShare?.pool_quota_tier
                        ? activeShare.pool_quota_tier_label ||
                          tierLabelMap[activeShare.pool_quota_tier] ||
                          activeShare.pool_quota_tier
                        : '未设置';
                      const providerTiers =
                        a.kind === 'login' ? tiersForProvider(quotaRefs, a.provider) : [];
                      const autoDetected =
                        !isShared && a.quota_tier_source === 'auto' && a.effective_quota_tier;
                      const autoLabel = autoDetected
                        ? tierLabelMap[a.effective_quota_tier!] || a.effective_quota_tier!
                        : '';
                      const ambiguousHint = !isShared
                        ? ambiguousTierHint(a.provider, a.plan_tier, a.effective_quota_tier)
                        : null;
                      return (
                        <div key={a.id} className="mobile-stack-item">
                          <div className="mobile-stack-head">
                            <AccountDisplay
                              account={a}
                              metaMap={accountMetaMap}
                              showPlanTier={providerTiers.length === 0}
                              showQuotaPools
                            />
                          </div>
                          {isShared ? (
                            <div className="tier-select-cell">
                              <span className="status-pill accent">随拼车池：{poolTierLabel}</span>
                              <div className="text-caption">
                                由「{activeShare.pool_name}」池管理员设置
                              </div>
                            </div>
                          ) : (
                            providerTiers.length > 0 && (
                              <div className="tier-select-cell">
                                <Select
                                  size="sm"
                                  label="套餐档位"
                                  value={a.quota_tier || ''}
                                  disabled={savingTierId === a.id}
                                  allowDeselect={false}
                                  data={[
                                    {
                                      value: '',
                                      label: autoLabel ? `自动（${autoLabel}）` : '未设置',
                                    },
                                    ...providerTiers.map((t) => ({
                                      value: t.id,
                                      label: t.label,
                                    })),
                                  ]}
                                  onChange={(val) => void handleQuotaTierChange(a, val ?? '')}
                                />
                                {autoDetected && (
                                  <div className="text-caption">已按观测档位自动带出</div>
                                )}
                                {ambiguousHint && (
                                  <div className="text-caption text-warn">{ambiguousHint}</div>
                                )}
                              </div>
                            )
                          )}
                          <div className="action-row">
                            {a.active_shares.length > 0 ? (
                              a.active_shares.map((s) => (
                                <Link
                                  key={s.share_id}
                                  to={`/pools/${encodeURIComponent(s.pool_id)}`}
                                  className="status-pill accent"
                                >
                                  {s.pool_name}
                                </Link>
                              ))
                            ) : !a.ever_shared ? (
                              <span className="status-pill delayed">新发现 · 未共享</span>
                            ) : (
                              <span className="status-pill neutral">未共享</span>
                            )}
                          </div>
                          <div className="mobile-kv-grid">
                            <div>
                              <span className="mobile-kv-label">近 7 天:</span>
                              <span className="mono">
                                {a.recent_usage && a.recent_usage.events > 0
                                  ? `${formatTokens(a.recent_usage.total_tokens)} · ${recentCost.text}`
                                  : '无用量'}
                              </span>
                            </div>
                            <div>
                              <span className="mobile-kv-label">最近使用:</span>
                              {a.last_used_at && a.last_used_at > 0
                                ? formatRelativeTime(a.last_used_at)
                                : '暂无'}
                            </div>
                            <div>首：{formatDateTime(a.first_seen)}</div>
                            <div>近：{formatDateTime(a.last_seen)}</div>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </div>
              </>
            )}
          </section>

          {/* Unknown Usage Assignment */}
          <section className="panel">
            <div className="panel-header">
              <div className="action-row">
                <h2 className="panel-title">未知用量手动归属</h2>
                {meProfile && (
                  <span
                    className={`status-pill ${meProfile.unknown_events_count > 0 ? 'delayed' : 'online'}`}
                  >
                    当前未知事件：{formatInt(meProfile.unknown_events_count)} 条
                  </span>
                )}
              </div>
              <span className="text-caption">
                仅作用于 unknown 事件并标记 manual；后续补报的同区间未知事件同样生效
              </span>
            </div>

            <div className="panel-body-stack">
              {invalidAssignmentsNotice && (
                <div className="notice-bar warn" data-testid="invalid-assignments-notice">
                  <span>{invalidAssignmentsNotice}</span>
                </div>
              )}

              {hosts.length === 0 ? (
                <EmptyState
                  title="暂无法创建归属规则"
                  description="需要至少有一台已上报的主机后，才能将未知用量指定给对应厂商的账号。"
                />
              ) : (
                <>
                  <form onSubmit={handleAssignSubmit} className="form-grid">
                    <Select
                      label="主机"
                      data={hosts.map((h) => ({ value: h.host_id, label: h.hostname || h.host_id }))}
                      value={hostId}
                      onChange={(v) => setHostId(v ?? '')}
                      allowDeselect={false}
                    />
                    <Select
                      label="客户端"
                      data={[
                        { value: 'antigravity-cli', label: 'Antigravity CLI' },
                        { value: 'antigravity-app', label: 'Antigravity App' },
                        { value: 'codex', label: 'Codex' },
                        { value: 'claude-code', label: 'Claude Code' },
                      ]}
                      value={client}
                      onChange={(v) => setClient(v ?? 'claude-code')}
                      allowDeselect={false}
                    />
                    <Select
                      label="指定给账号"
                      placeholder={
                        compatibleAccounts.length === 0 ? '暂无厂商匹配的账号' : '选择账号'
                      }
                      disabled={compatibleAccounts.length === 0}
                      data={compatibleAccounts.map((a) => ({
                        value: String(a.id),
                        label: formatAccountDisplay(a, accountMetaMap),
                      }))}
                      value={accountId}
                      onChange={(v) => setAccountId(v ?? '')}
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
                    <TextInput
                      label="开始时间（本地）"
                      type="datetime-local"
                      value={fromLocal}
                      onChange={(e) => setFromLocal(e.currentTarget.value)}
                    />
                    <TextInput
                      label="结束时间（本地）"
                      type="datetime-local"
                      value={toLocal}
                      onChange={(e) => setToLocal(e.currentTarget.value)}
                    />
                    <div>
                      <Button
                        type="submit"
                        loading={submitting}
                        disabled={compatibleAccounts.length === 0 || !accountId}
                        fullWidth
                      >
                        应用归属规则
                      </Button>
                    </div>
                  </form>

                  {compatibleAccounts.length === 0 && (
                    <div className="notice-bar info" data-testid="no-compatible-account-hint">
                      <div>
                        <div className="text-strong">{noCompatibleHint.title}</div>
                        <div className="text-secondary">{noCompatibleHint.message}</div>
                      </div>
                    </div>
                  )}
                </>
              )}

              {formMsg && (
                <div className={`notice-bar ${formMsg.kind === 'error' ? 'error' : 'info'}`}>
                  {formMsg.text}
                </div>
              )}

              {/* Existing assignments */}
              <div>
                <div className="section-label">已有手动归属规则（{assignments.length}）</div>
                {assignments.length === 0 ? (
                  <div className="text-muted">暂无手动归属规则。</div>
                ) : (
                  <>
                    <div className="data-table-wrap desktop-only-table data-table-framed">
                      <table className="data-table">
                        <thead>
                          <tr>
                            <th>主机</th>
                            <th>客户端</th>
                            <th>时间区间（本地）</th>
                            <th>指定账号</th>
                            <th>创建时间</th>
                            <th className="right">操作</th>
                          </tr>
                        </thead>
                        <tbody className="tabular-nums">
                          {assignments.map((r) => {
                            const matchedAcc = accounts.find((a) => a.id === r.account_id);
                            const accSrc = matchedAcc ?? {
                              account_key: r.account_key,
                              label: r.account_label,
                              provider: r.provider,
                              kind: r.kind,
                            };
                            const invalid = r.valid === false;
                            const invalidBadge = invalid ? (
                              <span
                                className="status-pill offline"
                                data-testid="assignment-invalid-badge"
                              >
                                {r.invalid_reason === 'api_not_supported'
                                  ? '已失效 · 不支持 API'
                                  : '已失效 · 厂商不匹配'}
                              </span>
                            ) : undefined;
                            return (
                              <tr key={r.id}>
                                <td className="mono">
                                  {hosts.find((h) => h.host_id === r.host_id)?.hostname || r.host_id}
                                </td>
                                <td>{clientLabel(r.client)}</td>
                                <td className="nowrap mono">
                                  {formatDateTime(r.valid_from)} ~ {formatDateTime(r.valid_to)}
                                </td>
                                <td>
                                  <AccountDisplay
                                    account={accSrc}
                                    metaMap={accountMetaMap}
                                    extraBadges={invalidBadge}
                                  />
                                </td>
                                <td className="nowrap mono text-caption">
                                  {formatDateTime(r.created_at)}
                                </td>
                                <td className="right">
                                  <Button
                                    variant="subtle"
                                    color="red"
                                    loading={deletingId === r.id}
                                    leftSection={<Trash2 size={15} />}
                                    onClick={() => void handleDeleteAssignment(r.id)}
                                  >
                                    {invalid ? '删除失效规则' : '删除并还原'}
                                  </Button>
                                </td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>

                    <div className="mobile-only-cards mobile-stack-list tabular-nums">
                      {assignments.map((r) => {
                        const matchedAcc = accounts.find((a) => a.id === r.account_id);
                        const accSrc = matchedAcc ?? {
                          account_key: r.account_key,
                          label: r.account_label,
                          provider: r.provider,
                          kind: r.kind,
                        };
                        const invalid = r.valid === false;
                        const invalidBadge = invalid ? (
                          <span
                            className="status-pill offline"
                            data-testid="assignment-invalid-badge"
                          >
                            {r.invalid_reason === 'api_not_supported'
                              ? '已失效 · 不支持 API'
                              : '已失效 · 厂商不匹配'}
                          </span>
                        ) : undefined;
                        return (
                          <div key={r.id} className="mobile-stack-item">
                            <div className="mobile-stack-head">
                              <AccountDisplay
                                account={accSrc}
                                metaMap={accountMetaMap}
                                extraBadges={invalidBadge}
                              />
                              <Button
                                variant="subtle"
                                color="red"
                                loading={deletingId === r.id}
                                onClick={() => void handleDeleteAssignment(r.id)}
                              >
                                删除
                              </Button>
                            </div>
                            <div className="text-secondary">
                              {hosts.find((h) => h.host_id === r.host_id)?.hostname || r.host_id} · {clientLabel(r.client)}
                            </div>
                            <div className="text-caption mono">
                              {formatDateTime(r.valid_from)} ~ {formatDateTime(r.valid_to)}
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </>
                )}
              </div>
            </div>
          </section>
        </>
      )}
    </div>
  );
}
