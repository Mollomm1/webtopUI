import { Link } from '@tanstack/react-router';
import { Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useGroups } from '@/api/admin';
import { useDeleteRole, useRoles } from '@/api/adminAccess';
import type { Role } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { Badge } from '@/components/ui/badge';
import { Button, buttonVariants } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useCan } from '@/lib/auth';
import { toast } from '@/lib/toast';

export function RolesPage() {
  const roles = useRoles();
  const groups = useGroups();
  const canManage = useCan()('roles.manage');
  const del = useDeleteRole();
  const [deleting, setDeleting] = useState<Role | null>(null);

  const groupName = new Map((groups.data ?? []).map((g) => [g.id, g.name]));
  const list = [...(roles.data ?? [])].sort(
    (a, b) => Number(b.is_system) - Number(a.is_system) || a.name.localeCompare(b.name),
  );

  return (
    <div>
      <PageHeader
        title="Roles"
        description="A role is a set of administrative permissions. Bind it to groups: their members get the permissions."
        actions={
          canManage && (
            <Link to="/admin/roles/new" className={buttonVariants()} data-testid="role-create">
              <Plus aria-hidden />
              New role
            </Link>
          )
        }
      />
      <ErrorAlert error={roles.error} onRetry={() => void roles.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Permissions</TableHead>
            <TableHead>Groups</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {roles.isPending && (
            <TableEmpty colSpan={4}>
              <Spinner label="Loading roles…" />
            </TableEmpty>
          )}
          {roles.data && list.length === 0 && <TableEmpty colSpan={4}>No roles yet.</TableEmpty>}
          {list.map((r) => (
            <TableRow key={r.id} data-testid="row" data-id={r.id} data-name={r.name}>
              <TableCell>
                <div className="flex flex-wrap items-center gap-1.5">
                  <Link to="/admin/roles/$roleId" params={{ roleId: r.id }} className="font-medium hover:underline">
                    {r.name}
                  </Link>
                  {r.is_system && <Badge variant="info">Built-in</Badge>}
                </div>
                {r.description && <div className="max-w-md truncate text-xs text-muted-foreground">{r.description}</div>}
              </TableCell>
              <TableCell>
                {r.permissions.includes('*') ? (
                  <Badge variant="warning">All permissions</Badge>
                ) : (
                  <span className="tabular-nums">{r.permissions.length}</span>
                )}
              </TableCell>
              <TableCell className="max-w-64">
                <div className="flex flex-wrap gap-1">
                  {r.group_ids.length === 0 && <span className="text-xs text-muted-foreground">None</span>}
                  {r.group_ids.map((id) => (
                    <Badge key={id} variant="secondary">
                      {groupName.get(id) ?? 'Unknown'}
                    </Badge>
                  ))}
                </div>
              </TableCell>
              <TableCell>
                <div className="flex justify-end gap-1">
                  <Link
                    to="/admin/roles/$roleId"
                    params={{ roleId: r.id }}
                    className={buttonVariants({ variant: 'ghost', size: 'icon-sm' })}
                    title={canManage ? 'Edit' : 'View'}
                    aria-label={`${canManage ? 'Edit' : 'View'} ${r.name}`}
                    data-testid="role-edit"
                  >
                    <Pencil />
                  </Link>
                  {canManage && (
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                      disabled={r.is_system}
                      onClick={() => setDeleting(r)}
                      title={r.is_system ? 'Built-in roles cannot be deleted' : 'Delete'}
                      aria-label={`Delete ${r.name}`}
                      data-testid="role-delete"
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
        title={`Delete role ${deleting?.name ?? ''}?`}
        description="Members of its groups lose these permissions. API keys using this role stop working."
        confirmLabel="Delete role"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success(`Role ${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}
