import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Button, Modal, NumberInput, SegmentedControl, Select, TextInput } from '@mantine/core';
import { CopyPlus, Pencil, Plus, RefreshCw, Trash2, X } from 'lucide-react';
import { api, ApiError } from '../../api/client';
import type { PriceRule, PriceRulePayload, PricingEntry } from '../../api/types';
import {
  EmptyState,
  ErrorState,
  KeywordFilterInput,
  PanelSkeleton,
} from '../../components/States';
import { useUrlFilterState } from '../../hooks/useUrlFilterState';
import { formatDateTime, formatInt, providerLabel } from '../../utils/format';

const PRICES_SCHEMA = {
  defaults: {
    tab: 'overrides',
    q: '',
  },
  validate: {
    tab: (v: string) => (v === 'overrides' || v === 'builtin' ? v : null),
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
    provider: '',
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
    note: '',
  };
}

export default function SiteAdminPricesPage() {
  const { filters, setFilters, clearFilters, hasActiveFilters } = useUrlFilterState(
    'tokshare:site-admin:prices:v1',
    PRICES_SCHEMA,
  );

  const [prices, setPrices] = useState<PriceRule[]>([]);
  const [builtin, setBuiltin] = useState<PricingEntry[]>([]);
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
      setBuiltin(res.builtin || []);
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

  const openOverrideFromBuiltin = (entry: PricingEntry) => {
    setEditingId(null);
    setForm({
      model_pattern: entry.model,
      provider: entry.provider || '',
      effective_from: entry.effective_from,
      input_per_mtok: entry.rates.input,
      cache_read_per_mtok: entry.rates.cache_read,
      cache_write_5m_per_mtok: entry.rates.cache_write_5m,
      cache_write_1h_per_mtok: entry.rates.cache_write_1h,
      output_per_mtok: entry.rates.output,
      long_context_threshold: entry.long_context?.threshold_tokens || 0,
      long_input_per_mtok: entry.long_context?.rates.input || 0,
      long_cache_read_per_mtok: entry.long_context?.rates.cache_read || 0,
      long_cache_write_5m_per_mtok: entry.long_context?.rates.cache_write_5m || 0,
      long_cache_write_1h_per_mtok: entry.long_context?.rates.cache_write_1h || 0,
      long_output_per_mtok: entry.long_context?.rates.output || 0,
      source_url: entry.source_url || '',
      note: entry.note ? `覆盖：${entry.note}` : '站点覆盖',
    });
    setEffectiveDateStr(toDateInputValue(entry.effective_from || Date.now()));
    setModalOpen(true);
  };

  const openEdit = (p: PriceRule) => {
    setEditingId(p.id);
    setForm({
      model_pattern: p.model_pattern,
      provider: p.provider || '',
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
      source_url: p.source_url || '',
      note: p.note || '',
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
      provider: form.provider.trim(),
      effective_from: Number.isFinite(effTs) ? effTs : 0,
      source_url: form.source_url.trim(),
      note: form.note.trim(),
    };

    setSaving(true);
    try {
      if (editingId !== null) {
        await api.updateSiteAdminPrice(editingId, payload);
        setNotice({ kind: 'info', text: `已更新站点覆盖规则「${trimmedModel}」，全站周期缓存已失效重算。` });
      } else {
        await api.createSiteAdminPrice(payload);
        setNotice({ kind: 'info', text: `已新增站点覆盖规则「${trimmedModel}」，全站周期缓存已失效重算。` });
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
      setNotice({ kind: 'info', text: '站点覆盖规则已删除，将回退到内置官方列表价。' });
      await load();
    } catch (err) {
      setNotice({ kind: 'error', text: err instanceof ApiError ? err.message : '删除失败' });
    } finally {
      setDeletingId(null);
    }
  };

  const filteredOverrides = useMemo(() => {
    const q = filters.q.toLowerCase();
    if (!q) return prices;
    return prices.filter((p) =>
      `${p.model_pattern} ${p.provider} ${p.note} ${p.source_url}`.toLowerCase().includes(q),
    );
  }, [prices, filters.q]);

  const filteredBuiltin = useMemo(() => {
    const q = filters.q.toLowerCase();
    if (!q) return builtin;
    return builtin.filter((b) =>
      `${b.model} ${b.provider || ''} ${b.note || ''} ${b.source_url || ''}`.toLowerCase().includes(q),
    );
  }, [builtin, filters.q]);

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
            金额不落库，所有查询均按事件时刻生效的单价动态计算；站点覆盖规则优先级高于内置官方列表价。
          </p>
        </div>
        <div style={{ display: 'flex', gap: 8 }}>
          <Button size="xs" leftSection={<Plus size={13} />} onClick={openCreate}>
            新增覆盖规则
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
        <div style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
          <span style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>列表视图</span>
          <SegmentedControl
            size="xs"
            value={filters.tab}
            onChange={(v) => setFilters({ tab: v })}
            data={[
              { label: `站点覆盖 (${prices.length})`, value: 'overrides' },
              { label: `内置官方价 (${builtin.length})`, value: 'builtin' },
            ]}
          />
        </div>
        <KeywordFilterInput
          label="搜索模型 / 提供方（回车确认）"
          placeholder="例如 claude-sonnet / gemini / openai"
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
      ) : filters.tab === 'overrides' ? (
        filteredOverrides.length === 0 ? (
          <EmptyState
            title={prices.length === 0 ? '尚未配置站点自定义覆盖规则' : '没有匹配的站点覆盖规则'}
            description="系统已内置全部官方列表价（可切换到「内置官方价」查看并一键创建覆盖）。"
            action={
              prices.length === 0 ? (
                <Button size="xs" leftSection={<Plus size={13} />} onClick={openCreate}>
                  新增覆盖规则
                </Button>
              ) : undefined
            }
          />
        ) : (
          <section className="panel">
            <div className="desktop-only-table data-table-wrap">
              <table className="data-table">
                <thead>
                  <tr>
                    <th>模型模式</th>
                    <th>提供方</th>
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
                  {filteredOverrides.map((p) => (
                    <tr key={p.id}>
                      <td>
                        <div className="mono" style={{ fontWeight: 600, fontSize: 12.5 }}>
                          {p.model_pattern}
                        </div>
                        {p.note && (
                          <div style={{ fontSize: 11.5, color: 'var(--text-secondary)' }}>{p.note}</div>
                        )}
                      </td>
                      <td>{p.provider ? providerLabel(p.provider) : '—'}</td>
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

            <div className="mobile-only-cards" style={{ padding: 10 }}>
              <div className="mobile-stack-list tabular-nums">
                {filteredOverrides.map((p) => (
                  <div key={p.id} className="mobile-stack-item">
                    <div className="mobile-stack-head">
                      <span className="mono" style={{ fontWeight: 600 }}>{p.model_pattern}</span>
                      <span style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                        {toDateInputValue(p.effective_from)}
                      </span>
                    </div>
                    <div className="mobile-kv-grid">
                      <div><span className="mobile-kv-label">In/Out:</span>${p.input_per_mtok} / <strong>${p.output_per_mtok}</strong></div>
                      <div><span className="mobile-kv-label">Cache R:</span>${p.cache_read_per_mtok}</div>
                    </div>
                    <div style={{ display: 'flex', gap: 6, justifyContent: 'flex-end' }}>
                      <Button size="xs" variant="subtle" onClick={() => openEdit(p)}>编辑</Button>
                      <Button size="xs" variant="subtle" color="red" loading={deletingId === p.id} onClick={() => void handleDelete(p.id)}>删除</Button>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </section>
        )
      ) : filteredBuiltin.length === 0 ? (
        <EmptyState title="没有匹配的内置价格条目" />
      ) : (
        <section className="panel">
          <div className="panel-header">
            <span style={{ fontWeight: 600, fontSize: 14 }}>内置官方列表价（只读，{filteredBuiltin.length} 条）</span>
            <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>可点右侧「覆盖」生成同模型站点覆盖规则</span>
          </div>

          <div className="desktop-only-table data-table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>模型</th>
                  <th>提供方</th>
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
                {filteredBuiltin.map((b, idx) => (
                  <tr key={`${b.model}-${b.effective_from}-${idx}`}>
                    <td>
                      <div className="mono" style={{ fontWeight: 600, fontSize: 12.5 }}>{b.model}</div>
                      {b.note && <div style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>{b.note}</div>}
                    </td>
                    <td>{b.provider ? providerLabel(b.provider) : '—'}</td>
                    <td style={{ whiteSpace: 'nowrap', fontSize: 12.5 }}>{toDateInputValue(b.effective_from)}</td>
                    <td className="right">${b.rates.input}</td>
                    <td className="right">${b.rates.cache_read}</td>
                    <td className="right">${b.rates.cache_write_5m} / ${b.rates.cache_write_1h}</td>
                    <td className="right" style={{ fontWeight: 600 }}>${b.rates.output}</td>
                    <td style={{ fontSize: 12 }}>
                      {b.long_context && b.long_context.threshold_tokens > 0 ? (
                        <div>
                          &gt; {formatInt(b.long_context.threshold_tokens)}：In ${b.long_context.rates.input} / Out $
                          {b.long_context.rates.output}
                        </div>
                      ) : (
                        <span style={{ color: 'var(--text-muted)' }}>无</span>
                      )}
                    </td>
                    <td className="right">
                      <Button
                        size="xs"
                        variant="subtle"
                        leftSection={<CopyPlus size={12} />}
                        onClick={() => openOverrideFromBuiltin(b)}
                      >
                        覆盖
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          <div className="mobile-only-cards" style={{ padding: 10 }}>
            <div className="mobile-stack-list tabular-nums">
              {filteredBuiltin.map((b, idx) => (
                <div key={`${b.model}-${b.effective_from}-${idx}`} className="mobile-stack-item">
                  <div className="mobile-stack-head">
                    <span className="mono" style={{ fontWeight: 600 }}>{b.model}</span>
                    <Button size="xs" variant="subtle" onClick={() => openOverrideFromBuiltin(b)}>覆盖</Button>
                  </div>
                  <div className="mobile-kv-grid">
                    <div><span className="mobile-kv-label">In/Out:</span>${b.rates.input} / <strong>${b.rates.output}</strong></div>
                    <div><span className="mobile-kv-label">Cache R:</span>${b.rates.cache_read}</div>
                  </div>
                </div>
              ))}
            </div>
          </div>
        </section>
      )}

      <Modal
        opened={modalOpen}
        onClose={() => setModalOpen(false)}
        title={editingId !== null ? '编辑站点价格覆盖规则' : '新增站点价格覆盖规则'}
        size="lg"
      >
        <form onSubmit={handleSave} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(180px, 1fr))', gap: 10 }}>
            <TextInput
              label="模型名或通配模式"
              placeholder="例如 claude-sonnet-4-5 或 gemini-2.5-pro*"
              value={form.model_pattern}
              onChange={(e) => setForm((p) => ({ ...p, model_pattern: e.currentTarget.value }))}
              required
              styles={{ input: { fontFamily: 'var(--font-mono)' } }}
            />
            <Select
              label="提供方（可选）"
              data={[
                { value: '', label: '未指定' },
                { value: 'anthropic', label: 'Anthropic' },
                { value: 'google', label: 'Google' },
                { value: 'openai', label: 'OpenAI' },
              ]}
              value={form.provider}
              onChange={(v) => setForm((p) => ({ ...p, provider: v ?? '' }))}
              allowDeselect={false}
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

          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))', gap: 10 }}>
            <TextInput
              label="官方价格来源链接（可选）"
              placeholder="https://..."
              value={form.source_url}
              onChange={(e) => setForm((p) => ({ ...p, source_url: e.currentTarget.value }))}
            />
            <TextInput
              label="备注（可选）"
              placeholder="例如：2026 官方调价"
              value={form.note}
              onChange={(e) => setForm((p) => ({ ...p, note: e.currentTarget.value }))}
            />
          </div>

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
