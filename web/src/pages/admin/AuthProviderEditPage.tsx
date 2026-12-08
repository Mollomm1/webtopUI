import { useNavigate, useParams } from '@tanstack/react-router';
import { PlugZap } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useAuthProvider, useCreateAuthProvider, useUpdateAuthProvider } from '@/api/adminAccess';
import { fieldError } from '@/api/errors';
import type { AuthProvider, AuthProviderEndpoints, AuthProviderInput, AuthProviderKind } from '@/api/types';
import { BackLink } from '@/components/BackLink';
import { CopyField } from '@/components/CopyButton';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { FormFooter } from '@/components/FormFooter';
import { PageHeader } from '@/components/PageHeader';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { toast } from '@/lib/toast';
import { ConfigFields } from './authProviders/ConfigFields';
import { configFromApi, configToApi, KIND_LABELS, SECRET_LABELS, slugify, type ConfigDraft } from './authProviders/providerFields';
import { useProviderTest } from './authProviders/useProviderTest';

const KINDS = new Set<string>(['oidc', 'saml', 'ldap']);

export function AuthProviderEditPage() {
  const { providerId, kind } = useParams({ strict: false }) as { providerId?: string; kind?: string };
  const provider = useAuthProvider(providerId);

  if (providerId && !provider.data) {
    return (
      <div>
        <BackLink to="/admin/auth-providers">Sign-in providers</BackLink>
        {provider.error ? (
          <ErrorAlert error={provider.error} onRetry={() => void provider.refetch()} />
        ) : (
          <FullPageSpinner />
        )}
      </div>
    );
  }
  if (!providerId && !KINDS.has(kind ?? '')) {
    return (
      <div>
        <BackLink to="/admin/auth-providers">Sign-in providers</BackLink>
        <ErrorAlert error={new Error(`Unknown provider type “${kind ?? ''}”.`)} />
      </div>
    );
  }
  return (
    <ProviderForm
      key={providerId ?? `new-${kind}`}
      provider={provider.data}
      kind={provider.data?.kind ?? (kind as AuthProviderKind)}
    />
  );
}

function ProviderForm({ provider, kind }: { provider?: AuthProvider; kind: AuthProviderKind }) {
  const navigate = useNavigate();
  const create = useCreateAuthProvider();
  const update = useUpdateAuthProvider();
  const test = useProviderTest();
  const mutation = provider ? update : create;

  const [name, setName] = useState(provider?.name ?? '');
  const [slug, setSlug] = useState(provider?.slug ?? '');
  const [slugTouched, setSlugTouched] = useState(!!provider);
  const [enabled, setEnabled] = useState(provider?.enabled ?? true);
  const [autoCreate, setAutoCreate] = useState(provider?.auto_create_users ?? true);
  const [config, setConfig] = useState<ConfigDraft>(() => configFromApi(kind, provider?.config));
  const [secret, setSecret] = useState('');
  const [clearSecret, setClearSecret] = useState(false);

  const secretLabel = SECRET_LABELS[kind];

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: AuthProviderInput = {
      name: name.trim(),
      slug: slug.trim(),
      enabled,
      auto_create_users: autoCreate,
      config: configToApi(kind, config, provider?.config),
    };
    if (secretLabel) {
      if (secret) body.secret = secret;
      else if (clearSecret) body.secret = null;
    }
    if (provider) {
      update.mutate(
        { id: provider.id, body },
        {
          onSuccess: (p) => {
            setSecret('');
            setClearSecret(false);
            toast.success(`${p.name} saved.`);
          },
        },
      );
    } else {
      create.mutate(
        { ...body, kind },
        {
          onSuccess: (p) => {
            toast.success(`${p.name} created. Configure the identity provider with the URLs below.`);
            void navigate({ to: '/admin/auth-providers/$providerId', params: { providerId: p.id } });
          },
        },
      );
    }
  };

  const err = mutation.error;
  return (
    <form onSubmit={onSubmit}>
      <BackLink to="/admin/auth-providers">Sign-in providers</BackLink>
      <PageHeader
        title={
          <span className="flex items-center gap-2">
            {provider ? provider.name : `New ${KIND_LABELS[kind]} provider`}
            <Badge variant="outline">{kind.toUpperCase()}</Badge>
          </span>
        }
        actions={
          provider && (
            <Button
              variant="outline"
              loading={test.busyId === provider.id}
              onClick={() => test.run(provider)}
              data-testid="provider-test"
            >
              {test.busyId !== provider.id && <PlugZap aria-hidden />}
              Test connection
            </Button>
          )
        }
      />
      <div className="flex flex-col gap-6">
        {provider && <EndpointsCard endpoints={provider.endpoints} />}

        <Card>
          <CardHeader>
            <CardTitle>General</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <FormField label="Name" htmlFor="provider-name" hint="Shown on the sign-in page." error={fieldError(err, 'name')}>
              <Input
                id="provider-name"
                required
                value={name}
                onChange={(e) => {
                  setName(e.target.value);
                  if (!slugTouched) setSlug(slugify(e.target.value));
                }}
                data-testid="provider-name"
              />
            </FormField>
            <FormField
              label="Slug"
              htmlFor="provider-slug"
              hint="Used in the sign-in URLs. Changing it breaks the URLs configured at the provider."
              error={fieldError(err, 'slug')}
            >
              <Input
                id="provider-slug"
                required
                pattern="[a-z0-9][a-z0-9-]*"
                className="font-mono"
                value={slug}
                onChange={(e) => {
                  setSlugTouched(true);
                  setSlug(e.target.value);
                }}
                data-testid="provider-slug"
              />
            </FormField>
            <SwitchField label="Enabled" description="Disabled providers are hidden from the sign-in page.">
              <Switch checked={enabled} onCheckedChange={setEnabled} data-testid="provider-enabled" />
            </SwitchField>
            <SwitchField
              label="Create users at first sign-in"
              description="Otherwise only users an admin created for this provider can sign in."
            >
              <Switch checked={autoCreate} onCheckedChange={setAutoCreate} data-testid="provider-auto-create" />
            </SwitchField>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>{KIND_LABELS[kind]}</CardTitle>
            <CardDescription>
              Groups from the provider are matched against each group’s “Identity provider groups”.
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <ConfigFields kind={kind} value={config} onChange={setConfig} error={err} />
            {secretLabel && (
              <FormField
                label={secretLabel}
                htmlFor="provider-secret"
                className="sm:col-span-2"
                hint={
                  provider?.has_secret
                    ? 'Stored. Leave empty to keep it.'
                    : kind === 'ldap'
                      ? 'Leave empty for an anonymous bind.'
                      : undefined
                }
                error={fieldError(err, 'secret')}
              >
                <div className="flex items-center gap-2">
                  <Input
                    id="provider-secret"
                    type="password"
                    autoComplete="new-password"
                    placeholder={provider?.has_secret && !clearSecret ? 'Unchanged' : ''}
                    value={secret}
                    disabled={clearSecret}
                    onChange={(e) => setSecret(e.target.value)}
                    data-testid="provider-secret"
                  />
                  {provider?.has_secret && (
                    <Button
                      variant={clearSecret ? 'secondary' : 'ghost'}
                      size="sm"
                      onClick={() => {
                        setSecret('');
                        setClearSecret((v) => !v);
                      }}
                    >
                      {clearSecret ? 'Keep stored' : 'Remove'}
                    </Button>
                  )}
                </div>
              </FormField>
            )}
          </CardContent>
        </Card>

        <ErrorAlert error={err} />
      </div>
      <FormFooter status={clearSecret ? `The stored ${secretLabel?.toLowerCase()} is removed on save.` : undefined}>
        <Button variant="outline" onClick={() => void navigate({ to: '/admin/auth-providers' })}>
          Cancel
        </Button>
        <Button type="submit" loading={mutation.isPending} data-testid="save">
          {provider ? 'Save' : 'Create provider'}
        </Button>
      </FormFooter>
    </form>
  );
}

const ENDPOINT_LABELS: Record<keyof AuthProviderEndpoints, string> = {
  login_url: 'Sign-in URL',
  callback_url: 'Redirect (callback) URL',
  acs_url: 'Assertion consumer service URL',
  metadata_url: 'Service provider metadata',
  slo_url: 'Single logout URL',
  backchannel_logout_url: 'Back-channel logout URL',
};

function EndpointsCard({ endpoints }: { endpoints: AuthProviderEndpoints }) {
  const rows = (Object.keys(ENDPOINT_LABELS) as (keyof AuthProviderEndpoints)[]).filter((k) => endpoints[k]);
  if (rows.length === 0) return null;
  return (
    <Card>
      <CardHeader>
        <CardTitle>Endpoints</CardTitle>
        <CardDescription>Register these at the identity provider.</CardDescription>
      </CardHeader>
      <CardContent className="grid gap-3" data-testid="provider-endpoints">
        {rows.map((k) => (
          <div key={k} className="grid gap-1 sm:grid-cols-[14rem_1fr] sm:items-center">
            <span className="text-sm text-muted-foreground">{ENDPOINT_LABELS[k]}</span>
            <CopyField value={endpoints[k] ?? ''} testId={`endpoint-${k}`} />
          </div>
        ))}
      </CardContent>
    </Card>
  );
}
