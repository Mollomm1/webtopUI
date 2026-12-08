import { Timer } from 'lucide-react';
import { useNow } from '@/lib/useNow';
import { cn, formatCountdown, formatDateTime } from '@/lib/utils';

/** Live countdown to `at` ("Expires in 12m 03s"). */
export function ExpiresIn({ at, className }: { at: string; className?: string }) {
  const now = useNow(1000);
  const ms = new Date(at).getTime() - now;
  if (Number.isNaN(ms)) return null;
  const soon = ms < 5 * 60_000;
  return (
    <span
      className={cn('inline-flex items-center gap-1 text-xs tabular-nums', soon ? 'text-warning' : 'text-muted-foreground', className)}
      title={`Deleted at ${formatDateTime(at)}`}
    >
      <Timer className="size-3.5" aria-hidden />
      {ms > 0 ? `Expires in ${formatCountdown(ms)}` : 'Expiring…'}
    </span>
  );
}
