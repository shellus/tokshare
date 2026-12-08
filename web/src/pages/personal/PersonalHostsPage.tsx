import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Collapse, Select } from '@mantine/core';
import { Plus, RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type { PersonalHost } from '../../api/types';
import { AddMachinePanel } from '../../components/AddMachinePanel';
import { DiagnosticsBadge, HostDiagnosticsModal } from '../../components/HostDiagnostics';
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
  const [addOpen, setAddOpen] = useState(false);
  const [userToggledAdd, setUserToggledAdd] = useState(false);
  const [diagHostId, setDiagHostId] = useState<string | null>(null);
  const diagHost = hosts.find((h) => h.host_id === diagHostId) || null;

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

  // 尚无主机时自动展开“添加机器”面板
  useEffect(() => {
    if (!loading && !error && hosts.length === 0 && !userToggledAdd) {
      setAddOpen(true);
    }
  }, [loading, error, hosts.length, userToggledAdd]);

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

  const toggleAddPanel = () => {
    setUserToggledAdd(true);
    setAddOpen((v) => !v);
  };

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">我的主机</h1>
          <p className="page-subtitle">
            在线状态仅按最后心跳判定（3 分钟内在线，3～10 分钟延迟，超过 10 分钟离线）；「最后心跳」与「最后用量」分开记录，空闲不等于离线。
          </p>
        </div>
        <div className="action-row">
          <Button
            size="sm"
            leftSection={<Plus size={16} />}
            onClick={toggleAddPanel}
          >
            {addOpen ? '收起添加机器' : '添加机器'}
          </Button>
          <Button
            variant="default"
            loading={refreshing}
            leftSection={<RefreshCw size={15} />}
            onClick={() => void fetchHosts(true)}
          >
            刷新
          </Button>
        </div>
      </div>

      {/* Expandable zero-input Add Machine panel */}
      <Collapse in={addOpen}>
        <AddMachinePanel
          hosts={hosts}
          refreshTick={refreshTick}
          onMachineOnline={() => void fetchHosts(true)}
          onClose={() => {
            setUserToggledAdd(true);
            setAddOpen(false);
          }}
        />
      </Collapse>

      {hosts.length > 0 && (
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
            style={{ width: 150, maxWidth: '100%' }}
            allowDeselect={false}
          />
          <KeywordFilterInput
            label="搜索主机（回车确认）"
            placeholder="主机名 / host_id / 系统"
            value={filters.q}
            onCommit={(v) => setFilters({ q: v })}
            width={240}
          />
          {hasActiveFilters && (
            <Button variant="subtle" color="gray" leftSection={<X size={15} />} onClick={clearFilters}>
              清除筛选
            </Button>
          )}
        </div>
      )}

      {error ? (
        <ErrorState error={error} onRetry={() => void fetchHosts(false)} />
      ) : loading ? (
        <PanelSkeleton rows={5} />
      ) : hosts.length === 0 ? (
        !addOpen && (
          <EmptyState
            title="尚未有主机上报"
            description="点击上方「添加机器」复制已填好凭据的一行安装命令，在终端粘贴执行即可上线。"
            action={
              <Button size="md" leftSection={<Plus size={16} />} onClick={toggleAddPanel}>
                添加机器
              </Button>
            }
          />
        )
      ) : filtered.length === 0 ? (
        <EmptyState
          title="没有匹配当前筛选条件的主机"
          description="可尝试清除筛选条件查看全部主机。"
          action={
            <Button variant="default" onClick={clearFilters}>
              清除筛选
            </Button>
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
                  <th>诊断</th>
                </tr>
              </thead>
              <tbody className="tabular-nums">
                {filtered.map((h) => {
                  const parseErrEntries = Object.entries(h.parse_errors || {}).filter(([, n]) => n > 0);
                  return (
                    <tr key={h.host_id}>
                      <td>
                        <div className="table-primary">{h.hostname || '(未命名主机)'}</div>
                        <div className="table-meta mono">
                          {h.host_id} · {h.os}/{h.arch}
                        </div>
                      </td>
                      <td>
                        <div className="action-row">
                          <span className={`status-pill ${h.online_status}`}>
                            <span className="status-dot" />
                            {onlineStatusLabel(h.online_status)}
                          </span>
                          {h.backfilling && <span className="status-pill accent">历史补录中</span>}
                        </div>
                      </td>
                      <td className="nowrap">
                        <div>{formatRelativeTime(h.last_heartbeat)}</div>
                        <div className="table-meta mono">{formatDateTime(h.last_heartbeat, true)}</div>
                      </td>
                      <td className="nowrap">
                        <div>{h.last_event_at ? formatRelativeTime(h.last_event_at) : '暂无用量'}</div>
                        <div className="table-meta mono">
                          {h.last_event_at ? formatDateTime(h.last_event_at, true) : '—'}
                        </div>
                      </td>
                      <td className="nowrap">
                        <div className="mono">
                          {h.agent_version || '—'} ({h.channel || 'stable'})
                        </div>
                        <div className="table-meta">升级状态：{h.update_status || 'ok'}</div>
                      </td>
                      <td className="nowrap">
                        <span className={h.clock_skew_warning ? 'status-pill delayed' : 'mono'}>
                          {formatClockOffset(h.clock_offset)}
                        </span>
                        {h.clock_skew_warning && (
                          <div className="table-meta text-warn">超过 2 分钟，已自动校正</div>
                        )}
                      </td>
                      <td>
                        <div className="text-caption">
                          <span>
                            待确认 <span className="mono">{formatInt(h.pending)}</span> · 已更正{' '}
                            <span className="mono">{formatInt(h.corrected_count)}</span> · 被拒{' '}
                            <strong className={`mono ${h.rejected_count > 0 ? 'text-danger' : 'text-strong'}`}>
                              {formatInt(h.rejected_count)}
                            </strong>
                          </span>
                          {parseErrEntries.length > 0 && (
                            <div className="text-warn" style={{ marginTop: 4 }}>
                              解析失败：
                              {parseErrEntries.map(([c, n]) => `${clientLabel(c)} ${n}`).join(' / ')}
                            </div>
                          )}
                        </div>
                      </td>
                      <td className="nowrap">
                        <div className="action-row">
                          <DiagnosticsBadge diagnostics={h.diagnostics} />
                          <Button variant="subtle" size="xs" onClick={() => setDiagHostId(h.host_id)}>
                            查看
                          </Button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          <div className="mobile-only-cards" style={{ padding: 12 }}>
            <div className="mobile-stack-list tabular-nums">
              {filtered.map((h) => {
                const parseErrEntries = Object.entries(h.parse_errors || {}).filter(([, n]) => n > 0);
                return (
                  <div key={h.host_id} className="mobile-stack-item">
                    <div className="mobile-stack-head">
                      <div>
                        <div className="table-primary">{h.hostname || '(未命名主机)'}</div>
                        <div className="table-meta mono">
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
                        <span className="mono">
                          {formatInt(h.pending)} / {formatInt(h.rejected_count)}
                        </span>
                      </div>
                    </div>
                    {parseErrEntries.length > 0 && (
                      <div className="text-caption text-warn">
                        解析失败：{parseErrEntries.map(([c, n]) => `${clientLabel(c)} ${n}`).join(' / ')}
                      </div>
                    )}
                    <div className="action-row">
                      <DiagnosticsBadge diagnostics={h.diagnostics} />
                      <Button variant="subtle" size="xs" onClick={() => setDiagHostId(h.host_id)}>
                        查看诊断
                      </Button>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        </section>
      )}

      <HostDiagnosticsModal
        opened={diagHost !== null}
        onClose={() => setDiagHostId(null)}
        title={`主机诊断：${diagHost?.hostname || diagHost?.host_id || ''}`}
        diagnostics={diagHost?.diagnostics ?? null}
        diagnosticsAt={diagHost?.diagnostics_at ?? 0}
      />
    </div>
  );
}
