import React, { useCallback, useEffect, useState } from 'react';
import { ActionIcon, Button, PasswordInput, useMantineColorScheme } from '@mantine/core';
import { Link, Outlet, useNavigate } from 'react-router-dom';
import {
  ArrowLeft,
  DollarSign,
  Layers,
  Monitor,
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
      <div className="centered-card-wrap" style={{ maxWidth: 680 }}>
        <PanelSkeleton rows={4} />
      </div>
    );
  }

  if (!authenticated) {
    return (
      <div className="app-shell">
        <header className="app-topbar">
          <div className="topbar-left">
            <Button
              component={Link}
              to="/"
              variant="subtle"
              color="gray"
              leftSection={<ArrowLeft size={15} />}
            >
              返回首页
            </Button>
            <span className="topbar-divider">/</span>
            <Shield size={17} style={{ color: 'var(--accent-text)' }} />
            <span className="topbar-context">站点管理登录</span>
          </div>
          <ActionIcon
            variant="subtle"
            color="gray"
            aria-label="切换主题"
            onClick={() => setColorScheme(colorScheme === 'dark' ? 'light' : 'dark')}
          >
            {colorScheme === 'dark' ? <Sun size={18} /> : <Moon size={18} />}
          </ActionIcon>
        </header>

        <main className="centered-card-wrap" style={{ maxWidth: 460 }}>
          <section className="auth-card">
            <div className="panel-header">
              <h1 className="panel-title">站点管理员认证</h1>
              <span className="status-pill neutral">独立会话</span>
            </div>
            <form className="auth-card-body" onSubmit={handleLogin}>
              <PasswordInput
                size="md"
                label="管理员密码"
                description="与服务端 config.yaml 中的 admin.password 校验；站点管理与拼车池所有者是两个独立角色"
                placeholder="输入站点管理员密码"
                value={password}
                onChange={(e) => setPassword(e.currentTarget.value)}
                autoFocus
              />
              {loginError && (
                <div className="notice-bar error" role="alert">
                  {loginError}
                </div>
              )}
              <Button type="submit" size="md" loading={loginBusy} fullWidth>
                登录站点管理
              </Button>
            </form>
          </section>
        </main>
      </div>
    );
  }

  const navItems: NavItem[] = [
    { to: '/site-admin', label: '概览与开关', icon: <Sliders size={17} />, end: true },
    { to: '/site-admin/prices', label: '价格表', icon: <DollarSign size={17} /> },
    { to: '/site-admin/spaces', label: '空间与拼车池', icon: <Layers size={17} /> },
    { to: '/site-admin/hosts', label: '主机诊断', icon: <Monitor size={17} /> },
  ];

  return (
    <AppShellLayout
      spaceLabel="站点管理"
      sectionTitle="站点管理"
      navItems={navItems}
      onLogout={handleLogout}
    >
      <Outlet />
    </AppShellLayout>
  );
}
