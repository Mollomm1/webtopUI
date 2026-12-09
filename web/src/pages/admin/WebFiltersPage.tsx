import { Link } from '@tanstack/react-router';
import { Eye, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useDeleteWebFilter, useWebFilters } from '@/api/network';
import type { WebFilterPolicy } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { Badge } from '@/components/ui/badge';
import { Button, buttonVariants } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative } from '@/lib/utils';
import { explainInUse, plural } from './network/helpers';
import { NetworkHeader, useNetworkAccess } from './network/NetworkHeader';

export function WebFiltersPage() {
  const filters = useWebFilters();
  const del = useDeleteWebFilter();
  const { canManage, readOnlyNote } = useNetworkAccess();
  const now = useNow(60_000);
  const [deleting, setDeleting] = useState<WebFilterPolicy | null>(null);
  const list = [...(filters.data ?? [])].sort((a, b) => a.name.localeCompare(b.name));

  return (
    <div>
      <NetworkHeader
        description={
          <>
            Web filter policies decide which sites sessions may open. Apply one with the <em>Web filter</em> setting of
            the system, a group or a workspace.{readOnlyNote}
          </>
        }
        actions={
          canManage && (
            <Link to="/admin/network/web-filters/new" className={buttonVariants()} data-testid="web-filter-create">
              <Plus aria-hidden />
              New web filter
            </Link>
          )
        }
      />
      <ErrorAlert error={filters.error} onRetry={() => void filters.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Default</TableHead>
            <TableHead>Rules</TableHead>
            <TableHead>Options</TableHead>
            <TableHead>Updated</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {filters.isPending && (
            <TableEmpty colSpan={6}>
              <Spinner label="Loading web filters…" />
            </TableEmpty>
          )}
          {filters.data && list.length === 0 && (
            <TableEmpty colSpan={6}>No web filters yet. Sessions reach the web without filtering.</TableEmpty>
          )}
          {list.map((f) => (
            <TableRow key={f.id} data-testid="row" data-id={f.id} data-name={f.name}>
              <TableCell>
                <Link
                  to="/admin/network/web-filters/$filterId"
                  params={{ filterId: f.id }}
                  className="font-medium hover:underline"
                >
                  {f.name}
                </Link>
                {f.description && <div className="max-w-md truncate text-xs text-muted-foreground">{f.description}</div>}
              </TableCell>
              <TableCell>
                {f.default_action === 'deny' ? (
                  <Badge variant="warning">Deny by default</Badge>
                ) : (
                  <Badge variant="secondary">Allow by default</Badge>
                )}
              </TableCell>
              <TableCell className="text-xs whitespace-nowrap text-muted-foreground">
                <div>
                  {plural(f.allow_domains.length, 'allowed domain')}, {plural(f.deny_domains.length, 'denied domain')}
                </div>
                <div>{plural(f.categories.length, 'blocked category', 'blocked categories')}</div>
              </TableCell>
              <TableCell>
                <div className="flex flex-wrap gap-1">
                  {f.safe_search && <Badge variant="info">Safe search</Badge>}
                  {f.inspect_tls && <Badge variant="warning">HTTPS inspection</Badge>}
                  {f.log_allowed && <Badge variant="outline">Logs allowed</Badge>}
                  {!f.safe_search && !f.inspect_tls && !f.log_allowed && (
                    <span className="text-xs text-muted-foreground">—</span>
                  )}
                </div>
              </TableCell>
              <TableCell className="whitespace-nowrap" title={formatDateTime(f.updated_at)}>
                {formatRelative(f.updated_at, now)}
              </TableCell>
              <TableCell>
                <div className="flex justify-end gap-1">
                  <Link
                    to="/admin/network/web-filters/$filterId"
                    params={{ filterId: f.id }}
                    className={buttonVariants({ variant: 'ghost', size: 'icon-sm' })}
                    title={canManage ? 'Edit' : 'View'}
                    aria-label={`${canManage ? 'Edit' : 'View'} ${f.name}`}
                    data-testid="web-filter-edit"
                  >
                    {canManage ? <Pencil /> : <Eye />}
                  </Link>
                  {canManage && (
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                      onClick={() => setDeleting(f)}
                      title="Delete"
                      aria-label={`Delete ${f.name}`}
                      data-testid="web-filter-delete"
                    >
                      <Trash2 />
                    </Button>
                  )}
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete web filter ${deleting?.name ?? ''}?`}
        description="A web filter still selected in system, group or workspace settings cannot be deleted."
        confirmLabel="Delete web filter"
        onConfirm={async () => {
          if (!deleting) return;
          await explainInUse(
            () => del.mutateAsync(deleting.id),
            'Choose another web filter (or none) in the system, group and workspace settings that use it, then delete it.',
          );
          toast.success(`Web filter ${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}
