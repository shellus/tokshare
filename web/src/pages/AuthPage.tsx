import { ActionIcon, Button, useComputedColorScheme, useMantineColorScheme } from '@mantine/core';
import { Link, Navigate, useNavigate, useSearchParams } from 'react-router-dom';
import { ArrowLeft, Moon, Sun } from 'lucide-react';
import { AuthForm } from '../components/AuthForm';
import { PanelSkeleton } from '../components/States';
import { useSession } from '../context/SessionContext';

interface AuthPageProps {
  defaultTab?: 'login' | 'register';
}

export default function AuthPage({ defaultTab = 'login' }: AuthPageProps) {
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const { session, health, loading, refreshSession } = useSession();
  const { setColorScheme } = useMantineColorScheme();
  const computedColorScheme = useComputedColorScheme('light', { getInitialValueInEffect: true });
  const isDark = computedColorScheme === 'dark';

  if (loading) {
    return (
      <div className="centered-card-wrap" style={{ maxWidth: 480 }}>
        <PanelSkeleton rows={5} />
      </div>
    );
  }

  if (session?.type === 'user') {
    return <Navigate to="/me" replace />;
  }

  const queryTab = searchParams.get('tab');
  const initialTab: 'login' | 'register' =
    queryTab === 'register' || queryTab === 'login' ? queryTab : defaultTab;
  const selfRegisterAllowed = health ? health.self_register : true;

  return (
    <div className="app-shell">
      <header className="app-topbar">
        <div className="topbar-left">
          <Button
            component={Link}
            to="/"
            variant="subtle"
            color="gray"
            leftSection={<ArrowLeft size={16} />}
          >
            返回首页
          </Button>
          <span className="topbar-divider">/</span>
          <Link to="/" className="brand-btn">
            <span className="brand-mark" />
            <span>tokshare</span>
          </Link>
        </div>

        <div className="topbar-right">
          <ActionIcon
            variant="subtle"
            color="gray"
            aria-label={isDark ? '切换浅色主题' : '切换深色主题'}
            onClick={() => setColorScheme(isDark ? 'light' : 'dark')}
          >
            {isDark ? <Sun size={18} /> : <Moon size={18} />}
          </ActionIcon>
        </div>
      </header>

      <main className="centered-card-wrap" style={{ maxWidth: 460 }}>
        <AuthForm
          initialTab={initialTab}
          selfRegisterAllowed={selfRegisterAllowed}
          onAuthenticated={async () => {
            await refreshSession();
            navigate('/me', { replace: true });
          }}
        />
      </main>
    </div>
  );
}
