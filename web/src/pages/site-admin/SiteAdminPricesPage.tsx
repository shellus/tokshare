import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Modal, NumberInput, TextInput } from '@mantine/core';
import { Pencil, Plus, RefreshCw, Trash2, X } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type { PriceRule, PriceRulePayload } from '../../api/types';
import {
  EmptyState,
  ErrorState,
  KeywordFilterInput,
  PanelSkeleton,
} from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import { formatDateTime, formatInt } from '../../utils/format';

const PRICES_SCHEMA = {
  defaults: {
    q: '',
  },
};

function toDateInputValue(ts: number): string {
  const d = new Date(ts);
  const pad = (n: number) => (n < 10 ? `0${n}` : String(n));
  return `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`;
}

function emptyPayload(): PriceRulePayload {
  return {
    model_pattern: '',
    effective_from: Date.UTC(new Date().getUTCFullYear(), 0, 1),
    input_per_mtok: 0,
    cache_read_per_mtok: 0,
    cache_write_5m_per_mtok: 0,
    cache_write_1h_per_mtok: 0,
    output_per_mtok: 0,
    long_context_threshold: 0,
    long_input_per_mtok: 0,
    long_cache_read_per_mtok: 0,
    long_cache_write_5m_per_mtok: 0,
    long_cache_write_1h_per_mtok: 0,
    long_output_per_mtok: 0,
    source_url: '',
  };
}

export default function SiteAdminPricesPage() {
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState(
    'tokshare:site-admin:prices:v1',
    PRICES_SCHEMA,
  );

  const [prices, setPrices] = useState<PriceRule[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<unknown>(null);
  const [notice, setNotice] = useState<{ kind: 'info' | 'error'; text: string } | null>(null);

  const [modalOpen, setModalOpen] = useState(false);
  const [editingId, setEditingId] = useState<number | null>(null);
  const [form, setForm] = useState<PriceRulePayload>(emptyPayload);
  const [effectiveDateStr, setEffectiveDateStr] = useState(() => toDateInputValue(Date.now()));
  const [saving, setSaving] = useState(false);
  const [deletingId, setDeletingId] = useState<number | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const res = await api.getSiteAdminPrices();
      setPrices(res.prices || []);
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const openCreate = () => {
    setEditingId(null);
    const base = emptyPayload();
    setForm(base);
    setEffectiveDateStr(toDateInputValue(base.effective_from));
    setModalOpen(true);
  };

  const openEdit = (p: PriceRule) => {
    setEditingId(p.id);
    setForm({
      model_pattern: p.model_pattern,
      effective_from: p.effective_from,
      input_per_mtok: p.input_per_mtok,
      cache_read_per_mtok: p.cache_read_per_mtok,
      cache_write_5m_per_mtok: p.cache_write_5m_per_mtok,
      cache_write_1h_per_mtok: p.cache_write_1h_per_mtok,
      output_per_mtok: p.output_per_mtok,
      long_context_threshold: p.long_context_threshold,
      long_input_per_mtok: p.long_input_per_mtok,
      long_cache_read_per_mtok: p.long_cache_read_per_mtok,
      long_cache_write_5m_per_mtok: p.long_cache_write_5m_per_mtok,
      long_cache_write_1h_per_mtok: p.long_cache_write_1h_per_mtok,
      long_output_per_mtok: p.long_output_per_mtok,
      source_url: p.source_url,
    });
    setEffectiveDateStr(toDateInputValue(p.effective_from || Date.now()));
    setModalOpen(true);
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setNotice(null);
    const trimmedModel = form.model_pattern.trim();
    if (!trimmedModel) {
      setNotice({ kind: 'error', text: '请填写模型名称或匹配模式' });
      return;
    }
    const effTs = Date.parse(`${effectiveDateStr}T00:00:00Z`);
    const payload: PriceRulePayload = {
      ...form,
      model_pattern: trimmedModel,
      effective_from: Number.isFinite(effTs) ? effTs : 0,
      source_url: form.source_url.trim(),
    };

    setSaving(true);
    try {
      if (editingId !== null) {
        await api.updateSiteAdminPrice(editingId, payload);
        setNotice({ kind: 'info', text: `已更新价格规则「${trimmedModel}」。` });
      } else {
        await api.createSiteAdminPrice(payload);
        setNotice({ kind: 'info', text: `已新增价格规则「${trimmedModel}」。` });
      }
      setModalOpen(false);
      await load();
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '保存价格规则失败' });
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (id: number) => {
    setDeletingId(id);
    setNotice(null);
    try {
      await api.deleteSiteAdminPrice(id);
      setNotice({ kind: 'info', text: '价格规则已删除。' });
      await load();
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '删除失败' });
    } finally {
      setDeletingId(null);
    }
  };

  const filtered = useMemo(() => {
    const q = filters.q.toLowerCase();
    if (!q) return prices;
    return prices.filter(
      (p) => p.model_pattern.toLowerCase().includes(q) || p.source_url.toLowerCase().includes(q),
    );
  }, [prices, filters.q]);

  const setNum = (field: keyof PriceRulePayload) => (val: string | number) => {
    const num = typeof val === 'number' ? val : Number.parseFloat(val);
    setForm((prev) => ({ ...prev, [field]: Number.isFinite(num) && num >= 0 ? num : 0 }));
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div className="page-header" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="page-title">站点价格表（USD / 1M Tokens）</h1>
          <p className="page-subtitle">
            金额不落库，所有查询均按事件时刻生效的单价动态计算；站点规则优先级高于内置官方列表价。
          </p>
        </div>
        <div style={{ display: 'flex', gap: 8 }}>
          <Button size="xs" leftSection={<Plus size={13} />} onClick={openCreate}>
            新增价格规则
          </Button>
          <Button size="xs" variant="default" leftSection={<RefreshCw size={13} />} onClick={() => void load()}>
            刷新
          </Button>
        </div>
      </div>

      {notice && (
        <div className={`notice-bar ${notice.kind === 'error' ? 'error' : 'info'}`}>
          {notice.text}
        </div>
      )}

      <div className="filter-bar">
        <KeywordFilterInput
          label="搜索模型模式（回车确认）"
          placeholder="例如 claude-sonnet / gemini"
          value={filters.q}
          onCommit={(v) => setFilters({ q: v })}
          width={240}
        />
        {hasActiveFilters && (
          <Button
            size="xs"
            variant="subtle"
            color="gray"
            leftSection={<X size={13} />}
            onClick={clearFilters}
          >
            清除筛选
          </Button>
        )}
      </div>

      {error ? (
        <ErrorState error={error} onRetry={() => void load()} />
      ) : loading ? (
        <PanelSkeleton rows={5} />
      ) : filtered.length === 0 ? (
        <EmptyState
          title={prices.length === 0 ? '尚未配置站点自定义价格规则' : '没有匹配的价格规则'}
          description="未配置自定义覆盖时，服务端计价引擎将使用内置官方 API 列表价；可点击右上角新增站点覆盖规则。"
          action={
            prices.length === 0 ? (
              <Button size="xs" leftSection={<Plus size={13} />} onClick={openCreate}>
                新增第一条规则
              </Button>
            ) : undefined
          }
        />
      ) : (
        <section className="panel">
          <div className="data-table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>模型模式</th>
                  <th>生效日期 (UTC)</th>
                  <th className="right">Input</th>
                  <th className="right">Cache Read</th>
                  <th className="right">Write 5m / 1h</th>
                  <th className="right">Output</th>
                  <th>长上下文阶梯</th>
                  <th className="right">操作</th>
                </tr>
              </thead>
              <tbody className="tabular-nums">
                {filtered.map((p) => (
                  <tr key={p.id}>
                    <td>
                      <div className="mono" style={{ fontWeight: 600, fontSize: 12.5 }}>
                        {p.model_pattern}
                      </div>
                      {p.source_url && (
                        <div style={{ fontSize: 11, color: 'var(--text-muted)', maxWidth: 220, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                          {p.source_url}
                        </div>
                      )}
                    </td>
                    <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>
                      <div>{toDateInputValue(p.effective_from)}</div>
                      <div style={{ fontSize: 11, color: 'var(--text-muted)' }}>
                        更新 {formatDateTime(p.updated_at)}
                      </div>
                    </td>
                    <td className="right">${p.input_per_mtok}</td>
                    <td className="right">${p.cache_read_per_mtok}</td>
                    <td className="right">
                      ${p.cache_write_5m_per_mtok} / ${p.cache_write_1h_per_mtok}
                    </td>
                    <td className="right" style={{ fontWeight: 600 }}>
                      ${p.output_per_mtok}
                    </td>
                    <td style={{ fontSize: 12 }}>
                      {p.long_context_threshold > 0 ? (
                        <div>
                          &gt; {formatInt(p.long_context_threshold)}：In ${p.long_input_per_mtok} / Out $
                          {p.long_output_per_mtok}
                        </div>
                      ) : (
                        <span style={{ color: 'var(--text-muted)' }}>无</span>
                      )}
                    </td>
                    <td className="right" style={{ whiteSpace: 'nowrap' }}>
                      <div style={{ display: 'inline-flex', gap: 4 }}>
                        <Button
                          size="xs"
                          variant="subtle"
                          leftSection={<Pencil size={12} />}
                          onClick={() => openEdit(p)}
                        >
                          编辑
                        </Button>
                        <Button
                          size="xs"
                          variant="subtle"
                          color="red"
                          loading={deletingId === p.id}
                          leftSection={<Trash2 size={12} />}
                          onClick={() => void handleDelete(p.id)}
                        >
                          删除
                        </Button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}

      <Modal
        opened={modalOpen}
        onClose={() => setModalOpen(false)}
        title={editingId !== null ? '编辑站点价格规则' : '新增站点价格规则'}
        size="lg"
      >
        <form onSubmit={handleSave} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))', gap: 10 }}>
            <TextInput
              label="模型名或通配模式"
              placeholder="例如 claude-sonnet-4-5 或 gemini-2.5-pro*"
              value={form.model_pattern}
              onChange={(e) => setForm((p) => ({ ...p, model_pattern: e.currentTarget.value }))}
              required
              styles={{ input: { fontFamily: 'var(--font-mono)' } }}
            />
            <TextInput
              label="生效日期 (UTC)"
              type="date"
              value={effectiveDateStr}
              onChange={(e) => setEffectiveDateStr(e.currentTarget.value)}
            />
          </div>

          <div style={{ fontSize: 12, fontWeight: 600, color: 'var(--text-secondary)' }}>
            标准单价（USD / 1M Tokens，Reasoning 不单独计价）
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(120px, 1fr))', gap: 8 }}>
            <NumberInput label="Input" value={form.input_per_mtok} onChange={setNum('input_per_mtok')} min={0} decimalScale={4} />
            <NumberInput label="Cache Read" value={form.cache_read_per_mtok} onChange={setNum('cache_read_per_mtok')} min={0} decimalScale={4} />
            <NumberInput label="Cache Write 5m" value={form.cache_write_5m_per_mtok} onChange={setNum('cache_write_5m_per_mtok')} min={0} decimalScale={4} />
            <NumberInput label="Cache Write 1h" value={form.cache_write_1h_per_mtok} onChange={setNum('cache_write_1h_per_mtok')} min={0} decimalScale={4} />
            <NumberInput label="Output" value={form.output_per_mtok} onChange={setNum('output_per_mtok')} min={0} decimalScale={4} />
          </div>

          <div style={{ fontSize: 12, fontWeight: 600, color: 'var(--text-secondary)', marginTop: 4 }}>
            长上下文阶梯（可选，阈值填 0 表示不启用）
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(120px, 1fr))', gap: 8 }}>
            <NumberInput label="阈值 Tokens" value={form.long_context_threshold} onChange={setNum('long_context_threshold')} min={0} />
            <NumberInput label="长 Input" value={form.long_input_per_mtok} onChange={setNum('long_input_per_mtok')} min={0} decimalScale={4} />
            <NumberInput label="长 Cache Read" value={form.long_cache_read_per_mtok} onChange={setNum('long_cache_read_per_mtok')} min={0} decimalScale={4} />
            <NumberInput label="长 Write 5m" value={form.long_cache_write_5m_per_mtok} onChange={setNum('long_cache_write_5m_per_mtok')} min={0} decimalScale={4} />
            <NumberInput label="长 Write 1h" value={form.long_cache_write_1h_per_mtok} onChange={setNum('long_cache_write_1h_per_mtok')} min={0} decimalScale={4} />
            <NumberInput label="长 Output" value={form.long_output_per_mtok} onChange={setNum('long_output_per_mtok')} min={0} decimalScale={4} />
          </div>

          <TextInput
            label="官方价格来源链接（可选）"
            placeholder="https://..."
            value={form.source_url}
            onChange={(e) => setForm((p) => ({ ...p, source_url: e.currentTarget.value }))}
          />

          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8, marginTop: 6 }}>
            <Button variant="default" onClick={() => setModalOpen(false)}>
              取消
            </Button>
            <Button type="submit" loading={saving}>
              保存规则
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
