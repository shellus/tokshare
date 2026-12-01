import React, { useCallback, useEffect, useState } from 'react';
import { Button, Select, TextInput } from '@mantine/core';
import { Link } from 'react-router-dom';
import { RefreshCw, Trash2 } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type { AccountAssignment, PersonalAccount, PersonalHost } from '../../api/types';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import {
  clientLabel,
  formatDateTime,
  formatInt,
  providerLabel,
} from '../../utils/format';
import {
  buildAccountDisplayMap,
  formatAccountDisplay,
} from '../../utils/accountLabel';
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
      const [accRes, hostRes, assignRes] = await Promise.all([
        api.getMeAccounts(),
        api.getMeHosts(),
        api.getMeAssignments(),
      ]);
      const accs = accRes.accounts || [];
      const hsts = hostRes.hosts || [];
      setAccounts(accs);
      setHosts(hsts);
      setAssignments(assignRes.assignments || []);
      setHostId((prev) => prev || hsts[0]?.host_id || '');
      setAccountId((prev) => prev || (accs[0] ? String(accs[0].id) : ''));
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

  const accountDisplayMap = buildAccountDisplayMap(accounts);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">账号与未知用量指定</h1>
          <p className="page-subtitle">
            查看本机采集到的 AI 登录账号与脱敏 API 账号，并将无法自动识别的未知用量指定到正确账号。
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

      {error ? (
        <ErrorState error={error} onRetry={() => void fetchData(false)} />
      ) : loading ? (
        <PanelSkeleton rows={6} />
      ) : (
        <>
          {/* Accounts List */}
          <section className="panel">
            <div className="panel-header">
              <span style={{ fontWeight: 600, fontSize: 14 }}>已发现账号（{accounts.length}）</span>
              <Button component={Link} to="/me/shares" size="xs" variant="default">
                管理共享
              </Button>
            </div>

            {accounts.length === 0 ? (
              <div style={{ padding: 20, textAlign: 'center', fontSize: 13, color: 'var(--text-muted)' }}>
                尚未发现任何账号，等待客户端上报。
              </div>
            ) : (
              <>
                <div className="data-table-wrap desktop-only-table">
                  <table className="data-table">
                    <thead>
                      <tr>
                        <th>账号</th>
                        <th>提供方 / 类型</th>
                        <th>档位</th>
                        <th>首次 / 最近活跃</th>
                        <th>当前共享状态</th>
                      </tr>
                    </thead>
                    <tbody className="tabular-nums">
                      {accounts.map((a) => (
                        <tr key={a.id}>
                          <td>
                            <div style={{ fontWeight: 600 }}>
                              {formatAccountDisplay(a.key, accountDisplayMap, a.label)}
                            </div>
                          </td>
                          <td style={{ whiteSpace: 'nowrap' }}>
                            {providerLabel(a.provider)} · {a.kind === 'api' ? 'API' : '登录'}
                          </td>
                          <td>{a.plan_tier || '—'}</td>
                          <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                            <div>首：{formatDateTime(a.first_seen)}</div>
                            <div style={{ color: 'var(--text-muted)' }}>近：{formatDateTime(a.last_seen)}</div>
                          </td>
                          <td>
                            {a.active_shares.length > 0 ? (
                              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
                                {a.active_shares.map((s) => (
                                  <Link
                                    key={s.share_id}
                                    to={`/pool/${encodeURIComponent(s.pool_id)}`}
                                    className="status-pill accent"
                                    style={{ textDecoration: 'none' }}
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
                      ))}
                    </tbody>
                  </table>
                </div>
                <div className="mobile-only-cards mobile-stack-list tabular-nums">
                  {accounts.map((a) => (
                    <div key={a.id} className="mobile-stack-item">
                      <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
                        <strong style={{ fontSize: 13, wordBreak: 'break-all' }}>
                          {formatAccountDisplay(a.key, accountDisplayMap, a.label)}
                        </strong>
                        {a.active_shares.length > 0 ? (
                          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 4 }}>
                            {a.active_shares.map((s) => (
                              <Link
                                key={s.share_id}
                                to={`/pool/${encodeURIComponent(s.pool_id)}`}
                                className="status-pill accent"
                                style={{ textDecoration: 'none' }}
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
                      </div>
                      <div className="mobile-kv-grid">
                        <div>
                          {providerLabel(a.provider)} · {a.kind === 'api' ? 'API' : '登录'}
                        </div>
                        <div>档位：{a.plan_tier || '—'}</div>
                        <div>首：{formatDateTime(a.first_seen)}</div>
                        <div>近：{formatDateTime(a.last_seen)}</div>
                      </div>
                    </div>
                  ))}
                </div>
              </>
            )}
          </section>

          {/* Unknown Usage Assignment */}
          <section className="panel">
            <div className="panel-header">
              <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                <span style={{ fontWeight: 600, fontSize: 14 }}>未知用量手动归属</span>
                {meProfile && (
                  <span
                    className={`status-pill ${meProfile.unknown_events_count > 0 ? 'delayed' : 'online'}`}
                  >
                    当前未知事件：{formatInt(meProfile.unknown_events_count)} 条
                  </span>
                )}
              </div>
              <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                仅作用于 unknown 事件，标记为 manual；后续补报的同区间未知事件同样生效
              </span>
            </div>

            <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
              {hosts.length === 0 || accounts.length === 0 ? (
                <EmptyState
                  title="暂无法创建归属规则"
                  description="需要至少有一台已上报的主机和一个已知账号后，才能将未知用量指定给对应账号。"
                />
              ) : (
                <form
                  onSubmit={handleAssignSubmit}
                  style={{
                    display: 'grid',
                    gridTemplateColumns: 'repeat(auto-fit, minmax(180px, 1fr))',
                    gap: 10,
                    alignItems: 'end',
                  }}
                >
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
                    data={accounts.map((a) => ({
                      value: String(a.id),
                      label: formatAccountDisplay(a.key, accountDisplayMap, a.label),
                    }))}
                    value={accountId}
                    onChange={(v) => setAccountId(v ?? '')}
                    allowDeselect={false}
                    searchable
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
                  <Button type="submit" loading={submitting}>
                    应用归属规则
                  </Button>
                </form>
              )}

              {formMsg && (
                <div className={`notice-bar ${formMsg.kind === 'error' ? 'error' : 'info'}`}>
                  {formMsg.text}
                </div>
              )}

              {/* Existing assignments */}
              <div>
                <div style={{ fontSize: 12.5, fontWeight: 600, marginBottom: 8 }}>
                  已有手动归属规则（{assignments.length}）
                </div>
                {assignments.length === 0 ? (
                  <div style={{ fontSize: 13, color: 'var(--text-muted)' }}>暂无手动归属规则。</div>
                ) : (
                  <>
                    <div
                      className="data-table-wrap desktop-only-table"
                      style={{ border: '1px solid var(--border-subtle)', borderRadius: 5 }}
                    >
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
                            const accLabel = formatAccountDisplay(
                              matchedAcc?.key,
                              accountDisplayMap,
                              r.account_label,
                            );
                            return (
                              <tr key={r.id}>
                                <td className="mono" style={{ fontSize: 12 }}>
                                  {hosts.find((h) => h.host_id === r.host_id)?.hostname || r.host_id}
                                </td>
                                <td>{clientLabel(r.client)}</td>
                                <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                                  {formatDateTime(r.valid_from)} ~ {formatDateTime(r.valid_to)}
                                </td>
                                <td style={{ fontWeight: 500 }}>{accLabel}</td>
                                <td style={{ whiteSpace: 'nowrap', fontSize: 12.5, color: 'var(--text-muted)' }}>
                                  {formatDateTime(r.created_at)}
                                </td>
                                <td className="right">
                                  <Button
                                    size="xs"
                                    variant="subtle"
                                    color="red"
                                    loading={deletingId === r.id}
                                    leftSection={<Trash2 size={13} />}
                                    onClick={() => void handleDeleteAssignment(r.id)}
                                  >
                                    删除并还原
                                  </Button>
                                </td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>
                    <div
                      className="mobile-only-cards mobile-stack-list tabular-nums"
                      style={{ border: '1px solid var(--border-subtle)', borderRadius: 5 }}
                    >
                      {assignments.map((r) => {
                        const matchedAcc = accounts.find((a) => a.id === r.account_id);
                        const accLabel = formatAccountDisplay(
                          matchedAcc?.key,
                          accountDisplayMap,
                          r.account_label,
                        );
                        return (
                          <div key={r.id} className="mobile-stack-item">
                            <div style={{ display: 'flex', justifyContent: 'space-between', gap: 8, alignItems: 'center' }}>
                              <strong style={{ fontSize: 13, wordBreak: 'break-all' }}>{accLabel}</strong>
                              <Button
                                size="xs"
                                variant="subtle"
                                color="red"
                                loading={deletingId === r.id}
                                onClick={() => void handleDeleteAssignment(r.id)}
                              >
                                删除
                              </Button>
                            </div>
                            <div style={{ fontSize: 12, color: 'var(--text-secondary)' }}>
                              {hosts.find((h) => h.host_id === r.host_id)?.hostname || r.host_id} · {clientLabel(r.client)}
                            </div>
                            <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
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
