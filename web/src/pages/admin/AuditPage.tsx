import { ChevronRight, RefreshCw } from 'lucide-react';
import { Fragment, useState } from 'react';
import type { AuditFilters } from '@/api/keys';
import { useAudit } from '@/api/adminPlatform';
import type { AuditEntry } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { PageHeader } from '@/components/PageHeader';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useDebounced } from '@/lib/useDebounced';
import { cn, formatDateTime } from '@/lib/utils';

/** Common action prefixes, offered as suggestions. */
const ACTION_PREFIXES = [
  'auth.',
  'user.',
  'group.',
  'role.',
  'auth_provider.',
  'api_key.',
  'workspace.',
  'session.',
  'share.',
  'desktop.',
  'settings.',
  'mapping.',
];

export function AuditPage() {
  const [filters, setFilters] = useState<AuditFilters>({});
  const debounced = useDebounced(filters, 350);
  const clean: AuditFilters = {
    action: debounced.action?.trim() || undefined,
    actor: debounced.actor?.trim() || undefined,
    target: debounced.target?.trim() || undefined,
  };
  const audit = useAudit(clean);
  const entries = audit.data?.pages.flatMap((p) => p.items) ?? [];
  const filtered = !!(clean.action || clean.actor || clean.target);

  const set = (key: keyof AuditFilters) => (e: { target: { value: string } }) =>
    setFilters((f) => ({ ...f, [key]: e.target.value }));

  return (
    <div>
      <PageHeader
        title="Audit log"
        description="Who did what: sign-ins, admin changes, session actions, shares, shadowing and desktop transfers."
        actions={
          <Button variant="outline" onClick={() => void audit.refetch()} loading={audit.isRefetching}>
            {!audit.isRefetching && <RefreshCw aria-hidden />}
            Refresh
          </Button>
        }
      />
      <div className="mb-4 grid gap-3 sm:grid-cols-3">
        <FormField label="Action starts with" htmlFor="audit-action">
          <Input
            id="audit-action"
            list="audit-action-prefixes"
            placeholder="e.g. session."
            spellCheck={false}
            autoCapitalize="none"
            className="font-mono"
            value={filters.action ?? ''}
            onChange={set('action')}
            data-testid="audit-filter-action"
          />
          <datalist id="audit-action-prefixes">
            {ACTION_PREFIXES.map((p) => (
              <option key={p} value={p} />
            ))}
          </datalist>
        </FormField>
        <FormField label="Actor" htmlFor="audit-actor">
          <Input
            id="audit-actor"
            placeholder="Username"
            value={filters.actor ?? ''}
            onChange={set('actor')}
            data-testid="audit-filter-actor"
          />
        </FormField>
        <FormField label="Target contains" htmlFor="audit-target">
          <Input
            id="audit-target"
            placeholder="User, workspace or session"
            value={filters.target ?? ''}
            onChange={set('target')}
            data-testid="audit-filter-target"
          />
        </FormField>
      </div>
      <ErrorAlert error={audit.error} onRetry={() => void audit.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead className="w-8" />
            <TableHead>Time</TableHead>
            <TableHead>Actor</TableHead>
            <TableHead>Action</TableHead>
            <TableHead>Target</TableHead>
            <TableHead>IP</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {audit.isPending && (
            <TableEmpty colSpan={6}>
              <Spinner label="Loading audit log…" />
            </TableEmpty>
          )}
          {audit.data && entries.length === 0 && (
            <TableEmpty colSpan={6}>{filtered ? 'No entries match the filters.' : 'No entries yet.'}</TableEmpty>
          )}
          {entries.map((e) => (
            <AuditRow key={e.id} entry={e} />
          ))}
        </TableBody>
      </Table>
      {audit.hasNextPage && (
        <div className="mt-4 flex justify-center">
          <Button
            variant="outline"
            loading={audit.isFetchingNextPage}
            onClick={() => void audit.fetchNextPage()}
            data-testid="audit-load-more"
          >
            Load older entries
          </Button>
        </div>
      )}
    </div>
  );
}

function AuditRow({ entry: e }: { entry: AuditEntry }) {
  const [open, setOpen] = useState(false);
  const hasData = Object.keys(e.data ?? {}).length > 0;
  return (
    <Fragment>
      <TableRow data-testid="audit-row" data-action={e.action} className={cn(open && 'border-b-0')}>
        <TableCell className="py-1.5">
          {hasData && (
            <Button
              size="icon-sm"
              variant="ghost"
              aria-expanded={open}
              aria-label={open ? 'Hide details' : 'Show details'}
              onClick={() => setOpen((o) => !o)}
              data-testid="audit-expand"
            >
              <ChevronRight className={cn('transition-transform', open && 'rotate-90')} />
            </Button>
          )}
        </TableCell>
        <TableCell className="whitespace-nowrap tabular-nums">{formatDateTime(e.ts)}</TableCell>
        <TableCell className="font-medium">{e.actor_name || <span className="text-muted-foreground">system</span>}</TableCell>
        <TableCell className="font-mono text-xs">{e.action}</TableCell>
        <TableCell className="max-w-72 truncate" title={e.target}>
          {e.target || <span className="text-muted-foreground">—</span>}
        </TableCell>
        <TableCell className="font-mono text-xs">{e.ip || <span className="text-muted-foreground">—</span>}</TableCell>
      </TableRow>
      {open && (
        <TableRow>
          <TableCell />
          <TableCell colSpan={5} className="pt-0">
            <pre className="max-h-80 overflow-auto rounded-md bg-muted/60 p-3 font-mono text-xs" data-testid="audit-data">
              {JSON.stringify(e.data, null, 2)}
            </pre>
          </TableCell>
        </TableRow>
      )}
    </Fragment>
  );
}
