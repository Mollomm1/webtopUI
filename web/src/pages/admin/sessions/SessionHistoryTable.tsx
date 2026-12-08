import { ChevronLeft, ChevronRight, Search } from 'lucide-react';
import { useState } from 'react';
import { useSessionHistory } from '@/api/admin';
import type { Session } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { SessionStateBadge } from '@/components/SessionStateBadge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useDebounced } from '@/lib/useDebounced';
import { formatDateTime, formatDuration } from '@/lib/utils';
import { SessionLink, WorkspaceCell } from './LiveSessionsTable';

const PAGE_SIZE = 50;

const END_REASONS: Record<string, string> = {
  user: 'By the user',
  admin: 'By an admin',
  expired: 'Time limit',
  idle: 'Idle',
  error: 'Error',
};

function duration(s: Session): string {
  const end = s.ended_at ?? s.stopped_at;
  if (!end) return '—';
  const secs = Math.max(0, Math.round((new Date(end).getTime() - new Date(s.created_at).getTime()) / 1000));
  return formatDuration(secs);
}

export function SessionHistoryTable() {
  const [query, setQuery] = useState('');
  const [page, setPage] = useState(0);
  const q = useDebounced(query.trim(), 300);
  const history = useSessionHistory({ limit: PAGE_SIZE, offset: page * PAGE_SIZE, q: q || undefined });
  const total = history.data?.total ?? 0;
  const items = history.data?.items ?? [];
  const pages = Math.max(1, Math.ceil(total / PAGE_SIZE));

  return (
    <div className="flex flex-col gap-3">
      <div className="relative max-w-sm">
        <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 opacity-50" aria-hidden />
        <Input
          type="search"
          placeholder="Search user, workspace or session ID"
          aria-label="Search sessions"
          className="pl-8"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setPage(0);
          }}
          data-testid="history-search"
        />
      </div>
      <ErrorAlert error={history.error} onRetry={() => void history.refetch()} />
      <Table className={history.isPlaceholderData ? 'opacity-60' : undefined}>
        <TableHeader>
          <TableRow>
            <TableHead>Session</TableHead>
            <TableHead>User</TableHead>
            <TableHead>Workspace</TableHead>
            <TableHead>State</TableHead>
            <TableHead>Started</TableHead>
            <TableHead>Ended</TableHead>
            <TableHead>Duration</TableHead>
            <TableHead>Reason</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {history.isPending && (
            <TableEmpty colSpan={8}>
              <Spinner label="Loading history…" />
            </TableEmpty>
          )}
          {history.data && items.length === 0 && (
            <TableEmpty colSpan={8}>{q ? 'No sessions match.' : 'No sessions yet.'}</TableEmpty>
          )}
          {items.map((s) => (
            <TableRow key={s.id} data-testid="history-row" data-id={s.id} data-state={s.state}>
              <TableCell>
                <SessionLink session={s} />
              </TableCell>
              <TableCell className="font-medium">{s.username}</TableCell>
              <TableCell>
                <WorkspaceCell session={s} />
              </TableCell>
              <TableCell>
                <SessionStateBadge state={s.state} />
              </TableCell>
              <TableCell className="whitespace-nowrap">{formatDateTime(s.created_at)}</TableCell>
              <TableCell className="whitespace-nowrap">
                {s.ended_at ? formatDateTime(s.ended_at) : <span className="text-muted-foreground">—</span>}
              </TableCell>
              <TableCell className="whitespace-nowrap tabular-nums">{duration(s)}</TableCell>
              <TableCell className="max-w-48 truncate" title={s.error ?? undefined}>
                {s.end_reason ? (END_REASONS[s.end_reason] ?? s.end_reason) : <span className="text-muted-foreground">—</span>}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {total > 0 && (
        <div className="flex items-center justify-between gap-2 text-sm text-muted-foreground">
          <span className="tabular-nums">
            {page * PAGE_SIZE + 1}–{Math.min(total, (page + 1) * PAGE_SIZE)} of {total}
          </span>
          <div className="flex items-center gap-1">
            <Button
              size="sm"
              variant="outline"
              disabled={page === 0}
              onClick={() => setPage((p) => p - 1)}
              data-testid="history-prev"
            >
              <ChevronLeft aria-hidden />
              Previous
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={page + 1 >= pages}
              onClick={() => setPage((p) => p + 1)}
              data-testid="history-next"
            >
              Next
              <ChevronRight aria-hidden />
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
