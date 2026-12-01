import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Select } from '@mantine/core';
import { Link } from 'react-router-dom';
import { RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type { PoolHost, PoolMember } from '../../api/types';
import {
  EmptyState,
  ErrorState,
  KeywordFilterInput,
  PanelSkeleton,
} from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import {
  formatClockOffset,
  formatDateTime,
  formatInt,
  formatRelativeTime,
  formatTokens,
  formatUsageCost,
  onlineStatusLabel,
} from '../../utils/format';
import { getMemberColor } from '../../utils/memberColors';
import { usePoolOutlet } from './PoolLayout';

const POOL_MEMBERS_SCHEMA = {
  defaults: {
    status: '',
    member_id: '',
    q: '',
  },
  validate: {
    status: (v: string) => (['online', 'delayed', 'offline'].includes(v) ? v : null),
  },
};

export default function PoolMembersPage() {
  const { poolId, poolInfo, refreshTick } = usePoolOutlet();
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState(
    `tokshare:pool:${poolId}:members:v1`,
    POOL_MEMBERS_SCHEMA,
  );

  const [members, setMembers] = useState<PoolMember[]>([]);
  const [hosts, setHosts] = useState<PoolHost[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const fetchData = useCallback(
    async (silent = false) => {
      if (silent) setRefreshing(true);
      else setLoading(true);
      setError(null);
      try {
        const [memRes, hostRes] = await Promise.all([
          api.getPoolMembers(poolId),
          api.getPoolHosts(poolId),
        ]);
        setMembers(memRes.members || []);
        setHosts(hostRes.hosts || []);
      } catch (err) {
        setError(err);
      } finally {
        setLoading(false);
        setRefreshing(false);
      }
    },
    [poolId],
  );

  useEffect(() => {
    void fetchData(false);
  }, [fetchData]);

  useEffect(() => {
    if (refreshTick > 0) void fetchData(true);
  }, [refreshTick, fetchData]);

  const filteredHosts = useMemo(() => {
    const q = filters.q.toLowerCase();
    return hosts.filter((h) => {
      if (filters.status && h.online_status !== filters.status) return false;
      if (filters.member_id && h.user_id !== filters.member_id) return false;
      if (q) {
        const hay = `${h.nickname} ${h.hostname} ${h.host_id} ${h.os} ${h.arch}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [hosts, filters]);

  const base = `/pool/${encodeURIComponent(poolId)}`;

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">{poolInfo.name} · 成员与主机</h1>
          <p className="page-subtitle">
            主机列表仅包含在本池产生过共享用量的机器；「最后心跳」与「最后共享用量」分开显示，空闲不等于离线。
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
          {/* Members Section */}
          <section className="panel">
            <div className="panel-header">
              <span style={{ fontWeight: 600, fontSize: 14 }}>池成员（{members.length}）</span>
              <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                点击成员可前往总览查看其共享用量
              </span>
            </div>
            {members.length === 0 ? (
              <div style={{ padding: 20, textAlign: 'center', fontSize: 13, color: 'var(--text-muted)' }}>
                暂无成员加入此拼车池
              </div>
            ) : (
              <>
                <div className="desktop-only-table data-table-wrap">
                  <table className="data-table">
                    <thead>
                      <tr>
                        <th>成员昵称</th>
                        <th>状态</th>
                        <th className="right">共享中账号</th>
                        <th>最后共享用量</th>
                        <th>加入 / 退出时间</th>
                        <th className="right">共享总 Token</th>
                        <th className="right">折算费用</th>
                      </tr>
                    </thead>
                    <tbody className="tabular-nums">
                      {members.map((m) => {
                        const c = formatUsageCost(m.usage);
                        return (
                          <tr key={m.user_id}>
                            <td>
                              <Link
                                to={`${base}?member_id=${encodeURIComponent(m.user_id)}`}
                                style={{
                                  display: 'inline-flex',
                                  alignItems: 'center',
                                  gap: 7,
                                  fontWeight: 600,
                                  color: 'var(--text-primary)',
                                  textDecoration: 'none',
                                }}
                              >
                                <span
                                  style={{
                                    width: 9,
                                    height: 9,
                                    borderRadius: 2,
                                    background: getMemberColor(m.user_id),
                                  }}
                                />
                                {m.nickname}
                              </Link>
                            </td>
                            <td>
                              <span className={`status-pill ${m.active ? 'online' : 'neutral'}`}>
                                {m.active ? '活跃' : '已退出'}
                              </span>
                            </td>
                            <td className="right">{formatInt(m.active_share_count)}</td>
                            <td style={{ whiteSpace: 'nowrap' }}>
                              <div>{m.last_shared_event_at ? formatRelativeTime(m.last_shared_event_at) : '暂无'}</div>
                              <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                                {m.last_shared_event_at ? formatDateTime(m.last_shared_event_at) : '—'}
                              </div>
                            </td>
                            <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                              <div>入：{formatDateTime(m.joined_at)}</div>
                              {m.left_at && (
                                <div style={{ color: 'var(--text-muted)' }}>退：{formatDateTime(m.left_at)}</div>
                              )}
                            </td>
                            <td className="right" style={{ fontWeight: 600 }}>
                              {formatTokens(m.usage.total_tokens)}
                            </td>
                            <td className="right">
                              <div>{c.text}</div>
                              {c.note && <div style={{ fontSize: 11, color: 'var(--text-muted)' }}>{c.note}</div>}
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>

                <div className="mobile-only-cards" style={{ padding: 10 }}>
                  <div className="mobile-stack-list tabular-nums">
                    {members.map((m) => {
                      const c = formatUsageCost(m.usage);
                      return (
                        <div key={m.user_id} className="mobile-stack-item">
                          <div className="mobile-stack-head">
                            <Link
                              to={`${base}?member_id=${encodeURIComponent(m.user_id)}`}
                              style={{
                                display: 'inline-flex',
                                alignItems: 'center',
                                gap: 6,
                                fontWeight: 600,
                                color: 'var(--text-primary)',
                                textDecoration: 'none',
                              }}
                            >
                              <span
                                style={{
                                  width: 9,
                                  height: 9,
                                  borderRadius: 2,
                                  background: getMemberColor(m.user_id),
                                }}
                              />
                              {m.nickname}
                            </Link>
                            <span className={`status-pill ${m.active ? 'online' : 'neutral'}`}>
                              {m.active ? '活跃' : '已退出'}
                            </span>
                          </div>
                          <div className="mobile-kv-grid">
                            <div>
                              <span className="mobile-kv-label">折算费用:</span>
                              <strong>{c.text}</strong>
                            </div>
                            <div>
                              <span className="mobile-kv-label">总 Token:</span>
                              {formatTokens(m.usage.total_tokens)}
                            </div>
                            <div>
                              <span className="mobile-kv-label">最后共享用量:</span>
                              {m.last_shared_event_at ? formatRelativeTime(m.last_shared_event_at) : '暂无'}
                            </div>
                            <div>
                              <span className="mobile-kv-label">共享账号:</span>
                              {formatInt(m.active_share_count)} 个
                            </div>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </div>
              </>
            )}
          </section>

          {/* Hosts Filter + Table */}
          <div className="filter-bar">
            <Select
              label="在线状态"
              data={[
                { value: '', label: '全部状态' },
                { value: 'online', label: '在线' },
                { value: 'delayed', label: '延迟' },
                { value: 'offline', label: '离线' },
              ]}
              value={filters.status}
              onChange={(v) => setFilters({ status: v ?? '' })}
              style={{ width: 125 }}
              allowDeselect={false}
            />
            <Select
              label="所属成员"
              data={[
                { value: '', label: '全部成员' },
                ...members.map((m) => ({ value: m.user_id, label: m.nickname })),
              ]}
              value={filters.member_id}
              onChange={(v) => setFilters({ member_id: v ?? '' })}
              style={{ width: 140 }}
              allowDeselect={false}
            />
            <KeywordFilterInput
              label="搜索主机（回车确认）"
              placeholder="主机名 / host_id / 成员"
              value={filters.q}
              onCommit={(v) => setFilters({ q: v })}
              width={210}
            />
            {hasActiveFilters && (
              <Button
                size="xs"
                variant="subtle"
                color="gray"
                leftSection={<X size={13} />}
                onClick={clearFilters}
              >
                清除筛选
              </Button>
            )}
          </div>

          {filteredHosts.length === 0 ? (
            <EmptyState
              title={hosts.length === 0 ? '尚无产生过共享用量的主机' : '没有符合当前筛选的主机'}
              description="仅在该池中产生过至少一条共享事件的主机才会展示，不会暴露成员未共享的主机活动。"
            />
          ) : (
            <section className="panel">
              <div className="panel-header">
                <span style={{ fontWeight: 600, fontSize: 14 }}>共享主机状态（{filteredHosts.length}）</span>
              </div>

              <div className="desktop-only-table data-table-wrap">
                <table className="data-table">
                  <thead>
                    <tr>
                      <th>成员</th>
                      <th>主机 / 平台</th>
                      <th>状态</th>
                      <th>最后心跳</th>
                      <th>最后共享用量</th>
                      <th>客户端版本</th>
                      <th>时钟偏差</th>
                    </tr>
                  </thead>
                  <tbody className="tabular-nums">
                    {filteredHosts.map((h) => (
                      <tr key={`${h.user_id}:${h.host_id}`}>
                        <td>
                          <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontWeight: 500 }}>
                            <span
                              style={{
                                width: 8,
                                height: 8,
                                borderRadius: 2,
                                background: getMemberColor(h.user_id),
                              }}
                            />
                            {h.nickname}
                          </span>
                        </td>
                        <td>
                          <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                            <span style={{ fontWeight: 600 }}>{h.hostname || h.host_id}</span>
                            {h.duplicate_host && <span className="status-pill delayed">重复 host_id</span>}
                          </div>
                          <div className="mono" style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                            {h.host_id} · {h.os}/{h.arch}
                          </div>
                        </td>
                        <td>
                          <span className={`status-pill ${h.online_status}`}>
                            <span className="status-dot" />
                            {onlineStatusLabel(h.online_status)}
                          </span>
                        </td>
                        <td style={{ whiteSpace: 'nowrap' }}>
                          <div>{formatRelativeTime(h.last_heartbeat)}</div>
                          <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                            {formatDateTime(h.last_heartbeat, true)}
                          </div>
                        </td>
                        <td style={{ whiteSpace: 'nowrap' }}>
                          <div>{formatRelativeTime(h.last_shared_event_at)}</div>
                          <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                            {formatDateTime(h.last_shared_event_at, true)}
                          </div>
                        </td>
                        <td style={{ whiteSpace: 'nowrap' }}>
                          <div className="mono" style={{ fontSize: 12.5 }}>
                            {h.agent_version || '—'} ({h.channel || 'stable'})
                          </div>
                          <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                            升级：{h.update_status || 'ok'}
                          </div>
                        </td>
                        <td style={{ whiteSpace: 'nowrap' }}>
                          <span className={h.clock_skew_warning ? 'status-pill delayed' : 'mono'}>
                            {formatClockOffset(h.clock_offset)}
                          </span>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>

              <div className="mobile-only-cards" style={{ padding: 10 }}>
                <div className="mobile-stack-list tabular-nums">
                  {filteredHosts.map((h) => (
                    <div key={`${h.user_id}:${h.host_id}`} className="mobile-stack-item">
                      <div className="mobile-stack-head">
                        <div style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontWeight: 600 }}>
                          <span
                            style={{
                              width: 8,
                              height: 8,
                              borderRadius: 2,
                              background: getMemberColor(h.user_id),
                            }}
                          />
                          <span>{h.nickname} / {h.hostname || h.host_id}</span>
                        </div>
                        <span className={`status-pill ${h.online_status}`}>
                          <span className="status-dot" />
                          {onlineStatusLabel(h.online_status)}
                        </span>
                      </div>
                      <div className="mobile-kv-grid">
                        <div>
                          <span className="mobile-kv-label">最后心跳:</span>
                          {formatRelativeTime(h.last_heartbeat)}
                        </div>
                        <div>
                          <span className="mobile-kv-label">最后共享用量:</span>
                          {formatRelativeTime(h.last_shared_event_at)}
                        </div>
                        <div>
                          <span className="mobile-kv-label">平台版本:</span>
                          <span className="mono">{h.os}/{h.arch} {h.agent_version}</span>
                        </div>
                        <div>
                          <span className="mobile-kv-label">时钟偏差:</span>
                          <span className={h.clock_skew_warning ? 'status-pill delayed' : 'mono'}>
                            {formatClockOffset(h.clock_offset)}
                          </span>
                        </div>
                      </div>
                      {h.duplicate_host && (
                        <div>
                          <span className="status-pill delayed">检测到重复 host_id</span>
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            </section>
          )}
        </>
      )}
    </div>
  );
}
