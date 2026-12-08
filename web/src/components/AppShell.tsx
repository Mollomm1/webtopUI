import { Link, Outlet } from '@tanstack/react-router';
import { LayoutGrid, ShieldCheck } from 'lucide-react';
import type { ReactNode } from 'react';
import { BrandMark } from './BrandMark';
import { useAdminSections } from './AdminLayout';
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
  to: '/' | '/admin';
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
  const hasAdmin = useAdminSections().length > 0;
  return (
    <div className="flex min-h-full flex-col">
      <header className="sticky top-0 z-40 border-b bg-card/85 backdrop-blur supports-[backdrop-filter]:bg-card/70">
        <div className="mx-auto flex max-w-7xl items-center gap-x-4 px-4">
          <Link to="/" className="flex h-14 min-w-0 items-center" data-testid="brand">
            <BrandMark />
          </Link>
          <nav aria-label="Main" className="flex items-center gap-1">
            <NavLink to="/" testId="nav-dashboard" icon={<LayoutGrid />} exact>
              <span className="hidden sm:inline">Dashboard</span>
            </NavLink>
            {hasAdmin && (
              <NavLink to="/admin" testId="nav-admin" icon={<ShieldCheck />}>
                <span className="hidden sm:inline">Admin</span>
              </NavLink>
            )}
          </nav>
          <div className="ml-auto flex h-14 items-center">
            <UserMenu />
          </div>
        </div>
      </header>
      <main className="mx-auto w-full max-w-7xl flex-1 px-4 py-6 sm:py-8">
        <Outlet />
      </main>
    </div>
  );
}
