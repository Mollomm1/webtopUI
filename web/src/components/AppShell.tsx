import { Link, Outlet } from '@tanstack/react-router';
import { Activity, Boxes, LayoutGrid, MonitorSmartphone, Settings, Users, UsersRound } from 'lucide-react';
import type { ReactNode } from 'react';
import { useIsAdmin } from '@/lib/auth';
import { cn } from '@/lib/utils';
import { UserMenu } from './UserMenu';

const linkClass =
  'inline-flex h-8 shrink-0 items-center gap-1.5 rounded-md px-2.5 text-sm font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground [&_svg]:size-4';
const activeClass = 'bg-accent text-foreground';

function NavLink({
  to,
  testId,
  icon,
  children,
  exact,
}: {
  to: '/' | '/admin/users' | '/admin/groups' | '/admin/workspaces' | '/admin/sessions' | '/admin/settings';
  testId: string;
  icon: ReactNode;
  children: ReactNode;
  exact?: boolean;
}) {
  return (
    <Link
      to={to}
      data-testid={testId}
      className={linkClass}
      activeOptions={{ exact: !!exact }}
      activeProps={{ className: activeClass, 'aria-current': 'page' }}
    >
      {icon}
      {children}
    </Link>
  );
}

/** Header + navigation around every signed-in page except the embedded session view. */
export function AppShell() {
  const isAdmin = useIsAdmin();
  return (
    <div className="flex min-h-full flex-col">
      <header className="sticky top-0 z-40 border-b bg-card/85 backdrop-blur supports-[backdrop-filter]:bg-card/70">
        <div className="mx-auto flex max-w-7xl flex-wrap items-center gap-x-4 px-4">
          <Link to="/" className="flex h-14 items-center gap-2 font-semibold">
            <span className="flex size-8 items-center justify-center rounded-lg bg-primary text-primary-foreground">
              <MonitorSmartphone className="size-4.5" aria-hidden />
            </span>
            webtopUI
          </Link>
          <nav
            aria-label="Main"
            className="order-last -mx-4 flex w-[calc(100%+2rem)] items-center gap-1 overflow-x-auto border-t px-4 py-2 md:order-none md:mx-0 md:w-auto md:border-0 md:px-0 md:py-0"
          >
            <NavLink to="/" testId="nav-dashboard" icon={<LayoutGrid />} exact>
              Dashboard
            </NavLink>
            {isAdmin && (
              <>
                <span className="mx-2 h-5 w-px shrink-0 bg-border" aria-hidden />
                <span className="mr-1 shrink-0 text-xs font-medium tracking-wide text-muted-foreground uppercase">
                  Admin
                </span>
                <NavLink to="/admin/users" testId="nav-admin-users" icon={<Users />}>
                  Users
                </NavLink>
                <NavLink to="/admin/groups" testId="nav-admin-groups" icon={<UsersRound />}>
                  Groups
                </NavLink>
                <NavLink to="/admin/workspaces" testId="nav-admin-workspaces" icon={<Boxes />}>
                  Workspaces
                </NavLink>
                <NavLink to="/admin/sessions" testId="nav-admin-sessions" icon={<Activity />}>
                  Sessions
                </NavLink>
                <NavLink to="/admin/settings" testId="nav-admin-settings" icon={<Settings />}>
                  Settings
                </NavLink>
              </>
            )}
          </nav>
          <div className="ml-auto flex h-14 items-center">
            <UserMenu />
          </div>
        </div>
      </header>
      <main className={cn('mx-auto w-full max-w-7xl flex-1 px-4 py-6 sm:py-8')}>
        <Outlet />
      </main>
    </div>
  );
}
