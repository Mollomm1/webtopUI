import { Link } from '@tanstack/react-router';
import { Download, Info, Loader2, Play } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { playRecording, useDownloadRecording } from '@/api/recordings';
import type { Recording, RecordingStatus } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Badge, type BadgeVariant } from '@/components/ui/badge';
import { Button, type ButtonProps } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { useCan } from '@/lib/auth';
import { cn, formatDateTime } from '@/lib/utils';

const STATUS: Record<RecordingStatus, { label: string; variant: BadgeVariant }> = {
  recording: { label: 'Recording', variant: 'info' },
  processing: { label: 'Processing', variant: 'warning' },
  available: { label: 'Available', variant: 'success' },
  failed: { label: 'Failed', variant: 'destructive' },
  deleted: { label: 'Deleted', variant: 'secondary' },
};

export function RecordingStatusBadge({ status, title }: { status: RecordingStatus; title?: string }) {
  const s = STATUS[status] ?? { label: status, variant: 'outline' as const };
  return (
    <Badge variant={s.variant} title={title} data-testid="recording-status" data-status={status}>
      {status === 'recording' && <span className="size-1.5 animate-pulse rounded-full bg-current" aria-hidden />}
      {status === 'processing' && <Loader2 className="animate-spin" aria-hidden />}
      {s.label}
    </Badge>
  );
}

export const RECORDING_STATUSES = Object.keys(STATUS) as RecordingStatus[];
export const recordingStatusLabel = (s: RecordingStatus) => STATUS[s]?.label ?? s;

/** "1:02:03" or "4:05" for a duration in milliseconds. */
export function formatClock(ms: number): string {
  const total = Math.max(0, Math.round(ms / 1000));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const pad = (n: number) => String(n).padStart(2, '0');
  return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`;
}

/** What a recording contains, shown next to every player. */
export function RecordingNote({ className }: { className?: string }) {
  return (
    <Alert variant="info" className={className}>
      <AlertDescription>
        Recordings are video only (no sound) and capture only screen changes: a still screen adds few frames. Every
        playback and download is written to the audit log.
      </AlertDescription>
    </Alert>
  );
}

/**
 * HTML5 player. The (audited) play link is requested only when the viewer
 * presses Play; it works for an hour for this login.
 */
export function RecordingPlayer({ recording, className }: { recording: Recording; className?: string }) {
  const [url, setUrl] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const playable = recording.status === 'available';

  const start = async () => {
    setLoading(true);
    setError(null);
    try {
      setUrl(await playRecording(recording.id));
    } catch (err) {
      setError(err);
    } finally {
      setLoading(false);
    }
  };

  const aspect = recording.width > 0 && recording.height > 0 ? `${recording.width} / ${recording.height}` : '16 / 9';

  if (url) {
    return (
      <video
        key={url}
        src={url}
        controls
        autoPlay
        playsInline
        preload="metadata"
        style={{ aspectRatio: aspect }}
        className={cn('w-full rounded-lg bg-black', className)}
        onError={() => {
          setUrl(null);
          setError(new Error('The video could not be played. The link may have expired; press Play again.'));
        }}
        data-testid="recording-video"
      />
    );
  }
  return (
    <div
      style={{ aspectRatio: aspect }}
      className={cn('flex w-full flex-col items-center justify-center gap-3 rounded-lg bg-muted p-4 text-center', className)}
      data-testid="recording-player"
    >
      {playable ? (
        <Button onClick={() => void start()} loading={loading} data-testid="recording-play">
          {!loading && <Play aria-hidden />}
          Play recording
        </Button>
      ) : (
        <p className="text-sm text-muted-foreground">
          {recording.status === 'recording'
            ? 'Still recording. The video can be played once this segment ends and is processed.'
            : recording.status === 'processing'
              ? 'Processing. The video can be played in a moment.'
              : recording.status === 'deleted'
                ? `The video was deleted${recording.deleted_at ? ` on ${formatDateTime(recording.deleted_at)}` : ''}.`
                : `The recording failed${recording.error ? `: ${recording.error}` : '.'}`}
        </p>
      )}
      <ErrorAlert error={error} className="max-w-md text-left" />
    </div>
  );
}

/** Download button, for callers with recordings.download. */
export function RecordingDownloadButton({
  recording,
  ...props
}: { recording: Recording } & Omit<ButtonProps, 'onClick'>) {
  const download = useDownloadRecording();
  const can = useCan();
  if (!can('recordings.download')) return null;
  const busy = download.isPending && download.variables === recording.id;
  return (
    <Button
      variant="outline"
      disabled={recording.status !== 'available'}
      loading={busy}
      onClick={() => download.mutate(recording.id)}
      title={recording.status === 'available' ? 'Download the MP4 file (audited)' : 'Not available'}
      data-testid="recording-download"
      {...props}
    >
      {!busy && <Download aria-hidden />}
      Download
    </Button>
  );
}

export function RecordingPlayerDialog({ recording, onClose }: { recording: Recording | null; onClose: () => void }) {
  return (
    <Dialog open={!!recording} onOpenChange={(o) => !o && onClose()} className="max-w-4xl">
      {recording && (
        <div className="flex flex-col gap-3">
          <DialogHeader>
            <DialogTitle>
              {recording.workspace_name} · {recording.username}
            </DialogTitle>
            <DialogDescription>
              Segment {recording.seq}, started {formatDateTime(recording.started_at)}
              {recording.duration_ms > 0 ? ` · ${formatClock(recording.duration_ms)}` : ''}
            </DialogDescription>
          </DialogHeader>
          <RecordingPlayer recording={recording} />
          <div className="flex items-center justify-between gap-2">
            <p className="flex items-center gap-1 text-xs text-muted-foreground">
              <Info className="size-3.5" aria-hidden />
              Video only, no sound. Playback is audited.
            </p>
            <RecordingDownloadButton recording={recording} size="sm" />
          </div>
        </div>
      )}
    </Dialog>
  );
}

/** Recordings / Storage tabs under one title. */
export function RecordingsHeader({ description, actions }: { description: ReactNode; actions?: ReactNode }) {
  const can = useCan();
  const showStorage = can('recordings.manage') || can('settings.view');
  const tab =
    'inline-flex h-full shrink-0 items-center justify-center rounded-md px-3 text-sm font-medium whitespace-nowrap transition-colors outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50';
  const active = { className: 'bg-card text-foreground shadow-sm', 'aria-current': 'page' as const };
  return (
    <>
      <PageHeader title="Recordings" description={description} actions={actions} />
      {showStorage && (
        <nav
          aria-label="Recordings"
          className="mb-6 inline-flex h-9 w-fit items-center rounded-lg bg-muted p-1 text-muted-foreground"
        >
          <Link
            to="/admin/recordings"
            activeOptions={{ exact: true }}
            className={tab}
            activeProps={active}
            data-testid="recordings-tab-list"
          >
            Recordings
          </Link>
          <Link to="/admin/recordings/storage" className={tab} activeProps={active} data-testid="recordings-tab-storage">
            Storage
          </Link>
        </nav>
      )}
    </>
  );
}
