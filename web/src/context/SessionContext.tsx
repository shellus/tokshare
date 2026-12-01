import React, { createContext, useCallback, useContext, useEffect, useState } from 'react';
import { api } from '../api/client';
import type { HealthResponse, MePoolMembership, MeProfile, SessionResponse } from '../api/types';

interface SessionContextValue {
  session: SessionResponse | null;
  health: HealthResponse | null;
  meProfile: MeProfile | null;
  myPools: MePoolMembership[];
  loading: boolean;
  refreshSession: () => Promise<SessionResponse | null>;
  refreshPersonalMeta: () => Promise<void>;
  logout: () => Promise<void>;
}

const SessionContext = createContext<SessionContextValue | null>(null);

export function SessionProvider({ children }: { children: React.ReactNode }) {
  const [session, setSession] = useState<SessionResponse | null>(null);
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [meProfile, setMeProfile] = useState<MeProfile | null>(null);
  const [myPools, setMyPools] = useState<MePoolMembership[]>([]);
  const [loading, setLoading] = useState(true);

  const refreshPersonalMeta = useCallback(async () => {
    try {
      const [me, poolsRes] = await Promise.all([api.getMe(), api.getMePools()]);
      setMeProfile(me);
      setMyPools(poolsRes.pools || []);
    } catch {
      // ignore if session expired; page-level queries handle 401
    }
  }, []);

  const refreshSession = useCallback(async (): Promise<SessionResponse | null> => {
    try {
      const [sess, hlth] = await Promise.all([
        api.getSession(),
        api.getHealth().catch(() => null),
      ]);
      setSession(sess);
      if (hlth) setHealth(hlth);
      if (sess.type === 'user') {
        await refreshPersonalMeta();
      } else {
        setMeProfile(null);
        setMyPools([]);
      }
      return sess;
    } catch {
      setSession({ type: 'none', site_admin: false });
      return null;
    } finally {
      setLoading(false);
    }
  }, [refreshPersonalMeta]);

  useEffect(() => {
    void refreshSession();
  }, [refreshSession]);

  const logout = useCallback(async () => {
    try {
      await api.logout();
    } catch {
      // ignore
    }
    setSession((prev) => ({ type: 'none', site_admin: prev?.site_admin ?? false }));
    setMeProfile(null);
    setMyPools([]);
  }, []);

  return (
    <SessionContext.Provider
      value={{
        session,
        health,
        meProfile,
        myPools,
        loading,
        refreshSession,
        refreshPersonalMeta,
        logout,
      }}
    >
      {children}
    </SessionContext.Provider>
  );
}

export function useSession(): SessionContextValue {
  const ctx = useContext(SessionContext);
  if (!ctx) {
    throw new Error('useSession must be used inside SessionProvider');
  }
  return ctx;
}
