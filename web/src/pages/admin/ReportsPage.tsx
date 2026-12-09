import { Download, RefreshCw } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import type { ReportPeriod } from '@/api/keys';
import {
  reportCsvUrl,
  useConcurrencyReport,
  useUsageReport,
  type ConcurrencyBucket,
  type UsageGroupBy,
} from '@/api/reports';
import type { ConcurrencyReport, UsageReport } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { PageHeader } from '@/components/PageHeader';
import { buttonVariants, Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { formatDateTime } from '@/lib/utils';
import { bucketLabel, ConcurrencyChart, ConcurrencyTable } from './reports/ConcurrencyChart';

const PRESETS = [7, 30, 90] as const;
type Preset = (typeof PRESETS)[number] | 'custom';

/** The last `days` days up to now (rounded to the minute, so the query key is stable). */
function presetPeriod(days: number): ReportPeriod {
  const to = new Date();
  to.setSeconds(0, 0);
  const from = new Date(to.getTime() - days * 24 * 3600 * 1000);
  return { from: from.toISOString(), to: to.toISOString() };
}

/** ISO → YYYY-MM-DD in local time, for <input type="date">. */
function toDateInput(iso: string): string {
  const d = new Date(iso);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

const dayStart = (date: string) => new Date(`${date}T00:00:00`).toISOString();
const dayEnd = (date: string) => new Date(`${date}T23:59:59.999`).toISOString();

const GROUP_LABELS: Record<UsageGroupBy, string> = {
  user: 'User',
  workspace: 'Workspace',
  image: 'Image',
  group: 'Group',
  day: 'Day',
};

/** Running time as hours with one decimal ("12.5"). */
const hours = (seconds: number) => (seconds / 3600).toLocaleString(undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 });

export function ReportsPage() {
  const [preset, setPreset] = useState<Preset>(30);
  const [period, setPeriod] = useState<ReportPeriod>(() => presetPeriod(30));
  const [tab, setTab] = useState('usage');

  const choosePreset = (p: Preset) => {
    setPreset(p);
    if (p !== 'custom') setPeriod(presetPeriod(p));
  };
  const setDay = (which: 'from' | 'to', date: string) => {
    if (!date) return;
    setPeriod((cur) => ({ ...cur, [which]: which === 'from' ? dayStart(date) : dayEnd(date) }));
  };

  return (
    <div>
      <PageHeader
        title="Reports"
        description="Running time counts while sessions are ready (not paused or stopped), clipped to the period."
        actions={
          <Button
            variant="outline"
            onClick={() => preset !== 'custom' && setPeriod(presetPeriod(preset))}
            disabled={preset === 'custom'}
            title="Move the period up to now"
            data-testid="reports-refresh"
          >
            <RefreshCw aria-hidden />
            Refresh
          </Button>
        }
      />
      <div className="mb-6 flex flex-wrap items-end gap-3">
        <FormField label="Period" htmlFor="report-period">
          <Select
            id="report-period"
            value={String(preset)}
            onChange={(e) => choosePreset(e.target.value === 'custom' ? 'custom' : (Number(e.target.value) as Preset))}
            wrapperClassName="w-44"
            data-testid="report-period"
          >
            {PRESETS.map((d) => (
              <option key={d} value={d}>
                Last {d} days
              </option>
            ))}
            <option value="custom">Custom…</option>
          </Select>
        </FormField>
        {preset === 'custom' && (
          <>
            <FormField label="From" htmlFor="report-from">
              <Input
                id="report-from"
                type="date"
                value={toDateInput(period.from)}
                max={toDateInput(period.to)}
                onChange={(e) => setDay('from', e.target.value)}
                data-testid="report-from"
              />
            </FormField>
            <FormField label="To" htmlFor="report-to">
              <Input
                id="report-to"
                type="date"
                value={toDateInput(period.to)}
                min={toDateInput(period.from)}
                onChange={(e) => setDay('to', e.target.value)}
                data-testid="report-to"
              />
            </FormField>
          </>
        )}
        <p className="pb-2 text-xs text-muted-foreground">
          {formatDateTime(period.from)} – {formatDateTime(period.to)}
        </p>
      </div>
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
          <TabsTrigger value="usage" data-testid="tab-usage">
            Usage
          </TabsTrigger>
          <TabsTrigger value="concurrency" data-testid="tab-concurrency">
            Concurrency
          </TabsTrigger>
        </TabsList>
        <TabsContent value="usage">
          <UsageTab period={period} />
        </TabsContent>
        <TabsContent value="concurrency">
          <ConcurrencyTab period={period} />
        </TabsContent>
      </Tabs>
    </div>
  );
}

function CsvLink({ href, testId }: { href: string; testId: string }) {
  return (
    <a href={href} download className={buttonVariants({ variant: 'outline' })} data-testid={testId}>
      <Download aria-hidden />
      Download CSV
    </a>
  );
}

function UsageTab({ period }: { period: ReportPeriod }) {
  const [groupBy, setGroupBy] = useState<UsageGroupBy>('user');
  const report = useUsageReport({ ...period, group_by: groupBy });
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <FormField label="Group by" htmlFor="usage-group-by">
          <Select
            id="usage-group-by"
            value={groupBy}
            onChange={(e) => setGroupBy(e.target.value as UsageGroupBy)}
            wrapperClassName="w-44"
            data-testid="usage-group-by"
          >
            {(Object.keys(GROUP_LABELS) as UsageGroupBy[]).map((g) => (
              <option key={g} value={g}>
                {GROUP_LABELS[g]}
              </option>
            ))}
          </Select>
        </FormField>
        <CsvLink href={reportCsvUrl('usage', { ...period, group_by: groupBy })} testId="usage-csv" />
      </div>
      {report.error ? (
        <ErrorAlert error={report.error} onRetry={() => void report.refetch()} />
      ) : !report.data ? (
        <FullPageSpinner />
      ) : (
        <UsageTable report={report.data} groupBy={groupBy} stale={report.isPlaceholderData} />
      )}
    </div>
  );
}

function UsageTable({ report, groupBy, stale }: { report: UsageReport; groupBy: UsageGroupBy; stale: boolean }) {
  const rows = [...report.rows].sort((a, b) =>
    groupBy === 'day' ? a.key.localeCompare(b.key) : b.seconds - a.seconds || a.label.localeCompare(b.label),
  );
  const max = Math.max(1, ...rows.map((r) => r.seconds));
  return (
    <>
      <div className="grid gap-4 sm:grid-cols-2">
        <Tile label="Running time" value={`${hours(report.total_seconds)} h`} testId="usage-total-hours" />
        <Tile label="Sessions" value={report.total_sessions.toLocaleString()} testId="usage-total-sessions" />
      </div>
      <Table className={stale ? 'opacity-60' : undefined} data-testid="usage-table">
        <TableHeader>
          <TableRow>
            <TableHead>{GROUP_LABELS[groupBy]}</TableHead>
            <TableHead className="w-1/3">Hours</TableHead>
            <TableHead className="text-right">Sessions</TableHead>
            <TableHead className="text-right">Users</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.length === 0 && <TableEmpty colSpan={4}>No running time in this period.</TableEmpty>}
          {rows.map((r) => (
            <TableRow key={r.key} data-testid="usage-row" data-key={r.key}>
              <TableCell className="max-w-80 truncate" title={r.key}>
                {groupBy === 'image' ? <code className="text-xs">{r.label || r.key}</code> : r.label || r.key}
              </TableCell>
              <TableCell>
                <div className="flex items-center gap-3">
                  <span className="w-14 shrink-0 text-right tabular-nums">{hours(r.seconds)}</span>
                  <div className="h-2 flex-1 rounded-full bg-muted" aria-hidden>
                    <div
                      className="h-full rounded-full bg-primary"
                      style={{ width: `${Math.max(r.seconds > 0 ? 1 : 0, (r.seconds / max) * 100)}%` }}
                    />
                  </div>
                </div>
              </TableCell>
              <TableCell className="text-right tabular-nums">{r.sessions.toLocaleString()}</TableCell>
              <TableCell className="text-right tabular-nums">{r.users.toLocaleString()}</TableCell>
            </TableRow>
          ))}
          {rows.length > 0 && (
            <TableRow className="bg-muted/40 font-medium hover:bg-muted/40">
              <TableCell>Total</TableCell>
              <TableCell>
                <span className="inline-block w-14 text-right tabular-nums">{hours(report.total_seconds)}</span>
              </TableCell>
              <TableCell className="text-right tabular-nums">{report.total_sessions.toLocaleString()}</TableCell>
              <TableCell />
            </TableRow>
          )}
        </TableBody>
      </Table>
    </>
  );
}

function Tile({ label, value, sub, testId }: { label: string; value: string; sub?: ReactNode; testId: string }) {
  return (
    <Card data-testid={testId}>
      <CardContent className="flex flex-col gap-1 py-4">
        <span className="text-sm text-muted-foreground">{label}</span>
        <span className="text-3xl font-semibold tracking-tight tabular-nums">{value}</span>
        {sub && <span className="text-xs text-muted-foreground">{sub}</span>}
      </CardContent>
    </Card>
  );
}

function ConcurrencyTab({ period }: { period: ReportPeriod }) {
  const [bucket, setBucket] = useState<ConcurrencyBucket>('hour');
  const report = useConcurrencyReport({ ...period, bucket });
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <FormField label="Resolution" htmlFor="concurrency-bucket">
          <Select
            id="concurrency-bucket"
            value={bucket}
            onChange={(e) => setBucket(e.target.value as ConcurrencyBucket)}
            wrapperClassName="w-44"
            data-testid="concurrency-bucket"
          >
            <option value="hour">Per hour</option>
            <option value="day">Per day</option>
          </Select>
        </FormField>
        <CsvLink href={reportCsvUrl('concurrency', { ...period, bucket })} testId="concurrency-csv" />
      </div>
      {report.error ? (
        <ErrorAlert error={report.error} onRetry={() => void report.refetch()} />
      ) : !report.data ? (
        <FullPageSpinner />
      ) : (
        <ConcurrencyBody report={report.data} stale={report.isPlaceholderData} />
      )}
    </div>
  );
}

function ConcurrencyBody({ report, stale }: { report: ConcurrencyReport; stale: boolean }) {
  const [view, setView] = useState('chart');
  const points = report.points;
  const avg = points.length ? points.reduce((n, p) => n + p.avg, 0) / points.length : 0;
  return (
    <div className={stale ? 'flex flex-col gap-4 opacity-60' : 'flex flex-col gap-4'}>
      <div className="grid gap-4 sm:grid-cols-2">
        <Tile
          label="Peak concurrent sessions"
          value={report.peak.toLocaleString()}
          sub={report.peak_at ? `at ${bucketLabel(report.peak_at, 'hour')}` : 'No sessions in this period'}
          testId="concurrency-peak"
        />
        <Tile
          label="Average running sessions"
          value={avg.toLocaleString(undefined, { maximumFractionDigits: 1 })}
          sub={`over ${points.length.toLocaleString()} ${report.bucket === 'hour' ? 'hours' : 'days'}`}
          testId="concurrency-average"
        />
      </div>
      <Card>
        <CardHeader className="flex-row items-start justify-between gap-3">
          <div className="flex flex-col gap-1">
            <CardTitle>Running sessions</CardTitle>
            <CardDescription>Peak and average per {report.bucket === 'hour' ? 'hour' : 'day'}.</CardDescription>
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
        <CardContent data-testid="concurrency-chart">
          {points.length === 0 ? (
            <p className="py-10 text-center text-sm text-muted-foreground">No data for this period.</p>
          ) : view === 'chart' ? (
            <ConcurrencyChart report={report} />
          ) : (
            <div className="max-h-[260px] overflow-auto">
              <ConcurrencyTable report={report} />
            </div>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
