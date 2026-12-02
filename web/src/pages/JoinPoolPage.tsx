import React, { useEffect, useState } from 'react';
import { ActionIcon, Button, TextInput, useMantineColorScheme } from '@mantine/core';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { ArrowRight, Moon, Sun, Users } from 'lucide-react';
import { api, ApiError } from '../api/client';
import type { InviteInfoResponse } from '../api/types';
import { AuthForm } from '../components/AuthForm';
import { EmptyState, PanelSkeleton } from '../components/States';
import { useSession } from '../context/SessionContext';
import { formatKeyDisplay } from '../utils/format';

export default function JoinPoolPage() {
  const { poolKey = '' } = useParams<{ poolKey: string }>();
  const navigate = useNavigate();
  const { session, health, myPools, loading: sessionLoading, refreshSession, refreshPersonalMeta } = useSession();
  const { colorScheme, setColorScheme } = useMantineColorScheme();

  const [invite, setInvite] = useState<InviteInfoResponse | null>(null);
  const [inviteLoading, setInviteLoading] = useState(true);
  const [inviteError, setInviteError] = useState<string | null>(null);

  const [nickname, setNickname] = useState('');
  const [joinBusy, setJoinBusy] = useState(false);
  const [joinError, setJoinError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    setInviteLoading(true);
    setInviteError(null);
    api
      .getInviteInfo(poolKey)
      .then((res) => {
        if (active) setInvite(res);
      })
      .catch((err) => {
        if (!active) return;
        if (err instanceof ApiError) {
          setInviteError(err.message);
        } else {
          setInviteError('无法加载邀请信息，请检查链接是否正确。');
        }
      })
      .finally(() => {
        if (active) setInviteLoading(false);
      });
    return () => {
      active = false;
    };
  }, [poolKey]);

  useEffect(() => {
    if (session?.type === 'user' && session.user && !nickname) {
      setNickname(session.user.name || session.user.username || '');
    }
  }, [session, nickname]);

  const handleJoin = async (e: React.FormEvent) => {
    e.preventDefault();
    setJoinError(null);
    const trimmed = nickname.trim();
    if (!trimmed) {
      setJoinError('请填写你在该拼车池内的昵称（1～64 字符）');
      return;
    }
    setJoinBusy(true);
    try {
      const res = await api.joinPool(poolKey, trimmed);
      await refreshPersonalMeta();
      navigate(`/pools/${encodeURIComponent(res.pool_id)}`, { replace: true });
    } catch (err) {
      setJoinError(err instanceof ApiError ? err.message : '加入拼车池失败，请稍后重试');
    } finally {
      setJoinBusy(false);
    }
  };

  const isLoggedIn = session?.type === 'user' && Boolean(session.user);
  const selfRegisterAllowed = health ? health.self_register : true;
  const matchedJoinedPool = invite
    ? myPools.find((p) => p.active && p.pool_name === invite.pool_name)
    : undefined;

  return (
    <div className="app-shell">
      <header className="app-topbar">
        <div className="topbar-left">
          <Link to={isLoggedIn ? '/me' : '/'} className="brand-btn">
            <span className="brand-mark" />
            <span>tokshare</span>
          </Link>
          <span className="topbar-divider">/</span>
          <span className="topbar-context">拼车池邀请</span>
        </div>

        <div className="topbar-right">
          {isLoggedIn ? (
            <Button component={Link} to="/me" variant="subtle" color="gray">
              返回面板
            </Button>
          ) : (
            <Button component={Link} to="/" variant="subtle" color="gray">
              返回首页
            </Button>
          )}
          <ActionIcon
            variant="subtle"
            color="gray"
            aria-label="切换主题"
            onClick={() => setColorScheme(colorScheme === 'dark' ? 'light' : 'dark')}
          >
            {colorScheme === 'dark' ? <Sun size={18} /> : <Moon size={18} />}
          </ActionIcon>
        </div>
      </header>

      <main className="centered-card-wrap" style={{ maxWidth: 540 }}>
        {inviteLoading || sessionLoading ? (
          <PanelSkeleton rows={5} />
        ) : inviteError || !invite ? (
          <EmptyState
            title="邀请链接无效或已失效"
            description={inviteError || '该拼车 KEY 不存在或已被所有者轮换，请联系车友获取新的邀请链接。'}
            action={
              <Button component={Link} to={isLoggedIn ? '/me' : '/'} size="md">
                {isLoggedIn ? '返回面板' : '返回首页'}
              </Button>
            }
          />
        ) : (
          <div className="page-stack">
            {/* Invite summary card */}
            <section className="panel panel-body-stack">
              <div className="action-row">
                <span className="feature-icon" style={{ marginTop: 0 }}>
                  <Users size={18} />
                </span>
                <div>
                  <h1 className="page-title">
                    受邀加入「{invite.pool_name}」
                  </h1>
                  <div className="text-muted" style={{ marginTop: 4 }}>
                    当前共 <strong className="mono text-strong">{invite.member_count}</strong> 位成员 · 邀请码{' '}
                    <span className="mono">{formatKeyDisplay(poolKey)}</span>
                  </div>
                </div>
              </div>
              <div className="text-secondary">
                加入后你可以自主选择要共享给本池的 AI 账号，未勾选的账号及个人历史仍仅你自己可见。
              </div>
            </section>

            {/* Step 2: Auth if needed, or Nickname + Join */}
            {!isLoggedIn ? (
              <div className="page-stack" style={{ gap: 16 }}>
                <div className="notice-bar info">
                  请先登录或注册账号，完成后将直接回到此页填写池内昵称并加入。
                </div>
                <AuthForm
                  initialTab="register"
                  selfRegisterAllowed={selfRegisterAllowed}
                  submitLabelLogin="登录并继续加入"
                  submitLabelRegister="注册并继续加入"
                  onAuthenticated={async () => {
                    await refreshSession();
                  }}
                />
              </div>
            ) : (
              <section className="panel">
                <div className="panel-header">
                  <h2 className="panel-title">设置池内昵称并加入</h2>
                  <span className="status-pill neutral">
                    {session.user?.username ? `@${session.user.username}` : session.user?.name || '已登录'}
                  </span>
                </div>
                <form className="panel-body-stack" onSubmit={handleJoin}>
                  {matchedJoinedPool && (
                    <div className="notice-bar info">
                      <span>你当前已加入同名拼车池「{matchedJoinedPool.pool_name}」。</span>
                      <Button
                        component={Link}
                        to={`/pools/${encodeURIComponent(matchedJoinedPool.pool_id)}`}
                        variant="default"
                        rightSection={<ArrowRight size={15} />}
                      >
                        直接进入
                      </Button>
                    </div>
                  )}

                  <TextInput
                    size="md"
                    label="我在池内的昵称"
                    description="池内唯一，展示在成员列表、用量统计与周期份额中（1～64 字符）"
                    placeholder="例如：Alice"
                    value={nickname}
                    onChange={(e) => setNickname(e.currentTarget.value)}
                    maxLength={64}
                    autoFocus
                  />

                  {joinError && (
                    <div className="notice-bar error" role="alert">
                      {joinError}
                    </div>
                  )}

                  <Button type="submit" size="md" loading={joinBusy} rightSection={<ArrowRight size={16} />} fullWidth>
                    加入拼车池
                  </Button>
                </form>
              </section>
            )}
          </div>
        )}
      </main>
    </div>
  );
}
