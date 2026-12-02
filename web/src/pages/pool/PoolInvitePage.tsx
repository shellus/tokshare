import { useMemo, useState } from 'react';
import { Button, Collapse, SegmentedControl } from '@mantine/core';
import { Link } from 'react-router-dom';
import { ChevronDown, ChevronRight, KeyRound, Link2, Settings, Terminal } from 'lucide-react';
import { CopyButton } from '../../components/States';
import { formatKeyDisplay } from '../../utils/format';
import {
  buildAgentInstallPrompt,
  buildOneLineInstallCommand,
  detectDefaultOs,
  type OsKind,
} from '../../utils/installCmd';
import { usePoolOutlet } from './PoolLayout';

export default function PoolInvitePage() {
  const { poolId, poolInfo } = usePoolOutlet();
  const [os, setOs] = useState<OsKind>(() => detectDefaultOs());
  const [aiOpen, setAiOpen] = useState(false);

  const keyDisplay = poolInfo.key_formatted || (poolInfo.key ? formatKeyDisplay(poolInfo.key) : '');
  const invitePath = poolInfo.invite_path || (keyDisplay ? `/join/${encodeURIComponent(keyDisplay)}` : '');
  const inviteUrl = invitePath ? `${window.location.origin}${invitePath}` : '';

  const cmdOpts = useMemo(
    () => ({
      os,
      mode: 'invite_new' as const,
      serverUrl: window.location.origin,
      poolKey: keyDisplay || undefined,
    }),
    [os, keyDisplay],
  );

  const cliCommand = useMemo(() => buildOneLineInstallCommand(cmdOpts), [cmdOpts]);
  const agentPrompt = useMemo(() => buildAgentInstallPrompt(cmdOpts), [cmdOpts]);

  return (
    <div className="page-stack-narrow">
      <div className="page-header">
        <div>
          <h1 className="page-title">{poolInfo.name} · 邀请成员</h1>
          <p className="page-subtitle">
            拼车 KEY 仅作邀请码，不能直接匿名查看本池数据；把邀请链接或一行安装命令发给车友即可加入。
          </p>
        </div>
        {poolInfo.is_owner && (
          <Button
            component={Link}
            to={`/pools/${encodeURIComponent(poolId)}/admin`}
            variant="default"
            leftSection={<Settings size={15} />}
          >
            轮换拼车 KEY
          </Button>
        )}
      </div>

      {/* 1. Invite Link & Pool KEY */}
      <section className="panel">
        <div className="panel-header">
          <div className="action-row">
            <Link2 size={18} style={{ color: 'var(--accent-text)' }} />
            <h2 className="panel-title">网页邀请链接</h2>
          </div>
          <span className="status-pill neutral">当前成员 {poolInfo.member_count} 人</span>
        </div>
        <div className="panel-body-stack">
          <div className="text-secondary">
            车友打开链接后登录或注册并填写池内昵称即可加入，之后在「共享」页勾选要共享的账号。
          </div>
          {inviteUrl ? (
            <div className="action-row">
              <code className="code-block" style={{ flex: 1 }}>
                {inviteUrl}
              </code>
              <CopyButton value={inviteUrl} label="复制邀请链接" size="md" variant="filled" />
            </div>
          ) : (
            <div className="notice-bar warn">当前未能获取到拼车 KEY，请刷新页面或联系所有者。</div>
          )}

          {keyDisplay && (
            <div className="setting-row setting-row-divider">
              <div className="action-row">
                <KeyRound size={16} style={{ color: 'var(--text-muted)' }} />
                <span className="text-secondary">拼车 KEY：</span>
                <code className="key-display">{keyDisplay}</code>
              </div>
              <CopyButton value={keyDisplay} label="复制拼车 KEY" />
            </div>
          )}
        </div>
      </section>

      {/* 2. One-line CLI invite command (primary alternative for new machines) */}
      {keyDisplay && (
        <section className="panel">
          <div className="panel-header">
            <div className="action-row">
              <Terminal size={18} style={{ color: 'var(--accent-text)' }} />
              <h2 className="panel-title">车友一行命令直接安装并加入</h2>
            </div>
            <SegmentedControl
              value={os}
              onChange={(v) => setOs(v as OsKind)}
              data={[
                { label: 'macOS / Linux', value: 'unix' },
                { label: 'Windows (PowerShell)', value: 'windows' },
              ]}
            />
          </div>
          <div className="panel-body-stack">
            <div className="text-secondary">
              尚未安装客户端的车友可直接执行此命令：自动创建个人空间并加入本池，执行前将{' '}
              <code className="mono">&lt;池内昵称&gt;</code> 替换为自己的昵称即可。
            </div>

            <pre className="code-block">{cliCommand}</pre>

            <div className="setting-row">
              <div className="action-row">
                <CopyButton value={cliCommand} label="复制命令" size="md" variant="filled" />
                <span className="text-secondary">发给车友，在终端替换昵称后粘贴执行</span>
              </div>

              <Button
                variant="subtle"
                color="gray"
                leftSection={aiOpen ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
                onClick={() => setAiOpen((v) => !v)}
              >
                或发给 AI 助手代装
              </Button>
            </div>

            <Collapse in={aiOpen}>
              <div className="inset-box form-stack" style={{ gap: 10 }}>
                <div className="setting-row">
                  <span className="text-secondary">发给 AI 编码助手代为安装并加入本池：</span>
                  <CopyButton value={agentPrompt} label="复制这句话" />
                </div>
                <pre className="code-block">{agentPrompt}</pre>
              </div>
            </Collapse>
          </div>
        </section>
      )}
    </div>
  );
}
