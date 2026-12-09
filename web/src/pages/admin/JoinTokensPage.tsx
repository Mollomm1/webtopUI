import { Plus, Trash2 } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { fieldError } from '@/api/errors';
import { useCreateJoinToken, useDeleteJoinToken, useJoinTokens, useZones } from '@/api/hosts';
import type { JoinToken, JoinTokenCreated, JoinTokenInput } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { CopyButton, CopyField } from '@/components/CopyButton';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { fromPairs, KeyValueEditor, type KeyValuePair } from '@/components/KeyValueEditor';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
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
import { HostsHeader, useHostsAccess } from './hosts/HostsHeader';
import { LabelBadges } from './hosts/hostUi';

export function JoinTokensPage() {
  const { canManage } = useHostsAccess();
  const tokens = useJoinTokens(canManage);
  const zones = useZones();
  const del = useDeleteJoinToken();
  const now = useNow(30_000);
  const [creating, setCreating] = useState(false);
  const [created, setCreated] = useState<JoinTokenCreated | null>(null);
  const [deleting, setDeleting] = useState<JoinToken | null>(null);

  const zoneName = new Map((zones.data ?? []).map((z) => [z.id, z.name]));
  const list = [...(tokens.data ?? [])].sort((a, b) => b.created_at.localeCompare(a.created_at));
  const cols = 7;

  return (
    <div>
      <HostsHeader
        description="A join token enrolls new agent hosts: run the command it comes with on a machine with Docker. The token is shown once."
        actions={
          canManage && (
            <Button onClick={() => setCreating(true)} data-testid="join-token-create">
              <Plus aria-hidden />
              New join token
            </Button>
          )
        }
      />
      {!canManage ? (
        <p className="text-sm text-muted-foreground">Join tokens need the hosts.manage permission.</p>
      ) : (
        <>
          <ErrorAlert error={tokens.error} onRetry={() => void tokens.refetch()} className="mb-4" />
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Description</TableHead>
                <TableHead>Zone</TableHead>
                <TableHead>Labels</TableHead>
                <TableHead className="text-right">Uses left</TableHead>
                <TableHead>Expires</TableHead>
                <TableHead>Last used</TableHead>
                <TableHead className="text-right">Actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {tokens.isPending && (
                <TableEmpty colSpan={cols}>
                  <Spinner label="Loading join tokens…" />
                </TableEmpty>
              )}
              {tokens.data && list.length === 0 && (
                <TableEmpty colSpan={cols}>No join tokens. Create one to add a host.</TableEmpty>
              )}
              {list.map((t) => {
                const expired = new Date(t.expires_at).getTime() <= now;
                const usedUp = t.uses_left === 0;
                return (
                  <TableRow key={t.id} data-testid="row" data-id={t.id}>
                    <TableCell>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="font-medium">{t.description || <span className="text-muted-foreground">No description</span>}</span>
                        {t.autoscale_id && <Badge variant="outline">Autoscaling</Badge>}
                        {(expired || usedUp) && <Badge variant="secondary">{expired ? 'Expired' : 'Used up'}</Badge>}
                      </div>
                      <div className="text-xs text-muted-foreground">
                        {t.created_by ? `by ${t.created_by} · ` : ''}
                        <span title={formatDateTime(t.created_at)}>{formatRelative(t.created_at, now)}</span>
                      </div>
                    </TableCell>
                    <TableCell>{zoneName.get(t.zone_id) ?? <span className="font-mono text-xs">{t.zone_id}</span>}</TableCell>
                    <TableCell className="max-w-56">
                      <LabelBadges labels={t.labels} />
                    </TableCell>
                    <TableCell className="text-right tabular-nums">{t.uses_left ?? 'Unlimited'}</TableCell>
                    <TableCell className="whitespace-nowrap" title={formatDateTime(t.expires_at)}>
                      {formatRelative(t.expires_at, now)}
                    </TableCell>
                    <TableCell className="whitespace-nowrap" title={formatDateTime(t.last_used_at)}>
                      {t.last_used_at ? formatRelative(t.last_used_at, now) : <span className="text-muted-foreground">Never</span>}
                    </TableCell>
                    <TableCell>
                      <div className="flex justify-end">
                        <Button
                          size="icon-sm"
                          variant="ghost"
                          className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                          onClick={() => setDeleting(t)}
                          title="Delete"
                          aria-label={`Delete join token ${t.description || t.id}`}
                          data-testid="join-token-delete"
                        >
                          <Trash2 />
                        </Button>
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        </>
      )}
      <Dialog open={creating} onOpenChange={setCreating} className="max-w-xl">
        {creating && (
          <JoinTokenForm
            onClose={() => setCreating(false)}
            onCreated={(t) => {
              setCreating(false);
              setCreated(t);
            }}
          />
        )}
      </Dialog>
      <Dialog open={!!created} onOpenChange={(o) => !o && setCreated(null)} className="max-w-2xl" dismissable={false}>
        {created && <CreatedToken token={created} onClose={() => setCreated(null)} />}
      </Dialog>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title="Delete this join token?"
        description="It can no longer enroll hosts. Hosts it already enrolled stay."
        confirmLabel="Delete token"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success('Join token deleted.');
        }}
      />
    </div>
  );
}

function JoinTokenForm({ onClose, onCreated }: { onClose: () => void; onCreated: (t: JoinTokenCreated) => void }) {
  const create = useCreateJoinToken();
  const zones = useZones();
  const [description, setDescription] = useState('');
  const [zoneId, setZoneId] = useState('');
  const [labels, setLabels] = useState<KeyValuePair[]>([]);
  const [uses, setUses] = useState('');
  const [hours, setHours] = useState('24');

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: JoinTokenInput = {
      description: description.trim(),
      labels: fromPairs(labels),
      expires_in_hours: Number(hours),
    };
    if (zoneId) body.zone_id = zoneId;
    if (uses.trim()) body.uses = Number(uses);
    create.mutate(body, { onSuccess: onCreated });
  };

  const err = create.error;
  const zoneList = [...(zones.data ?? [])].sort((a, b) => Number(b.is_default) - Number(a.is_default) || a.name.localeCompare(b.name));
  return (
    <form onSubmit={onSubmit} data-testid="join-token-form">
      <DialogHeader>
        <DialogTitle>New join token</DialogTitle>
        <DialogDescription>Hosts enrolled with it join the zone and carry the labels below.</DialogDescription>
      </DialogHeader>
      <div className="flex flex-col gap-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField label="Description" htmlFor="jt-description" className="sm:col-span-2" error={fieldError(err, 'description')}>
            <Input
              id="jt-description"
              autoFocus
              maxLength={200}
              placeholder="e.g. GPU nodes in rack 4"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              data-testid="jt-description"
            />
          </FormField>
          <FormField label="Zone" htmlFor="jt-zone" error={fieldError(err, 'zone_id')}>
            <Select id="jt-zone" value={zoneId} onChange={(e) => setZoneId(e.target.value)} data-testid="jt-zone">
              <option value="">Default zone</option>
              {zoneList.map((z) => (
                <option key={z.id} value={z.id}>
                  {z.name}
                  {z.is_default ? ' (default)' : ''}
                </option>
              ))}
            </Select>
          </FormField>
          <FormField label="Valid for (hours)" htmlFor="jt-hours" hint="1 to 8760 (a year)." error={fieldError(err, 'expires_in_hours')}>
            <Input
              id="jt-hours"
              type="number"
              required
              min={1}
              max={8760}
              step={1}
              className="tabular-nums"
              value={hours}
              onChange={(e) => setHours(e.target.value)}
              data-testid="jt-hours"
            />
          </FormField>
          <FormField label="Uses" htmlFor="jt-uses" hint="Hosts it may enroll. Empty: any number." error={fieldError(err, 'uses')}>
            <Input
              id="jt-uses"
              type="number"
              min={1}
              max={1000}
              step={1}
              className="tabular-nums"
              placeholder="Unlimited"
              value={uses}
              onChange={(e) => setUses(e.target.value)}
              data-testid="jt-uses"
            />
          </FormField>
        </div>
        <FormField label="Labels" hint="Given to every host enrolled with this token." error={fieldError(err, 'labels')}>
          <KeyValueEditor
            value={labels}
            onChange={setLabels}
            keyPlaceholder="key"
            valuePlaceholder="value"
            addLabel="Add label"
            data-testid="jt-labels"
          />
        </FormField>
        <ErrorAlert error={err} />
      </div>
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" loading={create.isPending} data-testid="jt-save">
          Create token
        </Button>
      </DialogFooter>
    </form>
  );
}

function CreatedToken({ token, onClose }: { token: JoinTokenCreated; onClose: () => void }) {
  return (
    <div data-testid="join-token-created">
      <DialogHeader>
        <DialogTitle>Join token created</DialogTitle>
        <DialogDescription>
          Run this command on the new host (it needs Docker). The agent connects to {token.manager || 'the manager'} and
          enrolls; the host then appears in the list. The token expires {formatDateTime(token.expires_at)}.
        </DialogDescription>
      </DialogHeader>
      <div className="flex flex-col gap-4">
        <Alert variant="warning">
          <AlertTitle>Copy it now</AlertTitle>
          <AlertDescription>The token is not shown again. Anyone who has it can enroll a host until it expires.</AlertDescription>
        </Alert>
        <div className="flex flex-col gap-1.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-sm font-medium">Command</span>
            <CopyButton value={token.command} label="Copy command" data-testid="jt-copy-command" />
          </div>
          <pre
            className="max-h-60 overflow-auto rounded-md border bg-muted/50 p-3 font-mono text-xs break-all whitespace-pre-wrap select-all"
            data-testid="jt-command"
          >
            {token.command}
          </pre>
        </div>
        <div className="flex flex-col gap-1.5">
          <span className="text-sm font-medium">Token</span>
          <CopyField value={token.token} testId="jt-token" />
        </div>
      </div>
      <DialogFooter>
        <Button onClick={onClose} data-testid="jt-done">
          I have copied it
        </Button>
      </DialogFooter>
    </div>
  );
}
