import { cn } from '@/lib/utils';

/** Progress bar. `value` in 0..100; undefined renders an indeterminate bar. */
export function Progress({ value, className }: { value?: number; className?: string }) {
  const pct = value === undefined ? undefined : Math.max(0, Math.min(100, value));
  return (
    <div
      role="progressbar"
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={pct === undefined ? undefined : Math.round(pct)}
      className={cn('relative h-1.5 w-full overflow-hidden rounded-full bg-muted', className)}
    >
      {pct === undefined ? (
        <div className="absolute inset-y-0 w-1/3 animate-pulse rounded-full bg-primary/70" />
      ) : (
        <div className="h-full rounded-full bg-primary transition-[width] duration-500" style={{ width: `${pct}%` }} />
      )}
    </div>
  );
}
