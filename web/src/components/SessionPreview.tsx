import { useState } from 'react';
import type { Session } from '@/api/types';
import { useNow } from '@/lib/useNow';
import { cn } from '@/lib/utils';

/** The server takes a new screenshot at most every 20 s. */
const REFRESH_MS = 20_000;

/**
 * Live screenshot of a running session (GET /sessions/{id}/thumbnail),
 * refreshed every 20 s. Renders nothing when the session cannot be
 * screenshotted or the image fails, so the card keeps the workspace thumbnail.
 */
export function SessionPreview({
  session,
  onOpen,
  className,
}: {
  session: Session;
  onOpen?: () => void;
  className?: string;
}) {
  const bucket = Math.floor(useNow(REFRESH_MS) / REFRESH_MS);
  const [failedSrc, setFailedSrc] = useState<string | null>(null);
  if (!session.screenshot || session.state !== 'ready') return null;
  const src = `/api/v1/sessions/${encodeURIComponent(session.id)}/thumbnail?t=${bucket}`;
  // A failed shot hides the preview until the next refresh tries again.
  if (failedSrc === src) return null;
  return (
    <button
      type="button"
      onClick={onOpen}
      disabled={!onOpen}
      className={cn(
        'block aspect-video w-full cursor-pointer overflow-hidden rounded-t-xl border-b bg-muted disabled:cursor-default',
        className,
      )}
      title={onOpen ? `Open ${session.workspace_name}` : undefined}
      aria-label={onOpen ? `Open ${session.workspace_name}` : `Screenshot of ${session.workspace_name}`}
      data-testid="session-preview"
    >
      <img
        src={src}
        alt=""
        draggable={false}
        onError={() => setFailedSrc(src)}
        className="size-full object-cover object-top"
      />
    </button>
  );
}
