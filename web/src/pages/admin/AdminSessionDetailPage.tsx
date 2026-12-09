import { useParams } from '@tanstack/react-router';
import { Eye, ImageDown, MousePointer2, Square } from 'lucide-react';
import { useState } from 'react';
import { useAdminSession, useTerminateSession } from '@/api/admin';
import type { ShareMode } from '@/api/types';
import { BackLink } from '@/components/BackLink';
import { BannerAlert } from '@/components/BannerAlert';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { SessionStateBadge } from '@/components/SessionStateBadge';
import { WorkspaceThumb } from '@/components/WorkspaceThumb';
import { Button } from '@/components/ui/button';
import { FullPageSpinner } from '@/components/ui/spinner';
import { useCan } from '@/lib/auth';
import { usePageTitle } from '@/lib/branding';
import { isEnding } from '@/lib/sessionState';
import { toast } from '@/lib/toast';
import { EventsCard, ParticipantsCard, ResolvedPolicyCard, SessionInfoCard } from './sessions/SessionDetailCards';
import { SaveAsImageDialog } from './sessions/SaveAsImageDialog';
import { SessionRecordingsCard } from './sessions/SessionRecordingsCard';
import { ShadowDialog } from './sessions/ShadowDialog';

export function AdminSessionDetailPage() {
  const { sessionId } = useParams({ strict: false }) as { sessionId: string };
  const detail = useAdminSession(sessionId);
  const terminate = useTerminateSession();
  const can = useCan();
  const [shadowMode, setShadowMode] = useState<ShareMode | null>(null);
  const [terminating, setTerminating] = useState(false);
  const [saving, setSaving] = useState(false);
  usePageTitle(detail.data ? `Session ${detail.data.session.username} · ${detail.data.session.workspace_name}` : 'Session');

  if (!detail.data) {
    return (
      <div>
        <BackLink to="/admin/sessions">Sessions</BackLink>
        {detail.error ? <ErrorAlert error={detail.error} onRetry={() => void detail.refetch()} /> : <FullPageSpinner />}
      </div>
    );
  }

  const { session: s, participants, events, recordings = [] } = detail.data;
  const live = s.state === 'ready';
  const canShadow = can('sessions.shadow') && live;
  const canCommit = can('sessions.exec') && can('workspaces.manage');
  const hasContainer = s.state === 'ready' || s.state === 'paused' || s.state === 'stopped';

  return (
    <div>
      <BackLink to="/admin/sessions">Sessions</BackLink>
      <PageHeader
        title={
          <span className="flex items-center gap-3">
            <WorkspaceThumb src={s.thumbnail_url} className="size-8 rounded-md" />
            <span className="min-w-0 truncate">
              {s.workspace_name} <span className="font-normal text-muted-foreground">· {s.username}</span>
            </span>
            <SessionStateBadge state={s.state} />
          </span>
        }
        actions={
          <>
            {can('sessions.shadow') && (
              <>
                <Button
                  variant="outline"
                  disabled={!canShadow}
                  title={live ? 'Watch without interacting' : 'Only running sessions can be viewed'}
                  onClick={() => setShadowMode('view')}
                  data-testid="shadow-view"
                >
                  <Eye aria-hidden />
                  View
                </Button>
                <Button
                  variant="outline"
                  disabled={!canShadow}
                  title={live ? 'Use keyboard and mouse in the session' : 'Only running sessions can be taken over'}
                  onClick={() => setShadowMode('control')}
                  data-testid="shadow-control"
                >
                  <MousePointer2 aria-hidden />
                  Take over
                </Button>
              </>
            )}
            {canCommit && (
              <Button
                variant="outline"
                disabled={!hasContainer}
                title={hasContainer ? 'Save the container as a new image' : 'The session has no container any more'}
                onClick={() => setSaving(true)}
                data-testid="session-save-image"
              >
                <ImageDown aria-hidden />
                Save as image
              </Button>
            )}
            {can('sessions.manage') && (
              <Button
                variant="destructive"
                disabled={isEnding(s.state)}
                onClick={() => setTerminating(true)}
                data-testid="session-terminate"
              >
                <Square aria-hidden />
                Terminate
              </Button>
            )}
          </>
        }
      />
      {s.banner?.text && <BannerAlert banner={s.banner} className="mb-4" />}
      <div className="grid gap-6 lg:grid-cols-2">
        <SessionInfoCard session={s} />
        <ResolvedPolicyCard policy={s.policy} />
        <div className="lg:col-span-2">
          <ParticipantsCard sessionId={s.id} participants={participants} />
        </div>
        {can('recordings.view') && (s.recording || recordings.length > 0) && (
          <div className="lg:col-span-2">
            <SessionRecordingsCard recordings={recordings} recorded={s.recording} />
          </div>
        )}
        <div className="lg:col-span-2">
          <EventsCard events={events} />
        </div>
      </div>
      <ShadowDialog session={s} mode={shadowMode} onClose={() => setShadowMode(null)} />
      {canCommit && <SaveAsImageDialog session={s} open={saving} onOpenChange={setSaving} />}
      <ConfirmDialog
        open={terminating}
        onOpenChange={setTerminating}
        title="Terminate this session?"
        description={`${s.workspace_name} of ${s.username} is destroyed. Unsaved work is lost.`}
        confirmLabel="Terminate"
        onConfirm={async () => {
          await terminate.mutateAsync(s.id);
          toast.success('Session terminating.');
        }}
      />
    </div>
  );
}
