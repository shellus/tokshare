import type { CycleQuotaValue, QuotaRefCatalog, QuotaTierSpec } from '../api/types';

/**
 * 格式化社区实测参考美元数额（精度服从简单：大额整数加千分位，小额保留 1-2 位有效小数）。
 */
export function formatRefUSD(usd: number | undefined | null): string {
  if (usd === undefined || usd === null || !Number.isFinite(usd)) return '$0';
  if (usd <= 0) return '$0';
  if (usd >= 100 || Math.abs(usd - Math.round(usd)) < 0.05) {
    return `$${Math.round(usd).toLocaleString('en-US')}`;
  }
  if (usd >= 10) {
    return `$${Number(usd.toFixed(1)).toLocaleString('en-US')}`;
  }
  return `$${Number(usd.toFixed(2)).toLocaleString('en-US')}`;
}

/**
 * 格式化 tokshare 统计覆盖率百分比；避免略超 100%（如 100.3%）四舍五入为 100% 与超限提示矛盾。
 */
export function formatCoveragePercent(pct: number | undefined | null): string {
  if (pct === undefined || pct === null || !Number.isFinite(pct) || pct < 0) return '0%';
  if (pct > 100 && Math.round(pct) === 100) {
    return `${pct.toFixed(1)}%`;
  }
  return `${Math.round(pct)}%`;
}

/**
 * 返回覆盖率补充说明文案：
 * - low (<80%)：提示可能来自家庭组成员或未安装客户端的设备
 * - over_100 (>100%)：提示社区参考值可能偏低
 * - normal / used_too_small：不附额外警示
 */
export function coverageHintText(qv: CycleQuotaValue | undefined | null): string | null {
  if (!qv || !qv.coverage_shown) return null;
  if (qv.coverage_status === 'low') {
    return '其余可能来自家庭组成员或未安装客户端的设备';
  }
  if (qv.coverage_status === 'over_100') {
    return '超过 100%，社区参考值可能偏低或受模型计价与缓存折算差异影响';
  }
  return null;
}

/**
 * 按账号厂商筛选参考表内可选套餐档位。
 */
export function tiersForProvider(
  catalog: QuotaRefCatalog | null | undefined,
  provider: string | undefined | null,
): QuotaTierSpec[] {
  if (!catalog || !provider) return [];
  const p = provider.trim().toLowerCase();
  return (catalog.tiers || []).filter((t) => t.provider.toLowerCase() === p);
}

/**
 * 构建 tier_id -> 展示名称映射（直接来自服务端单源参考表，前端不重复硬编码）。
 */
export function buildTierLabelMap(
  catalog: QuotaRefCatalog | null | undefined,
): Record<string, string> {
  const map: Record<string, string> = {};
  if (!catalog) return map;
  for (const t of catalog.tiers || []) {
    if (t.id) map[t.id] = t.label;
  }
  return map;
}

/**
 * 当观测到的 plan_tier 无法唯一区分套餐档位时返回人工选择提示；
 * 已手动设置或已自动确定时返回 null。
 */
export function ambiguousTierHint(
  provider: string | undefined | null,
  observedPlanTier: string | undefined | null,
  effectiveQuotaTier: string | undefined | null,
): string | null {
  if ((effectiveQuotaTier || '').trim() !== '') return null;
  const p = (provider || '').trim().toLowerCase();
  const raw = (observedPlanTier || '').trim().toLowerCase();
  if (!raw) return null;
  if (p === 'google' && raw.includes('ultra')) {
    return '观测为 Ultra，请手动区分 5x / 20x';
  }
  if (p === 'openai') {
    if (raw === 'pro' || raw === 'chatgpt_pro' || raw === 'chatgpt pro' || raw === 'codex_pro' || raw === 'codex pro') {
      return '观测为 Pro，请手动区分 Pro 100 / 200 / 500';
    }
    if (raw === 'business' || raw === 'chatgpt_business' || raw === 'chatgpt business') {
      return '观测为 Business，请手动区分 Standard / Premium';
    }
  }
  if (p === 'anthropic') {
    if (raw === 'team' || raw === 'claude_team' || raw === 'claude team' || raw === 'default_claude_team') {
      return '观测为 Team，请手动区分 Standard / Premium';
    }
  }
  return null;
}

/**
 * 拼装悬停纯文本说明（同时作为 title 回退与辅助描述）。
 */
export function buildQuotaRefTitle(qv: CycleQuotaValue): string {
  const parts: string[] = [];
  parts.push(`${qv.tier_label}（${qv.tier_source === 'auto' ? '自动识别' : '手动设置'}）`);
  parts.push(`社区实测参考总额约 ${formatRefUSD(qv.total_usd)}（数据日期 ${qv.as_of}）`);
  if (qv.range_min_usd && qv.range_max_usd) {
    parts.push(`实际可见区间约 ${formatRefUSD(qv.range_min_usd)}–${formatRefUSD(qv.range_max_usd)}`);
  }
  if (qv.note) {
    parts.push(qv.note);
  }
  if (qv.sources && qv.sources.length > 0) {
    parts.push(`来源：${qv.sources.map((s) => s.label).join('、')}`);
  }
  return parts.join('；');
}
