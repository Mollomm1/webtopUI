import { Download, Eye, FlaskConical, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { fieldError, isApiError } from '@/api/errors';
import {
  useAutoscaleConfigs,
  useAutoscaleKinds,
  useAutoscalePreview,
  useAutoscaleProviders,
  useCreateAutoscaleConfig,
  useCreateAutoscaleProvider,
  useDeleteAutoscaleConfig,
  useDeleteAutoscaleProvider,
  useUpdateAutoscaleConfig,
  useUpdateAutoscaleProvider,
  useZones,
} from '@/api/hosts';
import type {
  AutoscaleConfig,
  AutoscaleConfigInput,
  AutoscaleKind,
  AutoscaleProvider,
  AutoscaleProviderInput,
} from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import {
  DynamicFields,
  dynamicSecrets,
  dynamicTypedConfig,
  dynamicValues,
  type DynamicValues,
} from '@/components/DynamicFields';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { fromPairs, KeyValueEditor, toPairs, type KeyValuePair } from '@/components/KeyValueEditor';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button, buttonVariants } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Spinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatDuration, formatRelative } from '@/lib/utils';
import { HostsHeader, useHostsAccess } from './hosts/HostsHeader';
import { LabelBadges } from './hosts/hostUi';

const dangerClass = 'text-destructive hover:bg-destructive/10 hover:text-destructive';

export function AutoscalingPage() {
  const { canManage, readOnlyNote } = useHostsAccess();
  return (
    <div>
      <HostsHeader
        description={
          <>
            Create agent hosts in a cloud or hypervisor account when a zone runs out of room, and remove them when they
            stay empty. Works best with the bin-pack scheduler.{readOnlyNote}
          </>
        }
      />
      <div className="flex flex-col gap-6">
        <ConfigsCard canManage={canManage} />
        <ProvidersCard canManage={canManage} />
      </div>
    </div>
  );
}

/* ---------- Providers ---------- */

function ProvidersCard({ canManage }: { canManage: boolean }) {
  const kinds = useAutoscaleKinds();
  const providers = useAutoscaleProviders();
  const del = useDeleteAutoscaleProvider();
  const [editing, setEditing] = useState<AutoscaleProvider | 'new' | null>(null);
  const [deleting, setDeleting] = useState<AutoscaleProvider | null>(null);
  const kindLabel = new Map((kinds.data ?? []).map((k) => [k.kind, k.label]));
  const list = [...(providers.data ?? [])].sort((a, b) => a.name.localeCompare(b.name));
  const cols = 4;

  return (
    <Card data-testid="autoscale-providers">
      <CardHeader className="flex-row items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <CardTitle>Provider accounts</CardTitle>
          <CardDescription>
            Where hosts are created: a Hetzner Cloud project or a Proxmox VE cluster. A Proxmox template needs the
            template script: run it as root in a VM with Docker, then convert the VM to a template.
          </CardDescription>
        </div>
        <div className="flex shrink-0 flex-wrap justify-end gap-2">
          <a
            href="/api/v1/admin/autoscale/proxmox-template.sh"
            download
            className={buttonVariants({ variant: 'outline', size: 'sm' })}
            data-testid="autoscale-template-script"
          >
            <Download aria-hidden />
            Template script
          </a>
          {canManage && (
            <Button size="sm" onClick={() => setEditing('new')} data-testid="autoscale-provider-create">
              <Plus aria-hidden />
              New provider
            </Button>
          )}
        </div>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <ErrorAlert error={providers.error ?? kinds.error} onRetry={() => void providers.refetch()} />
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead>Kind</TableHead>
              <TableHead>Stored secrets</TableHead>
              <TableHead className="text-right">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {providers.isPending && (
              <TableEmpty colSpan={cols}>
                <Spinner label="Loading providers…" />
              </TableEmpty>
            )}
            {providers.data && list.length === 0 && (
              <TableEmpty colSpan={cols}>No provider accounts. Add one before creating a configuration.</TableEmpty>
            )}
            {list.map((p) => (
              <TableRow key={p.id} data-testid="row" data-id={p.id} data-name={p.name}>
                <TableCell className="font-medium">{p.name}</TableCell>
                <TableCell>
                  <Badge variant="outline">{kindLabel.get(p.kind) ?? p.kind}</Badge>
                </TableCell>
                <TableCell>
                  {p.secrets_set.length ? (
                    <div className="flex flex-wrap gap-1">
                      {p.secrets_set.map((k) => (
                        <Badge key={k} variant="success" className="font-mono font-normal">
                          {k}
                        </Badge>
                      ))}
                    </div>
                  ) : (
                    <span className="text-muted-foreground">None</span>
                  )}
                </TableCell>
                <TableCell>
                  <div className="flex justify-end gap-1">
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      onClick={() => setEditing(p)}
                      title={canManage ? 'Edit' : 'View'}
                      aria-label={`${canManage ? 'Edit' : 'View'} ${p.name}`}
                      data-testid="autoscale-provider-edit"
                    >
                      {canManage ? <Pencil /> : <Eye />}
                    </Button>
                    {canManage && (
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        className={dangerClass}
                        onClick={() => setDeleting(p)}
                        title="Delete"
                        aria-label={`Delete ${p.name}`}
                        data-testid="autoscale-provider-delete"
                      >
                        <Trash2 />
                      </Button>
                    )}
                  </div>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </CardContent>
      <Dialog open={!!editing} onOpenChange={(o) => !o && setEditing(null)} className="max-w-2xl">
        {editing &&
          (kinds.data ? (
            <ProviderForm
              provider={editing === 'new' ? undefined : editing}
              kinds={kinds.data}
              canManage={canManage}
              onDone={() => setEditing(null)}
            />
          ) : kinds.error ? (
            <ErrorAlert error={kinds.error} onRetry={() => void kinds.refetch()} />
          ) : (
            <Spinner label="Loading provider kinds…" />
          ))}
      </Dialog>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete provider ${deleting?.name ?? ''}?`}
        description="Only a provider no configuration uses can be deleted. Hosts already created stay."
        confirmLabel="Delete provider"
        onConfirm={async () => {
          if (!deleting) return;
          try {
            await del.mutateAsync(deleting.id);
          } catch (err) {
            if (isApiError(err, 409)) {
              throw new Error(`${err.message} Delete or change the configurations that use it first.`, { cause: err });
            }
            throw err;
          }
          toast.success(`Provider ${deleting.name} deleted.`);
        }}
      />
    </Card>
  );
}

function ProviderForm({
  provider,
  kinds,
  canManage,
  onDone,
}: {
  provider?: AutoscaleProvider;
  kinds: AutoscaleKind[];
  canManage: boolean;
  onDone: () => void;
}) {
  const create = useCreateAutoscaleProvider();
  const update = useUpdateAutoscaleProvider();
  const mutation = provider ? update : create;
  const [kind, setKind] = useState<string>(provider?.kind ?? kinds[0]?.kind ?? 'hetzner');
  const def = kinds.find((k) => k.kind === kind);
  const fields = def?.fields ?? [];
  const [name, setName] = useState(provider?.name ?? '');
  const [values, setValues] = useState<DynamicValues>(() => dynamicValues(fields, provider?.config));
  const [cleared, setCleared] = useState<string[]>([]);

  const changeKind = (k: string) => {
    setKind(k);
    setValues(dynamicValues(kinds.find((x) => x.kind === k)?.fields ?? []));
  };

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: AutoscaleProviderInput = {
      name: name.trim(),
      config: dynamicTypedConfig(fields, values),
      secrets: dynamicSecrets(fields, values, cleared),
    };
    if (!provider) body.kind = kind as AutoscaleProviderInput['kind'];
    if (provider) {
      update.mutate(
        { id: provider.id, body },
        {
          onSuccess: (p) => {
            toast.success(`Provider ${p.name} saved.`);
            onDone();
          },
        },
      );
    } else {
      create.mutate(body, {
        onSuccess: (p) => {
          toast.success(`Provider ${p.name} created.`);
          onDone();
        },
      });
    }
  };

  const err = mutation.error;
  return (
    <form onSubmit={onSubmit} data-testid="autoscale-provider-form">
      <DialogHeader>
        <DialogTitle>{provider ? (canManage ? `Edit ${provider.name}` : provider.name) : 'New provider account'}</DialogTitle>
        <DialogDescription>{def?.description ?? 'Choose the kind of account.'}</DialogDescription>
      </DialogHeader>
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField label="Name" htmlFor="asp-name" error={fieldError(err, 'name')}>
            <Input id="asp-name" required autoFocus value={name} onChange={(e) => setName(e.target.value)} data-testid="asp-name" />
          </FormField>
          <FormField
            label="Kind"
            htmlFor="asp-kind"
            hint={provider ? 'The kind cannot change.' : undefined}
            error={fieldError(err, 'kind')}
          >
            <Select
              id="asp-kind"
              value={kind}
              disabled={!!provider}
              onChange={(e) => changeKind(e.target.value)}
              data-testid="asp-kind"
            >
              {!def && <option value={kind}>{kind}</option>}
              {kinds.map((k) => (
                <option key={k.kind} value={k.kind}>
                  {k.label}
                </option>
              ))}
            </Select>
          </FormField>
        </div>
        <DynamicFields
          fields={fields}
          values={values}
          onChange={(k, v) => setValues((cur) => ({ ...cur, [k]: v }))}
          storedSecrets={provider?.secrets_set}
          clearedSecrets={cleared}
          onToggleClear={(k) => setCleared((cur) => (cur.includes(k) ? cur.filter((x) => x !== k) : [...cur, k]))}
          error={err}
          idPrefix="asp"
          disabled={!canManage}
        />
        <ErrorAlert error={err} />
      </fieldset>
      <DialogFooter>
        <Button variant="outline" onClick={onDone}>
          {canManage ? 'Cancel' : 'Close'}
        </Button>
        {canManage && (
          <Button type="submit" loading={mutation.isPending} data-testid="asp-save">
            {provider ? 'Save' : 'Create provider'}
          </Button>
        )}
      </DialogFooter>
    </form>
  );
}

/* ---------- Configurations ---------- */

function ConfigsCard({ canManage }: { canManage: boolean }) {
  const configs = useAutoscaleConfigs();
  const providers = useAutoscaleProviders();
  const zones = useZones();
  const del = useDeleteAutoscaleConfig();
  const now = useNow(30_000);
  const [editing, setEditing] = useState<AutoscaleConfig | 'new' | null>(null);
  const [deleting, setDeleting] = useState<AutoscaleConfig | null>(null);
  const [previewing, setPreviewing] = useState<AutoscaleConfig | null>(null);
  const zoneName = new Map((zones.data ?? []).map((z) => [z.id, z.name]));
  const providerName = new Map((providers.data ?? []).map((p) => [p.id, p.name]));
  const list = [...(configs.data ?? [])].sort((a, b) => a.name.localeCompare(b.name));
  const cols = 7;

  return (
    <Card data-testid="autoscale-configs">
      <CardHeader className="flex-row items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <CardTitle>Configurations</CardTitle>
          <CardDescription>
            One per zone and provider: how many hosts to keep, and how much free room. Created disabled; use Preview
            before enabling one.
          </CardDescription>
        </div>
        {canManage && (
          <Button
            size="sm"
            onClick={() => setEditing('new')}
            disabled={providers.data?.length === 0}
            title={providers.data?.length === 0 ? 'Add a provider account first' : undefined}
            data-testid="autoscale-config-create"
          >
            <Plus aria-hidden />
            New configuration
          </Button>
        )}
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <ErrorAlert error={configs.error} onRetry={() => void configs.refetch()} />
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead>Zone · provider</TableHead>
              <TableHead>Status</TableHead>
              <TableHead className="text-right">Hosts</TableHead>
              <TableHead className="text-right">Free slots</TableHead>
              <TableHead>Last action</TableHead>
              <TableHead className="text-right">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {configs.isPending && (
              <TableEmpty colSpan={cols}>
                <Spinner label="Loading configurations…" />
              </TableEmpty>
            )}
            {configs.data && list.length === 0 && <TableEmpty colSpan={cols}>No autoscaling configurations.</TableEmpty>}
            {list.map((c) => (
              <TableRow key={c.id} data-testid="row" data-id={c.id} data-name={c.name} data-enabled={c.enabled}>
                <TableCell>
                  <div className="font-medium">{c.name}</div>
                  <LabelBadges labels={c.host_labels} empty="" />
                </TableCell>
                <TableCell>
                  <div>{zoneName.get(c.zone_id) ?? <span className="font-mono text-xs">{c.zone_id}</span>}</div>
                  <div className="text-xs text-muted-foreground">{providerName.get(c.provider_id) ?? c.provider_id}</div>
                </TableCell>
                <TableCell>
                  {c.enabled ? <Badge variant="success">Enabled</Badge> : <Badge>Disabled</Badge>}
                </TableCell>
                <TableCell className="text-right tabular-nums whitespace-nowrap">
                  {c.min_hosts}–{c.max_hosts}
                </TableCell>
                <TableCell className="text-right tabular-nums whitespace-nowrap">
                  {c.standby_slots}
                  <div className="text-xs text-muted-foreground">{c.slots_per_host} per host</div>
                </TableCell>
                <TableCell className="max-w-72">
                  {c.last_action ? (
                    <>
                      <div className="truncate text-sm" title={c.last_action}>
                        {c.last_action}
                      </div>
                      <div className="text-xs text-muted-foreground" title={formatDateTime(c.last_action_at)}>
                        {formatRelative(c.last_action_at, now)}
                      </div>
                    </>
                  ) : (
                    <span className="text-muted-foreground">None yet</span>
                  )}
                  {c.last_error && (
                    <div className="truncate text-xs text-destructive" title={c.last_error} data-testid="autoscale-last-error">
                      {c.last_error}
                    </div>
                  )}
                </TableCell>
                <TableCell>
                  <div className="flex justify-end gap-1">
                    {canManage && (
                      <Button size="sm" variant="outline" onClick={() => setPreviewing(c)} data-testid="autoscale-preview">
                        <FlaskConical aria-hidden />
                        Preview
                      </Button>
                    )}
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      onClick={() => setEditing(c)}
                      title={canManage ? 'Edit' : 'View'}
                      aria-label={`${canManage ? 'Edit' : 'View'} ${c.name}`}
                      data-testid="autoscale-config-edit"
                    >
                      {canManage ? <Pencil /> : <Eye />}
                    </Button>
                    {canManage && (
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        className={dangerClass}
                        onClick={() => setDeleting(c)}
                        title="Delete"
                        aria-label={`Delete ${c.name}`}
                        data-testid="autoscale-config-delete"
                      >
                        <Trash2 />
                      </Button>
                    )}
                  </div>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </CardContent>
      <Dialog open={!!editing} onOpenChange={(o) => !o && setEditing(null)} className="max-w-2xl">
        {editing && (
          <ConfigForm config={editing === 'new' ? undefined : editing} canManage={canManage} onDone={() => setEditing(null)} />
        )}
      </Dialog>
      <Dialog open={!!previewing} onOpenChange={(o) => !o && setPreviewing(null)} className="max-w-2xl">
        {previewing && <PreviewView config={previewing} onClose={() => setPreviewing(null)} />}
      </Dialog>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete configuration ${deleting?.name ?? ''}?`}
        description="Autoscaling stops for it. Hosts it created stay until you remove them."
        confirmLabel="Delete configuration"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success(`Configuration ${deleting.name} deleted.`);
        }}
      />
    </Card>
  );
}

const NUMBERS = [
  { key: 'min_hosts', label: 'Minimum hosts', hint: 'Kept even when idle.', min: 0, max: 1000 },
  { key: 'max_hosts', label: 'Maximum hosts', hint: 'Never more than this.', min: 1, max: 1000 },
  { key: 'standby_slots', label: 'Standby slots', hint: 'Free session slots to keep in the zone.', min: 0, max: 10000 },
  { key: 'slots_per_host', label: 'Slots per host', hint: 'Sessions one new host takes.', min: 1, max: 1000 },
  {
    key: 'scale_down_delay_seconds',
    label: 'Scale-down delay (seconds)',
    hint: 'How long a host stays empty before it is removed (60 s – 7 days).',
    min: 60,
    max: 604800,
  },
  {
    key: 'boot_timeout_seconds',
    label: 'Boot timeout (seconds)',
    hint: 'A new host whose agent has not connected by then is deleted (60–7200).',
    min: 60,
    max: 7200,
  },
] as const;

type NumberKey = (typeof NUMBERS)[number]['key'];

function ConfigForm({ config, canManage, onDone }: { config?: AutoscaleConfig; canManage: boolean; onDone: () => void }) {
  const create = useCreateAutoscaleConfig();
  const update = useUpdateAutoscaleConfig();
  const mutation = config ? update : create;
  const zones = useZones();
  const providers = useAutoscaleProviders();
  const [name, setName] = useState(config?.name ?? '');
  const [zoneId, setZoneId] = useState(config?.zone_id ?? '');
  const [providerId, setProviderId] = useState(config?.provider_id ?? '');
  const [enabled, setEnabled] = useState(config?.enabled ?? false);
  const [numbers, setNumbers] = useState<Record<NumberKey, string>>({
    min_hosts: String(config?.min_hosts ?? 0),
    max_hosts: String(config?.max_hosts ?? 3),
    standby_slots: String(config?.standby_slots ?? 0),
    slots_per_host: String(config?.slots_per_host ?? 10),
    scale_down_delay_seconds: String(config?.scale_down_delay_seconds ?? 900),
    boot_timeout_seconds: String(config?.boot_timeout_seconds ?? 900),
  });
  const [labels, setLabels] = useState<KeyValuePair[]>(() => toPairs(config?.host_labels));
  const [agentImage, setAgentImage] = useState(config?.agent_image ?? '');
  const [namePrefix, setNamePrefix] = useState(config?.name_prefix ?? '');

  const zoneList = [...(zones.data ?? [])].sort((a, b) => Number(b.is_default) - Number(a.is_default) || a.name.localeCompare(b.name));
  const providerList = [...(providers.data ?? [])].sort((a, b) => a.name.localeCompare(b.name));
  const effectiveZone = zoneId || zoneList.find((z) => z.is_default)?.id || zoneList[0]?.id || '';
  const effectiveProvider = providerId || providerList[0]?.id || '';

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: AutoscaleConfigInput = {
      name: name.trim(),
      zone_id: effectiveZone,
      provider_id: effectiveProvider,
      enabled,
      min_hosts: Number(numbers.min_hosts),
      max_hosts: Number(numbers.max_hosts),
      standby_slots: Number(numbers.standby_slots),
      slots_per_host: Number(numbers.slots_per_host),
      scale_down_delay_seconds: Number(numbers.scale_down_delay_seconds),
      boot_timeout_seconds: Number(numbers.boot_timeout_seconds),
      host_labels: fromPairs(labels),
      agent_image: agentImage.trim(),
      name_prefix: namePrefix.trim(),
    };
    if (config) {
      update.mutate(
        { id: config.id, body },
        {
          onSuccess: (c) => {
            toast.success(`Configuration ${c.name} saved.`);
            onDone();
          },
        },
      );
    } else {
      create.mutate(body, {
        onSuccess: (c) => {
          toast.success(
            c.enabled ? `Configuration ${c.name} created and enabled.` : `Configuration ${c.name} created (disabled).`,
          );
          onDone();
        },
      });
    }
  };

  const err = mutation.error;
  const delay = Number(numbers.scale_down_delay_seconds);
  return (
    <form onSubmit={onSubmit} data-testid="autoscale-config-form">
      <DialogHeader>
        <DialogTitle>{config ? (canManage ? `Edit ${config.name}` : config.name) : 'New autoscaling configuration'}</DialogTitle>
        <DialogDescription>
          New hosts are created when the zone has fewer free slots than the standby, and removed after staying empty
          for the scale-down delay.
        </DialogDescription>
      </DialogHeader>
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField label="Name" htmlFor="asc-name" error={fieldError(err, 'name')}>
            <Input id="asc-name" required autoFocus value={name} onChange={(e) => setName(e.target.value)} data-testid="asc-name" />
          </FormField>
          <FormField label="Zone" htmlFor="asc-zone" error={fieldError(err, 'zone_id')}>
            <Select id="asc-zone" required value={effectiveZone} onChange={(e) => setZoneId(e.target.value)} data-testid="asc-zone">
              {zoneList.length === 0 && <option value="">{zones.isPending ? 'Loading…' : 'No zone'}</option>}
              {zoneList.map((z) => (
                <option key={z.id} value={z.id}>
                  {z.name}
                  {z.is_default ? ' (default)' : ''}
                </option>
              ))}
            </Select>
          </FormField>
          <FormField label="Provider account" htmlFor="asc-provider" error={fieldError(err, 'provider_id')}>
            <Select
              id="asc-provider"
              required
              value={effectiveProvider}
              onChange={(e) => setProviderId(e.target.value)}
              data-testid="asc-provider"
            >
              {providerList.length === 0 && <option value="">{providers.isPending ? 'Loading…' : 'No provider'}</option>}
              {providerList.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </Select>
          </FormField>
          <div className="flex flex-col justify-end">
            <SwitchField label="Enabled" description="The leader replica acts on it every minute.">
              <Switch checked={enabled} onCheckedChange={setEnabled} data-testid="asc-enabled" />
            </SwitchField>
          </div>
          {NUMBERS.map((f) => (
            <FormField
              key={f.key}
              label={f.label}
              htmlFor={`asc-${f.key}`}
              hint={
                f.key === 'scale_down_delay_seconds' && Number.isFinite(delay) && delay > 0
                  ? `${f.hint} Now: ${formatDuration(delay)}.`
                  : f.hint
              }
              error={fieldError(err, f.key)}
            >
              <Input
                id={`asc-${f.key}`}
                type="number"
                required
                min={f.min}
                max={f.max}
                step={1}
                className="tabular-nums"
                value={numbers[f.key]}
                onChange={(e) => setNumbers((n) => ({ ...n, [f.key]: e.target.value }))}
                data-testid={`asc-${f.key}`}
              />
            </FormField>
          ))}
          <FormField
            label="Agent image"
            htmlFor="asc-agent-image"
            hint="Empty: the manager’s agent image."
            error={fieldError(err, 'agent_image')}
          >
            <Input
              id="asc-agent-image"
              spellCheck={false}
              autoCapitalize="none"
              className="font-mono text-xs"
              value={agentImage}
              onChange={(e) => setAgentImage(e.target.value)}
              data-testid="asc-agent-image"
            />
          </FormField>
          <FormField
            label="Name prefix"
            htmlFor="asc-name-prefix"
            hint="Of the hosts it creates (letters, digits and -, at most 30)."
            error={fieldError(err, 'name_prefix')}
          >
            <Input
              id="asc-name-prefix"
              spellCheck={false}
              autoCapitalize="none"
              placeholder="webtop"
              value={namePrefix}
              onChange={(e) => setNamePrefix(e.target.value)}
              data-testid="asc-name-prefix"
            />
          </FormField>
        </div>
        <FormField label="Host labels" hint="Given to every host it creates." error={fieldError(err, 'host_labels')}>
          <KeyValueEditor
            value={labels}
            onChange={setLabels}
            keyPlaceholder="key"
            valuePlaceholder="value"
            addLabel="Add label"
            disabled={!canManage}
            data-testid="asc-labels"
          />
        </FormField>
        <ErrorAlert error={err} />
      </fieldset>
      <DialogFooter>
        <Button variant="outline" onClick={onDone}>
          {canManage ? 'Cancel' : 'Close'}
        </Button>
        {canManage && (
          <Button type="submit" loading={mutation.isPending} data-testid="asc-save">
            {config ? 'Save' : 'Create configuration'}
          </Button>
        )}
      </DialogFooter>
    </form>
  );
}

function PreviewView({ config, onClose }: { config: AutoscaleConfig; onClose: () => void }) {
  const preview = useAutoscalePreview(config.id);
  const p = preview.data;
  const d = p?.decision;
  return (
    <div data-testid="autoscale-preview-result">
      <DialogHeader>
        <DialogTitle>Preview of {config.name}</DialogTitle>
        <DialogDescription>What autoscaling would do now, and the provider’s instances. Nothing is changed.</DialogDescription>
      </DialogHeader>
      <div className="flex flex-col gap-4">
        {preview.isFetching && !p && <Spinner label="Asking the provider…" />}
        <ErrorAlert error={preview.error} onRetry={() => void preview.refetch()} />
        {p && !p.ok && (
          <Alert variant="destructive" data-ok="false">
            <AlertTitle>The provider could not be reached</AlertTitle>
            <AlertDescription className="text-foreground/90">{p.error || 'No details were reported.'}</AlertDescription>
          </Alert>
        )}
        {d && (
          <Alert variant={d.create > 0 || (d.remove?.length ?? 0) > 0 ? 'info' : 'success'} data-testid="autoscale-decision">
            <AlertTitle>
              {d.create > 0
                ? `Would create ${d.create} host${d.create === 1 ? '' : 's'}`
                : (d.remove?.length ?? 0) > 0
                  ? `Would remove ${d.remove!.length} host${d.remove!.length === 1 ? '' : 's'}`
                  : 'Nothing to do'}
              {d.create > 0 && (d.remove?.length ?? 0) > 0 ? ` and remove ${d.remove!.length}` : ''}
            </AlertTitle>
            <AlertDescription>
              {(d.remove?.length ?? 0) > 0 && (
                <p>
                  Remove: <span className="font-mono text-xs">{d.remove!.join(', ')}</span>
                </p>
              )}
              {d.reasons.length > 0 && (
                <ul className="mt-1 list-disc pl-4">
                  {d.reasons.map((r) => (
                    <li key={r}>{r}</li>
                  ))}
                </ul>
              )}
            </AlertDescription>
          </Alert>
        )}
        {p?.instances && (
          <div className="flex flex-col gap-2">
            <h4 className="text-sm font-medium">Instances at the provider</h4>
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Name</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead>Address</TableHead>
                  <TableHead>Created</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {p.instances.length === 0 && <TableEmpty colSpan={4}>No instance created by this configuration.</TableEmpty>}
                {p.instances.map((i) => (
                  <TableRow key={i.id}>
                    <TableCell>
                      <div className="font-medium">{i.name}</div>
                      <div className="font-mono text-[11px] text-muted-foreground">{i.id}</div>
                    </TableCell>
                    <TableCell>
                      <Badge variant="outline">{i.status}</Badge>
                    </TableCell>
                    <TableCell className="font-mono text-xs">{i.ip || '—'}</TableCell>
                    <TableCell className="whitespace-nowrap">{formatDateTime(i.created_at)}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
      </div>
      <DialogFooter>
        <Button variant="outline" loading={preview.isFetching} onClick={() => void preview.refetch()}>
          Refresh
        </Button>
        <Button onClick={onClose}>Close</Button>
      </DialogFooter>
    </div>
  );
}
