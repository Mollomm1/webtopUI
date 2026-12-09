import { Eye, Pencil, Plus, Send, Trash2 } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { fieldError } from '@/api/errors';
import { useCreateSiemSink, useDeleteSiemSink, useSiemSinks, useTestSiemSink, useUpdateSiemSink } from '@/api/siem';
import type { SiemSink, SiemSinkConfig, SiemSinkInput, SiemSinkKind } from '@/api/types';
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
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative } from '@/lib/utils';

const KIND_LABELS: Record<SiemSinkKind, string> = {
  syslog: 'Syslog',
  splunk_hec: 'Splunk HEC',
  http: 'HTTP webhook',
};

const KIND_DESCRIPTIONS: Record<SiemSinkKind, string> = {
  syslog: 'RFC 5424 messages over UDP, TCP or TLS (TCP and TLS use octet counting, RFC 6587).',
  splunk_hec: 'JSON events to a Splunk HTTP Event Collector.',
  http: 'Each event POSTed as JSON to a URL, optionally signed.',
};

function target(s: SiemSink): string {
  if (s.kind === 'syslog') return `${s.config.protocol ?? 'udp'}://${s.config.address ?? ''}`;
  return s.config.url ?? '';
}

export function LogForwardingPage() {
  const sinks = useSiemSinks();
  const del = useDeleteSiemSink();
  const test = useTestSiemSink();
  const canManage = useCan()('siem.manage');
  const now = useNow(30_000);
  const [editing, setEditing] = useState<SiemSink | 'new' | null>(null);
  const [deleting, setDeleting] = useState<SiemSink | null>(null);
  const list = [...(sinks.data ?? [])].sort((a, b) => a.name.localeCompare(b.name));
  const testing = (id: string) => test.isPending && test.variables === id;

  return (
    <div>
      <PageHeader
        title="Log forwarding"
        description={
          'Send the audit log, and optionally session events, to a SIEM as they happen. Undelivered events are retried.' +
          (canManage ? '' : ' Read-only: you do not have the siem.manage permission.')
        }
        actions={
          canManage && (
            <Button onClick={() => setEditing('new')} data-testid="sink-create">
              <Plus aria-hidden />
              New sink
            </Button>
          )
        }
      />
      <ErrorAlert error={sinks.error} onRetry={() => void sinks.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Kind</TableHead>
            <TableHead>Status</TableHead>
            <TableHead className="text-right">Sent</TableHead>
            <TableHead className="text-right">Pending</TableHead>
            <TableHead>Last success</TableHead>
            <TableHead>Last error</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {sinks.isPending && (
            <TableEmpty colSpan={8}>
              <Spinner label="Loading sinks…" />
            </TableEmpty>
          )}
          {sinks.data && list.length === 0 && <TableEmpty colSpan={8}>No sinks. Events stay in the audit log only.</TableEmpty>}
          {list.map((s) => {
            const recentError = !!s.last_error_at && (!s.last_success_at || s.last_error_at > s.last_success_at);
            return (
              <TableRow key={s.id} data-testid="row" data-id={s.id} data-name={s.name}>
                <TableCell>
                  <div className="font-medium">{s.name}</div>
                  <div className="max-w-64 truncate font-mono text-xs text-muted-foreground" title={target(s)}>
                    {target(s)}
                  </div>
                </TableCell>
                <TableCell>
                  <Badge variant="outline">{KIND_LABELS[s.kind] ?? s.kind}</Badge>
                </TableCell>
                <TableCell>
                  <div className="flex flex-wrap gap-1">
                    {!s.enabled ? (
                      <Badge>Disabled</Badge>
                    ) : recentError ? (
                      <Badge variant="destructive">Failing</Badge>
                    ) : (
                      <Badge variant="success">Enabled</Badge>
                    )}
                    {s.include_session_events && <Badge variant="info">+ session events</Badge>}
                  </div>
                </TableCell>
                <TableCell className="text-right tabular-nums">{s.sent_total.toLocaleString()}</TableCell>
                <TableCell className="text-right tabular-nums">
                  {s.pending > 0 ? <span className="text-warning">{s.pending.toLocaleString()}</span> : 0}
                </TableCell>
                <TableCell className="whitespace-nowrap" title={formatDateTime(s.last_success_at)}>
                  {s.last_success_at ? formatRelative(s.last_success_at, now) : <span className="text-muted-foreground">Never</span>}
                </TableCell>
                <TableCell className="max-w-64">
                  {s.last_error ? (
                    <>
                      <div className="truncate text-xs text-destructive" title={s.last_error}>
                        {s.last_error}
                      </div>
                      <div className="text-xs text-muted-foreground" title={formatDateTime(s.last_error_at)}>
                        {formatRelative(s.last_error_at, now)}
                      </div>
                    </>
                  ) : (
                    <span className="text-muted-foreground">—</span>
                  )}
                </TableCell>
                <TableCell>
                  <div className="flex justify-end gap-1">
                    {canManage && (
                      <Button
                        size="sm"
                        variant="outline"
                        loading={testing(s.id)}
                        onClick={() =>
                          test.mutate(s.id, {
                            onSuccess: (r) =>
                              r.ok
                                ? toast.success(
                                    `Test event delivered to ${s.name}${r.latency_ms !== undefined ? ` in ${r.latency_ms} ms` : ''}.`,
                                  )
                                : toast.error(`${s.name}: ${r.message}`),
                          })
                        }
                        data-testid="sink-test"
                      >
                        {!testing(s.id) && <Send aria-hidden />}
                        Test
                      </Button>
                    )}
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      onClick={() => setEditing(s)}
                      title={canManage ? 'Edit' : 'View'}
                      aria-label={`${canManage ? 'Edit' : 'View'} ${s.name}`}
                      data-testid="sink-edit"
                    >
                      {canManage ? <Pencil /> : <Eye />}
                    </Button>
                    {canManage && (
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                        onClick={() => setDeleting(s)}
                        title="Delete"
                        aria-label={`Delete ${s.name}`}
                        data-testid="sink-delete"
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
      <Dialog open={!!editing} onOpenChange={(o) => !o && setEditing(null)} className="max-w-xl">
        {editing && (
          <SinkForm sink={editing === 'new' ? undefined : editing} canManage={canManage} onDone={() => setEditing(null)} />
        )}
      </Dialog>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete sink ${deleting?.name ?? ''}?`}
        description="Events are no longer sent there. Pending events for it are dropped."
        confirmLabel="Delete sink"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success(`Sink ${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}

function SinkForm({ sink, canManage, onDone }: { sink?: SiemSink; canManage: boolean; onDone: () => void }) {
  const create = useCreateSiemSink();
  const update = useUpdateSiemSink();
  const mutation = sink ? update : create;
  const c = sink?.config;
  const [name, setName] = useState(sink?.name ?? '');
  const [kind, setKind] = useState<SiemSinkKind>(sink?.kind ?? 'syslog');
  const [enabled, setEnabled] = useState(sink?.enabled ?? true);
  const [sessionEvents, setSessionEvents] = useState(sink?.include_session_events ?? false);
  const [address, setAddress] = useState(c?.address ?? '');
  const [protocol, setProtocol] = useState<NonNullable<SiemSinkConfig['protocol']>>(c?.protocol ?? 'udp');
  const [url, setUrl] = useState(c?.url ?? '');
  const [index, setIndex] = useState(c?.index ?? '');
  const [source, setSource] = useState(c?.source ?? '');
  const [sourcetype, setSourcetype] = useState(c?.sourcetype ?? '');
  const [auth, setAuth] = useState<NonNullable<SiemSinkConfig['auth']>>(c?.auth ?? 'none');
  const [skipVerify, setSkipVerify] = useState(c?.tls_skip_verify ?? false);
  const [secret, setSecret] = useState('');

  const needsSecret = kind === 'splunk_hec' || (kind === 'http' && auth !== 'none');
  const usesTls = kind !== 'syslog' || protocol === 'tls';

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    let config: SiemSinkConfig;
    if (kind === 'syslog') config = { address: address.trim(), protocol };
    else if (kind === 'splunk_hec')
      config = { url: url.trim(), index: index.trim(), source: source.trim(), sourcetype: sourcetype.trim() };
    else config = { url: url.trim(), auth };
    if (usesTls) config.tls_skip_verify = skipVerify;
    const body: SiemSinkInput = { name: name.trim(), enabled, include_session_events: sessionEvents, config };
    if (!sink) body.kind = kind;
    if (needsSecret && secret) body.secret = secret;
    if (sink) {
      update.mutate(
        { id: sink.id, body },
        {
          onSuccess: (s) => {
            toast.success(`Sink ${s.name} saved.`);
            onDone();
          },
        },
      );
    } else {
      create.mutate(body, {
        onSuccess: (s) => {
          toast.success(`Sink ${s.name} created. Use Test to send a first event.`);
          onDone();
        },
      });
    }
  };

  const err = mutation.error;
  const secretLabel = kind === 'splunk_hec' ? 'HEC token' : auth === 'hmac' ? 'HMAC key' : 'Bearer token';
  return (
    <form onSubmit={onSubmit} data-testid="sink-form">
      <DialogHeader>
        <DialogTitle>{sink ? (canManage ? `Edit ${sink.name}` : sink.name) : 'New log forwarding sink'}</DialogTitle>
        <DialogDescription>{KIND_DESCRIPTIONS[kind]}</DialogDescription>
      </DialogHeader>
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField label="Name" htmlFor="sink-name" error={fieldError(err, 'name')}>
            <Input id="sink-name" required autoFocus value={name} onChange={(e) => setName(e.target.value)} data-testid="sink-name" />
          </FormField>
          <FormField label="Kind" htmlFor="sink-kind" error={fieldError(err, 'kind')}>
            <Select
              id="sink-kind"
              value={kind}
              disabled={!!sink}
              onChange={(e) => setKind(e.target.value as SiemSinkKind)}
              data-testid="sink-kind"
            >
              {(Object.keys(KIND_LABELS) as SiemSinkKind[]).map((k) => (
                <option key={k} value={k}>
                  {KIND_LABELS[k]}
                </option>
              ))}
            </Select>
          </FormField>

          {kind === 'syslog' && (
            <>
              <FormField
                label="Address"
                htmlFor="sink-address"
                hint="host:port, e.g. siem.example.com:514"
                error={fieldError(err, 'config.address')}
              >
                <Input
                  id="sink-address"
                  required
                  spellCheck={false}
                  autoCapitalize="none"
                  className="font-mono text-xs"
                  placeholder="siem.example.com:514"
                  value={address}
                  onChange={(e) => setAddress(e.target.value)}
                  data-testid="sink-address"
                />
              </FormField>
              <FormField label="Protocol" htmlFor="sink-protocol" error={fieldError(err, 'config.protocol')}>
                <Select
                  id="sink-protocol"
                  value={protocol}
                  onChange={(e) => setProtocol(e.target.value as typeof protocol)}
                  data-testid="sink-protocol"
                >
                  <option value="udp">UDP</option>
                  <option value="tcp">TCP</option>
                  <option value="tls">TLS</option>
                </Select>
              </FormField>
            </>
          )}

          {kind !== 'syslog' && (
            <FormField
              label="URL"
              htmlFor="sink-url"
              className="sm:col-span-2"
              hint={
                kind === 'splunk_hec'
                  ? 'Base URL of the collector, e.g. https://splunk.example.com:8088 (the event endpoint is added).'
                  : 'Events are POSTed here as JSON.'
              }
              error={fieldError(err, 'config.url')}
            >
              <Input
                id="sink-url"
                type="url"
                required
                spellCheck={false}
                className="font-mono text-xs"
                placeholder={kind === 'splunk_hec' ? 'https://splunk.example.com:8088' : 'https://hooks.example.com/webtopui'}
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                data-testid="sink-url"
              />
            </FormField>
          )}

          {kind === 'splunk_hec' && (
            <>
              <FormField label="Index" htmlFor="sink-index" hint="Empty: the token's default." error={fieldError(err, 'config.index')}>
                <Input id="sink-index" value={index} onChange={(e) => setIndex(e.target.value)} data-testid="sink-index" />
              </FormField>
              <FormField label="Source" htmlFor="sink-source" hint="Default: webtopui" error={fieldError(err, 'config.source')}>
                <Input
                  id="sink-source"
                  placeholder="webtopui"
                  value={source}
                  onChange={(e) => setSource(e.target.value)}
                  data-testid="sink-source"
                />
              </FormField>
              <FormField
                label="Source type"
                htmlFor="sink-sourcetype"
                hint="Default: webtopui:audit"
                error={fieldError(err, 'config.sourcetype')}
              >
                <Input
                  id="sink-sourcetype"
                  placeholder="webtopui:audit"
                  value={sourcetype}
                  onChange={(e) => setSourcetype(e.target.value)}
                  data-testid="sink-sourcetype"
                />
              </FormField>
            </>
          )}

          {kind === 'http' && (
            <FormField
              label="Authentication"
              htmlFor="sink-auth"
              hint={
                auth === 'hmac'
                  ? 'X-Webtopui-Signature carries an HMAC-SHA256 of the body.'
                  : auth === 'bearer'
                    ? 'Sent as Authorization: Bearer <token>.'
                    : undefined
              }
              error={fieldError(err, 'config.auth')}
            >
              <Select id="sink-auth" value={auth} onChange={(e) => setAuth(e.target.value as typeof auth)} data-testid="sink-auth">
                <option value="none">None</option>
                <option value="bearer">Bearer token</option>
                <option value="hmac">HMAC signature</option>
              </Select>
            </FormField>
          )}

          {needsSecret && (
            <FormField
              label={secretLabel}
              htmlFor="sink-secret"
              hint={sink?.secret_set ? 'Stored. Leave empty to keep it.' : undefined}
              error={fieldError(err, 'secret')}
            >
              <Input
                id="sink-secret"
                type="password"
                autoComplete="new-password"
                required={!sink?.secret_set}
                placeholder={sink?.secret_set ? 'Unchanged' : ''}
                value={secret}
                onChange={(e) => setSecret(e.target.value)}
                data-testid="sink-secret"
              />
            </FormField>
          )}
        </div>

        <SwitchField label="Enabled" description="Disabled sinks receive nothing; events are not queued for them.">
          <Switch checked={enabled} onCheckedChange={setEnabled} data-testid="sink-enabled" />
        </SwitchField>
        <SwitchField
          label="Include session events"
          description="Also forward session events (launches, state changes, blocked web requests), not only the audit log."
        >
          <Switch checked={sessionEvents} onCheckedChange={setSessionEvents} data-testid="sink-session-events" />
        </SwitchField>
        {usesTls && (
          <SwitchField label="Skip certificate verification" description="Testing only: accepts any server certificate.">
            <Switch checked={skipVerify} onCheckedChange={setSkipVerify} data-testid="sink-skip-verify" />
          </SwitchField>
        )}
        <ErrorAlert error={err} />
      </fieldset>
      <DialogFooter>
        <Button variant="outline" onClick={onDone}>
          {canManage ? 'Cancel' : 'Close'}
        </Button>
        {canManage && (
          <Button type="submit" loading={mutation.isPending} data-testid="sink-save">
            {sink ? 'Save' : 'Create sink'}
          </Button>
        )}
      </DialogFooter>
    </form>
  );
}
