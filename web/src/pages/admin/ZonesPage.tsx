import { Eye, Pencil, Plus, Star, Trash2 } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useWorkspaces } from '@/api/admin';
import { fieldError, isApiError } from '@/api/errors';
import { useCreateZone, useDeleteZone, useHosts, useUpdateZone, useZones } from '@/api/hosts';
import type { Zone, ZoneInput, ZonePrepull } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { MultiSelect } from '@/components/MultiSelect';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Spinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { Textarea } from '@/components/ui/textarea';
import { useCan } from '@/lib/auth';
import { toast } from '@/lib/toast';
import { HostsHeader, useHostsAccess } from './hosts/HostsHeader';

const PREPULL_LABELS: Record<ZonePrepull, string> = {
  all: 'Every workspace',
  selected: 'Selected workspaces',
  none: 'None (pull at first launch)',
};

export function ZonesPage() {
  const zones = useZones();
  const hosts = useHosts();
  const del = useDeleteZone();
  const { canManage, readOnlyNote } = useHostsAccess();
  const [editing, setEditing] = useState<Zone | 'new' | null>(null);
  const [deleting, setDeleting] = useState<Zone | null>(null);

  const hostCount = new Map<string, { total: number; online: number }>();
  for (const h of hosts.data ?? []) {
    const c = hostCount.get(h.zone_id) ?? { total: 0, online: 0 };
    c.total++;
    if (h.online) c.online++;
    hostCount.set(h.zone_id, c);
  }
  const list = [...(zones.data ?? [])].sort(
    (a, b) => Number(b.is_default) - Number(a.is_default) || a.name.localeCompare(b.name),
  );
  const cols = 6;

  return (
    <div>
      <HostsHeader
        description={
          <>
            Zones group hosts, for example by site or region, each with its own address users reach. Settings and
            groups pick the zone sessions run in.{readOnlyNote}
          </>
        }
        actions={
          canManage && (
            <Button onClick={() => setEditing('new')} data-testid="zone-create">
              <Plus aria-hidden />
              New zone
            </Button>
          )
        }
      />
      <ErrorAlert error={zones.error} onRetry={() => void zones.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Address</TableHead>
            <TableHead>Session domain</TableHead>
            <TableHead>Image pre-pull</TableHead>
            <TableHead className="text-right">Hosts</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {zones.isPending && (
            <TableEmpty colSpan={cols}>
              <Spinner label="Loading zones…" />
            </TableEmpty>
          )}
          {zones.data && list.length === 0 && <TableEmpty colSpan={cols}>No zones.</TableEmpty>}
          {list.map((z) => {
            const c = hostCount.get(z.id);
            return (
              <TableRow key={z.id} data-testid="row" data-id={z.id} data-name={z.name} data-default={z.is_default}>
                <TableCell>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="font-medium">{z.name}</span>
                    {z.is_default && (
                      <Badge variant="info">
                        <Star aria-hidden />
                        Default
                      </Badge>
                    )}
                  </div>
                  {z.description && <div className="max-w-xs truncate text-xs text-muted-foreground">{z.description}</div>}
                </TableCell>
                <TableCell className="max-w-56 truncate font-mono text-xs" title={z.public_url}>
                  {z.public_url || <span className="font-sans text-muted-foreground">Main address</span>}
                </TableCell>
                <TableCell className="max-w-48 truncate font-mono text-xs" title={z.session_domain}>
                  {z.session_domain || (
                    <span className="font-sans text-muted-foreground">{z.public_url ? 'Public URL host' : 'Main domain'}</span>
                  )}
                </TableCell>
                <TableCell>
                  {PREPULL_LABELS[z.image_prepull] ?? z.image_prepull}
                  {z.image_prepull === 'selected' && (
                    <span className="text-muted-foreground"> ({z.workspace_ids.length})</span>
                  )}
                </TableCell>
                <TableCell className="text-right tabular-nums">
                  {c ? (
                    <>
                      {c.online}
                      <span className="text-muted-foreground"> / {c.total} online</span>
                    </>
                  ) : (
                    <span className="text-muted-foreground">0</span>
                  )}
                </TableCell>
                <TableCell>
                  <div className="flex justify-end gap-1">
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      onClick={() => setEditing(z)}
                      title={canManage ? 'Edit' : 'View'}
                      aria-label={`${canManage ? 'Edit' : 'View'} ${z.name}`}
                      data-testid="zone-edit"
                    >
                      {canManage ? <Pencil /> : <Eye />}
                    </Button>
                    {canManage && (
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                        disabled={z.is_default}
                        onClick={() => setDeleting(z)}
                        title={z.is_default ? 'Make another zone the default first' : 'Delete'}
                        aria-label={`Delete ${z.name}`}
                        data-testid="zone-delete"
                      >
                        <Trash2 />
                      </Button>
                    )}
                  </div>
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
      <Dialog open={!!editing} onOpenChange={(o) => !o && setEditing(null)} className="max-w-2xl">
        {editing && <ZoneForm zone={editing === 'new' ? undefined : editing} canManage={canManage} onDone={() => setEditing(null)} />}
      </Dialog>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete zone ${deleting?.name ?? ''}?`}
        description="Only a zone without hosts, that no setting, staging pool or autoscaling configuration uses, can be deleted."
        confirmLabel="Delete zone"
        onConfirm={async () => {
          if (!deleting) return;
          try {
            await del.mutateAsync(deleting.id);
          } catch (err) {
            if (isApiError(err, 409)) {
              throw new Error(
                `${err.message} Move its hosts to another zone and stop using it in settings, staging and autoscaling first.`,
                { cause: err },
              );
            }
            throw err;
          }
          toast.success(`Zone ${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}

function ZoneForm({ zone, canManage, onDone }: { zone?: Zone; canManage: boolean; onDone: () => void }) {
  const create = useCreateZone();
  const update = useUpdateZone();
  const mutation = zone ? update : create;
  const canListWorkspaces = useCan()('workspaces.view');
  const workspaces = useWorkspaces({ enabled: canListWorkspaces });
  const [name, setName] = useState(zone?.name ?? '');
  const [description, setDescription] = useState(zone?.description ?? '');
  const [publicUrl, setPublicUrl] = useState(zone?.public_url ?? '');
  const [sessionDomain, setSessionDomain] = useState(zone?.session_domain ?? '');
  const [prepull, setPrepull] = useState<ZonePrepull>(zone?.image_prepull ?? 'all');
  const [isDefault, setIsDefault] = useState(zone?.is_default ?? false);
  const [workspaceIds, setWorkspaceIds] = useState<string[]>(zone?.workspace_ids ?? []);

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: ZoneInput = {
      name: name.trim(),
      description: description.trim(),
      public_url: publicUrl.trim(),
      session_domain: sessionDomain.trim(),
      image_prepull: prepull,
      // Clearing the default flag is refused: another zone must take it.
      ...(isDefault || !zone?.is_default ? { is_default: isDefault } : {}),
      ...(canListWorkspaces ? { workspace_ids: prepull === 'selected' ? workspaceIds : [] } : {}),
    };
    if (zone) {
      update.mutate(
        { id: zone.id, body },
        {
          onSuccess: (z) => {
            toast.success(`Zone ${z.name} saved.`);
            onDone();
          },
        },
      );
    } else {
      create.mutate(body, {
        onSuccess: (z) => {
          toast.success(`Zone ${z.name} created. Move hosts into it from their page, or enroll new ones with a join token.`);
          onDone();
        },
      });
    }
  };

  const err = mutation.error;
  return (
    <form onSubmit={onSubmit} data-testid="zone-form">
      <DialogHeader>
        <DialogTitle>{zone ? (canManage ? `Edit ${zone.name}` : zone.name) : 'New zone'}</DialogTitle>
        <DialogDescription>
          A zone with its own address is served by manager replicas started with that address; sessions of the zone
          stream through them.
        </DialogDescription>
      </DialogHeader>
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField label="Name" htmlFor="zone-name" error={fieldError(err, 'name')}>
            <Input id="zone-name" required autoFocus value={name} onChange={(e) => setName(e.target.value)} data-testid="zone-name" />
          </FormField>
          <FormField
            label="Image pre-pull"
            htmlFor="zone-prepull"
            hint="Images the zone’s hosts pull ahead of launches."
            error={fieldError(err, 'image_prepull')}
          >
            <Select
              id="zone-prepull"
              value={prepull}
              onChange={(e) => setPrepull(e.target.value as ZonePrepull)}
              data-testid="zone-prepull"
            >
              {(Object.keys(PREPULL_LABELS) as ZonePrepull[]).map((p) => (
                <option key={p} value={p}>
                  {PREPULL_LABELS[p]}
                </option>
              ))}
            </Select>
          </FormField>
          <FormField label="Description" htmlFor="zone-description" className="sm:col-span-2" error={fieldError(err, 'description')}>
            <Textarea
              id="zone-description"
              rows={2}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              data-testid="zone-description"
            />
          </FormField>
          <FormField
            label="Public URL"
            htmlFor="zone-public-url"
            hint="Origin of the zone’s replicas, e.g. https://eu.webtop.example.com. Empty: the main address."
            error={fieldError(err, 'public_url')}
          >
            <Input
              id="zone-public-url"
              type="url"
              spellCheck={false}
              placeholder="https://eu.webtop.example.com"
              className="font-mono text-xs"
              value={publicUrl}
              onChange={(e) => setPublicUrl(e.target.value)}
              data-testid="zone-public-url"
            />
          </FormField>
          <FormField
            label="Session domain"
            htmlFor="zone-session-domain"
            hint="Session subdomains in secure mode. Empty: the host of the zone's public URL, or the main session domain without one."
            error={fieldError(err, 'session_domain')}
          >
            <Input
              id="zone-session-domain"
              spellCheck={false}
              autoCapitalize="none"
              placeholder="sessions.eu.webtop.example.com"
              className="font-mono text-xs"
              value={sessionDomain}
              onChange={(e) => setSessionDomain(e.target.value)}
              data-testid="zone-session-domain"
            />
          </FormField>
        </div>
        {prepull === 'selected' && (
          <FormField label="Workspaces to pre-pull" error={fieldError(err, 'workspace_ids')}>
            <MultiSelect
              options={(workspaces.data ?? [])
                .filter((w) => w.kind === 'container')
                .map((w) => ({ value: w.id, label: w.name, description: w.image }))}
              value={workspaceIds}
              onChange={setWorkspaceIds}
              disabled={!canManage}
              emptyText={
                !canListWorkspaces
                  ? 'You need the workspaces.view permission to choose workspaces.'
                  : workspaces.isPending
                    ? 'Loading…'
                    : 'No workspaces.'
              }
              data-testid="zone-workspaces"
            />
          </FormField>
        )}
        <SwitchField
          label="Default zone"
          description={
            zone?.is_default
              ? 'This is the default zone. To change it, make another zone the default.'
              : 'New hosts and sessions without a zone go here. The current default stops being it.'
          }
        >
          <Switch
            checked={isDefault}
            disabled={!!zone?.is_default}
            onCheckedChange={setIsDefault}
            data-testid="zone-default"
          />
        </SwitchField>
        <ErrorAlert error={err} />
      </fieldset>
      <DialogFooter>
        <Button variant="outline" onClick={onDone}>
          {canManage ? 'Cancel' : 'Close'}
        </Button>
        {canManage && (
          <Button type="submit" loading={mutation.isPending} data-testid="zone-save">
            {zone ? 'Save' : 'Create zone'}
          </Button>
        )}
      </DialogFooter>
    </form>
  );
}
