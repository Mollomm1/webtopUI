import { LayoutGrid, Search } from 'lucide-react';
import { useState } from 'react';
import { useCatalog, useMySessions, useSharedSessions } from '@/api/sessions';
import type { CatalogItem } from '@/api/types';
import { CatalogCard } from '@/components/CatalogCard';
import { ErrorAlert } from '@/components/ErrorAlert';
import { useLauncher } from '@/components/LaunchDialog';
import { LaunchOptionsDialog, needsLaunchOptions } from '@/components/LaunchOptionsDialog';
import { SessionCard, SharedSessionCard } from '@/components/SessionCard';
import { Input } from '@/components/ui/input';
import { Spinner } from '@/components/ui/spinner';
import { MyUsageCard } from '@/components/UsageLimits';
import { useAuth } from '@/lib/auth';
import { cn, collectCategories, matchesSearch } from '@/lib/utils';

function SectionTitle({ children, count }: { children: React.ReactNode; count?: number }) {
  return (
    <h2 className="flex items-center gap-2 text-lg font-semibold tracking-tight">
      {children}
      {count !== undefined && (
        <span className="rounded-full bg-muted px-2 py-0.5 text-xs font-medium text-muted-foreground">{count}</span>
      )}
    </h2>
  );
}

function MySessions() {
  const sessions = useMySessions();
  const list = (sessions.data ?? []).filter((s) => s.state !== 'terminated');
  return (
    <section className="flex flex-col gap-3" aria-labelledby="my-sessions">
      <div id="my-sessions">
        <SectionTitle count={sessions.data ? list.length : undefined}>My sessions</SectionTitle>
      </div>
      <ErrorAlert error={sessions.error} onRetry={() => void sessions.refetch()} />
      {sessions.isPending ? (
        <Spinner label="Loading sessions…" />
      ) : list.length === 0 ? (
        <p className="rounded-xl border border-dashed px-4 py-6 text-center text-sm text-muted-foreground">
          No sessions. Launch a workspace below.
        </p>
      ) : (
        <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3" data-testid="session-list">
          {list.map((s) => (
            <SessionCard key={s.id} session={s} />
          ))}
        </div>
      )}
    </section>
  );
}

function SharedWithMe() {
  const shared = useSharedSessions();
  const list = (shared.data ?? []).filter((s) => s.state !== 'terminated');
  if (!shared.error && list.length === 0) return null;
  return (
    <section className="flex flex-col gap-3" aria-labelledby="shared-sessions">
      <div id="shared-sessions">
        <SectionTitle count={list.length}>Shared with me</SectionTitle>
      </div>
      <ErrorAlert error={shared.error} onRetry={() => void shared.refetch()} />
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3" data-testid="shared-session-list">
        {list.map((s) => (
          <SharedSessionCard key={s.id} session={s} />
        ))}
      </div>
    </section>
  );
}

function Catalog() {
  const catalog = useCatalog();
  const sessions = useMySessions();
  const { launch, dialog, launchingId } = useLauncher();
  const [configuring, setConfiguring] = useState<CatalogItem | null>(null);
  const [query, setQuery] = useState('');
  const [category, setCategory] = useState<string | null>(null);

  const items = catalog.data ?? [];
  const categories = collectCategories(items);
  const activeCategory = category && categories.includes(category) ? category : null;
  const visible = items.filter(
    (i) =>
      (!activeCategory || i.categories.includes(activeCategory)) &&
      matchesSearch(query, i.name, i.description, i.categories),
  );

  const running = new Map<string, number>();
  for (const s of sessions.data ?? []) {
    if (s.workspace_id && s.state !== 'terminated' && s.state !== 'error') {
      running.set(s.workspace_id, (running.get(s.workspace_id) ?? 0) + 1);
    }
  }

  const chip = (label: string, value: string | null) => (
    <button
      key={label}
      type="button"
      onClick={() => setCategory(value)}
      aria-pressed={activeCategory === value}
      data-testid="category-filter"
      data-category={value ?? ''}
      className={cn(
        'h-7 shrink-0 cursor-pointer rounded-full border px-3 text-xs font-medium transition-colors',
        activeCategory === value
          ? 'border-primary bg-primary text-primary-foreground'
          : 'bg-card text-muted-foreground hover:bg-accent hover:text-foreground',
      )}
    >
      {label}
    </button>
  );

  return (
    <section className="flex flex-col gap-4" aria-labelledby="catalog">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div id="catalog">
          <SectionTitle count={catalog.data ? items.length : undefined}>Workspaces</SectionTitle>
        </div>
        <div className="relative sm:w-72">
          <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            type="search"
            placeholder="Search workspaces…"
            className="pl-9"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            aria-label="Search workspaces"
            data-testid="catalog-search"
          />
        </div>
      </div>
      {categories.length > 0 && (
        <div className="flex gap-2 overflow-x-auto pb-1">
          {chip('All', null)}
          {categories.map((c) => chip(c, c))}
        </div>
      )}
      <ErrorAlert error={catalog.error} onRetry={() => void catalog.refetch()} />
      {catalog.isPending ? (
        <Spinner label="Loading workspaces…" />
      ) : items.length === 0 ? (
        <div className="flex flex-col items-center gap-2 rounded-xl border border-dashed px-4 py-12 text-center">
          <LayoutGrid className="size-8 text-muted-foreground" aria-hidden />
          <p className="font-medium">No workspaces yet</p>
          <p className="text-sm text-muted-foreground">An administrator has not given you access to any workspace.</p>
        </div>
      ) : visible.length === 0 ? (
        <p className="py-8 text-center text-sm text-muted-foreground">No workspace matches your search.</p>
      ) : (
        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4">
          {visible.map((item) => (
            <CatalogCard
              key={item.id}
              item={item}
              runningCount={running.get(item.id) ?? 0}
              launching={launchingId === item.id}
              onLaunch={() => (needsLaunchOptions(item) ? setConfiguring(item) : launch(item))}
              onCategoryClick={setCategory}
            />
          ))}
        </div>
      )}
      <LaunchOptionsDialog
        item={configuring}
        onClose={() => setConfiguring(null)}
        onLaunch={(item, extras) => {
          setConfiguring(null);
          launch(item, extras);
        }}
      />
      {dialog}
    </section>
  );
}

export function DashboardPage() {
  const { user } = useAuth().me;
  return (
    <div className="flex flex-col gap-10">
      <div className="flex flex-col gap-4 lg:flex-row lg:items-start lg:justify-between">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Welcome, {user.display_name || user.username}</h1>
          <p className="text-sm text-muted-foreground">Launch a desktop or app, or resume one of your sessions.</p>
        </div>
        <MyUsageCard className="lg:w-96" />
      </div>
      <MySessions />
      <SharedWithMe />
      <Catalog />
    </div>
  );
}
