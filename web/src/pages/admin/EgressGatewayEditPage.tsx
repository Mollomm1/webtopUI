import { useNavigate, useParams } from '@tanstack/react-router';
import { AlertTriangle, ExternalLink, Plus, X } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useGroups } from '@/api/admin';
import { fieldError } from '@/api/errors';
import { useCreateEgressGateway, useEgressGateway, useUpdateEgressGateway } from '@/api/network';
import type { EgressGateway, EgressGatewayInput, EgressGatewayKind } from '@/api/types';
import { BackLink } from '@/components/BackLink';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { FormFooter } from '@/components/FormFooter';
import { fromPairs, KeyValueEditor, newPair, toPairs, type KeyValuePair } from '@/components/KeyValueEditor';
import { MultiSelect } from '@/components/MultiSelect';
import { PageHeader } from '@/components/PageHeader';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { useCan } from '@/lib/auth';
import { usePageTitle } from '@/lib/branding';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative } from '@/lib/utils';
import { GATEWAY_KIND_LABELS, GatewayStatusBadge, GLUETUN_DOCS_URL } from './network/GatewayStatus';
import { useNetworkAccess } from './network/NetworkHeader';

export function EgressGatewayEditPage() {
  const { gatewayId } = useParams({ strict: false }) as { gatewayId?: string };
  const gateway = useEgressGateway(gatewayId);

  if (gatewayId && !gateway.data) {
    return (
      <div>
        <BackLink to="/admin/network/gateways">Egress gateways</BackLink>
        {gateway.error ? <ErrorAlert error={gateway.error} onRetry={() => void gateway.refetch()} /> : <FullPageSpinner />}
      </div>
    );
  }
  return <GatewayForm key={gatewayId ?? 'new'} gateway={gateway.data} />;
}

/** Common gluetun variables (https://github.com/qdm12/gluetun-wiki). */
const ENV_HINTS: { key: string; hint: string }[] = [
  { key: 'VPN_SERVICE_PROVIDER', hint: 'mullvad, protonvpn, nordvpn, surfshark, … or custom' },
  { key: 'VPN_TYPE', hint: 'wireguard or openvpn' },
  { key: 'SERVER_COUNTRIES', hint: 'e.g. Netherlands,Germany' },
  { key: 'SERVER_CITIES', hint: 'e.g. Amsterdam' },
  { key: 'SERVER_HOSTNAMES', hint: 'pin specific servers' },
  { key: 'WIREGUARD_ADDRESSES', hint: 'interface address from your WireGuard config, e.g. 10.64.222.21/32' },
];

const SECRET_HINTS = ['WIREGUARD_PRIVATE_KEY', 'WIREGUARD_PRESHARED_KEY', 'OPENVPN_USER', 'OPENVPN_PASSWORD'];

interface SecretRow {
  id: number;
  key: string;
  value: string;
  /** Stored on the server; an empty value keeps it. */
  stored: boolean;
}

let nextSecretId = 1;
const secretRow = (key = '', stored = false): SecretRow => ({ id: nextSecretId++, key, value: '', stored });

function GatewayForm({ gateway }: { gateway?: EgressGateway }) {
  const navigate = useNavigate();
  const { canManage } = useNetworkAccess();
  const canListGroups = useCan()('groups.view');
  const groups = useGroups(canListGroups);
  const create = useCreateEgressGateway();
  const update = useUpdateEgressGateway();
  const mutation = gateway ? update : create;
  const now = useNow(30_000);
  usePageTitle(gateway ? `Gateway ${gateway.name}` : 'New egress gateway');

  const [kind, setKind] = useState<EgressGatewayKind>(gateway?.kind ?? 'gluetun');
  const [name, setName] = useState(gateway?.name ?? '');
  const [description, setDescription] = useState(gateway?.description ?? '');
  const [enabled, setEnabled] = useState(gateway?.enabled ?? true);
  const [userSelectable, setUserSelectable] = useState(gateway?.user_selectable ?? false);
  const [groupIds, setGroupIds] = useState<string[]>(gateway?.group_ids ?? []);
  const [image, setImage] = useState(gateway?.image ?? '');
  const [env, setEnv] = useState<KeyValuePair[]>(() =>
    gateway ? toPairs(gateway.env) : [newPair('VPN_SERVICE_PROVIDER'), newPair('VPN_TYPE', 'wireguard')],
  );
  const [secrets, setSecrets] = useState<SecretRow[]>(() =>
    gateway ? gateway.secret_env_keys.map((k) => secretRow(k, true)) : [secretRow('WIREGUARD_PRIVATE_KEY')],
  );
  const [proxyUrl, setProxyUrl] = useState(gateway?.proxy_url ?? '');
  const [proxyUser, setProxyUser] = useState(gateway?.proxy_username ?? '');
  const [proxyPassword, setProxyPassword] = useState('');
  const [clearPassword, setClearPassword] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);

  const isGluetun = kind === 'gluetun';

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    setLocalError(null);
    const body: EgressGatewayInput = {
      name: name.trim(),
      description: description.trim(),
      enabled,
      user_selectable: userSelectable,
      ...(canListGroups ? { group_ids: groupIds } : {}),
    };
    if (!gateway) body.kind = kind;
    if (isGluetun) {
      const secretEnv: Record<string, string> = {};
      for (const r of secrets) {
        const k = r.key.trim();
        if (!k) continue;
        if (!r.stored && !r.value) return setLocalError(`Enter a value for the secret ${k}, or remove it.`);
        // An empty value of a stored key keeps the stored value.
        secretEnv[k] = r.value;
      }
      body.image = image.trim();
      body.env = fromPairs(env);
      body.secret_env = secretEnv;
    } else {
      body.proxy_url = proxyUrl.trim();
      body.proxy_username = proxyUser.trim();
      if (proxyPassword) body.proxy_password = proxyPassword;
      else if (clearPassword) body.proxy_password = '';
    }

    if (gateway) {
      update.mutate(
        { id: gateway.id, body },
        {
          onSuccess: (g) => {
            setProxyPassword('');
            setClearPassword(false);
            setSecrets(g.secret_env_keys.map((k) => secretRow(k, true)));
            toast.success(
              g.kind === 'gluetun' ? `${g.name} saved. Its VPN container restarts if the configuration changed.` : `${g.name} saved.`,
            );
          },
        },
      );
    } else {
      create.mutate(body, {
        onSuccess: (g) => {
          toast.success(g.kind === 'gluetun' ? `${g.name} created. Its VPN container is starting.` : `${g.name} created.`);
          void navigate({ to: '/admin/network/gateways/$gatewayId', params: { gatewayId: g.id } });
        },
      });
    }
  };

  const err = mutation.error;
  const envKeys = new Set(env.map((p) => p.key.trim()).filter(Boolean));
  const secretKeys = new Set(secrets.map((r) => r.key.trim()).filter(Boolean));
  const both = [...envKeys].filter((k) => secretKeys.has(k));
  const removedSecrets = isGluetun
    ? (gateway?.secret_env_keys ?? []).filter((k) => !secrets.some((r) => r.stored && r.key === k))
    : [];
  const footerStatus = clearPassword
    ? 'The stored proxy password is removed on save.'
    : removedSecrets.length > 0
      ? `${removedSecrets.join(', ')} ${removedSecrets.length === 1 ? 'is' : 'are'} removed on save.`
      : undefined;

  return (
    <form onSubmit={onSubmit}>
      <BackLink to="/admin/network/gateways">Egress gateways</BackLink>
      <PageHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            {gateway ? gateway.name : 'New egress gateway'}
            {gateway && <GatewayStatusBadge status={gateway.status} />}
          </span>
        }
        description={canManage ? undefined : 'Read-only: you do not have the network.manage permission.'}
      />
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-6">
        {gateway && (
          <Card data-testid="gateway-health">
            <CardContent className="grid gap-x-6 gap-y-2 py-4 text-sm sm:grid-cols-4">
              <div>
                <div className="text-xs text-muted-foreground">Status</div>
                <GatewayStatusBadge status={gateway.status} />
              </div>
              <div>
                <div className="text-xs text-muted-foreground">Public IP</div>
                <div className="font-mono text-xs">{gateway.public_ip || '—'}</div>
              </div>
              <div>
                <div className="text-xs text-muted-foreground">Checked</div>
                <div title={formatDateTime(gateway.checked_at)}>
                  {gateway.checked_at ? formatRelative(gateway.checked_at, now) : 'Never'}
                </div>
              </div>
              <div>
                <div className="text-xs text-muted-foreground">Running sessions</div>
                <div className="tabular-nums">{gateway.sessions_running}</div>
              </div>
              {gateway.status_message && (
                <p className="text-xs text-muted-foreground sm:col-span-4">{gateway.status_message}</p>
              )}
            </CardContent>
          </Card>
        )}

        <Card>
          <CardHeader>
            <CardTitle>General</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <FormField label="Name" htmlFor="gw-name" hint="Users see it when they choose a gateway." error={fieldError(err, 'name')}>
              <Input id="gw-name" required value={name} onChange={(e) => setName(e.target.value)} data-testid="gw-name" />
            </FormField>
            <FormField
              label="Kind"
              htmlFor="gw-kind"
              hint={gateway ? 'The kind cannot change; create another gateway instead.' : undefined}
              error={fieldError(err, 'kind')}
            >
              <Select
                id="gw-kind"
                value={kind}
                disabled={!!gateway}
                onChange={(e) => setKind(e.target.value as EgressGatewayKind)}
                data-testid="gw-kind"
              >
                <option value="gluetun">{GATEWAY_KIND_LABELS.gluetun}: WireGuard or OpenVPN client run by webtopUI</option>
                <option value="proxy">{GATEWAY_KIND_LABELS.proxy}: an existing HTTP, HTTPS or SOCKS5 proxy</option>
              </Select>
            </FormField>
            <FormField label="Description" htmlFor="gw-description" className="sm:col-span-2" error={fieldError(err, 'description')}>
              <Input
                id="gw-description"
                placeholder="e.g. Exit in Amsterdam"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                data-testid="gw-description"
              />
            </FormField>
            <SwitchField label="Enabled" description="Disabled gateways stop their container and cannot be used by new sessions.">
              <Switch checked={enabled} onCheckedChange={setEnabled} data-testid="gw-enabled" />
            </SwitchField>
            <SwitchField
              label="Users may choose it"
              description="Members of the groups below can pick it at launch when the “Users choose the gateway” setting is on."
            >
              <Switch checked={userSelectable} onCheckedChange={setUserSelectable} data-testid="gw-user-selectable" />
            </SwitchField>
            {userSelectable && (
              <FormField label="Groups" className="sm:col-span-2" error={fieldError(err, 'group_ids')}>
                <ErrorAlert error={groups.error} />
                <MultiSelect
                  options={(groups.data ?? []).map((g) => ({
                    value: g.id,
                    label: g.name,
                    description: g.description || undefined,
                  }))}
                  value={groupIds}
                  onChange={setGroupIds}
                  disabled={!canManage}
                  emptyText={
                    !canListGroups
                      ? 'You need the groups.view permission to choose groups.'
                      : groups.isPending
                        ? 'Loading…'
                        : 'No groups.'
                  }
                  data-testid="gw-groups"
                />
              </FormField>
            )}
          </CardContent>
        </Card>

        {isGluetun ? (
          <Card data-testid="gw-gluetun">
            <CardHeader>
              <CardTitle>VPN connection</CardTitle>
              <CardDescription>
                webtopUI runs a gluetun container with these variables; sessions using the gateway send all their
                traffic through it.{' '}
                <a
                  href={GLUETUN_DOCS_URL}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-0.5 text-primary hover:underline"
                >
                  Settings for your provider
                  <ExternalLink className="size-3" aria-hidden />
                </a>
              </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-5">
              <FormField
                label="Environment"
                hint="Not secret: shown to anyone who can read this page."
                error={fieldError(err, 'env')}
              >
                <KeyValueEditor
                  value={env}
                  onChange={setEnv}
                  keyPlaceholder="NAME"
                  valuePlaceholder="value"
                  addLabel="Add variable"
                  disabled={!canManage}
                  data-testid="gw-env"
                />
              </FormField>
              <ul className="grid gap-1 text-xs text-muted-foreground sm:grid-cols-2">
                {ENV_HINTS.map((h) => (
                  <li key={h.key} className="flex items-start gap-1.5">
                    {canManage && !envKeys.has(h.key) ? (
                      <button
                        type="button"
                        className="inline-flex shrink-0 cursor-pointer items-center gap-0.5 font-mono text-primary hover:underline"
                        onClick={() => setEnv((cur) => [...cur, newPair(h.key)])}
                        title={`Add ${h.key}`}
                      >
                        <Plus className="size-3" aria-hidden />
                        {h.key}
                      </button>
                    ) : (
                      <code className="shrink-0">{h.key}</code>
                    )}
                    <span>{h.hint}</span>
                  </li>
                ))}
              </ul>

              <FormField
                label="Secrets"
                hint="Keys, passwords and tokens. Values are stored encrypted and never shown again; leave a stored value empty to keep it."
                error={fieldError(err, 'secret_env')}
              >
                <SecretEnvEditor value={secrets} onChange={setSecrets} disabled={!canManage} />
              </FormField>
              {canManage && (
                <div className="flex flex-wrap gap-x-3 gap-y-1 text-xs">
                  {SECRET_HINTS.filter((k) => !secretKeys.has(k)).map((k) => (
                    <button
                      key={k}
                      type="button"
                      className="inline-flex cursor-pointer items-center gap-0.5 font-mono text-primary hover:underline"
                      onClick={() => setSecrets((cur) => [...cur, secretRow(k)])}
                    >
                      <Plus className="size-3" aria-hidden />
                      {k}
                    </button>
                  ))}
                </div>
              )}
              {both.length > 0 && (
                <p className="flex items-start gap-1 text-xs text-warning">
                  <AlertTriangle className="mt-0.5 size-3 shrink-0" aria-hidden />
                  {both.join(', ')} {both.length === 1 ? 'is' : 'are'} set both as a variable and as a secret.
                </p>
              )}
              <FormField
                label="Image"
                htmlFor="gw-image"
                hint="Empty: the default gluetun image (WEBTOPUI_GLUETUN_IMAGE)."
                error={fieldError(err, 'image')}
              >
                <Input
                  id="gw-image"
                  spellCheck={false}
                  autoCapitalize="none"
                  className="font-mono"
                  placeholder="qmcgaw/gluetun:v3"
                  value={image}
                  onChange={(e) => setImage(e.target.value)}
                  data-testid="gw-image"
                />
              </FormField>
            </CardContent>
          </Card>
        ) : (
          <Card data-testid="gw-proxy">
            <CardHeader>
              <CardTitle>Proxy</CardTitle>
              <CardDescription>
                Sessions using the gateway send their web traffic through this proxy. Other protocols have no route out.
              </CardDescription>
            </CardHeader>
            <CardContent className="grid gap-4 sm:grid-cols-2">
              <FormField
                label="Proxy URL"
                htmlFor="gw-proxy-url"
                className="sm:col-span-2"
                hint="http://, https:// or socks5:// with host and port, without credentials."
                error={fieldError(err, 'proxy_url')}
              >
                <Input
                  id="gw-proxy-url"
                  required
                  spellCheck={false}
                  autoCapitalize="none"
                  className="font-mono"
                  placeholder="socks5://proxy.example.com:1080"
                  value={proxyUrl}
                  onChange={(e) => setProxyUrl(e.target.value)}
                  data-testid="gw-proxy-url"
                />
              </FormField>
              <FormField label="Username" htmlFor="gw-proxy-user" hint="Optional." error={fieldError(err, 'proxy_username')}>
                <Input
                  id="gw-proxy-user"
                  autoComplete="off"
                  value={proxyUser}
                  onChange={(e) => setProxyUser(e.target.value)}
                  data-testid="gw-proxy-username"
                />
              </FormField>
              <FormField
                label="Password"
                htmlFor="gw-proxy-password"
                hint={gateway?.proxy_password_set ? 'Stored. Leave empty to keep it.' : 'Optional.'}
                error={fieldError(err, 'proxy_password')}
              >
                <div className="flex items-center gap-2">
                  <Input
                    id="gw-proxy-password"
                    type="password"
                    autoComplete="new-password"
                    placeholder={gateway?.proxy_password_set && !clearPassword ? 'Unchanged' : ''}
                    value={proxyPassword}
                    disabled={clearPassword}
                    onChange={(e) => setProxyPassword(e.target.value)}
                    data-testid="gw-proxy-password"
                  />
                  {gateway?.proxy_password_set && (
                    <Button
                      variant={clearPassword ? 'secondary' : 'ghost'}
                      size="sm"
                      onClick={() => {
                        setProxyPassword('');
                        setClearPassword((v) => !v);
                      }}
                    >
                      {clearPassword ? 'Keep stored' : 'Remove'}
                    </Button>
                  )}
                </div>
              </FormField>
            </CardContent>
          </Card>
        )}

        {localError ? <ErrorAlert error={new Error(localError)} /> : <ErrorAlert error={err} />}
      </fieldset>
      {canManage && (
        <FormFooter status={footerStatus}>
          <Button variant="outline" onClick={() => void navigate({ to: '/admin/network/gateways' })}>
            Cancel
          </Button>
          <Button type="submit" loading={mutation.isPending} data-testid="save">
            {gateway ? 'Save' : 'Create gateway'}
          </Button>
        </FormFooter>
      )}
    </form>
  );
}

/** Write-only secret variables: stored ones show as “set” and can be replaced or removed. */
function SecretEnvEditor({
  value,
  onChange,
  disabled,
}: {
  value: SecretRow[];
  onChange: (v: SecretRow[]) => void;
  disabled?: boolean;
}) {
  const update = (id: number, patch: Partial<SecretRow>) => onChange(value.map((r) => (r.id === id ? { ...r, ...patch } : r)));
  return (
    <div className="flex flex-col gap-2" data-testid="gw-secret-env">
      {value.map((r) => (
        <div key={r.id} className="flex items-center gap-2" data-testid="gw-secret-row" data-key={r.key} data-stored={r.stored}>
          {r.stored ? (
            <div className="flex min-w-0 flex-1 items-center gap-2">
              <code className="min-w-0 truncate text-xs">{r.key}</code>
              <Badge variant="success">Set</Badge>
            </div>
          ) : (
            <Input
              value={r.key}
              placeholder="NAME"
              disabled={disabled}
              spellCheck={false}
              autoCapitalize="none"
              aria-label="Secret name"
              className="min-w-0 flex-1 font-mono text-xs"
              onChange={(e) => update(r.id, { key: e.target.value })}
            />
          )}
          <Input
            type="password"
            autoComplete="new-password"
            value={r.value}
            disabled={disabled}
            placeholder={r.stored ? 'Unchanged (type to replace)' : 'Value'}
            aria-label={`Value of ${r.key || 'the secret'}`}
            className="min-w-0 flex-[1.4]"
            onChange={(e) => update(r.id, { value: e.target.value })}
          />
          <Button
            size="icon"
            variant="ghost"
            disabled={disabled}
            onClick={() => onChange(value.filter((x) => x.id !== r.id))}
            aria-label={`Remove ${r.key || 'secret'}`}
            title={r.stored ? 'Remove the stored secret' : 'Remove'}
          >
            <X />
          </Button>
        </div>
      ))}
      {!disabled && (
        <Button size="sm" variant="outline" className="w-fit" onClick={() => onChange([...value, secretRow()])}>
          <Plus aria-hidden />
          Add secret
        </Button>
      )}
      {value.length === 0 && <p className="text-sm text-muted-foreground">No secrets.</p>}
    </div>
  );
}
