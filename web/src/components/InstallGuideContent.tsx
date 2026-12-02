import { useEffect, useMemo, useState } from 'react';
import { Button, Collapse, Loader, SegmentedControl, TextInput } from '@mantine/core';
import { Link } from 'react-router-dom';
import { Check, CheckCircle2, ChevronDown, ChevronRight, Copy, SlidersHorizontal } from 'lucide-react';
import { useWaitForMachine } from '../hooks/useWaitForMachine';
import {
  buildAgentInstallPrompt,
  buildDirectBinaryInstallCommand,
  buildOneLineInstallCommand,
  detectDefaultOs,
  type InstallMode,
  type OsKind,
} from '../utils/installCmd';
import { CopyButton } from './States';
import { useUrlFilterState } from '../hooks/useUrlFilterState';

export interface InstallGuideContentProps {
  storageKey: string;
  defaultPersonalKey?: string;
  keyUnavailable?: boolean;
  inPanel?: boolean;
  refreshTick?: number;
}

export function InstallGuideContent({
  storageKey,
  defaultPersonalKey = '',
  keyUnavailable = false,
  inPanel = false,
  refreshTick = 0,
}: InstallGuideContentProps) {
  const defaultOs = useMemo(() => detectDefaultOs(), []);
  const filterSchema = useMemo(
    () => ({
      defaults: {
        os: defaultOs as string,
        mode: 'personal',
      },
      validate: {
        os: (v: string) => (v === 'unix' || v === 'windows' ? v : null),
        mode: (v: string) =>
          v === 'personal' || v === 'invite_new' || v === 'invite_existing' ? v : null,
      },
    }),
    [defaultOs],
  );

  const { filters, setFilters } = useUrlFilterState(storageKey, filterSchema);

  const os = filters.os as OsKind;
  const mode = filters.mode as InstallMode;

  // KEY 和昵称仅保留在本地控件状态，绝不进入 URL query
  const [serverUrl, setServerUrl] = useState(() => window.location.origin);
  const [personalKey, setPersonalKey] = useState(defaultPersonalKey);
  const [poolKey, setPoolKey] = useState('');
  const [nickname, setNickname] = useState('');
  const [copied, setCopied] = useState(false);

  // Secondary options collapsed by default
  const [advancedOpen, setAdvancedOpen] = useState(!inPanel);
  const [aiOpen, setAiOpen] = useState(false);
  const [binaryOpen, setBinaryOpen] = useState(false);

  const wait = useWaitForMachine({ refreshTick });

  useEffect(() => {
    if (defaultPersonalKey) {
      setPersonalKey(defaultPersonalKey);
    }
  }, [defaultPersonalKey]);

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

  const handleCopyCommand = async () => {
    try {
      await navigator.clipboard.writeText(command);
    } catch {
      const ta = document.createElement('textarea');
      ta.value = command;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      document.body.removeChild(ta);
    }
    setCopied(true);
    window.setTimeout(() => setCopied(false), 2000);
    if (inPanel) {
      await wait.startWaiting();
    }
  };

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1 className="page-title">{inPanel ? '安装客户端' : '一行命令安装客户端'}</h1>
          <p className="page-subtitle">
            自动下载验签二进制、写入配置、接入 statusLine / 插件配额观测并注册用户级后台自启；卸载时可完整还原第三方配置。
          </p>
        </div>
      </div>

      {inPanel && keyUnavailable && (
        <div className="notice-bar warn">
          <span>
            当前账号尚未缓存个人 KEY 原文。可展开下方高级参数手动填入已有 KEY，或前往{' '}
            <Link to="/me/settings">设置</Link> 轮换生成新 KEY 后自动填入。
          </span>
        </div>
      )}

      {/* Primary zero-friction one-line install card */}
      <section className="panel panel-body-stack">
        <div className="setting-row">
          <div>
            <span className="filter-field-label">目标机器系统（默认按当前浏览器识别）</span>
            <SegmentedControl
              value={os}
              onChange={(v) => setFilters({ os: v })}
              data={[
                { label: 'macOS / Linux', value: 'unix' },
                { label: 'Windows (PowerShell)', value: 'windows' },
              ]}
            />
          </div>

          {inPanel && (
            <Button
              variant="subtle"
              color="gray"
              leftSection={<SlidersHorizontal size={15} />}
              onClick={() => setAdvancedOpen((v) => !v)}
            >
              {advancedOpen ? '收起场景与自定义参数' : '更多场景 / 自定义参数'}
            </Button>
          )}
        </div>

        {/* Public page shows params directly; in-panel hides them behind optional toggle */}
        <Collapse in={advancedOpen}>
          <div className="form-stack inset-box">
            <div>
              <span className="filter-field-label">安装场景</span>
              <SegmentedControl
                value={mode}
                onChange={(v) => setFilters({ mode: v })}
                data={[
                  { label: '自用 (个人 KEY)', value: 'personal' },
                  { label: '受邀 (无 KEY)', value: 'invite_new' },
                  { label: '受邀 (已有 KEY)', value: 'invite_existing' },
                ]}
              />
            </div>

            <div className="form-grid">
              <TextInput
                label="服务器地址"
                value={serverUrl}
                onChange={(e) => setServerUrl(e.currentTarget.value)}
              />
              {(mode === 'personal' || mode === 'invite_existing') && (
                <TextInput
                  label={inPanel ? '个人 KEY（已自动填入，仅在本地生成命令）' : '个人 KEY（可选，仅在本地生成命令）'}
                  placeholder="XXXX-XXXX-XXXX"
                  value={personalKey}
                  onChange={(e) => setPersonalKey(e.currentTarget.value)}
                  styles={{ input: { fontFamily: 'var(--font-mono)' } }}
                />
              )}
              {(mode === 'invite_new' || mode === 'invite_existing') && (
                <>
                  <TextInput
                    label="拼车 KEY（可选，仅在本地生成命令）"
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
          </div>
        </Collapse>

        <pre className="code-block" aria-label="一行安装命令">
          {command}
        </pre>

        <div className="setting-row">
          <div className="action-row">
            <Button
              size="md"
              leftSection={copied ? <Check size={16} /> : <Copy size={16} />}
              onClick={() => void handleCopyCommand()}
            >
              {copied ? '已复制命令' : '复制命令'}
            </Button>
            <span className="text-secondary">在要统计的机器上打开终端粘贴执行</span>
          </div>

          <div className="action-row">
            <Button
              variant="subtle"
              color="gray"
              leftSection={aiOpen ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
              onClick={() => setAiOpen((v) => !v)}
            >
              或发给 AI 助手代装
            </Button>
            <Button
              variant="subtle"
              color="gray"
              leftSection={binaryOpen ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
              onClick={() => setBinaryOpen((v) => !v)}
            >
              手动下载二进制
            </Button>
          </div>
        </div>

        {/* Live online watcher when inside panel */}
        {inPanel && wait.status === 'waiting' && (
          <div className="notice-bar info" role="status">
            <div className="action-row">
              <Loader size={16} color="var(--accent)" />
              <span>等待新机器上线… 在目标机器执行命令后将自动检测并提示。</span>
            </div>
            <Button variant="subtle" color="gray" onClick={wait.reset}>
              取消等待
            </Button>
          </div>
        )}

        {inPanel && wait.status === 'online' && wait.detected && (
          <div
            className="notice-bar info"
            role="status"
            style={{
              borderColor: 'var(--status-online-border)',
              background: 'var(--status-online-bg)',
            }}
          >
            <div className="action-row">
              <CheckCircle2 size={18} style={{ color: 'var(--status-online)', flexShrink: 0 }} />
              <span className="text-strong">已上线：{wait.detected.hostname}</span>
              <span className="text-secondary">
                {wait.detected.isNew ? '（已检测到新机器开始上报）' : '（已收到最新心跳）'}
              </span>
            </div>
            <div className="action-row">
              <Button component={Link} to="/me/hosts" variant="default">
                查看主机列表
              </Button>
              <Button variant="subtle" color="gray" onClick={wait.reset}>
                继续添加
              </Button>
            </div>
          </div>
        )}

        {/* Secondary collapsible AI prompt */}
        <Collapse in={aiOpen}>
          <div className="inset-box form-stack" style={{ gap: 10 }}>
            <div className="setting-row">
              <span className="text-secondary">发给 AI 编码助手（如 Claude Code / Codex / Cursor）代为执行安装：</span>
              <CopyButton value={agentPrompt} label="复制这句话" />
            </div>
            <pre className="code-block">{agentPrompt}</pre>
          </div>
        </Collapse>

        {/* Secondary collapsible direct binary command */}
        <Collapse in={binaryOpen}>
          <div className="inset-box form-stack" style={{ gap: 10 }}>
            <div className="setting-row">
              <span className="text-secondary">若已手动下载 tokshare 二进制，可直接执行：</span>
              <CopyButton value={directBinaryCmd} label="复制" variant="subtle" />
            </div>
            <pre className="code-block text-secondary">{directBinaryCmd}</pre>
          </div>
        </Collapse>
      </section>

      <section className="panel panel-body-stack">
        <h2 className="panel-title">场景说明与常用维护命令</h2>
        <div className="data-table-wrap data-table-framed">
          <table className="data-table">
            <thead>
              <tr>
                <th>场景</th>
                <th>命令行为</th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <td className="nowrap table-primary">自用、已有个人 KEY</td>
                <td>直接写入目标并全量补录本机历史日志到个人空间，不加入任何拼车池。</td>
              </tr>
              <tr>
                <td className="nowrap table-primary">被车友邀请、无个人 KEY</td>
                <td>自动创建个人空间并输出个人 KEY，加入目标池，交互列出检测到的账号供勾选共享（之后可用该 KEY 登录网页设置用户名和密码）。</td>
              </tr>
              <tr>
                <td className="nowrap table-primary">被邀请、已有个人 KEY</td>
                <td>使用已有个人空间加入池并保持多机器归属一致，随后勾选要共享给该池的账号。</td>
              </tr>
            </tbody>
          </table>
        </div>

        <div className="form-stack text-secondary">
          <div>
            <strong className="text-strong">非交互模式：</strong>无终端或传入{' '}
            <code className="mono">--non-interactive</code>（PowerShell 为{' '}
            <code className="mono">-NonInteractive</code>）时不自动共享任何账号，请安装后在面板的「共享」页勾选。
          </div>
          <div>
            <strong className="text-strong">日常诊断与多目标：</strong>
            <code className="mono">tokshare status</code> 查看上报与目标状态；
            <code className="mono">tokshare doctor</code> 诊断采集器、配额来源与解析失败计数；
            <code className="mono">tokshare target add --server &lt;URL&gt; --key &lt;个人KEY&gt;</code> /{' '}
            <code className="mono">list</code> / <code className="mono">remove</code> 管理多目标。
          </div>
          <div>
            <strong className="text-strong">升级与卸载：</strong>客户端默认开启签名校验自动升级（OTA），可用{' '}
            <code className="mono">tokshare update --policy auto|notify|off</code> 调整策略、
            <code className="mono">tokshare update --channel stable|beta</code> 切换通道、
            <code className="mono">tokshare update --status</code> 查看状态；执行{' '}
            <code className="mono">tokshare uninstall</code> 卸载自启并还原第三方配置（加{' '}
            <code className="mono">--purge</code> 同时删除配置与本地状态库）。
          </div>
        </div>
      </section>
    </div>
  );
}
