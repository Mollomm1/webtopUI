import { Link } from '@tanstack/react-router';
import { useHosts } from '@/api/hosts';
import type { Host, HostState, Labels } from '@/api/types';
import { Badge, type BadgeVariant } from '@/components/ui/badge';
import { useCan } from '@/lib/auth';
import { cn, formatBytes } from '@/lib/utils';

const STATE: Record<HostState, { label: string; variant: BadgeVariant }> = {
  active: { label: 'Active', variant: 'success' },
  draining: { label: 'Draining', variant: 'warning' },
  disabled: { label: 'Disabled', variant: 'secondary' },
};

export function HostStateBadge({ state }: { state: HostState }) {
  const s = STATE[state] ?? { label: state, variant: 'outline' as const };
  return (
    <Badge variant={s.variant} data-testid="host-state" data-state={state}>
      {s.label}
    </Badge>
  );
}

export const HOST_STATE_LABELS: Record<HostState, string> = {
  active: 'Active: gets new sessions',
  draining: 'Draining: keeps its sessions, gets no new ones',
  disabled: 'Disabled: gets no sessions; staged ones are removed',
};

/** Online (recent heartbeat), with a hint when this replica has no tunnel to the agent. */
export function HostOnline({ host }: { host: Host }) {
  const label = host.revoked ? 'Revoked' : host.online ? 'Online' : 'Offline';
  const color = host.revoked ? 'bg-destructive' : host.online ? 'bg-success' : 'bg-muted-foreground/50';
  const title = host.revoked
    ? 'The agent’s certificate was revoked; it must enroll again.'
    : host.online
      ? host.kind === 'agent' && !host.connected
        ? 'Sends heartbeats, but this manager replica has no tunnel to it (another replica does).'
        : 'Sends heartbeats.'
      : 'No recent heartbeat.';
  return (
    <span className="inline-flex items-center gap-1.5 text-sm" title={title} data-testid="host-online" data-online={host.online}>
      <span className={cn('size-2 shrink-0 rounded-full', color)} aria-hidden />
      {label}
      {host.online && host.kind === 'agent' && !host.connected && (
        <span className="text-xs text-muted-foreground">(via another replica)</span>
      )}
    </span>
  );
}

/** Thin meter with a percentage, e.g. CPU or memory usage. */
export function UsageBar({
  fraction,
  label,
  className,
}: {
  /** 0–1; undefined when unknown. */
  fraction: number | undefined;
  label?: string;
  className?: string;
}) {
  if (fraction === undefined || !Number.isFinite(fraction)) return <span className="text-muted-foreground">—</span>;
  const pct = Math.max(0, Math.min(100, fraction * 100));
  const tone = pct >= 90 ? 'bg-destructive' : pct >= 75 ? 'bg-warning' : 'bg-primary';
  return (
    <div className={cn('flex min-w-24 flex-col gap-1', className)}>
      <div className="flex items-baseline justify-between gap-2 text-xs">
        <span className="tabular-nums">{Math.round(pct)}%</span>
        {label && <span className="truncate text-muted-foreground">{label}</span>}
      </div>
      <div
        className="h-1.5 rounded-full bg-muted"
        role="meter"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(pct)}
        aria-label={label}
      >
        <div className={cn('h-full rounded-full', tone)} style={{ width: `${pct}%` }} />
      </div>
    </div>
  );
}

/** Used / total as a fraction (undefined when the total is unknown). */
export const ratio = (used: number, total: number) => (total > 0 ? used / total : undefined);

export const usedOfTotal = (used: number, total: number) =>
  total > 0 ? `${formatBytes(used)} / ${formatBytes(total)}` : undefined;

/** Has the host sent a status snapshot yet? */
export const hasStatus = (h: Host) => h.status.cpus > 0 || h.status.mem_total > 0;

export function LabelBadges({ labels, empty = '—' }: { labels: Labels | null | undefined; empty?: string }) {
  const entries = Object.entries(labels ?? {});
  if (entries.length === 0) return <span className="text-xs text-muted-foreground">{empty}</span>;
  return (
    <div className="flex flex-wrap gap-1">
      {entries.map(([k, v]) => (
        <Badge key={k} variant="outline" className="font-mono font-normal">
          {k}={v}
        </Badge>
      ))}
    </div>
  );
}

/** Hosts and zones lists are readable with any of these. */
export function useHostsReadable() {
  const can = useCan();
  return {
    hosts: can('hosts.view') || can('hosts.manage'),
    zones: can('hosts.view') || can('hosts.manage') || can('settings.view') || can('groups.view'),
  };
}

/** Host id → name when the caller may list hosts (empty otherwise). */
export function useHostNames() {
  const readable = useHostsReadable().hosts;
  const hosts = useHosts(readable);
  return { readable, names: new Map((hosts.data ?? []).map((h) => [h.id, h.name])) };
}

/** A session's host: its name linked to the host page, or the raw id without hosts.view. */
export function HostRef({
  id,
  names,
  linked,
}: {
  id: string | null | undefined;
  names: Map<string, string>;
  linked: boolean;
}) {
  if (!id) return <span className="text-muted-foreground">—</span>;
  const name = names.get(id);
  if (linked) {
    return (
      <Link
        to="/admin/hosts/$hostId"
        params={{ hostId: id }}
        className="hover:underline"
        title={name ? id : undefined}
        data-testid="host-ref"
      >
        {name ?? id}
      </Link>
    );
  }
  return (
    <span className="inline-block max-w-40 truncate align-bottom font-mono text-xs" title={id} data-testid="host-ref">
      {name ?? id}
    </span>
  );
}

export const shortDigest = (d: string) => {
  const hex = d.startsWith('sha256:') ? d.slice(7) : d;
  return hex ? hex.slice(0, 12) : '';
};
