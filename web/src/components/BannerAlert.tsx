import { AlertOctagon, AlertTriangle, Info, X } from 'lucide-react';
import { useState } from 'react';
import type { Banner, BannerLevel } from '@/api/types';
import { cn } from '@/lib/utils';

const STYLES: Record<BannerLevel, { className: string; icon: typeof Info }> = {
  info: { className: 'border-info/30 bg-info/10 [&>svg]:text-info', icon: Info },
  warning: { className: 'border-warning/40 bg-warning/12 [&>svg]:text-warning', icon: AlertTriangle },
  critical: { className: 'border-destructive/40 bg-destructive/10 [&>svg]:text-destructive', icon: AlertOctagon },
};

/** Workspace banner (catalog cards, session cards, session view). Renders nothing for empty text. */
export function BannerAlert({
  banner,
  compact = false,
  dismissable = false,
  className,
}: {
  banner: Banner | null | undefined;
  compact?: boolean;
  dismissable?: boolean;
  className?: string;
}) {
  const [dismissed, setDismissed] = useState(false);
  if (!banner?.text?.trim() || dismissed) return null;
  const style = STYLES[banner.level] ?? STYLES.info;
  const Icon = style.icon;
  return (
    <div
      role={banner.level === 'critical' ? 'alert' : 'status'}
      data-testid="workspace-banner"
      data-level={banner.level}
      className={cn(
        'flex items-start gap-2 border text-foreground',
        compact ? 'rounded-md px-2.5 py-1.5 text-xs' : 'rounded-lg px-3 py-2 text-sm',
        '[&>svg]:mt-0.5 [&>svg]:shrink-0',
        compact ? '[&>svg]:size-3.5' : '[&>svg]:size-4',
        style.className,
        className,
      )}
    >
      <Icon aria-hidden />
      <p className={cn('min-w-0 flex-1 whitespace-pre-wrap break-words', compact && 'line-clamp-3')}>{banner.text}</p>
      {dismissable && (
        <button
          type="button"
          onClick={() => setDismissed(true)}
          className="cursor-pointer text-muted-foreground hover:text-foreground"
          aria-label="Dismiss"
        >
          <X className="size-4" />
        </button>
      )}
    </div>
  );
}
