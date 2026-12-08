import { Link } from '@tanstack/react-router';
import { Check, Download, Search, UsersRound } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useGroups, useInstallRegistryEntry, useRegistry } from '@/api/admin';
import type { ImageFamily, RegistryEntry } from '@/api/types';
import { BackLink } from '@/components/BackLink';
import { ErrorAlert } from '@/components/ErrorAlert';
import { MultiSelect } from '@/components/MultiSelect';
import { PageHeader } from '@/components/PageHeader';
import { WorkspaceThumb } from '@/components/WorkspaceThumb';
import { Badge } from '@/components/ui/badge';
import { Button, buttonVariants } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Spinner } from '@/components/ui/spinner';
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { toast } from '@/lib/toast';
import { useCan } from '@/lib/auth';
import { collectCategories, matchesSearch } from '@/lib/utils';

const FAMILY_LABELS: Record<ImageFamily, string> = { webtop: 'Desktops', app: 'Apps', custom: 'Other' };

function useInstall() {
  const install = useInstallRegistryEntry();
  const run = (entry: RegistryEntry, groupIds?: string[], onDone?: () => void) =>
    install.mutate(
      { id: entry.id, groupIds },
      {
        onSuccess: () => {
          toast.success(`Installing ${entry.name}. The image is pulled in the background.`);
          onDone?.();
        },
      },
    );
  return { run, install };
}

function RegistryCard({
  entry,
  installing,
  onInstall,
  onInstallForGroups,
}: {
  entry: RegistryEntry;
  installing: boolean;
  onInstall: () => void;
  onInstallForGroups: () => void;
}) {
  const installedId = entry.installed_workspace_id;
  const canInstall = useCan()('workspaces.manage');
  return (
    <Card data-testid="registry-item" data-registry-id={entry.id} data-installed={!!installedId} className="h-full">
      <div className="flex gap-4 p-4">
        <WorkspaceThumb src={entry.thumbnail_url} family={entry.family} className="size-14" />
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex items-start justify-between gap-2">
            <h3 className="truncate font-medium" title={entry.name}>
              {entry.name}
            </h3>
            <Badge variant="outline" className="capitalize">
              {entry.family}
            </Badge>
          </div>
          <p className="line-clamp-2 text-sm text-muted-foreground" title={entry.description}>
            {entry.description}
          </p>
        </div>
      </div>
      <div className="flex flex-col gap-2 px-4">
        <code className="truncate text-xs text-muted-foreground" title={entry.image}>
          {entry.image}
        </code>
        <div className="flex flex-wrap gap-1">
          {entry.categories.map((c) => (
            <Badge key={c} variant="secondary">
              {c}
            </Badge>
          ))}
          {entry.architectures?.map((a) => (
            <Badge key={a} variant="outline" className="font-mono text-[10px]">
              {a}
            </Badge>
          ))}
        </div>
      </div>
      <div className="mt-auto flex items-center justify-end gap-2 p-4">
        {installedId ? (
          <>
            <Badge variant="success" data-testid="registry-installed">
              <Check aria-hidden />
              Installed
            </Badge>
            <Link
              to="/admin/workspaces/$workspaceId"
              params={{ workspaceId: installedId }}
              className={buttonVariants({ variant: 'outline', size: 'sm' })}
            >
              Manage
            </Link>
          </>
        ) : !canInstall ? null : (
          <>
            <Button
              size="sm"
              variant="ghost"
              onClick={onInstallForGroups}
              disabled={installing}
              title="Choose which groups may launch it"
              data-testid="registry-install-groups"
            >
              <UsersRound aria-hidden />
              Groups…
            </Button>
            <Button
              size="sm"
              onClick={onInstall}
              loading={installing}
              title="Install for All Users"
              data-testid="registry-install"
            >
              {!installing && <Download aria-hidden />}
              Install
            </Button>
          </>
        )}
      </div>
    </Card>
  );
}

function InstallForGroupsDialog({
  entry,
  onClose,
  run,
  pending,
  error,
}: {
  entry: RegistryEntry | null;
  onClose: () => void;
  run: (entry: RegistryEntry, groupIds: string[], onDone: () => void) => void;
  pending: boolean;
  error: unknown;
}) {
  const groups = useGroups();
  const [groupIds, setGroupIds] = useState<string[]>([]);
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (entry) run(entry, groupIds, onClose);
  };
  return (
    <Dialog open={!!entry} onOpenChange={(o) => !o && onClose()}>
      {entry && (
        <form onSubmit={onSubmit}>
          <DialogHeader>
            <DialogTitle>Install {entry.name}</DialogTitle>
            <DialogDescription>Pick the groups that may launch it. Leave empty for All Users.</DialogDescription>
          </DialogHeader>
          <ErrorAlert error={groups.error} />
          <MultiSelect
            options={(groups.data ?? []).map((g) => ({ value: g.id, label: g.name, description: g.description || undefined }))}
            value={groupIds}
            onChange={setGroupIds}
            emptyText={groups.isPending ? 'Loading…' : 'No groups.'}
          />
          <ErrorAlert error={error} className="mt-4" />
          <DialogFooter>
            <Button variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" loading={pending} data-testid="save">
              Install
            </Button>
          </DialogFooter>
        </form>
      )}
    </Dialog>
  );
}

export function RegistryPage() {
  const registry = useRegistry();
  const { run, install } = useInstall();
  const [query, setQuery] = useState('');
  const [family, setFamily] = useState<'all' | ImageFamily>('all');
  const [category, setCategory] = useState('');
  const [groupsFor, setGroupsFor] = useState<RegistryEntry | null>(null);

  const entries = registry.data ?? [];
  const families = (['webtop', 'app', 'custom'] as const).filter((f) => entries.some((e) => e.family === f));
  const categories = collectCategories(entries);
  const visible = entries.filter(
    (e) =>
      (family === 'all' || e.family === family) &&
      (!category || e.categories.includes(category)) &&
      matchesSearch(query, e.name, e.description, e.image, e.categories),
  );

  return (
    <div>
      <BackLink to="/admin/workspaces">Workspaces</BackLink>
      <PageHeader
        title="Workspace registry"
        description="Curated webtop desktops and LinuxServer Selkies apps. Installing creates a workspace and pulls its image."
      />
      <div className="mb-5 flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between">
        <Tabs value={family} onValueChange={(v) => setFamily(v as 'all' | ImageFamily)}>
          <TabsList>
            <TabsTrigger value="all">All</TabsTrigger>
            {families.map((f) => (
              <TabsTrigger key={f} value={f}>
                {FAMILY_LABELS[f]}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
        <div className="flex flex-col gap-2 sm:flex-row">
          <Select
            value={category}
            onChange={(e) => setCategory(e.target.value)}
            wrapperClassName="sm:w-48"
            aria-label="Category"
            data-testid="registry-category"
          >
            <option value="">All categories</option>
            {categories.map((c) => (
              <option key={c} value={c}>
                {c}
              </option>
            ))}
          </Select>
          <div className="relative sm:w-64">
            <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              type="search"
              placeholder="Search registry…"
              className="pl-9"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              aria-label="Search registry"
              data-testid="registry-search"
            />
          </div>
        </div>
      </div>
      <ErrorAlert error={registry.error} onRetry={() => void registry.refetch()} className="mb-4" />
      {registry.isPending ? (
        <Spinner label="Loading registry…" />
      ) : visible.length === 0 ? (
        <p className="py-10 text-center text-sm text-muted-foreground">No registry entry matches.</p>
      ) : (
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {visible.map((e) => (
            <RegistryCard
              key={e.id}
              entry={e}
              installing={install.isPending && install.variables?.id === e.id}
              onInstall={() => run(e)}
              onInstallForGroups={() => {
                install.reset();
                setGroupsFor(e);
              }}
            />
          ))}
        </div>
      )}
      <InstallForGroupsDialog
        entry={groupsFor}
        onClose={() => setGroupsFor(null)}
        run={run}
        pending={install.isPending}
        error={groupsFor ? install.error : null}
      />
    </div>
  );
}
