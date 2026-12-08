import { Link } from '@tanstack/react-router';
import { Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useDeleteGroup, useGroups } from '@/api/admin';
import { useRoles } from '@/api/adminAccess';
import type { Group } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { Badge } from '@/components/ui/badge';
import { Button, buttonVariants } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useCan } from '@/lib/auth';
import { toast } from '@/lib/toast';

export function GroupsPage() {
  const groups = useGroups();
  const roles = useRoles();
  const canManage = useCan()('groups.manage');
  const del = useDeleteGroup();
  const roleName = new Map((roles.data ?? []).map((r) => [r.id, r.name]));
  const [deleting, setDeleting] = useState<Group | null>(null);
  const list = [...(groups.data ?? [])].sort((a, b) => a.priority - b.priority || a.name.localeCompare(b.name));

  return (
    <div>
      <PageHeader
        title="Groups"
        description="Groups grant access to workspaces and carry policy settings. When two groups set the same policy, the lower priority number wins."
        actions={
          canManage && (
            <Link to="/admin/groups/new" className={buttonVariants()} data-testid="group-create">
              <Plus aria-hidden />
              New group
            </Link>
          )
        }
      />
      <ErrorAlert error={groups.error} onRetry={() => void groups.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Roles</TableHead>
            <TableHead className="text-right">Priority</TableHead>
            <TableHead className="text-right">Members</TableHead>
            <TableHead className="text-right">Workspaces</TableHead>
            <TableHead className="text-right">Policies set</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {groups.isPending && (
            <TableEmpty colSpan={7}>
              <Spinner label="Loading groups…" />
            </TableEmpty>
          )}
          {groups.data && list.length === 0 && <TableEmpty colSpan={7}>No groups yet.</TableEmpty>}
          {list.map((g) => (
            <TableRow key={g.id} data-testid="row" data-id={g.id} data-name={g.name}>
              <TableCell>
                <div className="flex flex-wrap items-center gap-1.5">
                  <Link
                    to="/admin/groups/$groupId"
                    params={{ groupId: g.id }}
                    className="font-medium hover:underline"
                  >
                    {g.name}
                  </Link>
                  {g.is_system && <Badge variant="info">System</Badge>}
                  {g.auto_add_users && <Badge variant="outline">Auto-add new users</Badge>}
                </div>
                {g.description && <div className="max-w-md truncate text-xs text-muted-foreground">{g.description}</div>}
              </TableCell>
              <TableCell>
                <div className="flex flex-wrap gap-1">
                  {g.role_ids.length === 0 && <span className="text-muted-foreground">—</span>}
                  {g.role_ids.map((id) => (
                    <Badge key={id} variant="secondary">
                      {roleName.get(id) ?? id}
                    </Badge>
                  ))}
                  {g.sso_mappings.length > 0 && (
                    <Badge variant="outline" title="SSO users join this group from their identity provider groups">
                      SSO mapped
                    </Badge>
                  )}
                </div>
              </TableCell>
              <TableCell className="text-right tabular-nums">{g.priority}</TableCell>
              <TableCell className="text-right tabular-nums">{g.member_ids.length}</TableCell>
              <TableCell className="text-right tabular-nums">{g.workspace_ids.length}</TableCell>
              <TableCell className="text-right tabular-nums">{Object.keys(g.settings ?? {}).length}</TableCell>
              <TableCell>
                <div className="flex justify-end gap-1">
                  <Link
                    to="/admin/groups/$groupId"
                    params={{ groupId: g.id }}
                    className={buttonVariants({ variant: 'ghost', size: 'icon-sm' })}
                    title={canManage ? 'Edit' : 'View'}
                    aria-label={`${canManage ? 'Edit' : 'View'} ${g.name}`}
                    data-testid="group-edit"
                  >
                    <Pencil />
                  </Link>
                  {canManage && (
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                      disabled={g.is_system}
                      onClick={() => setDeleting(g)}
                      title={g.is_system ? 'The system group cannot be deleted' : 'Delete'}
                      aria-label={`Delete ${g.name}`}
                      data-testid="group-delete"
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
        title={`Delete group ${deleting?.name ?? ''}?`}
        description="Members lose the workspaces and policies granted through this group."
        confirmLabel="Delete group"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success(`Group ${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}
