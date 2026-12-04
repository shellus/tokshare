import { createContext, useContext, useMemo, useState } from 'react';
import { ActionIcon, Button, Drawer, useMantineColorScheme } from '@mantine/core';
import { Link, NavLink, Outlet, useLocation, useNavigate, useParams } from 'react-router-dom';
import {
  Activity,
  Gauge,
  KeyRound,
  Link2,
  LogOut,
  Menu as MenuIcon,
  Monitor,
  Moon,
  Plus,
  Settings,
  Share2,
  ShieldAlert,
  Sun,
  Terminal,
  Users,
} from 'lucide-react';
import { useSession } from '../context/SessionContext';
import type { StreamStatus } from '../hooks/useEventStream';
import { EmptyState, PanelSkeleton } from './States';

export interface ActivePoolMeta {
  poolId: string;
  name: string;
  isOwner: boolean;
}

interface WorkspaceShellContextValue {
  setActivePoolMeta: (meta: ActivePoolMeta | null) => void;
  setStreamStatus: (status: StreamStatus | undefined) => void;
}

const WorkspaceShellContext = createContext<WorkspaceShellContextValue | null>(null);

export function useWorkspaceShell(): WorkspaceShellContextValue {
  const ctx = useContext(WorkspaceShellContext);
  if (!ctx) {
    throw new Error('useWorkspaceShell must be used inside WorkspaceShell');
  }
  return ctx;
}

export default function WorkspaceShell() {
  const { colorScheme, setColorScheme } = useMantineColorScheme();
  const { session, meProfile, myPools, loading, logout } = useSession();
  const navigate = useNavigate();
  const location = useLocation();
  const { poolId: routePoolId } = useParams<{ poolId?: string }>();

  const [drawerOpen, setDrawerOpen] = useState(false);
  const [activePoolMeta, setActivePoolMeta] = useState<ActivePoolMeta | null>(null);
  const [streamStatus, setStreamStatus] = useState<StreamStatus | undefined>(undefined);

  const shellContextValue = useMemo(
    () => ({ setActivePoolMeta, setStreamStatus }),
    [],
  );

  const activePools = useMemo(() => myPools.filter((p) => p.active), [myPools]);

  if (loading) {
    return (
      <div className="centered-card-wrap" style={{ maxWidth: 960 }}>
        <PanelSkeleton rows={6} />
      </div>
    );
  }

  if (!session || session.type !== 'user' || !session.user) {
    return (
      <div className="centered-card-wrap">
        <EmptyState
          title="请先登录"
          description="登录后即可在统一面板中查看个人用量、创建或加入拼车池、管理共享与安装客户端。"
          action={
            <Button size="md" onClick={() => navigate('/login')}>
              前往登录页
            </Button>
          }
        />
      </div>
    );
  }

  const user = session.user;
  const userDisplay = user.username ? `@${user.username}` : meProfile?.name || user.name || '我的空间';
  const currentPoolId = routePoolId || null;
  const currentPoolSummary = currentPoolId
    ? activePools.find((p) => p.pool_id === currentPoolId)
    : null;
  const contextLabel = currentPoolId
    ? activePoolMeta?.poolId === currentPoolId
      ? activePoolMeta.name
      : currentPoolSummary?.pool_name || '拼车池'
    : meProfile?.name || user.name || '我的空间';

  const handleLogout = async () => {
    await logout();
    navigate('/');
  };

  const personalNav = [
    { to: '/me', label: '概览', icon: <Activity size={17} />, end: true },
    { to: '/me/cycles', label: '周期', icon: <Gauge size={17} /> },
    { to: '/me/hosts', label: '主机', icon: <Monitor size={17} /> },
    {
      to: '/me/accounts',
      label: '账号',
      icon: <KeyRound size={17} />,
      badge: meProfile?.unknown_events_count ? meProfile.unknown_events_count : undefined,
    },
    {
      to: '/me/shares',
      label: '共享',
      icon: <Share2 size={17} />,
      badge: meProfile?.unshared_new_accounts_count || undefined,
    },
    { to: '/me/pools', label: '拼车池', icon: <Users size={17} /> },
    { to: '/me/install', label: '安装客户端', icon: <Terminal size={17} /> },
    { to: '/me/settings', label: '设置', icon: <Settings size={17} /> },
  ];

  const getPoolSubNav = (pid: string, isOwner: boolean) => {
    const base = `/pools/${encodeURIComponent(pid)}`;
    const items = [
      { to: base, label: '概览', icon: <Activity size={15} />, end: true },
      { to: `${base}/cycles`, label: '周期', icon: <Gauge size={15} /> },
      { to: `${base}/members`, label: '成员', icon: <Users size={15} /> },
      { to: `${base}/accounts`, label: '账号', icon: <KeyRound size={15} /> },
      { to: `${base}/shares`, label: '共享', icon: <Share2 size={15} /> },
      { to: `${base}/invite`, label: '邀请', icon: <Link2 size={15} /> },
    ];
    if (isOwner) {
      items.push({ to: `${base}/admin`, label: '管理', icon: <Settings size={15} /> });
    }
    return items;
  };

  const renderSidebarContent = (closeDrawer?: () => void) => (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 24 }}>
      <div className="nav-group">
        <div className="nav-section-head">
          <span className="nav-section-title">我的</span>
        </div>
        <nav aria-label="个人导航" className="nav-list">
          {personalNav.map((item) => (
            <NavLink
              key={item.to}
              to={item.to}
              end={item.end}
              onClick={closeDrawer}
              className={({ isActive }) => `nav-link${isActive ? ' active' : ''}`}
            >
              <span className="nav-link-icon">{item.icon}</span>
              <span className="nav-link-text">{item.label}</span>
              {item.badge !== undefined && item.badge > 0 && (
                <span className="nav-badge">{item.badge}</span>
              )}
            </NavLink>
          ))}
        </nav>
      </div>

      <div className="nav-group">
        <div className="nav-section-head">
          <span className="nav-section-title">拼车池</span>
          <ActionIcon
            component={Link}
            to="/me/pools"
            onClick={closeDrawer}
            variant="subtle"
            color="gray"
            size="sm"
            aria-label="创建或加入拼车池"
            title="创建或加入拼车池"
          >
            <Plus size={15} />
          </ActionIcon>
        </div>

        <nav aria-label="已加入的拼车池" className="nav-list">
          {activePools.length === 0 ? (
            <div style={{ padding: '6px 12px' }}>
              <div className="text-caption">尚未加入拼车池</div>
              <Link
                to="/me/pools"
                onClick={closeDrawer}
                className="text-caption text-strong"
                style={{ display: 'inline-block', marginTop: 4 }}
              >
                创建或加入
              </Link>
            </div>
          ) : (
            activePools.map((p) => {
              const isCurrent = currentPoolId === p.pool_id;
              const isOwner = Boolean(
                p.is_owner || (activePoolMeta?.poolId === p.pool_id && activePoolMeta.isOwner),
              );
              return (
                <div key={p.pool_id}>
                  <NavLink
                    to={`/pools/${encodeURIComponent(p.pool_id)}`}
                    onClick={closeDrawer}
                    className={() => `nav-link${isCurrent ? ' active' : ''}`}
                  >
                    <span className="nav-link-icon">
                      <Users size={17} />
                    </span>
                    <span className="nav-link-text">{p.pool_name}</span>
                  </NavLink>
                  {isCurrent && (
                    <div className="nav-sub-list">
                      {getPoolSubNav(p.pool_id, isOwner).map((sub) => (
                        <NavLink
                          key={sub.to}
                          to={sub.to}
                          end={sub.end}
                          onClick={closeDrawer}
                          className={({ isActive }) => `nav-sub-link${isActive ? ' active' : ''}`}
                        >
                          <span className="nav-link-icon">{sub.icon}</span>
                          <span>{sub.label}</span>
                        </NavLink>
                      ))}
                    </div>
                  )}
                </div>
              );
            })
          )}
        </nav>
      </div>
    </div>
  );

  const onSettingsPage = location.pathname === '/me/settings';
  const showPasswordPrompt = !user.has_password;

  return (
    <WorkspaceShellContext.Provider value={shellContextValue}>
      <div className="app-shell">
        <header className="app-topbar">
          <div className="topbar-left">
            <ActionIcon
              variant="subtle"
              color="gray"
              aria-label="打开导航菜单"
              onClick={() => setDrawerOpen(true)}
              className="mobile-menu-trigger"
            >
              <MenuIcon size={20} />
            </ActionIcon>

            <Link to="/me" className="brand-btn">
              <span className="brand-mark" />
              <span>tokshare</span>
            </Link>

            <span className="topbar-divider">/</span>
            <span className="topbar-context">{contextLabel}</span>
          </div>

          <div className="topbar-right">
            {streamStatus && (
              <span
                className={`status-pill ${
                  streamStatus === 'connected'
                    ? 'online'
                    : streamStatus === 'reconnecting'
                      ? 'delayed'
                      : 'neutral'
                }`}
                title={
                  streamStatus === 'connected'
                    ? 'SSE 实时通知已连接，收到变化时自动刷新数据'
                    : streamStatus === 'reconnecting'
                      ? 'SSE 连接中断，正在自动重连'
                      : '实时通知未连接'
                }
              >
                <span className="status-dot" />
                <span>
                  {streamStatus === 'connected'
                    ? '实时'
                    : streamStatus === 'reconnecting'
                      ? '重连中'
                      : '离线'}
                </span>
              </span>
            )}

            <span className="topbar-user" title={userDisplay}>
              {userDisplay}
            </span>

            <ActionIcon
              variant="subtle"
              color="gray"
              aria-label={colorScheme === 'dark' ? '切换浅色模式' : '切换深色模式'}
              onClick={() => setColorScheme(colorScheme === 'dark' ? 'light' : 'dark')}
              title={colorScheme === 'dark' ? '切换浅色模式' : '切换深色模式'}
            >
              {colorScheme === 'dark' ? <Sun size={18} /> : <Moon size={18} />}
            </ActionIcon>

            <ActionIcon
              variant="subtle"
              color="gray"
              aria-label="退出登录"
              onClick={handleLogout}
              title="退出登录"
            >
              <LogOut size={18} />
            </ActionIcon>
          </div>
        </header>

        <div className="app-body">
          <aside className="app-sidebar">{renderSidebarContent()}</aside>

          <main className="app-main">
            {showPasswordPrompt && (
              <div className="notice-bar warn" style={{ marginBottom: 24 }} role="status">
                <div style={{ display: 'flex', alignItems: 'center', gap: 10 }}>
                  <ShieldAlert size={18} style={{ color: 'var(--status-delayed)', flexShrink: 0 }} />
                  <span>
                    当前通过个人 KEY 登录，尚未设置用户名与密码。设置后可用用户名密码直接登录网页，无需每次输入 KEY。
                  </span>
                </div>
                {!onSettingsPage && (
                  <Button component={Link} to="/me/settings" variant="default">
                    去设置用户名和密码
                  </Button>
                )}
              </div>
            )}

            <Outlet />
          </main>
        </div>

        <Drawer
          opened={drawerOpen}
          onClose={() => setDrawerOpen(false)}
          title="导航"
          size="280px"
        >
          {renderSidebarContent(() => setDrawerOpen(false))}
        </Drawer>
      </div>
    </WorkspaceShellContext.Provider>
  );
}
