import { Link, useNavigate, useParams } from '@tanstack/react-router';
import { Trash2 } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useDeleteRecording, useRecording } from '@/api/recordings';
import { BackLink } from '@/components/BackLink';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { FullPageSpinner } from '@/components/ui/spinner';
import { useCan } from '@/lib/auth';
import { usePageTitle } from '@/lib/branding';
import { toast } from '@/lib/toast';
import { formatBytes, formatDateTime } from '@/lib/utils';
import {
  formatClock,
  RecordingDownloadButton,
  RecordingNote,
  RecordingPlayer,
  RecordingStatusBadge,
} from './recordings/recordingUi';

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[8rem_1fr] gap-2 py-1.5 text-sm">
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-words">{children}</dd>
    </div>
  );
}

export function RecordingDetailPage() {
  const { recordingId } = useParams({ strict: false }) as { recordingId: string };
  const recording = useRecording(recordingId);
  const del = useDeleteRecording();
  const can = useCan();
  const navigate = useNavigate();
  const [deleting, setDeleting] = useState(false);
  const r = recording.data;
  usePageTitle(r ? `Recording ${r.username} · ${r.workspace_name}` : 'Recording');

  if (!r) {
    return (
      <div>
        <BackLink to="/admin/recordings">Recordings</BackLink>
        {recording.error ? (
          <ErrorAlert error={recording.error} onRetry={() => void recording.refetch()} />
        ) : (
          <FullPageSpinner />
        )}
      </div>
    );
  }

  const canDelete = can('recordings.manage') && r.status !== 'deleted' && r.status !== 'recording';

  return (
    <div data-testid="recording-detail" data-status={r.status}>
      <BackLink to="/admin/recordings">Recordings</BackLink>
      <PageHeader
        title={
          <span className="flex flex-wrap items-center gap-3">
            <span className="min-w-0 truncate">
              {r.workspace_name} <span className="font-normal text-muted-foreground">· {r.username}</span>
            </span>
            <RecordingStatusBadge status={r.status} />
          </span>
        }
        description={`Started ${formatDateTime(r.started_at)}${r.seq > 1 ? ` · segment ${r.seq}` : ''}`}
        actions={
          <>
            <RecordingDownloadButton recording={r} />
            {can('recordings.manage') && (
              <Button
                variant="destructive"
                disabled={!canDelete}
                title={r.status === 'recording' ? 'Still recording' : undefined}
                onClick={() => setDeleting(true)}
                data-testid="recording-delete"
              >
                <Trash2 aria-hidden />
                Delete
              </Button>
            )}
          </>
        }
      />
      <div className="grid gap-6 lg:grid-cols-[2fr_1fr]">
        <div className="flex flex-col gap-3">
          <RecordingPlayer recording={r} />
          <RecordingNote />
        </div>
        <Card>
          <CardHeader>
            <CardTitle>Details</CardTitle>
          </CardHeader>
          <CardContent>
            <dl className="divide-y" data-testid="recording-info">
              <Row label="Session">
                {can('sessions.view') ? (
                  <Link
                    to="/admin/sessions/$sessionId"
                    params={{ sessionId: r.session_id }}
                    className="font-mono text-xs hover:underline"
                  >
                    {r.session_id}
                  </Link>
                ) : (
                  <code className="text-xs">{r.session_id}</code>
                )}
              </Row>
              <Row label="User">{r.username || '—'}</Row>
              <Row label="Workspace">{r.workspace_name}</Row>
              <Row label="Segment">{r.seq}</Row>
              <Row label="Started">{formatDateTime(r.started_at)}</Row>
              <Row label="Ended">{r.ended_at ? formatDateTime(r.ended_at) : '—'}</Row>
              <Row label="Duration">{r.duration_ms > 0 ? formatClock(r.duration_ms) : '—'}</Row>
              <Row label="Resolution">{r.width > 0 ? `${r.width} × ${r.height}` : '—'}</Row>
              <Row label="Frames">{r.frames.toLocaleString()}</Row>
              <Row label="Size">{r.size_bytes > 0 ? formatBytes(r.size_bytes) : '—'}</Row>
              <Row label="Stored">{r.storage === 's3' ? 'S3 bucket' : 'Local disk'}</Row>
              <Row label="Expires">
                {r.status === 'deleted' ? '—' : r.expires_at ? formatDateTime(r.expires_at) : 'Never'}
              </Row>
              {r.deleted_at && <Row label="Deleted">{formatDateTime(r.deleted_at)}</Row>}
              {r.error && (
                <Row label="Error">
                  <span className="text-destructive">{r.error}</span>
                </Row>
              )}
            </dl>
          </CardContent>
        </Card>
      </div>
      <ConfirmDialog
        open={deleting}
        onOpenChange={setDeleting}
        title="Delete this recording?"
        description="The video file is deleted now. Its record stays, marked deleted, and the deletion is audited. This cannot be undone."
        confirmLabel="Delete recording"
        onConfirm={async () => {
          await del.mutateAsync(r.id);
          toast.success('Recording deleted.');
          void navigate({ to: '/admin/recordings' });
        }}
      />
    </div>
  );
}
