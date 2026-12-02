import React, { useEffect, useState } from 'react';
import { Button, Skeleton, TextInput } from '@mantine/core';
import { useNavigate } from 'react-router-dom';
import { AlertTriangle, ArrowLeft, Check, Copy, Lock, RefreshCw, Search, ServerOff } from 'lucide-react';
import { ApiError } from '../api/client';

export function PanelSkeleton({ rows = 4 }: { rows?: number }) {
  return (
    <div className="panel panel-body-stack" aria-busy="true" aria-label="加载中">
      {Array.from({ length: rows }).map((_, i) => (
        <Skeleton
          key={i}
          height={i === 0 ? 24 : 18}
          width={i === 0 ? '42%' : `${88 - (i % 3) * 14}%`}
          radius="sm"
        />
      ))}
    </div>
  );
}

export function EmptyState({
  title,
  description,
  action,
}: {
  title: string;
  description?: string;
  action?: React.ReactNode;
}) {
  return (
    <div className="panel panel-empty">
      <div className="panel-title">{title}</div>
      {description && (
        <p className="text-muted" style={{ margin: '8px auto 0', maxWidth: 480 }}>
          {description}
        </p>
      )}
      {action && <div style={{ marginTop: 16 }}>{action}</div>}
    </div>
  );
}

export function ErrorState({
  error,
  onRetry,
  extraAction,
}: {
  error: unknown;
  onRetry?: () => void;
  extraAction?: React.ReactNode;
}) {
  const navigate = useNavigate();

  if (error instanceof ApiError) {
    if (error.isNotImplemented) {
      return (
        <div className="notice-bar info" role="status">
          <div style={{ display: 'flex', gap: 12, alignItems: 'flex-start' }}>
            <ServerOff size={18} style={{ marginTop: 2, flexShrink: 0, color: 'var(--accent-text)' }} />
            <div>
              <div className="text-strong">周期计算模块尚未在服务端装配（HTTP 501）</div>
              <div className="text-secondary" style={{ marginTop: 4 }}>
                {error.message || '当前服务端实例尚未接入 cycles 引擎；接线完成后将自动展示官方周期与份额。'}
              </div>
            </div>
          </div>
          <div className="action-row">
            {extraAction}
            {onRetry && (
              <Button variant="default" leftSection={<RefreshCw size={15} />} onClick={onRetry}>
                重试
              </Button>
            )}
          </div>
        </div>
      );
    }

    if (error.isUnauthorized || error.isForbidden) {
      return (
        <div className="notice-bar error" role="alert">
          <div style={{ display: 'flex', gap: 12, alignItems: 'flex-start' }}>
            <Lock size={18} style={{ marginTop: 2, flexShrink: 0, color: 'var(--status-offline)' }} />
            <div>
              <div className="text-strong">
                {error.isUnauthorized ? '会话未登录或已失效（401）' : '无权访问该资源（403）'}
              </div>
              <div className="text-secondary" style={{ marginTop: 4 }}>
                {error.message}
              </div>
            </div>
          </div>
          <div className="action-row">
            <Button variant="default" onClick={() => navigate('/')}>
              返回首页
            </Button>
            {onRetry && (
              <Button variant="default" onClick={onRetry}>
                重试
              </Button>
            )}
          </div>
        </div>
      );
    }

    return (
      <div className="notice-bar error" role="alert">
        <div style={{ display: 'flex', gap: 12, alignItems: 'flex-start' }}>
          <AlertTriangle size={18} style={{ marginTop: 2, flexShrink: 0, color: 'var(--status-offline)' }} />
          <div>
            <div className="text-strong">
              加载失败（HTTP {error.status} · {error.code}）
            </div>
            <div className="text-secondary" style={{ marginTop: 4 }}>
              {error.message}
              {error.retryAfter ? `（请在 ${error.retryAfter} 秒后重试）` : ''}
            </div>
          </div>
        </div>
        {onRetry && (
          <Button variant="default" leftSection={<RefreshCw size={15} />} onClick={onRetry}>
            重试
          </Button>
        )}
      </div>
    );
  }

  const msg = error instanceof Error ? error.message : '网络请求失败，请检查服务端连接。';
  return (
    <div className="notice-bar error" role="alert">
      <div style={{ display: 'flex', gap: 12, alignItems: 'flex-start' }}>
        <AlertTriangle size={18} style={{ marginTop: 2, flexShrink: 0, color: 'var(--status-offline)' }} />
        <div>
          <div className="text-strong">请求异常</div>
          <div className="text-secondary" style={{ marginTop: 4 }}>{msg}</div>
        </div>
      </div>
      {onRetry && (
        <Button variant="default" leftSection={<RefreshCw size={15} />} onClick={onRetry}>
          重试
        </Button>
      )}
    </div>
  );
}

export function CopyButton({
  value,
  label = '复制',
  copiedLabel = '已复制',
  size = 'sm',
  variant = 'default',
}: {
  value: string;
  label?: string;
  copiedLabel?: string;
  size?: 'sm' | 'md';
  variant?: 'default' | 'subtle' | 'filled' | 'light';
}) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      const ta = document.createElement('textarea');
      ta.value = value;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      document.body.removeChild(ta);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    }
  };

  return (
    <Button
      size={size}
      variant={variant}
      leftSection={copied ? <Check size={15} /> : <Copy size={15} />}
      onClick={handleCopy}
    >
      {copied ? copiedLabel : label}
    </Button>
  );
}

/**
 * 遵守 web-frontend.md 关键词筛选规范：
 * 输入过程中列表保持稳定，仅在按 Enter、离开输入框或点击搜索按钮后应用到 URL 与结果。
 */
export function KeywordFilterInput({
  label,
  placeholder,
  value,
  onCommit,
  width = 210,
}: {
  label?: string;
  placeholder?: string;
  value: string;
  onCommit: (next: string) => void;
  width?: number | string;
}) {
  const [draft, setDraft] = useState(value);

  useEffect(() => {
    setDraft(value);
  }, [value]);

  const commit = () => {
    const trimmed = draft.trim();
    if (trimmed !== value) {
      onCommit(trimmed);
    }
  };

  return (
    <TextInput
      label={label}
      placeholder={placeholder}
      value={draft}
      onChange={(e) => setDraft(e.currentTarget.value)}
      onKeyDown={(e) => {
        if (e.key === 'Enter') {
          e.preventDefault();
          commit();
        }
      }}
      onBlur={commit}
      style={{ width, maxWidth: '100%' }}
      rightSection={
        <button
          type="button"
          aria-label="应用关键词筛选"
          onClick={commit}
          className="notice-close-btn"
        >
          <Search size={15} />
        </button>
      }
    />
  );
}

/**
 * 详情/子页面返回按钮：优先通过浏览器历史恢复来路现场；无同源历史时导航到 fallback 路径。
 */
export function BackButton({
  fallbackTo,
  label = '返回',
}: {
  fallbackTo: string;
  label?: string;
}) {
  const navigate = useNavigate();

  const handleBack = () => {
    const idx = (window.history.state as { idx?: number } | null)?.idx;
    if (typeof idx === 'number' && idx > 0) {
      navigate(-1);
    } else {
      navigate(fallbackTo);
    }
  };

  return (
    <Button variant="default" leftSection={<ArrowLeft size={15} />} onClick={handleBack}>
      {label}
    </Button>
  );
}
