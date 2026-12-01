import { useEffect, useRef, useState } from 'react';

export type StreamStatus = 'connected' | 'reconnecting' | 'disconnected';

interface UseEventStreamOptions {
  enabled: boolean;
  poolId?: string;
  debounceMs?: number;
  onChanged: (reason?: string) => void;
}

/**
 * 订阅 `/api/v1/stream`（或 `/api/v1/stream?pool_id=...`）：
 * - 收到 `changed` 事件后去抖重新查询，不打断用户正在填写的表单与浏览位置
 * - 断线指数退避重连，重连成功后补查一次，避免错失断线期间的更新
 */
export function useEventStream({
  enabled,
  poolId,
  debounceMs = 600,
  onChanged,
}: UseEventStreamOptions): StreamStatus {
  const [status, setStatus] = useState<StreamStatus>('disconnected');
  const onChangedRef = useRef(onChanged);
  onChangedRef.current = onChanged;

  useEffect(() => {
    if (!enabled || typeof EventSource === 'undefined') {
      setStatus('disconnected');
      return;
    }

    let closed = false;
    let es: EventSource | null = null;
    let reconnectTimer: number | null = null;
    let debounceTimer: number | null = null;
    let backoffMs = 1000;
    let hasConnectedOnce = false;

    const url = poolId
      ? `/api/v1/stream?pool_id=${encodeURIComponent(poolId)}`
      : '/api/v1/stream';

    const scheduleRefresh = (reason?: string) => {
      if (debounceTimer !== null) {
        window.clearTimeout(debounceTimer);
      }
      debounceTimer = window.setTimeout(() => {
        debounceTimer = null;
        if (!closed) {
          onChangedRef.current(reason);
        }
      }, debounceMs);
    };

    const connect = () => {
      if (closed) return;
      es = new EventSource(url, { withCredentials: true });

      es.addEventListener('ready', () => {
        if (closed) return;
        const wasReconnect = hasConnectedOnce;
        hasConnectedOnce = true;
        backoffMs = 1000;
        setStatus('connected');
        if (wasReconnect) {
          // 重连成功后补查一次
          scheduleRefresh('reconnect');
        }
      });

      es.addEventListener('changed', (ev: MessageEvent) => {
        if (closed) return;
        let reason: string | undefined;
        try {
          const parsed = JSON.parse(ev.data) as { reason?: string };
          reason = parsed.reason;
        } catch {
          // ignore
        }
        scheduleRefresh(reason);
      });

      es.onerror = () => {
        if (closed) return;
        es?.close();
        es = null;
        setStatus('reconnecting');
        const delay = backoffMs;
        backoffMs = Math.min(30_000, Math.round(backoffMs * 1.8));
        reconnectTimer = window.setTimeout(connect, delay);
      };
    };

    const handleUnload = () => {
      closed = true;
      if (reconnectTimer !== null) window.clearTimeout(reconnectTimer);
      if (debounceTimer !== null) window.clearTimeout(debounceTimer);
      es?.close();
      es = null;
    };

    window.addEventListener('beforeunload', handleUnload);
    window.addEventListener('pagehide', handleUnload);

    connect();

    return () => {
      window.removeEventListener('beforeunload', handleUnload);
      window.removeEventListener('pagehide', handleUnload);
      handleUnload();
    };
  }, [enabled, poolId, debounceMs]);

  return status;
}
