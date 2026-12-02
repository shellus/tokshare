import { useMemo, useState } from 'react';
import { ActionIcon, Button, SegmentedControl, TextInput, useMantineColorScheme } from '@mantine/core';
import { Link } from 'react-router-dom';
import { ArrowLeft, Moon, Sun, Terminal } from 'lucide-react';
import { CopyButton } from '../components/States';
import { useUrlFilterState } from '../hooks/useUrlFilterState';
import {
  buildAgentInstallPrompt,
  buildDirectBinaryInstallCommand,
  buildOneLineInstallCommand,
  type InstallMode,
  type OsKind,
} from '../utils/installCmd';

const FILTER_SCHEMA = {
  defaults: {
    os: 'unix',
    mode: 'personal',
  },
  validate: {
    os: (v: string) => (v === 'unix' || v === 'windows' ? v : null),
    mode: (v: string) =>
      v === 'personal' || v === 'invite_new' || v === 'invite_existing' ? v : null,
  },
};

export default function InstallGuidePage() {
  const { colorScheme, setColorScheme } = useMantineColorScheme();
  const { filters, setFilters } = useUrlFilterState('tokshare:install:v1', FILTER_SCHEMA);

  const os = filters.os as OsKind;
  const mode = filters.mode as InstallMode;

  // KEY 和昵称仅保留在本地控件状态，绝不进入 URL query
  const [serverUrl, setServerUrl] = useState(() => window.location.origin);
  const [personalKey, setPersonalKey] = useState('');
  const [poolKey, setPoolKey] = useState('');
  const [nickname, setNickname] = useState('');

  const cmdOpts = useMemo(
    () => ({
      os,
      mode,
      serverUrl: serverUrl.trim() || window.location.origin,
      personalKey,
      poolKey,
      nickname,
    }),
    [os, mode, serverUrl, personalKey, poolKey, nickname],
  );

  const command = useMemo(() => buildOneLineInstallCommand(cmdOpts), [cmdOpts]);
  const directBinaryCmd = useMemo(() => buildDirectBinaryInstallCommand(cmdOpts), [cmdOpts]);
  const agentPrompt = useMemo(() => buildAgentInstallPrompt(cmdOpts), [cmdOpts]);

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
            返回
          </Button>
          <span style={{ color: 'var(--border-strong)' }}>/</span>
          <Terminal size={15} style={{ color: 'var(--accent-text)' }} />
          <span style={{ fontWeight: 600, fontSize: 14 }}>客户端安装指引</span>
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

      <main
        style={{
          maxWidth: 880,
          margin: '0 auto',
          padding: '20px 16px 40px',
          display: 'flex',
          flexDirection: 'column',
          gap: 14,
        }}
      >
        <div className="page-header" style={{ marginBottom: 0 }}>
          <div>
            <h1 className="page-title">一行命令安装客户端</h1>
            <p className="page-subtitle">
              自动下载验签二进制、写入配置、接入 statusLine / 插件配额观测并注册用户级后台自启；卸载时可完整还原第三方配置。
            </p>
          </div>
        </div>

        <section className="panel panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: 12, alignItems: 'center', justifyContent: 'space-between' }}>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
              <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>操作系统</span>
              <SegmentedControl
                size="xs"
                value={os}
                onChange={(v) => setFilters({ os: v })}
                data={[
                  { label: 'macOS / Linux', value: 'unix' },
                  { label: 'Windows (PowerShell)', value: 'windows' },
                ]}
              />
            </div>

            <div style={{ display: 'flex', flexDirection: 'column', gap: 4, maxWidth: '100%' }}>
              <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>安装场景</span>
              <SegmentedControl
                size="xs"
                value={mode}
                onChange={(v) => setFilters({ mode: v })}
                data={[
                  { label: '1. 自用(有KEY)', value: 'personal' },
                  { label: '2. 受邀(无KEY)', value: 'invite_new' },
                  { label: '3. 受邀(有KEY)', value: 'invite_existing' },
                ]}
              />
            </div>
          </div>

          <div
            style={{
              display: 'grid',
              gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))',
              gap: 10,
            }}
          >
            <TextInput
              label="服务器地址"
              value={serverUrl}
              onChange={(e) => setServerUrl(e.currentTarget.value)}
            />
            {(mode === 'personal' || mode === 'invite_existing') && (
              <TextInput
                label="个人 KEY（可选，仅用于本地生成命令）"
                placeholder="XXXX-XXXX-XXXX"
                value={personalKey}
                onChange={(e) => setPersonalKey(e.currentTarget.value)}
                styles={{ input: { fontFamily: 'var(--font-mono)' } }}
              />
            )}
            {(mode === 'invite_new' || mode === 'invite_existing') && (
              <>
                <TextInput
                  label="拼车 KEY（可选，仅用于本地生成命令）"
                  placeholder="XXXX-XXXX-XXXX"
                  value={poolKey}
                  onChange={(e) => setPoolKey(e.currentTarget.value)}
                  styles={{ input: { fontFamily: 'var(--font-mono)' } }}
                />
                <TextInput
                  label="池内昵称"
                  placeholder="例如：Alice"
                  value={nickname}
                  onChange={(e) => setNickname(e.currentTarget.value)}
                  maxLength={64}
                />
              </>
            )}
          </div>

          <div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 6 }}>
              <span style={{ fontSize: 12.5, fontWeight: 600 }}>一行安装命令</span>
              <CopyButton value={command} label="复制命令" />
            </div>
            <pre className="code-block" style={{ margin: 0 }}>
              {command}
            </pre>
          </div>

          <div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 6 }}>
              <span style={{ fontSize: 12.5, fontWeight: 600 }}>或发给 AI 编码助手代装</span>
              <CopyButton value={agentPrompt} label="复制这句话" />
            </div>
            <pre className="code-block" style={{ margin: 0, whiteSpace: 'pre-wrap' }}>
              {agentPrompt}
            </pre>
          </div>

          <div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 6 }}>
              <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>若已手动下载 tokshare 二进制，直接执行：</span>
              <CopyButton value={directBinaryCmd} label="复制" variant="subtle" />
            </div>
            <pre className="code-block" style={{ margin: 0, color: 'var(--text-secondary)' }}>
              {directBinaryCmd}
            </pre>
          </div>
        </section>

        <section className="panel panel-body" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          <div style={{ fontWeight: 600, fontSize: 13.5 }}>三种场景说明与常用维护命令</div>
          <div className="data-table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>场景</th>
                  <th>命令行为</th>
                </tr>
              </thead>
              <tbody>
                <tr>
                  <td style={{ whiteSpace: 'nowrap', fontWeight: 500 }}>自用、已有个人 KEY</td>
                  <td>直接写入目标并全量补录本机历史日志到个人空间，不加入任何拼车池。</td>
                </tr>
                <tr>
                  <td style={{ whiteSpace: 'nowrap', fontWeight: 500 }}>被车友邀请、无个人 KEY</td>
                  <td>自动创建个人空间并一次性显示你的个人 KEY，加入目标池，交互列出检测到的账号供勾选共享。</td>
                </tr>
                <tr>
                  <td style={{ whiteSpace: 'nowrap', fontWeight: 500 }}>被邀请、已有个人 KEY</td>
                  <td>使用已有个人空间加入池并保持多机器归属一致，随后勾选要共享给该池的账号。</td>
                </tr>
              </tbody>
            </table>
          </div>
          <div style={{ fontSize: 12.5, color: 'var(--text-secondary)', lineHeight: 1.7 }}>
            <div>
              <strong>非交互模式：</strong>无终端或传入 <code className="mono">--non-interactive</code>（PowerShell 为{' '}
              <code className="mono">-NonInteractive</code>）时不自动共享任何账号，请安装后在个人空间的「共享」页勾选。
            </div>
            <div>
              <strong>日常诊断与多目标：</strong>
              <code className="mono">tokshare status</code> 查看上报与目标状态；
              <code className="mono">tokshare doctor</code> 诊断采集器、配额来源与解析失败计数；
              <code className="mono">tokshare target add --server &lt;URL&gt; --key &lt;个人KEY&gt;</code> /{' '}
              <code className="mono">list</code> / <code className="mono">remove</code> 管理多目标。
            </div>
            <div>
              <strong>升级与卸载：</strong>客户端默认开启签名校验自动升级（OTA），可用{' '}
              <code className="mono">tokshare update --policy auto|notify|off</code> 调整策略、
              <code className="mono">tokshare update --channel stable|beta</code> 切换通道、
              <code className="mono">tokshare update --status</code> 查看状态；执行{' '}
              <code className="mono">tokshare uninstall</code> 卸载自启并还原第三方配置（加{' '}
              <code className="mono">--purge</code> 同时删除配置与本地状态库）。
            </div>
          </div>
        </section>
      </main>
    </div>
  );
}
