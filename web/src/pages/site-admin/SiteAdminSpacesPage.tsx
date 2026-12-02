import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, SegmentedControl, Select } from '@mantine/core';
import { RefreshCw, X } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type { SiteAdminPool, SiteAdminUser } from '../../api/types';
import {
  EmptyState,
  ErrorState,
  KeywordFilterInput,
  PanelSkeleton,
} from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import { formatDateTime, formatInt } from '../../utils/format';

const SPACES_SCHEMA = {
  defaults: {
    tab: 'users',
    status: '',
    q: '',
  },
  validate: {
    tab: (v: string) => (v === 'users' || v === 'pools' ? v : null),
    status: (v: string) => (v === 'active' || v === 'disabled' ? v : null),
  },
};

export default function SiteAdminSpacesPage() {
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState(
    'tokshare:site-admin:spaces:v1',
    SPACES_SCHEMA,
  );

  const [users, setUsers] = useState<SiteAdminUser[]>([]);
  const [pools, setPools] = useState<SiteAdminPool[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<unknown>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [uRes, pRes] = await Promise.all([
        api.getSiteAdminUsers(),
        api.getSiteAdminPools(),
      ]);
      setUsers(uRes.users || []);
      setPools(pRes.pools || []);
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const toggleUser = async (u: SiteAdminUser) => {
    setBusyId(u.id);
    setNotice(null);
    try {
      if (u.disabled_at) {
        await api.enableSiteAdminUser(u.id);
        setNotice({ kind: 'info', text: `已重新启用用户 ${u.name || u.id}。` });
      } else {
        await api.disableSiteAdminUser(u.id);
        setNotice({ kind: 'info', text: `已停用用户 ${u.name || u.id}，其上报与既有会话已立即失效。` });
      }
      await load();
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '操作失败' });
    } finally {
      setBusyId(null);
    }
  };

  const togglePool = async (p: SiteAdminPool) => {
    setBusyId(p.id);
    setNotice(null);
    try {
      if (p.disabled_at) {
        await api.enableSiteAdminPool(p.id);
        setNotice({ kind: 'info', text: `已重新启用拼车池「${p.name}」。` });
      } else {
        await api.disableSiteAdminPool(p.id);
        setNotice({ kind: 'info', text: `已停用拼车池「${p.name}」，其池读取已立即失效。` });
      }
      await load();
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '操作失败' });
    } finally {
      setBusyId(null);
    }
  };

  const filteredUsers = useMemo(() => {
    const q = filters.q.toLowerCase();
    return users.filter((u) => {
      if (filters.status === 'active' && u.disabled_at !== null) return false;
      if (filters.status === 'disabled' && u.disabled_at === null) return false;
      if (q && !`${u.id} ${u.name} ${u.username || ''}`.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [users, filters]);

  const filteredPools = useMemo(() => {
    const q = filters.q.toLowerCase();
    return pools.filter((p) => {
      if (filters.status === 'active' && p.disabled_at !== null) return false;
      if (filters.status === 'disabled' && p.disabled_at === null) return false;
      if (q && !`${p.id} ${p.name}`.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [pools, filters]);

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">空间与拼车池管理</h1>
          <p className="page-subtitle">
            停用后对应账号的客户端上报与浏览器会话立即失效，重新启用即可恢复。
          </p>
        </div>
        <Button variant="default" leftSection={<RefreshCw size={15} />} onClick={() => void load()}>
          刷新
        </Button>
      </div>

      {notice && (
        <div className={`notice-bar ${notice.kind === 'error' ? 'error' : 'info'}`}>
          {notice.text}
        </div>
      )}

      <div className="filter-bar">
        <div>
          <span className="filter-field-label">类型</span>
          <SegmentedControl
            value={filters.tab}
            onChange={(v) => setFilters({ tab: v })}
            data={[
              { label: `用户 (${users.length})`, value: 'users' },
              { label: `拼车池 (${pools.length})`, value: 'pools' },
            ]}
          />
        </div>

        <Select
          label="状态"
          data={[
            { value: '', label: '全部状态' },
            { value: 'active', label: '正常' },
            { value: 'disabled', label: '已停用' },
          ]}
          value={filters.status}
          onChange={(v) => setFilters({ status: v ?? '' })}
          style={{ width: 140, maxWidth: '100%' }}
          allowDeselect={false}
        />

        <KeywordFilterInput
          label="搜索名称或 ID（回车确认）"
          placeholder="ID / 用户名 / 名称"
          value={filters.q}
          onCommit={(v) => setFilters({ q: v })}
          width={230}
        />

        {hasActiveFilters && (
          <Button variant="subtle" color="gray" leftSection={<X size={15} />} onClick={clearFilters}>
            清除筛选
          </Button>
        )}
      </div>

      {error ? (
        <ErrorState error={error} onRetry={() => void load()} />
      ) : loading ? (
        <PanelSkeleton rows={5} />
      ) : filters.tab === 'users' ? (
        filteredUsers.length === 0 ? (
          <EmptyState title="没有匹配的用户" />
        ) : (
          <section className="panel">
            <div className="data-table-wrap desktop-only-table">
              <table className="data-table">
                <thead>
                  <tr>
                    <th>名称 / 用户名 / ID</th>
                    <th>状态</th>
                    <th className="right">主机数</th>
                    <th className="right">事件数</th>
                    <th>创建时间</th>
                    <th className="right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredUsers.map((u) => (
                    <tr key={u.id}>
                      <td>
                        <div className="table-primary">
                          {u.name || '(未命名)'}
                          {u.username ? ` (@${u.username})` : ''}
                        </div>
                        <div className="table-meta mono">{u.id}</div>
                      </td>
                      <td>
                        <span className={`status-pill ${u.disabled_at ? 'offline' : 'online'}`}>
                          {u.disabled_at ? '已停用' : '正常'}
                        </span>
                      </td>
                      <td className="right">{formatInt(u.host_count)}</td>
                      <td className="right">{formatInt(u.event_count)}</td>
                      <td className="nowrap mono">{formatDateTime(u.created_at)}</td>
                      <td className="right">
                        <Button
                          variant="subtle"
                          color={u.disabled_at ? 'teal' : 'red'}
                          loading={busyId === u.id}
                          onClick={() => void toggleUser(u)}
                        >
                          {u.disabled_at ? '启用' : '停用'}
                        </Button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            <div className="mobile-only-cards" style={{ padding: 12 }}>
              <div className="mobile-stack-list tabular-nums">
                {filteredUsers.map((u) => (
                  <div key={u.id} className="mobile-stack-item">
                    <div className="mobile-stack-head">
                      <span className="table-primary">
                        {u.name || '(未命名)'}
                        {u.username ? ` (@${u.username})` : ''}
                      </span>
                      <span className={`status-pill ${u.disabled_at ? 'offline' : 'online'}`}>
                        {u.disabled_at ? '已停用' : '正常'}
                      </span>
                    </div>
                    <div className="table-meta mono text-break">{u.id}</div>
                    <div className="mobile-kv-grid">
                      <div>
                        <span className="mobile-kv-label">主机:</span>
                        <span className="mono">{formatInt(u.host_count)}</span>
                      </div>
                      <div>
                        <span className="mobile-kv-label">事件:</span>
                        <span className="mono">{formatInt(u.event_count)}</span>
                      </div>
                    </div>
                    <div className="mobile-stack-head">
                      <span className="text-caption mono">创建：{formatDateTime(u.created_at)}</span>
                      <Button
                        variant="subtle"
                        color={u.disabled_at ? 'teal' : 'red'}
                        loading={busyId === u.id}
                        onClick={() => void toggleUser(u)}
                      >
                        {u.disabled_at ? '启用' : '停用'}
                      </Button>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </section>
        )
      ) : filteredPools.length === 0 ? (
        <EmptyState title="没有匹配的拼车池" />
      ) : (
        <section className="panel">
          <div className="data-table-wrap desktop-only-table">
            <table className="data-table">
              <thead>
                <tr>
                  <th>拼车池名称 / ID</th>
                  <th>状态</th>
                  <th className="right">活跃成员数</th>
                  <th>创建时间</th>
                  <th className="right">操作</th>
                </tr>
              </thead>
              <tbody>
                {filteredPools.map((p) => (
                  <tr key={p.id}>
                    <td>
                      <div className="table-primary">{p.name}</div>
                      <div className="table-meta mono">{p.id}</div>
                    </td>
                    <td>
                      <span className={`status-pill ${p.disabled_at ? 'offline' : 'online'}`}>
                        {p.disabled_at ? '已停用' : '正常'}
                      </span>
                    </td>
                    <td className="right">{formatInt(p.member_count)}</td>
                    <td className="nowrap mono">{formatDateTime(p.created_at)}</td>
                    <td className="right">
                      <Button
                        variant="subtle"
                        color={p.disabled_at ? 'teal' : 'red'}
                        loading={busyId === p.id}
                        onClick={() => void togglePool(p)}
                      >
                        {p.disabled_at ? '启用' : '停用'}
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          <div className="mobile-only-cards" style={{ padding: 12 }}>
            <div className="mobile-stack-list tabular-nums">
              {filteredPools.map((p) => (
                <div key={p.id} className="mobile-stack-item">
                  <div className="mobile-stack-head">
                    <span className="table-primary">{p.name}</span>
                    <span className={`status-pill ${p.disabled_at ? 'offline' : 'online'}`}>
                      {p.disabled_at ? '已停用' : '正常'}
                    </span>
                  </div>
                  <div className="table-meta mono text-break">{p.id}</div>
                  <div className="mobile-stack-head">
                    <span className="text-secondary">
                      活跃成员：<span className="mono">{formatInt(p.member_count)}</span>
                    </span>
                    <Button
                      variant="subtle"
                      color={p.disabled_at ? 'teal' : 'red'}
                      loading={busyId === p.id}
                      onClick={() => void togglePool(p)}
                    >
                      {p.disabled_at ? '启用' : '停用'}
                    </Button>
                  </div>
                  <div className="text-caption mono">创建：{formatDateTime(p.created_at)}</div>
                </div>
              ))}
            </div>
          </div>
        </section>
      )}
    </div>
  );
}
