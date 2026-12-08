import { useNavigate, useParams } from '@tanstack/react-router';
import { AlertTriangle } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import {
  useCreateWorkspace,
  useGroups,
  usePolicyDefinitions,
  useSystemSettings,
  useUpdateWorkspace,
  useWorkspace,
  useWorkspaces,
} from '@/api/admin';
import { fieldError } from '@/api/errors';
import type { CompatWarning, GPUKind, ImageFamily, PolicyValues, Workspace, WorkspaceInput } from '@/api/types';
import { BackLink } from '@/components/BackLink';
import { ChipInput } from '@/components/ChipInput';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { FormFooter } from '@/components/FormFooter';
import { ImageStatusCell } from '@/components/ImageStatusCell';
import { MultiSelect } from '@/components/MultiSelect';
import { PageHeader } from '@/components/PageHeader';
import { PolicyEditor } from '@/components/PolicyEditor';
import { WorkspaceThumb } from '@/components/WorkspaceThumb';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { GPU_OPTIONS, GRAPHICS_WARNING_LABELS, gpuOption } from '@/lib/graphics';
import { toast } from '@/lib/toast';
import { collectCategories } from '@/lib/utils';

export function WorkspaceEditPage() {
  const { workspaceId } = useParams({ strict: false }) as { workspaceId?: string };
  const workspace = useWorkspace(workspaceId);

  if (workspaceId && !workspace.data) {
    return (
      <div>
        <BackLink to="/admin/workspaces">Workspaces</BackLink>
        {workspace.error ? (
          <ErrorAlert error={workspace.error} onRetry={() => void workspace.refetch()} />
        ) : (
          <FullPageSpinner />
        )}
      </div>
    );
  }
  return <WorkspaceForm key={workspaceId ?? 'new'} workspace={workspace.data} />;
}

function CompatWarnings({ workspace }: { workspace: Workspace }) {
  const defs = usePolicyDefinitions();
  if (!workspace.compat_warnings.length) return null;
  const label = (key: string) =>
    key === '*' ? 'Image' : (GRAPHICS_WARNING_LABELS[key] ?? defs.data?.find((d) => d.key === key)?.label ?? key);
  return (
    <div className="mb-6 flex flex-col gap-2" data-testid="compat-warnings">
      {workspace.compat_warnings.map((w) => (
        <Alert key={`${w.key}:${w.message}`} variant="warning">
          <AlertTitle>{label(w.key)}</AlertTitle>
          <AlertDescription>{w.message}</AlertDescription>
        </Alert>
      ))}
    </div>
  );
}

const NUMBER_FIELDS = [
  { key: 'cpu_cores', label: 'CPU cores', hint: '0 = unlimited', min: 0, max: 256, step: 0.25 },
  { key: 'memory_mb', label: 'Memory (MB)', hint: '0 = unlimited', min: 0, step: 1 },
  { key: 'shm_mb', label: 'Shared memory (MB)', hint: 'At least 64', min: 64, step: 1 },
  { key: 'pids_limit', label: 'Process limit', hint: '0 = unlimited', min: 0, step: 1 },
] as const;

type NumberKey = (typeof NUMBER_FIELDS)[number]['key'];

function WorkspaceForm({ workspace }: { workspace?: Workspace }) {
  const navigate = useNavigate();
  const groups = useGroups();
  const allWorkspaces = useWorkspaces();
  const system = useSystemSettings();
  const create = useCreateWorkspace();
  const update = useUpdateWorkspace();
  const mutation = workspace ? update : create;

  const [name, setName] = useState(workspace?.name ?? '');
  const [description, setDescription] = useState(workspace?.description ?? '');
  const [image, setImage] = useState(workspace?.image ?? '');
  const [family, setFamily] = useState<ImageFamily>(workspace?.family ?? 'custom');
  const [categories, setCategories] = useState<string[]>(workspace?.categories ?? []);
  const [thumbnailUrl, setThumbnailUrl] = useState(workspace?.thumbnail_url ?? '');
  const [numbers, setNumbers] = useState<Record<NumberKey, string>>({
    cpu_cores: String(workspace?.cpu_cores ?? 2),
    memory_mb: String(workspace?.memory_mb ?? 4096),
    shm_mb: String(workspace?.shm_mb ?? 1024),
    pids_limit: String(workspace?.pids_limit ?? 0),
  });
  const [persistentProfile, setPersistentProfile] = useState(workspace?.persistent_profile ?? false);
  const [gpu, setGpu] = useState<GPUKind>(workspace?.gpu ?? 'none');
  const [gpuDevice, setGpuDevice] = useState(workspace?.gpu_device ?? '');
  const [forceWayland, setForceWayland] = useState(workspace?.force_wayland ?? false);
  const [enabled, setEnabled] = useState(workspace?.enabled ?? true);
  // null = untouched; a new workspace then defaults to the system ("All Users") group.
  const [groupIds, setGroupIds] = useState<string[] | null>(workspace ? workspace.group_ids : null);
  const [settings, setSettings] = useState<PolicyValues>(workspace?.settings ?? {});

  const defaultGroupIds = (groups.data ?? []).filter((g) => g.is_system).map((g) => g.id);
  const effectiveGroupIds = groupIds ?? defaultGroupIds;

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: WorkspaceInput = {
      name: name.trim(),
      description: description.trim(),
      family,
      categories,
      thumbnail_url: thumbnailUrl.trim(),
      cpu_cores: Number(numbers.cpu_cores),
      memory_mb: Number(numbers.memory_mb),
      shm_mb: Number(numbers.shm_mb),
      pids_limit: Number(numbers.pids_limit),
      persistent_profile: persistentProfile,
      gpu,
      gpu_device: gpu === 'none' ? '' : gpuDevice.trim(),
      force_wayland: forceWayland,
      enabled,
      group_ids: effectiveGroupIds,
      settings,
    };
    // Changing the image re-pulls it: only send it when it changed.
    if (!workspace || image.trim() !== workspace.image) body.image = image.trim();

    if (workspace) {
      update.mutate(
        { id: workspace.id, body },
        {
          onSuccess: (w) =>
            toast.success(body.image ? `Saved. Pulling ${w.image}…` : `Workspace ${w.name} saved.`),
        },
      );
    } else {
      create.mutate(body, {
        onSuccess: (w) => {
          toast.success(`Workspace ${w.name} created. The image is pulled in the background.`);
          void navigate({ to: '/admin/workspaces' });
        },
      });
    }
  };

  const err = mutation.error;
  const categorySuggestions = collectCategories(allWorkspaces.data ?? []);

  return (
    <form onSubmit={onSubmit}>
      <BackLink to="/admin/workspaces">Workspaces</BackLink>
      <PageHeader
        title={workspace ? workspace.name : 'Add custom image'}
        description={
          workspace
            ? undefined
            : 'Any image based on the LinuxServer Selkies base (port 3000) works. The image is pulled after saving.'
        }
        actions={workspace && <ImageStatusCell workspace={workspace} />}
      />
      {workspace && <CompatWarnings workspace={workspace} />}

      <div className="flex flex-col gap-6">
        <Card>
          <CardHeader>
            <CardTitle>General</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <FormField label="Name" htmlFor="ws-name" error={fieldError(err, 'name')}>
              <Input id="ws-name" required value={name} onChange={(e) => setName(e.target.value)} data-testid="ws-name" />
            </FormField>
            <FormField label="Family" htmlFor="ws-family" error={fieldError(err, 'family')}>
              <Select
                id="ws-family"
                value={family}
                onChange={(e) => setFamily(e.target.value as ImageFamily)}
                data-testid="ws-family"
              >
                <option value="webtop">Webtop (full desktop)</option>
                <option value="app">App (single LinuxServer Selkies app)</option>
                <option value="custom">Custom</option>
              </Select>
            </FormField>
            <FormField
              label="Image"
              htmlFor="ws-image"
              className="sm:col-span-2"
              hint={
                workspace
                  ? 'Changing the image pulls it again.'
                  : 'Reference with tag, e.g. lscr.io/linuxserver/webtop:ubuntu-xfce'
              }
              error={fieldError(err, 'image')}
            >
              <Input
                id="ws-image"
                required
                spellCheck={false}
                autoCapitalize="none"
                className="font-mono"
                placeholder="lscr.io/linuxserver/webtop:ubuntu-xfce"
                value={image}
                onChange={(e) => setImage(e.target.value)}
                data-testid="ws-image"
              />
            </FormField>
            <FormField
              label="Description"
              htmlFor="ws-description"
              className="sm:col-span-2"
              error={fieldError(err, 'description')}
            >
              <Textarea
                id="ws-description"
                rows={2}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                data-testid="ws-description"
              />
            </FormField>
            <FormField
              label="Categories"
              htmlFor="ws-categories"
              hint="Press Enter or comma to add."
              error={fieldError(err, 'categories')}
            >
              <ChipInput
                id="ws-categories"
                value={categories}
                onChange={setCategories}
                suggestions={categorySuggestions}
              />
            </FormField>
            <FormField label="Thumbnail URL" htmlFor="ws-thumbnail" error={fieldError(err, 'thumbnail_url')}>
              <div className="flex items-center gap-2">
                <WorkspaceThumb src={thumbnailUrl.trim()} family={family} className="size-9 rounded-md" />
                <Input
                  id="ws-thumbnail"
                  type="url"
                  placeholder="https://…/icon.png"
                  value={thumbnailUrl}
                  onChange={(e) => setThumbnailUrl(e.target.value)}
                  data-testid="ws-thumbnail"
                />
              </div>
            </FormField>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Resources</CardTitle>
            <CardDescription>Limits for each session container.</CardDescription>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            {NUMBER_FIELDS.map((f) => (
              <FormField key={f.key} label={f.label} htmlFor={`ws-${f.key}`} hint={f.hint} error={fieldError(err, f.key)}>
                <Input
                  id={`ws-${f.key}`}
                  type="number"
                  required
                  min={f.min}
                  max={'max' in f ? f.max : undefined}
                  step={f.step}
                  value={numbers[f.key]}
                  onChange={(e) => setNumbers((n) => ({ ...n, [f.key]: e.target.value }))}
                  className="tabular-nums"
                  data-testid={`ws-${f.key}`}
                />
              </FormField>
            ))}
          </CardContent>
        </Card>

        <GraphicsCard
          gpu={gpu}
          onGpu={(kind) => {
            // A render node means nothing to NVIDIA and vice versa.
            if (kind !== gpu) setGpuDevice('');
            setGpu(kind);
          }}
          device={gpuDevice}
          onDevice={setGpuDevice}
          forceWayland={forceWayland}
          onForceWayland={setForceWayland}
          errors={{ gpu: fieldError(err, 'gpu'), gpuDevice: fieldError(err, 'gpu_device') }}
          warnings={workspace?.compat_warnings}
        />

        <div className="grid gap-6 lg:grid-cols-2">
          <Card>
            <CardHeader>
              <CardTitle>Options</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              <SwitchField label="Enabled" description="Disabled workspaces are hidden from users.">
                <Switch checked={enabled} onCheckedChange={setEnabled} data-testid="ws-enabled" />
              </SwitchField>
              <SwitchField
                label="Persistent profile"
                description="Keep each user's /config in a volume across sessions. Users can then run one session of this workspace at a time."
              >
                <Switch
                  checked={persistentProfile}
                  onCheckedChange={setPersistentProfile}
                  data-testid="ws-persistent-profile"
                />
              </SwitchField>
            </CardContent>
          </Card>
          <Card>
            <CardHeader>
              <CardTitle>Access</CardTitle>
              <CardDescription>Groups whose members may launch this workspace.</CardDescription>
            </CardHeader>
            <CardContent>
              <ErrorAlert error={groups.error} />
              <MultiSelect
                options={(groups.data ?? []).map((g) => ({
                  value: g.id,
                  label: g.name,
                  description: g.description || undefined,
                }))}
                value={effectiveGroupIds}
                onChange={setGroupIds}
                emptyText={groups.isPending ? 'Loading…' : 'No groups.'}
                data-testid="ws-groups"
              />
            </CardContent>
          </Card>
        </div>

        <section className="flex flex-col gap-3">
          <div>
            <h2 className="text-lg font-semibold">Policies</h2>
            <p className="text-sm text-muted-foreground">
              Values set here override group and system settings for sessions of this workspace.
            </p>
          </div>
          <PolicyEditor
            scope="workspace"
            value={settings}
            onChange={setSettings}
            inherited={system.data?.values}
            inheritedFrom="system; groups may differ"
            warnings={workspace?.compat_warnings}
          />
        </section>

        <ErrorAlert error={err} />
      </div>
      <FormFooter>
        <Button variant="outline" onClick={() => void navigate({ to: '/admin/workspaces' })}>
          Cancel
        </Button>
        <Button type="submit" loading={mutation.isPending} data-testid="save">
          {workspace ? 'Save' : 'Create workspace'}
        </Button>
      </FormFooter>
    </form>
  );
}

function GraphicsCard({
  gpu,
  onGpu,
  device,
  onDevice,
  forceWayland,
  onForceWayland,
  errors,
  warnings = [],
}: {
  gpu: GPUKind;
  onGpu: (kind: GPUKind) => void;
  device: string;
  onDevice: (device: string) => void;
  forceWayland: boolean;
  onForceWayland: (on: boolean) => void;
  errors: { gpu?: string; gpuDevice?: string };
  warnings?: CompatWarning[];
}) {
  const option = gpuOption(gpu);
  const gpuWarnings = warnings.filter((w) => w.key === 'gpu').map((w) => w.message);
  const waylandWarnings = warnings.filter((w) => w.key === 'force_wayland').map((w) => w.message);
  return (
    <Card data-testid="ws-graphics">
      <CardHeader>
        <CardTitle>Graphics</CardTitle>
        <CardDescription>
          GPU acceleration and display stack of each session. The GPU and its drivers must be set up on the Docker
          host.
        </CardDescription>
      </CardHeader>
      <CardContent className="grid gap-4 sm:grid-cols-2">
        <FormField label="GPU" htmlFor="ws-gpu" hint={option.hint} error={errors.gpu}>
          <Select id="ws-gpu" value={gpu} onChange={(e) => onGpu(e.target.value as GPUKind)} data-testid="ws-gpu">
            {GPU_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </Select>
        </FormField>
        {gpu !== 'none' && (
          <FormField label="GPU device" htmlFor="ws-gpu-device" hint={option.deviceHint} error={errors.gpuDevice}>
            <Input
              id="ws-gpu-device"
              spellCheck={false}
              autoCapitalize="none"
              className="font-mono"
              placeholder={option.devicePlaceholder}
              value={device}
              onChange={(e) => onDevice(e.target.value)}
              data-testid="ws-gpu-device"
            />
          </FormField>
        )}
        <InlineWarnings messages={gpuWarnings} className="sm:col-span-2" />
        <div className="flex flex-col gap-2 sm:col-span-2">
          <SwitchField
            label="Force Wayland"
            description={
              <>
                Run the desktop on Selkies&apos; Wayland compositor instead of X11; X11 apps run through Xwayland. With
                a GPU, the compositor renders on it too. Needs an image with Wayland support.
              </>
            }
          >
            <Switch checked={forceWayland} onCheckedChange={onForceWayland} data-testid="ws-force-wayland" />
          </SwitchField>
          <InlineWarnings messages={waylandWarnings} />
        </div>
      </CardContent>
    </Card>
  );
}

function InlineWarnings({ messages, className }: { messages: string[]; className?: string }) {
  if (!messages.length) return null;
  return (
    <div className={className}>
      {messages.map((m) => (
        <p key={m} className="flex items-start gap-1 text-xs text-warning">
          <AlertTriangle className="mt-0.5 size-3 shrink-0" aria-hidden />
          {m}
        </p>
      ))}
    </div>
  );
}
