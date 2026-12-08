import { lazy, Suspense } from 'react';
import { BrowserRouter, Link, Navigate, Route, Routes, useParams } from 'react-router-dom';
import { Button } from '@mantine/core';
import { SessionProvider } from './context/SessionContext';
import { EmptyState, PanelSkeleton } from './components/States';

const HomePage = lazy(() => import('./pages/HomePage'));
const AuthPage = lazy(() => import('./pages/AuthPage'));
const JoinPoolPage = lazy(() => import('./pages/JoinPoolPage'));
const InstallGuidePage = lazy(() => import('./pages/InstallGuidePage'));
const WorkspaceShell = lazy(() => import('./components/WorkspaceShell'));

const PersonalLayout = lazy(() => import('./pages/personal/PersonalLayout'));
const PersonalOverviewPage = lazy(() => import('./pages/personal/PersonalOverviewPage'));
const PersonalCyclesPage = lazy(() => import('./pages/personal/PersonalCyclesPage'));
const PersonalHostsPage = lazy(() => import('./pages/personal/PersonalHostsPage'));
const PersonalAccountsPage = lazy(() => import('./pages/personal/PersonalAccountsPage'));
const PersonalSharesPage = lazy(() => import('./pages/personal/PersonalSharesPage'));
const PersonalPoolsPage = lazy(() => import('./pages/personal/PersonalPoolsPage'));
const PersonalInstallPage = lazy(() => import('./pages/personal/PersonalInstallPage'));
const PersonalSettingsPage = lazy(() => import('./pages/personal/PersonalSettingsPage'));

const PoolLayout = lazy(() => import('./pages/pool/PoolLayout'));
const PoolOverviewPage = lazy(() => import('./pages/pool/PoolOverviewPage'));
const PoolCyclesPage = lazy(() => import('./pages/pool/PoolCyclesPage'));
const PoolMembersPage = lazy(() => import('./pages/pool/PoolMembersPage'));
const PoolAccountsPage = lazy(() => import('./pages/pool/PoolAccountsPage'));
const PoolSharesPage = lazy(() => import('./pages/pool/PoolSharesPage'));
const PoolInvitePage = lazy(() => import('./pages/pool/PoolInvitePage'));
const PoolAdminPage = lazy(() => import('./pages/pool/PoolAdminPage'));

const SiteAdminLayout = lazy(() => import('./pages/site-admin/SiteAdminLayout'));
const SiteAdminOverviewPage = lazy(() => import('./pages/site-admin/SiteAdminOverviewPage'));
const SiteAdminPricesPage = lazy(() => import('./pages/site-admin/SiteAdminPricesPage'));
const SiteAdminSpacesPage = lazy(() => import('./pages/site-admin/SiteAdminSpacesPage'));
const SiteAdminHostsPage = lazy(() => import('./pages/site-admin/SiteAdminHostsPage'));

function RouteFallback() {
  return (
    <div className="centered-card-wrap" style={{ maxWidth: 960 }}>
      <PanelSkeleton rows={5} />
    </div>
  );
}

function LegacyPoolRedirect() {
  const { poolId = '', '*': splat = '' } = useParams<{ poolId: string; '*': string }>();
  const suffix = splat ? `/${splat}` : '';
  return <Navigate to={`/pools/${encodeURIComponent(poolId)}${suffix}`} replace />;
}

function NotFoundPage() {
  return (
    <div className="centered-card-wrap">
      <EmptyState
        title="页面不存在（404）"
        description="检查路径是否正确，或返回首页继续使用。"
        action={
          <Button component={Link} to="/" size="md">
            返回首页
          </Button>
        }
      />
    </div>
  );
}

export default function App() {
  return (
    <BrowserRouter>
      <SessionProvider>
        <Suspense fallback={<RouteFallback />}>
          <Routes>
            <Route path="/" element={<HomePage />} />
            <Route path="/login" element={<AuthPage defaultTab="login" />} />
            <Route path="/register" element={<AuthPage defaultTab="register" />} />
            <Route path="/join/:poolKey" element={<JoinPoolPage />} />
            <Route path="/install" element={<InstallGuidePage />} />

            {/* 统一用户面板外壳：/me/* 与 /pools/:poolId/* 共享固定侧边栏与顶栏 */}
            <Route element={<WorkspaceShell />}>
              <Route path="/me" element={<PersonalLayout />}>
                <Route index element={<PersonalOverviewPage />} />
                <Route path="cycles" element={<PersonalCyclesPage />} />
                <Route path="hosts" element={<PersonalHostsPage />} />
                <Route path="accounts" element={<PersonalAccountsPage />} />
                <Route path="shares" element={<PersonalSharesPage />} />
                <Route path="pools" element={<PersonalPoolsPage />} />
                <Route path="install" element={<PersonalInstallPage />} />
                <Route path="settings" element={<PersonalSettingsPage />} />
              </Route>

              <Route path="/pools/:poolId" element={<PoolLayout />}>
                <Route index element={<PoolOverviewPage />} />
                <Route path="cycles" element={<PoolCyclesPage />} />
                <Route path="members" element={<PoolMembersPage />} />
                <Route path="accounts" element={<PoolAccountsPage />} />
                <Route path="shares" element={<PoolSharesPage />} />
                <Route path="invite" element={<PoolInvitePage />} />
                <Route path="admin" element={<PoolAdminPage />} />
              </Route>
            </Route>

            {/* 兼容 v1.0 /pool/:id 路径跳转至 /pools/:id */}
            <Route path="/pool/:poolId/*" element={<LegacyPoolRedirect />} />

            <Route path="/site-admin" element={<SiteAdminLayout />}>
              <Route index element={<SiteAdminOverviewPage />} />
              <Route path="prices" element={<SiteAdminPricesPage />} />
              <Route path="spaces" element={<SiteAdminSpacesPage />} />
              <Route path="hosts" element={<SiteAdminHostsPage />} />
            </Route>

            <Route path="*" element={<NotFoundPage />} />
          </Routes>
        </Suspense>
      </SessionProvider>
    </BrowserRouter>
  );
}
