import { Eye, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { fieldError } from '@/api/errors';
import {
  useConnectStorageMapping,
  useCreateStorageMapping,
  useCreateStorageProvider,
  useDeleteStorageMapping,
  useDeleteStorageProvider,
  useStorageKinds,
  useStorageMappings,
  useStorageProviders,
  useUpdateStorageMapping,
  useUpdateStorageProvider,
} from '@/api/storage';
import type {
  StorageKind,
  StorageMapping,
  StorageMappingInput,
  StorageProvider,
  StorageProviderInput,
  StorageScope,
} from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { CopyField } from '@/components/CopyButton';
import {
  DynamicFields,
  dynamicSecrets,
  dynamicStringConfig,
  dynamicValues,
  type DynamicValues,
} from '@/components/DynamicFields';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { PageHeader } from '@/components/PageHeader';
import { StorageConnectButton, StorageConnectionBadge } from '@/components/StorageConnection';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Spinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useCan } from '@/lib/auth';
import { useStorageOAuthResult } from '@/lib/storageOAuth';
import { toast } from '@/lib/toast';
import { useScopeTargets } from './settings/MappingDialog';

const dangerClass = 'text-destructive hover:bg-destructive/10 hover:text-destructive';

const SCOPE_LABELS: Record<StorageScope, string> = { user: 'User', group: 'Group', workspace: 'Workspace' };

const DESCRIPTIONS: Record<string, string> = {
  providers: 'Cloud storage services (S3, WebDAV, Nextcloud, Google Drive, OneDrive, Dropbox) mounted in sessions with rclone.',
  mappings: 'Which storage is mounted in the sessions of a user, a group or a workspace, and where.',
};

export function StoragePage() {
  useStorageOAuthResult('/admin/storage');
  const canManage = useCan()('storage.manage');
  // Coming back from a Connect lands on the mappings.
  const [tab, setTab] = useState(() => (new URLSearchParams(window.location.search).has('storage') ? 'mappings' : 'providers'));
  const kinds = useStorageKinds();
  return (
    <div>
      <PageHeader
        title="Storage"
        description={
          DESCRIPTIONS[tab] +
          ' The “Mount cloud storage” settings turn mounting on or off.' +
          (canManage ? '' : ' Read-only: you do not have the storage.manage permission.')
        }
      />
      <ErrorAlert error={kinds.error} onRetry={() => void kinds.refetch()} className="mb-4" />
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
          <TabsTrigger value="providers" data-testid="tab-storage-providers">
            Providers
          </TabsTrigger>
          <TabsTrigger value="mappings" data-testid="tab-storage-mappings">
            Mappings
          </TabsTrigger>
        </TabsList>
        <TabsContent value="providers">
          <ProvidersTab canManage={canManage} kinds={kinds.data?.kinds} redirectUri={kinds.data?.redirect_uri ?? ''} />
        </TabsContent>
        <TabsContent value="mappings">
          <MappingsTab canManage={canManage} kinds={kinds.data?.kinds} />
        </TabsContent>
      </Tabs>
    </div>
  );
}

/* ---------- Providers ---------- */

function ProvidersTab({
  canManage,
  kinds,
  redirectUri,
}: {
  canManage: boolean;
  kinds: StorageKind[] | undefined;
  redirectUri: string;
}) {
  const providers = useStorageProviders();
  const del = useDeleteStorageProvider();
  const [editing, setEditing] = useState<StorageProvider | 'new' | null>(null);
  const [deleting, setDeleting] = useState<StorageProvider | null>(null);
  const kindLabel = new Map((kinds ?? []).map((k) => [k.kind, k.label]));
  const list = [...(providers.data ?? [])].sort((a, b) => a.name.localeCompare(b.name));
  const cols = 6;

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
        <p className="max-w-2xl text-sm text-muted-foreground">
          A provider holds the service’s settings (for cloud drives, the OAuth client). Users connect their own account
          to each mapping of a cloud drive.
        </p>
        {canManage && (
          <Button onClick={() => setEditing('new')} disabled={!kinds} data-testid="storage-provider-create">
            <Plus aria-hidden />
            New provider
          </Button>
        )}
      </div>
      <ErrorAlert error={providers.error} onRetry={() => void providers.refetch()} />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Kind</TableHead>
            <TableHead>Status</TableHead>
            <TableHead>Default folder</TableHead>
            <TableHead className="text-right">Mappings</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {providers.isPending && (
            <TableEmpty colSpan={cols}>
              <Spinner label="Loading providers…" />
            </TableEmpty>
          )}
          {providers.data && list.length === 0 && <TableEmpty colSpan={cols}>No storage providers.</TableEmpty>}
          {list.map((p) => (
            <TableRow key={p.id} data-testid="row" data-id={p.id} data-name={p.name}>
              <TableCell>
                <div className="font-medium">{p.name}</div>
                {p.description && <div className="max-w-xs truncate text-xs text-muted-foreground">{p.description}</div>}
              </TableCell>
              <TableCell>
                <Badge variant="outline">{kindLabel.get(p.kind) ?? p.kind}</Badge>
              </TableCell>
              <TableCell>
                <div className="flex flex-wrap gap-1">
                  {p.enabled ? <Badge variant="success">Enabled</Badge> : <Badge>Disabled</Badge>}
                  {p.user_mappable && <Badge variant="info">Users may map</Badge>}
                  {p.read_only && <Badge variant="outline">Read-only</Badge>}
                </div>
              </TableCell>
              <TableCell className="font-mono text-xs">{p.default_target || <span className="font-sans text-muted-foreground">—</span>}</TableCell>
              <TableCell className="text-right tabular-nums">{p.mappings}</TableCell>
              <TableCell>
                <div className="flex justify-end gap-1">
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    onClick={() => setEditing(p)}
                    disabled={!kinds}
                    title={canManage ? 'Edit' : 'View'}
                    aria-label={`${canManage ? 'Edit' : 'View'} ${p.name}`}
                    data-testid="storage-provider-edit"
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
                      data-testid="storage-provider-delete"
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
      <Dialog open={!!editing} onOpenChange={(o) => !o && setEditing(null)} className="max-w-2xl">
        {editing && kinds && (
          <ProviderForm
            provider={editing === 'new' ? undefined : editing}
            kinds={kinds}
            redirectUri={redirectUri}
            canManage={canManage}
            onDone={() => setEditing(null)}
          />
        )}
      </Dialog>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete provider ${deleting?.name ?? ''}?`}
        description={`Its ${deleting?.mappings ?? 0} mapping(s) are deleted with it, including the accounts users connected. Running sessions keep their mounts until they stop.`}
        confirmLabel="Delete provider"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success(`Provider ${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}

function ProviderForm({
  provider,
  kinds,
  redirectUri,
  canManage,
  onDone,
}: {
  provider?: StorageProvider;
  kinds: StorageKind[];
  redirectUri: string;
  canManage: boolean;
  onDone: () => void;
}) {
  const create = useCreateStorageProvider();
  const update = useUpdateStorageProvider();
  const mutation = provider ? update : create;
  const [kind, setKind] = useState(provider?.kind ?? kinds[0]?.kind ?? 's3');
  const def = kinds.find((k) => k.kind === kind);
  const fields = def?.provider_fields ?? [];
  const [name, setName] = useState(provider?.name ?? '');
  const [description, setDescription] = useState(provider?.description ?? '');
  const [enabled, setEnabled] = useState(provider?.enabled ?? true);
  const [userMappable, setUserMappable] = useState(provider?.user_mappable ?? false);
  const [readOnly, setReadOnly] = useState(provider?.read_only ?? false);
  const [defaultTarget, setDefaultTarget] = useState(provider?.default_target ?? '');
  const [values, setValues] = useState<DynamicValues>(() => dynamicValues(fields, provider?.config));
  const [cleared, setCleared] = useState<string[]>([]);

  const changeKind = (k: string) => {
    setKind(k);
    setValues(dynamicValues(kinds.find((x) => x.kind === k)?.provider_fields ?? []));
  };

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: StorageProviderInput = {
      name: name.trim(),
      description: description.trim(),
      enabled,
      user_mappable: userMappable,
      read_only: readOnly,
      default_target: defaultTarget.trim(),
      ...(def ? { config: dynamicStringConfig(fields, values), secrets: dynamicSecrets(fields, values, cleared) } : {}),
    };
    if (!provider) body.kind = kind;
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
          toast.success(`Provider ${p.name} created. Add mappings to mount it in sessions.`);
          onDone();
        },
      });
    }
  };

  const err = mutation.error;
  return (
    <form onSubmit={onSubmit} data-testid="storage-provider-form">
      <DialogHeader>
        <DialogTitle>{provider ? (canManage ? `Edit ${provider.name}` : provider.name) : 'New storage provider'}</DialogTitle>
        <DialogDescription>{def?.description}</DialogDescription>
      </DialogHeader>
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField label="Name" htmlFor="sp-name" error={fieldError(err, 'name')}>
            <Input id="sp-name" required autoFocus value={name} onChange={(e) => setName(e.target.value)} data-testid="sp-name" />
          </FormField>
          <FormField
            label="Kind"
            htmlFor="sp-kind"
            hint={provider ? 'The kind cannot change.' : undefined}
            error={fieldError(err, 'kind')}
          >
            <Select id="sp-kind" value={kind} disabled={!!provider} onChange={(e) => changeKind(e.target.value)} data-testid="sp-kind">
              {!def && <option value={kind}>{kind}</option>}
              {kinds.map((k) => (
                <option key={k.kind} value={k.kind}>
                  {k.label}
                </option>
              ))}
            </Select>
          </FormField>
          <FormField label="Description" htmlFor="sp-description" className="sm:col-span-2" error={fieldError(err, 'description')}>
            <Input
              id="sp-description"
              maxLength={500}
              placeholder="Shown to users who add their own storage"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              data-testid="sp-description"
            />
          </FormField>
          <FormField
            label="Default folder"
            htmlFor="sp-default-target"
            className="sm:col-span-2"
            hint="Where mappings mount when they leave the folder empty, e.g. /config/Drive. Empty: /config/<mapping name>."
            error={fieldError(err, 'default_target')}
          >
            <Input
              id="sp-default-target"
              spellCheck={false}
              autoCapitalize="none"
              className="font-mono text-xs"
              placeholder="/config/Drive"
              value={defaultTarget}
              onChange={(e) => setDefaultTarget(e.target.value)}
              data-testid="sp-default-target"
            />
          </FormField>
        </div>
        {def?.oauth && (
          <Alert variant="info" data-testid="sp-redirect-uri">
            <AlertTitle>Redirect URI</AlertTitle>
            <AlertDescription className="flex flex-col gap-2">
              Register this redirect URI with the OAuth client:
              {redirectUri ? <CopyField value={redirectUri} /> : <span>Not available: set the public URL of webtopUI.</span>}
            </AlertDescription>
          </Alert>
        )}
        <DynamicFields
          fields={fields}
          values={values}
          onChange={(k, v) => setValues((cur) => ({ ...cur, [k]: v }))}
          storedSecrets={provider?.secrets_set}
          clearedSecrets={cleared}
          onToggleClear={(k) => setCleared((cur) => (cur.includes(k) ? cur.filter((x) => x !== k) : [...cur, k]))}
          error={err}
          idPrefix="sp"
          disabled={!canManage}
          boolStyle="tri"
        />
        <SwitchField label="Enabled" description="Disabled providers are not mounted anywhere.">
          <Switch checked={enabled} onCheckedChange={setEnabled} data-testid="sp-enabled" />
        </SwitchField>
        <SwitchField
          label="Users may map it"
          description="Users allowed by the “Users add their own storage” setting can add it from their account."
        >
          <Switch checked={userMappable} onCheckedChange={setUserMappable} data-testid="sp-user-mappable" />
        </SwitchField>
        <SwitchField label="Read-only" description="Every mapping of this provider is mounted read-only.">
          <Switch checked={readOnly} onCheckedChange={setReadOnly} data-testid="sp-read-only" />
        </SwitchField>
        <ErrorAlert error={err} />
      </fieldset>
      <DialogFooter>
        <Button variant="outline" onClick={onDone}>
          {canManage ? 'Cancel' : 'Close'}
        </Button>
        {canManage && (
          <Button type="submit" loading={mutation.isPending} data-testid="sp-save">
            {provider ? 'Save' : 'Create provider'}
          </Button>
        )}
      </DialogFooter>
    </form>
  );
}

/* ---------- Mappings ---------- */

function MappingsTab({ canManage, kinds }: { canManage: boolean; kinds: StorageKind[] | undefined }) {
  const mappings = useStorageMappings();
  const providers = useStorageProviders();
  const del = useDeleteStorageMapping();
  const connect = useConnectStorageMapping();
  const targets = useScopeTargets();
  const [scope, setScope] = useState<StorageScope | ''>('');
  const [editing, setEditing] = useState<StorageMapping | 'new' | null>(null);
  const [deleting, setDeleting] = useState<StorageMapping | null>(null);
  const kindLabel = new Map((kinds ?? []).map((k) => [k.kind, k.label]));
  const list = [...(mappings.data ?? [])]
    .filter((m) => !scope || m.scope === scope)
    .sort((a, b) => a.scope.localeCompare(b.scope) || a.name.localeCompare(b.name));
  const scopeName = (m: StorageMapping) => targets[m.scope]?.find((t) => t.id === m.scope_id)?.name;
  const cols = 7;

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
        <FormField label="Applies to" htmlFor="sm-filter" className="sm:w-56">
          <Select id="sm-filter" value={scope} onChange={(e) => setScope(e.target.value as StorageScope | '')} data-testid="sm-filter">
            <option value="">Everything</option>
            {(Object.keys(SCOPE_LABELS) as StorageScope[]).map((s) => (
              <option key={s} value={s}>
                {SCOPE_LABELS[s]}s
              </option>
            ))}
          </Select>
        </FormField>
        {canManage && (
          <Button
            onClick={() => setEditing('new')}
            disabled={!kinds || providers.data?.length === 0}
            title={providers.data?.length === 0 ? 'Create a provider first' : undefined}
            data-testid="storage-mapping-create"
          >
            <Plus aria-hidden />
            New mapping
          </Button>
        )}
      </div>
      <ErrorAlert error={mappings.error} onRetry={() => void mappings.refetch()} />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Provider</TableHead>
            <TableHead>Applies to</TableHead>
            <TableHead>Folder</TableHead>
            <TableHead>Status</TableHead>
            <TableHead>Account</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {mappings.isPending && (
            <TableEmpty colSpan={cols}>
              <Spinner label="Loading mappings…" />
            </TableEmpty>
          )}
          {mappings.data && list.length === 0 && (
            <TableEmpty colSpan={cols}>{scope ? 'No mapping of this kind.' : 'No storage mappings.'}</TableEmpty>
          )}
          {list.map((m) => (
            <TableRow key={m.id} data-testid="row" data-id={m.id} data-name={m.name} data-scope={m.scope}>
              <TableCell className="font-medium">{m.name}</TableCell>
              <TableCell>
                <div>{m.provider_name}</div>
                <div className="text-xs text-muted-foreground">{kindLabel.get(m.provider_kind) ?? m.provider_kind}</div>
              </TableCell>
              <TableCell>
                <span className="text-muted-foreground">{SCOPE_LABELS[m.scope]}:</span>{' '}
                {scopeName(m) ?? <span className="font-mono text-xs">{m.scope_id}</span>}
              </TableCell>
              <TableCell className="font-mono text-xs">{m.target}</TableCell>
              <TableCell>
                <div className="flex flex-wrap gap-1">
                  {m.enabled ? <Badge variant="success">Enabled</Badge> : <Badge>Disabled</Badge>}
                  {m.read_only && <Badge variant="outline">Read-only</Badge>}
                </div>
              </TableCell>
              <TableCell>
                <StorageConnectionBadge mapping={m} />
              </TableCell>
              <TableCell>
                <div className="flex justify-end gap-1">
                  {canManage && (
                    <StorageConnectButton
                      mapping={m}
                      pending={connect.isPending && connect.variables === m.id}
                      onConnect={() => connect.mutate(m.id)}
                    />
                  )}
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    onClick={() => setEditing(m)}
                    disabled={!kinds}
                    title={canManage ? 'Edit' : 'View'}
                    aria-label={`${canManage ? 'Edit' : 'View'} ${m.name}`}
                    data-testid="storage-mapping-edit"
                  >
                    {canManage ? <Pencil /> : <Eye />}
                  </Button>
                  {canManage && (
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      className={dangerClass}
                      onClick={() => setDeleting(m)}
                      title="Delete"
                      aria-label={`Delete ${m.name}`}
                      data-testid="storage-mapping-delete"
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
      <Dialog open={!!editing} onOpenChange={(o) => !o && setEditing(null)} className="max-w-2xl">
        {editing && kinds && (
          <MappingForm
            mapping={editing === 'new' ? undefined : editing}
            kinds={kinds}
            providers={providers.data ?? []}
            canManage={canManage}
            onDone={() => setEditing(null)}
          />
        )}
      </Dialog>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete mapping ${deleting?.name ?? ''}?`}
        description="It is no longer mounted in new sessions; a connected account is forgotten. Files in the storage are not touched."
        confirmLabel="Delete mapping"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success(`Mapping ${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}

function MappingForm({
  mapping,
  kinds,
  providers,
  canManage,
  onDone,
}: {
  mapping?: StorageMapping;
  kinds: StorageKind[];
  providers: StorageProvider[];
  canManage: boolean;
  onDone: () => void;
}) {
  const create = useCreateStorageMapping();
  const update = useUpdateStorageMapping();
  const mutation = mapping ? update : create;
  const targets = useScopeTargets();
  const providerList = [...providers].sort((a, b) => a.name.localeCompare(b.name));
  const [providerId, setProviderId] = useState(mapping?.provider_id ?? providerList[0]?.id ?? '');
  const provider = providers.find((p) => p.id === providerId);
  const def = kinds.find((k) => k.kind === (mapping?.provider_kind ?? provider?.kind));
  const fields = def?.mapping_fields ?? [];
  const [scope, setScope] = useState<StorageScope>(mapping?.scope ?? 'group');
  const [scopeId, setScopeId] = useState(mapping?.scope_id ?? '');
  const [name, setName] = useState(mapping?.name ?? '');
  const [target, setTarget] = useState(mapping?.target ?? '');
  const [readOnly, setReadOnly] = useState(mapping?.read_only ?? false);
  const [enabled, setEnabled] = useState(mapping?.enabled ?? true);
  const [values, setValues] = useState<DynamicValues>(() => dynamicValues(fields, mapping?.config));
  const [cleared, setCleared] = useState<string[]>([]);

  const changeProvider = (id: string) => {
    setProviderId(id);
    const k = kinds.find((x) => x.kind === providers.find((p) => p.id === id)?.kind);
    setValues(dynamicValues(k?.mapping_fields ?? []));
  };

  const options = targets[scope];

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: StorageMappingInput = {
      name: name.trim(),
      target: target.trim(),
      read_only: readOnly,
      enabled,
      ...(def ? { config: dynamicStringConfig(fields, values), secrets: dynamicSecrets(fields, values, cleared) } : {}),
    };
    if (mapping) {
      update.mutate(
        { id: mapping.id, body },
        {
          onSuccess: (m) => {
            toast.success(`Mapping ${m.name} saved.`);
            onDone();
          },
        },
      );
    } else {
      body.provider_id = providerId;
      body.scope = scope;
      body.scope_id = scopeId.trim();
      create.mutate(body, {
        onSuccess: (m) => {
          toast.success(
            m.oauth && !m.connected
              ? `Mapping ${m.name} created. Connect an account to it (a user mapping can be connected by its user from their account).`
              : `Mapping ${m.name} created.`,
          );
          onDone();
        },
      });
    }
  };

  const err = mutation.error;
  const defaultTarget = provider?.default_target;
  return (
    <form onSubmit={onSubmit} data-testid="storage-mapping-form">
      <DialogHeader>
        <DialogTitle>{mapping ? (canManage ? `Edit ${mapping.name}` : mapping.name) : 'New storage mapping'}</DialogTitle>
        <DialogDescription>
          {def?.description ?? 'Mount a storage provider in sessions.'} Folders and settings may use templates such as{' '}
          <code className="text-xs">{'{username}'}</code>.
        </DialogDescription>
      </DialogHeader>
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField
            label="Provider"
            htmlFor="sm-provider"
            hint={mapping ? 'The provider and who it applies to cannot change.' : undefined}
            error={fieldError(err, 'provider_id')}
          >
            <Select
              id="sm-provider"
              value={providerId}
              disabled={!!mapping}
              onChange={(e) => changeProvider(e.target.value)}
              data-testid="sm-provider"
            >
              {!provider && <option value={providerId}>{mapping?.provider_name ?? 'Choose…'}</option>}
              {providerList.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                  {p.enabled ? '' : ' (disabled)'}
                </option>
              ))}
            </Select>
          </FormField>
          <FormField label="Name" htmlFor="sm-name" error={fieldError(err, 'name')}>
            <Input id="sm-name" required autoFocus value={name} onChange={(e) => setName(e.target.value)} data-testid="sm-name" />
          </FormField>
          <FormField label="Applies to" htmlFor="sm-scope" error={fieldError(err, 'scope')}>
            <Select
              id="sm-scope"
              value={scope}
              disabled={!!mapping}
              onChange={(e) => {
                setScope(e.target.value as StorageScope);
                setScopeId('');
              }}
              data-testid="sm-scope"
            >
              {(Object.keys(SCOPE_LABELS) as StorageScope[]).map((s) => (
                <option key={s} value={s}>
                  {SCOPE_LABELS[s]}
                </option>
              ))}
            </Select>
          </FormField>
          <FormField label={SCOPE_LABELS[scope]} htmlFor="sm-scope-id" error={fieldError(err, 'scope_id')}>
            {options ? (
              <Select
                id="sm-scope-id"
                required
                value={scopeId}
                disabled={!!mapping}
                onChange={(e) => setScopeId(e.target.value)}
                data-testid="sm-scope-id"
              >
                <option value="">Choose…</option>
                {scopeId && !options.some((o) => o.id === scopeId) && <option value={scopeId}>{scopeId}</option>}
                {[...options]
                  .sort((a, b) => a.name.localeCompare(b.name))
                  .map((o) => (
                    <option key={o.id} value={o.id}>
                      {o.name}
                    </option>
                  ))}
              </Select>
            ) : (
              <Input
                id="sm-scope-id"
                required
                disabled={!!mapping}
                placeholder="ID"
                className="font-mono text-xs"
                value={scopeId}
                onChange={(e) => setScopeId(e.target.value)}
                data-testid="sm-scope-id"
              />
            )}
          </FormField>
          <FormField
            label="Folder in the desktop"
            htmlFor="sm-target"
            className="sm:col-span-2"
            hint={`Empty: ${defaultTarget || '/config/<name>'}.`}
            error={fieldError(err, 'target')}
          >
            <Input
              id="sm-target"
              spellCheck={false}
              autoCapitalize="none"
              className="font-mono text-xs"
              placeholder={defaultTarget || '/config/Drive'}
              value={target}
              onChange={(e) => setTarget(e.target.value)}
              data-testid="sm-target"
            />
          </FormField>
        </div>
        <DynamicFields
          fields={fields}
          values={values}
          onChange={(k, v) => setValues((cur) => ({ ...cur, [k]: v }))}
          storedSecrets={mapping?.secrets_set}
          clearedSecrets={cleared}
          onToggleClear={(k) => setCleared((cur) => (cur.includes(k) ? cur.filter((x) => x !== k) : [...cur, k]))}
          error={err}
          idPrefix="sm"
          disabled={!canManage}
          boolStyle="tri"
        />
        {def?.oauth && (
          <Alert variant="info">
            <AlertDescription>
              {def.label} mappings need an account: after saving, use Connect in the list. Users can connect their own
              mappings from their account’s Storage page.
            </AlertDescription>
          </Alert>
        )}
        <SwitchField
          label="Read-only"
          description={provider?.read_only ? 'The provider is read-only: every mapping of it is.' : 'Files can be opened but not changed.'}
        >
          <Switch
            checked={readOnly || !!provider?.read_only}
            disabled={!!provider?.read_only}
            onCheckedChange={setReadOnly}
            data-testid="sm-read-only"
          />
        </SwitchField>
        <SwitchField label="Enabled" description="Disabled mappings are not mounted.">
          <Switch checked={enabled} onCheckedChange={setEnabled} data-testid="sm-enabled" />
        </SwitchField>
        <ErrorAlert error={err} />
      </fieldset>
      <DialogFooter>
        <Button variant="outline" onClick={onDone}>
          {canManage ? 'Cancel' : 'Close'}
        </Button>
        {canManage && (
          <Button type="submit" loading={mutation.isPending} data-testid="sm-save">
            {mapping ? 'Save' : 'Create mapping'}
          </Button>
        )}
      </DialogFooter>
    </form>
  );
}
