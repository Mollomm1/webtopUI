import { Link, useNavigate } from '@tanstack/react-router';
import { ChevronLeft, ChevronRight, Search } from 'lucide-react';
import { useState } from 'react';
import { useUsers } from '@/api/admin';
import type { RecordingFilters } from '@/api/keys';
import { useRecordings } from '@/api/recordings';
import type { RecordingStatus } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useCan } from '@/lib/auth';
import { useDebounced } from '@/lib/useDebounced';
import { useNow } from '@/lib/useNow';
import { formatBytes, formatDateTime, formatRelative } from '@/lib/utils';
import {
  formatClock,
  RECORDING_STATUSES,
  RecordingNote,
  recordingStatusLabel,
  RecordingsHeader,
  RecordingStatusBadge,
} from './recordings/recordingUi';

const PAGE_SIZE = 50;

/** YYYY-MM-DD (local) → ISO instant at the start, or the end, of that day. */
function dayBound(date: string, end: boolean): string | undefined {
  if (!date) return undefined;
  const d = new Date(`${date}T${end ? '23:59:59.999' : '00:00:00'}`);
  return Number.isNaN(d.getTime()) ? undefined : d.toISOString();
}

export function RecordingsPage() {
  const navigate = useNavigate();
  const can = useCan();
  const users = useUsers(can('users.view'));
  const now = useNow(60_000);
  const [query, setQuery] = useState('');
  const [userId, setUserId] = useState('');
  const [status, setStatus] = useState<RecordingStatus | ''>('');
  const [from, setFrom] = useState('');
  const [to, setTo] = useState('');
  const [page, setPage] = useState(0);
  const q = useDebounced(query.trim(), 300);

  const filters: RecordingFilters = {
    limit: PAGE_SIZE,
    offset: page * PAGE_SIZE,
    q: q || undefined,
    user_id: userId || undefined,
    status: status || undefined,
    from: dayBound(from, false),
    to: dayBound(to, true),
  };
  const recordings = useRecordings(filters);
  const total = recordings.data?.total ?? 0;
  const items = recordings.data?.items ?? [];
  const pages = Math.max(1, Math.ceil(total / PAGE_SIZE));
  const filtered = !!(q || userId || status || from || to);
  const resetPage = <T,>(set: (v: T) => void) => (v: T) => {
    set(v);
    setPage(0);
  };

  return (
    <div>
      <RecordingsHeader description="Screen recordings of sessions whose policy has “Record sessions” on. Newest first." />
      <RecordingNote className="mb-4" />
      <div className="mb-4 grid gap-3 sm:grid-cols-2 lg:grid-cols-5">
        <FormField label="Search" htmlFor="rec-search" className="lg:col-span-2">
          <div className="relative">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 opacity-50" aria-hidden />
            <Input
              id="rec-search"
              type="search"
              placeholder="User, workspace or session ID"
              className="pl-8"
              value={query}
              onChange={(e) => resetPage(setQuery)(e.target.value)}
              data-testid="recordings-search"
            />
          </div>
        </FormField>
        {can('users.view') ? (
          <FormField label="User" htmlFor="rec-user">
            <Select
              id="rec-user"
              value={userId}
              onChange={(e) => resetPage(setUserId)(e.target.value)}
              data-testid="recordings-user"
            >
              <option value="">All users</option>
              {[...(users.data ?? [])]
                .sort((a, b) => a.username.localeCompare(b.username))
                .map((u) => (
                  <option key={u.id} value={u.id}>
                    {u.username}
                  </option>
                ))}
            </Select>
          </FormField>
        ) : null}
        <FormField label="Status" htmlFor="rec-status">
          <Select
            id="rec-status"
            value={status}
            onChange={(e) => resetPage(setStatus)(e.target.value as RecordingStatus | '')}
            data-testid="recordings-status"
          >
            <option value="">Any status</option>
            {RECORDING_STATUSES.map((s) => (
              <option key={s} value={s}>
                {recordingStatusLabel(s)}
              </option>
            ))}
          </Select>
        </FormField>
        <div className="grid grid-cols-2 gap-2">
          <FormField label="From" htmlFor="rec-from">
            <Input
              id="rec-from"
              type="date"
              value={from}
              max={to || undefined}
              onChange={(e) => resetPage(setFrom)(e.target.value)}
              data-testid="recordings-from"
            />
          </FormField>
          <FormField label="To" htmlFor="rec-to">
            <Input
              id="rec-to"
              type="date"
              value={to}
              min={from || undefined}
              onChange={(e) => resetPage(setTo)(e.target.value)}
              data-testid="recordings-to"
            />
          </FormField>
        </div>
      </div>
      <ErrorAlert error={recordings.error} onRetry={() => void recordings.refetch()} className="mb-4" />
      <Table className={recordings.isPlaceholderData ? 'opacity-60' : undefined}>
        <TableHeader>
          <TableRow>
            <TableHead>Started</TableHead>
            <TableHead>User</TableHead>
            <TableHead>Workspace</TableHead>
            <TableHead>Session</TableHead>
            <TableHead className="text-right">Duration</TableHead>
            <TableHead className="text-right">Size</TableHead>
            <TableHead>Status</TableHead>
            <TableHead>Expires</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {recordings.isPending && (
            <TableEmpty colSpan={8}>
              <Spinner label="Loading recordings…" />
            </TableEmpty>
          )}
          {recordings.data && items.length === 0 && (
            <TableEmpty colSpan={8}>{filtered ? 'No recordings match the filters.' : 'No recordings yet.'}</TableEmpty>
          )}
          {items.map((r) => (
            <TableRow
              key={r.id}
              className="cursor-pointer"
              onClick={(e) => {
                if ((e.target as HTMLElement).closest('a,button')) return;
                void navigate({ to: '/admin/recordings/$recordingId', params: { recordingId: r.id } });
              }}
              data-testid="recording-row"
              data-id={r.id}
              data-status={r.status}
            >
              <TableCell className="whitespace-nowrap">
                <Link
                  to="/admin/recordings/$recordingId"
                  params={{ recordingId: r.id }}
                  className="font-medium hover:underline"
                  data-testid="recording-open"
                >
                  {formatDateTime(r.started_at)}
                </Link>
              </TableCell>
              <TableCell>{r.username || <span className="text-muted-foreground">—</span>}</TableCell>
              <TableCell className="max-w-48 truncate" title={r.workspace_name}>
                {r.workspace_name}
              </TableCell>
              <TableCell>
                {can('sessions.view') ? (
                  <Link
                    to="/admin/sessions/$sessionId"
                    params={{ sessionId: r.session_id }}
                    className="font-mono text-xs hover:underline"
                    title={r.session_id}
                  >
                    {r.session_id.slice(0, 8)}
                  </Link>
                ) : (
                  <span className="font-mono text-xs" title={r.session_id}>
                    {r.session_id.slice(0, 8)}
                  </span>
                )}
                {r.seq > 1 && <span className="ml-1 text-xs text-muted-foreground">#{r.seq}</span>}
              </TableCell>
              <TableCell className="text-right whitespace-nowrap tabular-nums">
                {r.duration_ms > 0 ? formatClock(r.duration_ms) : '—'}
              </TableCell>
              <TableCell className="text-right whitespace-nowrap tabular-nums">
                {r.size_bytes > 0 ? formatBytes(r.size_bytes) : '—'}
              </TableCell>
              <TableCell>
                <RecordingStatusBadge status={r.status} title={r.error || undefined} />
              </TableCell>
              <TableCell className="whitespace-nowrap" title={formatDateTime(r.expires_at)}>
                {r.status === 'deleted' ? (
                  <span className="text-muted-foreground">—</span>
                ) : r.expires_at ? (
                  formatRelative(r.expires_at, now)
                ) : (
                  <span className="text-muted-foreground">Never</span>
                )}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {total > 0 && (
        <div className="mt-3 flex items-center justify-between gap-2 text-sm text-muted-foreground">
          <span className="tabular-nums">
            {page * PAGE_SIZE + 1}–{Math.min(total, (page + 1) * PAGE_SIZE)} of {total}
          </span>
          <div className="flex items-center gap-1">
            <Button
              size="sm"
              variant="outline"
              disabled={page === 0}
              onClick={() => setPage((p) => p - 1)}
              data-testid="recordings-prev"
            >
              <ChevronLeft aria-hidden />
              Previous
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={page + 1 >= pages}
              onClick={() => setPage((p) => p + 1)}
              data-testid="recordings-next"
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
