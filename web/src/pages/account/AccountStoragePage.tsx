import { Cloud, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { fieldError, isApiError } from '@/api/errors';
import {
  useConnectMyStorage,
  useCreateMyStorage,
  useDeleteMyStorage,
  useMyStorage,
  useUpdateMyStorage,
} from '@/api/storage';
import type { MyStorage, MyStorageProvider, StorageMapping, StorageMappingInput } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { DynamicFields, dynamicSecrets, dynamicStringConfig, dynamicValues, type DynamicValues } from '@/components/DynamicFields';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { PageHeader } from '@/components/PageHeader';
import { StorageConnectButton, StorageConnectionBadge } from '@/components/StorageConnection';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { usePageTitle } from '@/lib/branding';
import { useStorageOAuthResult } from '@/lib/storageOAuth';
import { toast } from '@/lib/toast';

export function AccountStoragePage() {
  usePageTitle('Storage');
  useStorageOAuthResult('/account/storage');
  const storage = useMyStorage();

  return (
    <div className="mx-auto max-w-5xl">
      <PageHeader
        title="Storage"
        description="Cloud storage mounted as folders in your sessions. Changes apply from the next session start."
      />
      {storage.error ? (
        <ErrorAlert error={storage.error} onRetry={() => void storage.refetch()} />
      ) : !storage.data ? (
        <FullPageSpinner />
      ) : (
        <StorageBody data={storage.data} />
      )}
    </div>
  );
}

function StorageBody({ data }: { data: MyStorage }) {
  const del = useDeleteMyStorage();
  const connect = useConnectMyStorage();
  const [editing, setEditing] = useState<StorageMapping | 'new' | null>(null);
  const [deleting, setDeleting] = useState<StorageMapping | null>(null);
  const list = [...data.mappings].sort((a, b) => a.name.localeCompare(b.name));
  const full = list.length >= data.max_mappings;
  const canAdd = data.allowed && data.providers.length > 0 && !full;
  const cols = 6;

  return (
    <div className="flex flex-col gap-6">
      <Card data-testid="my-storage">
        <CardHeader className="flex-row items-start justify-between gap-3">
          <div className="flex flex-col gap-1">
            <CardTitle>Your storage</CardTitle>
            <CardDescription>
              {data.allowed
                ? `Accounts you add yourself (${list.length} of at most ${data.max_mappings}).`
                : 'Accounts you added yourself.'}
            </CardDescription>
          </div>
          {data.allowed && (
            <Button
              onClick={() => setEditing('new')}
              disabled={!canAdd}
              title={
                data.providers.length === 0
                  ? 'No storage provider is available to you'
                  : full
                    ? `You already have ${data.max_mappings} storage mappings`
                    : undefined
              }
              data-testid="my-storage-create"
            >
              <Plus aria-hidden />
              Add storage
            </Button>
          )}
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          {!data.allowed && (
            <Alert variant="info">
              <AlertDescription>Your administrator has not allowed adding your own storage.</AlertDescription>
            </Alert>
          )}
          {data.allowed && data.providers.length === 0 && (
            <Alert variant="info">
              <AlertDescription>No storage provider is open to users yet. Ask your administrator.</AlertDescription>
            </Alert>
          )}
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Name</TableHead>
                <TableHead>Provider</TableHead>
                <TableHead>Folder in the desktop</TableHead>
                <TableHead>Status</TableHead>
                <TableHead>Account</TableHead>
                <TableHead className="text-right">Actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {list.length === 0 && (
                <TableEmpty colSpan={cols}>
                  <span className="inline-flex items-center gap-2">
                    <Cloud className="size-4" aria-hidden />
                    No storage of your own.
                  </span>
                </TableEmpty>
              )}
              {list.map((m) => (
                <TableRow key={m.id} data-testid="row" data-id={m.id} data-name={m.name}>
                  <TableCell className="font-medium">{m.name}</TableCell>
                  <TableCell>{m.provider_name}</TableCell>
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
                      <StorageConnectButton
                        mapping={m}
                        pending={connect.isPending && connect.variables === m.id}
                        onConnect={() => connect.mutate(m.id)}
                      />
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        onClick={() => setEditing(m)}
                        title="Edit"
                        aria-label={`Edit ${m.name}`}
                        data-testid="my-storage-edit"
                      >
                        <Pencil />
                      </Button>
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                        onClick={() => setDeleting(m)}
                        title="Delete"
                        aria-label={`Delete ${m.name}`}
                        data-testid="my-storage-delete"
                      >
                        <Trash2 />
                      </Button>
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      <Card data-testid="assigned-storage">
        <CardHeader>
          <CardTitle>From your administrator</CardTitle>
          <CardDescription>Storage your groups and workspaces add to your sessions.</CardDescription>
        </CardHeader>
        <CardContent>
          {data.assigned.length === 0 ? (
            <p className="text-sm text-muted-foreground">None.</p>
          ) : (
            <ul className="divide-y">
              {data.assigned.map((a) => (
                <li key={`${a.name}:${a.target}`} className="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
                  <span className="flex min-w-0 flex-col">
                    <span className="font-medium">{a.name}</span>
                    <span className="text-xs text-muted-foreground">{a.provider}</span>
                  </span>
                  <span className="flex items-center gap-2">
                    <code className="text-xs">{a.target}</code>
                    {a.read_only && <Badge variant="outline">Read-only</Badge>}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </CardContent>
      </Card>

      <Dialog open={!!editing} onOpenChange={(o) => !o && setEditing(null)} className="max-w-2xl">
        {editing && (
          <MyMappingForm
            mapping={editing === 'new' ? undefined : editing}
            providers={data.providers}
            onDone={() => setEditing(null)}
          />
        )}
      </Dialog>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete ${deleting?.name ?? 'this storage'}?`}
        description="It is no longer mounted in new sessions. Files in the storage itself are not touched."
        confirmLabel="Delete"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success(`${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}

function MyMappingForm({
  mapping,
  providers,
  onDone,
}: {
  mapping?: StorageMapping;
  providers: MyStorageProvider[];
  onDone: () => void;
}) {
  const create = useCreateMyStorage();
  const update = useUpdateMyStorage();
  const mutation = mapping ? update : create;
  const [providerId, setProviderId] = useState(mapping?.provider_id ?? providers[0]?.id ?? '');
  const provider = providers.find((p) => p.id === providerId);
  const fields = provider?.fields ?? [];
  const [name, setName] = useState(mapping?.name ?? '');
  const [target, setTarget] = useState(mapping?.target ?? '');
  const [readOnly, setReadOnly] = useState(mapping?.read_only ?? false);
  const [enabled, setEnabled] = useState(mapping?.enabled ?? true);
  const [values, setValues] = useState<DynamicValues>(() => dynamicValues(fields, mapping?.config));
  const [cleared, setCleared] = useState<string[]>([]);

  const changeProvider = (id: string) => {
    setProviderId(id);
    setValues(dynamicValues(providers.find((p) => p.id === id)?.fields ?? []));
  };

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: StorageMappingInput = {
      name: name.trim(),
      target: target.trim(),
      read_only: readOnly || !!provider?.read_only,
      enabled,
      // Without the provider's field list the settings are unknown: leave them as stored.
      ...(provider ? { config: dynamicStringConfig(fields, values), secrets: dynamicSecrets(fields, values, cleared) } : {}),
    };
    if (mapping) {
      update.mutate(
        { id: mapping.id, body },
        {
          onSuccess: (m) => {
            toast.success(`${m.name} saved.`);
            onDone();
          },
        },
      );
    } else {
      body.provider_id = providerId;
      create.mutate(body, {
        onSuccess: (m) => {
          toast.success(m.oauth && !m.connected ? `${m.name} added. Use Connect to sign in to your account.` : `${m.name} added.`);
          onDone();
        },
      });
    }
  };

  const err = mutation.error;
  const limit = isApiError(err, 409, 'limit_reached');
  return (
    <form onSubmit={onSubmit} data-testid="my-storage-form">
      <DialogHeader>
        <DialogTitle>{mapping ? `Edit ${mapping.name}` : 'Add storage'}</DialogTitle>
        <DialogDescription>
          {provider?.description ||
            (mapping ? mapping.provider_name : 'Choose where your files are and the folder they appear in.')}
        </DialogDescription>
      </DialogHeader>
      <div className="flex flex-col gap-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField
            label="Provider"
            htmlFor="ms-provider"
            hint={mapping ? 'The provider cannot change.' : undefined}
            error={fieldError(err, 'provider_id')}
          >
            <Select
              id="ms-provider"
              value={providerId}
              disabled={!!mapping}
              onChange={(e) => changeProvider(e.target.value)}
              data-testid="ms-provider"
            >
              {!provider && <option value={providerId}>{mapping?.provider_name ?? 'Choose…'}</option>}
              {providers.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} ({p.kind_label})
                </option>
              ))}
            </Select>
          </FormField>
          <FormField label="Name" htmlFor="ms-name" error={fieldError(err, 'name')}>
            <Input id="ms-name" required autoFocus value={name} onChange={(e) => setName(e.target.value)} data-testid="ms-name" />
          </FormField>
          <FormField
            label="Folder in the desktop"
            htmlFor="ms-target"
            className="sm:col-span-2"
            hint={`Empty: ${provider?.default_target || '/config/<name>'}.`}
            error={fieldError(err, 'target')}
          >
            <Input
              id="ms-target"
              spellCheck={false}
              autoCapitalize="none"
              className="font-mono text-xs"
              placeholder={provider?.default_target || '/config/Drive'}
              value={target}
              onChange={(e) => setTarget(e.target.value)}
              data-testid="ms-target"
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
          idPrefix="ms"
          boolStyle="tri"
        />
        {provider?.oauth && !mapping?.connected && (
          <Alert variant="info">
            <AlertDescription>After saving, use Connect to sign in to your {provider.kind_label} account.</AlertDescription>
          </Alert>
        )}
        <SwitchField
          label="Read-only"
          description={provider?.read_only ? 'This provider is always mounted read-only.' : 'Files can be opened but not changed.'}
        >
          <Switch
            checked={readOnly || !!provider?.read_only}
            disabled={!!provider?.read_only}
            onCheckedChange={setReadOnly}
            data-testid="ms-read-only"
          />
        </SwitchField>
        <SwitchField label="Enabled" description="Disabled storage is not mounted.">
          <Switch checked={enabled} onCheckedChange={setEnabled} data-testid="ms-enabled" />
        </SwitchField>
        <ErrorAlert error={err} title={limit ? 'Limit reached' : undefined} />
      </div>
      <DialogFooter>
        <Button variant="outline" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" loading={mutation.isPending} data-testid="ms-save">
          {mapping ? 'Save' : 'Add storage'}
        </Button>
      </DialogFooter>
    </form>
  );
}
