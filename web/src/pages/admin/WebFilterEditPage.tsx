import { Link, useNavigate, useParams } from '@tanstack/react-router';
import { AlertTriangle, Download, FlaskConical } from 'lucide-react';
import { useState, type FormEvent, type KeyboardEvent, type ReactNode } from 'react';
import { fieldError } from '@/api/errors';
import {
  EGRESS_CA_URL,
  useCreateWebFilter,
  useTestWebFilter,
  useUpdateWebFilter,
  useWebCategories,
  useWebFilter,
} from '@/api/network';
import type { WebFilterAction, WebFilterDecision, WebFilterPolicy, WebFilterPolicyInput } from '@/api/types';
import { BackLink } from '@/components/BackLink';
import { ChipInput } from '@/components/ChipInput';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { FormFooter } from '@/components/FormFooter';
import { MultiSelect, type MultiSelectOption } from '@/components/MultiSelect';
import { PageHeader } from '@/components/PageHeader';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { usePageTitle } from '@/lib/branding';
import { toast } from '@/lib/toast';
import { joinLines, parseLines, plural } from './network/helpers';
import { useNetworkAccess } from './network/NetworkHeader';

export function WebFilterEditPage() {
  const { filterId } = useParams({ strict: false }) as { filterId?: string };
  const filter = useWebFilter(filterId);

  if (filterId && !filter.data) {
    return (
      <div>
        <BackLink to="/admin/network/web-filters">Web filters</BackLink>
        {filter.error ? <ErrorAlert error={filter.error} onRetry={() => void filter.refetch()} /> : <FullPageSpinner />}
      </div>
    );
  }
  return <WebFilterForm key={filterId ?? 'new'} filter={filter.data} />;
}

const DOMAIN_HINT = (
  <>
    One per line. <code>example.com</code> also matches its subdomains (<code>www.example.com</code>). A rule with a
    path (<code>example.com/docs</code>) needs HTTPS inspection for HTTPS sites.
  </>
);

function DomainList({
  id,
  label,
  hint,
  value,
  onChange,
  error,
  placeholder,
}: {
  id: string;
  label: string;
  hint: ReactNode;
  value: string;
  onChange: (v: string) => void;
  error?: string;
  placeholder?: string;
}) {
  const count = parseLines(value).length;
  return (
    <FormField
      label={
        <>
          {label}
          <span className="font-normal text-muted-foreground">({count.toLocaleString()})</span>
        </>
      }
      htmlFor={id}
      hint={hint}
      error={error}
    >
      <Textarea
        id={id}
        rows={6}
        spellCheck={false}
        autoCapitalize="none"
        className="font-mono text-xs"
        placeholder={placeholder}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        data-testid={id}
      />
    </FormField>
  );
}

function WebFilterForm({ filter }: { filter?: WebFilterPolicy }) {
  const navigate = useNavigate();
  const { canManage } = useNetworkAccess();
  const categories = useWebCategories();
  const create = useCreateWebFilter();
  const update = useUpdateWebFilter();
  const mutation = filter ? update : create;
  usePageTitle(filter ? `Web filter ${filter.name}` : 'New web filter');

  const [name, setName] = useState(filter?.name ?? '');
  const [description, setDescription] = useState(filter?.description ?? '');
  const [defaultAction, setDefaultAction] = useState<WebFilterAction>(filter?.default_action ?? 'allow');
  const [allowText, setAllowText] = useState(joinLines(filter?.allow_domains));
  const [denyText, setDenyText] = useState(joinLines(filter?.deny_domains));
  const [blocked, setBlocked] = useState<string[]>(filter?.categories ?? []);
  const [safeSearch, setSafeSearch] = useState(filter?.safe_search ?? false);
  const [inspectTls, setInspectTls] = useState(filter?.inspect_tls ?? false);
  const [bypassText, setBypassText] = useState(joinLines(filter?.tls_bypass_domains));
  const [networks, setNetworks] = useState<string[]>(filter?.allowed_networks ?? []);
  const [logAllowed, setLogAllowed] = useState(filter?.log_allowed ?? false);
  const [blockMessage, setBlockMessage] = useState(filter?.block_message ?? '');

  const allow = parseLines(allowText);
  const deny = parseLines(denyText);
  const pathRules = [...allow, ...deny].filter((d) => d.replace(/^[a-z]+:\/\//i, '').includes('/'));

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: WebFilterPolicyInput = {
      name: name.trim(),
      description: description.trim(),
      default_action: defaultAction,
      allow_domains: allow,
      deny_domains: deny,
      categories: blocked,
      safe_search: safeSearch,
      inspect_tls: inspectTls,
      tls_bypass_domains: parseLines(bypassText),
      allowed_networks: networks,
      log_allowed: logAllowed,
      block_message: blockMessage.trim(),
    };
    if (filter) {
      update.mutate({ id: filter.id, body }, { onSuccess: (f) => toast.success(`Web filter ${f.name} saved.`) });
    } else {
      create.mutate(body, {
        onSuccess: (f) => {
          toast.success(`Web filter ${f.name} created. Select it in the Web filter setting to apply it.`);
          void navigate({ to: '/admin/network/web-filters/$filterId', params: { filterId: f.id } });
        },
      });
    }
  };

  const known = categories.data?.categories ?? [];
  const categoryOptions: MultiSelectOption[] = [...known]
    .sort((a, b) => (a.label || a.name).localeCompare(b.label || b.name))
    .map((c) => ({
      value: c.name,
      label: c.label && c.label !== c.name ? `${c.label} (${c.name})` : c.name,
      description: `${plural(c.domain_count, 'domain')}${c.source === 'custom' ? ' · custom' : ''}`,
    }));
  for (const missing of blocked.filter((b) => !known.some((c) => c.name === b))) {
    categoryOptions.push({ value: missing, label: missing, description: 'Not found: deleted or not imported yet' });
  }

  const err = mutation.error;
  return (
    <form onSubmit={onSubmit}>
      <BackLink to="/admin/network/web-filters">Web filters</BackLink>
      <PageHeader
        title={filter ? filter.name : 'New web filter'}
        description={
          canManage
            ? 'Changes reach running sessions within seconds (proxy and DNS). Browser policies apply to sessions launched afterwards.'
            : 'Read-only: you do not have the network.manage permission.'
        }
      />
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-6">
        <Card>
          <CardHeader>
            <CardTitle>General</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <FormField label="Name" htmlFor="wf-name" error={fieldError(err, 'name')}>
              <Input id="wf-name" required value={name} onChange={(e) => setName(e.target.value)} data-testid="wf-name" />
            </FormField>
            <FormField
              label="Default action"
              htmlFor="wf-default"
              hint={
                defaultAction === 'deny'
                  ? 'Only the allowed domains open; everything else is blocked.'
                  : 'Everything opens except denied domains and blocked categories.'
              }
              error={fieldError(err, 'default_action')}
            >
              <Select
                id="wf-default"
                value={defaultAction}
                onChange={(e) => setDefaultAction(e.target.value as WebFilterAction)}
                data-testid="wf-default-action"
              >
                <option value="allow">Allow sites that are not blocked</option>
                <option value="deny">Block sites that are not allowed (deny by default)</option>
              </Select>
            </FormField>
            <FormField label="Description" htmlFor="wf-description" className="sm:col-span-2">
              <Input
                id="wf-description"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                data-testid="wf-description"
              />
            </FormField>
          </CardContent>
        </Card>

        {filter && canManage && <TestUrlCard filterId={filter.id} />}

        <Card>
          <CardHeader>
            <CardTitle>Domains</CardTitle>
            <CardDescription>Allow rules win over deny rules and categories.</CardDescription>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <DomainList
              id="wf-allow"
              label="Always allow"
              hint={DOMAIN_HINT}
              value={allowText}
              onChange={setAllowText}
              error={fieldError(err, 'allow_domains')}
              placeholder={'intranet.example.com\nwikipedia.org'}
            />
            <DomainList
              id="wf-deny"
              label="Always block"
              hint={DOMAIN_HINT}
              value={denyText}
              onChange={setDenyText}
              error={fieldError(err, 'deny_domains')}
              placeholder={'facebook.com\nexample.com/downloads'}
            />
            {pathRules.length > 0 && !inspectTls && (
              <p className="flex items-start gap-1 text-xs text-warning sm:col-span-2" data-testid="wf-path-warning">
                <AlertTriangle className="mt-0.5 size-3 shrink-0" aria-hidden />
                {plural(pathRules.length, 'rule has', 'rules have')} a path ({pathRules.slice(0, 3).join(', ')}
                {pathRules.length > 3 ? ', …' : ''}). Without HTTPS inspection they only apply to plain HTTP; HTTPS
                requests are matched on the domain alone.
              </p>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Blocked categories</CardTitle>
            <CardDescription>
              Sites listed in these categories are blocked unless allowed above.{' '}
              <Link to="/admin/network/categories" className="text-primary hover:underline">
                Manage categories
              </Link>
            </CardDescription>
          </CardHeader>
          <CardContent>
            <ErrorAlert error={categories.error} className="mb-3" />
            <MultiSelect
              options={categoryOptions}
              value={blocked}
              onChange={setBlocked}
              disabled={!canManage}
              emptyText={
                categories.isPending
                  ? 'Loading…'
                  : 'No categories yet. Import a category list or create a category under Categories.'
              }
              data-testid="wf-categories"
            />
            {fieldError(err, 'categories') && (
              <p className="mt-1 text-xs text-destructive">{fieldError(err, 'categories')}</p>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Options</CardTitle>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <SwitchField
              label="Safe search"
              description="Force SafeSearch on Google, Bing and DuckDuckGo and restricted mode on YouTube."
            >
              <Switch checked={safeSearch} onCheckedChange={setSafeSearch} data-testid="wf-safe-search" />
            </SwitchField>
            <SwitchField
              label="HTTPS inspection"
              description="Decrypt HTTPS with the webtopUI inspection CA, so path rules and the block page work for HTTPS sites. Sessions trust the CA automatically."
            >
              <Switch checked={inspectTls} onCheckedChange={setInspectTls} data-testid="wf-inspect-tls" />
            </SwitchField>
            {inspectTls && (
              <Alert variant="warning" data-testid="wf-inspect-warning">
                <AlertTitle>The proxy can read everything sent over HTTPS</AlertTitle>
                <AlertDescription>
                  <p>
                    With inspection on, the filtering proxy decrypts the session&apos;s web traffic, including passwords
                    and personal data. Tell users, check your legal and works-council obligations, and list banking,
                    health and certificate-pinned services below so they are never decrypted.
                  </p>
                  <a
                    href={EGRESS_CA_URL}
                    download="webtopui-inspection-ca.crt"
                    className="mt-1 inline-flex items-center gap-1 text-primary hover:underline"
                    data-testid="wf-ca-download"
                  >
                    <Download className="size-3.5" aria-hidden />
                    Download the inspection CA certificate
                  </a>
                </AlertDescription>
              </Alert>
            )}
            <DomainList
              id="wf-tls-bypass"
              label="Never decrypt"
              hint="Domains (and their subdomains) whose HTTPS is passed through untouched, e.g. banks and apps that pin certificates. Only used with HTTPS inspection."
              value={bypassText}
              onChange={setBypassText}
              error={fieldError(err, 'tls_bypass_domains')}
              placeholder={'mybank.example\nupdate.example.com'}
            />
            <FormField
              label="Allowed private networks"
              htmlFor="wf-networks"
              hint="Private address ranges (CIDR) sessions may reach through the proxy, in addition to WEBTOPUI_EGRESS_ALLOWED_NETWORKS. Other private addresses are blocked."
              error={fieldError(err, 'allowed_networks')}
            >
              <ChipInput id="wf-networks" value={networks} onChange={setNetworks} placeholder="10.20.0.0/16" />
            </FormField>
            <SwitchField
              label="Log allowed requests"
              description="Record allowed requests as session events too. Blocked requests are always logged."
            >
              <Switch checked={logAllowed} onCheckedChange={setLogAllowed} data-testid="wf-log-allowed" />
            </SwitchField>
            <FormField
              label="Block message"
              htmlFor="wf-block-message"
              hint="Shown on the block page, e.g. who to contact for an exception."
              error={fieldError(err, 'block_message')}
            >
              <Textarea
                id="wf-block-message"
                rows={2}
                maxLength={1000}
                value={blockMessage}
                onChange={(e) => setBlockMessage(e.target.value)}
                data-testid="wf-block-message"
              />
            </FormField>
          </CardContent>
        </Card>

        <ErrorAlert error={err} />
      </fieldset>
      {canManage && (
        <FormFooter>
          <Button variant="outline" onClick={() => void navigate({ to: '/admin/network/web-filters' })}>
            Cancel
          </Button>
          <Button type="submit" loading={mutation.isPending} data-testid="save">
            {filter ? 'Save' : 'Create web filter'}
          </Button>
        </FormFooter>
      )}
    </form>
  );
}

const REASONS: Record<WebFilterDecision['reason'], string> = {
  allow_list: 'Matches an allow rule',
  deny_list: 'Matches a deny rule',
  category: 'Listed in a blocked category',
  default: 'No rule matches: the default action applies',
};

/** "Test a URL" against the saved policy. Lives inside the page form, so Enter must not submit it. */
function TestUrlCard({ filterId }: { filterId: string }) {
  const test = useTestWebFilter();
  const [url, setUrl] = useState('');
  const run = () => {
    if (url.trim()) test.mutate({ id: filterId, url: url.trim() });
  };
  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      run();
    }
  };
  const d = test.data;
  return (
    <Card data-testid="wf-test">
      <CardHeader>
        <CardTitle>Test a URL</CardTitle>
        <CardDescription>What the saved policy decides for a URL or domain. Save your changes first.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <div className="flex gap-2">
          <Input
            aria-label="URL or domain to test"
            placeholder="https://www.example.com/page or example.com"
            spellCheck={false}
            autoCapitalize="none"
            className="font-mono text-xs"
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            onKeyDown={onKeyDown}
            data-testid="wf-test-url"
          />
          <Button
            variant="outline"
            onClick={run}
            loading={test.isPending}
            disabled={!url.trim()}
            data-testid="wf-test-run"
          >
            {!test.isPending && <FlaskConical aria-hidden />}
            Test
          </Button>
        </div>
        <ErrorAlert error={test.error} />
        {d && !test.isPending && (
          <div
            className="flex flex-col gap-1.5 rounded-lg border px-3 py-2.5 text-sm"
            data-testid="wf-test-result"
            data-action={d.action}
          >
            <div className="flex flex-wrap items-center gap-2">
              {d.action === 'allow' ? (
                <Badge variant="success">Allowed</Badge>
              ) : (
                <Badge variant="destructive">Blocked</Badge>
              )}
              <code className="text-xs">{d.host}</code>
            </div>
            <p className="text-muted-foreground">
              {REASONS[d.reason] ?? d.reason}
              {d.rule && (
                <>
                  : <code className="text-xs text-foreground">{d.rule}</code>
                </>
              )}
            </p>
            {d.categories.length > 0 && (
              <div className="flex flex-wrap items-center gap-1 text-xs text-muted-foreground">
                Listed in
                {d.categories.map((c) => (
                  <Badge key={c} variant="secondary">
                    {c}
                  </Badge>
                ))}
              </div>
            )}
            {d.safe_search_host && (
              <p className="text-xs text-muted-foreground">
                SafeSearch is forced: requests go to <code>{d.safe_search_host}</code>.
              </p>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
