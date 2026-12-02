import { useCallback, useEffect, useMemo, useState } from 'react';
import { NavLink, Outlet, useOutletContext, useParams } from 'react-router-dom';
import {
  Activity,
  Gauge,
  KeyRound,
  Link2,
  Settings,
  Share2,
  Users,
} from 'lucide-react';
import { api } from '../../api/client';
import type { PoolAccount, PoolInfo } from '../../api/types';
import { ErrorState, PanelSkeleton } from '../../components/States';
import { useWorkspaceShell } from '../../components/WorkspaceShell';
import { useSession } from '../../context/SessionContext';
import { useEventStream } from '../../hooks/useEventStream';
import {
  type AccountMetaMap,
  buildAccountDisplayMap,
  buildAccountMetaMap,
} from '../../utils/accountLabel';

export interface PoolOutletContext {
  poolId: string;
  poolInfo: PoolInfo;
  accountDisplayMap: Record<string, string>;
  accountMetaMap: AccountMetaMap;
  refreshTick: number;
  triggerRefresh: () => void;
}

export function usePoolOutlet(): PoolOutletContext {
  return useOutletContext<PoolOutletContext>();
}

export default function PoolLayout() {
  const { poolId = '' } = useParams<{ poolId: string }>();
  const { session, refreshPersonalMeta } = useSession();
  const { setActivePoolMeta, setStreamStatus } = useWorkspaceShell();

  const [poolInfo, setPoolInfo] = useState<PoolInfo | null>(null);
  const [poolAccounts, setPoolAccounts] = useState<PoolAccount[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<unknown>(null);
  const [refreshTick, setRefreshTick] = useState(0);

  const loadMeta = useCallback(async () => {
    if (!poolId) return;
    try {
      const [info, accRes] = await Promise.all([
        api.getPoolInfo(poolId),
        api.getPoolAccounts(poolId),
      ]);
      setPoolInfo(info);
      setPoolAccounts(accRes.accounts || []);
      setActivePoolMeta({
        poolId: info.id,
        name: info.name,
        isOwner: Boolean(info.is_owner),
      });
      setError(null);
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
    }
  }, [poolId, setActivePoolMeta]);

  useEffect(() => {
    setLoading(true);
    setPoolInfo(null);
    void loadMeta();
    return () => {
      setActivePoolMeta(null);
    };
  }, [loadMeta, setActivePoolMeta]);

  const handleChanged = useCallback(() => {
    setRefreshTick((t) => t + 1);
    void loadMeta();
    void refreshPersonalMeta();
  }, [loadMeta, refreshPersonalMeta]);

  const canSubscribe = Boolean(poolId && poolInfo && session?.type === 'user');
  const streamStatus = useEventStream({
    enabled: canSubscribe,
    poolId,
    onChanged: handleChanged,
  });

  useEffect(() => {
    setStreamStatus(streamStatus);
    return () => setStreamStatus(undefined);
  }, [streamStatus, setStreamStatus]);

  const accountMetaMap = useMemo(
    () => buildAccountMetaMap(poolAccounts),
    [poolAccounts],
  );
  const accountDisplayMap = useMemo(
    () => buildAccountDisplayMap(poolAccounts),
    [poolAccounts],
  );

  if (loading) {
    return <PanelSkeleton rows={6} />;
  }

  if (error || !poolInfo) {
    return (
      <ErrorState
        error={error ?? new Error('无法读取拼车池信息')}
        onRetry={() => void loadMeta()}
      />
    );
  }

  const base = `/pools/${encodeURIComponent(poolId)}`;
  const mobileSubNav = [
    { to: base, label: '概览', icon: <Activity size={15} />, end: true },
    { to: `${base}/cycles`, label: '周期', icon: <Gauge size={15} /> },
    { to: `${base}/members`, label: '成员', icon: <Users size={15} /> },
    { to: `${base}/accounts`, label: '账号', icon: <KeyRound size={15} /> },
    { to: `${base}/shares`, label: '共享', icon: <Share2 size={15} /> },
    { to: `${base}/invite`, label: '邀请', icon: <Link2 size={15} /> },
    ...(poolInfo.is_owner
      ? [{ to: `${base}/admin`, label: '管理', icon: <Settings size={15} /> }]
      : []),
  ];

  return (
    <div className="page-stack" style={{ gap: 20 }}>
      {/* Mobile-only compact sub-nav for switching pool tabs smoothly on phone */}
      <nav aria-label="拼车池子页面" className="mobile-pool-subnav">
        {mobileSubNav.map((item) => (
          <NavLink
            key={item.to}
            to={item.to}
            end={item.end}
            className={({ isActive }) => `mobile-pool-tab${isActive ? ' active' : ''}`}
          >
            {item.icon}
            <span>{item.label}</span>
          </NavLink>
        ))}
      </nav>

      <Outlet
        context={{
          poolId,
          poolInfo,
          accountDisplayMap,
          accountMetaMap,
          refreshTick,
          triggerRefresh: handleChanged,
        }}
      />
    </div>
  );
}
