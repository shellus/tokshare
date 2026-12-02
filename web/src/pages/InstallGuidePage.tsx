import { ActionIcon, Button, useMantineColorScheme } from '@mantine/core';
import { Link } from 'react-router-dom';
import { ArrowLeft, Moon, Sun, Terminal } from 'lucide-react';
import { InstallGuideContent } from '../components/InstallGuideContent';
import { useSession } from '../context/SessionContext';

export default function InstallGuidePage() {
  const { colorScheme, setColorScheme } = useMantineColorScheme();
  const { session } = useSession();
  const isLoggedIn = session?.type === 'user';

  return (
    <div className="app-shell">
      <header className="app-topbar">
        <div className="topbar-left">
          <Button
            component={Link}
            to={isLoggedIn ? '/me' : '/'}
            variant="subtle"
            color="gray"
            leftSection={<ArrowLeft size={16} />}
          >
            {isLoggedIn ? '返回面板' : '返回首页'}
          </Button>
          <span className="topbar-divider">/</span>
          <Terminal size={17} style={{ color: 'var(--accent-text)' }} />
          <span className="topbar-context">客户端安装指引</span>
        </div>

        <div className="topbar-right">
          {isLoggedIn && (
            <Button component={Link} to="/me/install" variant="default">
              使用已填 KEY 的面板安装页
            </Button>
          )}
          <ActionIcon
            variant="subtle"
            color="gray"
            aria-label="切换主题"
            onClick={() => setColorScheme(colorScheme === 'dark' ? 'light' : 'dark')}
          >
            {colorScheme === 'dark' ? <Sun size={18} /> : <Moon size={18} />}
          </ActionIcon>
        </div>
      </header>

      <main className="public-main" style={{ maxWidth: 960 }}>
        <InstallGuideContent storageKey="tokshare:install:v1" inPanel={false} />
      </main>
    </div>
  );
}
