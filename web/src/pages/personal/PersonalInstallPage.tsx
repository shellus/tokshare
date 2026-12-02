import { useEffect, useState } from 'react';
import { api, ApiError } from '../../api/client';
import { InstallGuideContent } from '../../components/InstallGuideContent';
import { PanelSkeleton } from '../../components/States';
import { usePersonalOutlet } from './PersonalLayout';

export default function PersonalInstallPage() {
  const { refreshTick } = usePersonalOutlet();
  const [personalKey, setPersonalKey] = useState('');
  const [keyUnavailable, setKeyUnavailable] = useState(false);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let active = true;
    api
      .getMeKey()
      .then((res) => {
        if (!active) return;
        setPersonalKey(res.key_formatted || res.key || '');
        setKeyUnavailable(false);
      })
      .catch((err) => {
        if (!active) return;
        if (err instanceof ApiError && (err.status === 404 || err.code === 'key_unavailable')) {
          setKeyUnavailable(true);
        }
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, []);

  if (loading) {
    return <PanelSkeleton rows={6} />;
  }

  return (
    <div style={{ maxWidth: 940 }}>
      <InstallGuideContent
        storageKey="tokshare:me:install:v1"
        defaultPersonalKey={personalKey}
        keyUnavailable={keyUnavailable}
        inPanel
        refreshTick={refreshTick}
      />
    </div>
  );
}
