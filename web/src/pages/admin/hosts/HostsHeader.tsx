import { Link } from '@tanstack/react-router';
import type { ReactNode } from 'react';
import { PageHeader } from '@/components/PageHeader';
import { useCan } from '@/lib/auth';
import { cn } from '@/lib/utils';

const TABS = [
  { to: '/admin/hosts', label: 'Hosts', testId: 'hosts-tab-hosts', manageOnly: false },
  { to: '/admin/hosts/zones', label: 'Zones', testId: 'hosts-tab-zones', manageOnly: false },
  { to: '/admin/hosts/autoscaling', label: 'Autoscaling', testId: 'hosts-tab-autoscaling', manageOnly: false },
  { to: '/admin/hosts/join-tokens', label: 'Join tokens', testId: 'hosts-tab-join-tokens', manageOnly: true },
] as const;

/** hosts.manage edits; hosts.view only looks. */
export function useHostsAccess() {
  const canManage = useCan()('hosts.manage');
  return { canManage, readOnlyNote: canManage ? '' : ' Read-only: you do not have the hosts.manage permission.' };
}

/** Title, description and the Hosts / Zones / Autoscaling / Join tokens tabs. */
export function HostsHeader({ description, actions }: { description: ReactNode; actions?: ReactNode }) {
  const { canManage } = useHostsAccess();
  return (
    <>
      <PageHeader title="Hosts" description={description} actions={actions} />
      <nav
        aria-label="Hosts"
        className="mb-6 inline-flex h-9 w-fit max-w-full items-center overflow-x-auto rounded-lg bg-muted p-1 text-muted-foreground"
      >
        {TABS.filter((t) => canManage || !t.manageOnly).map((t) => (
          <Link
            key={t.to}
            to={t.to}
            data-testid={t.testId}
            activeOptions={{ exact: true }}
            className={cn(
              'inline-flex h-full shrink-0 items-center justify-center rounded-md px-3 text-sm font-medium whitespace-nowrap transition-colors',
              'outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50',
            )}
            activeProps={{ className: 'bg-card text-foreground shadow-sm', 'aria-current': 'page' }}
          >
            {t.label}
          </Link>
        ))}
      </nav>
    </>
  );
}
