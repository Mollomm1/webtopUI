import { RefreshCw, Square } from 'lucide-react';
import { useState } from 'react';
import { useAllSessions, useTerminateSession } from '@/api/admin';
import type { Session } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { SessionStateBadge } from '@/components/SessionStateBadge';
import { WorkspaceThumb } from '@/components/WorkspaceThumb';
import { Button } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatCountdown, formatDateTime, formatRelative } from '@/lib/utils';

export function AdminSessionsPage() {
  const sessions = useAllSessions();
  const terminate = useTerminateSession();
  const now = useNow(1000);
  const [stopping, setStopping] = useState<Session | null>(null);
  const list = [...(sessions.data ?? [])].sort((a, b) => b.created_at.localeCompare(a.created_at));

  return (
    <div>
      <PageHeader
        title="Live sessions"
        description="Every running session, for all users. Refreshes every 5 seconds."
        actions={
          <Button variant="outline" onClick={() => void sessions.refetch()} loading={sessions.isFetching}>
            {!sessions.isFetching && <RefreshCw aria-hidden />}
            Refresh
          </Button>
        }
      />
      <ErrorAlert error={sessions.error} onRetry={() => void sessions.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Session</TableHead>
            <TableHead>User</TableHead>
            <TableHead>Workspace</TableHead>
            <TableHead>State</TableHead>
            <TableHead>Created</TableHead>
            <TableHead>Last activity</TableHead>
            <TableHead>Expires</TableHead>
            <TableHead className="text-right">Connections</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {sessions.isPending && (
            <TableEmpty colSpan={9}>
              <Spinner label="Loading sessions…" />
            </TableEmpty>
          )}
          {sessions.data && list.length === 0 && <TableEmpty colSpan={9}>No live sessions.</TableEmpty>}
          {list.map((s) => {
            const ending = s.state === 'terminating' || s.state === 'terminated';
            const expiresMs = s.expires_at ? new Date(s.expires_at).getTime() - now : null;
            return (
              <TableRow key={s.id} data-testid="row" data-id={s.id} data-state={s.state}>
                <TableCell className="font-mono text-xs">{s.id}</TableCell>
                <TableCell className="font-medium">{s.username}</TableCell>
                <TableCell>
                  <div className="flex items-center gap-2">
                    <WorkspaceThumb src={s.thumbnail_url} className="size-6 rounded" />
                    <span className="truncate">{s.workspace_name}</span>
                  </div>
                </TableCell>
                <TableCell>
                  <div className="flex flex-col gap-0.5">
                    <SessionStateBadge state={s.state} />
                    {s.error && (
                      <span className="max-w-48 truncate text-xs text-destructive" title={s.error}>
                        {s.error}
                      </span>
                    )}
                  </div>
                </TableCell>
                <TableCell className="whitespace-nowrap" title={formatDateTime(s.created_at)}>
                  {formatRelative(s.created_at, now)}
                </TableCell>
                <TableCell className="whitespace-nowrap" title={formatDateTime(s.last_activity_at)}>
                  {s.last_activity_at ? formatRelative(s.last_activity_at, now) : <span className="text-muted-foreground">—</span>}
                </TableCell>
                <TableCell className="whitespace-nowrap tabular-nums" title={formatDateTime(s.expires_at)}>
                  {expiresMs === null ? (
                    <span className="text-muted-foreground">Never</span>
                  ) : expiresMs > 0 ? (
                    `in ${formatCountdown(expiresMs)}`
                  ) : (
                    'Expiring…'
                  )}
                </TableCell>
                <TableCell className="text-right tabular-nums">{s.connections}</TableCell>
                <TableCell>
                  <div className="flex justify-end">
                    <Button
                      size="sm"
                      variant="ghost"
                      className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                      disabled={ending}
                      onClick={() => setStopping(s)}
                      data-testid="session-terminate"
                    >
                      <Square aria-hidden />
                      Terminate
                    </Button>
                  </div>
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
      <ConfirmDialog
        open={!!stopping}
        onOpenChange={(o) => !o && setStopping(null)}
        title="Terminate this session?"
        description={
          stopping
            ? `${stopping.workspace_name} of ${stopping.username} is destroyed. Unsaved work is lost.`
            : undefined
        }
        confirmLabel="Terminate"
        onConfirm={async () => {
          if (!stopping) return;
          await terminate.mutateAsync(stopping.id);
          toast.success('Session terminating.');
        }}
      />
    </div>
  );
}
