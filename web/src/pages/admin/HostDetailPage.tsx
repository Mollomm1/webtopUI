import { Link, useNavigate, useParams } from '@tanstack/react-router';
import { Ban, CirclePause, CirclePlay, Loader2, ShieldOff, Trash2 } from 'lucide-react';
import { useState, type FormEvent, type ReactNode } from 'react';
import { useWorkspaces } from '@/api/admin';
import { errorMessage, fieldError, isApiError } from '@/api/errors';
import { useDeleteHost, useHost, useHostMetrics, useRevokeHost, useUpdateHost, useZones } from '@/api/hosts';
import type { Host, HostDetail, HostImage, HostInput, HostMetric, HostState, SessionState } from '@/api/types';
import { BackLink } from '@/components/BackLink';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { FormFooter } from '@/components/FormFooter';
import { fromPairs, KeyValueEditor, toPairs, type KeyValuePair } from '@/components/KeyValueEditor';
import { PageHeader } from '@/components/PageHeader';
import { SessionStateBadge } from '@/components/SessionStateBadge';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Progress } from '@/components/ui/progress';
import { Select } from '@/components/ui/select';
import { FullPageSpinner, Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useCan } from '@/lib/auth';
import { usePageTitle } from '@/lib/branding';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatBytes, formatDateTime, formatRelative } from '@/lib/utils';
import { useHostsAccess } from './hosts/HostsHeader';
import {
  hasStatus,
  HOST_STATE_LABELS,
  HostOnline,
  HostStateBadge,
  LabelBadges,
  ratio,
  shortDigest,
  UsageBar,
  usedOfTotal,
} from './hosts/hostUi';
import { MetricChart, type MetricPoint } from './hosts/MetricChart';

export function HostDetailPage() {
  const { hostId } = useParams({ strict: false }) as { hostId?: string };
  const detail = useHost(hostId);
  usePageTitle(detail.data ? `Host ${detail.data.host.name}` : 'Host');

  if (!detail.data) {
    return (
      <div>
        <BackLink to="/admin/hosts">Hosts</BackLink>
        {detail.error ? <ErrorAlert error={detail.error} onRetry={() => void detail.refetch()} /> : <FullPageSpinner />}
      </div>
    );
  }
  return <HostView detail={detail.data} />;
}

const STATE_ACTIONS: { state: HostState; label: string; icon: typeof CirclePlay; testId: string }[] = [
  { state: 'active', label: 'Activate', icon: CirclePlay, testId: 'host-activate' },
  { state: 'draining', label: 'Drain', icon: CirclePause, testId: 'host-drain' },
  { state: 'disabled', label: 'Disable', icon: Ban, testId: 'host-disable' },
];

function HostView({ detail }: { detail: HostDetail }) {
  const { host } = detail;
  const navigate = useNavigate();
  const { canManage } = useHostsAccess();
  const update = useUpdateHost();
  const revoke = useRevokeHost();
  const del = useDeleteHost();
  const [confirmState, setConfirmState] = useState<HostState | null>(null);
  const [revoking, setRevoking] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const isAgent = host.kind === 'agent';

  const setState = (state: HostState) =>
    update.mutateAsync({ id: host.id, body: { state } }).then((h) => {
      toast.success(`${h.name} is ${state === 'active' ? 'active' : state === 'draining' ? 'draining' : 'disabled'}.`);
    });

  return (
    <div>
      <BackLink to="/admin/hosts">Hosts</BackLink>
      <PageHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            {host.name}
            <HostStateBadge state={host.state} />
            <Badge variant="outline">{isAgent ? 'Agent' : 'Local'}</Badge>
          </span>
        }
        description={
          <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <HostOnline host={host} />
            <span>Zone {host.zone_name || '—'}</span>
            <span className="font-mono text-xs">{host.id}</span>
          </span>
        }
        actions={
          canManage && (
            <>
              {STATE_ACTIONS.filter((a) => a.state !== host.state).map((a) => (
                <Button
                  key={a.state}
                  variant="outline"
                  onClick={() =>
                    a.state === 'active'
                      ? void setState('active').catch((err: unknown) => toast.error(errorMessage(err)))
                      : setConfirmState(a.state)
                  }
                  loading={update.isPending && update.variables?.body.state === a.state}
                  data-testid={a.testId}
                >
                  <a.icon aria-hidden />
                  {a.label}
                </Button>
              ))}
              {isAgent && !host.revoked && (
                <Button
                  variant="outline"
                  className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                  onClick={() => setRevoking(true)}
                  data-testid="host-revoke"
                >
                  <ShieldOff aria-hidden />
                  Revoke
                </Button>
              )}
              {/* The built-in host can go once no replica serves it any more. */}
              {(isAgent || !host.online) && (
                <Button
                  variant="outline"
                  className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                  onClick={() => setDeleting(true)}
                  data-testid="host-delete"
                >
                  <Trash2 aria-hidden />
                  Delete
                </Button>
              )}
            </>
          )
        }
      />
      <div className="flex flex-col gap-6">
        <StatusCard host={host} />
        <MetricsCard hostId={host.id} />
        <HostForm key={host.updated_at} host={host} canManage={canManage} />
        <div className="grid gap-6 xl:grid-cols-2">
          <SessionsCard detail={detail} />
          <ImagesCard images={detail.images} />
        </div>
      </div>

      <ConfirmDialog
        open={!!confirmState}
        onOpenChange={(o) => !o && setConfirmState(null)}
        title={confirmState === 'draining' ? `Drain ${host.name}?` : `Disable ${host.name}?`}
        description={
          confirmState === 'draining'
            ? 'Its running sessions continue, but no new session starts on it. Use this before maintenance.'
            : 'No session starts on it any more and its staged (pre-started) sessions are removed. Running user sessions continue until they end.'
        }
        confirmLabel={confirmState === 'draining' ? 'Drain' : 'Disable'}
        destructive={confirmState === 'disabled'}
        onConfirm={() => setState(confirmState!)}
      />
      <ConfirmDialog
        open={revoking}
        onOpenChange={setRevoking}
        title={`Revoke ${host.name}?`}
        description="Its certificate is revoked and its tunnel closed: the manager stops reaching it. To use the machine again, enroll it with a new join token."
        confirmLabel="Revoke"
        onConfirm={async () => {
          await revoke.mutateAsync(host.id);
          toast.success(`${host.name} revoked.`);
        }}
      />
      <ConfirmDialog
        open={deleting}
        onOpenChange={setDeleting}
        title={`Delete ${host.name}?`}
        description="The host is forgotten. It must have no sessions, and be revoked or offline. Its containers and volumes on the machine are not touched."
        confirmLabel="Delete host"
        onConfirm={async () => {
          try {
            await del.mutateAsync(host.id);
          } catch (err) {
            if (isApiError(err, 409, 'host_connected')) {
              throw new Error(`${err.message} Revoke the host (or stop its agent) first, then delete it.`, { cause: err });
            }
            if (isApiError(err, 409, 'host_in_use')) {
              throw new Error(`${err.message} Drain the host and wait for its sessions to end, then delete it.`, {
                cause: err,
              });
            }
            throw err;
          }
          toast.success(`${host.name} deleted.`);
          void navigate({ to: '/admin/hosts' });
        }}
      />
    </div>
  );
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-words text-sm">{children}</dd>
    </div>
  );
}

function StatusCard({ host }: { host: Host }) {
  const s = host.status;
  const now = useNow(15_000);
  const known = hasStatus(host);
  const cpuAlloc = host.cpu_cores_allocated;
  const memAllocBytes = host.memory_mb_allocated * 1024 * 1024;
  return (
    <Card data-testid="host-status">
      <CardHeader>
        <CardTitle>Status</CardTitle>
        <CardDescription>
          {known ? (
            <>
              Reported <span title={formatDateTime(s.collected_at)}>{formatRelative(s.collected_at, now)}</span>.
            </>
          ) : (
            'The host has not reported its status yet.'
          )}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-5">
        {known && (
          <div className="grid gap-4 sm:grid-cols-3">
            <UsageBar fraction={s.cpu_usage} label={`CPU · load ${s.load1.toFixed(2)}`} />
            <UsageBar fraction={ratio(s.mem_used, s.mem_total)} label={`Memory · ${usedOfTotal(s.mem_used, s.mem_total) ?? '—'}`} />
            <UsageBar
              fraction={ratio(s.disk_used, s.disk_total)}
              label={`Disk · ${usedOfTotal(s.disk_used, s.disk_total) ?? '—'}`}
            />
          </div>
        )}
        <dl className="grid gap-x-6 gap-y-3 sm:grid-cols-2 lg:grid-cols-4">
          <Fact label="Hostname">{s.hostname || '—'}</Fact>
          <Fact label="Operating system">{[s.os, s.arch].filter(Boolean).join(' · ') || '—'}</Fact>
          <Fact label="Kernel">{s.kernel || '—'}</Fact>
          <Fact label="Docker">{s.docker_version || '—'}</Fact>
          <Fact label="CPUs">{s.cpus || '—'}</Fact>
          <Fact label="Running containers">{known ? s.containers : '—'}</Fact>
          <Fact label="Sessions">
            {host.sessions}
            {host.max_sessions > 0 ? ` of at most ${host.max_sessions}` : ''}
          </Fact>
          <Fact label="Allocated to sessions">
            {cpuAlloc.toLocaleString(undefined, { maximumFractionDigits: 2 })} CPU
            {host.memory_mb_allocated > 0 ? ` · ${formatBytes(memAllocBytes)}` : ''}
          </Fact>
          <Fact label="Runtimes">
            {s.runtimes.length ? (
              <div className="flex flex-wrap gap-1">
                {s.runtimes.map((r) => (
                  <Badge key={r} variant="outline" className="font-mono font-normal">
                    {r}
                  </Badge>
                ))}
              </div>
            ) : (
              '—'
            )}
          </Fact>
          <Fact label="GPUs">
            {s.gpus.length ? (
              <ul className="flex flex-col gap-0.5" data-testid="host-gpus">
                {s.gpus.map((g) => (
                  <li key={`${g.kind}:${g.device}`} className="text-xs">
                    <Badge variant="secondary" className="mr-1 uppercase">
                      {g.vendor}
                    </Badge>
                    <code>{g.device}</code>
                    {g.pci && <span className="text-muted-foreground"> · {g.pci}</span>}
                  </li>
                ))}
              </ul>
            ) : (
              'None'
            )}
          </Fact>
          <Fact label="Labels">
            <LabelBadges labels={host.labels} empty="None" />
          </Fact>
          {host.kind === 'agent' && (
            <>
              <Fact label="Agent version">
                <span className="font-mono text-xs">{host.version || '—'}</span>
              </Fact>
              <Fact label="Connected from">
                <span className="font-mono text-xs">{host.address || '—'}</span>
              </Fact>
              <Fact label="Certificate">
                {host.revoked ? (
                  <Badge variant="destructive">Revoked</Badge>
                ) : host.cert_expires_at ? (
                  <span title={host.cert_serial}>Expires {formatDateTime(host.cert_expires_at)}</span>
                ) : (
                  '—'
                )}
              </Fact>
              <Fact label="Last seen">
                <span title={formatDateTime(host.last_seen_at)}>
                  {host.last_seen_at ? formatRelative(host.last_seen_at, now) : 'Never'}
                </span>
              </Fact>
              {host.autoscale_id && (
                <Fact label="Created by autoscaling">
                  <span className="font-mono text-xs">{host.provider_instance_id || 'yes'}</span>
                </Fact>
              )}
            </>
          )}
        </dl>
      </CardContent>
    </Card>
  );
}

const RANGES = [
  { hours: 1, label: 'Last hour' },
  { hours: 6, label: 'Last 6 hours' },
  { hours: 24, label: 'Last 24 hours' },
  { hours: 72, label: 'Last 3 days' },
  { hours: 168, label: 'Last 7 days' },
];

const pct = (v: number) => `${Math.round(v)}%`;
const count = (v: number) => v.toLocaleString(undefined, { maximumFractionDigits: 0 });

function MetricsCard({ hostId }: { hostId: string }) {
  const [hours, setHours] = useState(24);
  const metrics = useHostMetrics(hostId, hours);
  const data: HostMetric[] = metrics.data ?? [];
  const cpu: MetricPoint[] = data.map((m) => ({ t: m.ts, v: m.cpu * 100 }));
  const mem: MetricPoint[] = data.map((m) => ({
    t: m.ts,
    v: m.mem_total > 0 ? (m.mem_used / m.mem_total) * 100 : 0,
    detail: m.mem_total > 0 ? `${formatBytes(m.mem_used)} / ${formatBytes(m.mem_total)}` : undefined,
  }));
  const sessions: MetricPoint[] = data.map((m) => ({ t: m.ts, v: m.sessions }));

  return (
    <Card data-testid="host-metrics">
      <CardHeader className="flex-row items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <CardTitle>Load</CardTitle>
          <CardDescription>One sample per minute, kept 7 days.</CardDescription>
        </div>
        <Select
          aria-label="Period"
          value={String(hours)}
          onChange={(e) => setHours(Number(e.target.value))}
          wrapperClassName="w-40"
          data-testid="host-metrics-hours"
        >
          {RANGES.map((r) => (
            <option key={r.hours} value={r.hours}>
              {r.label}
            </option>
          ))}
        </Select>
      </CardHeader>
      <CardContent>
        <ErrorAlert error={metrics.error} onRetry={() => void metrics.refetch()} />
        {metrics.isPending ? (
          <Spinner label="Loading samples…" />
        ) : data.length === 0 ? (
          !metrics.error && <p className="py-8 text-center text-sm text-muted-foreground">No samples in this period.</p>
        ) : (
          <div className="grid gap-6 lg:grid-cols-3">
            <ChartBlock title="CPU">
              <MetricChart points={cpu} label="CPU usage" format={pct} max={100} spanHours={hours} testId="chart-cpu" />
            </ChartBlock>
            <ChartBlock title="Memory">
              <MetricChart points={mem} label="Memory usage" format={pct} max={100} spanHours={hours} testId="chart-memory" />
            </ChartBlock>
            <ChartBlock title="Sessions">
              <MetricChart points={sessions} label="Sessions" format={count} spanHours={hours} testId="chart-sessions" />
            </ChartBlock>
          </div>
        )}
      </CardContent>
    </Card>
  );
}

function ChartBlock({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <h4 className="text-sm font-medium">{title}</h4>
      {children}
    </div>
  );
}

/** Number field kept as text while typing. */
function NumberField({
  id,
  label,
  hint,
  value,
  onChange,
  step = 1,
  max,
  error,
}: {
  id: string;
  label: string;
  hint: string;
  value: string;
  onChange: (v: string) => void;
  step?: number;
  max: number;
  error?: string;
}) {
  return (
    <FormField label={label} htmlFor={id} hint={hint} error={error}>
      <Input
        id={id}
        type="number"
        required
        min={0}
        max={max}
        step={step}
        className="tabular-nums"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        data-testid={id}
      />
    </FormField>
  );
}

function HostForm({ host, canManage }: { host: Host; canManage: boolean }) {
  const update = useUpdateHost();
  const zones = useZones();
  const [name, setName] = useState(host.name);
  const [zoneId, setZoneId] = useState(host.zone_id);
  const [state, setState] = useState<HostState>(host.state);
  const [labels, setLabels] = useState<KeyValuePair[]>(() => toPairs(host.labels));
  const [maxSessions, setMaxSessions] = useState(String(host.max_sessions));
  const [cpuOver, setCpuOver] = useState(String(host.cpu_overcommit));
  const [memOver, setMemOver] = useState(String(host.memory_overcommit));
  const [perGpu, setPerGpu] = useState(String(host.sessions_per_gpu));

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: HostInput = {
      name: name.trim(),
      zone_id: zoneId,
      state,
      labels: fromPairs(labels),
      max_sessions: Number(maxSessions),
      cpu_overcommit: Number(cpuOver),
      memory_overcommit: Number(memOver),
      sessions_per_gpu: Number(perGpu),
    };
    update.mutate({ id: host.id, body }, { onSuccess: (h) => toast.success(`${h.name} saved.`) });
  };

  const err = update.error;
  const zoneList = [...(zones.data ?? [])].sort((a, b) => a.name.localeCompare(b.name));
  return (
    <form onSubmit={onSubmit}>
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-6">
        <Card>
          <CardHeader>
            <CardTitle>Settings</CardTitle>
            <CardDescription>
              Workspaces with host labels only run on hosts that carry them. Limits keep a host from taking more sessions
              than it can run.
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <FormField label="Name" htmlFor="host-name" error={fieldError(err, 'name')}>
              <Input id="host-name" required value={name} onChange={(e) => setName(e.target.value)} data-testid="host-name" />
            </FormField>
            <FormField
              label="Zone"
              htmlFor="host-zone"
              hint="Sessions of a zone run on its hosts; users reach them through the zone’s address."
              error={fieldError(err, 'zone_id')}
            >
              <Select id="host-zone" value={zoneId} onChange={(e) => setZoneId(e.target.value)} data-testid="host-zone">
                {!zoneList.some((z) => z.id === zoneId) && <option value={zoneId}>{host.zone_name || zoneId}</option>}
                {zoneList.map((z) => (
                  <option key={z.id} value={z.id}>
                    {z.name}
                    {z.is_default ? ' (default)' : ''}
                  </option>
                ))}
              </Select>
            </FormField>
            <FormField label="State" htmlFor="host-state" hint={HOST_STATE_LABELS[state]} error={fieldError(err, 'state')}>
              <Select
                id="host-state"
                value={state}
                onChange={(e) => setState(e.target.value as HostState)}
                data-testid="host-state-select"
              >
                <option value="active">Active</option>
                <option value="draining">Draining</option>
                <option value="disabled">Disabled</option>
              </Select>
            </FormField>
            <NumberField
              id="host-max-sessions"
              label="Max sessions"
              hint="0 = no limit."
              value={maxSessions}
              onChange={setMaxSessions}
              max={10000}
              error={fieldError(err, 'max_sessions')}
            />
            <NumberField
              id="host-cpu-overcommit"
              label="CPU overcommit"
              hint="Session CPU limits may add up to this many times the host’s CPUs. 0 = no limit."
              value={cpuOver}
              onChange={setCpuOver}
              step={0.1}
              max={100}
              error={fieldError(err, 'cpu_overcommit')}
            />
            <NumberField
              id="host-memory-overcommit"
              label="Memory overcommit"
              hint="Session memory limits may add up to this many times the host’s memory. 0 = no limit."
              value={memOver}
              onChange={setMemOver}
              step={0.1}
              max={100}
              error={fieldError(err, 'memory_overcommit')}
            />
            <NumberField
              id="host-sessions-per-gpu"
              label="Sessions per GPU"
              hint="GPU sessions each GPU takes. 0 = no limit."
              value={perGpu}
              onChange={setPerGpu}
              max={1000}
              error={fieldError(err, 'sessions_per_gpu')}
            />
            <FormField
              label="Labels"
              className="sm:col-span-2"
              hint="Keys: lowercase letters, digits and . _ / - (e.g. gpu=nvidia, region=eu)."
              error={fieldError(err, 'labels')}
            >
              <KeyValueEditor
                value={labels}
                onChange={setLabels}
                keyPlaceholder="key"
                valuePlaceholder="value"
                addLabel="Add label"
                disabled={!canManage}
                data-testid="host-labels"
              />
            </FormField>
          </CardContent>
        </Card>
        <ErrorAlert error={err} />
      </fieldset>
      {canManage && (
        <FormFooter>
          <Button type="submit" loading={update.isPending} data-testid="save">
            Save
          </Button>
        </FormFooter>
      )}
    </form>
  );
}

function SessionsCard({ detail }: { detail: HostDetail }) {
  const canViewSessions = useCan()('sessions.view');
  const now = useNow(15_000);
  const list = [...detail.sessions].sort((a, b) => b.created_at.localeCompare(a.created_at));
  return (
    <Card data-testid="host-sessions">
      <CardHeader>
        <CardTitle>Sessions</CardTitle>
        <CardDescription>Sessions on this host that have not ended, staged ones included.</CardDescription>
      </CardHeader>
      <CardContent>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Session</TableHead>
              <TableHead>User</TableHead>
              <TableHead>Workspace</TableHead>
              <TableHead>State</TableHead>
              <TableHead>Created</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {list.length === 0 && <TableEmpty colSpan={5}>No sessions on this host.</TableEmpty>}
            {list.map((s) => (
              <TableRow key={s.id} data-testid="host-session-row" data-id={s.id}>
                <TableCell>
                  {canViewSessions && s.username ? (
                    <Link
                      to="/admin/sessions/$sessionId"
                      params={{ sessionId: s.id }}
                      className="font-mono text-xs hover:underline"
                    >
                      {s.id}
                    </Link>
                  ) : (
                    <span className="font-mono text-xs">{s.id}</span>
                  )}
                </TableCell>
                <TableCell>{s.username || <Badge variant="info">Staged</Badge>}</TableCell>
                <TableCell>{s.workspace_name}</TableCell>
                <TableCell>
                  <SessionStateBadge state={s.state as SessionState} />
                </TableCell>
                <TableCell className="whitespace-nowrap" title={formatDateTime(s.created_at)}>
                  {formatRelative(s.created_at, now)}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </CardContent>
    </Card>
  );
}

function ImagesCard({ images }: { images: HostImage[] }) {
  const canListWorkspaces = useCan()('workspaces.view');
  const workspaces = useWorkspaces({ enabled: canListWorkspaces });
  const now = useNow(15_000);
  const wsName = new Map((workspaces.data ?? []).map((w) => [w.id, w.name]));
  const list = [...images].sort((a, b) =>
    (wsName.get(a.workspace_id) ?? a.workspace_id).localeCompare(wsName.get(b.workspace_id) ?? b.workspace_id),
  );
  return (
    <Card data-testid="host-images">
      <CardHeader>
        <CardTitle>Workspace images</CardTitle>
        <CardDescription>Images pulled on this host. Sessions start faster where their image is ready.</CardDescription>
      </CardHeader>
      <CardContent>
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Workspace</TableHead>
              <TableHead>Digest</TableHead>
              <TableHead>Status</TableHead>
              <TableHead>Updated</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {list.length === 0 && <TableEmpty colSpan={4}>No workspace image on this host yet.</TableEmpty>}
            {list.map((img) => (
              <TableRow key={img.workspace_id} data-testid="host-image-row" data-status={img.status}>
                <TableCell>
                  {wsName.has(img.workspace_id) ? (
                    <Link
                      to="/admin/workspaces/$workspaceId"
                      params={{ workspaceId: img.workspace_id }}
                      className="hover:underline"
                    >
                      {wsName.get(img.workspace_id)}
                    </Link>
                  ) : (
                    <span className="font-mono text-xs">{img.workspace_id}</span>
                  )}
                </TableCell>
                <TableCell className="font-mono text-xs" title={img.digest}>
                  {shortDigest(img.digest) || '—'}
                </TableCell>
                <TableCell className="max-w-56">
                  <ImageState image={img} />
                </TableCell>
                <TableCell className="whitespace-nowrap" title={formatDateTime(img.updated_at)}>
                  {formatRelative(img.updated_at, now)}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </CardContent>
    </Card>
  );
}

function ImageState({ image }: { image: HostImage }) {
  if (image.status === 'pulling') {
    const p = image.progress;
    const value = p && p.total_bytes > 0 ? (p.current_bytes / p.total_bytes) * 100 : undefined;
    return (
      <div className="flex w-40 flex-col gap-1">
        <Badge variant="info">
          <Loader2 className="animate-spin" aria-hidden />
          Pulling{value !== undefined ? ` ${Math.floor(value)}%` : '…'}
        </Badge>
        <Progress value={value} />
      </div>
    );
  }
  if (image.status === 'error') {
    return (
      <div className="flex flex-col gap-0.5">
        <Badge variant="destructive">Error</Badge>
        {image.error && (
          <span className="truncate text-xs text-destructive" title={image.error}>
            {image.error}
          </span>
        )}
      </div>
    );
  }
  return <Badge variant="success">Ready</Badge>;
}
