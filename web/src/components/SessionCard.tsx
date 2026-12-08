import { useNavigate } from '@tanstack/react-router';
import { ExternalLink, Maximize2, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useDeleteSession } from '@/api/sessions';
import type { Session } from '@/api/types';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { openSessionInNewTab } from '@/lib/openSession';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative } from '@/lib/utils';
import { ConfirmDialog } from './ConfirmDialog';
import { ExpiresIn } from './ExpiresIn';
import { SessionStateBadge } from './SessionStateBadge';
import { WorkspaceThumb } from './WorkspaceThumb';

export function SessionCard({ session }: { session: Session }) {
  const navigate = useNavigate();
  const del = useDeleteSession();
  const now = useNow(30_000);
  const [confirming, setConfirming] = useState(false);
  const ready = session.state === 'ready';
  const ending = session.state === 'terminating' || session.state === 'terminated';

  return (
    <Card data-testid="session-card" data-session-id={session.id} data-state={session.state}>
      <div className="flex gap-4 p-4">
        <WorkspaceThumb src={session.thumbnail_url} className="size-14" />
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="truncate font-medium" title={session.workspace_name}>
              {session.workspace_name}
            </h3>
            <SessionStateBadge state={session.state} />
          </div>
          <p className="text-xs text-muted-foreground" title={formatDateTime(session.created_at)}>
            Started {formatRelative(session.created_at, now)}
          </p>
          {session.expires_at && !ending && <ExpiresIn at={session.expires_at} />}
          {session.state === 'error' && session.error && (
            <p className="text-xs break-words text-destructive">{session.error}</p>
          )}
        </div>
      </div>
      <div className="mt-auto flex flex-wrap items-center gap-2 border-t px-4 py-3">
        <Button
          size="sm"
          disabled={!ready}
          onClick={() => void navigate({ to: '/sessions/$id', params: { id: session.id } })}
          data-testid="session-open-embedded"
        >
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
        <Button
          size="sm"
          variant="ghost"
          className="ml-auto text-destructive hover:bg-destructive/10 hover:text-destructive"
          disabled={ending}
          onClick={() => setConfirming(true)}
          data-testid="session-delete"
        >
          <Trash2 aria-hidden />
          Delete
        </Button>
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
    </Card>
  );
}
