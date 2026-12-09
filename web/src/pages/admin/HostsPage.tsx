import { Link } from '@tanstack/react-router';
import { Crown, Eye, Pencil, Plus, Server } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useCluster, useHosts, useUpdateScheduler } from '@/api/hosts';
import type { ClusterInfo, Host, SchedulerSettings } from '@/api/types';
import { CopyButton } from '@/components/CopyButton';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { Badge } from '@/components/ui/badge';
import { Button, buttonVariants } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Select } from '@/components/ui/select';
import { Spinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative } from '@/lib/utils';
import { HostsHeader, useHostsAccess } from './hosts/HostsHeader';
import { hasStatus, HostOnline, HostStateBadge, ratio, UsageBar, usedOfTotal } from './hosts/hostUi';

export function HostsPage() {
  const hosts = useHosts();
  const cluster = useCluster();
  const { canManage, readOnlyNote } = useHostsAccess();
  const now = useNow(15_000);
  const list = [...(hosts.data ?? [])].sort(
    (a, b) => (a.kind === 'local' ? -1 : b.kind === 'local' ? 1 : 0) || a.name.localeCompare(b.name),
  );
  const online = list.filter((h) => h.online).length;
  const cols = 11;

  return (
    <div>
      <HostsHeader
        description={
          <>
            Docker hosts that run sessions: the manager’s own and the agents enrolled with a join token. Refreshes every
            10 seconds.{readOnlyNote}
          </>
        }
        actions={
          canManage && (
            <Link to="/admin/hosts/join-tokens" className={buttonVariants()} data-testid="host-add">
              <Plus aria-hidden />
              Add a host
            </Link>
          )
        }
      />
      <ErrorAlert error={hosts.error} onRetry={() => void hosts.refetch()} className="mb-4" />
      {hosts.data && (
        <p className="mb-2 text-sm text-muted-foreground" data-testid="hosts-summary">
          {online} of {list.length} host{list.length === 1 ? '' : 's'} online ·{' '}
          {list.reduce((n, h) => n + h.sessions, 0).toLocaleString()} sessions
        </p>
      )}
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Zone</TableHead>
            <TableHead>State</TableHead>
            <TableHead>Connection</TableHead>
            <TableHead className="text-right">Sessions</TableHead>
            <TableHead>CPU</TableHead>
            <TableHead>Memory</TableHead>
            <TableHead>Disk</TableHead>
            <TableHead className="text-right">GPUs</TableHead>
            <TableHead>Agent</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {hosts.isPending && (
            <TableEmpty colSpan={cols}>
              <Spinner label="Loading hosts…" />
            </TableEmpty>
          )}
          {hosts.data && list.length === 0 && (
            <TableEmpty colSpan={cols}>
              <span className="inline-flex items-center gap-2">
                <Server className="size-4" aria-hidden />
                No hosts. Sessions cannot start until a host is available.
              </span>
            </TableEmpty>
          )}
          {list.map((h) => (
            <HostRow key={h.id} host={h} now={now} canManage={canManage} />
          ))}
        </TableBody>
      </Table>

      <div className="mt-6 grid gap-6 lg:grid-cols-[3fr_2fr]">
        <ClusterCard cluster={cluster.data} error={cluster.error} onRetry={() => void cluster.refetch()} now={now} />
        {cluster.data && <SchedulerCard key={JSON.stringify(cluster.data.scheduler)} scheduler={cluster.data.scheduler} canManage={canManage} />}
      </div>
    </div>
  );
}

function HostRow({ host: h, now, canManage }: { host: Host; now: number; canManage: boolean }) {
  const s = h.status;
  const known = hasStatus(h);
  return (
    <TableRow data-testid="row" data-id={h.id} data-name={h.name} data-state={h.state} data-online={h.online}>
      <TableCell>
        <Link to="/admin/hosts/$hostId" params={{ hostId: h.id }} className="font-medium hover:underline">
          {h.name}
        </Link>
        <div className="flex items-center gap-1 text-xs text-muted-foreground">
          <Badge variant="outline" className="px-1.5 py-0 font-normal">
            {h.kind === 'local' ? 'Local' : 'Agent'}
          </Badge>
          {s.hostname && s.hostname !== h.name && <span className="truncate">{s.hostname}</span>}
        </div>
      </TableCell>
      <TableCell className="whitespace-nowrap">{h.zone_name || <span className="text-muted-foreground">—</span>}</TableCell>
      <TableCell>
        <HostStateBadge state={h.state} />
      </TableCell>
      <TableCell className="whitespace-nowrap">
        <HostOnline host={h} />
        <div className="text-xs text-muted-foreground" title={formatDateTime(h.last_seen_at)}>
          {h.last_seen_at ? `Seen ${formatRelative(h.last_seen_at, now)}` : 'Never seen'}
        </div>
      </TableCell>
      <TableCell className="text-right tabular-nums">
        {h.sessions}
        {h.max_sessions > 0 && <span className="text-muted-foreground"> / {h.max_sessions}</span>}
      </TableCell>
      <TableCell className="min-w-28">
        {known ? <UsageBar fraction={s.cpu_usage} label={`${s.cpus} CPU${s.cpus === 1 ? '' : 's'}`} /> : <Dash />}
      </TableCell>
      <TableCell className="min-w-32">
        {known ? <UsageBar fraction={ratio(s.mem_used, s.mem_total)} label={usedOfTotal(s.mem_used, s.mem_total)} /> : <Dash />}
      </TableCell>
      <TableCell className="min-w-32">
        {s.disk_total > 0 ? (
          <UsageBar fraction={ratio(s.disk_used, s.disk_total)} label={usedOfTotal(s.disk_used, s.disk_total)} />
        ) : (
          <Dash />
        )}
      </TableCell>
      <TableCell className="text-right tabular-nums">{known ? s.gpus.length : <Dash />}</TableCell>
      <TableCell className="whitespace-nowrap font-mono text-xs">{h.kind === 'agent' ? h.version || '—' : 'built in'}</TableCell>
      <TableCell>
        <div className="flex justify-end">
          <Link
            to="/admin/hosts/$hostId"
            params={{ hostId: h.id }}
            className={buttonVariants({ variant: 'ghost', size: 'icon-sm' })}
            title={canManage ? 'Edit' : 'View'}
            aria-label={`${canManage ? 'Edit' : 'View'} ${h.name}`}
            data-testid="host-edit"
          >
            {canManage ? <Pencil /> : <Eye />}
          </Link>
        </div>
      </TableCell>
    </TableRow>
  );
}

const Dash = () => <span className="text-muted-foreground">—</span>;

function ClusterCard({
  cluster,
  error,
  onRetry,
  now,
}: {
  cluster: ClusterInfo | undefined;
  error: unknown;
  onRetry: () => void;
  now: number;
}) {
  const replicas = [...(cluster?.replicas ?? [])].sort(
    (a, b) => Number(b.leader) - Number(a.leader) || a.hostname.localeCompare(b.hostname),
  );
  return (
    <Card data-testid="cluster-card">
      <CardHeader>
        <CardTitle>Manager</CardTitle>
        <CardDescription>
          Replicas of the manager. The leader runs the cluster-wide loops (cleanup, staging, autoscaling, image pre-pulls).
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <ErrorAlert error={error} onRetry={onRetry} />
        {!cluster && !error && <Spinner label="Loading…" />}
        {cluster && (
          <>
            <dl className="grid gap-3 text-sm sm:grid-cols-2">
              <div className="flex min-w-0 flex-col gap-1">
                <dt className="text-xs text-muted-foreground">Agent endpoint</dt>
                <dd className="flex items-center gap-2">
                  {cluster.agent_address ? (
                    <>
                      <code className="min-w-0 truncate text-xs" data-testid="cluster-agent-address">
                        {cluster.agent_address}
                      </code>
                      <CopyButton value={cluster.agent_address} variant="ghost" />
                    </>
                  ) : (
                    <span className="text-muted-foreground">Off: agents cannot connect.</span>
                  )}
                </dd>
              </div>
              <div className="flex min-w-0 flex-col gap-1">
                <dt className="text-xs text-muted-foreground">CA fingerprint (SHA-256)</dt>
                <dd className="flex items-center gap-2">
                  <code className="min-w-0 truncate text-xs" title={cluster.ca_fingerprint} data-testid="cluster-ca-fingerprint">
                    {cluster.ca_fingerprint || '—'}
                  </code>
                  {cluster.ca_fingerprint && <CopyButton value={cluster.ca_fingerprint} variant="ghost" />}
                </dd>
              </div>
            </dl>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Replica</TableHead>
                  <TableHead>Version</TableHead>
                  <TableHead>Started</TableHead>
                  <TableHead>Heartbeat</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {replicas.length === 0 && <TableEmpty colSpan={4}>No replica reported.</TableEmpty>}
                {replicas.map((r) => (
                  <TableRow key={r.id} data-testid="replica-row" data-id={r.id} data-leader={r.leader}>
                    <TableCell>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="font-medium">{r.hostname || r.id}</span>
                        {r.leader && (
                          <Badge variant="info">
                            <Crown aria-hidden />
                            Leader
                          </Badge>
                        )}
                        {r.id === cluster.replica_id && <Badge variant="outline">This page</Badge>}
                      </div>
                      <div className="font-mono text-[11px] text-muted-foreground">{r.agent_addr || r.id}</div>
                    </TableCell>
                    <TableCell className="font-mono text-xs">{r.version}</TableCell>
                    <TableCell className="whitespace-nowrap" title={formatDateTime(r.started_at)}>
                      {formatRelative(r.started_at, now)}
                    </TableCell>
                    <TableCell className="whitespace-nowrap" title={formatDateTime(r.heartbeat_at)}>
                      {formatRelative(r.heartbeat_at, now)}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </>
        )}
      </CardContent>
    </Card>
  );
}

function SchedulerCard({ scheduler, canManage }: { scheduler: SchedulerSettings; canManage: boolean }) {
  const save = useUpdateScheduler();
  const [strategy, setStrategy] = useState(scheduler.strategy);
  const [ignoreCache, setIgnoreCache] = useState(scheduler.ignore_image_cache);
  const dirty = strategy !== scheduler.strategy || ignoreCache !== scheduler.ignore_image_cache;

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate(
      { strategy, ignore_image_cache: ignoreCache },
      { onSuccess: () => toast.success('Scheduler saved. Every replica uses it within seconds.') },
    );
  };

  return (
    <Card data-testid="scheduler-card">
      <CardHeader>
        <CardTitle>Scheduler</CardTitle>
        <CardDescription>How new sessions are placed on the hosts that may run them.</CardDescription>
      </CardHeader>
      <CardContent>
        <form onSubmit={onSubmit}>
          <fieldset disabled={!canManage} className="flex flex-col gap-4">
            <FormField
              label="Strategy"
              htmlFor="scheduler-strategy"
              hint={
                strategy === 'spread'
                  ? 'The least-loaded host: sessions get the most room.'
                  : 'Fill the busiest host that fits: empty hosts can be removed by autoscaling.'
              }
            >
              <Select
                id="scheduler-strategy"
                value={strategy}
                onChange={(e) => setStrategy(e.target.value as SchedulerSettings['strategy'])}
                data-testid="scheduler-strategy"
              >
                <option value="spread">Spread</option>
                <option value="binpack">Bin-pack</option>
              </Select>
            </FormField>
            <SwitchField
              label="Ignore the image cache"
              description="Do not prefer hosts that already have the workspace image."
            >
              <Switch checked={ignoreCache} onCheckedChange={setIgnoreCache} data-testid="scheduler-ignore-cache" />
            </SwitchField>
            <ErrorAlert error={save.error} />
            {canManage && (
              <div className="flex justify-end gap-2">
                <Button
                  variant="outline"
                  disabled={!dirty || save.isPending}
                  onClick={() => {
                    setStrategy(scheduler.strategy);
                    setIgnoreCache(scheduler.ignore_image_cache);
                  }}
                >
                  Discard
                </Button>
                <Button type="submit" disabled={!dirty} loading={save.isPending} data-testid="scheduler-save">
                  Save
                </Button>
              </div>
            )}
          </fieldset>
        </form>
      </CardContent>
    </Card>
  );
}
