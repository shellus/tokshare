import { useCallback, useEffect, useState } from 'react';
import { Button, Switch } from '@mantine/core';
import { RefreshCw } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type { SiteAdminOverview } from '../../api/types';
import { ErrorState, PanelSkeleton } from '../../components/States';
import { formatInt } from '../../utils/format';

export default function SiteAdminOverviewPage() {
  const [overview, setOverview] = useState<SiteAdminOverview | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [notice, setNotice] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await api.getSiteAdminOverview();
      setOverview(res);
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const handleToggleRegister = async (next: boolean) => {
    setSaving(true);
    setNotice(null);
    try {
      const res = await api.patchSiteAdminSettings(next);
      setOverview((prev) => (prev ? { ...prev, self_register: res.self_register } : prev));
      setNotice({
        kind: 'info',
        text: res.self_register
          ? '已开启自助创建个人空间与拼车池，并原子写回 config.yaml。'
          : '已关闭自助创建，新访客无法自助创建空间或池（已有 KEY 仍可正常登录）。',
      });
    } catch (err) {
      setNotice({
        kind: 'error',
        text: err instanceof ApiError ? err.message : '更新运行开关失败',
      });
    } finally {
      setSaving(false);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">站点概览与运行开关</h1>
          <p className="page-subtitle">
            仅展示全站计数统计，不暴露任何个人空间明细或对话内容。
          </p>
        </div>
        <Button size="xs" variant="default" leftSection={<RefreshCw size={13} />} onClick={() => void load()}>
          刷新
        </Button>
      </div>

      {notice && (
        <div className={`notice-bar ${notice.kind === 'error' ? 'error' : 'info'}`}>
          {notice.text}
        </div>
      )}

      {error ? (
        <ErrorState error={error} onRetry={() => void load()} />
      ) : loading || !overview ? (
        <PanelSkeleton rows={4} />
      ) : (
        <>
          <div className="kpi-strip">
            <div className="kpi-cell">
              <div className="kpi-label">个人空间总数</div>
              <div className="kpi-value">{formatInt(overview.users_total)}</div>
              <div className="kpi-sub">已停用 {formatInt(overview.users_disabled)} 个</div>
            </div>
            <div className="kpi-cell">
              <div className="kpi-label">拼车池总数</div>
              <div className="kpi-value">{formatInt(overview.pools_total)}</div>
              <div className="kpi-sub">已停用 {formatInt(overview.pools_disabled)} 个</div>
            </div>
            <div className="kpi-cell">
              <div className="kpi-label">已注册主机</div>
              <div className="kpi-value">{formatInt(overview.hosts_total)}</div>
              <div className="kpi-sub">全部个人空间累计</div>
            </div>
            <div className="kpi-cell" style={{ borderRight: 'none' }}>
              <div className="kpi-label">有效用量事件</div>
              <div className="kpi-value">{formatInt(overview.events_total)}</div>
              <div className="kpi-sub">不含已删除更正事件</div>
            </div>
          </div>

          <section className="panel">
            <div className="panel-header">
              <span style={{ fontWeight: 600, fontSize: 14 }}>站点运行开关</span>
            </div>
            <div
              className="panel-body"
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                gap: 16,
                flexWrap: 'wrap',
              }}
            >
              <div>
                <div style={{ fontWeight: 600, fontSize: 13.5 }}>允许自助创建个人空间与拼车池（self_register）</div>
                <div style={{ fontSize: 12.5, color: 'var(--text-muted)', marginTop: 2 }}>
                  关闭后，网页入口与 CLI 安装均无法创建新的个人空间或拼车池；修改会原子写回服务端 config.yaml。
                </div>
              </div>
              <Switch
                checked={overview.self_register}
                disabled={saving}
                onChange={(e) => void handleToggleRegister(e.currentTarget.checked)}
                label={overview.self_register ? '已开启' : '已关闭'}
              />
            </div>
          </section>
        </>
      )}
    </div>
  );
}
