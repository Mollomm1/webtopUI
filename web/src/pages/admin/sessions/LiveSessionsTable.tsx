import { Link } from '@tanstack/react-router';
import { Square, Users } from 'lucide-react';
import { useState } from 'react';
import { useAllSessions, useTerminateSession } from '@/api/admin';
import type { Session } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { SessionStateBadge } from '@/components/SessionStateBadge';
import { WorkspaceThumb } from '@/components/WorkspaceThumb';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useCan } from '@/lib/auth';
import { isEnding } from '@/lib/sessionState';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatCountdown, formatDateTime, formatRelative } from '@/lib/utils';
import { HostRef, useHostNames } from '../hosts/hostUi';

export function SessionLink({ session }: { session: Session }) {
  return (
    <Link
      to="/admin/sessions/$sessionId"
      params={{ sessionId: session.id }}
      className="font-mono text-xs hover:underline"
      data-testid="session-detail-link"
    >
      {session.id}
    </Link>
  );
}

export function WorkspaceCell({ session }: { session: Session }) {
  return (
    <div className="flex items-center gap-2">
      <WorkspaceThumb src={session.thumbnail_url} className="size-6 rounded" />
      <span className="truncate">{session.workspace_name}</span>
    </div>
  );
}

export function LiveSessionsTable() {
  const sessions = useAllSessions();
  const terminate = useTerminateSession();
  const canManage = useCan()('sessions.manage');
  const now = useNow(1000);
  const [stopping, setStopping] = useState<Session | null>(null);
  const list = [...(sessions.data ?? [])].sort((a, b) => b.created_at.localeCompare(a.created_at));
  const hosts = useHostNames();
  const cols = canManage ? 10 : 9;

  return (
    <>
      <ErrorAlert error={sessions.error} onRetry={() => void sessions.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Session</TableHead>
            <TableHead>User</TableHead>
            <TableHead>Workspace</TableHead>
            <TableHead>State</TableHead>
            <TableHead>Host</TableHead>
            <TableHead>Created</TableHead>
            <TableHead>Last activity</TableHead>
            <TableHead>Expires</TableHead>
            <TableHead className="text-right">Connections</TableHead>
            {canManage && <TableHead className="text-right">Actions</TableHead>}
          </TableRow>
        </TableHeader>
        <TableBody>
          {sessions.isPending && (
            <TableEmpty colSpan={cols}>
              <Spinner label="Loading sessions…" />
            </TableEmpty>
          )}
          {sessions.data && list.length === 0 && <TableEmpty colSpan={cols}>No live sessions.</TableEmpty>}
          {list.map((s) => {
            const expiresMs = s.expires_at ? new Date(s.expires_at).getTime() - now : null;
            return (
              <TableRow key={s.id} data-testid="row" data-id={s.id} data-state={s.state}>
                <TableCell>
                  <SessionLink session={s} />
                </TableCell>
                <TableCell className="font-medium">{s.username}</TableCell>
                <TableCell>
                  <WorkspaceCell session={s} />
                </TableCell>
                <TableCell>
                  <div className="flex flex-col gap-0.5">
                    <div className="flex flex-wrap items-center gap-1">
                      <SessionStateBadge state={s.state} />
                      {s.shares_active > 0 && (
                        <Badge variant="outline" title={`${s.shares_active} active share(s)`}>
                          <Users aria-hidden />
                          {s.shares_active}
                        </Badge>
                      )}
                    </div>
                    {s.error && (
                      <span className="max-w-48 truncate text-xs text-destructive" title={s.error}>
                        {s.error}
                      </span>
                    )}
                  </div>
                </TableCell>
                <TableCell className="whitespace-nowrap">
                  <HostRef id={s.host_id} names={hosts.names} linked={hosts.readable} />
                </TableCell>
                <TableCell className="whitespace-nowrap" title={formatDateTime(s.created_at)}>
                  {formatRelative(s.created_at, now)}
                </TableCell>
                <TableCell className="whitespace-nowrap" title={formatDateTime(s.last_activity_at)}>
                  {s.last_activity_at ? (
                    formatRelative(s.last_activity_at, now)
                  ) : (
                    <span className="text-muted-foreground">—</span>
                  )}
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
                {canManage && (
                  <TableCell>
                    <div className="flex justify-end">
                      <Button
                        size="sm"
                        variant="ghost"
                        className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                        disabled={isEnding(s.state)}
                        onClick={() => setStopping(s)}
                        data-testid="session-terminate"
                      >
                        <Square aria-hidden />
                        Terminate
                      </Button>
                    </div>
                  </TableCell>
                )}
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
          stopping ? `${stopping.workspace_name} of ${stopping.username} is destroyed. Unsaved work is lost.` : undefined
        }
        confirmLabel="Terminate"
        onConfirm={async () => {
          if (!stopping) return;
          await terminate.mutateAsync(stopping.id);
          toast.success('Session terminating.');
        }}
      />
    </>
  );
}
