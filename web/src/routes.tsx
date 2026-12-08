import { createRootRoute, createRoute, createRouter, Outlet, redirect } from '@tanstack/react-router';
import { AdminLayout } from '@/components/AdminLayout';
import { AppShell } from '@/components/AppShell';
import { AuthGate } from '@/components/AuthGate';
import { Toaster } from '@/components/ui/toaster';
import { AdminSessionsPage } from '@/pages/admin/AdminSessionsPage';
import { GroupEditPage } from '@/pages/admin/GroupEditPage';
import { GroupsPage } from '@/pages/admin/GroupsPage';
import { RegistryPage } from '@/pages/admin/RegistryPage';
import { SettingsPage } from '@/pages/admin/SettingsPage';
import { UsersPage } from '@/pages/admin/UsersPage';
import { WorkspaceEditPage } from '@/pages/admin/WorkspaceEditPage';
import { WorkspacesPage } from '@/pages/admin/WorkspacesPage';
import { DashboardPage } from '@/pages/DashboardPage';
import { LoginRedirectPage } from '@/pages/LoginRedirectPage';
import { NotFoundPage } from '@/pages/NotFoundPage';
import { SessionViewPage } from '@/pages/SessionViewPage';

/*
 * Code-based route tree:
 *
 *   __root            AuthGate (setup / login / forced password change)
 *   ├─ _app           AppShell (header + nav)
 *   │  ├─ /           Dashboard
 *   │  └─ /admin      AdminLayout (role guard)
 *   │     ├─ users, groups, groups/new, groups/$groupId
 *   │     ├─ workspaces, workspaces/new, workspaces/registry, workspaces/$workspaceId
 *   │     └─ sessions, settings
 *   ├─ /sessions/$id  Embedded session view (full viewport, no shell)
 *   └─ /login         Continue to ?next= once signed in
 */

const rootRoute = createRootRoute({
  component: () => (
    <>
      <AuthGate>
        <Outlet />
      </AuthGate>
      <Toaster />
    </>
  ),
  notFoundComponent: NotFoundPage,
});

const appRoute = createRoute({ getParentRoute: () => rootRoute, id: '_app', component: AppShell });

const dashboardRoute = createRoute({ getParentRoute: () => appRoute, path: '/', component: DashboardPage });

const adminRoute = createRoute({ getParentRoute: () => appRoute, path: 'admin', component: AdminLayout });

const adminIndexRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: '/',
  beforeLoad: () => {
    throw redirect({ to: '/admin/users', replace: true });
  },
});

const adminUsersRoute = createRoute({ getParentRoute: () => adminRoute, path: 'users', component: UsersPage });
const adminGroupsRoute = createRoute({ getParentRoute: () => adminRoute, path: 'groups', component: GroupsPage });
const adminGroupNewRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: 'groups/new',
  component: GroupEditPage,
});
const adminGroupEditRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: 'groups/$groupId',
  component: GroupEditPage,
});
const adminWorkspacesRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: 'workspaces',
  component: WorkspacesPage,
});
const adminWorkspaceNewRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: 'workspaces/new',
  component: WorkspaceEditPage,
});
const adminRegistryRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: 'workspaces/registry',
  component: RegistryPage,
});
const adminWorkspaceEditRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: 'workspaces/$workspaceId',
  component: WorkspaceEditPage,
});
const adminSessionsRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: 'sessions',
  component: AdminSessionsPage,
});
const adminSettingsRoute = createRoute({
  getParentRoute: () => adminRoute,
  path: 'settings',
  component: SettingsPage,
});

const sessionViewRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/sessions/$id',
  component: SessionViewPage,
});

const loginRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/login',
  component: LoginRedirectPage,
});

const routeTree = rootRoute.addChildren([
  appRoute.addChildren([
    dashboardRoute,
    adminRoute.addChildren([
      adminIndexRoute,
      adminUsersRoute,
      adminGroupsRoute,
      adminGroupNewRoute,
      adminGroupEditRoute,
      adminWorkspacesRoute,
      adminWorkspaceNewRoute,
      adminRegistryRoute,
      adminWorkspaceEditRoute,
      adminSessionsRoute,
      adminSettingsRoute,
    ]),
  ]),
  sessionViewRoute,
  loginRoute,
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
