import { useState, type FormEvent } from 'react';
import { useGroups, useUsers, useWorkspaces } from '@/api/admin';
import { useCreateMapping, useUpdateMapping } from '@/api/adminPlatform';
import { fieldError } from '@/api/errors';
import type { Mapping, MappingFile, MappingInput, MappingKind, MappingScope, MappingVolume } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { Button } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { useCan } from '@/lib/auth';
import { toast } from '@/lib/toast';

export const SCOPE_LABELS: Record<MappingScope, string> = {
  system: 'Every session',
  group: 'Group',
  workspace: 'Workspace',
  user: 'User',
};

export const TEMPLATE_HELP = '{username} {user_id} {email} {workspace_id} {session_id} {attr:NAME}';

const EMPTY_VOLUME: MappingVolume = { source_type: 'volume', source: '', target: '', read_only: false };
const EMPTY_FILE: MappingFile = { target: '', content: '', mode: '0644', owner: 'user' };

/** Options for the scope target select. Without the view permission the id is typed. */
export function useScopeTargets() {
  const can = useCan();
  const groups = useGroups(can('groups.view'));
  const workspaces = useWorkspaces({ enabled: can('workspaces.view') });
  const users = useUsers(can('users.view'));
  return {
    group: groups.data?.map((g) => ({ id: g.id, name: g.name })),
    workspace: workspaces.data?.map((w) => ({ id: w.id, name: w.name })),
    user: users.data?.map((u) => ({ id: u.id, name: u.username })),
  } as Record<Exclude<MappingScope, 'system'>, { id: string; name: string }[] | undefined>;
}

export function MappingDialog({
  open,
  mapping,
  onClose,
}: {
  open: boolean;
  mapping: Mapping | null;
  onClose: () => void;
}) {
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()} className="max-w-2xl">
      {open && <MappingForm mapping={mapping} onClose={onClose} />}
    </Dialog>
  );
}

function MappingForm({ mapping, onClose }: { mapping: Mapping | null; onClose: () => void }) {
  const create = useCreateMapping();
  const update = useUpdateMapping();
  const mutation = mapping ? update : create;
  const targets = useScopeTargets();

  const [name, setName] = useState(mapping?.name ?? '');
  const [scope, setScope] = useState<MappingScope>(mapping?.scope ?? 'system');
  const [scopeId, setScopeId] = useState(mapping?.scope_id ?? '');
  const [kind, setKind] = useState<MappingKind>(mapping?.kind ?? 'volume');
  const [enabled, setEnabled] = useState(mapping?.enabled ?? true);
  const [volume, setVolume] = useState<MappingVolume>(mapping?.volume ?? EMPTY_VOLUME);
  const [file, setFile] = useState<MappingFile>(mapping?.file ?? EMPTY_FILE);

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: MappingInput = {
      name: name.trim(),
      scope,
      scope_id: scope === 'system' ? null : scopeId.trim(),
      kind,
      enabled,
      volume: kind === 'volume' ? { ...volume, source: volume.source.trim(), target: volume.target.trim() } : null,
      file: kind === 'file' ? { ...file, target: file.target.trim(), mode: file.mode.trim() } : null,
    };
    const done = {
      onSuccess: () => {
        toast.success(`Mapping ${body.name} saved.`);
        onClose();
      },
    };
    if (mapping) update.mutate({ id: mapping.id, body }, done);
    else create.mutate(body, done);
  };

  const err = mutation.error;
  const options = scope === 'system' ? undefined : targets[scope];

  return (
    <form onSubmit={onSubmit}>
      <DialogHeader>
        <DialogTitle>{mapping ? `Edit ${mapping.name}` : 'New mapping'}</DialogTitle>
        <DialogDescription>
          Adds a volume or a file to new sessions. Paths and content can use <code className="text-xs">{TEMPLATE_HELP}</code>.
        </DialogDescription>
      </DialogHeader>
      <div className="grid gap-4 py-4 sm:grid-cols-2">
        <FormField label="Name" htmlFor="map-name" error={fieldError(err, 'name')}>
          <Input id="map-name" required autoFocus value={name} onChange={(e) => setName(e.target.value)} data-testid="mapping-name" />
        </FormField>
        <FormField label="Type" htmlFor="map-kind" error={fieldError(err, 'kind')}>
          <Select id="map-kind" value={kind} onChange={(e) => setKind(e.target.value as MappingKind)} data-testid="mapping-kind">
            <option value="volume">Volume or folder</option>
            <option value="file">File</option>
          </Select>
        </FormField>
        <FormField label="Applies to" htmlFor="map-scope" error={fieldError(err, 'scope')}>
          <Select
            id="map-scope"
            value={scope}
            onChange={(e) => {
              setScope(e.target.value as MappingScope);
              setScopeId('');
            }}
            data-testid="mapping-scope"
          >
            {(Object.keys(SCOPE_LABELS) as MappingScope[]).map((s) => (
              <option key={s} value={s}>
                {SCOPE_LABELS[s]}
              </option>
            ))}
          </Select>
        </FormField>
        {scope !== 'system' && (
          <FormField label={SCOPE_LABELS[scope]} htmlFor="map-scope-id" error={fieldError(err, 'scope_id')}>
            {options ? (
              <Select id="map-scope-id" required value={scopeId} onChange={(e) => setScopeId(e.target.value)} data-testid="mapping-scope-id">
                <option value="" disabled>
                  Choose…
                </option>
                {options.map((o) => (
                  <option key={o.id} value={o.id}>
                    {o.name}
                  </option>
                ))}
              </Select>
            ) : (
              <Input
                id="map-scope-id"
                required
                className="font-mono"
                placeholder="ID"
                value={scopeId}
                onChange={(e) => setScopeId(e.target.value)}
                data-testid="mapping-scope-id"
              />
            )}
          </FormField>
        )}

        {kind === 'volume' ? (
          <VolumeFields value={volume} onChange={setVolume} err={err} />
        ) : (
          <FileFields value={file} onChange={setFile} err={err} />
        )}

        <div className="sm:col-span-2">
          <SwitchField label="Enabled" description="Disabled mappings are kept but not applied.">
            <Switch checked={enabled} onCheckedChange={setEnabled} data-testid="mapping-enabled" />
          </SwitchField>
        </div>
        <ErrorAlert error={err} className="sm:col-span-2" />
      </div>
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" loading={mutation.isPending} data-testid="mapping-save">
          {mapping ? 'Save' : 'Create mapping'}
        </Button>
      </DialogFooter>
    </form>
  );
}

function VolumeFields({
  value,
  onChange,
  err,
}: {
  value: MappingVolume;
  onChange: (v: MappingVolume) => void;
  err: unknown;
}) {
  const set = (patch: Partial<MappingVolume>) => onChange({ ...value, ...patch });
  const bind = value.source_type === 'bind';
  return (
    <>
      <FormField label="Source type" htmlFor="map-source-type">
        <Select
          id="map-source-type"
          value={value.source_type}
          onChange={(e) => set({ source_type: e.target.value as MappingVolume['source_type'] })}
          data-testid="mapping-source-type"
        >
          <option value="volume">Docker volume</option>
          <option value="bind">Host folder (bind mount)</option>
        </Select>
      </FormField>
      <FormField
        label={bind ? 'Host path' : 'Volume name'}
        htmlFor="map-source"
        error={fieldError(err, 'volume.source')}
      >
        <Input
          id="map-source"
          required
          className="font-mono"
          placeholder={bind ? '/srv/shares/{username}' : 'home-{username}'}
          value={value.source}
          onChange={(e) => set({ source: e.target.value })}
          data-testid="mapping-source"
        />
      </FormField>
      <FormField label="Path in the session" htmlFor="map-target" error={fieldError(err, 'volume.target')}>
        <Input
          id="map-target"
          required
          className="font-mono"
          placeholder="/config/Shared"
          value={value.target}
          onChange={(e) => set({ target: e.target.value })}
          data-testid="mapping-target"
        />
      </FormField>
      <div className="self-end">
        <SwitchField label="Read-only">
          <Switch checked={value.read_only} onCheckedChange={(v) => set({ read_only: v })} data-testid="mapping-read-only" />
        </SwitchField>
      </div>
    </>
  );
}

function FileFields({ value, onChange, err }: { value: MappingFile; onChange: (v: MappingFile) => void; err: unknown }) {
  const set = (patch: Partial<MappingFile>) => onChange({ ...value, ...patch });
  return (
    <>
      <FormField label="Path in the session" htmlFor="map-file-target" className="sm:col-span-2" error={fieldError(err, 'file.target')}>
        <Input
          id="map-file-target"
          required
          className="font-mono"
          placeholder="/config/.config/app/settings.ini"
          value={value.target}
          onChange={(e) => set({ target: e.target.value })}
          data-testid="mapping-file-target"
        />
      </FormField>
      <FormField label="Content" htmlFor="map-file-content" className="sm:col-span-2" error={fieldError(err, 'file.content')}>
        <Textarea
          id="map-file-content"
          rows={6}
          spellCheck={false}
          className="font-mono text-xs"
          value={value.content}
          onChange={(e) => set({ content: e.target.value })}
          data-testid="mapping-file-content"
        />
      </FormField>
      <FormField label="Permissions" htmlFor="map-file-mode" hint="Octal, e.g. 0644" error={fieldError(err, 'file.mode')}>
        <Input
          id="map-file-mode"
          required
          pattern="0?[0-7]{3}"
          className="font-mono"
          value={value.mode}
          onChange={(e) => set({ mode: e.target.value })}
          data-testid="mapping-file-mode"
        />
      </FormField>
      <FormField label="Owner" htmlFor="map-file-owner">
        <Select
          id="map-file-owner"
          value={value.owner}
          onChange={(e) => set({ owner: e.target.value as MappingFile['owner'] })}
          data-testid="mapping-file-owner"
        >
          <option value="user">Session user</option>
          <option value="root">root</option>
        </Select>
      </FormField>
    </>
  );
}
