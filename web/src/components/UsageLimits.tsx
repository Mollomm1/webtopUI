import { Hourglass } from 'lucide-react';
import { useMyUsage } from '@/api/reports';
import type { UsageLimit, UsagePeriod, UsageStatus } from '@/api/types';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { useNow } from '@/lib/useNow';
import { cn, formatDateTime, formatRelative } from '@/lib/utils';

const PERIOD_LABELS: Record<UsagePeriod, string> = {
  day: 'Today',
  week: 'This week',
  month: 'This month',
  total: 'In total',
};

/** "45 min", "2.5 h", "12 h". */
export function formatUsageTime(seconds: number): string {
  const s = Math.max(0, seconds);
  if (s < 3600) return `${Math.round(s / 60)} min`;
  const h = s / 3600;
  return `${h.toLocaleString(undefined, { maximumFractionDigits: h < 10 ? 1 : 0 })} h`;
}

const isUsedUp = (l: UsageLimit) => l.limit_seconds > 0 && (l.remaining_seconds ?? 1) <= 0;

/** When launching works again: the last reset of the used-up limits (null: never, a total limit is used up). */
function blockedUntil(usage: UsageStatus): string | null {
  const used = usage.limits.filter(isUsedUp);
  if (used.some((l) => !l.resets_at)) return null;
  return used.map((l) => l.resets_at!).sort((a, b) => b.localeCompare(a))[0] ?? null;
}

function LimitRow({ limit, now }: { limit: UsageLimit; now: number }) {
  const hasLimit = limit.limit_seconds > 0;
  const pct = hasLimit ? Math.min(100, (limit.used_seconds / limit.limit_seconds) * 100) : 0;
  const usedUp = isUsedUp(limit);
  return (
    <li className="flex flex-col gap-1" data-testid="usage-limit" data-period={limit.period} data-used-up={usedUp}>
      <div className="flex items-baseline justify-between gap-2 text-sm">
        <span className="font-medium">{PERIOD_LABELS[limit.period] ?? limit.period}</span>
        <span className="tabular-nums">
          {formatUsageTime(limit.used_seconds)}
          {hasLimit ? (
            <span className="text-muted-foreground"> of {formatUsageTime(limit.limit_seconds)}</span>
          ) : (
            <span className="text-muted-foreground"> · no limit</span>
          )}
        </span>
      </div>
      {hasLimit && (
        <>
          <div
            className="h-1.5 overflow-hidden rounded-full bg-muted"
            role="progressbar"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={Math.round(pct)}
            aria-label={`${PERIOD_LABELS[limit.period]}: ${Math.round(pct)}% used`}
          >
            <div
              className={cn('h-full rounded-full', usedUp ? 'bg-destructive' : pct >= 80 ? 'bg-warning' : 'bg-primary')}
              style={{ width: `${pct}%` }}
            />
          </div>
          <p className="text-xs text-muted-foreground">
            {usedUp ? 'Used up' : `${formatUsageTime(limit.remaining_seconds ?? 0)} left`}
            {limit.resets_at && (
              <span title={formatDateTime(limit.resets_at)}> · resets {formatRelative(limit.resets_at, now)}</span>
            )}
          </p>
        </>
      )}
    </li>
  );
}

/** The limits of a UsageStatus; `all` also lists periods without a limit. */
export function UsageLimitList({ usage, all = false }: { usage: UsageStatus; all?: boolean }) {
  const now = useNow(60_000);
  const limits = usage.limits.filter((l) => all || l.limit_seconds > 0);
  const until = blockedUntil(usage);
  return (
    <div className="flex flex-col gap-3">
      {usage.scope === 'group' && (
        <p className="text-xs text-muted-foreground">
          Shared by every member of {usage.pool ? <strong>{usage.pool}</strong> : 'the group'}.
        </p>
      )}
      <ul className="flex flex-col gap-3">
        {limits.map((l) => (
          <LimitRow key={l.period} limit={l} now={now} />
        ))}
      </ul>
      {usage.exceeded && (
        <Alert variant="destructive" data-testid="usage-exceeded">
          <AlertTitle>Launching is blocked</AlertTitle>
          <AlertDescription className="text-foreground/90">
            A usage limit is used up, so new sessions are refused
            {until ? (
              <>
                {' '}
                until <span title={formatDateTime(until)}>{formatRelative(until, now)}</span>
              </>
            ) : null}
            .{until ? '' : ' Ask an administrator to raise the limit.'}
          </AlertDescription>
        </Alert>
      )}
      <p className="text-xs text-muted-foreground">
        Running time counts while a session is ready, not while it is paused or stopped. Days, weeks and months follow
        the {usage.timezone || 'server'} time zone.
      </p>
    </div>
  );
}

/** Dashboard card with the signed-in user's limits; nothing when no limit applies. */
export function MyUsageCard({ className }: { className?: string }) {
  const usage = useMyUsage();
  const data = usage.data;
  if (!data || !data.limits.some((l) => l.limit_seconds > 0)) return null;
  return (
    <Card className={className} data-testid="my-usage" data-exceeded={data.exceeded}>
      <CardHeader className="pt-4">
        <CardTitle className="flex items-center gap-1.5 text-base">
          <Hourglass className="size-4 text-muted-foreground" aria-hidden />
          Your usage
        </CardTitle>
      </CardHeader>
      <CardContent className="pt-3 pb-4">
        <UsageLimitList usage={data} />
      </CardContent>
    </Card>
  );
}
