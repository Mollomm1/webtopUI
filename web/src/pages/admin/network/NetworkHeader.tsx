import { Link, Navigate } from '@tanstack/react-router';
import type { ReactNode } from 'react';
import { PageHeader } from '@/components/PageHeader';
import { useCan } from '@/lib/auth';
import { cn } from '@/lib/utils';

const TABS = [
  { to: '/admin/network/web-filters', label: 'Web filters', testId: 'network-tab-web-filters' },
  { to: '/admin/network/categories', label: 'Categories', testId: 'network-tab-categories' },
  { to: '/admin/network/gateways', label: 'Egress gateways', testId: 'network-tab-gateways' },
] as const;

/** /admin/network: open the first tab. */
export function NetworkIndexRedirect() {
  return <Navigate to="/admin/network/web-filters" replace />;
}

/** network.manage edits; settings.view (and the other readers) only look. */
export function useNetworkAccess() {
  const canManage = useCan()('network.manage');
  return { canManage, readOnlyNote: canManage ? '' : ' Read-only: you do not have the network.manage permission.' };
}

/** Title, description and the Web filters / Categories / Egress gateways tabs. */
export function NetworkHeader({ description, actions }: { description: ReactNode; actions?: ReactNode }) {
  return (
    <>
      <PageHeader title="Network" description={description} actions={actions} />
      <nav
        aria-label="Network"
        className="mb-6 inline-flex h-9 w-fit max-w-full items-center overflow-x-auto rounded-lg bg-muted p-1 text-muted-foreground"
      >
        {TABS.map((t) => (
          <Link
            key={t.to}
            to={t.to}
            data-testid={t.testId}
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
