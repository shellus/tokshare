import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Select, Switch } from '@mantine/core';
import { RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type { PoolMember, PoolShare } from '../../api/types';
import {
  EmptyState,
  ErrorState,
  KeywordFilterInput,
  PanelSkeleton,
} from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import { formatAccountDisplay } from '../../utils/accountLabel';
import { formatDateTime, providerLabel } from '../../utils/format';
import { getMemberColor } from '../../utils/memberColors';
import { usePoolOutlet } from './PoolLayout';

const POOL_SHARES_SCHEMA = {
  defaults: {
    member_id: '',
    active_only: '',
    q: '',
  },
  validate: {
    active_only: (v: string) => (v === 'true' ? 'true' : null),
  },
};

export default function PoolSharesPage() {
  const { poolId, poolInfo, accountDisplayMap, refreshTick } = usePoolOutlet();
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState(
    `tokshare:pool:${poolId}:shares:v1`,
    POOL_SHARES_SCHEMA,
  );

  const [shares, setShares] = useState<PoolShare[]>([]);
  const [members, setMembers] = useState<PoolMember[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<unknown>(null);

  const fetchData = useCallback(
    async (silent = false) => {
      if (silent) setRefreshing(true);
      else setLoading(true);
      setError(null);
      try {
        const [shareRes, memRes] = await Promise.all([
          api.getPoolShares(poolId),
          api.getPoolMembers(poolId),
        ]);
        setShares(shareRes.shares || []);
        setMembers(memRes.members || []);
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

  const filtered = useMemo(() => {
    const q = filters.q.toLowerCase();
    return shares.filter((s) => {
      if (filters.member_id && s.user_id !== filters.member_id) return false;
      if (filters.active_only === 'true' && !s.active) return false;
      if (q) {
        const display = formatAccountDisplay(s.account_key, accountDisplayMap, s.account_label);
        const hay = `${s.nickname} ${display} ${s.provider}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [shares, filters, accountDisplayMap]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">{poolInfo.name} · 共享记录</h1>
          <p className="page-subtitle">
            池内公开全部账号共享的起止时段，便于核对周期覆盖完整性。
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

      <div className="filter-bar">
        <Select
          label="成员"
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
          label="搜索账号 / 成员（回车确认）"
          placeholder="邮箱 / API 标签 / 昵称"
          value={filters.q}
          onCommit={(v) => setFilters({ q: v })}
          width={220}
        />
        <div style={{ paddingBottom: 4 }}>
          <Switch
            size="xs"
            checked={filters.active_only === 'true'}
            onChange={(e) => setFilters({ active_only: e.currentTarget.checked ? 'true' : '' })}
            label="仅看进行中"
          />
        </div>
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
        <ErrorState error={error} onRetry={() => void fetchData(false)} />
      ) : loading ? (
        <PanelSkeleton rows={5} />
      ) : filtered.length === 0 ? (
        <EmptyState
          title={shares.length === 0 ? '尚无共享记录' : '没有符合筛选条件的共享记录'}
          description="成员开始或停止共享某个账号后，记录会公开显示在此。"
        />
      ) : (
        <section className="panel">
          <div className="desktop-only-table data-table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>成员</th>
                  <th>账号</th>
                  <th>提供方 / 类型</th>
                  <th>状态</th>
                  <th>共享起点</th>
                  <th>共享终点</th>
                  <th>操作时间</th>
                </tr>
              </thead>
              <tbody className="tabular-nums">
                {filtered.map((s) => (
                  <tr key={s.id}>
                    <td>
                      <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontWeight: 500 }}>
                        <span
                          style={{
                            width: 8,
                            height: 8,
                            borderRadius: 2,
                            background: getMemberColor(s.user_id),
                          }}
                        />
                        {s.nickname}
                      </span>
                    </td>
                    <td style={{ fontWeight: 500 }}>
                      {formatAccountDisplay(s.account_key, accountDisplayMap, s.account_label)}
                    </td>
                    <td style={{ whiteSpace: 'nowrap' }}>
                      {providerLabel(s.provider)} · {s.kind === 'api' ? 'API' : '登录'}
                    </td>
                    <td>
                      <span className={`status-pill ${s.active ? 'online' : 'neutral'}`}>
                        {s.active ? '共享中' : '已停止'}
                      </span>
                    </td>
                    <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                      <div>{formatDateTime(s.valid_from)}</div>
                      {!s.start_resolved && (
                        <div style={{ fontSize: 11, color: 'var(--status-delayed)' }}>待 7d 观测前移</div>
                      )}
                    </td>
                    <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                      {s.valid_to ? formatDateTime(s.valid_to) : '持续中'}
                    </td>
                    <td style={{ whiteSpace: 'nowrap', fontSize: 12, color: 'var(--text-muted)' }}>
                      {formatDateTime(s.created_at)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          <div className="mobile-only-cards" style={{ padding: 10 }}>
            <div className="mobile-stack-list tabular-nums">
              {filtered.map((s) => (
                <div key={s.id} className="mobile-stack-item">
                  <div className="mobile-stack-head">
                    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontWeight: 600 }}>
                      <span
                        style={{
                          width: 8,
                          height: 8,
                          borderRadius: 2,
                          background: getMemberColor(s.user_id),
                        }}
                      />
                      {s.nickname}
                    </span>
                    <span className={`status-pill ${s.active ? 'online' : 'neutral'}`}>
                      {s.active ? '共享中' : '已停止'}
                    </span>
                  </div>
                  <div style={{ fontWeight: 500, wordBreak: 'break-all' }}>
                    {formatAccountDisplay(s.account_key, accountDisplayMap, s.account_label)}
                  </div>
                  <div className="mobile-kv-grid">
                    <div>
                      <span className="mobile-kv-label">起点:</span>
                      {formatDateTime(s.valid_from)}
                    </div>
                    <div>
                      <span className="mobile-kv-label">终点:</span>
                      {s.valid_to ? formatDateTime(s.valid_to) : '持续中'}
                    </div>
                  </div>
                </div>
              ))}
            </div>
          </div>
        </section>
      )}
    </div>
  );
}
