import { Video } from 'lucide-react';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';

/** Tells the user, before and while launching, that the session is recorded. */
export function RecordingNotice({ className }: { className?: string }) {
  return (
    <Alert variant="warning" className={className} data-testid="launch-recording-notice">
      <AlertTitle className="flex items-center gap-1.5">
        <Video className="size-4" aria-hidden />
        This session is recorded
      </AlertTitle>
      <AlertDescription>
        Everything shown on the screen is recorded as video (no sound) and can be reviewed by administrators.
      </AlertDescription>
    </Alert>
  );
}
