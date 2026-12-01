import React, { useEffect, useState } from 'react';
import { Button, Checkbox, Modal, TextInput } from '@mantine/core';
import { useNavigate } from 'react-router-dom';
import { api, ApiError } from '../../api/client';
import type { RotateKeyResponse } from '../../api/types';
import { CopyButton } from '../../components/States';
import { useSession } from '../../context/SessionContext';
import { formatDateTime } from '../../utils/format';

export default function PersonalSettingsPage() {
  const { meProfile, refreshSession, refreshPersonalMeta } = useSession();
  const navigate = useNavigate();

  const [name, setName] = useState(meProfile?.name || '');
  const [renameBusy, setRenameBusy] = useState(false);
  const [notice, setNotice] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);

  // Rotate KEY
  const [rotateConfirmOpen, setRotateConfirmOpen] = useState(false);
  const [rotateBusy, setRotateBusy] = useState(false);
  const [rotatedKey, setRotatedKey] = useState<RotateKeyResponse | null>(null);
  const [savedRotated, setSavedRotated] = useState(false);

  // Destroy Space
  const [destroyOpen, setDestroyOpen] = useState(false);
  const [destroyText, setDestroyText] = useState('');
  const [destroyBusy, setDestroyBusy] = useState(false);

  useEffect(() => {
    if (meProfile?.name !== undefined) {
      setName(meProfile.name);
    }
  }, [meProfile?.name]);

  const handleRename = async (e: React.FormEvent) => {
    e.preventDefault();
    setRenameBusy(true);
    setNotice(null);
    try {
      await api.renameMe(name.trim());
      await refreshPersonalMeta();
      setNotice({ kind: 'info', text: '空间名称已更新。' });
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '更新名称失败' });
    } finally {
      setRenameBusy(false);
    }
  };

  const handleRotateKey = async () => {
    setRotateBusy(true);
    setNotice(null);
    try {
      const res = await api.rotateMeKey();
      setRotatedKey(res);
      setSavedRotated(false);
      setRotateConfirmOpen(false);
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '轮换 KEY 失败' });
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
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14, maxWidth: 760 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">个人空间设置</h1>
          <p className="page-subtitle">
            空间 ID：<span className="mono">{meProfile?.id || '—'}</span> · 创建于{' '}
            {formatDateTime(meProfile?.created_at)}
          </p>
        </div>
      </div>

      {notice && (
        <div className={`notice-bar ${notice.kind === 'error' ? 'error' : 'info'}`}>
          {notice.text}
        </div>
      )}

      {rotatedKey && (
        <section className="panel" style={{ borderColor: 'var(--status-delayed-border)' }}>
          <div className="panel-header" style={{ background: 'var(--status-delayed-bg)' }}>
            <span style={{ fontWeight: 600 }}>新个人 KEY 已生成（仅显示一次）</span>
            <span className="status-pill delayed">请立即保存</span>
          </div>
          <div className="panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
            <div style={{ display: 'flex', gap: 8, alignItems: 'center', flexWrap: 'wrap' }}>
              <code className="code-block mono" style={{ fontSize: 16, fontWeight: 700, padding: '6px 12px' }}>
                {rotatedKey.key_formatted}
              </code>
              <CopyButton value={rotatedKey.key_formatted} label="复制新 KEY" />
            </div>
            <div style={{ fontSize: 12.5, color: 'var(--text-secondary)' }}>
              旧个人 KEY 及其他设备上的浏览器会话已立即失效；各机器客户端需更新目标配置中的个人 KEY 才能继续上报。
            </div>
            <Checkbox
              checked={savedRotated}
              onChange={(e) => setSavedRotated(e.currentTarget.checked)}
              label="我已妥善保存新个人 KEY，知晓关闭后无法再次查看"
            />
            <div>
              <Button
                size="xs"
                variant="default"
                disabled={!savedRotated}
                onClick={() => {
                  setRotatedKey(null);
                  setSavedRotated(false);
                }}
              >
                确认关闭
              </Button>
            </div>
          </div>
        </section>
      )}

      {/* Rename */}
      <section className="panel">
        <div className="panel-header">
          <span style={{ fontWeight: 600, fontSize: 14 }}>空间名称</span>
        </div>
        <form className="panel-body" onSubmit={handleRename} style={{ display: 'flex', gap: 10, alignItems: 'flex-end', flexWrap: 'wrap' }}>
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

      {/* Rotate Key */}
      <section className="panel">
        <div className="panel-header">
          <span style={{ fontWeight: 600, fontSize: 14 }}>轮换个人 KEY</span>
        </div>
        <div className="panel-body" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
          <div style={{ fontSize: 13, color: 'var(--text-secondary)', maxWidth: 520 }}>
            若怀疑个人 KEY 泄露，可立即轮换。轮换后旧 KEY 立刻失效，当前浏览器会话会自动刷新，但所有机器上的客户端必须更新为新 KEY。
          </div>
          <Button variant="default" onClick={() => setRotateConfirmOpen(true)}>
            轮换个人 KEY
          </Button>
        </div>
      </section>

      {/* Danger: Destroy */}
      <section className="panel" style={{ borderColor: 'var(--status-offline-border)' }}>
        <div className="panel-header">
          <span style={{ fontWeight: 600, fontSize: 14, color: 'var(--status-offline)' }}>销毁个人空间</span>
        </div>
        <div className="panel-body" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 12, flexWrap: 'wrap' }}>
          <div style={{ fontSize: 13, color: 'var(--text-secondary)', maxWidth: 520 }}>
            永久删除本空间的全部主机、账号、用量事件、配额观测与共享记录，不可恢复。已加入的拼车池会移除你的数据，并将相关历史周期标记为不完整。
          </div>
          <Button color="red" variant="light" onClick={() => { setDestroyText(''); setDestroyOpen(true); }}>
            销毁个人空间
          </Button>
        </div>
      </section>

      <Modal
        opened={rotateConfirmOpen}
        onClose={() => setRotateConfirmOpen(false)}
        title="确认轮换个人 KEY"
        size="sm"
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12, fontSize: 13 }}>
          <div>轮换后旧个人 KEY 将立即失效，你需要在所有机器上更新客户端配置。确定继续？</div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <Button variant="default" onClick={() => setRotateConfirmOpen(false)}>
              取消
            </Button>
            <Button loading={rotateBusy} onClick={handleRotateKey}>
              确认轮换
            </Button>
          </div>
        </div>
      </Modal>

      <Modal
        opened={destroyOpen}
        onClose={() => setDestroyOpen(false)}
        title="永久销毁个人空间"
        size="sm"
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12, fontSize: 13 }}>
          <div className="notice-bar error">
            此操作不可撤销。将永久删除你的全部数据，并在关联拼车池记录“成员已销毁”的不完整周期标记。
          </div>
          <TextInput
            label='请输入 "DESTROY" 以确认销毁'
            value={destroyText}
            onChange={(e) => setDestroyText(e.currentTarget.value)}
            placeholder="DESTROY"
          />
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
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
