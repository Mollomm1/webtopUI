import { Filter, Route } from 'lucide-react';
import type { Session } from '@/api/types';
import { Badge } from '@/components/ui/badge';

/** Red dot + "Recorded": the session's screen is recorded. */
export function RecordedBadge({ className }: { className?: string }) {
  return (
    <Badge
      variant="outline"
      className={className}
      title="This session's screen is recorded (video, no sound)"
      data-testid="session-recorded"
    >
      <span className="size-1.5 rounded-full bg-destructive" aria-hidden />
      Recorded
    </Badge>
  );
}

/** Recorded / Filtered / egress gateway badges of a session. Renders nothing when none applies. */
export function SessionNetworkBadges({ session }: { session: Session }) {
  return (
    <>
      {session.recording_notice && <RecordedBadge />}
      {session.web_filtered && (
        <Badge variant="secondary" title="Web traffic goes through a web filter" data-testid="session-filtered">
          <Filter aria-hidden />
          Filtered
        </Badge>
      )}
      {session.egress_gateway && (
        <Badge
          variant="secondary"
          className="max-w-40"
          title={`Internet traffic leaves through ${session.egress_gateway}`}
          data-testid="session-egress"
        >
          <Route aria-hidden />
          <span className="truncate">{session.egress_gateway}</span>
        </Badge>
      )}
    </>
  );
}
