import type {
  CycleStatus,
  IncompleteReason,
  KStatus,
  OnlineStatus,
  TokensBreakdown,
  UsageSummary,
} from '../api/types';

/**
 * 返回浏览器时区相对 UTC 的分钟偏移（如东八区 +480），与 docs/dev-spec/api.md 的 tz_offset 一致。
 */
export function getTzOffsetMinutes(date: Date = new Date()): number {
  const offset = -date.getTimezoneOffset();
  return Object.is(offset, -0) ? 0 : offset;
}

export function tokensTotal(t: TokensBreakdown | undefined | null): number {
  if (!t) return 0;
  return (
    (t.input || 0) +
    (t.cache_read || 0) +
    (t.cache_write_5m || 0) +
    (t.cache_write_1h || 0) +
    (t.output || 0)
  );
}

export function formatInt(n: number | undefined | null): string {
  if (n === undefined || n === null || !Number.isFinite(n)) return '0';
  return Math.round(n).toLocaleString('en-US');
}

export function formatTokens(n: number | undefined | null): string {
  if (n === undefined || n === null || !Number.isFinite(n)) return '0';
  const abs = Math.abs(n);
  if (abs >= 1_000_000_000) return `${(n / 1_000_000_000).toFixed(2)}B`;
  if (abs >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (abs >= 10_000) return `${(n / 1_000).toFixed(1)}K`;
  return Math.round(n).toLocaleString('en-US');
}

export function formatUSD(usd: number | null | undefined, priced = true): string {
  if (!priced || usd === null || usd === undefined || !Number.isFinite(usd)) {
    return '未定价';
  }
  if (usd === 0) return '$0.00';
  if (Math.abs(usd) < 0.01) return `$${usd.toFixed(4)}`;
  return `$${usd.toFixed(2)}`;
}

export function formatUsageCost(usage: UsageSummary | undefined | null): {
  text: string;
  note?: string;
} {
  if (!usage || usage.events === 0) {
    return { text: '$0.00' };
  }
  if (usage.cost_usd === null || usage.cost_usd === undefined) {
    return { text: '未定价', note: `${formatInt(usage.unpriced_events)} 条未定价` };
  }
  const text = formatUSD(usage.cost_usd, true);
  if (usage.unpriced_events > 0) {
    return { text, note: `另含 ${formatInt(usage.unpriced_events)} 条未定价` };
  }
  return { text };
}

export function formatPercent(pct: number | undefined | null, digits = 1): string {
  if (pct === undefined || pct === null || !Number.isFinite(pct)) return '0%';
  return `${pct.toFixed(digits)}%`;
}

export function formatShareRatio(ratio: number | undefined | null, digits = 1): string {
  if (ratio === undefined || ratio === null || !Number.isFinite(ratio)) return '0%';
  return `${(ratio * 100).toFixed(digits)}%`;
}

function pad2(n: number): string {
  return n < 10 ? `0${n}` : String(n);
}

/**
 * 按浏览器本地时区将 UTC 毫秒格式化为 YYYY-MM-DD HH:mm。
 */
export function formatDateTime(ts: number | null | undefined, withSeconds = false): string {
  if (!ts || !Number.isFinite(ts) || ts <= 0) return '—';
  const d = new Date(ts);
  const yyyy = d.getFullYear();
  const mm = pad2(d.getMonth() + 1);
  const dd = pad2(d.getDate());
  const hh = pad2(d.getHours());
  const mi = pad2(d.getMinutes());
  if (withSeconds) {
    return `${yyyy}-${mm}-${dd} ${hh}:${mi}:${pad2(d.getSeconds())}`;
  }
  return `${yyyy}-${mm}-${dd} ${hh}:${mi}`;
}

export function formatShortDateTime(ts: number | null | undefined): string {
  if (!ts || !Number.isFinite(ts) || ts <= 0) return '—';
  const d = new Date(ts);
  return `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:${pad2(d.getMinutes())}`;
}

export function formatBucketLabel(ts: number, bucket: 'hour' | 'day'): string {
  const d = new Date(ts);
  if (bucket === 'hour') {
    return `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())} ${pad2(d.getHours())}:00`;
  }
  return `${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

export function formatRelativeTime(ts: number | null | undefined, now: number = Date.now()): string {
  if (!ts || !Number.isFinite(ts) || ts <= 0) return '从未';
  const diff = now - ts;
  if (diff < -60_000) {
    const mins = Math.round(Math.abs(diff) / 60_000);
    if (mins < 60) return `${mins} 分钟后`;
    const hours = Math.round(mins / 60);
    if (hours < 48) return `${hours} 小时后`;
    return `${Math.round(hours / 24)} 天后`;
  }
  if (diff < 60_000) return '刚刚';
  const mins = Math.floor(diff / 60_000);
  if (mins < 60) return `${mins} 分钟前`;
  const hours = Math.floor(mins / 60);
  if (hours < 24) return `${hours} 小时前`;
  const days = Math.floor(hours / 24);
  if (days < 30) return `${days} 天前`;
  return formatShortDateTime(ts);
}

export function formatClockOffset(offsetMs: number | undefined | null): string {
  if (!offsetMs || !Number.isFinite(offsetMs)) return '0s';
  const absSec = Math.round(Math.abs(offsetMs) / 1000);
  if (absSec === 0) return '0s';
  const sign = offsetMs > 0 ? '+' : '-';
  if (absSec < 60) return `${sign}${absSec}s`;
  const mins = Math.floor(absSec / 60);
  const secs = absSec % 60;
  return secs > 0 ? `${sign}${mins}m${secs}s` : `${sign}${mins}m`;
}

export function normalizeKeyInput(raw: string): string {
  return raw
    .trim()
    .toUpperCase()
    .replace(/[\s-]+/g, '')
    .replace(/[IL]/g, '1')
    .replace(/O/g, '0');
}

export function formatKeyDisplay(raw: string): string {
  const norm = normalizeKeyInput(raw);
  if (!norm) return '';
  return norm.match(/.{1,4}/g)?.join('-') ?? norm;
}

export function clientLabel(client: string): string {
  switch (client) {
    case 'antigravity-cli':
      return 'Antigravity CLI';
    case 'antigravity-app':
      return 'Antigravity App';
    case 'codex':
      return 'Codex';
    case 'claude-code':
      return 'Claude Code';
    default:
      return client || '未知';
  }
}

export function providerLabel(provider: string): string {
  switch (provider) {
    case 'google':
      return 'Google';
    case 'openai':
      return 'OpenAI';
    case 'anthropic':
      return 'Anthropic';
    default:
      return provider || '—';
  }
}

export function onlineStatusLabel(status: OnlineStatus | string): string {
  switch (status) {
    case 'online':
      return '在线';
    case 'delayed':
      return '延迟';
    case 'offline':
      return '离线';
    default:
      return status || '未知';
  }
}

export function confidenceLabel(conf: string): string {
  switch (conf) {
    case 'exact':
      return '精确';
    case 'inferred':
      return '推断';
    case 'manual':
      return '手动指定';
    case 'unknown':
      return '未知';
    default:
      return conf;
  }
}

export function cycleStatusLabel(status: CycleStatus | string): string {
  switch (status) {
    case 'active':
      return '进行中';
    case 'ended':
      return '已结束';
    case 'early_reset':
      return '提前重置';
    case 'conflict':
      return '观测冲突';
    default:
      return status;
  }
}

export function kStatusLabel(status: KStatus | string, sampleCount: number): string {
  switch (status) {
    case 'calibrated':
      return `已校准（${sampleCount} 个样本）`;
    case 'insufficient_samples':
      return `样本不足（${sampleCount}/5）`;
    case 'unavailable':
      return '不计算 K';
    default:
      return status;
  }
}

export function incompleteReasonLabel(reason: IncompleteReason | string): string {
  switch (reason) {
    case 'member_joined':
      return '周期开始后有新成员加入';
    case 'share_started':
      return '周期开始后才开始共享';
    case 'share_stopped':
      return '周期内停止共享';
    case 'quota_group_changed':
      return '周期内额度组归属变化';
    case 'rejected_events':
      return '周期内存在被拒事件';
    case 'unpriced_model':
      return '存在未定价模型用量';
    case 'host_offline_unbackfilled':
      return '有客户端离线尚未补报';
    case 'member_destroyed':
      return '有成员销毁了个人空间';
    case 'conflict':
      return '重置时间观测存在冲突';
    default:
      return reason;
  }
}

export type TimeRangePreset = '24h' | '7d' | '30d' | 'all';

export function resolveTimeRange(
  preset: TimeRangePreset | string,
  now: number = Date.now(),
): { from?: number; to?: number } {
  switch (preset) {
    case '24h':
      return { from: now - 24 * 3600 * 1000, to: now };
    case '7d':
      return { from: now - 7 * 24 * 3600 * 1000, to: now };
    case '30d':
      return { from: now - 30 * 24 * 3600 * 1000, to: now };
    case 'all':
      return {};
    default:
      return { from: now - 7 * 24 * 3600 * 1000, to: now };
  }
}
