import { ActionIcon, Button, useMantineColorScheme } from '@mantine/core';
import { Link, Navigate, useNavigate } from 'react-router-dom';
import { Gauge, Lock, Moon, Shield, Sun, Terminal, Users } from 'lucide-react';
import { AuthForm } from '../components/AuthForm';
import { PanelSkeleton } from '../components/States';
import { useSession } from '../context/SessionContext';

export default function EntryPage() {
  const navigate = useNavigate();
  const { session, health, loading, refreshSession } = useSession();
  const { colorScheme, setColorScheme } = useMantineColorScheme();

  if (loading) {
    return (
      <div className="centered-card-wrap" style={{ maxWidth: 860 }}>
        <PanelSkeleton rows={5} />
      </div>
    );
  }

  // 已登录用户直接进入面板
  if (session?.type === 'user') {
    return <Navigate to="/me" replace />;
  }

  const selfRegisterAllowed = health ? health.self_register : true;

  return (
    <div className="app-shell">
      <header className="app-topbar">
        <div className="topbar-left">
          <Link to="/" className="brand-btn">
            <span className="brand-mark" />
            <span>tokshare</span>
          </Link>
          <span className="brand-tagline text-caption">多机 AI 用量与配额周期面板</span>
        </div>

        <div className="topbar-right">
          <Button
            component={Link}
            to="/install"
            variant="subtle"
            color="gray"
            leftSection={<Terminal size={15} />}
          >
            安装指引
          </Button>
          <Button
            component={Link}
            to="/site-admin"
            variant="subtle"
            color="gray"
            leftSection={<Shield size={15} />}
          >
            站点管理
          </Button>
          <ActionIcon
            variant="subtle"
            color="gray"
            aria-label="切换深浅色主题"
            onClick={() => setColorScheme(colorScheme === 'dark' ? 'light' : 'dark')}
          >
            {colorScheme === 'dark' ? <Sun size={18} /> : <Moon size={18} />}
          </ActionIcon>
        </div>
      </header>

      <main className="public-main">
        <div className="landing-grid">
          {/* Left: Product overview */}
          <section>
            <h1 className="hero-title">多机 AI 用量与拼车配额仪表</h1>
            <p className="hero-lead">
              自动汇总 Antigravity、Codex 与 Claude Code 的 Token 消耗和官方重置周期。登录一次即可在统一面板管理个人全部机器历史、创建或加入拼车池，并按账号精确控制共享范围。
            </p>

            <div className="feature-list">
              <div className="feature-item">
                <span className="feature-icon">
                  <Users size={18} />
                </span>
                <div>
                  <h2 className="feature-title">个人用量与拼车池在同一面板</h2>
                  <p className="feature-desc">
                    客户端只需配置一次个人 KEY；创建拼车池、发邀请链接、加入车队和按账号开关共享全部在网页完成，无需改动各机器配置。
                  </p>
                </div>
              </div>

              <div className="feature-item">
                <span className="feature-icon">
                  <Gauge size={18} />
                </span>
                <div>
                  <h2 className="feature-title">官方周期归并、成员份额与缺口核对</h2>
                  <p className="feature-desc">
                    以官方 5h / 7d 重置窗口为准按额度组归并观测，区分成员已上报份额与估算未上报缺口，并对离线主机与可疑区间如实标注。
                  </p>
                </div>
              </div>

              <div className="feature-item">
                <span className="feature-icon">
                  <Lock size={18} />
                </span>
                <div>
                  <h2 className="feature-title">最小采集与严格隐私边界</h2>
                  <p className="feature-desc">
                    只采集时间、模型名、Token 分量与官方配额百分比，绝不上传对话内容、会话标题、工作目录、代码或完整 OAuth/API 凭据。
                  </p>
                </div>
              </div>
            </div>
          </section>

          {/* Right: Login / Register card */}
          <section aria-label="登录与注册">
            <AuthForm
              selfRegisterAllowed={selfRegisterAllowed}
              onAuthenticated={async () => {
                await refreshSession();
                navigate('/me', { replace: true });
              }}
            />
          </section>
        </div>
      </main>
    </div>
  );
}
