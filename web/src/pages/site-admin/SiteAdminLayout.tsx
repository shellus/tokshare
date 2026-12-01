import React, { useCallback, useEffect, useState } from 'react';
import { ActionIcon, Button, PasswordInput, useMantineColorScheme } from '@mantine/core';
import { Link, Outlet, useNavigate } from 'react-router-dom';
import {
  ArrowLeft,
  DollarSign,
  Layers,
  Moon,
  Shield,
  Sliders,
  Sun,
} from 'lucide-react';
import { api, ApiError } from '../../api/client';
import { AppShellLayout, type NavItem } from '../../components/AppShellLayout';
import { PanelSkeleton } from '../../components/States';

export default function SiteAdminLayout() {
  const { colorScheme, setColorScheme } = useMantineColorScheme();
  const navigate = useNavigate();

  const [checking, setChecking] = useState(true);
  const [authenticated, setAuthenticated] = useState(false);
  const [password, setPassword] = useState('');
  const [loginBusy, setLoginBusy] = useState(false);
  const [loginError, setLoginError] = useState<string | null>(null);

  const checkAuth = useCallback(async () => {
    setChecking(true);
    try {
      const res = await api.checkSiteAdminSession();
      setAuthenticated(Boolean(res.authenticated));
    } catch {
      setAuthenticated(false);
    } finally {
      setChecking(false);
    }
  }, []);

  useEffect(() => {
    void checkAuth();
  }, [checkAuth]);

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoginError(null);
    if (!password) {
      setLoginError('请输入站点管理员密码');
      return;
    }
    setLoginBusy(true);
    try {
      await api.loginSiteAdmin(password);
      setPassword('');
      setAuthenticated(true);
    } catch (err) {
      if (err instanceof ApiError) {
        setLoginError(err.message);
      } else {
        setLoginError('登录失败，请检查网络连接');
      }
    } finally {
      setLoginBusy(false);
    }
  };

  const handleLogout = async () => {
    try {
      await api.logoutSiteAdmin();
    } catch {
      // ignore
    }
    setAuthenticated(false);
    navigate('/');
  };

  if (checking) {
    return (
      <div style={{ maxWidth: 680, margin: '40px auto', padding: '0 16px' }}>
        <PanelSkeleton rows={4} />
      </div>
    );
  }

  if (!authenticated) {
    return (
      <div style={{ minHeight: '100vh', background: 'var(--bg-canvas)' }}>
        <header className="app-topbar">
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <Button
              component={Link}
              to="/"
              size="xs"
              variant="subtle"
              color="gray"
              leftSection={<ArrowLeft size={13} />}
              style={{ color: 'var(--text-secondary)' }}
            >
              返回入口
            </Button>
            <span style={{ color: 'var(--border-strong)' }}>/</span>
            <Shield size={15} style={{ color: 'var(--accent-text)' }} />
            <span style={{ fontWeight: 600, fontSize: 14 }}>站点管理登录</span>
          </div>
          <ActionIcon
            variant="subtle"
            color="gray"
            size="sm"
            aria-label="切换主题"
            onClick={() => setColorScheme(colorScheme === 'dark' ? 'light' : 'dark')}
          >
            {colorScheme === 'dark' ? <Sun size={15} /> : <Moon size={15} />}
          </ActionIcon>
        </header>

        <main style={{ maxWidth: 420, margin: '56px auto', padding: '0 16px' }}>
          <section className="panel">
            <div className="panel-header">
              <span style={{ fontWeight: 600, fontSize: 14 }}>站点管理员认证</span>
              <span className="status-pill neutral">独立会话</span>
            </div>
            <form
              className="panel-body"
              onSubmit={handleLogin}
              style={{ display: 'flex', flexDirection: 'column', gap: 12 }}
            >
              <PasswordInput
                label="管理员密码"
                description="与服务端 config.yaml 中的 admin.password 校验；站点管理与池管理是两个独立角色"
                placeholder="输入站点管理员密码"
                value={password}
                onChange={(e) => setPassword(e.currentTarget.value)}
                autoFocus
              />
              {loginError && (
                <div className="notice-bar error" role="alert" style={{ padding: '7px 10px', fontSize: 12.5 }}>
                  {loginError}
                </div>
              )}
              <Button type="submit" loading={loginBusy} fullWidth>
                登录站点管理
              </Button>
            </form>
          </section>
        </main>
      </div>
    );
  }

  const navItems: NavItem[] = [
    { to: '/site-admin', label: '概览与开关', icon: <Sliders size={15} />, end: true },
    { to: '/site-admin/prices', label: '价格表', icon: <DollarSign size={15} /> },
    { to: '/site-admin/spaces', label: '空间与拼车池', icon: <Layers size={15} /> },
  ];

  return (
    <AppShellLayout
      spaceLabel="站点管理"
      spaceKind="site-admin"
      navItems={navItems}
      onLogout={handleLogout}
    >
      <Outlet />
    </AppShellLayout>
  );
}
