import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Select } from '@mantine/core';
import { RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type { PersonalHost } from '../../api/types';
import {
  EmptyState,
  ErrorState,
  KeywordFilterInput,
  PanelSkeleton,
} from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import {
  clientLabel,
  formatClockOffset,
  formatDateTime,
  formatInt,
  formatRelativeTime,
  onlineStatusLabel,
} from '../../utils/format';
import { usePersonalOutlet } from './PersonalLayout';

const HOSTS_SCHEMA = {
  defaults: {
    status: '',
    q: '',
  },
  validate: {
    status: (v: string) => (['online', 'delayed', 'offline'].includes(v) ? v : null),
  },
};

export default function PersonalHostsPage() {
  const { refreshTick } = usePersonalOutlet();
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState(
    'tokshare:me:hosts:v1',
    HOSTS_SCHEMA,
  );

  const [hosts, setHosts] = useState<PersonalHost[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const fetchHosts = useCallback(async (silent = false) => {
    if (silent) setRefreshing(true);
    else setLoading(true);
    setError(null);
    try {
      const res = await api.getMeHosts();
      setHosts(res.hosts || []);
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void fetchHosts(false);
  }, [fetchHosts]);

  useEffect(() => {
    if (refreshTick > 0) void fetchHosts(true);
  }, [refreshTick, fetchHosts]);

  const filtered = useMemo(() => {
    const q = filters.q.toLowerCase();
    return hosts.filter((h) => {
      if (filters.status && h.online_status !== filters.status) return false;
      if (q) {
        const hay = `${h.hostname} ${h.host_id} ${h.os} ${h.arch} ${h.agent_version}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [hosts, filters]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">我的主机</h1>
          <p className="page-subtitle">
            在线状态仅按最后心跳判定（3 分钟内在线，3～10 分钟延迟，超过 10 分钟离线）；「最后心跳」与「最后用量」分开记录，空闲不等于离线。
          </p>
        </div>
        <Button
          size="xs"
          variant="default"
          loading={refreshing}
          leftSection={<RefreshCw size={13} />}
          onClick={() => void fetchHosts(true)}
        >
          刷新
        </Button>
      </div>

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
          style={{ width: 130 }}
          allowDeselect={false}
        />
        <KeywordFilterInput
          label="搜索主机（回车确认）"
          placeholder="主机名 / host_id / 系统"
          value={filters.q}
          onCommit={(v) => setFilters({ q: v })}
          width={220}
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

      {error ? (
        <ErrorState error={error} onRetry={() => void fetchHosts(false)} />
      ) : loading ? (
        <PanelSkeleton rows={5} />
      ) : filtered.length === 0 ? (
        <EmptyState
          title={hosts.length === 0 ? '尚未有主机上报' : '没有匹配当前筛选条件的主机'}
          description={
            hosts.length === 0
              ? '在任意机器上安装 tokshare 客户端并填入你的个人 KEY 后，主机将自动出现在此处。'
              : '可尝试清除筛选条件查看全部主机。'
          }
        />
      ) : (
        <section className="panel">
          <div className="desktop-only-table data-table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>主机 / 平台</th>
                  <th>状态</th>
                  <th>最后心跳</th>
                  <th>最后用量</th>
                  <th>版本与升级</th>
                  <th>时钟偏差</th>
                  <th>上报与解析健康</th>
                </tr>
              </thead>
              <tbody className="tabular-nums">
                {filtered.map((h) => {
                  const parseErrEntries = Object.entries(h.parse_errors || {}).filter(([, n]) => n > 0);
                  return (
                    <tr key={h.host_id}>
                      <td>
                        <div style={{ fontWeight: 600 }}>{h.hostname || '(未命名主机)'}</div>
                        <div className="mono" style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                          {h.host_id} · {h.os}/{h.arch}
                        </div>
                      </td>
                      <td>
                        <span className={`status-pill ${h.online_status}`}>
                          <span className="status-dot" />
                          {onlineStatusLabel(h.online_status)}
                        </span>
                        {h.backfilling && (
                          <div style={{ marginTop: 4 }}>
                            <span className="status-pill accent">历史补录中</span>
                          </div>
                        )}
                      </td>
                      <td style={{ whiteSpace: 'nowrap' }}>
                        <div>{formatRelativeTime(h.last_heartbeat)}</div>
                        <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                          {formatDateTime(h.last_heartbeat, true)}
                        </div>
                      </td>
                      <td style={{ whiteSpace: 'nowrap' }}>
                        <div>{h.last_event_at ? formatRelativeTime(h.last_event_at) : '暂无用量'}</div>
                        <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                          {h.last_event_at ? formatDateTime(h.last_event_at, true) : '—'}
                        </div>
                      </td>
                      <td style={{ whiteSpace: 'nowrap' }}>
                        <div className="mono" style={{ fontSize: 12.5 }}>
                          {h.agent_version || '—'} ({h.channel || 'stable'})
                        </div>
                        <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                          升级状态：{h.update_status || 'ok'}
                        </div>
                      </td>
                      <td style={{ whiteSpace: 'nowrap' }}>
                        <span className={h.clock_skew_warning ? 'status-pill delayed' : 'mono'}>
                          {formatClockOffset(h.clock_offset)}
                        </span>
                        {h.clock_skew_warning && (
                          <div style={{ fontSize: 11, color: 'var(--status-delayed)', marginTop: 2 }}>
                            超过 2 分钟，已自动校正时间
                          </div>
                        )}
                      </td>
                      <td>
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 2, fontSize: 12 }}>
                          <span>
                            待确认：{formatInt(h.pending)} · 已更正：{formatInt(h.corrected_count)} · 被拒：
                            <strong
                              style={{
                                color: h.rejected_count > 0 ? 'var(--status-offline)' : 'var(--text-primary)',
                              }}
                            >
                              {formatInt(h.rejected_count)}
                            </strong>
                          </span>
                          {parseErrEntries.length > 0 && (
                            <span style={{ color: 'var(--status-delayed)' }}>
                              解析失败：
                              {parseErrEntries.map(([c, n]) => `${clientLabel(c)} ${n}`).join(' / ')}
                            </span>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          <div className="mobile-only-cards" style={{ padding: 10 }}>
            <div className="mobile-stack-list tabular-nums">
              {filtered.map((h) => {
                const parseErrEntries = Object.entries(h.parse_errors || {}).filter(([, n]) => n > 0);
                return (
                  <div key={h.host_id} className="mobile-stack-item">
                    <div className="mobile-stack-head">
                      <div>
                        <div style={{ fontWeight: 600 }}>{h.hostname || '(未命名主机)'}</div>
                        <div className="mono" style={{ fontSize: 11, color: 'var(--text-muted)' }}>
                          {h.os}/{h.arch} · {h.agent_version || '—'} ({h.channel || 'stable'})
                        </div>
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
                        <span className="mobile-kv-label">最后用量:</span>
                        {h.last_event_at ? formatRelativeTime(h.last_event_at) : '暂无'}
                      </div>
                      <div>
                        <span className="mobile-kv-label">时钟偏差:</span>
                        <span className={h.clock_skew_warning ? 'status-pill delayed' : 'mono'}>
                          {formatClockOffset(h.clock_offset)}
                        </span>
                      </div>
                      <div>
                        <span className="mobile-kv-label">待确认/被拒:</span>
                        {formatInt(h.pending)} / {formatInt(h.rejected_count)}
                      </div>
                    </div>
                    {parseErrEntries.length > 0 && (
                      <div style={{ fontSize: 11.5, color: 'var(--status-delayed)' }}>
                        解析失败：{parseErrEntries.map(([c, n]) => `${clientLabel(c)} ${n}`).join(' / ')}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          </div>
        </section>
      )}
    </div>
  );
}
