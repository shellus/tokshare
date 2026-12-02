import { useEffect, useMemo, useState } from 'react';
import { Button, Collapse, Loader, SegmentedControl } from '@mantine/core';
import { Link } from 'react-router-dom';
import { Check, CheckCircle2, ChevronDown, ChevronRight, Copy, Terminal, X } from 'lucide-react';
import { api, ApiError } from '../api/client';
import type { PersonalHost } from '../api/types';
import { useWaitForMachine } from '../hooks/useWaitForMachine';
import {
  buildAgentInstallPrompt,
  buildOneLineInstallCommand,
  detectDefaultOs,
  type OsKind,
} from '../utils/installCmd';
import { CopyButton } from './States';

interface AddMachinePanelProps {
  hosts?: PersonalHost[];
  refreshTick?: number;
  onMachineOnline?: () => void;
  onClose?: () => void;
  title?: string;
  description?: string;
}

/**
 * 面板内零输入一键添加机器组件：
 * - 默认按浏览器 navigator 自动识别操作系统（Windows / macOS / Linux）
 * - 自动从 GET /api/v1/me/key 填入个人 KEY 与当前服务器地址
 * - 点击“复制命令”后自动等待新机器上线，收到 SSE 或轮询检测到新主机/新心跳时提示“已上线：<主机名>”
 * - AI 助手代装句子作为次要折叠项，不干扰主路径
 */
export function AddMachinePanel({
  hosts,
  refreshTick = 0,
  onMachineOnline,
  onClose,
  title = '添加机器',
  description = '无需填写任何参数，选择目标机器系统后复制命令，在终端粘贴执行即可开始上报。',
}: AddMachinePanelProps) {
  const [os, setOs] = useState<OsKind>(() => detectDefaultOs());
  const [personalKey, setPersonalKey] = useState('');
  const [keyLoading, setKeyLoading] = useState(true);
  const [keyUnavailable, setKeyUnavailable] = useState(false);
  const [copied, setCopied] = useState(false);
  const [aiOpen, setAiOpen] = useState(false);

  const wait = useWaitForMachine({
    initialHosts: hosts,
    refreshTick,
    onDetected: () => {
      onMachineOnline?.();
    },
  });

  useEffect(() => {
    let active = true;
    setKeyLoading(true);
    api
      .getMeKey()
      .then((res) => {
        if (!active) return;
        setPersonalKey(res.key_formatted || res.key || '');
        setKeyUnavailable(false);
      })
      .catch((err) => {
        if (!active) return;
        if (err instanceof ApiError && (err.status === 404 || err.code === 'key_unavailable')) {
          setKeyUnavailable(true);
        }
      })
      .finally(() => {
        if (active) setKeyLoading(false);
      });
    return () => {
      active = false;
    };
  }, []);

  const cmdOpts = useMemo(
    () => ({
      os,
      mode: 'personal' as const,
      serverUrl: window.location.origin,
      personalKey: personalKey || undefined,
    }),
    [os, personalKey],
  );

  const command = useMemo(() => buildOneLineInstallCommand(cmdOpts), [cmdOpts]);
  const agentPrompt = useMemo(() => buildAgentInstallPrompt(cmdOpts), [cmdOpts]);

  const handleCopyAndWait = async () => {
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
    await wait.startWaiting();
  };

  return (
    <section className="panel">
      <div className="panel-header">
        <div className="action-row">
          <Terminal size={18} style={{ color: 'var(--accent-text)' }} />
          <h2 className="panel-title">{title}</h2>
        </div>
        {onClose && (
          <button
            type="button"
            onClick={onClose}
            aria-label="收起添加机器面板"
            className="notice-close-btn"
          >
            <X size={18} />
          </button>
        )}
      </div>

      <div className="panel-body-stack">
        <div className="setting-row">
          <div className="text-secondary">{description}</div>
          <SegmentedControl
            value={os}
            onChange={(v) => setOs(v as OsKind)}
            data={[
              { label: 'macOS / Linux', value: 'unix' },
              { label: 'Windows (PowerShell)', value: 'windows' },
            ]}
          />
        </div>

        {keyUnavailable && (
          <div className="notice-bar warn">
            <span>
              旧版本账号尚未缓存个人 KEY 原文，命令中暂以占位符显示。可前往{' '}
              <Link to="/me/settings">设置</Link> 轮换生成新 KEY 后自动填入。
            </span>
          </div>
        )}

        <pre className="code-block" aria-label="一键安装命令">
          {keyLoading ? '正在加载个人 KEY...' : command}
        </pre>

        <div className="setting-row">
          <div className="action-row">
            <Button
              size="md"
              disabled={keyLoading}
              leftSection={copied ? <Check size={16} /> : <Copy size={16} />}
              onClick={() => void handleCopyAndWait()}
            >
              {copied ? '已复制命令' : '复制命令'}
            </Button>
            <span className="text-secondary">在要统计的机器上打开终端粘贴执行</span>
          </div>

          <Button
            variant="subtle"
            color="gray"
            leftSection={aiOpen ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
            onClick={() => setAiOpen((v) => !v)}
          >
            或发给 AI 编码助手代装
          </Button>
        </div>

        {/* Live online status bar after copying */}
        {wait.status === 'waiting' && (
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

        {wait.status === 'online' && wait.detected && (
          <div className="notice-bar info" role="status" style={{ borderColor: 'var(--status-online-border)', background: 'var(--status-online-bg)' }}>
            <div className="action-row">
              <CheckCircle2 size={18} style={{ color: 'var(--status-online)', flexShrink: 0 }} />
              <span className="text-strong">
                已上线：{wait.detected.hostname}
              </span>
              <span className="text-secondary">
                {wait.detected.isNew ? '（已检测到新机器开始上报）' : '（已收到最新心跳）'}
              </span>
            </div>
            <Button variant="default" onClick={wait.reset}>
              继续添加其他机器
            </Button>
          </div>
        )}

        {/* Secondary collapsible AI assistant prompt */}
        <Collapse in={aiOpen}>
          <div className="inset-box form-stack" style={{ gap: 10 }}>
            <div className="setting-row">
              <span className="text-secondary">发给任意 AI 编码助手（如 Claude Code、Codex、Cursor）自动执行安装：</span>
              <CopyButton value={agentPrompt} label="复制这句话" />
            </div>
            <pre className="code-block">{agentPrompt}</pre>
          </div>
        </Collapse>
      </div>
    </section>
  );
}
