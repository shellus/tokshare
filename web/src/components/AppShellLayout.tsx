import React, { useState } from 'react';
import { ActionIcon, Drawer, useMantineColorScheme } from '@mantine/core';
import { Link, NavLink, useNavigate } from 'react-router-dom';
import { LogOut, Menu as MenuIcon, Moon, Sun } from 'lucide-react';

export interface NavItem {
  to: string;
  label: string;
  icon: React.ReactNode;
  end?: boolean;
  badge?: number;
}

interface AppShellLayoutProps {
  spaceLabel: string;
  sectionTitle: string;
  navItems: NavItem[];
  onLogout: () => void;
  children: React.ReactNode;
}

/**
 * 独立外壳（用于站点管理等与用户面板独立的区域），共享同一套 v1.1 设计体系。
 */
export function AppShellLayout({
  spaceLabel,
  sectionTitle,
  navItems,
  onLogout,
  children,
}: AppShellLayoutProps) {
  const { colorScheme, setColorScheme } = useMantineColorScheme();
  const navigate = useNavigate();
  const [drawerOpen, setDrawerOpen] = useState(false);

  const renderNav = (closeDrawer?: () => void) => (
    <div className="nav-group">
      <div className="nav-section-head">
        <span className="nav-section-title">{sectionTitle}</span>
      </div>
      <nav aria-label="主导航" className="nav-list">
        {navItems.map((item) => (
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
  );

  return (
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

          <Link to="/" className="brand-btn" onClick={() => navigate('/')}>
            <span className="brand-mark" />
            <span>tokshare</span>
          </Link>

          <span className="topbar-divider">/</span>
          <span className="topbar-context">{spaceLabel}</span>
        </div>

        <div className="topbar-right">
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
            onClick={onLogout}
            title="退出登录"
          >
            <LogOut size={18} />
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
        size="280px"
      >
        {renderNav(() => setDrawerOpen(false))}
      </Drawer>
    </div>
  );
}
