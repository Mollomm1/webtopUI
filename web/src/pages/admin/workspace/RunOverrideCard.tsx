import { useDockerNetworks } from '@/api/admin';
import type { NetworkChoice } from '@/api/types';
import { ChipInput } from '@/components/ChipInput';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { KeyValueEditor } from '@/components/KeyValueEditor';
import { MultiSelect } from '@/components/MultiSelect';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import type { RunOverrideDraft } from './drafts';

/** Extra `docker run` options of the session containers. */
export function RunOverrideCard({
  value,
  onChange,
}: {
  value: RunOverrideDraft;
  onChange: (v: RunOverrideDraft) => void;
}) {
  const set = <K extends keyof RunOverrideDraft>(k: K, v: RunOverrideDraft[K]) => onChange({ ...value, [k]: v });
  return (
    <Card data-testid="ws-run-override">
      <CardHeader>
        <CardTitle>Container options</CardTitle>
        <CardDescription>Extra settings of each session container. Leave empty for the defaults.</CardDescription>
      </CardHeader>
      <CardContent className="grid gap-4 sm:grid-cols-2">
        <FormField label="Environment variables" className="sm:col-span-2" hint="Templates such as {username} are allowed.">
          <KeyValueEditor
            value={value.env}
            onChange={(v) => set('env', v)}
            keyPlaceholder="NAME"
            valuePlaceholder="value"
            addLabel="Add variable"
            data-testid="ws-env"
          />
        </FormField>
        <FormField label="Hostname" htmlFor="ws-hostname" hint="Empty: the session id.">
          <Input
            id="ws-hostname"
            spellCheck={false}
            autoCapitalize="none"
            className="font-mono text-xs"
            value={value.hostname}
            onChange={(e) => set('hostname', e.target.value)}
          />
        </FormField>
        <FormField label="DNS servers" htmlFor="ws-dns" hint="IP addresses.">
          <ChipInput id="ws-dns" value={value.dns} onChange={(v) => set('dns', v)} placeholder="1.1.1.1" />
        </FormField>
        <FormField label="DNS search domains" htmlFor="ws-dns-search">
          <ChipInput id="ws-dns-search" value={value.dnsSearch} onChange={(v) => set('dnsSearch', v)} placeholder="corp.example" />
        </FormField>
        <FormField label="Extra hosts" htmlFor="ws-extra-hosts" hint="host:ip entries added to /etc/hosts.">
          <ChipInput
            id="ws-extra-hosts"
            value={value.extraHosts}
            onChange={(v) => set('extraHosts', v)}
            placeholder="git.local:10.0.0.5"
          />
        </FormField>
        <FormField label="tmpfs mounts" className="sm:col-span-2" hint="Path in the container → mount options (e.g. size=256m).">
          <KeyValueEditor
            value={value.tmpfs}
            onChange={(v) => set('tmpfs', v)}
            keyPlaceholder="/path"
            valuePlaceholder="size=256m"
            addLabel="Add tmpfs"
            data-testid="ws-tmpfs"
          />
        </FormField>
      </CardContent>
    </Card>
  );
}

/** Docker networks the sessions join, and whether users pick one. */
export function NetworksCard({
  networks,
  onNetworks,
  choice,
  onChoice,
  canList,
}: {
  networks: string[];
  onNetworks: (v: string[]) => void;
  choice: NetworkChoice;
  onChoice: (v: NetworkChoice) => void;
  canList: boolean;
}) {
  const available = useDockerNetworks(canList);
  const known = new Map((available.data ?? []).map((n) => [n.name, n]));
  // Keep selected networks visible even if Docker no longer lists them.
  const names = [...new Set([...(available.data ?? []).map((n) => n.name), ...networks])];
  return (
    <Card data-testid="ws-networks">
      <CardHeader>
        <CardTitle>Networks</CardTitle>
        <CardDescription>
          Docker networks of the session containers. None selected: the default session network.
        </CardDescription>
      </CardHeader>
      <CardContent className="grid gap-4 sm:grid-cols-2">
        <div className="flex flex-col gap-1.5">
          <ErrorAlert error={available.error} />
          <MultiSelect
            options={names.map((n) => {
              const net = known.get(n);
              return {
                value: n,
                label: n,
                description: net ? `${net.driver}${net.internal ? ' · internal (no internet)' : ''}` : 'Not found on the Docker host',
              };
            })}
            value={networks}
            onChange={onNetworks}
            emptyText={available.isPending && canList ? 'Loading…' : 'No networks available.'}
            data-testid="ws-network-list"
          />
        </div>
        <FormField
          label="Network selection"
          htmlFor="ws-network-choice"
          hint={
            choice === 'user'
              ? 'Users pick one of the selected networks when they launch.'
              : 'Sessions join every selected network.'
          }
        >
          <Select
            id="ws-network-choice"
            value={choice}
            onChange={(e) => onChoice(e.target.value as NetworkChoice)}
            data-testid="ws-network-choice"
          >
            <option value="all">Join all selected networks</option>
            <option value="user">User picks one at launch</option>
          </Select>
        </FormField>
      </CardContent>
    </Card>
  );
}
