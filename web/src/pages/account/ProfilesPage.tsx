import { Cloud, HardDrive, RotateCcw } from 'lucide-react';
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
import { useNow } from '@/lib/useNow';
import { formatBytes, formatDateTime, formatRelative } from '@/lib/utils';

function StorageBadge({ profile: p }: { profile: Profile }) {
  return p.storage === 's3' ? (
    <Badge
      variant="outline"
      title="Saved when a session stops and restored on whichever host runs the next one"
      data-testid="profile-storage"
      data-storage="s3"
    >
      <Cloud aria-hidden />
      Roaming
    </Badge>
  ) : (
    <Badge
      variant="outline"
      title="Kept on the host that ran your sessions; your next session goes to the same host"
      data-testid="profile-storage"
      data-storage="host"
    >
      <HardDrive aria-hidden />
      On host
    </Badge>
  );
}

function SyncBadge({ profile: p }: { profile: Profile }) {
  if (p.storage !== 's3') return null;
  if (p.status === 'syncing') return <Badge variant="info">Saving…</Badge>;
  if (p.status === 'error') {
    return (
      <Badge variant="destructive" title={p.error || undefined}>
        Save failed
      </Badge>
    );
  }
  return null;
}

export function ProfilesPage() {
  usePageTitle('Profiles');
  const profiles = useProfiles();
  const del = useDeleteProfile();
  const [resetting, setResetting] = useState<Profile | null>(null);
  const now = useNow(60_000);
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
            <TableHead>Storage</TableHead>
            <TableHead>Created</TableHead>
            <TableHead>Last saved</TableHead>
            <TableHead>Status</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {profiles.isPending && (
            <TableEmpty colSpan={6}>
              <Spinner label="Loading profiles…" />
            </TableEmpty>
          )}
          {profiles.data && list.length === 0 && (
            <TableEmpty colSpan={6}>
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
              <TableCell>
                <StorageBadge profile={p} />
              </TableCell>
              <TableCell className="whitespace-nowrap">{formatDateTime(p.created_at)}</TableCell>
              <TableCell className="whitespace-nowrap">
                {p.storage === 's3' && p.synced_at ? (
                  <div className="flex flex-col" data-testid="profile-synced">
                    <span title={formatDateTime(p.synced_at)}>{formatRelative(p.synced_at, now)}</span>
                    {p.size_bytes > 0 && (
                      <span className="text-xs text-muted-foreground tabular-nums">{formatBytes(p.size_bytes)}</span>
                    )}
                  </div>
                ) : (
                  <span className="text-muted-foreground" title={p.storage === 's3' ? 'Not saved yet' : 'Stays on its host'}>
                    —
                  </span>
                )}
              </TableCell>
              <TableCell>
                <div
                  className="flex flex-wrap items-center gap-1"
                  data-testid="profile-status"
                  data-in-use={p.in_use}
                  data-sync={p.status}
                >
                  {p.in_use ? <Badge variant="info">In use</Badge> : <Badge variant="secondary">Idle</Badge>}
                  <SyncBadge profile={p} />
                </div>
                {p.storage === 's3' && p.status === 'error' && p.error && (
                  <p className="mt-1 max-w-56 truncate text-xs text-destructive" title={p.error}>
                    {p.error}
                  </p>
                )}
              </TableCell>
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
