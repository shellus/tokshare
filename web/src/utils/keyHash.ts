import { formatKeyDisplay, normalizeKeyInput } from './format';

export interface WindowLike {
  location: {
    pathname: string;
    search: string;
    hash: string;
  };
  history: {
    replaceState: (data: unknown, unused: string, url?: string | URL | null) => void;
  };
}

/**
 * 读取 URL fragment 中的 `#key=...`，并立即从浏览器地址栏移除，防止 KEY 滞留在地址栏或历史记录中。
 * KEY 永远不进入 URL 查询串。
 */
export function extractAndClearHashKey(win: WindowLike = window): string | null {
  const rawHash = win.location.hash;
  if (!rawHash || rawHash.length <= 1) return null;

  const fragment = rawHash.slice(1);
  const params = new URLSearchParams(fragment);
  const rawKey = params.get('key');
  if (!rawKey) return null;

  params.delete('key');
  const remaining = params.toString();
  const nextUrl = `${win.location.pathname}${win.location.search}${remaining ? `#${remaining}` : ''}`;
  win.history.replaceState(null, '', nextUrl);

  const normalized = normalizeKeyInput(rawKey);
  return normalized || null;
}

/**
 * 构造分享链接（仅使用 `#key=` 片段，绝不使用 query string）。
 */
export function buildShareHashUrl(origin: string, key: string): string {
  const formatted = formatKeyDisplay(key);
  if (!formatted) return origin;
  return `${origin.replace(/\/$/, '')}/#key=${encodeURIComponent(formatted)}`;
}
