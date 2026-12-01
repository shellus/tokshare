import { lazy, Suspense } from 'react';
import { BrowserRouter, Link, Route, Routes } from 'react-router-dom';
import { Button } from '@mantine/core';
import { SessionProvider } from './context/SessionContext';
import { EmptyState, PanelSkeleton } from './components/States';

const EntryPage = lazy(() => import('./pages/EntryPage'));
const InstallGuidePage = lazy(() => import('./pages/InstallGuidePage'));

const PersonalLayout = lazy(() => import('./pages/personal/PersonalLayout'));
const PersonalOverviewPage = lazy(() => import('./pages/personal/PersonalOverviewPage'));
const PersonalCyclesPage = lazy(() => import('./pages/personal/PersonalCyclesPage'));
const PersonalHostsPage = lazy(() => import('./pages/personal/PersonalHostsPage'));
const PersonalAccountsPage = lazy(() => import('./pages/personal/PersonalAccountsPage'));
const PersonalSharesPage = lazy(() => import('./pages/personal/PersonalSharesPage'));
const PersonalSettingsPage = lazy(() => import('./pages/personal/PersonalSettingsPage'));

const PoolLayout = lazy(() => import('./pages/pool/PoolLayout'));
const PoolOverviewPage = lazy(() => import('./pages/pool/PoolOverviewPage'));
const PoolCyclesPage = lazy(() => import('./pages/pool/PoolCyclesPage'));
const PoolMembersPage = lazy(() => import('./pages/pool/PoolMembersPage'));
const PoolAccountsPage = lazy(() => import('./pages/pool/PoolAccountsPage'));
const PoolSharesPage = lazy(() => import('./pages/pool/PoolSharesPage'));
const PoolAdminPage = lazy(() => import('./pages/pool/PoolAdminPage'));

const SiteAdminLayout = lazy(() => import('./pages/site-admin/SiteAdminLayout'));
const SiteAdminOverviewPage = lazy(() => import('./pages/site-admin/SiteAdminOverviewPage'));
const SiteAdminPricesPage = lazy(() => import('./pages/site-admin/SiteAdminPricesPage'));
const SiteAdminSpacesPage = lazy(() => import('./pages/site-admin/SiteAdminSpacesPage'));

function RouteFallback() {
  return (
    <div style={{ maxWidth: 960, margin: '28px auto', padding: '0 16px' }}>
      <PanelSkeleton rows={5} />
    </div>
  );
}

function NotFoundPage() {
  return (
    <div style={{ maxWidth: 520, margin: '80px auto', padding: '0 16px' }}>
      <EmptyState
        title="页面不存在（404）"
        description="检查路径是否正确，或返回入口页重新进入空间。"
        action={
          <Button component={Link} to="/" size="xs">
            返回入口页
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
            <Route path="/" element={<EntryPage />} />
            <Route path="/install" element={<InstallGuidePage />} />

            <Route path="/me" element={<PersonalLayout />}>
              <Route index element={<PersonalOverviewPage />} />
              <Route path="cycles" element={<PersonalCyclesPage />} />
              <Route path="hosts" element={<PersonalHostsPage />} />
              <Route path="accounts" element={<PersonalAccountsPage />} />
              <Route path="shares" element={<PersonalSharesPage />} />
              <Route path="settings" element={<PersonalSettingsPage />} />
            </Route>

            <Route path="/pool/:poolId" element={<PoolLayout />}>
              <Route index element={<PoolOverviewPage />} />
              <Route path="cycles" element={<PoolCyclesPage />} />
              <Route path="members" element={<PoolMembersPage />} />
              <Route path="accounts" element={<PoolAccountsPage />} />
              <Route path="shares" element={<PoolSharesPage />} />
              <Route path="admin" element={<PoolAdminPage />} />
            </Route>

            <Route path="/site-admin" element={<SiteAdminLayout />}>
              <Route index element={<SiteAdminOverviewPage />} />
              <Route path="prices" element={<SiteAdminPricesPage />} />
              <Route path="spaces" element={<SiteAdminSpacesPage />} />
            </Route>

            <Route path="*" element={<NotFoundPage />} />
          </Routes>
        </Suspense>
      </SessionProvider>
    </BrowserRouter>
  );
}
