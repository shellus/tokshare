import React, { useState } from 'react';
import { Button, PasswordInput, SegmentedControl, TextInput } from '@mantine/core';
import { KeyRound, LogIn, UserPlus } from 'lucide-react';
import { api, ApiError } from '../api/client';
import { validatePassword, validateUsername } from '../utils/validation';

interface AuthFormProps {
  initialTab?: 'login' | 'register';
  selfRegisterAllowed: boolean;
  onAuthenticated: () => Promise<void> | void;
  submitLabelLogin?: string;
  submitLabelRegister?: string;
}

export function AuthForm({
  initialTab = 'login',
  selfRegisterAllowed,
  onAuthenticated,
  submitLabelLogin = '登录',
  submitLabelRegister = '注册并进入',
}: AuthFormProps) {
  const [tab, setTab] = useState<'login' | 'register'>(initialTab);
  const [useKeyLogin, setUseKeyLogin] = useState(false);

  // Password login
  const [loginUsername, setLoginUsername] = useState('');
  const [loginPassword, setLoginPassword] = useState('');

  // Personal KEY login (secondary)
  const [personalKey, setPersonalKey] = useState('');

  // Register
  const [regUsername, setRegUsername] = useState('');
  const [regPassword, setRegPassword] = useState('');
  const [regConfirm, setRegConfirm] = useState('');
  const [regName, setRegName] = useState('');

  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const handlePasswordLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    const uname = loginUsername.trim();
    if (!uname || !loginPassword) {
      setError('请输入用户名和密码');
      return;
    }
    setBusy(true);
    try {
      await api.loginWithPassword(uname, loginPassword);
      await onAuthenticated();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '登录失败，请检查网络连接');
    } finally {
      setBusy(false);
    }
  };

  const handleKeyLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    const trimmed = personalKey.trim();
    if (!trimmed) {
      setError('请输入 12 位个人 KEY');
      return;
    }
    setBusy(true);
    try {
      await api.loginWithKey(trimmed);
      await onAuthenticated();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '登录失败，请检查网络连接');
    } finally {
      setBusy(false);
    }
  };

  const handleRegister = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    const uErr = validateUsername(regUsername);
    if (uErr) {
      setError(uErr);
      return;
    }
    const pErr = validatePassword(regPassword);
    if (pErr) {
      setError(pErr);
      return;
    }
    if (regPassword !== regConfirm) {
      setError('两次输入的密码不一致');
      return;
    }
    setBusy(true);
    try {
      await api.register({
        username: regUsername.trim(),
        password: regPassword,
        name: regName.trim() || undefined,
      });
      await onAuthenticated();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '注册失败，请稍后重试');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="auth-card">
      <div className="panel-header">
        <SegmentedControl
          fullWidth
          value={tab}
          onChange={(v) => {
            setTab(v as 'login' | 'register');
            setError(null);
          }}
          data={[
            { label: '登录', value: 'login' },
            { label: '注册', value: 'register' },
          ]}
          style={{ width: '100%' }}
        />
      </div>

      <div className="auth-card-body">
        {tab === 'login' ? (
          !useKeyLogin ? (
            <form className="form-stack" onSubmit={handlePasswordLogin}>
              <TextInput
                size="md"
                label="用户名"
                placeholder="输入用户名"
                value={loginUsername}
                onChange={(e) => setLoginUsername(e.currentTarget.value)}
                autoComplete="username"
                spellCheck={false}
              />
              <PasswordInput
                size="md"
                label="密码"
                placeholder="输入登录密码"
                value={loginPassword}
                onChange={(e) => setLoginPassword(e.currentTarget.value)}
                autoComplete="current-password"
              />

              {error && (
                <div className="notice-bar error" role="alert">
                  {error}
                </div>
              )}

              <Button type="submit" size="md" loading={busy} leftSection={<LogIn size={16} />} fullWidth>
                {submitLabelLogin}
              </Button>

              <div className="setting-row-divider" style={{ textAlign: 'center' }}>
                <Button
                  type="button"
                  variant="subtle"
                  color="gray"
                  leftSection={<KeyRound size={15} />}
                  onClick={() => {
                    setUseKeyLogin(true);
                    setError(null);
                  }}
                >
                  用个人 KEY 登录（CLI 创建的账号）
                </Button>
              </div>
            </form>
          ) : (
            <form className="form-stack" onSubmit={handleKeyLogin}>
              <TextInput
                size="md"
                label="个人 KEY"
                description="12 位字符，忽略大小写与连字符；仅接受个人 KEY，拼车 KEY 请登录后加入"
                placeholder="XXXX-XXXX-XXXX"
                value={personalKey}
                onChange={(e) => setPersonalKey(e.currentTarget.value)}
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

              {error && (
                <div className="notice-bar error" role="alert">
                  {error}
                </div>
              )}

              <Button type="submit" size="md" loading={busy} leftSection={<KeyRound size={16} />} fullWidth>
                使用个人 KEY 登录
              </Button>

              <div className="text-caption">
                如果你是通过命令行受邀安装自动创建的账号，用个人 KEY 登录后可在「设置」补充用户名和密码。
              </div>

              <div className="setting-row-divider" style={{ textAlign: 'center' }}>
                <Button
                  type="button"
                  variant="subtle"
                  color="gray"
                  onClick={() => {
                    setUseKeyLogin(false);
                    setError(null);
                  }}
                >
                  改用用户名和密码登录
                </Button>
              </div>
            </form>
          )
        ) : !selfRegisterAllowed ? (
          <div className="notice-bar warn">
            站点管理员已关闭自助注册，请联系管理员或使用已有账号登录。
          </div>
        ) : (
          <form className="form-stack" onSubmit={handleRegister}>
            <TextInput
              size="md"
              label="用户名"
              description="3～32 位字母、数字、_、-、.，不区分大小写唯一"
              placeholder="例如：alice"
              value={regUsername}
              onChange={(e) => setRegUsername(e.currentTarget.value)}
              autoComplete="username"
              spellCheck={false}
              maxLength={32}
            />
            <PasswordInput
              size="md"
              label="密码"
              description="8～72 字节"
              placeholder="设置登录密码"
              value={regPassword}
              onChange={(e) => setRegPassword(e.currentTarget.value)}
              autoComplete="new-password"
            />
            <PasswordInput
              size="md"
              label="确认密码"
              placeholder="再次输入密码"
              value={regConfirm}
              onChange={(e) => setRegConfirm(e.currentTarget.value)}
              autoComplete="new-password"
            />
            <TextInput
              size="md"
              label="显示名称（可选）"
              description="仅自己可见，留空时默认使用用户名"
              placeholder="例如：Alice"
              value={regName}
              onChange={(e) => setRegName(e.currentTarget.value)}
              maxLength={64}
            />

            {error && (
              <div className="notice-bar error" role="alert">
                {error}
              </div>
            )}

            <Button type="submit" size="md" loading={busy} leftSection={<UserPlus size={16} />} fullWidth>
              {submitLabelRegister}
            </Button>

            <div className="text-caption">
              注册后自动登录并生成个人 KEY，随时可在面板的「安装客户端」与「设置」中查看和复制。
            </div>
          </form>
        )}
      </div>
    </div>
  );
}
