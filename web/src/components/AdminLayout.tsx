import { Link, Navigate, Outlet, useLocation } from '@tanstack/react-router';
import { ShieldAlert } from 'lucide-react';
import { buttonVariants } from '@/components/ui/button';
import { ADMIN_SECTIONS, sectionForPath, type AdminSection } from '@/lib/adminSections';
import { useCan } from '@/lib/auth';
import { cn } from '@/lib/utils';

/** Admin sections the signed-in user may open. */
export function useAdminSections(): AdminSection[] {
  const can = useCan();
  return ADMIN_SECTIONS.filter((s) => can(s.permission) || !!s.readPermissions?.some(can));
}

function NoAccess({ title, text }: { title: string; text: string }) {
  return (
    <div className="mx-auto flex max-w-md flex-col items-center gap-3 py-16 text-center">
      <ShieldAlert className="size-10 text-muted-foreground" aria-hidden />
      <h1 className="text-xl font-semibold">{title}</h1>
      <p className="text-sm text-muted-foreground">{text}</p>
      <Link to="/" className={buttonVariants({ variant: 'outline' })}>
        Back to dashboard
      </Link>
    </div>
  );
}

/** /admin: open the first section the user may see. */
export function AdminIndexRedirect() {
  const sections = useAdminSections();
  if (sections.length === 0) return null; // AdminLayout shows the no-access screen
  return <Navigate to={sections[0].to} replace />;
}

const GROUPS = ['Overview', 'Access', 'Resources', 'System'] as const;

/** Section navigation for /admin/* and a permission guard for the current section. */
export function AdminLayout() {
  const sections = useAdminSections();
  const { pathname } = useLocation();

  if (sections.length === 0) {
    return <NoAccess title="Administrators only" text="Your account does not have access to the admin console." />;
  }
  const current = sectionForPath(pathname);
  const allowed = !current || sections.includes(current);

  return (
    <div className="flex flex-col gap-6 md:flex-row">
      <nav
        aria-label="Admin"
        className="-mx-4 flex shrink-0 gap-1 overflow-x-auto border-b px-4 pb-2 md:mx-0 md:w-52 md:flex-col md:overflow-visible md:border-0 md:px-0 md:pb-0"
      >
        {GROUPS.map((group) => {
          const items = sections.filter((s) => s.group === group);
          if (items.length === 0) return null;
          return (
            <div key={group} className="flex shrink-0 gap-1 md:mb-3 md:flex-col">
              <span className="hidden px-2.5 pb-1 text-[11px] font-medium tracking-wide text-muted-foreground uppercase md:block">
                {group}
              </span>
              {items.map((s) => (
                <Link
                  key={s.to}
                  to={s.to}
                  data-testid={s.testId}
                  className={cn(
                    'inline-flex h-8 shrink-0 items-center gap-2 rounded-md px-2.5 text-sm font-medium text-muted-foreground transition-colors',
                    'hover:bg-accent hover:text-foreground [&_svg]:size-4',
                  )}
                  activeProps={{ className: 'bg-accent text-foreground', 'aria-current': 'page' }}
                >
                  <s.icon aria-hidden />
                  {s.label}
                </Link>
              ))}
            </div>
          );
        })}
      </nav>
      <div className="min-w-0 flex-1">
        {allowed ? (
          <Outlet />
        ) : (
          <NoAccess title="No access" text={`Your account does not have the ${current?.permission} permission.`} />
        )}
      </div>
    </div>
  );
}
