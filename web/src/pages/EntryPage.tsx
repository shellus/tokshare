import React, { useEffect, useRef, useState } from 'react';
import {
  ActionIcon,
  Button,
  Checkbox,
  SegmentedControl,
  TextInput,
  useMantineColorScheme,
} from '@mantine/core';
import { Link, useNavigate } from 'react-router-dom';
import { ArrowRight, KeyRound, Moon, Shield, Sun, Terminal } from 'lucide-react';
import { api, ApiError } from '../api/client';
import type { CreatePoolResponse, CreateUserResponse } from '../api/types';
import { useSession } from '../context/SessionContext';
import { CopyButton } from '../components/States';
import { extractAndClearHashKey } from '../utils/keyHash';

export default function EntryPage() {
  const navigate = useNavigate();
  const { session, health, refreshSession } = useSession();
  const { colorScheme, setColorScheme } = useMantineColorScheme();

  const [keyInput, setKeyInput] = useState('');
  const [loginBusy, setLoginBusy] = useState(false);
  const [loginError, setLoginError] = useState<string | null>(null);

  const [createTab, setCreateTab] = useState<'user' | 'pool'>('user');
  const [createName, setCreateName] = useState('');
  const [createBusy, setCreateBusy] = useState(false);
  const [createError, setCreateError] = useState<string | null>(null);

  const [createdUser, setCreatedUser] = useState<CreateUserResponse | null>(null);
  const [createdPool, setCreatedPool] = useState<CreatePoolResponse | null>(null);
  const [savedConfirmed, setSavedConfirmed] = useState(false);

  const hashCheckedRef = useRef(false);

  const loginWithKey = async (rawKey: string) => {
    const trimmed = rawKey.trim();
    if (!trimmed) {
      setLoginError('请输入 12 位个人 KEY 或拼车 KEY');
      return;
    }
    setLoginBusy(true);
    setLoginError(null);
    try {
      const res = await api.loginWithKey(trimmed);
      await refreshSession();
      if (res.type === 'user') {
        navigate('/me');
      } else if (res.type === 'pool' && res.pool) {
        navigate(`/pool/${encodeURIComponent(res.pool.id)}`);
      }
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

  // #key= 片段读取后立即从地址栏移除并自动换取 Cookie 会话
  useEffect(() => {
    if (hashCheckedRef.current) return;
    hashCheckedRef.current = true;
    const hashKey = extractAndClearHashKey(window);
    if (hashKey) {
      void loginWithKey(hashKey);
    }
  }, []);

  const handleLoginSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    void loginWithKey(keyInput);
  };

  const handleCreateSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setCreateError(null);
    if (createTab === 'pool' && !createName.trim()) {
      setCreateError('请填写拼车池名称（1～64 字符）');
      return;
    }
    setCreateBusy(true);
    try {
      if (createTab === 'user') {
        const res = await api.createUser(createName.trim());
        setCreatedUser(res);
        setCreatedPool(null);
        setSavedConfirmed(false);
        setCreateName('');
      } else {
        const res = await api.createPool(createName.trim());
        setCreatedPool(res);
        setCreatedUser(null);
        setSavedConfirmed(false);
        setCreateName('');
      }
    } catch (err) {
      if (err instanceof ApiError) {
        setCreateError(err.message);
      } else {
        setCreateError('创建失败，请稍后重试');
      }
    } finally {
      setCreateBusy(false);
    }
  };

  const enterCreatedSpace = async () => {
    const key = createdUser?.key || createdPool?.key;
    if (!key) return;
    await loginWithKey(key);
  };

  const selfRegisterAllowed = health ? health.self_register : true;

  return (
    <div
      style={{
        minHeight: '100vh',
        background: 'var(--bg-canvas)',
        display: 'flex',
        flexDirection: 'column',
      }}
    >
      {/* Minimal top utility bar */}
      <header className="app-topbar">
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <span
            style={{
              width: 8,
              height: 8,
              borderRadius: 2,
              background: 'var(--accent)',
              display: 'inline-block',
            }}
          />
          <span style={{ fontWeight: 700, fontSize: 15, letterSpacing: '-0.02em' }}>tokshare</span>
          <span className="brand-tagline" style={{ fontSize: 12, color: 'var(--text-muted)' }}>
            用量与配额周期仪表
          </span>
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
          <Button
            component={Link}
            to="/install"
            size="xs"
            variant="subtle"
            color="gray"
            leftSection={<Terminal size={13} />}
            style={{ color: 'var(--text-secondary)' }}
          >
            安装指引
          </Button>
          <Button
            component={Link}
            to="/site-admin"
            size="xs"
            variant="subtle"
            color="gray"
            leftSection={<Shield size={13} />}
            style={{ color: 'var(--text-secondary)' }}
          >
            站点管理
          </Button>
          <ActionIcon
            variant="subtle"
            color="gray"
            size="sm"
            aria-label="切换深浅色主题"
            onClick={() => setColorScheme(colorScheme === 'dark' ? 'light' : 'dark')}
          >
            {colorScheme === 'dark' ? <Sun size={15} /> : <Moon size={15} />}
          </ActionIcon>
        </div>
      </header>

      <main
        style={{
          flex: 1,
          width: '100%',
          maxWidth: 860,
          margin: '0 auto',
          padding: '28px 16px 40px',
          display: 'flex',
          flexDirection: 'column',
          gap: 16,
        }}
      >
        {/* Active session quick resume banner */}
        {session && session.type !== 'none' && (
          <div className="notice-bar info">
            <div>
              当前已登录
              {session.type === 'user'
                ? `个人空间「${session.user?.name || session.user?.id}」`
                : `拼车池「${session.pool?.name || session.pool?.id}」`}
              。你可以直接进入，或在下方输入其他 KEY 切换空间。
            </div>
            <Button
              size="xs"
              rightSection={<ArrowRight size={13} />}
              onClick={() =>
                navigate(
                  session.type === 'user'
                    ? '/me'
                    : `/pool/${encodeURIComponent(session.pool?.id || '')}`,
                )
              }
            >
              进入当前空间
            </Button>
          </div>
        )}

        {/* One-time credential creation receipt (blocks dismissal until user confirms saved) */}
        {(createdUser || createdPool) && (
          <div className="panel" style={{ borderColor: 'var(--status-delayed-border)' }}>
            <div
              className="panel-header"
              style={{ background: 'var(--status-delayed-bg)' }}
            >
              <span style={{ fontWeight: 600, fontSize: 14, color: 'var(--text-primary)' }}>
                {createdUser ? '个人空间已创建 — 请立即保存个人 KEY' : '拼车池已创建 — 请立即保存 KEY 与管理码'}
              </span>
              <span className="status-pill delayed">仅显示一次</span>
            </div>
            <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              <div style={{ fontSize: 13, color: 'var(--text-secondary)' }}>
                服务端仅保存哈希值，离开或关闭本提示后无法再次查看明文。
              </div>

              <div>
                <div style={{ fontSize: 12, color: 'var(--text-muted)', marginBottom: 4 }}>
                  {createdUser ? '个人 KEY（上报、登录、管理均使用此 KEY）' : '拼车 KEY（分享给车友用于查看与加入）'}
                </div>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                  <code className="code-block mono" style={{ fontSize: 16, fontWeight: 700, padding: '6px 12px' }}>
                    {createdUser ? createdUser.key_formatted : createdPool?.key_formatted}
                  </code>
                  <CopyButton
                    value={createdUser ? createdUser.key_formatted : createdPool?.key_formatted || ''}
                    label="复制 KEY"
                  />
                </div>
              </div>

              {createdPool && (
                <div>
                  <div style={{ fontSize: 12, color: 'var(--text-muted)', marginBottom: 4 }}>
                    池管理码（用于改名、合并/拆分额度组、移出成员、轮换 KEY 与销毁池，请勿发给非管理员）
                  </div>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                    <code className="code-block mono" style={{ fontSize: 16, fontWeight: 700, padding: '6px 12px' }}>
                      {createdPool.admin_code_formatted}
                    </code>
                    <CopyButton value={createdPool.admin_code_formatted} label="复制管理码" />
                  </div>
                </div>
              )}

              <Checkbox
                checked={savedConfirmed}
                onChange={(e) => setSavedConfirmed(e.currentTarget.checked)}
                label={
                  createdPool
                    ? '我已妥善保存拼车 KEY 与池管理码，知晓关闭后无法找回'
                    : '我已妥善保存个人 KEY，知晓关闭后无法找回'
                }
              />

              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                <Button
                  disabled={!savedConfirmed || loginBusy}
                  loading={loginBusy}
                  onClick={enterCreatedSpace}
                >
                  进入{createdUser ? '个人空间' : '拼车池'}
                </Button>
                <Button
                  variant="default"
                  disabled={!savedConfirmed}
                  onClick={() => {
                    setCreatedUser(null);
                    setCreatedPool(null);
                    setSavedConfirmed(false);
                  }}
                >
                  关闭提示
                </Button>
              </div>
            </div>
          </div>
        )}

        {/* Two-column workspace entry grid (stacks cleanly on mobile) */}
        <div
          style={{
            display: 'grid',
            gridTemplateColumns: 'repeat(auto-fit, minmax(300px, 1fr))',
            gap: 14,
          }}
        >
          {/* Left: Unified KEY Entry */}
          <section className="panel">
            <div className="panel-header">
              <div style={{ display: 'flex', alignItems: 'center', gap: 7 }}>
                <KeyRound size={15} style={{ color: 'var(--accent-text)' }} />
                <span style={{ fontWeight: 600, fontSize: 14 }}>输入 KEY 进入</span>
              </div>
              <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>自动识别个人 / 拼车</span>
            </div>
            <form className="panel-body" onSubmit={handleLoginSubmit} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              <TextInput
                label="个人 KEY 或拼车 KEY"
                description="12 位字符，忽略大小写与连字符，如 ABCD-1234-EFGH"
                placeholder="XXXX-XXXX-XXXX"
                value={keyInput}
                onChange={(e) => setKeyInput(e.currentTarget.value)}
                autoComplete="off"
                spellCheck={false}
                styles={{
                  input: {
                    fontFamily: 'var(--font-mono)',
                    letterSpacing: '0.06em',
                    textTransform: 'uppercase',
                  },
                }}
              />

              {loginError && (
                <div className="notice-bar error" role="alert" style={{ padding: '7px 10px', fontSize: 12.5 }}>
                  {loginError}
                </div>
              )}

              <Button type="submit" loading={loginBusy} fullWidth>
                进入空间
              </Button>

              <div style={{ fontSize: 12, color: 'var(--text-muted)', lineHeight: 1.5 }}>
                个人 KEY 查看自己全部机器的历史与账号；拼车 KEY 查看池内已共享数据与官方周期份额。支持使用{' '}
                <code className="mono">#key=XXXX-XXXX-XXXX</code> 链接直接进入，打开后会自动从地址栏清除。
              </div>
            </form>
          </section>

          {/* Right: Self-service Creation */}
          <section className="panel">
            <div className="panel-header">
              <span style={{ fontWeight: 600, fontSize: 14 }}>创建新空间</span>
              <SegmentedControl
                size="xs"
                value={createTab}
                onChange={(v) => {
                  setCreateTab(v as 'user' | 'pool');
                  setCreateError(null);
                }}
                data={[
                  { label: '个人空间', value: 'user' },
                  { label: '拼车池', value: 'pool' },
                ]}
              />
            </div>

            <form className="panel-body" onSubmit={handleCreateSubmit} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              {!selfRegisterAllowed ? (
                <div className="notice-bar warn">
                  站点管理员已关闭自助创建，请联系管理员或使用已有 KEY 进入。
                </div>
              ) : (
                <>
                  <TextInput
                    label={createTab === 'user' ? '空间名称（可选）' : '拼车池名称（必填）'}
                    description={
                      createTab === 'user'
                        ? '仅自己可见，最长 64 字符；留空也可创建'
                        : '展示给池内成员与访客，最长 64 字符'
                    }
                    placeholder={createTab === 'user' ? '例如：我的工作站' : '例如：研发小组拼车池'}
                    value={createName}
                    onChange={(e) => setCreateName(e.currentTarget.value)}
                    maxLength={64}
                  />

                  {createError && (
                    <div className="notice-bar error" role="alert" style={{ padding: '7px 10px', fontSize: 12.5 }}>
                      {createError}
                    </div>
                  )}

                  <Button type="submit" variant="default" loading={createBusy} fullWidth>
                    {createTab === 'user' ? '创建个人空间并生成 KEY' : '创建拼车池并生成 KEY 与管理码'}
                  </Button>

                  <div style={{ fontSize: 12, color: 'var(--text-muted)', lineHeight: 1.5 }}>
                    {createTab === 'user'
                      ? '自用只需创建个人空间并在本机安装客户端即可，无需建池。'
                      : '建池后会一次性给出拼车 KEY 与池管理码；成员可在个人空间中自主选择要共享的账号。'}
                  </div>
                </>
              )}
            </form>
          </section>
        </div>

        {/* Concise factual footer strip (not marketing fluff) */}
        <section className="panel panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
          <div style={{ fontSize: 12.5, fontWeight: 600, color: 'var(--text-primary)' }}>
            数据与隐私边界
          </div>
          <div style={{ fontSize: 12.5, color: 'var(--text-secondary)', lineHeight: 1.6 }}>
            客户端仅采集模型调用的时间、模型名、Token 分量与官方配额百分比，不采集对话内容、会话标题、工作目录与代码，不上传任何 OAuth 或完整 API 凭据。车友仅可见你明确共享给该池的账号及对应时段数据。
          </div>
        </section>
      </main>
    </div>
  );
}
