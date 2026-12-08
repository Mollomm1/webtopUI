import { FileText, HardDrive, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useDeleteMapping, useMappings } from '@/api/adminPlatform';
import type { Mapping } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { toast } from '@/lib/toast';
import { MappingDialog, SCOPE_LABELS, TEMPLATE_HELP, useScopeTargets } from './MappingDialog';

export function MappingsTab({ canManage }: { canManage: boolean }) {
  const mappings = useMappings();
  const del = useDeleteMapping();
  const targets = useScopeTargets();
  const [editing, setEditing] = useState<Mapping | null>(null);
  const [creating, setCreating] = useState(false);
  const [deleting, setDeleting] = useState<Mapping | null>(null);
  const list = [...(mappings.data ?? [])].sort((a, b) => a.scope.localeCompare(b.scope) || a.name.localeCompare(b.name));
  const cols = canManage ? 5 : 4;

  const scopeName = (m: Mapping) => {
    if (m.scope === 'system') return SCOPE_LABELS.system;
    const name = targets[m.scope]?.find((t) => t.id === m.scope_id)?.name;
    return `${SCOPE_LABELS[m.scope]}: ${name ?? m.scope_id ?? '?'}`;
  };

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
        <p className="max-w-2xl text-sm text-muted-foreground">
          Volumes, host folders and files added to sessions for everyone, a group, a workspace or one user. Templates:{' '}
          <code className="text-xs">{TEMPLATE_HELP}</code>.
        </p>
        {canManage && (
          <Button onClick={() => setCreating(true)} data-testid="mapping-create">
            <Plus aria-hidden />
            New mapping
          </Button>
        )}
      </div>
      <ErrorAlert error={mappings.error} onRetry={() => void mappings.refetch()} />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Applies to</TableHead>
            <TableHead>Mount</TableHead>
            <TableHead>Status</TableHead>
            {canManage && <TableHead className="text-right">Actions</TableHead>}
          </TableRow>
        </TableHeader>
        <TableBody>
          {mappings.isPending && (
            <TableEmpty colSpan={cols}>
              <Spinner label="Loading mappings…" />
            </TableEmpty>
          )}
          {mappings.data && list.length === 0 && <TableEmpty colSpan={cols}>No mappings.</TableEmpty>}
          {list.map((m) => (
            <TableRow key={m.id} data-testid="mapping-row" data-id={m.id} data-name={m.name}>
              <TableCell>
                <div className="flex items-center gap-2 font-medium">
                  {m.kind === 'file' ? (
                    <FileText className="size-4 text-muted-foreground" aria-label="File" />
                  ) : (
                    <HardDrive className="size-4 text-muted-foreground" aria-label="Volume" />
                  )}
                  {m.name}
                </div>
              </TableCell>
              <TableCell>{scopeName(m)}</TableCell>
              <TableCell className="max-w-80 font-mono text-xs">
                {m.kind === 'volume' && m.volume ? (
                  <span className="break-all">
                    {m.volume.source} → {m.volume.target}
                    {m.volume.read_only && (
                      <Badge variant="outline" className="ml-1.5 font-sans">
                        read-only
                      </Badge>
                    )}
                  </span>
                ) : m.file ? (
                  <span className="break-all">
                    {m.file.target} <span className="text-muted-foreground">({m.file.mode}, {m.file.owner})</span>
                  </span>
                ) : (
                  '—'
                )}
              </TableCell>
              <TableCell>{m.enabled ? <Badge variant="success">Enabled</Badge> : <Badge>Disabled</Badge>}</TableCell>
              {canManage && (
                <TableCell>
                  <div className="flex justify-end gap-1">
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      title="Edit"
                      aria-label={`Edit ${m.name}`}
                      onClick={() => setEditing(m)}
                      data-testid="mapping-edit"
                    >
                      <Pencil />
                    </Button>
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                      title="Delete"
                      aria-label={`Delete ${m.name}`}
                      onClick={() => setDeleting(m)}
                      data-testid="mapping-delete"
                    >
                      <Trash2 />
                    </Button>
                  </div>
                </TableCell>
              )}
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <MappingDialog
        open={creating || !!editing}
        mapping={editing}
        onClose={() => {
          setCreating(false);
          setEditing(null);
        }}
      />
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete mapping ${deleting?.name ?? ''}?`}
        description="New sessions no longer get it. Running sessions keep it until they end; volume data is not deleted."
        confirmLabel="Delete mapping"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success(`Mapping ${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}
