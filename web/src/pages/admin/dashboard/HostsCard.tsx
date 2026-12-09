import { Link } from '@tanstack/react-router';
import { Crown } from 'lucide-react';
import { useCluster, useHosts } from '@/api/hosts';
import { ErrorAlert } from '@/components/ErrorAlert';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Spinner } from '@/components/ui/spinner';
import { cn } from '@/lib/utils';
import { hasStatus, HostStateBadge, ratio, UsageBar, usedOfTotal } from '../hosts/hostUi';

/** Dashboard summary of the Docker hosts (needs hosts.view or hosts.manage). */
export function HostsCard() {
  const hosts = useHosts();
  const cluster = useCluster();
  const list = [...(hosts.data ?? [])].sort(
    (a, b) => Number(b.online) - Number(a.online) || b.sessions - a.sessions || a.name.localeCompare(b.name),
  );
  const online = list.filter((h) => h.online && !h.revoked).length;
  const leader = cluster.data?.replicas.find((r) => r.leader);
  const replicas = cluster.data?.replicas.length ?? 0;

  return (
    <Card data-testid="stats-hosts">
      <CardHeader className="flex-row items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <CardTitle>
            <Link to="/admin/hosts" className="hover:underline">
              Hosts
            </Link>
          </CardTitle>
          <CardDescription>
            {hosts.data ? (
              <span data-testid="stats-hosts-online">
                {online} of {list.length} online · {list.reduce((n, h) => n + h.sessions, 0).toLocaleString()} sessions
              </span>
            ) : (
              'Docker hosts that run sessions.'
            )}
          </CardDescription>
        </div>
        {leader && (
          <span
            className="flex items-center gap-1 text-xs text-muted-foreground"
            title="The manager replica running the cluster-wide loops"
            data-testid="stats-hosts-leader"
          >
            <Crown className="size-3.5" aria-hidden />
            {leader.hostname || leader.id}
            {replicas > 1 && <span>· {replicas} replicas</span>}
          </span>
        )}
      </CardHeader>
      <CardContent>
        <ErrorAlert error={hosts.error} onRetry={() => void hosts.refetch()} />
        {hosts.isPending && <Spinner label="Loading hosts…" />}
        {hosts.data && list.length === 0 && <p className="text-sm text-muted-foreground">No hosts.</p>}
        {list.length > 0 && (
          <ul className="flex flex-col divide-y">
            {list.map((h) => {
              const s = h.status;
              const known = hasStatus(h);
              return (
                <li
                  key={h.id}
                  className="grid grid-cols-[minmax(0,1fr)_4.5rem] items-center gap-x-4 gap-y-2 py-2 sm:grid-cols-[minmax(0,1fr)_4.5rem_8rem_8rem]"
                  data-testid="stats-host"
                  data-id={h.id}
                  data-online={h.online}
                >
                  <div className="flex min-w-0 items-center gap-2">
                    <span
                      className={cn(
                        'size-2 shrink-0 rounded-full',
                        h.revoked ? 'bg-destructive' : h.online ? 'bg-success' : 'bg-muted-foreground/50',
                      )}
                      title={h.revoked ? 'Revoked' : h.online ? 'Online' : 'Offline'}
                      aria-hidden
                    />
                    <Link
                      to="/admin/hosts/$hostId"
                      params={{ hostId: h.id }}
                      className="min-w-0 truncate text-sm font-medium hover:underline"
                    >
                      {h.name}
                    </Link>
                    {h.state !== 'active' && <HostStateBadge state={h.state} />}
                    {h.zone_name && (
                      <Badge variant="outline" className="hidden font-normal md:inline-flex">
                        {h.zone_name}
                      </Badge>
                    )}
                  </div>
                  <span className="text-right text-sm tabular-nums" title="Sessions">
                    {h.sessions}
                    {h.max_sessions > 0 && <span className="text-muted-foreground"> / {h.max_sessions}</span>}
                  </span>
                  {known ? (
                    <>
                      <UsageBar fraction={s.cpu_usage} label="CPU" className="hidden sm:flex" />
                      <UsageBar
                        fraction={ratio(s.mem_used, s.mem_total)}
                        label={usedOfTotal(s.mem_used, s.mem_total) ?? 'Memory'}
                        className="hidden sm:flex"
                      />
                    </>
                  ) : (
                    <span className="hidden text-xs text-muted-foreground sm:col-span-2 sm:block">No status yet</span>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}
