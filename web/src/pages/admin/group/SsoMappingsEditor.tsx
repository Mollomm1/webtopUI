import { Plus, Trash2 } from 'lucide-react';
import { useAuthProviders } from '@/api/adminAccess';
import type { SsoMapping } from '@/api/types';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { useCan } from '@/lib/auth';

const VALUE_HINT: Record<string, string> = {
  oidc: 'Value of the groups claim',
  saml: 'Value of the groups attribute',
  ldap: 'Group DN, e.g. cn=devs,ou=groups,dc=example,dc=org',
};

/** Rows of (sign-in provider, IdP group value): SSO users with a matching value join the group at login. */
export function SsoMappingsCard({
  value,
  onChange,
}: {
  value: SsoMapping[];
  onChange: (value: SsoMapping[]) => void;
}) {
  // Listing providers needs auth.manage; without it the provider is typed as an ID.
  const canList = useCan()('auth.manage');
  const providers = useAuthProviders(canList);
  const list = providers.data ?? [];
  const kindOf = (id: string) => list.find((p) => p.id === id)?.kind ?? '';

  const set = (i: number, patch: Partial<SsoMapping>) =>
    onChange(value.map((m, j) => (j === i ? { ...m, ...patch } : m)));

  return (
    <Card>
      <CardHeader>
        <CardTitle>Identity provider groups</CardTitle>
        <CardDescription>
          Users signing in through a provider join this group when they belong to one of these provider groups,
          and leave it when they no longer do.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-2" data-testid="group-sso-mappings">
        {value.length === 0 && <p className="text-sm text-muted-foreground">No provider groups mapped.</p>}
        {value.map((m, i) => (
          <div key={i} className="flex flex-col gap-2 sm:flex-row sm:items-center" data-testid="sso-mapping-row">
            {canList ? (
              <Select
                aria-label="Sign-in provider"
                className="sm:w-56"
                value={m.provider_id}
                required
                onChange={(e) => set(i, { provider_id: e.target.value })}
                data-testid="sso-mapping-provider"
              >
                <option value="" disabled>
                  {providers.isPending ? 'Loading…' : 'Choose a provider'}
                </option>
                {list.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name} ({p.kind.toUpperCase()})
                  </option>
                ))}
                {m.provider_id && !list.some((p) => p.id === m.provider_id) && (
                  <option value={m.provider_id}>{m.provider_id}</option>
                )}
              </Select>
            ) : (
              <Input
                aria-label="Sign-in provider ID"
                className="font-mono sm:w-56"
                placeholder="Provider ID"
                required
                value={m.provider_id}
                onChange={(e) => set(i, { provider_id: e.target.value })}
                data-testid="sso-mapping-provider"
              />
            )}
            <Input
              aria-label="Provider group"
              className="min-w-0 flex-1 font-mono"
              required
              placeholder={VALUE_HINT[kindOf(m.provider_id)] ?? 'Provider group value'}
              value={m.value}
              onChange={(e) => set(i, { value: e.target.value })}
              data-testid="sso-mapping-value"
            />
            <Button
              size="icon-sm"
              variant="ghost"
              aria-label="Remove mapping"
              title="Remove"
              onClick={() => onChange(value.filter((_, j) => j !== i))}
            >
              <Trash2 />
            </Button>
          </div>
        ))}
        <div>
          <Button
            size="sm"
            variant="outline"
            onClick={() => onChange([...value, { provider_id: list.length === 1 ? list[0].id : '', value: '' }])}
            data-testid="sso-mapping-add"
          >
            <Plus aria-hidden />
            Add provider group
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}
