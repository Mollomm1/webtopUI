import { Eye, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useWorkspaces } from '@/api/admin';
import { fieldError } from '@/api/errors';
import { useZones } from '@/api/hosts';
import { useCreateStaging, useDeleteStaging, useStaging, useUpdateStaging } from '@/api/storage';
import type { StagingConfig, StagingInput } from '@/api/types';
import { BackLink } from '@/components/BackLink';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { PageHeader } from '@/components/PageHeader';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Spinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useCan } from '@/lib/auth';
import { usePageTitle } from '@/lib/branding';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatDuration, formatRelative } from '@/lib/utils';
import { useHostsReadable } from './hosts/hostUi';

export function StagingPage() {
  usePageTitle('Staging');
  const staging = useStaging();
  const del = useDeleteStaging();
  const canManage = useCan()('workspaces.manage');
  const zones = useZones(useHostsReadable().zones);
  const now = useNow(30_000);
  const [editing, setEditing] = useState<StagingConfig | 'new' | null>(null);
  const [deleting, setDeleting] = useState<StagingConfig | null>(null);
  const zoneName = new Map((zones.data ?? []).map((z) => [z.id, z.name]));
  const list = [...(staging.data ?? [])].sort((a, b) => a.workspace_name.localeCompare(b.workspace_name));
  const cols = 7;

  return (
    <div>
      <BackLink to="/admin/workspaces">Workspaces</BackLink>
      <PageHeader
        title="Staging"
        description={
          'Keep sessions started ahead of demand so users get a desktop at once. A staged session goes to the first user who launches its workspace (same zone and language). Refreshes every 10 seconds.' +
          (canManage ? '' : ' Read-only: you do not have the workspaces.manage permission.')
        }
        actions={
          canManage && (
            <Button onClick={() => setEditing('new')} data-testid="staging-create">
              <Plus aria-hidden />
              New staging pool
            </Button>
          )
        }
      />
      <ErrorAlert error={staging.error} onRetry={() => void staging.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Workspace</TableHead>
            <TableHead>Zone</TableHead>
            <TableHead>Ready</TableHead>
            <TableHead>Replaced after</TableHead>
            <TableHead>Locale</TableHead>
            <TableHead>Status</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {staging.isPending && (
            <TableEmpty colSpan={cols}>
              <Spinner label="Loading staging pools…" />
            </TableEmpty>
          )}
          {staging.data && list.length === 0 && (
            <TableEmpty colSpan={cols}>No staging pools. Every session starts when a user launches it.</TableEmpty>
          )}
          {list.map((c) => (
            <TableRow key={c.id} data-testid="row" data-id={c.id} data-workspace={c.workspace_name} data-staged={c.staged}>
              <TableCell className="font-medium">{c.workspace_name}</TableCell>
              <TableCell>
                {c.zone_id ? (
                  (zoneName.get(c.zone_id) ?? <span className="font-mono text-xs">{c.zone_id}</span>)
                ) : (
                  <span className="text-muted-foreground">Any zone</span>
                )}
              </TableCell>
              <TableCell className="min-w-40">
                <StagingMeter config={c} />
              </TableCell>
              <TableCell className="whitespace-nowrap">
                {c.max_age_seconds > 0 ? formatDuration(c.max_age_seconds) : <span className="text-muted-foreground">Never</span>}
              </TableCell>
              <TableCell className="text-xs">
                {[c.language, c.timezone].filter(Boolean).join(' · ') || <span className="text-muted-foreground">Image default</span>}
              </TableCell>
              <TableCell className="max-w-64">
                {c.enabled ? <Badge variant="success">Enabled</Badge> : <Badge>Disabled</Badge>}
                {c.last_error && (
                  <div className="mt-0.5 truncate text-xs text-destructive" title={c.last_error} data-testid="staging-last-error">
                    {c.last_error}
                    {c.last_error_at && (
                      <span className="text-muted-foreground" title={formatDateTime(c.last_error_at)}>
                        {' '}
                        · {formatRelative(c.last_error_at, now)}
                      </span>
                    )}
                  </div>
                )}
              </TableCell>
              <TableCell>
                <div className="flex justify-end gap-1">
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    onClick={() => setEditing(c)}
                    title={canManage ? 'Edit' : 'View'}
                    aria-label={`${canManage ? 'Edit' : 'View'} the staging pool of ${c.workspace_name}`}
                    data-testid="staging-edit"
                  >
                    {canManage ? <Pencil /> : <Eye />}
                  </Button>
                  {canManage && (
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                      onClick={() => setDeleting(c)}
                      title="Delete"
                      aria-label={`Delete the staging pool of ${c.workspace_name}`}
                      data-testid="staging-delete"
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
      <Dialog open={!!editing} onOpenChange={(o) => !o && setEditing(null)} className="max-w-xl">
        {editing && (
          <StagingForm config={editing === 'new' ? undefined : editing} canManage={canManage} onDone={() => setEditing(null)} />
        )}
      </Dialog>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete the staging pool of ${deleting?.workspace_name ?? ''}?`}
        description="Its idle staged sessions are removed. Sessions users already claimed are not affected."
        confirmLabel="Delete pool"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success('Staging pool deleted.');
        }}
      />
    </div>
  );
}

function StagingMeter({ config: c }: { config: StagingConfig }) {
  const target = Math.max(c.sessions, 1);
  const ready = Math.min(c.staged, target);
  const starting = Math.min(c.staging, target - ready);
  return (
    <div className="flex flex-col gap-1" title={`${c.staged} ready, ${c.staging} starting, ${c.sessions} wanted`}>
      <div className="text-xs tabular-nums">
        <span className="font-medium">{c.staged}</span> of {c.sessions} ready
        {c.staging > 0 && <span className="text-muted-foreground"> · {c.staging} starting</span>}
      </div>
      <div className="flex h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
        <div className="h-full bg-success" style={{ width: `${(ready / target) * 100}%` }} />
        <div className="h-full animate-pulse bg-info" style={{ width: `${(starting / target) * 100}%` }} />
      </div>
    </div>
  );
}

function StagingForm({ config, canManage, onDone }: { config?: StagingConfig; canManage: boolean; onDone: () => void }) {
  const create = useCreateStaging();
  const update = useUpdateStaging();
  const mutation = config ? update : create;
  const readable = useHostsReadable();
  const zones = useZones(readable.zones);
  const workspaces = useWorkspaces({ enabled: !config });
  const staging = useStaging();
  const [workspaceId, setWorkspaceId] = useState(config?.workspace_id ?? '');
  const [zoneId, setZoneId] = useState(config?.zone_id ?? '');
  const [sessions, setSessions] = useState(String(config?.sessions ?? 2));
  const [maxAge, setMaxAge] = useState(String(config?.max_age_seconds ?? 0));
  const [language, setLanguage] = useState(config?.language ?? '');
  const [timezone, setTimezone] = useState(config?.timezone ?? '');
  const [enabled, setEnabled] = useState(config?.enabled ?? true);

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: StagingInput = {
      zone_id: zoneId || null,
      sessions: Number(sessions),
      max_age_seconds: Number(maxAge),
      language: language.trim(),
      timezone: timezone.trim(),
      enabled,
    };
    if (config) {
      update.mutate(
        { id: config.id, body },
        {
          onSuccess: (c) => {
            toast.success(`Staging pool of ${c.workspace_name} saved.`);
            onDone();
          },
        },
      );
    } else {
      body.workspace_id = workspaceId;
      create.mutate(body, {
        onSuccess: (c) => {
          toast.success(`Staging pool of ${c.workspace_name} created. Its sessions start in the background.`);
          onDone();
        },
      });
    }
  };

  const err = mutation.error;
  const taken = new Set((staging.data ?? []).map((c) => `${c.workspace_id}:${c.zone_id ?? ''}`));
  const choices = [...(workspaces.data ?? [])]
    .filter((w) => w.kind === 'container')
    .sort((a, b) => a.name.localeCompare(b.name));
  const zoneList = [...(zones.data ?? [])].sort((a, b) => a.name.localeCompare(b.name));
  const age = Number(maxAge);
  return (
    <form onSubmit={onSubmit} data-testid="staging-form">
      <DialogHeader>
        <DialogTitle>
          {config ? (canManage ? `Staging of ${config.workspace_name}` : config.workspace_name) : 'New staging pool'}
        </DialogTitle>
        <DialogDescription>
          Staged sessions use hosts and resources while they wait. Users whose browser asks for another language than
          the pool’s get a fresh session.
        </DialogDescription>
      </DialogHeader>
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField
            label="Workspace"
            htmlFor="stg-workspace"
            className="sm:col-span-2"
            hint={config ? 'The workspace cannot change.' : undefined}
            error={fieldError(err, 'workspace_id')}
          >
            {config ? (
              <Input id="stg-workspace" value={config.workspace_name} disabled readOnly />
            ) : (
              <Select
                id="stg-workspace"
                required
                value={workspaceId}
                onChange={(e) => setWorkspaceId(e.target.value)}
                data-testid="stg-workspace"
              >
                <option value="">{workspaces.isPending ? 'Loading…' : 'Choose…'}</option>
                {choices.map((w) => (
                  <option key={w.id} value={w.id}>
                    {w.name}
                    {!w.enabled ? ' (disabled)' : ''}
                    {taken.has(`${w.id}:${zoneId}`) ? ' (has a pool in this zone)' : ''}
                  </option>
                ))}
              </Select>
            )}
          </FormField>
          <FormField label="Zone" htmlFor="stg-zone" hint="Where staged sessions run." error={fieldError(err, 'zone_id')}>
            <Select id="stg-zone" value={zoneId} onChange={(e) => setZoneId(e.target.value)} data-testid="stg-zone">
              <option value="">Any zone</option>
              {zoneId && !zoneList.some((z) => z.id === zoneId) && <option value={zoneId}>{zoneId}</option>}
              {zoneList.map((z) => (
                <option key={z.id} value={z.id}>
                  {z.name}
                </option>
              ))}
            </Select>
          </FormField>
          <FormField label="Sessions" htmlFor="stg-sessions" hint="Staged sessions to keep ready (0–500)." error={fieldError(err, 'sessions')}>
            <Input
              id="stg-sessions"
              type="number"
              required
              min={0}
              max={500}
              step={1}
              className="tabular-nums"
              value={sessions}
              onChange={(e) => setSessions(e.target.value)}
              data-testid="stg-sessions"
            />
          </FormField>
          <FormField
            label="Replace after (seconds)"
            htmlFor="stg-max-age"
            hint={
              age > 0 && Number.isFinite(age)
                ? `Staged sessions older than ${formatDuration(age)} are replaced (0 = keep; else at least 300).`
                : '0 = keep staged sessions; else at least 300.'
            }
            error={fieldError(err, 'max_age_seconds')}
          >
            <Input
              id="stg-max-age"
              type="number"
              required
              min={0}
              step={1}
              className="tabular-nums"
              value={maxAge}
              onChange={(e) => setMaxAge(e.target.value)}
              data-testid="stg-max-age"
            />
          </FormField>
          <div className="flex flex-col justify-end">
            <SwitchField label="Enabled" description="Disabled pools keep no session ready.">
              <Switch checked={enabled} onCheckedChange={setEnabled} data-testid="stg-enabled" />
            </SwitchField>
          </div>
          <FormField
            label="Language"
            htmlFor="stg-language"
            hint="e.g. en_US.UTF-8. Empty: the image default."
            error={fieldError(err, 'language')}
          >
            <Input
              id="stg-language"
              spellCheck={false}
              autoCapitalize="none"
              placeholder="en_US.UTF-8"
              value={language}
              onChange={(e) => setLanguage(e.target.value)}
              data-testid="stg-language"
            />
          </FormField>
          <FormField label="Time zone" htmlFor="stg-timezone" hint="e.g. Europe/Paris. Empty: the image default." error={fieldError(err, 'timezone')}>
            <Input
              id="stg-timezone"
              spellCheck={false}
              autoCapitalize="none"
              placeholder="Europe/Paris"
              value={timezone}
              onChange={(e) => setTimezone(e.target.value)}
              data-testid="stg-timezone"
            />
          </FormField>
        </div>
        <ErrorAlert error={err} />
      </fieldset>
      <DialogFooter>
        <Button variant="outline" onClick={onDone}>
          {canManage ? 'Cancel' : 'Close'}
        </Button>
        {canManage && (
          <Button type="submit" loading={mutation.isPending} data-testid="stg-save">
            {config ? 'Save' : 'Create pool'}
          </Button>
        )}
      </DialogFooter>
    </form>
  );
}
