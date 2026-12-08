import { Loader2 } from 'lucide-react';
import type { Workspace } from '@/api/types';
import { Badge } from '@/components/ui/badge';
import { Progress } from '@/components/ui/progress';
import { Tooltip } from '@/components/ui/tooltip';
import { formatBytes } from '@/lib/utils';

/** Image status badge, with a progress bar while pulling. */
export function ImageStatusCell({ workspace: w }: { workspace: Workspace }) {
  switch (w.image_status) {
    case 'pulling': {
      const p = w.pull_progress;
      const pct = p && p.total_bytes > 0 ? (p.current_bytes / p.total_bytes) * 100 : undefined;
      return (
        <div className="flex w-44 flex-col gap-1" data-image-status="pulling">
          <Badge variant="info">
            <Loader2 className="animate-spin" aria-hidden />
            Pulling{pct !== undefined ? ` ${Math.floor(pct)}%` : '…'}
          </Badge>
          <Progress value={pct} />
          {p && (
            <span className="truncate text-xs text-muted-foreground" title={p.status}>
              {p.total_bytes > 0 ? `${formatBytes(p.current_bytes)} / ${formatBytes(p.total_bytes)}` : p.status}
            </span>
          )}
        </div>
      );
    }
    case 'ready':
      return (
        <div className="flex flex-wrap gap-1" data-image-status="ready">
          <Badge variant="success">Ready</Badge>
          {w.update_available && (
            <Badge variant="warning" data-testid="update-available">
              Update available
            </Badge>
          )}
        </div>
      );
    case 'error':
      return (
        <Tooltip content={w.image_error || 'Pull failed'}>
          <Badge variant="destructive" data-image-status="error">
            Pull failed
          </Badge>
        </Tooltip>
      );
    case 'missing':
    default:
      return (
        <Badge variant="secondary" data-image-status={w.image_status}>
          Not pulled
        </Badge>
      );
  }
}
