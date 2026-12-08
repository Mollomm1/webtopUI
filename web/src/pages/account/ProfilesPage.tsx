import { HardDrive, RotateCcw } from 'lucide-react';
import { useState } from 'react';
import { isApiError } from '@/api/errors';
import { useDeleteProfile, useProfiles } from '@/api/sessions';
import type { Profile } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { usePageTitle } from '@/lib/branding';
import { toast } from '@/lib/toast';
import { formatDateTime } from '@/lib/utils';

export function ProfilesPage() {
  usePageTitle('Profiles');
  const profiles = useProfiles();
  const del = useDeleteProfile();
  const [resetting, setResetting] = useState<Profile | null>(null);
  const list = [...(profiles.data ?? [])].sort((a, b) => a.workspace_name.localeCompare(b.workspace_name));

  return (
    <div className="mx-auto max-w-4xl">
      <PageHeader
        title="Profiles"
        description="Workspaces with a persistent profile keep your files and settings between sessions. Reset a profile to start from scratch."
      />
      <ErrorAlert error={profiles.error} onRetry={() => void profiles.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Workspace</TableHead>
            <TableHead>Created</TableHead>
            <TableHead>Status</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {profiles.isPending && (
            <TableEmpty colSpan={4}>
              <Spinner label="Loading profiles…" />
            </TableEmpty>
          )}
          {profiles.data && list.length === 0 && (
            <TableEmpty colSpan={4}>
              <span className="inline-flex items-center gap-2">
                <HardDrive className="size-4" aria-hidden />
                No persistent profiles yet.
              </span>
            </TableEmpty>
          )}
          {list.map((p) => (
            <TableRow key={p.workspace_id} data-testid="row" data-workspace-id={p.workspace_id}>
              <TableCell>
                <div className="font-medium">{p.workspace_name}</div>
                <div className="font-mono text-[11px] text-muted-foreground">{p.volume}</div>
              </TableCell>
              <TableCell className="whitespace-nowrap">{formatDateTime(p.created_at)}</TableCell>
              <TableCell>{p.in_use ? <Badge variant="info">In use</Badge> : <Badge variant="secondary">Idle</Badge>}</TableCell>
              <TableCell>
                <div className="flex justify-end">
                  <Button
                    size="sm"
                    variant="ghost"
                    className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                    disabled={p.in_use}
                    title={p.in_use ? 'Delete the session that uses it first' : undefined}
                    onClick={() => setResetting(p)}
                    data-testid="profile-reset"
                  >
                    <RotateCcw aria-hidden />
                    Reset
                  </Button>
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <ConfirmDialog
        open={!!resetting}
        onOpenChange={(o) => !o && setResetting(null)}
        title={`Reset your ${resetting?.workspace_name ?? ''} profile?`}
        description="Every file and setting stored in it is deleted. The next session starts fresh."
        confirmLabel="Reset profile"
        onConfirm={async () => {
          if (!resetting) return;
          try {
            await del.mutateAsync(resetting.workspace_id);
          } catch (err) {
            if (isApiError(err, 409, 'profile_in_use')) {
              throw new Error('A session still uses this profile. Delete that session first.', { cause: err });
            }
            throw err;
          }
          toast.success('Profile reset.');
        }}
      />
    </div>
  );
}
