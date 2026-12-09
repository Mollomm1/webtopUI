import { Link } from '@tanstack/react-router';
import { useState, type ReactNode } from 'react';
import { useStats } from '@/api/adminPlatform';
import type { Stats } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Select } from '@/components/ui/select';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useCan } from '@/lib/auth';
import { HostsCard } from './dashboard/HostsCard';
import { LaunchesChart, LaunchesTable } from './dashboard/LaunchesChart';

const RANGES = [7, 14, 30, 90];

function compact(n: number): string {
  return n < 10_000 ? n.toLocaleString() : new Intl.NumberFormat(undefined, { notation: 'compact' }).format(n);
}

function StatTile({ label, value, sub, testId }: { label: string; value: number; sub?: ReactNode; testId: string }) {
  return (
    <Card data-testid={testId}>
      <CardContent className="flex flex-col gap-1 py-4">
        <span className="text-sm text-muted-foreground">{label}</span>
        <span className="text-3xl font-semibold tracking-tight tabular-nums">{compact(value)}</span>
        {sub && <span className="text-xs text-muted-foreground">{sub}</span>}
      </CardContent>
    </Card>
  );
}

export function AdminDashboardPage() {
  const [days, setDays] = useState(14);
  const stats = useStats(days);

  return (
    <div>
      <PageHeader
        title="Dashboard"
        description="Activity across all users. Refreshes every 30 seconds."
        actions={
          <Select
            aria-label="Period"
            value={String(days)}
            onChange={(e) => setDays(Number(e.target.value))}
            wrapperClassName="w-40"
            data-testid="stats-days"
          >
            {RANGES.map((d) => (
              <option key={d} value={d}>
                Last {d} days
              </option>
            ))}
          </Select>
        }
      />
      {stats.error ? (
        <ErrorAlert error={stats.error} onRetry={() => void stats.refetch()} />
      ) : !stats.data ? (
        <FullPageSpinner />
      ) : (
        <DashboardBody stats={stats.data} days={days} />
      )}
    </div>
  );
}

function DashboardBody({ stats, days }: { stats: Stats; days: number }) {
  const can = useCan();
  const [view, setView] = useState('chart');
  const total = stats.launches_per_day.reduce((sum, d) => sum + d.launches, 0);

  return (
    <div className="flex flex-col gap-6">
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StatTile label="Running sessions" value={stats.sessions_running} testId="stat-running" />
        <StatTile label="Paused sessions" value={stats.sessions_paused} testId="stat-paused" />
        <StatTile label="Stopped sessions" value={stats.sessions_stopped} testId="stat-stopped" />
        <StatTile
          label="Users"
          value={stats.users_total}
          sub={`${stats.users_active_today.toLocaleString()} active today`}
          testId="stat-users"
        />
      </div>

      <div className="grid gap-6 lg:grid-cols-[2fr_1fr]">
        <Card>
          <CardHeader className="flex-row items-start justify-between gap-3">
            <div className="flex flex-col gap-1">
              <CardTitle>Launches per day</CardTitle>
              <CardDescription>
                {total.toLocaleString()} launch{total === 1 ? '' : 'es'} in the last {days} days
              </CardDescription>
            </div>
            <Tabs value={view} onValueChange={setView}>
              <TabsList className="h-8">
                <TabsTrigger value="chart" className="px-2 text-xs">
                  Chart
                </TabsTrigger>
                <TabsTrigger value="table" className="px-2 text-xs">
                  Table
                </TabsTrigger>
              </TabsList>
            </Tabs>
          </CardHeader>
          <CardContent data-testid="stats-launches">
            {stats.launches_per_day.length === 0 ? (
              <p className="py-10 text-center text-sm text-muted-foreground">No data for this period.</p>
            ) : view === 'chart' ? (
              <LaunchesChart data={stats.launches_per_day} />
            ) : (
              <div className="max-h-[200px] overflow-auto">
                <LaunchesTable data={stats.launches_per_day} />
              </div>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Top workspaces</CardTitle>
            <CardDescription>By launches in the period.</CardDescription>
          </CardHeader>
          <CardContent data-testid="stats-top-workspaces">
            <TopWorkspaces items={stats.top_workspaces} linkable={can('workspaces.view')} />
          </CardContent>
        </Card>
      </div>

      {(can('hosts.view') || can('hosts.manage')) && <HostsCard />}
    </div>
  );
}

function TopWorkspaces({ items, linkable }: { items: Stats['top_workspaces']; linkable: boolean }) {
  if (items.length === 0) return <p className="text-sm text-muted-foreground">No launches in this period.</p>;
  const max = Math.max(1, ...items.map((w) => w.launches));
  return (
    <ol className="flex flex-col gap-3">
      {items.map((w, i) => (
        <li key={w.workspace_id ?? `${w.workspace_name}-${i}`} className="flex flex-col gap-1">
          <div className="flex items-baseline justify-between gap-2 text-sm">
            {linkable && w.workspace_id ? (
              <Link
                to="/admin/workspaces/$workspaceId"
                params={{ workspaceId: w.workspace_id }}
                className="min-w-0 truncate hover:underline"
              >
                {w.workspace_name}
              </Link>
            ) : (
              <span className="min-w-0 truncate">{w.workspace_name}</span>
            )}
            <span className="shrink-0 font-medium tabular-nums">{w.launches.toLocaleString()}</span>
          </div>
          <div className="h-2 rounded-full bg-muted" aria-hidden>
            <div
              className="h-full rounded-full bg-primary"
              style={{ width: `${Math.max(2, (w.launches / max) * 100)}%` }}
            />
          </div>
        </li>
      ))}
    </ol>
  );
}
