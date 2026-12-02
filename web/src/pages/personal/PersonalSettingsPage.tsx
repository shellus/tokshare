import React, { useEffect, useState } from 'react';
import { Button, Modal, PasswordInput, TextInput } from '@mantine/core';
import { Link, useNavigate } from 'react-router-dom';
import { Eye, EyeOff, KeyRound, RefreshCw, Terminal, X } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import { CopyButton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import { formatDateTime } from '../../utils/format';
import { validatePassword, validateUsername } from '../../utils/validation';

export default function PersonalSettingsPage() {
  const { session, meProfile, refreshSession, refreshPersonalMeta } = useSession();
  const navigate = useNavigate();

  const user = session?.user;
  const hasPassword = Boolean(user?.has_password);

  // Basic display name
  const [name, setName] = useState(meProfile?.name || user?.name || '');
  const [renameBusy, setRenameBusy] = useState(false);

  // Credentials (username + password)
  const [username, setUsername] = useState(user?.username || '');
  const [currentPassword, setCurrentPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [credBusy, setCredBusy] = useState(false);

  // Personal KEY view & rotate
  const [keyFormatted, setKeyFormatted] = useState<string | null>(null);
  const [keyLoading, setKeyLoading] = useState(true);
  const [keyUnavailable, setKeyUnavailable] = useState(false);
  const [showKey, setShowKey] = useState(false);
  const [rotateConfirmOpen, setRotateConfirmOpen] = useState(false);
  const [rotateBusy, setRotateBusy] = useState(false);

  // Destroy Space
  const [destroyOpen, setDestroyOpen] = useState(false);
  const [destroyText, setDestroyText] = useState('');
  const [destroyBusy, setDestroyBusy] = useState(false);

  const [notice, setNotice] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);

  useEffect(() => {
    if (meProfile?.name !== undefined) {
      setName(meProfile.name);
    }
  }, [meProfile?.name]);

  useEffect(() => {
    if (user?.username !== undefined && user.username !== null) {
      setUsername(user.username);
    }
  }, [user?.username]);

  useEffect(() => {
    let active = true;
    setKeyLoading(true);
    api
      .getMeKey()
      .then((res) => {
        if (!active) return;
        setKeyFormatted(res.key_formatted || res.key);
        setKeyUnavailable(false);
      })
      .catch((err) => {
        if (!active) return;
        if (err instanceof ApiError && (err.status === 404 || err.code === 'key_unavailable')) {
          setKeyUnavailable(true);
          setKeyFormatted(null);
        }
      })
      .finally(() => {
        if (active) setKeyLoading(false);
      });
    return () => {
      active = false;
    };
  }, []);

  const handleRename = async (e: React.FormEvent) => {
    e.preventDefault();
    setRenameBusy(true);
    setNotice(null);
    try {
      await api.renameMe(name.trim());
      await Promise.all([refreshPersonalMeta(), refreshSession()]);
      setNotice({ kind: 'info', text: '显示名称已更新。' });
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '更新名称失败' });
    } finally {
      setRenameBusy(false);
    }
  };

  const handleCredentialsSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setNotice(null);

    const trimmedUser = username.trim();
    const userChanged = trimmedUser !== (user?.username || '');
    const passwordProvided = newPassword.length > 0;

    if (!hasPassword) {
      // 首次设置：须设置用户名与密码
      const uErr = validateUsername(trimmedUser);
      if (uErr) {
        setNotice({ kind: 'error', text: uErr });
        return;
      }
      const pErr = validatePassword(newPassword);
      if (pErr) {
        setNotice({ kind: 'error', text: pErr });
        return;
      }
      if (newPassword !== confirmPassword) {
        setNotice({ kind: 'error', text: '两次输入的新密码不一致' });
        return;
      }
    } else {
      if (!userChanged && !passwordProvided) {
        setNotice({ kind: 'error', text: '请修改用户名或填写新密码后再保存' });
        return;
      }
      if (userChanged) {
        const uErr = validateUsername(trimmedUser);
        if (uErr) {
          setNotice({ kind: 'error', text: uErr });
          return;
        }
      }
      if (passwordProvided) {
        const pErr = validatePassword(newPassword);
        if (pErr) {
          setNotice({ kind: 'error', text: pErr });
          return;
        }
        if (newPassword !== confirmPassword) {
          setNotice({ kind: 'error', text: '两次输入的新密码不一致' });
          return;
        }
      }
      if (!currentPassword) {
        setNotice({ kind: 'error', text: '修改用户名或密码必须输入当前密码' });
        return;
      }
    }

    setCredBusy(true);
    try {
      await api.updateMeCredentials({
        username: userChanged || !hasPassword ? trimmedUser : undefined,
        password: passwordProvided ? newPassword : undefined,
        current_password: hasPassword ? currentPassword : undefined,
      });
      setCurrentPassword('');
      setNewPassword('');
      setConfirmPassword('');
      await refreshSession();
      setNotice({
        kind: 'info',
        text: hasPassword ? '登录凭据已更新。' : '用户名与密码已设置，之后可直接用账号密码登录网页。',
      });
    } catch (err) {
      setNotice({
        kind: 'error',
        text: err instanceof ApiError ? err.message : '更新登录凭据失败',
      });
    } finally {
      setCredBusy(false);
    }
  };

  const handleRotateKey = async () => {
    setRotateBusy(true);
    setNotice(null);
    try {
      const res = await api.rotateMeKey();
      setKeyFormatted(res.key_formatted || res.key);
      setKeyUnavailable(false);
      setShowKey(true);
      setRotateConfirmOpen(false);
      setNotice({
        kind: 'info',
        text: '新个人 KEY 已生成并生效。旧 KEY 及其他设备会话已失效，请前往各机器更新客户端配置。',
      });
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '轮换个人 KEY 失败' });
    } finally {
      setRotateBusy(false);
    }
  };

  const handleDestroy = async () => {
    setDestroyBusy(true);
    setNotice(null);
    try {
      await api.destroyMe();
      await refreshSession();
      navigate('/');
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '销毁个人空间失败' });
      setDestroyBusy(false);
    }
  };

  return (
    <div className="page-stack-narrow">
      <div className="page-header">
        <div>
          <h1 className="page-title">账号与设置</h1>
          <p className="page-subtitle">
            空间 ID：<span className="mono">{meProfile?.id || user?.id || '—'}</span> · 创建于{' '}
            {formatDateTime(meProfile?.created_at || user?.created_at)}
          </p>
        </div>
      </div>

      {notice && (
        <div className={`notice-bar ${notice.kind === 'error' ? 'error' : 'info'}`}>
          <span>{notice.text}</span>
          <button
            type="button"
            onClick={() => setNotice(null)}
            aria-label="关闭提示"
            className="notice-close-btn"
          >
            <X size={16} />
          </button>
        </div>
      )}

      {/* 1. Username & Password */}
      <section className="panel">
        <div className="panel-header">
          <h2 className="panel-title">{hasPassword ? '用户名与登录密码' : '设置用户名与登录密码'}</h2>
          <span className={`status-pill ${hasPassword ? 'online' : 'delayed'}`}>
            {hasPassword ? '已设密码' : '未设密码'}
          </span>
        </div>
        <form className="panel-body-stack" onSubmit={handleCredentialsSubmit}>
          {!hasPassword && (
            <div className="notice-bar warn">
              当前账号由命令行创建且尚未设置密码。设置用户名和密码后，即可直接登录网页管理数据与拼车池。
            </div>
          )}

          <div className="form-grid">
            <TextInput
              label="用户名"
              description="3～32 位字母、数字、_、-、.，不区分大小写唯一"
              placeholder="例如：alice"
              value={username}
              onChange={(e) => setUsername(e.currentTarget.value)}
              maxLength={32}
              autoComplete="username"
              spellCheck={false}
            />
            {hasPassword && (
              <PasswordInput
                label="当前密码"
                description="修改用户名或密码时必填"
                placeholder="输入当前登录密码"
                value={currentPassword}
                onChange={(e) => setCurrentPassword(e.currentTarget.value)}
                autoComplete="current-password"
              />
            )}
          </div>

          <div className="form-grid">
            <PasswordInput
              label={hasPassword ? '新密码（留空则不修改）' : '设置密码'}
              description="8～72 字节"
              placeholder={hasPassword ? '输入新密码' : '设置登录密码'}
              value={newPassword}
              onChange={(e) => setNewPassword(e.currentTarget.value)}
              autoComplete="new-password"
            />
            <PasswordInput
              label="确认新密码"
              description="再次输入以核对"
              placeholder="再次输入密码"
              value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.currentTarget.value)}
              autoComplete="new-password"
            />
          </div>

          <div>
            <Button type="submit" size="md" loading={credBusy}>
              {hasPassword ? '保存用户名与密码' : '设置用户名和密码'}
            </Button>
          </div>
        </form>
      </section>

      {/* 2. Personal KEY (View / Copy / Rotate) */}
      <section className="panel">
        <div className="panel-header">
          <div className="action-row">
            <KeyRound size={18} style={{ color: 'var(--accent-text)' }} />
            <h2 className="panel-title">个人 KEY（客户端上报凭据）</h2>
          </div>
          <Button
            component={Link}
            to="/me/install"
            variant="subtle"
            leftSection={<Terminal size={15} />}
          >
            前往安装客户端
          </Button>
        </div>
        <div className="panel-body-stack">
          <div className="text-secondary">
            个人 KEY 仅用于本机客户端向服务端上报用量与配额；多台机器填写同一个人 KEY 会自动归到你的账号下。
          </div>

          {keyLoading ? (
            <div className="text-muted">正在加载个人 KEY...</div>
          ) : keyFormatted ? (
            <div className="action-row">
              <code className="key-display" aria-label="个人 KEY">
                {showKey ? keyFormatted : '••••-••••-••••'}
              </code>
              <Button
                variant="default"
                leftSection={showKey ? <EyeOff size={15} /> : <Eye size={15} />}
                onClick={() => setShowKey((v) => !v)}
              >
                {showKey ? '隐藏' : '查看'}
              </Button>
              <CopyButton value={keyFormatted} label="复制 KEY" />
            </div>
          ) : keyUnavailable ? (
            <div className="notice-bar warn">
              旧版本创建的账号尚未缓存个人 KEY 原文。客户端正常上报一次或用个人 KEY 登录一次后会自动回填；你也可以立即轮换生成新 KEY。
            </div>
          ) : (
            <div className="text-muted">暂无法获取个人 KEY。</div>
          )}

          <div className="setting-row setting-row-divider">
            <div className="setting-desc">
              若怀疑个人 KEY 泄露可随时轮换。轮换后旧 KEY 立即失效，<strong className="text-strong">所有已安装客户端的机器都需要用新 KEY 重新安装或更新目标配置</strong>。
            </div>
            <Button
              variant="default"
              leftSection={<RefreshCw size={15} />}
              onClick={() => setRotateConfirmOpen(true)}
            >
              轮换个人 KEY
            </Button>
          </div>
        </div>
      </section>

      {/* 3. Display Name */}
      <section className="panel">
        <div className="panel-header">
          <h2 className="panel-title">空间显示名称</h2>
        </div>
        <form className="panel-body form-row" onSubmit={handleRename}>
          <TextInput
            label="显示名称（仅本人可见）"
            value={name}
            onChange={(e) => setName(e.currentTarget.value)}
            maxLength={64}
            style={{ flex: 1, minWidth: 220 }}
          />
          <Button type="submit" loading={renameBusy}>
            保存名称
          </Button>
        </form>
      </section>

      {/* 4. Danger: Destroy */}
      <section className="panel panel-danger">
        <div className="panel-header">
          <h2 className="panel-title panel-title-danger">销毁个人空间</h2>
        </div>
        <div className="panel-body setting-row">
          <div className="setting-desc">
            永久删除你的账号、全部主机、AI 账号、用量事件、配额观测与共享记录，不可恢复。已加入的拼车池会移除你的数据，并将相关历史周期标记为不完整。
          </div>
          <Button
            color="red"
            variant="light"
            onClick={() => {
              setDestroyText('');
              setDestroyOpen(true);
            }}
          >
            销毁个人空间
          </Button>
        </div>
      </section>

      {/* Rotate Confirm Modal */}
      <Modal
        opened={rotateConfirmOpen}
        onClose={() => setRotateConfirmOpen(false)}
        title="确认轮换个人 KEY"
        size="md"
      >
        <div className="form-stack">
          <div className="notice-bar warn">
            轮换后旧个人 KEY 将立即失效，<strong>所有已安装客户端的机器都需要用新 KEY 重新安装或更新配置</strong>才能继续上报。
          </div>
          <div className="text-secondary">
            当前浏览器登录会话不受影响，新 KEY 会立即可见并自动同步到「安装客户端」页面。确定继续？
          </div>
          <div className="action-row" style={{ justifyContent: 'flex-end' }}>
            <Button variant="default" onClick={() => setRotateConfirmOpen(false)}>
              取消
            </Button>
            <Button loading={rotateBusy} onClick={handleRotateKey}>
              确认轮换
            </Button>
          </div>
        </div>
      </Modal>

      {/* Destroy Confirm Modal */}
      <Modal
        opened={destroyOpen}
        onClose={() => setDestroyOpen(false)}
        title="永久销毁个人空间"
        size="md"
      >
        <div className="form-stack">
          <div className="notice-bar error">
            此操作不可撤销。将永久删除你的全部数据，并在关联拼车池记录“成员已销毁”的不完整周期标记。
          </div>
          <TextInput
            label='请输入 "DESTROY" 以确认销毁'
            value={destroyText}
            onChange={(e) => setDestroyText(e.currentTarget.value)}
            placeholder="DESTROY"
          />
          <div className="action-row" style={{ justifyContent: 'flex-end' }}>
            <Button variant="default" onClick={() => setDestroyOpen(false)}>
              取消
            </Button>
            <Button
              color="red"
              disabled={destroyText.trim() !== 'DESTROY'}
              loading={destroyBusy}
              onClick={handleDestroy}
            >
              永久销毁
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  );
}
