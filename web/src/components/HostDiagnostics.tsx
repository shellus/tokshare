import { Button, Collapse, Modal } from '@mantine/core';
import { useState } from 'react';
import type { DiagnosticFinding, FindingLevel, HostDiagnostics } from '../api/types';
import { clientLabel, formatDateTime, formatInt, formatRelativeTime } from '../utils/format';

const LEVEL_LABEL: Record<FindingLevel, string> = { error: '错误', warn: '注意', info: '提示' };
const LEVEL_PILL: Record<FindingLevel, string> = { error: 'offline', warn: 'delayed', info: 'neutral' };
const LEVEL_RANK: Record<FindingLevel, number> = { error: 0, warn: 1, info: 2 };

const INTEGRATION_LABEL: Record<string, string> = {
  'antigravity-app-plugin': 'Antigravity App 账号插件',
  'antigravity-cli-statusline': 'Antigravity CLI statusLine',
  'claude-code-statusline': 'Claude Code statusLine',
};

function worstLevel(findings: DiagnosticFinding[]): FindingLevel | null {
  let worst: FindingLevel | null = null;
  for (const f of findings) {
    if (worst === null || LEVEL_RANK[f.level] < LEVEL_RANK[worst]) worst = f.level;
  }
  return worst;
}

/** 主机诊断摘要徽标：旧版客户端不上报诊断时显示「未上报」。 */
export function DiagnosticsBadge({ diagnostics }: { diagnostics?: HostDiagnostics | null }) {
  if (!diagnostics) return <span className="status-pill neutral">未上报</span>;
  const findings = diagnostics.findings || [];
  const worst = worstLevel(findings);
  if (worst === null) return <span className="status-pill online">正常</span>;
  return (
    <span className={`status-pill ${LEVEL_PILL[worst]}`}>
      {findings.length} 项{worst === 'info' ? '提示' : '需处理'}
    </span>
  );
}

function FindingList({ findings }: { findings: DiagnosticFinding[] }) {
  if (findings.length === 0) {
    return <p className="text-muted">未发现问题。</p>;
  }
  return (
    <div className="panel-body-stack">
      {findings.map((f, i) => (
        <div key={`${f.code}-${i}`} className={`notice-bar ${f.level === 'info' ? 'info' : f.level}`}>
          <div>
            <strong>{LEVEL_LABEL[f.level]}</strong>：{f.message}
          </div>
          {f.action && (
            <div className="text-caption" style={{ marginTop: 4 }}>
              处理方法：{f.action}
              {f.auto_fix && '（本机运行 tokshare doctor --fix 可自动处理）'}
            </div>
          )}
        </div>
      ))}
    </div>
  );
}

function PluginSection({ diagnostics }: { diagnostics: HostDiagnostics }) {
  const [showFields, setShowFields] = useState(false);
  const p = diagnostics.plugin;
  if (!p) {
    return <p className="text-muted">没有插件状态（未接入 App 插件，或插件是不会上报状态的旧版本）。</p>;
  }
  const calls = p.calls || [];
  return (
    <div className="panel-body-stack">
      <div className="text-caption">
        版本 <span className="mono">{p.version || '—'}</span> · 进程 <span className="mono">{p.pid}</span> · 启动{' '}
        {formatDateTime(p.started_at, true)} · 最近更新 {formatRelativeTime(p.updated_at)} · 最近写入{' '}
        {p.last_record_at ? formatRelativeTime(p.last_record_at) : '从未'}
        {p.account && (
          <>
            {' '}· 账号 <span className="mono">{p.account}</span>
            {p.plan_tier && `（${p.plan_tier}）`}
          </>
        )}
        {p.env_missing && <span className="text-danger"> · 缺少 App 注入的环境变量</span>}
        {p.exit_reason && <span className="text-warn"> · 退出原因：{p.exit_reason}</span>}
      </div>
      {calls.length > 0 && (
        <div className="data-table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>本机接口</th>
                <th>HTTP</th>
                <th>账号</th>
                <th>额度观测</th>
                <th>结果</th>
              </tr>
            </thead>
            <tbody className="tabular-nums">
              {calls.map((c) => (
                <tr key={c.endpoint}>
                  <td className="mono">
                    {c.endpoint}
                    {(c.buckets || []).length > 0 && (
                      <div className="text-caption text-break">{(c.buckets || []).join(' · ')}</div>
                    )}
                  </td>
                  <td className="mono">{c.http_status || '—'}</td>
                  <td>{c.account ? '有' : '无'}</td>
                  <td className="mono">{c.observations}</td>
                  <td className={c.error ? 'text-danger text-break' : ''}>{c.error || '成功'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {calls.some((c) => (c.fields || []).length > 0) && (
        <div>
          <Button variant="subtle" size="xs" onClick={() => setShowFields((v) => !v)}>
            {showFields ? '收起响应字段' : '查看响应字段（只含字段名）'}
          </Button>
          <Collapse in={showFields}>
            {calls.map((c) => (
              <div key={c.endpoint} style={{ marginTop: 8 }}>
                <div className="text-caption mono">{c.endpoint}</div>
                <div className="text-caption mono text-break">{(c.fields || []).join('  ') || '（无）'}</div>
              </div>
            ))}
          </Collapse>
        </div>
      )}
    </div>
  );
}

/** 主机诊断详情模态框，本人「主机」页与站点管理「主机诊断」页共用。 */
export function HostDiagnosticsModal({
  opened,
  onClose,
  title,
  diagnostics,
  diagnosticsAt,
}: {
  opened: boolean;
  onClose: () => void;
  title: string;
  diagnostics: HostDiagnostics | null;
  diagnosticsAt: number;
}) {
  return (
    <Modal opened={opened} onClose={onClose} title={title} size="xl">
      {!diagnostics ? (
        <p className="text-muted">这台主机的客户端版本较旧，尚未上报诊断；自动升级后约 5 分钟内出现。</p>
      ) : (
        <div className="panel-body-stack">
          <div className="text-caption">
            快照生成于 {formatDateTime(diagnostics.collected_at, true)}，服务端收到于{' '}
            {formatRelativeTime(diagnosticsAt)} · 客户端 <span className="mono">{diagnostics.agent_version}</span>
          </div>

          <h3 className="panel-title">诊断结论</h3>
          <FindingList findings={diagnostics.findings || []} />

          <h3 className="panel-title">Antigravity App 账号插件</h3>
          <PluginSection diagnostics={diagnostics} />

          <h3 className="panel-title">各客户端（最近 24 小时）</h3>
          <div className="data-table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>客户端</th>
                  <th>24 小时用量</th>
                  <th>其中未归属</th>
                  <th>当前账号</th>
                  <th>最近用量</th>
                  <th>解析失败</th>
                </tr>
              </thead>
              <tbody className="tabular-nums">
                {(diagnostics.clients || []).map((c) => (
                  <tr key={c.client}>
                    <td>{clientLabel(c.client)}</td>
                    <td className="mono">{formatInt(c.recent_24h)}</td>
                    <td className={`mono ${c.recent_24h_unknown > 0 ? 'text-warn' : ''}`}>
                      {formatInt(c.recent_24h_unknown)}
                    </td>
                    <td className="mono text-break">{c.current_account || '—'}</td>
                    <td>{c.last_event_at ? formatRelativeTime(c.last_event_at) : '—'}</td>
                    <td className="mono">{formatInt(c.parse_errors)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          <h3 className="panel-title">第三方接入</h3>
          <div className="text-caption">
            {(diagnostics.integrations || []).map((it) => (
              <div key={it.target}>
                {INTEGRATION_LABEL[it.target] || it.target}：
                <span className={it.ok ? '' : 'text-warn'}>{it.ok ? '已接入' : it.reason || '未接入'}</span>
              </div>
            ))}
            {diagnostics.quota_probe && (
              <div>
                CLI 额度探针：{diagnostics.quota_probe.enabled ? '开启' : '已关闭'}
                {diagnostics.quota_probe.last_attempt_at > 0 &&
                  ` · 最近探测 ${formatRelativeTime(diagnostics.quota_probe.last_attempt_at)}（${
                    diagnostics.quota_probe.last_result || '—'
                  }）`}
                {diagnostics.quota_probe.last_error && (
                  <span className="text-warn"> · {diagnostics.quota_probe.last_error}</span>
                )}
              </div>
            )}
          </div>
        </div>
      )}
    </Modal>
  );
}
