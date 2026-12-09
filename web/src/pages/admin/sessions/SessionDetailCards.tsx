import { ChevronRight } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { usePolicyDefinitions, useRevokeParticipant } from '@/api/admin';
import { useZones } from '@/api/hosts';
import type { Session, SessionEvent, Share } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { formatPolicyValue, usePolicyRefs } from '@/components/PolicyEditor';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useCan } from '@/lib/auth';
import { toast } from '@/lib/toast';
import { cn, formatDateTime, formatDuration } from '@/lib/utils';
import { HostRef, useHostNames, useHostsReadable } from '../hosts/hostUi';

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[9rem_1fr] gap-2 py-1.5 text-sm">
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-words">{children}</dd>
    </div>
  );
}

const dash = <span className="text-muted-foreground">—</span>;
const when = (iso: string | null | undefined) => (iso ? formatDateTime(iso) : dash);

export function SessionInfoCard({ session: s }: { session: Session }) {
  const launchValues = Object.entries(s.launch_values ?? {});
  const hosts = useHostNames();
  const zones = useZones(useHostsReadable().zones && !!s.zone_id);
  const zoneName = s.zone_id ? zones.data?.find((z) => z.id === s.zone_id)?.name : undefined;
  return (
    <Card>
      <CardHeader>
        <CardTitle>Details</CardTitle>
      </CardHeader>
      <CardContent>
        <dl className="divide-y" data-testid="session-info">
          <Row label="Session ID">
            <code className="text-xs">{s.id}</code>
          </Row>
          <Row label="User">{s.username}</Row>
          <Row label="Workspace">{s.workspace_name}</Row>
          <Row label="Created">{when(s.created_at)}</Row>
          <Row label="Ready">{when(s.ready_at)}</Row>
          <Row label="Last activity">{when(s.last_activity_at)}</Row>
          {s.paused_at && <Row label="Paused">{when(s.paused_at)}</Row>}
          {s.stopped_at && <Row label="Stopped">{when(s.stopped_at)}</Row>}
          {s.ended_at && <Row label="Ended">{when(s.ended_at)}</Row>}
          {s.end_reason && <Row label="End reason">{s.end_reason}</Row>}
          <Row label="Expires">{s.expires_at ? formatDateTime(s.expires_at) : 'Never'}</Row>
          <Row label="Connections">{s.connections}</Row>
          {s.host_id !== undefined && (
            <Row label="Host">
              <HostRef id={s.host_id} names={hosts.names} linked={hosts.readable} />
            </Row>
          )}
          {s.zone_id !== undefined && (
            <Row label="Zone">
              {s.zone_id ? (
                (zoneName ?? (
                  <code className="text-xs" title="You cannot list zones">
                    {s.zone_id}
                  </code>
                ))
              ) : (
                dash
              )}
            </Row>
          )}
          <Row label="Persistent profile">{s.persistent_profile ? 'Yes' : 'No'}</Row>
          <Row label="Network">{s.network || dash}</Row>
          <Row label="Web filter">{s.web_filtered ? 'Filtered' : 'Off'}</Row>
          <Row label="Egress gateway">{s.egress_gateway || 'Direct'}</Row>
          <Row label="Recording">
            {s.recording ? (s.recording_notice ? 'Recorded, user is told' : 'Recorded, without notice') : 'Off'}
          </Row>
          <Row label="Runtime">{s.runtime || 'Docker default'}</Row>
          <Row label="Idle disconnect">{s.idle_disconnect > 0 ? formatDuration(s.idle_disconnect) : 'Off'}</Row>
          {(s.language || s.timezone) && (
            <Row label="Locale">{[s.language, s.timezone].filter(Boolean).join(' · ')}</Row>
          )}
          {s.error && (
            <Row label="Error">
              <span className="text-destructive">{s.error}</span>
            </Row>
          )}
          {launchValues.length > 0 && (
            <Row label="Launch options">
              <ul className="flex flex-col gap-0.5">
                {launchValues.map(([k, v]) => (
                  <li key={k}>
                    <code className="text-xs text-muted-foreground">{k}</code> = {v}
                  </li>
                ))}
              </ul>
            </Row>
          )}
        </dl>
      </CardContent>
    </Card>
  );
}

export function ResolvedPolicyCard({ policy }: { policy: Session['policy'] }) {
  const can = useCan();
  const canReadDefs = can('settings.view') || can('groups.view') || can('workspaces.view');
  const defs = usePolicyDefinitions(canReadDefs);
  const refs = usePolicyRefs(defs.data, canReadDefs);
  const byKey = new Map((defs.data ?? []).map((d) => [d.key, d]));
  const entries = Object.entries(policy ?? {}).sort(([a], [b]) => a.localeCompare(b));
  return (
    <Card>
      <CardHeader>
        <CardTitle>Policy</CardTitle>
        <CardDescription>Resolved at launch from system, group and workspace settings.</CardDescription>
      </CardHeader>
      <CardContent>
        {entries.length === 0 ? (
          <p className="text-sm text-muted-foreground">No policy recorded.</p>
        ) : (
          <dl className="divide-y" data-testid="session-policy">
            {entries.map(([k, v]) => {
              const def = byKey.get(k);
              return (
                <div key={k} className="flex items-baseline justify-between gap-3 py-1.5 text-sm">
                  <dt className="min-w-0 truncate" title={k}>
                    {def?.label ?? <code className="text-xs">{k}</code>}
                  </dt>
                  <dd className="shrink-0 font-medium tabular-nums">
                    {def ? formatPolicyValue(def, v, refs.names) : JSON.stringify(v)}
                  </dd>
                </div>
              );
            })}
          </dl>
        )}
      </CardContent>
    </Card>
  );
}

function shareStatus(p: Share) {
  if (p.revoked_at) return <Badge variant="destructive">Revoked</Badge>;
  if (!p.active) return <Badge variant="warning">Expired</Badge>;
  return <Badge variant="success">Active</Badge>;
}

export function ParticipantsCard({ sessionId, participants }: { sessionId: string; participants: Share[] }) {
  const canManage = useCan()('sessions.manage');
  const revoke = useRevokeParticipant();
  const [revoking, setRevoking] = useState<Share | null>(null);
  const cols = canManage ? 7 : 6;
  return (
    <Card>
      <CardHeader>
        <CardTitle>Participants</CardTitle>
        <CardDescription>People the session is shared with, and admin shadow views.</CardDescription>
      </CardHeader>
      <CardContent>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Who</TableHead>
              <TableHead>Access</TableHead>
              <TableHead>Created</TableHead>
              <TableHead>Expires</TableHead>
              <TableHead>Last used</TableHead>
              <TableHead>Status</TableHead>
              {canManage && <TableHead className="text-right">Actions</TableHead>}
            </TableRow>
          </TableHeader>
          <TableBody>
            {participants.length === 0 && <TableEmpty colSpan={cols}>Not shared.</TableEmpty>}
            {participants.map((p) => (
              <TableRow key={p.id} data-testid="participant-row" data-id={p.id} data-active={p.active}>
                <TableCell>
                  <div className="font-medium">
                    {p.kind === 'user' ? (p.username ?? 'Unknown user') : p.label || 'Share link'}
                  </div>
                  <div className="text-xs text-muted-foreground">
                    {p.kind === 'link' ? (p.require_login ? 'Link, login required' : 'Guest link') : 'User'} · by{' '}
                    {p.created_by_name}
                  </div>
                </TableCell>
                <TableCell>
                  <Badge variant={p.mode === 'control' ? 'warning' : 'secondary'}>
                    {p.mode === 'control' ? 'Control' : 'View only'}
                  </Badge>
                </TableCell>
                <TableCell className="whitespace-nowrap">{formatDateTime(p.created_at)}</TableCell>
                <TableCell className="whitespace-nowrap">{p.expires_at ? formatDateTime(p.expires_at) : 'Never'}</TableCell>
                <TableCell className="whitespace-nowrap">{p.last_used_at ? formatDateTime(p.last_used_at) : dash}</TableCell>
                <TableCell>{shareStatus(p)}</TableCell>
                {canManage && (
                  <TableCell>
                    <div className="flex justify-end">
                      {p.active && (
                        <Button
                          size="sm"
                          variant="ghost"
                          className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                          onClick={() => setRevoking(p)}
                          data-testid="participant-revoke"
                        >
                          Revoke
                        </Button>
                      )}
                    </div>
                  </TableCell>
                )}
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </CardContent>
      <ConfirmDialog
        open={!!revoking}
        onOpenChange={(o) => !o && setRevoking(null)}
        title="Revoke this access?"
        description="The participant is disconnected and the share stops working."
        confirmLabel="Revoke"
        onConfirm={async () => {
          if (!revoking) return;
          await revoke.mutateAsync({ sessionId, participantId: revoking.id });
          toast.success('Access revoked.');
        }}
      />
    </Card>
  );
}

const EVENT_VARIANTS: Record<string, 'success' | 'warning' | 'destructive' | 'info' | 'secondary'> = {
  ready: 'success',
  error: 'destructive',
  terminated: 'destructive',
  'shadow.start': 'warning',
  shared: 'info',
};

export function EventsCard({ events }: { events: SessionEvent[] }) {
  const sorted = [...events].sort((a, b) => b.ts.localeCompare(a.ts) || b.id - a.id);
  return (
    <Card>
      <CardHeader>
        <CardTitle>Events</CardTitle>
        <CardDescription>Newest first.</CardDescription>
      </CardHeader>
      <CardContent>
        {sorted.length === 0 ? (
          <p className="text-sm text-muted-foreground">No events.</p>
        ) : (
          <ol className="relative flex flex-col border-l pl-4" data-testid="session-events">
            {sorted.map((e) => (
              <EventItem key={e.id} event={e} />
            ))}
          </ol>
        )}
      </CardContent>
    </Card>
  );
}

function EventItem({ event: e }: { event: SessionEvent }) {
  const [open, setOpen] = useState(false);
  const hasData = Object.keys(e.data ?? {}).length > 0;
  return (
    <li className="relative pb-3" data-testid="session-event" data-type={e.type}>
      <span className="absolute top-1.5 -left-[21px] size-2.5 rounded-full border-2 border-card bg-muted-foreground" />
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm">
        <Badge variant={EVENT_VARIANTS[e.type] ?? 'secondary'} className="font-mono">
          {e.type}
        </Badge>
        {e.actor_name && <span>{e.actor_name}</span>}
        <span className="text-xs text-muted-foreground">{formatDateTime(e.ts)}</span>
        {hasData && (
          <button
            type="button"
            className="inline-flex cursor-pointer items-center text-xs text-muted-foreground hover:text-foreground"
            aria-expanded={open}
            onClick={() => setOpen((o) => !o)}
          >
            <ChevronRight className={cn('size-3.5 transition-transform', open && 'rotate-90')} aria-hidden />
            Details
          </button>
        )}
      </div>
      {open && (
        <pre className="mt-1.5 max-h-60 overflow-auto rounded-md bg-muted/60 p-2 font-mono text-xs">
          {JSON.stringify(e.data, null, 2)}
        </pre>
      )}
    </li>
  );
}
