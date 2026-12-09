import { Link } from '@tanstack/react-router';
import { AlertTriangle, Download, ExternalLink, Library, Pencil, Plus, RefreshCcw, SearchCheck, Timer, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useCheckWorkspaceUpdate, useDeleteWorkspace, useGroups, usePullWorkspace, useWorkspaces } from '@/api/admin';
import type { Workspace } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { ImageStatusCell } from '@/components/ImageStatusCell';
import { PageHeader } from '@/components/PageHeader';
import { WorkspaceThumb } from '@/components/WorkspaceThumb';
import { Badge } from '@/components/ui/badge';
import { Button, buttonVariants } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { Tooltip } from '@/components/ui/tooltip';
import { useCan } from '@/lib/auth';
import { gpuOption } from '@/lib/graphics';
import { toast } from '@/lib/toast';

function pullLabel(w: Workspace): string {
  if (w.image_status === 'missing' || w.image_status === 'error') return 'Pull';
  if (w.update_available) return 'Update';
  return 'Re-pull';
}

function CompatIcon({ workspace }: { workspace: Workspace }) {
  if (!workspace.compat_warnings.length) return null;
  return (
    <Tooltip
      content={
        <ul className="flex flex-col gap-1">
          {workspace.compat_warnings.map((w) => (
            <li key={`${w.key}:${w.message}`}>
              {w.key !== '*' && <span className="font-mono">{w.key}: </span>}
              {w.message}
            </li>
          ))}
        </ul>
      }
    >
      <AlertTriangle
        className="size-4 text-warning"
        aria-label={`${workspace.compat_warnings.length} compatibility warning(s)`}
        data-testid="compat-warning"
      />
    </Tooltip>
  );
}

export function WorkspacesPage() {
  const workspaces = useWorkspaces({ pollWhilePulling: true });
  const groups = useGroups();
  const canManage = useCan()('workspaces.manage');
  const pull = usePullWorkspace();
  const check = useCheckWorkspaceUpdate();
  const del = useDeleteWorkspace();
  const [deleting, setDeleting] = useState<Workspace | null>(null);

  const groupName = new Map((groups.data ?? []).map((g) => [g.id, g.name]));
  const list = [...(workspaces.data ?? [])].sort((a, b) => a.name.localeCompare(b.name));

  return (
    <div>
      <PageHeader
        title="Workspaces"
        description="Images users can launch. Install from the built-in registry or add any Selkies-based image."
        actions={
          <>
            <Link
              to="/admin/workspaces/staging"
              className={buttonVariants({ variant: 'outline' })}
              title="Sessions started ahead of demand"
              data-testid="workspace-staging"
            >
              <Timer aria-hidden />
              Staging
            </Link>
            {canManage && (
              <>
                <Link to="/admin/workspaces/registry" className={buttonVariants()} data-testid="workspace-add-registry">
                  <Library aria-hidden />
                  Add from registry
                </Link>
                <Link
                  to="/admin/workspaces/new"
                  className={buttonVariants({ variant: 'outline' })}
                  data-testid="workspace-add-custom"
                >
                  <Plus aria-hidden />
                  Add custom image or link
                </Link>
              </>
            )}
          </>
        }
      />
      <ErrorAlert error={workspaces.error} onRetry={() => void workspaces.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead className="w-12" />
            <TableHead>Name</TableHead>
            <TableHead>Image</TableHead>
            <TableHead>Status</TableHead>
            <TableHead>Enabled</TableHead>
            <TableHead>Groups</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {workspaces.isPending && (
            <TableEmpty colSpan={7}>
              <Spinner label="Loading workspaces…" />
            </TableEmpty>
          )}
          {workspaces.data && list.length === 0 && (
            <TableEmpty colSpan={7}>No workspaces yet. Add one from the registry to get started.</TableEmpty>
          )}
          {list.map((w) => {
            const pulling = w.image_status === 'pulling';
            const busyPull = pull.isPending && pull.variables === w.id;
            const busyCheck = check.isPending && check.variables === w.id;
            return (
              <TableRow
                key={w.id}
                data-testid="row"
                data-id={w.id}
                data-name={w.name}
                data-image-status={w.image_status}
              >
                <TableCell>
                  <WorkspaceThumb src={w.thumbnail_url} family={w.family} className="size-9 rounded-md" />
                </TableCell>
                <TableCell>
                  <div className="flex items-center gap-1.5">
                    <Link
                      to="/admin/workspaces/$workspaceId"
                      params={{ workspaceId: w.id }}
                      className="font-medium hover:underline"
                    >
                      {w.name}
                    </Link>
                    <CompatIcon workspace={w} />
                  </div>
                  <div className="flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
                    <span className="capitalize">{w.kind === 'link' ? 'Link' : w.family}</span>
                    {w.hidden && (
                      <Badge variant="outline" title="Not shown in the catalog" data-testid="workspace-hidden">
                        Hidden
                      </Badge>
                    )}
                    {w.profile_mode !== 'off' && (
                      <Badge variant="outline" title="Users keep their files between sessions">
                        {w.profile_mode === 'opt_in' ? 'Profile (opt-in)' : 'Profile'}
                      </Badge>
                    )}
                    {w.gpu !== 'none' && (
                      <Badge variant="info" title={w.gpu_device || undefined} data-testid="workspace-gpu">
                        {gpuOption(w.gpu).short}
                      </Badge>
                    )}
                    {w.force_wayland && (
                      <Badge variant="outline" data-testid="workspace-wayland">
                        Wayland
                      </Badge>
                    )}
                  </div>
                </TableCell>
                <TableCell className="max-w-64">
                  {w.kind === 'link' ? (
                    <a
                      href={w.link_url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="flex items-center gap-1 truncate text-xs hover:underline"
                      title={w.link_url}
                    >
                      <ExternalLink className="size-3 shrink-0" aria-hidden />
                      <span className="truncate">{w.link_url}</span>
                    </a>
                  ) : (
                    <div className="truncate font-mono text-xs" title={w.image}>
                      {w.image}
                    </div>
                  )}
                  {w.kind !== 'link' && w.image_digest && (
                    <div className="truncate font-mono text-[11px] text-muted-foreground" title={w.image_digest}>
                      {w.image_digest.slice(0, 19)}…
                    </div>
                  )}
                </TableCell>
                <TableCell>
                  {w.kind === 'link' ? <span className="text-muted-foreground">—</span> : <ImageStatusCell workspace={w} />}
                </TableCell>
                <TableCell>
                  {w.enabled ? <Badge variant="success">Enabled</Badge> : <Badge>Disabled</Badge>}
                </TableCell>
                <TableCell className="max-w-48">
                  <div className="flex flex-wrap gap-1">
                    {w.group_ids.length === 0 && <span className="text-xs text-muted-foreground">None</span>}
                    {w.group_ids.map((id) => (
                      <Badge key={id} variant="secondary">
                        {groupName.get(id) ?? 'Unknown'}
                      </Badge>
                    ))}
                  </div>
                </TableCell>
                <TableCell>
                  <div className="flex justify-end gap-1">
                    {canManage && w.kind !== 'link' && (
                    <>
                    <Button
                      size="sm"
                      variant={w.update_available || w.image_status !== 'ready' ? 'default' : 'outline'}
                      disabled={pulling}
                      loading={busyPull}
                      onClick={() =>
                        pull.mutate(w.id, { onSuccess: () => toast.info(`Pulling ${w.image}…`) })
                      }
                      title="Pull the image tag again and pin the new digest"
                      data-testid="workspace-pull"
                    >
                      {!busyPull && (w.update_available ? <RefreshCcw aria-hidden /> : <Download aria-hidden />)}
                      {pullLabel(w)}
                    </Button>
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      disabled={pulling}
                      loading={busyCheck}
                      onClick={() =>
                        check.mutate(w.id, {
                          onSuccess: (r) =>
                            r.update_available
                              ? toast.info(`An update is available for ${r.name}.`)
                              : toast.success(`${r.name} is up to date.`),
                        })
                      }
                      title="Check for update"
                      aria-label={`Check ${w.name} for updates`}
                      data-testid="workspace-check-update"
                    >
                      {!busyCheck && <SearchCheck />}
                    </Button>
                    </>
                    )}
                    <Link
                      to="/admin/workspaces/$workspaceId"
                      params={{ workspaceId: w.id }}
                      className={buttonVariants({ variant: 'ghost', size: 'icon-sm' })}
                      title={canManage ? 'Edit' : 'View'}
                      aria-label={`${canManage ? 'Edit' : 'View'} ${w.name}`}
                      data-testid="workspace-edit"
                    >
                      <Pencil />
                    </Link>
                    {canManage && (
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                      onClick={() => setDeleting(w)}
                      title="Delete"
                      aria-label={`Delete ${w.name}`}
                      data-testid="workspace-delete"
                    >
                      <Trash2 />
                    </Button>
                    )}
                  </div>
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete ${deleting?.name ?? 'workspace'}?`}
        description="Users can no longer launch it. This is refused while sessions of this workspace are running."
        confirmLabel="Delete workspace"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success(`Workspace ${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}
