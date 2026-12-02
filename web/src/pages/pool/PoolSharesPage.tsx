import { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Select, Switch } from '@mantine/core';
import { RefreshCw, X } from 'lucide-react';
import { api } from '../../api/client';
import type { PoolMember, PoolShare } from '../../api/types';
import { AccountDisplay } from '../../components/AccountDisplay';
import {
  EmptyState,
  ErrorState,
  KeywordFilterInput,
  PanelSkeleton,
} from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import { buildAccountMetaMap, formatAccountDisplay } from '../../utils/accountLabel';
import { formatDateTime } from '../../utils/format';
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
  const { poolId, poolInfo, accountMetaMap: poolMetaMap, refreshTick } = usePoolOutlet();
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

  const mergedMetaMap = useMemo(() => {
    const shareMeta = buildAccountMetaMap(shares);
    return { ...shareMeta, ...poolMetaMap };
  }, [poolMetaMap, shares]);

  const filtered = useMemo(() => {
    const q = filters.q.toLowerCase();
    return shares.filter((s) => {
      if (filters.member_id && s.user_id !== filters.member_id) return false;
      if (filters.active_only === 'true' && !s.active) return false;
      if (q) {
        const display = formatAccountDisplay(s, mergedMetaMap);
        const hay = `${s.nickname} ${display} ${s.provider}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [shares, filters, mergedMetaMap]);

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">{poolInfo.name} · 共享记录</h1>
          <p className="page-subtitle">
            池内公开全部账号共享的起止时段，以及各账号的厂商、类型、客户端与对应额度池，便于核对周期覆盖完整性。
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

      <div className="filter-bar">
        <Select
          label="成员"
          data={[
            { value: '', label: '全部成员' },
            ...members.map((m) => ({ value: m.user_id, label: m.nickname })),
          ]}
          value={filters.member_id}
          onChange={(v) => setFilters({ member_id: v ?? '' })}
          style={{ width: 165, maxWidth: '100%' }}
          allowDeselect={false}
        />
        <KeywordFilterInput
          label="搜索账号 / 厂商 / 成员（回车确认）"
          placeholder="厂商 / 客户端 / 邮箱 / API / 昵称"
          value={filters.q}
          onCommit={(v) => setFilters({ q: v })}
          width={260}
        />
        <div style={{ paddingBottom: 6 }}>
          <Switch
            checked={filters.active_only === 'true'}
            onChange={(e) => setFilters({ active_only: e.currentTarget.checked ? 'true' : '' })}
            label="仅看进行中"
          />
        </div>
        {hasActiveFilters && (
          <Button variant="subtle" color="gray" leftSection={<X size={15} />} onClick={clearFilters}>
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
                  <th>账号（厂商 / 类型 / 客户端 / 额度池）</th>
                  <th>状态</th>
                  <th>共享起点</th>
                  <th>共享终点</th>
                  <th>操作时间</th>
                </tr>
              </thead>
              <tbody className="tabular-nums">
                {filtered.map((s) => (
                  <tr key={s.id}>
                    <td className="nowrap">
                      <span className="action-row table-primary" style={{ flexWrap: 'nowrap' }}>
                        <span
                          className="member-swatch"
                          style={{ background: getMemberColor(s.user_id) }}
                        />
                        <span>{s.nickname}</span>
                      </span>
                    </td>
                    <td>
                      <AccountDisplay
                        account={s}
                        metaMap={mergedMetaMap}
                        showQuotaPools
                      />
                    </td>
                    <td>
                      <span className={`status-pill ${s.active ? 'online' : 'neutral'}`}>
                        {s.active ? '共享中' : '已停止'}
                      </span>
                    </td>
                    <td className="nowrap">
                      <div className="mono">{formatDateTime(s.valid_from)}</div>
                      {!s.start_resolved && (
                        <div className="table-meta text-warn">待 7d 观测前移</div>
                      )}
                    </td>
                    <td className="nowrap mono">
                      {s.valid_to ? formatDateTime(s.valid_to) : '持续中'}
                    </td>
                    <td className="nowrap mono text-caption">
                      {formatDateTime(s.created_at)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          <div className="mobile-only-cards" style={{ padding: 12 }}>
            <div className="mobile-stack-list tabular-nums">
              {filtered.map((s) => (
                <div key={s.id} className="mobile-stack-item">
                  <div className="mobile-stack-head">
                    <span className="action-row table-primary">
                      <span
                        className="member-swatch"
                        style={{ background: getMemberColor(s.user_id) }}
                      />
                      <span>{s.nickname}</span>
                    </span>
                    <span className={`status-pill ${s.active ? 'online' : 'neutral'}`}>
                      {s.active ? '共享中' : '已停止'}
                    </span>
                  </div>
                  <AccountDisplay
                    account={s}
                    metaMap={mergedMetaMap}
                    showQuotaPools
                  />
                  <div className="mobile-kv-grid">
                    <div>
                      <span className="mobile-kv-label">起点:</span>
                      <span className="mono">{formatDateTime(s.valid_from)}</span>
                    </div>
                    <div>
                      <span className="mobile-kv-label">终点:</span>
                      <span className="mono">{s.valid_to ? formatDateTime(s.valid_to) : '持续中'}</span>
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
