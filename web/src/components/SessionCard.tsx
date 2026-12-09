import { useNavigate } from '@tanstack/react-router';
import { Eye, ExternalLink, Maximize2, MousePointer2, Pause, Play, Power, Share2, Square, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useDeleteSession, useSessionAction, type SessionAction } from '@/api/sessions';
import type { Session } from '@/api/types';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { openSessionInNewTab } from '@/lib/openSession';
import { isEnding } from '@/lib/sessionState';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative } from '@/lib/utils';
import { BannerAlert } from './BannerAlert';
import { ConfirmDialog } from './ConfirmDialog';
import { ExpiresIn } from './ExpiresIn';
import { RecordedBadge, SessionNetworkBadges } from './SessionBadges';
import { SessionPreview } from './SessionPreview';
import { SessionStateBadge } from './SessionStateBadge';
import { ShareDialog } from './ShareDialog';
import { WorkspaceThumb } from './WorkspaceThumb';

const ACTION_DONE: Record<SessionAction, string> = {
  stop: 'Stopping the session…',
  start: 'Starting the session…',
  pause: 'Session paused.',
  resume: 'Session resumed.',
};

function IconAction({
  label,
  onClick,
  loading,
  disabled,
  testId,
  children,
}: {
  label: string;
  onClick: () => void;
  loading?: boolean;
  disabled?: boolean;
  testId: string;
  children: React.ReactNode;
}) {
  return (
    <Button
      size="icon-sm"
      variant="ghost"
      onClick={onClick}
      loading={loading}
      disabled={disabled}
      title={label}
      aria-label={label}
      data-testid={testId}
    >
      {!loading && children}
    </Button>
  );
}

/** One of my sessions on the dashboard. */
export function SessionCard({ session }: { session: Session }) {
  const navigate = useNavigate();
  const del = useDeleteSession();
  const act = useSessionAction();
  const now = useNow(30_000);
  const [confirming, setConfirming] = useState(false);
  const [sharing, setSharing] = useState(false);
  const { state } = session;
  const ready = state === 'ready';
  const ending = isEnding(state);
  const busy = (a: SessionAction) => act.isPending && act.variables?.id === session.id && act.variables.action === a;
  const run = (action: SessionAction) =>
    act.mutate({ id: session.id, action }, { onSuccess: () => toast.success(ACTION_DONE[action]) });
  const open = () => void navigate({ to: '/sessions/$id', params: { id: session.id } });

  return (
    <Card data-testid="session-card" data-session-id={session.id} data-state={state}>
      <SessionPreview session={session} onOpen={open} />
      <div className="flex gap-4 p-4">
        <WorkspaceThumb src={session.thumbnail_url} className="size-14" />
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="truncate font-medium" title={session.workspace_name}>
              {session.workspace_name}
            </h3>
            <SessionStateBadge state={state} />
            {session.shares_active > 0 && (
              <Badge variant="info" title="Active shares">
                <Share2 aria-hidden />
                {session.shares_active}
              </Badge>
            )}
          </div>
          {(session.recording_notice || session.web_filtered || session.egress_gateway) && (
            <div className="flex flex-wrap gap-1">
              <SessionNetworkBadges session={session} />
            </div>
          )}
          <p className="text-xs text-muted-foreground" title={formatDateTime(session.created_at)}>
            Started {formatRelative(session.created_at, now)}
          </p>
          {session.expires_at && !ending && <ExpiresIn at={session.expires_at} />}
          {state === 'error' && session.error && <p className="text-xs break-words text-destructive">{session.error}</p>}
        </div>
      </div>
      {session.banner?.text && <BannerAlert banner={session.banner} compact className="mx-4 mb-3" />}
      <div className="mt-auto flex flex-wrap items-center gap-2 border-t px-4 py-3">
        {state === 'paused' ? (
          <Button size="sm" onClick={() => run('resume')} loading={busy('resume')} data-testid="session-resume">
            {!busy('resume') && <Play aria-hidden />}
            Resume
          </Button>
        ) : state === 'stopped' ? (
          <Button size="sm" onClick={() => run('start')} loading={busy('start')} data-testid="session-start">
            {!busy('start') && <Power aria-hidden />}
            Start
          </Button>
        ) : (
          <>
            <Button size="sm" disabled={!ready} onClick={open} data-testid="session-open-embedded">
              <Maximize2 aria-hidden />
              Open here
            </Button>
            <Button
              size="sm"
              variant="outline"
              disabled={!ready}
              onClick={() => openSessionInNewTab(session.id)}
              data-testid="session-open-tab"
            >
              <ExternalLink aria-hidden />
              New tab
            </Button>
          </>
        )}
        <div className="ml-auto flex items-center gap-0.5">
          {session.can_share && ready && (
            <IconAction label="Share" onClick={() => setSharing(true)} testId="session-share">
              <Share2 />
            </IconAction>
          )}
          {ready && (
            <IconAction label="Pause" onClick={() => run('pause')} loading={busy('pause')} testId="session-pause">
              <Pause />
            </IconAction>
          )}
          {(ready || state === 'paused') && (
            <IconAction label="Stop" onClick={() => run('stop')} loading={busy('stop')} testId="session-stop">
              <Square />
            </IconAction>
          )}
          <Button
            size="sm"
            variant="ghost"
            className="text-destructive hover:bg-destructive/10 hover:text-destructive"
            disabled={ending}
            onClick={() => setConfirming(true)}
            data-testid="session-delete"
          >
            <Trash2 aria-hidden />
            Delete
          </Button>
        </div>
      </div>
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={`Delete ${session.workspace_name}?`}
        description="The session's container is destroyed. Anything not saved to a persistent profile is lost."
        confirmLabel="Delete session"
        onConfirm={async () => {
          await del.mutateAsync(session.id);
          toast.success('Session deleted.');
        }}
      />
      <ShareDialog session={session} open={sharing} onOpenChange={setSharing} />
    </Card>
  );
}

/** A session another user shared with me. */
export function SharedSessionCard({ session }: { session: Session }) {
  const navigate = useNavigate();
  const ready = session.state === 'ready';
  const viewer = session.access === 'viewer';
  const open = () => void navigate({ to: '/sessions/$id', params: { id: session.id } });
  return (
    <Card data-testid="shared-session-card" data-session-id={session.id} data-state={session.state}>
      <SessionPreview session={session} onOpen={open} />
      <div className="flex gap-4 p-4">
        <WorkspaceThumb src={session.thumbnail_url} className="size-14" />
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="truncate font-medium" title={session.workspace_name}>
              {session.workspace_name}
            </h3>
            <SessionStateBadge state={session.state} />
          </div>
          <p className="text-xs text-muted-foreground">Shared by {session.username}</p>
          <div className="flex flex-wrap gap-1">
            <Badge variant={viewer ? 'secondary' : 'warning'}>
              {viewer ? <Eye aria-hidden /> : <MousePointer2 aria-hidden />}
              {viewer ? 'View only' : 'View and control'}
            </Badge>
            {session.recording_notice && <RecordedBadge />}
          </div>
        </div>
      </div>
      <div className="mt-auto flex flex-wrap items-center gap-2 border-t px-4 py-3">
        <Button
          size="sm"
          disabled={!ready}
          title={ready ? undefined : 'The owner has not started this session'}
          onClick={open}
          data-testid="shared-session-open"
        >
          <Maximize2 aria-hidden />
          Open
        </Button>
      </div>
    </Card>
  );
}
