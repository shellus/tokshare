import React, { useState } from 'react';
import { ActionIcon, Button, Drawer, Menu, useMantineColorScheme } from '@mantine/core';
import { NavLink, useNavigate } from 'react-router-dom';
import {
  ChevronDown,
  LogOut,
  Menu as MenuIcon,
  Moon,
  Sun,
  Terminal,
  User,
  Users,
} from 'lucide-react';
import { useSession } from '../context/SessionContext';
import type { StreamStatus } from '../hooks/useEventStream';

export interface NavItem {
  to: string;
  label: string;
  icon: React.ReactNode;
  end?: boolean;
  badge?: number;
}

interface AppShellLayoutProps {
  spaceLabel: string;
  spaceKind: 'personal' | 'pool' | 'site-admin';
  activePoolId?: string;
  navItems: NavItem[];
  streamStatus?: StreamStatus;
  onLogout?: () => void;
  children: React.ReactNode;
}

export function AppShellLayout({
  spaceLabel,
  spaceKind,
  activePoolId,
  navItems,
  streamStatus,
  onLogout,
  children,
}: AppShellLayoutProps) {
  const { colorScheme, setColorScheme } = useMantineColorScheme();
  const { session, myPools, logout } = useSession();
  const navigate = useNavigate();
  const [drawerOpen, setDrawerOpen] = useState(false);

  const toggleScheme = () => {
    setColorScheme(colorScheme === 'dark' ? 'light' : 'dark');
  };

  const handleLogout = async () => {
    if (onLogout) {
      onLogout();
      return;
    }
    await logout();
    navigate('/');
  };

  const activePools = myPools.filter((p) => p.active);

  const renderNav = (closeDrawer?: () => void) => (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      <div>
        <div className="nav-section-title">
          {spaceKind === 'personal'
            ? '个人空间'
            : spaceKind === 'pool'
              ? '拼车池'
              : '站点管理'}
        </div>
        <nav aria-label="主导航" style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
          {navItems.map((item) => (
            <NavLink
              key={item.to}
              to={item.to}
              end={item.end}
              onClick={closeDrawer}
              className={({ isActive }) => `nav-link${isActive ? ' active' : ''}`}
            >
              <span style={{ display: 'inline-flex', opacity: 0.85 }}>{item.icon}</span>
              <span>{item.label}</span>
              {item.badge !== undefined && item.badge > 0 && (
                <span className="nav-badge">{item.badge}</span>
              )}
            </NavLink>
          ))}
        </nav>
      </div>

      {/* Personal user quick switch to joined pools */}
      {session?.type === 'user' && spaceKind !== 'site-admin' && (
        <div>
          <div className="nav-section-title">空间切换</div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
            {spaceKind === 'pool' && (
              <NavLink
                to="/me"
                onClick={closeDrawer}
                className="nav-link"
              >
                <User size={15} />
                <span>返回个人空间</span>
              </NavLink>
            )}
            {activePools.length > 0 ? (
              activePools.map((p) => (
                <NavLink
                  key={p.pool_id}
                  to={`/pool/${encodeURIComponent(p.pool_id)}`}
                  onClick={closeDrawer}
                  className={() =>
                    `nav-link${spaceKind === 'pool' && activePoolId === p.pool_id ? ' active' : ''}`
                  }
                >
                  <Users size={15} />
                  <span
                    style={{
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                    }}
                  >
                    {p.pool_name}
                  </span>
                </NavLink>
              ))
            ) : (
              <div style={{ fontSize: 12, color: 'var(--text-muted)', padding: '4px 9px' }}>
                尚未加入拼车池
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );

  return (
    <div className="app-shell">
      <header className="app-topbar">
        <div style={{ display: 'flex', alignItems: 'center', gap: 10, minWidth: 0 }}>
          <ActionIcon
            variant="subtle"
            color="gray"
            size="sm"
            aria-label="打开导航菜单"
            onClick={() => setDrawerOpen(true)}
            hiddenFrom="sm"
          >
            <MenuIcon size={17} />
          </ActionIcon>

          <button
            type="button"
            onClick={() => navigate('/')}
            style={{
              background: 'none',
              border: 'none',
              padding: 0,
              cursor: 'pointer',
              display: 'inline-flex',
              alignItems: 'center',
              gap: 7,
              color: 'var(--text-primary)',
              fontWeight: 700,
              fontSize: 14.5,
              letterSpacing: '-0.02em',
              flexShrink: 0,
            }}
          >
            <span
              style={{
                width: 8,
                height: 8,
                borderRadius: 2,
                background: 'var(--accent)',
                display: 'inline-block',
              }}
            />
            tokshare
          </button>

          <span style={{ color: 'var(--border-strong)' }}>/</span>

          {session?.type === 'user' && activePools.length > 0 && spaceKind !== 'site-admin' ? (
            <Menu shadow="sm" width={220} position="bottom-start">
              <Menu.Target>
                <Button
                  size="xs"
                  variant="subtle"
                  color="gray"
                  rightSection={<ChevronDown size={13} />}
                  style={{
                    color: 'var(--text-primary)',
                    fontWeight: 600,
                    maxWidth: 200,
                    paddingInline: 6,
                  }}
                >
                  <span
                    style={{
                      overflow: 'hidden',
                      textOverflow: 'ellipsis',
                      whiteSpace: 'nowrap',
                    }}
                  >
                    {spaceLabel}
                  </span>
                </Button>
              </Menu.Target>
              <Menu.Dropdown>
                <Menu.Label>个人空间</Menu.Label>
                <Menu.Item leftSection={<User size={14} />} onClick={() => navigate('/me')}>
                  {session.user?.name || '我的空间'}
                </Menu.Item>
                <Menu.Divider />
                <Menu.Label>已加入的拼车池</Menu.Label>
                {activePools.map((p) => (
                  <Menu.Item
                    key={p.pool_id}
                    leftSection={<Users size={14} />}
                    onClick={() => navigate(`/pool/${encodeURIComponent(p.pool_id)}`)}
                  >
                    {p.pool_name}
                  </Menu.Item>
                ))}
              </Menu.Dropdown>
            </Menu>
          ) : (
            <span
              style={{
                fontWeight: 600,
                fontSize: 13.5,
                color: 'var(--text-primary)',
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
              }}
            >
              {spaceLabel}
            </span>
          )}
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexShrink: 0 }}>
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
              <span className="sse-text">
                {streamStatus === 'connected'
                  ? '实时'
                  : streamStatus === 'reconnecting'
                    ? '重连中'
                    : '离线'}
              </span>
            </span>
          )}

          <Button
            size="xs"
            variant="subtle"
            color="gray"
            leftSection={<Terminal size={13} />}
            onClick={() => navigate('/install')}
            visibleFrom="sm"
            style={{ color: 'var(--text-secondary)' }}
          >
            安装指引
          </Button>

          <ActionIcon
            variant="subtle"
            color="gray"
            size="sm"
            aria-label={colorScheme === 'dark' ? '切换浅色模式' : '切换深色模式'}
            onClick={toggleScheme}
            title={colorScheme === 'dark' ? '切换浅色模式' : '切换深色模式'}
          >
            {colorScheme === 'dark' ? <Sun size={15} /> : <Moon size={15} />}
          </ActionIcon>

          <ActionIcon
            variant="subtle"
            color="gray"
            size="sm"
            aria-label="退出登录"
            onClick={handleLogout}
            title="退出登录"
          >
            <LogOut size={15} />
          </ActionIcon>
        </div>
      </header>

      <div className="app-body">
        <aside className="app-sidebar">{renderNav()}</aside>
        <main className="app-main">{children}</main>
      </div>

      <Drawer
        opened={drawerOpen}
        onClose={() => setDrawerOpen(false)}
        title="导航"
        size="260px"
        padding="sm"
      >
        {renderNav(() => setDrawerOpen(false))}
        <div style={{ marginTop: 16, paddingTop: 12, borderTop: '1px solid var(--border-subtle)' }}>
          <NavLink
            to="/install"
            onClick={() => setDrawerOpen(false)}
            className="nav-link"
          >
            <Terminal size={15} />
            <span>安装指引</span>
          </NavLink>
        </div>
      </Drawer>
    </div>
  );
}
