import { useNavigate, useParams } from '@tanstack/react-router';
import { AlertTriangle } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import {
  useCreateWorkspace,
  useDockerRuntimes,
  useGroups,
  usePolicyDefinitions,
  useSystemSettings,
  useUpdateWorkspace,
  useWorkspace,
  useWorkspaces,
} from '@/api/admin';
import { fieldError } from '@/api/errors';
import type {
  BannerLevel,
  CompatWarning,
  DockerRuntime,
  GPUKind,
  ImageFamily,
  NetworkChoice,
  PolicyValues,
  ProfileMode,
  ProfileStorageKind,
  Workspace,
  WorkspaceInput,
  WorkspaceKind,
} from '@/api/types';
import { BackLink } from '@/components/BackLink';
import { BannerAlert } from '@/components/BannerAlert';
import { ChipInput } from '@/components/ChipInput';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { FormFooter } from '@/components/FormFooter';
import { ImageStatusCell } from '@/components/ImageStatusCell';
import { fromPairs, KeyValueEditor, toPairs, type KeyValuePair } from '@/components/KeyValueEditor';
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
import { useCan } from '@/lib/auth';
import { GPU_OPTIONS, GRAPHICS_WARNING_LABELS, gpuOption } from '@/lib/graphics';
import { toast } from '@/lib/toast';
import { collectCategories } from '@/lib/utils';
import {
  hooksFromApi,
  hooksToApi,
  launchFormFromApi,
  launchFormToApi,
  runOverrideFromApi,
  runOverrideToApi,
  type HookDrafts,
  type LaunchFieldDraft,
  type RunOverrideDraft,
} from './workspace/drafts';
import { ExecHooksCard } from './workspace/ExecHooksCard';
import { LaunchFormBuilder, launchFormProblem } from './workspace/LaunchFormBuilder';
import { NetworksCard, RunOverrideCard } from './workspace/RunOverrideCard';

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
    key === '*'
      ? 'Image'
      : (GRAPHICS_WARNING_LABELS[key] ?? RUNTIME_WARNING_LABELS[key] ?? defs.data?.find((d) => d.key === key)?.label ?? key);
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

const RUNTIME_WARNING_LABELS: Record<string, string> = {
  runtime: 'Runtime',
  docker_in_docker: 'Docker inside the session',
};

const NUMBER_FIELDS = [
  { key: 'cpu_cores', label: 'CPU cores', hint: '0 = unlimited', min: 0, max: 256, step: 0.25 },
  { key: 'memory_mb', label: 'Memory (MB)', hint: '0 = unlimited', min: 0, step: 1 },
  { key: 'shm_mb', label: 'Shared memory (MB)', hint: 'At least 64', min: 64, step: 1 },
  { key: 'pids_limit', label: 'Process limit', hint: '0 = unlimited', min: 0, step: 1 },
] as const;

type NumberKey = (typeof NUMBER_FIELDS)[number]['key'];

const PROFILE_STORAGES: { value: ProfileStorageKind; label: string; hint: string }[] = [
  {
    value: 'host',
    label: 'On the host',
    hint: 'Profiles stay in a volume on the host that ran the session; the next session of the user goes to the same host.',
  },
  {
    value: 's3',
    label: 'Roaming',
    hint: 'Profiles are saved to S3 when a session stops and restored on any host. Needs roaming profile storage in Settings → Roaming profiles.',
  },
];

const PROFILE_MODES: { value: ProfileMode; label: string; hint: string }[] = [
  { value: 'off', label: 'Off', hint: 'Every session starts from the image; nothing is kept.' },
  {
    value: 'enforced',
    label: 'Always',
    hint: "Each user's /config is kept in a volume across sessions. Users can run one session of this workspace at a time.",
  },
  {
    value: 'opt_in',
    label: 'User chooses at launch',
    hint: 'Users tick "Keep my files" when they launch. With a profile, they can run one session at a time.',
  },
];

function WorkspaceForm({ workspace }: { workspace?: Workspace }) {
  const navigate = useNavigate();
  const can = useCan();
  const canManage = can('workspaces.manage');
  const canListGroups = can('groups.view');
  const groups = useGroups(canListGroups);
  const allWorkspaces = useWorkspaces();
  const system = useSystemSettings();
  const create = useCreateWorkspace();
  const update = useUpdateWorkspace();
  const mutation = workspace ? update : create;

  const [kind, setKind] = useState<WorkspaceKind>(workspace?.kind ?? 'container');
  const [name, setName] = useState(workspace?.name ?? '');
  const [description, setDescription] = useState(workspace?.description ?? '');
  const [linkUrl, setLinkUrl] = useState(workspace?.link_url ?? '');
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
  const [profileMode, setProfileMode] = useState<ProfileMode>(workspace?.profile_mode ?? 'off');
  const [profileStorage, setProfileStorage] = useState<ProfileStorageKind>(workspace?.profile_storage ?? 'host');
  const [hostLabels, setHostLabels] = useState<KeyValuePair[]>(() => toPairs(workspace?.host_labels));
  const [gpu, setGpu] = useState<GPUKind>(workspace?.gpu ?? 'none');
  const [gpuDevice, setGpuDevice] = useState(workspace?.gpu_device ?? '');
  const [forceWayland, setForceWayland] = useState(workspace?.force_wayland ?? false);
  const [runtime, setRuntime] = useState(workspace?.runtime ?? '');
  const [dockerInDocker, setDockerInDocker] = useState(workspace?.docker_in_docker ?? false);
  const runtimes = useDockerRuntimes(kind === 'container');
  const [enabled, setEnabled] = useState(workspace?.enabled ?? true);
  const [hidden, setHidden] = useState(workspace?.hidden ?? false);
  const [bannerText, setBannerText] = useState(workspace?.banner?.text ?? '');
  const [bannerLevel, setBannerLevel] = useState<BannerLevel>(workspace?.banner?.level ?? 'info');
  const [hooks, setHooks] = useState<HookDrafts>(() => hooksFromApi(workspace?.exec_hooks));
  const [launchForm, setLaunchForm] = useState<LaunchFieldDraft[]>(() => launchFormFromApi(workspace?.launch_form));
  const [runOverride, setRunOverride] = useState<RunOverrideDraft>(() => runOverrideFromApi(workspace?.run_override));
  const [networks, setNetworks] = useState<string[]>(workspace?.networks ?? []);
  const [networkChoice, setNetworkChoice] = useState<NetworkChoice>(workspace?.network_choice ?? 'all');
  // null = untouched; a new workspace then defaults to the system ("All Users") group.
  const [groupIds, setGroupIds] = useState<string[] | null>(workspace ? workspace.group_ids : null);
  const [settings, setSettings] = useState<PolicyValues>(workspace?.settings ?? {});
  const [localError, setLocalError] = useState<string | null>(null);

  const isLink = kind === 'link';
  const defaultGroupIds = (groups.data ?? []).filter((g) => g.is_system).map((g) => g.id);
  const effectiveGroupIds = groupIds ?? defaultGroupIds;

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    setLocalError(null);
    const common: WorkspaceInput = {
      kind,
      name: name.trim(),
      description: description.trim(),
      categories,
      thumbnail_url: thumbnailUrl.trim(),
      enabled,
      hidden,
      banner: { text: bannerText.trim(), level: bannerLevel },
      // Without groups.view the list is unknown: leave the server's value (or default) alone.
      ...(canListGroups ? { group_ids: effectiveGroupIds } : {}),
    };
    let body: WorkspaceInput;
    if (isLink) {
      body = { ...common, link_url: linkUrl.trim() };
    } else {
      const problem = launchFormProblem(launchForm);
      if (problem) return setLocalError(problem);
      if (networkChoice === 'user' && networks.length === 0) {
        return setLocalError('Select at least one network for users to choose from.');
      }
      body = {
        ...common,
        family,
        cpu_cores: Number(numbers.cpu_cores),
        memory_mb: Number(numbers.memory_mb),
        shm_mb: Number(numbers.shm_mb),
        pids_limit: Number(numbers.pids_limit),
        profile_mode: profileMode,
        profile_storage: profileStorage,
        host_labels: fromPairs(hostLabels),
        gpu,
        gpu_device: gpu === 'none' ? '' : gpuDevice.trim(),
        force_wayland: forceWayland,
        runtime,
        docker_in_docker: dockerInDocker,
        exec_hooks: hooksToApi(hooks),
        launch_form: launchFormToApi(launchForm),
        run_override: runOverrideToApi(runOverride),
        networks,
        network_choice: networkChoice,
        settings,
      };
      // Changing the image re-pulls it: only send it when it changed.
      if (!workspace || image.trim() !== workspace.image) body.image = image.trim();
    }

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
          toast.success(
            isLink ? `Link ${w.name} created.` : `Workspace ${w.name} created. The image is pulled in the background.`,
          );
          void navigate({ to: '/admin/workspaces' });
        },
      });
    }
  };

  const err = mutation.error;
  const categorySuggestions = collectCategories(allWorkspaces.data ?? []);
  const profileHint = PROFILE_MODES.find((m) => m.value === profileMode)?.hint;

  return (
    <form onSubmit={onSubmit}>
      <BackLink to="/admin/workspaces">Workspaces</BackLink>
      <PageHeader
        title={workspace ? workspace.name : isLink ? 'Add link' : 'Add custom image'}
        description={
          workspace
            ? canManage
              ? undefined
              : 'Read-only: you do not have the workspaces.manage permission.'
            : isLink
              ? 'A catalog tile that opens a web address in a new tab.'
              : 'Any image based on the LinuxServer Selkies base (port 3000) works. The image is pulled after saving.'
        }
        actions={workspace && !isLink && <ImageStatusCell workspace={workspace} />}
      />
      {workspace && !isLink && <CompatWarnings workspace={workspace} />}

      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-6">
        <Card>
          <CardHeader>
            <CardTitle>General</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <FormField label="Name" htmlFor="ws-name" error={fieldError(err, 'name')}>
              <Input id="ws-name" required value={name} onChange={(e) => setName(e.target.value)} data-testid="ws-name" />
            </FormField>
            <FormField label="Type" htmlFor="ws-kind" error={fieldError(err, 'kind')}>
              <Select id="ws-kind" value={kind} onChange={(e) => setKind(e.target.value as WorkspaceKind)} data-testid="ws-kind">
                <option value="container">Desktop or app (container)</option>
                <option value="link">Link to a web address</option>
              </Select>
            </FormField>
            {isLink ? (
              <FormField
                label="Link URL"
                htmlFor="ws-link-url"
                className="sm:col-span-2"
                hint="Opened in a new tab when users click the tile."
                error={fieldError(err, 'link_url')}
              >
                <Input
                  id="ws-link-url"
                  type="url"
                  required
                  placeholder="https://intranet.example.com"
                  value={linkUrl}
                  onChange={(e) => setLinkUrl(e.target.value)}
                  data-testid="ws-link-url"
                />
              </FormField>
            ) : (
              <>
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
              </>
            )}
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

        {!isLink && (
          <>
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
              onGpu={(k) => {
                // A render node means nothing to NVIDIA and vice versa.
                if (k !== gpu) setGpuDevice('');
                setGpu(k);
              }}
              device={gpuDevice}
              onDevice={setGpuDevice}
              forceWayland={forceWayland}
              onForceWayland={setForceWayland}
              errors={{ gpu: fieldError(err, 'gpu'), gpuDevice: fieldError(err, 'gpu_device') }}
              warnings={workspace?.compat_warnings}
            />

            <RuntimeCard
              runtimes={runtimes.data}
              loadError={runtimes.error}
              runtime={runtime}
              onRuntime={(r, supportsDind) => {
                setRuntime(r);
                if (!supportsDind) setDockerInDocker(false);
              }}
              dockerInDocker={dockerInDocker}
              onDockerInDocker={setDockerInDocker}
              errors={{ runtime: fieldError(err, 'runtime'), dind: fieldError(err, 'docker_in_docker') }}
              warnings={workspace?.compat_warnings}
            />

            <Card>
              <CardHeader>
                <CardTitle>Hosts</CardTitle>
                <CardDescription>
                  Sessions only start on hosts that carry all of these labels. A value of <code>*</code> means the key
                  with any value. Empty: any host.
                </CardDescription>
              </CardHeader>
              <CardContent>
                <FormField label="Host labels" error={fieldError(err, 'host_labels')}>
                  <KeyValueEditor
                    value={hostLabels}
                    onChange={setHostLabels}
                    keyPlaceholder="key (e.g. gpu)"
                    valuePlaceholder="value or *"
                    addLabel="Add label"
                    data-testid="ws-host-labels"
                  />
                </FormField>
              </CardContent>
            </Card>
          </>
        )}

        <div className="grid gap-6 lg:grid-cols-2">
          <Card>
            <CardHeader>
              <CardTitle>Options</CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              <SwitchField label="Enabled" description="Disabled workspaces cannot be launched.">
                <Switch checked={enabled} onCheckedChange={setEnabled} data-testid="ws-enabled" />
              </SwitchField>
              <SwitchField
                label="Hidden"
                description="Left out of the catalog. API integrations can still launch it for users."
              >
                <Switch checked={hidden} onCheckedChange={setHidden} data-testid="ws-hidden" />
              </SwitchField>
              {!isLink && (
                <FormField
                  label="Persistent profile"
                  htmlFor="ws-profile-mode"
                  hint={profileHint}
                  error={fieldError(err, 'profile_mode')}
                >
                  <Select
                    id="ws-profile-mode"
                    value={profileMode}
                    onChange={(e) => setProfileMode(e.target.value as ProfileMode)}
                    data-testid="ws-profile-mode"
                  >
                    {PROFILE_MODES.map((m) => (
                      <option key={m.value} value={m.value}>
                        {m.label}
                      </option>
                    ))}
                  </Select>
                </FormField>
              )}
              {!isLink && profileMode !== 'off' && (
                <FormField
                  label="Profile storage"
                  htmlFor="ws-profile-storage"
                  hint={PROFILE_STORAGES.find((m) => m.value === profileStorage)?.hint}
                  error={fieldError(err, 'profile_storage')}
                >
                  <Select
                    id="ws-profile-storage"
                    value={profileStorage}
                    onChange={(e) => setProfileStorage(e.target.value as ProfileStorageKind)}
                    data-testid="ws-profile-storage"
                  >
                    {PROFILE_STORAGES.map((m) => (
                      <option key={m.value} value={m.value}>
                        {m.label}
                      </option>
                    ))}
                  </Select>
                </FormField>
              )}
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
                emptyText={
                  !canListGroups
                    ? 'You need the groups.view permission to choose groups.'
                    : groups.isPending
                      ? 'Loading…'
                      : 'No groups.'
                }
                data-testid="ws-groups"
              />
            </CardContent>
          </Card>
        </div>

        <Card>
          <CardHeader>
            <CardTitle>Banner</CardTitle>
            <CardDescription>A message shown on the catalog tile{isLink ? '' : ' and in the session'}. Empty: no banner.</CardDescription>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-[1fr_12rem]">
            <FormField label="Text" htmlFor="ws-banner-text" error={fieldError(err, 'banner')}>
              <Textarea
                id="ws-banner-text"
                rows={2}
                maxLength={500}
                value={bannerText}
                onChange={(e) => setBannerText(e.target.value)}
                data-testid="ws-banner-text"
              />
            </FormField>
            <FormField label="Level" htmlFor="ws-banner-level">
              <Select
                id="ws-banner-level"
                value={bannerLevel}
                onChange={(e) => setBannerLevel(e.target.value as BannerLevel)}
                data-testid="ws-banner-level"
              >
                <option value="info">Information</option>
                <option value="warning">Warning</option>
                <option value="critical">Critical</option>
              </Select>
            </FormField>
            {bannerText.trim() && (
              <BannerAlert banner={{ text: bannerText, level: bannerLevel }} className="sm:col-span-2" />
            )}
          </CardContent>
        </Card>

        {!isLink && (
          <>
            <NetworksCard
              networks={networks}
              onNetworks={setNetworks}
              choice={networkChoice}
              onChoice={setNetworkChoice}
              canList={canManage}
            />
            <LaunchFormBuilder value={launchForm} onChange={setLaunchForm} />
            <ExecHooksCard value={hooks} onChange={setHooks} error={err} />
            <RunOverrideCard value={runOverride} onChange={setRunOverride} />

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
                disabled={!canManage}
              />
            </section>
          </>
        )}

        {localError ? <ErrorAlert error={new Error(localError)} /> : <ErrorAlert error={err} />}
      </fieldset>
      {canManage && (
        <FormFooter>
          <Button variant="outline" onClick={() => void navigate({ to: '/admin/workspaces' })}>
            Cancel
          </Button>
          <Button type="submit" loading={mutation.isPending} data-testid="save">
            {workspace ? 'Save' : isLink ? 'Create link' : 'Create workspace'}
          </Button>
        </FormFooter>
      )}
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

function RuntimeCard({
  runtimes,
  loadError,
  runtime,
  onRuntime,
  dockerInDocker,
  onDockerInDocker,
  errors,
  warnings = [],
}: {
  runtimes: DockerRuntime[] | undefined;
  loadError: unknown;
  runtime: string;
  onRuntime: (runtime: string, supportsDockerInDocker: boolean) => void;
  dockerInDocker: boolean;
  onDockerInDocker: (on: boolean) => void;
  errors: { runtime?: string; dind?: string };
  warnings?: CompatWarning[];
}) {
  const list = runtimes ?? [];
  const current = list.find((r) => r.name === runtime);
  const dindAllowed = !!current?.docker_in_docker;
  const runtimeWarnings = warnings.filter((w) => w.key === 'runtime').map((w) => w.message);
  const dindWarnings = warnings.filter((w) => w.key === 'docker_in_docker').map((w) => w.message);
  return (
    <Card data-testid="ws-runtime">
      <CardHeader>
        <CardTitle>Isolation</CardTitle>
        <CardDescription>
          The OCI runtime that runs each session container. A sandboxing runtime must be installed and registered with
          Docker on the host.
        </CardDescription>
      </CardHeader>
      <CardContent className="grid gap-4 sm:grid-cols-2">
        <ErrorAlert error={loadError} className="sm:col-span-2" />
        <FormField
          label="Runtime"
          htmlFor="ws-runtime"
          hint={
            current && !current.available
              ? 'Not installed on this Docker host: sessions fail to start until it is.'
              : current?.description || (runtime === '' ? 'Docker’s default runtime (usually runc).' : undefined)
          }
          error={errors.runtime}
        >
          <Select
            id="ws-runtime"
            value={runtime}
            onChange={(e) => {
              const r = list.find((x) => x.name === e.target.value);
              onRuntime(e.target.value, !!r?.docker_in_docker);
            }}
            data-testid="ws-runtime-select"
          >
            {!list.some((r) => r.name === '') && <option value="">Docker default</option>}
            {runtime !== '' && !current && <option value={runtime}>{runtimes ? `${runtime} (unknown)` : runtime}</option>}
            {list.map((r) => (
              <option key={r.name || 'default'} value={r.name} disabled={!r.available && r.name !== runtime}>
                {r.label || r.name || 'Docker default'}
                {r.available ? '' : ' — not installed on this Docker host'}
              </option>
            ))}
          </Select>
        </FormField>
        <div className="flex flex-col gap-2">
          <SwitchField
            label="Docker inside the session"
            description={
              dindAllowed
                ? 'Start a Docker daemon in each session, so users can build and run containers without access to the host.'
                : 'Needs a runtime that supports it (Sysbox).'
            }
          >
            <Switch
              checked={dockerInDocker && dindAllowed}
              disabled={!dindAllowed}
              onCheckedChange={onDockerInDocker}
              data-testid="ws-docker-in-docker"
            />
          </SwitchField>
          {errors.dind && <p className="text-xs text-destructive">{errors.dind}</p>}
        </div>
        <InlineWarnings messages={[...runtimeWarnings, ...dindWarnings]} className="sm:col-span-2" />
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
