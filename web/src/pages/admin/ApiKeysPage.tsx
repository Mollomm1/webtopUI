import { Ban, KeyRound, Plus } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useApiKeys, useCreateApiKey, useRevokeApiKey, useRoles } from '@/api/adminAccess';
import { fieldError } from '@/api/errors';
import type { ApiKey, ApiKeyCreated } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { CopyField } from '@/components/CopyButton';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { PageHeader } from '@/components/PageHeader';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative } from '@/lib/utils';

function keyStatus(k: ApiKey, now: number) {
  if (k.revoked_at) return <Badge variant="destructive">Revoked</Badge>;
  if (k.expires_at && new Date(k.expires_at).getTime() <= now) return <Badge variant="warning">Expired</Badge>;
  return <Badge variant="success">Active</Badge>;
}

export function ApiKeysPage() {
  const keys = useApiKeys();
  const revoke = useRevokeApiKey();
  const now = useNow(60_000);
  const [creating, setCreating] = useState(false);
  const [revoking, setRevoking] = useState<ApiKey | null>(null);
  const list = [...(keys.data ?? [])].sort(
    (a, b) => Number(!!a.revoked_at) - Number(!!b.revoked_at) || b.created_at.localeCompare(a.created_at),
  );

  return (
    <div>
      <PageHeader
        title="API keys"
        description={
          <>
            Keys for scripts and integrations. Send one as <code className="text-xs">Authorization: Bearer …</code>; the
            key’s role decides what it may do.
          </>
        }
        actions={
          <Button onClick={() => setCreating(true)} data-testid="api-key-create">
            <Plus aria-hidden />
            New API key
          </Button>
        }
      />
      <ErrorAlert error={keys.error} onRetry={() => void keys.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Key</TableHead>
            <TableHead>Role</TableHead>
            <TableHead>Status</TableHead>
            <TableHead>Expires</TableHead>
            <TableHead>Last used</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {keys.isPending && (
            <TableEmpty colSpan={7}>
              <Spinner label="Loading API keys…" />
            </TableEmpty>
          )}
          {keys.data && list.length === 0 && <TableEmpty colSpan={7}>No API keys yet.</TableEmpty>}
          {list.map((k) => (
            <TableRow key={k.id} data-testid="row" data-id={k.id} data-name={k.name} data-revoked={!!k.revoked_at}>
              <TableCell>
                <div className="font-medium">{k.name}</div>
                <div className="text-xs text-muted-foreground" title={formatDateTime(k.created_at)}>
                  by {k.created_by_name || 'unknown'}, {formatRelative(k.created_at, now)}
                </div>
              </TableCell>
              <TableCell className="font-mono text-xs">{k.prefix}…</TableCell>
              <TableCell>{k.role_name}</TableCell>
              <TableCell>{keyStatus(k, now)}</TableCell>
              <TableCell className="whitespace-nowrap" title={formatDateTime(k.expires_at)}>
                {k.expires_at ? formatDateTime(k.expires_at) : <span className="text-muted-foreground">Never</span>}
              </TableCell>
              <TableCell className="whitespace-nowrap" title={formatDateTime(k.last_used_at)}>
                {k.last_used_at ? (
                  <>
                    {formatRelative(k.last_used_at, now)}
                    {k.last_used_ip && <div className="font-mono text-xs text-muted-foreground">{k.last_used_ip}</div>}
                  </>
                ) : (
                  <span className="text-muted-foreground">Never</span>
                )}
              </TableCell>
              <TableCell>
                <div className="flex justify-end">
                  {!k.revoked_at && (
                    <Button
                      size="sm"
                      variant="ghost"
                      className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                      onClick={() => setRevoking(k)}
                      data-testid="api-key-revoke"
                    >
                      <Ban aria-hidden />
                      Revoke
                    </Button>
                  )}
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <CreateApiKeyDialog open={creating} onClose={() => setCreating(false)} />
      <ConfirmDialog
        open={!!revoking}
        onOpenChange={(o) => !o && setRevoking(null)}
        title={`Revoke ${revoking?.name ?? 'key'}?`}
        description="Requests with this key fail from now on. This cannot be undone."
        confirmLabel="Revoke key"
        onConfirm={async () => {
          if (!revoking) return;
          await revoke.mutateAsync(revoking.id);
          toast.success(`${revoking.name} revoked.`);
        }}
      />
    </div>
  );
}

function CreateApiKeyDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [created, setCreated] = useState<ApiKeyCreated | null>(null);
  const close = () => {
    setCreated(null);
    onClose();
  };
  return (
    <Dialog open={open} onOpenChange={(o) => !o && close()} dismissable={!created}>
      {created ? <KeyCreated created={created} onDone={close} /> : <CreateKeyForm onCreated={setCreated} onCancel={close} />}
    </Dialog>
  );
}

function CreateKeyForm({ onCreated, onCancel }: { onCreated: (k: ApiKeyCreated) => void; onCancel: () => void }) {
  const roles = useRoles();
  const create = useCreateApiKey();
  const [name, setName] = useState('');
  const [roleId, setRoleId] = useState('');
  const [expires, setExpires] = useState('');
  const today = new Date().toISOString().slice(0, 10);

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    create.mutate(
      {
        name: name.trim(),
        role_id: roleId,
        // End of the chosen day, local time.
        expires_at: expires ? new Date(`${expires}T23:59:59`).toISOString() : null,
      },
      { onSuccess: onCreated },
    );
  };

  const err = create.error;
  return (
    <form onSubmit={onSubmit}>
      <DialogHeader>
        <DialogTitle>New API key</DialogTitle>
        <DialogDescription>The key is shown once, right after it is created.</DialogDescription>
      </DialogHeader>
      <div className="flex flex-col gap-4 py-4">
        <FormField label="Name" htmlFor="key-name" hint="What uses this key." error={fieldError(err, 'name')}>
          <Input
            id="key-name"
            required
            autoFocus
            placeholder="e.g. LMS integration"
            value={name}
            onChange={(e) => setName(e.target.value)}
            data-testid="api-key-name"
          />
        </FormField>
        <FormField label="Role" htmlFor="key-role" error={fieldError(err, 'role_id')}>
          <Select
            id="key-role"
            required
            value={roleId}
            onChange={(e) => setRoleId(e.target.value)}
            data-testid="api-key-role"
          >
            <option value="" disabled>
              {roles.isPending ? 'Loading…' : 'Choose a role'}
            </option>
            {(roles.data ?? []).map((r) => (
              <option key={r.id} value={r.id}>
                {r.name}
              </option>
            ))}
          </Select>
        </FormField>
        <FormField
          label="Expires"
          htmlFor="key-expires"
          hint="Optional. The key stops working after this day."
          error={fieldError(err, 'expires_at')}
        >
          <Input
            id="key-expires"
            type="date"
            min={today}
            value={expires}
            onChange={(e) => setExpires(e.target.value)}
            data-testid="api-key-expires"
          />
        </FormField>
        <ErrorAlert error={roles.error ?? err} />
      </div>
      <DialogFooter>
        <Button variant="outline" onClick={onCancel}>
          Cancel
        </Button>
        <Button type="submit" loading={create.isPending} data-testid="api-key-submit">
          Create key
        </Button>
      </DialogFooter>
    </form>
  );
}

function KeyCreated({ created, onDone }: { created: ApiKeyCreated; onDone: () => void }) {
  return (
    <div>
      <DialogHeader>
        <DialogTitle className="flex items-center gap-2">
          <KeyRound className="size-5" aria-hidden />
          {created.api_key.name}
        </DialogTitle>
        <DialogDescription>Copy the key now. It cannot be shown again.</DialogDescription>
      </DialogHeader>
      <div className="flex flex-col gap-3 py-4">
        <CopyField value={created.key} testId="api-key-secret" />
        <Alert variant="warning">
          <AlertDescription>
            Anyone with this key acts with the <strong>{created.api_key.role_name}</strong> role. Store it in a secret
            manager.
          </AlertDescription>
        </Alert>
      </div>
      <DialogFooter>
        <Button onClick={onDone} data-testid="api-key-done">
          I have copied the key
        </Button>
      </DialogFooter>
    </div>
  );
}
