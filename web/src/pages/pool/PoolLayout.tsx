import { useCallback, useEffect, useMemo, useState } from 'react';
import { Outlet, useNavigate, useOutletContext, useParams } from 'react-router-dom';
import { Button } from '@mantine/core';
import {
  Activity,
  Gauge,
  KeyRound,
  Settings,
  Share2,
  Users,
} from 'lucide-react';
import { api } from '../../api/client';
import type { PoolAccount, PoolInfo } from '../../api/types';
import { AppShellLayout, type NavItem } from '../../components/AppShellLayout';
import { EmptyState, ErrorState, PanelSkeleton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import { useEventStream } from '../../hooks/useEventStream';
import { buildAccountDisplayMap } from '../../utils/accountLabel';

export interface PoolOutletContext {
  poolId: string;
  poolInfo: PoolInfo;
  accountDisplayMap: Record<string, string>;
  refreshTick: number;
  triggerRefresh: () => void;
}

export function usePoolOutlet(): PoolOutletContext {
  return useOutletContext<PoolOutletContext>();
}

export default function PoolLayout() {
  const { poolId = '' } = useParams<{ poolId: string }>();
  const { session, loading: sessionLoading } = useSession();
  const navigate = useNavigate();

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
      setError(null);
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
    }
  }, [poolId]);

  useEffect(() => {
    if (sessionLoading) return;
    if (!session || session.type === 'none') {
      setLoading(false);
      return;
    }
    setLoading(true);
    void loadMeta();
  }, [sessionLoading, session, loadMeta]);

  const handleChanged = useCallback(() => {
    setRefreshTick((t) => t + 1);
    void loadMeta();
  }, [loadMeta]);

  const canSubscribe = Boolean(poolId && poolInfo && session && session.type !== 'none');
  const streamStatus = useEventStream({
    enabled: canSubscribe,
    poolId,
    onChanged: handleChanged,
  });

  const accountDisplayMap = useMemo(
    () => buildAccountDisplayMap(poolAccounts),
    [poolAccounts],
  );

  if (sessionLoading || loading) {
    return (
      <div style={{ maxWidth: 960, margin: '40px auto', padding: '0 16px' }}>
        <PanelSkeleton rows={5} />
      </div>
    );
  }

  if (!session || session.type === 'none') {
    return (
      <div style={{ maxWidth: 620, margin: '60px auto', padding: '0 16px' }}>
        <EmptyState
          title="需要拼车池访问会话"
          description="请先输入拼车 KEY，或使用已加入该池的个人 KEY 登录。"
          action={<Button onClick={() => navigate('/')}>前往入口页</Button>}
        />
      </div>
    );
  }

  if (error || !poolInfo) {
    return (
      <div style={{ maxWidth: 720, margin: '40px auto', padding: '0 16px' }}>
        <ErrorState error={error ?? new Error('无法读取拼车池信息')} onRetry={() => void loadMeta()} />
      </div>
    );
  }

  const base = `/pool/${encodeURIComponent(poolId)}`;
  const navItems: NavItem[] = [
    { to: base, label: '总览', icon: <Activity size={15} />, end: true },
    { to: `${base}/cycles`, label: '周期与份额', icon: <Gauge size={15} /> },
    { to: `${base}/members`, label: '成员与主机', icon: <Users size={15} /> },
    { to: `${base}/accounts`, label: '账号与额度组', icon: <KeyRound size={15} /> },
    { to: `${base}/shares`, label: '共享记录', icon: <Share2 size={15} /> },
    { to: `${base}/admin`, label: '池管理', icon: <Settings size={15} /> },
  ];

  return (
    <AppShellLayout
      spaceLabel={poolInfo.name}
      spaceKind="pool"
      activePoolId={poolId}
      navItems={navItems}
      streamStatus={streamStatus}
    >
      <Outlet
        context={{
          poolId,
          poolInfo,
          accountDisplayMap,
          refreshTick,
          triggerRefresh: handleChanged,
        }}
      />
    </AppShellLayout>
  );
}
