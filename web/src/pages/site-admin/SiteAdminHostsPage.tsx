import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Select } from '@mantine/core';
import { RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type { SiteAdminHost } from '../../api/types';
import { DiagnosticsBadge, HostDiagnosticsModal } from '../../components/HostDiagnostics';
import { EmptyState, ErrorState, KeywordFilterInput, PanelSkeleton } from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import { formatDateTime, formatRelativeTime, onlineStatusLabel } from '../../utils/format';

const HOSTS_SCHEMA = {
  defaults: {
    status: '',
    diag: '',
    q: '',
  },
  validate: {
    status: (v: string) => (['online', 'delayed', 'offline'].includes(v) ? v : null),
    diag: (v: string) => (['problem', 'missing'].includes(v) ? v : null),
  },
};

function hasProblem(h: SiteAdminHost): boolean {
  return (h.diagnostics?.findings || []).some((f) => f.level !== 'info');
}

export default function SiteAdminHostsPage() {
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState(
    'tokshare:site-admin:hosts:v1',
    HOSTS_SCHEMA,
  );
  const [hosts, setHosts] = useState<SiteAdminHost[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [selected, setSelected] = useState<string | null>(null);

  const load = useCallback(async (silent = false) => {
    if (silent) setRefreshing(true);
    else setLoading(true);
    setError(null);
    try {
      const res = await api.getSiteAdminHosts();
      setHosts(res.hosts || []);
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  }, []);

  useEffect(() => {
    void load(false);
  }, [load]);

  const filtered = useMemo(() => {
    const q = filters.q.toLowerCase();
    return hosts.filter((h) => {
      if (filters.status && h.online_status !== filters.status) return false;
      if (filters.diag === 'problem' && !hasProblem(h)) return false;
      if (filters.diag === 'missing' && h.diagnostics) return false;
      if (q) {
        const hay = `${h.hostname} ${h.host_id} ${h.user_name} ${h.username || ''} ${h.os} ${h.agent_version}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [hosts, filters]);

  const key = (h: SiteAdminHost) => `${h.user_id}/${h.host_id}`;
  const current = hosts.find((h) => key(h) === selected) || null;

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">主机诊断</h1>
          <p className="page-subtitle">
            各主机客户端每 5 分钟随心跳上报一次只读诊断（状态、计数、版本、错误摘要与接口字段名，不含对话、代码与凭据），用于远程排查；拼车池成员看不到这些信息。
          </p>
        </div>
        <div className="action-row">
          <Button
            variant="default"
            loading={refreshing}
            leftSection={<RefreshCw size={15} />}
            onClick={() => void load(true)}
          >
            刷新
          </Button>
        </div>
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
          style={{ width: 150, maxWidth: '100%' }}
          allowDeselect={false}
        />
        <Select
          label="诊断"
          data={[
            { value: '', label: '全部主机' },
            { value: 'problem', label: '有需处理的问题' },
            { value: 'missing', label: '未上报诊断' },
          ]}
          value={filters.diag}
          onChange={(v) => setFilters({ diag: v ?? '' })}
          style={{ width: 170, maxWidth: '100%' }}
          allowDeselect={false}
        />
        <KeywordFilterInput
          label="搜索（回车确认）"
          placeholder="主机名 / 用户 / 版本"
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

      {error ? (
        <ErrorState error={error} onRetry={() => void load(false)} />
      ) : loading ? (
        <PanelSkeleton rows={6} />
      ) : filtered.length === 0 ? (
        <EmptyState
          title={hosts.length === 0 ? '尚无主机' : '没有匹配当前筛选条件的主机'}
          action={
            hasActiveFilters ? (
              <Button variant="default" onClick={clearFilters}>
                清除筛选
              </Button>
            ) : undefined
          }
        />
      ) : (
        <section className="panel">
          <div className="data-table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>用户</th>
                  <th>主机 / 平台</th>
                  <th>状态</th>
                  <th>最后心跳</th>
                  <th>版本</th>
                  <th>诊断</th>
                </tr>
              </thead>
              <tbody className="tabular-nums">
                {filtered.map((h) => (
                  <tr key={key(h)}>
                    <td>
                      <div className="table-primary">{h.user_name || h.username || '(未命名)'}</div>
                      <div className="table-meta mono">{h.username || h.user_id}</div>
                    </td>
                    <td>
                      <div className="table-primary">{h.hostname || '(未命名主机)'}</div>
                      <div className="table-meta mono">
                        {h.os}/{h.arch}
                      </div>
                    </td>
                    <td>
                      <span className={`status-pill ${h.online_status}`}>
                        <span className="status-dot" />
                        {onlineStatusLabel(h.online_status)}
                      </span>
                    </td>
                    <td className="nowrap">
                      <div>{formatRelativeTime(h.last_heartbeat)}</div>
                      <div className="table-meta mono">{formatDateTime(h.last_heartbeat, true)}</div>
                    </td>
                    <td className="nowrap mono">
                      {h.agent_version || '—'}
                      {h.diagnostics?.plugin?.version && h.diagnostics.plugin.version !== h.agent_version && (
                        <div className="table-meta text-warn">插件 {h.diagnostics.plugin.version}</div>
                      )}
                    </td>
                    <td className="nowrap">
                      <div className="action-row">
                        <DiagnosticsBadge diagnostics={h.diagnostics} />
                        <Button variant="subtle" size="xs" onClick={() => setSelected(key(h))}>
                          查看
                        </Button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}

      <HostDiagnosticsModal
        opened={current !== null}
        onClose={() => setSelected(null)}
        title={`${current?.user_name || current?.username || ''} · ${current?.hostname || current?.host_id || ''}`}
        diagnostics={current?.diagnostics ?? null}
        diagnosticsAt={current?.diagnostics_at ?? 0}
      />
    </div>
  );
}
