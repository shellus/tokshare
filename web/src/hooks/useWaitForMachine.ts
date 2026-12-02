import { useCallback, useEffect, useRef, useState } from 'react';
import { api } from '../api/client';
import type { PersonalHost } from '../api/types';

export interface OnlineMachineDetection {
  host_id: string;
  hostname: string;
  isNew: boolean;
}

/**
 * 对比复制安装命令前的基线快照与最新主机列表：
 * - 出现新 host_id 立即判定新机器上线
 * - 已有主机的 last_heartbeat 推进也判定为重新上线/心跳确认
 */
export function detectOnlineMachine(
  baseline: Map<string, number>,
  hosts: PersonalHost[],
): OnlineMachineDetection | null {
  for (const h of hosts) {
    if (!baseline.has(h.host_id)) {
      return {
        host_id: h.host_id,
        hostname: h.hostname || h.host_id,
        isNew: true,
      };
    }
  }
  for (const h of hosts) {
    const prevHb = baseline.get(h.host_id) ?? 0;
    if (h.last_heartbeat > prevHb) {
      return {
        host_id: h.host_id,
        hostname: h.hostname || h.host_id,
        isNew: false,
      };
    }
  }
  return null;
}

export type WaitMachineStatus = 'idle' | 'waiting' | 'online';

/**
 * 复制安装命令后等待新机器上线：
 * 结合 SSE 触发的 externalRefreshTick 与 4 秒轻量轮询，检测到新主机或心跳刷新后立即提示。
 */
export function useWaitForMachine(options: {
  initialHosts?: PersonalHost[];
  refreshTick?: number;
  onDetected?: (detected: OnlineMachineDetection, hosts: PersonalHost[]) => void;
}) {
  const { initialHosts, refreshTick = 0, onDetected } = options;
  const [status, setStatus] = useState<WaitMachineStatus>('idle');
  const [detected, setDetected] = useState<OnlineMachineDetection | null>(null);

  const baselineRef = useRef<Map<string, number> | null>(null);
  const onDetectedRef = useRef(onDetected);
  onDetectedRef.current = onDetected;

  const checkHosts = useCallback(async () => {
    if (!baselineRef.current) return;
    try {
      const res = await api.getMeHosts();
      const hosts = res.hosts || [];
      const hit = detectOnlineMachine(baselineRef.current, hosts);
      if (hit) {
        baselineRef.current = null;
        setDetected(hit);
        setStatus('online');
        onDetectedRef.current?.(hit, hosts);
      }
    } catch {
      // ignore transient poll errors while waiting
    }
  }, []);

  const startWaiting = useCallback(async () => {
    setDetected(null);
    setStatus('waiting');
    if (initialHosts) {
      baselineRef.current = new Map(initialHosts.map((h) => [h.host_id, h.last_heartbeat]));
    } else {
      try {
        const res = await api.getMeHosts();
        baselineRef.current = new Map((res.hosts || []).map((h) => [h.host_id, h.last_heartbeat]));
      } catch {
        baselineRef.current = new Map();
      }
    }
  }, [initialHosts]);

  const reset = useCallback(() => {
    baselineRef.current = null;
    setDetected(null);
    setStatus('idle');
  }, []);

  // Poll every 4s while waiting
  useEffect(() => {
    if (status !== 'waiting') return;
    const timer = window.setInterval(() => {
      void checkHosts();
    }, 4000);
    return () => window.clearInterval(timer);
  }, [status, checkHosts]);

  // Also check immediately when SSE pushes a refreshTick
  useEffect(() => {
    if (status === 'waiting' && refreshTick > 0) {
      void checkHosts();
    }
  }, [status, refreshTick, checkHosts]);

  return {
    status,
    detected,
    startWaiting,
    reset,
  };
}
