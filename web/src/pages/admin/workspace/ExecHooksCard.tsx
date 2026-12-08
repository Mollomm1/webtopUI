import { fieldError } from '@/api/errors';
import { FormField } from '@/components/FormField';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { HOOK_KEYS, type HookDraft, type HookDrafts, type HookKey } from './drafts';

const HOOK_INFO: Record<HookKey, { label: string; description: string }> = {
  first_launch: { label: 'First launch', description: 'Once, after the container starts for the first time.' },
  assign: { label: 'Assign', description: 'Each time a user connects to the session.' },
  go: { label: 'Go', description: 'When the session becomes ready, and after it is resumed or started again.' },
};

export function ExecHooksCard({
  value,
  onChange,
  error,
}: {
  value: HookDrafts;
  onChange: (v: HookDrafts) => void;
  error?: unknown;
}) {
  const set = (k: HookKey, patch: Partial<HookDraft>) => onChange({ ...value, [k]: { ...value[k], ...patch } });
  return (
    <Card data-testid="ws-exec-hooks">
      <CardHeader>
        <CardTitle>Exec hooks</CardTitle>
        <CardDescription>
          Shell commands run inside the session container (with <code>sh -c</code>). Their output goes to the session
          event log.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {HOOK_KEYS.map((k) => {
          const h = value[k];
          const info = HOOK_INFO[k];
          return (
            <div key={k} className="flex flex-col gap-3 rounded-lg border p-3" data-testid={`ws-hook-${k}`}>
              <div className="flex items-start justify-between gap-4">
                <div className="flex flex-col gap-0.5">
                  <span className="text-sm font-medium">{info.label}</span>
                  <span className="text-xs text-muted-foreground">{info.description}</span>
                </div>
                <Switch
                  checked={h.enabled}
                  onCheckedChange={(on) => set(k, { enabled: on })}
                  aria-label={`${info.label} hook`}
                  data-testid={`ws-hook-${k}-enabled`}
                />
              </div>
              {h.enabled && (
                <div className="grid gap-3 sm:grid-cols-[1fr_9rem_8rem]">
                  <FormField
                    label="Command"
                    htmlFor={`hook-${k}-command`}
                    className="sm:row-span-2"
                    error={fieldError(error, `exec_hooks.${k}.command`)}
                  >
                    <Textarea
                      id={`hook-${k}-command`}
                      rows={3}
                      spellCheck={false}
                      className="font-mono text-xs"
                      placeholder="echo hello > /config/hello.txt"
                      value={h.command}
                      onChange={(e) => set(k, { command: e.target.value })}
                    />
                  </FormField>
                  <FormField label="Run as" htmlFor={`hook-${k}-user`}>
                    <Select
                      id={`hook-${k}-user`}
                      value={h.user}
                      onChange={(e) => set(k, { user: e.target.value as HookDraft['user'] })}
                    >
                      <option value="user">Session user</option>
                      <option value="root">root</option>
                    </Select>
                  </FormField>
                  <FormField label="Timeout (s)" htmlFor={`hook-${k}-timeout`} hint="1–600">
                    <Input
                      id={`hook-${k}-timeout`}
                      type="number"
                      min={1}
                      max={600}
                      step={1}
                      className="tabular-nums"
                      value={h.timeout}
                      onChange={(e) => set(k, { timeout: e.target.value })}
                    />
                  </FormField>
                </div>
              )}
            </div>
          );
        })}
      </CardContent>
    </Card>
  );
}
