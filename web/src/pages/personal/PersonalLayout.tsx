import { useCallback, useState } from 'react';
import { Outlet, useNavigate, useOutletContext } from 'react-router-dom';
import { Button } from '@mantine/core';
import {
  Activity,
  Gauge,
  KeyRound,
  Monitor,
  Settings,
  Share2,
} from 'lucide-react';
import { AppShellLayout, type NavItem } from '../../components/AppShellLayout';
import { EmptyState, PanelSkeleton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import { useEventStream } from '../../hooks/useEventStream';

export interface PersonalOutletContext {
  refreshTick: number;
  triggerRefresh: () => void;
}

export function usePersonalOutlet(): PersonalOutletContext {
  return useOutletContext<PersonalOutletContext>();
}

export default function PersonalLayout() {
  const { session, meProfile, loading, refreshPersonalMeta } = useSession();
  const navigate = useNavigate();
  const [refreshTick, setRefreshTick] = useState(0);

  const handleChanged = useCallback(() => {
    setRefreshTick((t) => t + 1);
    void refreshPersonalMeta();
  }, [refreshPersonalMeta]);

  const isUser = session?.type === 'user';
  const streamStatus = useEventStream({
    enabled: isUser,
    onChanged: handleChanged,
  });

  if (loading) {
    return (
      <div style={{ maxWidth: 960, margin: '40px auto', padding: '0 16px' }}>
        <PanelSkeleton rows={5} />
      </div>
    );
  }

  if (!isUser) {
    return (
      <div style={{ maxWidth: 620, margin: '60px auto', padding: '0 16px' }}>
        <EmptyState
          title="需要个人空间会话"
          description="请先在入口页输入你的 12 位个人 KEY（拼车 KEY 仅能查看对应拼车池）。"
          action={<Button onClick={() => navigate('/')}>前往入口页</Button>}
        />
      </div>
    );
  }

  const navItems: NavItem[] = [
    { to: '/me', label: '总览', icon: <Activity size={15} />, end: true },
    { to: '/me/cycles', label: '周期', icon: <Gauge size={15} /> },
    { to: '/me/hosts', label: '主机', icon: <Monitor size={15} /> },
    {
      to: '/me/accounts',
      label: '账号',
      icon: <KeyRound size={15} />,
      badge: meProfile?.unknown_events_count ? meProfile.unknown_events_count : undefined,
    },
    {
      to: '/me/shares',
      label: '共享',
      icon: <Share2 size={15} />,
      badge: meProfile?.unshared_new_accounts_count || undefined,
    },
    { to: '/me/settings', label: '设置', icon: <Settings size={15} /> },
  ];

  const spaceName = meProfile?.name || session.user?.name || '个人空间';

  return (
    <AppShellLayout
      spaceLabel={spaceName}
      spaceKind="personal"
      navItems={navItems}
      streamStatus={streamStatus}
    >
      <Outlet
        context={{
          refreshTick,
          triggerRefresh: handleChanged,
        }}
      />
    </AppShellLayout>
  );
}
