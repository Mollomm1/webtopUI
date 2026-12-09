import {
  createRootRoute,
  createRoute,
  createRouter,
  lazyRouteComponent,
  Outlet,
  type RouteComponent,
} from '@tanstack/react-router';
import { AdminIndexRedirect, AdminLayout } from '@/components/AdminLayout';
import { AppShell } from '@/components/AppShell';
import { AuthGate } from '@/components/AuthGate';
import { BrandingEffect } from '@/components/BrandingEffect';
import { Toaster } from '@/components/ui/toaster';
import { AccountIndexRedirect } from '@/pages/account/AccountIndexRedirect';
import { AccountSecurityPage } from '@/pages/account/AccountSecurityPage';
import { AccountStoragePage } from '@/pages/account/AccountStoragePage';
import { ProfilesPage } from '@/pages/account/ProfilesPage';
import { DashboardPage } from '@/pages/DashboardPage';
import { LoginRedirectPage } from '@/pages/LoginRedirectPage';
import { NotFoundPage } from '@/pages/NotFoundPage';
import { SessionViewPage } from '@/pages/SessionViewPage';
import { SharePage } from '@/pages/SharePage';

/* Admin pages and the API reference load on demand, keeping the user-facing bundle small. */
const AdminDashboardPage = lazyRouteComponent(() => import('@/pages/admin/AdminDashboardPage'), 'AdminDashboardPage');
const AdminSessionDetailPage = lazyRouteComponent(() => import('@/pages/admin/AdminSessionDetailPage'), 'AdminSessionDetailPage');
const AdminSessionsPage = lazyRouteComponent(() => import('@/pages/admin/AdminSessionsPage'), 'AdminSessionsPage');
const ApiKeysPage = lazyRouteComponent(() => import('@/pages/admin/ApiKeysPage'), 'ApiKeysPage');
const AuditPage = lazyRouteComponent(() => import('@/pages/admin/AuditPage'), 'AuditPage');
const AuthProviderEditPage = lazyRouteComponent(() => import('@/pages/admin/AuthProviderEditPage'), 'AuthProviderEditPage');
const AuthProvidersPage = lazyRouteComponent(() => import('@/pages/admin/AuthProvidersPage'), 'AuthProvidersPage');
const AutoscalingPage = lazyRouteComponent(() => import('@/pages/admin/AutoscalingPage'), 'AutoscalingPage');
const EgressGatewayEditPage = lazyRouteComponent(() => import('@/pages/admin/EgressGatewayEditPage'), 'EgressGatewayEditPage');
const EgressGatewaysPage = lazyRouteComponent(() => import('@/pages/admin/EgressGatewaysPage'), 'EgressGatewaysPage');
const GroupEditPage = lazyRouteComponent(() => import('@/pages/admin/GroupEditPage'), 'GroupEditPage');
const GroupsPage = lazyRouteComponent(() => import('@/pages/admin/GroupsPage'), 'GroupsPage');
const HostDetailPage = lazyRouteComponent(() => import('@/pages/admin/HostDetailPage'), 'HostDetailPage');
const HostsPage = lazyRouteComponent(() => import('@/pages/admin/HostsPage'), 'HostsPage');
const JoinTokensPage = lazyRouteComponent(() => import('@/pages/admin/JoinTokensPage'), 'JoinTokensPage');
const LogForwardingPage = lazyRouteComponent(() => import('@/pages/admin/LogForwardingPage'), 'LogForwardingPage');
const NetworkIndexRedirect = lazyRouteComponent(() => import('@/pages/admin/network/NetworkHeader'), 'NetworkIndexRedirect');
const RecordingDetailPage = lazyRouteComponent(() => import('@/pages/admin/RecordingDetailPage'), 'RecordingDetailPage');
const RecordingsPage = lazyRouteComponent(() => import('@/pages/admin/RecordingsPage'), 'RecordingsPage');
const RecordingStoragePage = lazyRouteComponent(() => import('@/pages/admin/RecordingStoragePage'), 'RecordingStoragePage');
const RegistryPage = lazyRouteComponent(() => import('@/pages/admin/RegistryPage'), 'RegistryPage');
const ReportsPage = lazyRouteComponent(() => import('@/pages/admin/ReportsPage'), 'ReportsPage');
const RoleEditPage = lazyRouteComponent(() => import('@/pages/admin/RoleEditPage'), 'RoleEditPage');
const RolesPage = lazyRouteComponent(() => import('@/pages/admin/RolesPage'), 'RolesPage');
const SettingsPage = lazyRouteComponent(() => import('@/pages/admin/SettingsPage'), 'SettingsPage');
const StagingPage = lazyRouteComponent(() => import('@/pages/admin/StagingPage'), 'StagingPage');
const StoragePage = lazyRouteComponent(() => import('@/pages/admin/StoragePage'), 'StoragePage');
const UsersPage = lazyRouteComponent(() => import('@/pages/admin/UsersPage'), 'UsersPage');
const WebCategoriesPage = lazyRouteComponent(() => import('@/pages/admin/WebCategoriesPage'), 'WebCategoriesPage');
const WebFilterEditPage = lazyRouteComponent(() => import('@/pages/admin/WebFilterEditPage'), 'WebFilterEditPage');
const WebFiltersPage = lazyRouteComponent(() => import('@/pages/admin/WebFiltersPage'), 'WebFiltersPage');
const WorkspaceEditPage = lazyRouteComponent(() => import('@/pages/admin/WorkspaceEditPage'), 'WorkspaceEditPage');
const WorkspacesPage = lazyRouteComponent(() => import('@/pages/admin/WorkspacesPage'), 'WorkspacesPage');
const ZonesPage = lazyRouteComponent(() => import('@/pages/admin/ZonesPage'), 'ZonesPage');
const ApiDocsPage = lazyRouteComponent(() => import('@/pages/ApiDocsPage'), 'ApiDocsPage');

/*
 * Code-based route tree:
 *
 *   __root               Branding + toaster
 *   ├─ /share            Share-link landing (public, outside the gate)
 *   └─ _gate             AuthGate (setup / login / forced password change / forced 2FA enrolment)
 *      ├─ _app           AppShell (header + nav)
 *      │  ├─ /           Dashboard
 *      │  ├─ /account (→ security), /account/security,
 *      │  │  /account/profiles, /account/storage, /api-docs
 *      │  └─ /admin      AdminLayout (section nav + permission guard)
 *      │     ├─ dashboard, reports
 *      │     ├─ users, groups, groups/new, groups/$groupId, roles, roles/new, roles/$roleId
 *      │     ├─ auth-providers, auth-providers/new/$kind, auth-providers/$providerId, api-keys
 *      │     ├─ workspaces, workspaces/new, workspaces/registry, workspaces/staging, workspaces/$workspaceId
 *      │     ├─ sessions, sessions/$sessionId, recordings, recordings/storage, recordings/$recordingId
 *      │     ├─ hosts, hosts/zones, hosts/autoscaling, hosts/join-tokens, hosts/$hostId
 *      │     ├─ storage (providers and mappings)
 *      │     ├─ network → network/web-filters (+ new, $filterId), network/categories,
 *      │     │  network/gateways (+ new, $gatewayId)
 *      │     ├─ audit, log-forwarding
 *      │     └─ settings
 *      ├─ /sessions/$id  Embedded session view (full viewport, no shell)
 *      └─ /login         Continue to ?next= once signed in
 */

const rootRoute = createRootRoute({
  component: () => (
    <>
      <BrandingEffect />
      <Outlet />
      <Toaster />
    </>
  ),
  notFoundComponent: NotFoundPage,
});

const shareRoute = createRoute({ getParentRoute: () => rootRoute, path: '/share', component: SharePage });

const gateRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: '_gate',
  component: () => (
    <AuthGate>
      <Outlet />
    </AuthGate>
  ),
});

const appRoute = createRoute({ getParentRoute: () => gateRoute, id: '_app', component: AppShell });

const dashboardRoute = createRoute({ getParentRoute: () => appRoute, path: '/', component: DashboardPage });
const securityRoute = createRoute({
  getParentRoute: () => appRoute,
  path: 'account/security',
  component: AccountSecurityPage,
});
const profilesRoute = createRoute({ getParentRoute: () => appRoute, path: 'account/profiles', component: ProfilesPage });
const accountIndexRoute = createRoute({ getParentRoute: () => appRoute, path: 'account', component: AccountIndexRedirect });
const accountStorageRoute = createRoute({
  getParentRoute: () => appRoute,
  path: 'account/storage',
  component: AccountStoragePage,
});
const apiDocsRoute = createRoute({ getParentRoute: () => appRoute, path: 'api-docs', component: ApiDocsPage });

const adminRoute = createRoute({ getParentRoute: () => appRoute, path: 'admin', component: AdminLayout });

const admin = <P extends string>(path: P, component: RouteComponent) =>
  createRoute({ getParentRoute: () => adminRoute, path, component });

const adminIndexRoute = admin('/', AdminIndexRedirect);
const adminDashboardRoute = admin('dashboard', AdminDashboardPage);
const adminReportsRoute = admin('reports', ReportsPage);
const adminUsersRoute = admin('users', UsersPage);
const adminGroupsRoute = admin('groups', GroupsPage);
const adminGroupNewRoute = admin('groups/new', GroupEditPage);
const adminGroupEditRoute = admin('groups/$groupId', GroupEditPage);
const adminRolesRoute = admin('roles', RolesPage);
const adminRoleNewRoute = admin('roles/new', RoleEditPage);
const adminRoleEditRoute = admin('roles/$roleId', RoleEditPage);
const adminProvidersRoute = admin('auth-providers', AuthProvidersPage);
const adminProviderNewRoute = admin('auth-providers/new/$kind', AuthProviderEditPage);
const adminProviderEditRoute = admin('auth-providers/$providerId', AuthProviderEditPage);
const adminApiKeysRoute = admin('api-keys', ApiKeysPage);
const adminWorkspacesRoute = admin('workspaces', WorkspacesPage);
const adminWorkspaceNewRoute = admin('workspaces/new', WorkspaceEditPage);
const adminRegistryRoute = admin('workspaces/registry', RegistryPage);
const adminStagingRoute = admin('workspaces/staging', StagingPage);
const adminWorkspaceEditRoute = admin('workspaces/$workspaceId', WorkspaceEditPage);
const adminSessionsRoute = admin('sessions', AdminSessionsPage);
const adminSessionDetailRoute = admin('sessions/$sessionId', AdminSessionDetailPage);
const adminRecordingsRoute = admin('recordings', RecordingsPage);
const adminRecordingStorageRoute = admin('recordings/storage', RecordingStoragePage);
const adminRecordingDetailRoute = admin('recordings/$recordingId', RecordingDetailPage);
const adminHostsRoute = admin('hosts', HostsPage);
const adminZonesRoute = admin('hosts/zones', ZonesPage);
const adminAutoscalingRoute = admin('hosts/autoscaling', AutoscalingPage);
const adminJoinTokensRoute = admin('hosts/join-tokens', JoinTokensPage);
const adminHostDetailRoute = admin('hosts/$hostId', HostDetailPage);
const adminStorageRoute = admin('storage', StoragePage);
const adminNetworkRoute = admin('network', NetworkIndexRedirect);
const adminWebFiltersRoute = admin('network/web-filters', WebFiltersPage);
const adminWebFilterNewRoute = admin('network/web-filters/new', WebFilterEditPage);
const adminWebFilterEditRoute = admin('network/web-filters/$filterId', WebFilterEditPage);
const adminWebCategoriesRoute = admin('network/categories', WebCategoriesPage);
const adminGatewaysRoute = admin('network/gateways', EgressGatewaysPage);
const adminGatewayNewRoute = admin('network/gateways/new', EgressGatewayEditPage);
const adminGatewayEditRoute = admin('network/gateways/$gatewayId', EgressGatewayEditPage);
const adminAuditRoute = admin('audit', AuditPage);
const adminLogForwardingRoute = admin('log-forwarding', LogForwardingPage);
const adminSettingsRoute = admin('settings', SettingsPage);

const sessionViewRoute = createRoute({
  getParentRoute: () => gateRoute,
  path: '/sessions/$id',
  component: SessionViewPage,
});

const loginRoute = createRoute({
  getParentRoute: () => gateRoute,
  path: '/login',
  component: LoginRedirectPage,
});

const routeTree = rootRoute.addChildren([
  shareRoute,
  gateRoute.addChildren([
    appRoute.addChildren([
      dashboardRoute,
      accountIndexRoute,
      securityRoute,
      profilesRoute,
      accountStorageRoute,
      apiDocsRoute,
      adminRoute.addChildren([
        adminIndexRoute,
        adminDashboardRoute,
        adminReportsRoute,
        adminUsersRoute,
        adminGroupsRoute,
        adminGroupNewRoute,
        adminGroupEditRoute,
        adminRolesRoute,
        adminRoleNewRoute,
        adminRoleEditRoute,
        adminProvidersRoute,
        adminProviderNewRoute,
        adminProviderEditRoute,
        adminApiKeysRoute,
        adminWorkspacesRoute,
        adminWorkspaceNewRoute,
        adminRegistryRoute,
        adminStagingRoute,
        adminWorkspaceEditRoute,
        adminSessionsRoute,
        adminSessionDetailRoute,
        adminRecordingsRoute,
        adminRecordingStorageRoute,
        adminRecordingDetailRoute,
        adminHostsRoute,
        adminZonesRoute,
        adminAutoscalingRoute,
        adminJoinTokensRoute,
        adminHostDetailRoute,
        adminStorageRoute,
        adminNetworkRoute,
        adminWebFiltersRoute,
        adminWebFilterNewRoute,
        adminWebFilterEditRoute,
        adminWebCategoriesRoute,
        adminGatewaysRoute,
        adminGatewayNewRoute,
        adminGatewayEditRoute,
        adminAuditRoute,
        adminLogForwardingRoute,
        adminSettingsRoute,
      ]),
    ]),
    sessionViewRoute,
    loginRoute,
  ]),
]);

export const router = createRouter({
  routeTree,
  defaultPreload: false,
  scrollRestoration: true,
});

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router;
  }
}
