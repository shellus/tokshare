import { useCallback, useEffect, useState } from 'react';
import { Outlet, useOutletContext } from 'react-router-dom';
import { useWorkspaceShell } from '../../components/WorkspaceShell';
import { useSession } from '../../context/SessionContext';
import { useEventStream } from '../../hooks/useEventStream';

export interface PersonalOutletContext {
  refreshTick: number;
  triggerRefresh: () => void;
}

export function usePersonalOutlet(): PersonalOutletContext {
  return useOutletContext<PersonalOutletContext>();
}

export default function PersonalLayout() {
  const { session, refreshPersonalMeta } = useSession();
  const { setActivePoolMeta, setStreamStatus } = useWorkspaceShell();
  const [refreshTick, setRefreshTick] = useState(0);

  const handleChanged = useCallback(() => {
    setRefreshTick((t) => t + 1);
    void refreshPersonalMeta();
  }, [refreshPersonalMeta]);

  const isUser = session?.type === 'user';
  const streamStatus = useEventStream({
    enabled: isUser,
    onChanged: handleChanged,
  });

  useEffect(() => {
    setActivePoolMeta(null);
  }, [setActivePoolMeta]);

  useEffect(() => {
    setStreamStatus(streamStatus);
    return () => setStreamStatus(undefined);
  }, [streamStatus, setStreamStatus]);

  return (
    <Outlet
      context={{
        refreshTick,
        triggerRefresh: handleChanged,
      }}
    />
  );
}
