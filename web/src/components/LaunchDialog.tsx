import { useNavigate } from '@tanstack/react-router';
import { Check, Circle, Loader2 } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { errorMessage, isApiError } from '@/api/errors';
import { launchRequest, useCreateSession, useSession, type LaunchExtras } from '@/api/sessions';
import type { CatalogItem, SessionState } from '@/api/types';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { isTransitional, LAUNCH_STEPS, STATE_LABELS } from '@/lib/sessionState';
import { cn } from '@/lib/utils';
import { NoHostRejections } from './NoHostRejections';
import { RecordingNotice } from './RecordingNotice';
import { WorkspaceThumb } from './WorkspaceThumb';

interface LaunchState {
  workspace: CatalogItem;
  sessionId?: string;
  error?: unknown;
}

/**
 * Launch flow: POST /sessions, then a progress dialog that polls the session
 * until it is ready and opens the embedded view.
 */
export function useLauncher() {
  const create = useCreateSession();
  const [state, setState] = useState<LaunchState | null>(null);

  const launch = (workspace: CatalogItem, extras?: LaunchExtras) => {
    setState({ workspace });
    const sameLaunch = (cur: LaunchState | null) => cur?.workspace.id === workspace.id && !cur.sessionId;
    create.mutate(launchRequest(workspace.id, extras), {
      onSuccess: (s) => setState((cur) => (cur && sameLaunch(cur) ? { ...cur, sessionId: s.id } : cur)),
      onError: (error) => setState((cur) => (cur && sameLaunch(cur) ? { ...cur, error } : cur)),
    });
  };

  const dialog = (
    <Dialog open={!!state} onOpenChange={(open) => !open && setState(null)}>
      {state && <LaunchProgress state={state} onClose={() => setState(null)} />}
    </Dialog>
  );

  const launchingId = state && !state.sessionId && !state.error ? state.workspace.id : null;
  return { launch, dialog, launchingId };
}

function launchErrorText(error: unknown): { title: string; text: string } {
  if (isApiError(error, 409, 'profile_in_use')) {
    return { title: 'Already running', text: errorMessage(error) };
  }
  if (isApiError(error, 409, 'max_sessions')) {
    return {
      title: 'Session limit reached',
      text: `${errorMessage(error)} Delete one of your running sessions, then launch again.`,
    };
  }
  if (isApiError(error, 409, 'image_not_ready')) {
    return { title: 'Workspace not installed yet', text: errorMessage(error) };
  }
  if (isApiError(error, 503, 'no_host')) {
    return {
      title: 'No host can run this session',
      text: error.rejections?.length
        ? `${errorMessage(error)} Try again later or ask an administrator. Why each host refused:`
        : `${errorMessage(error)} Try again later or ask an administrator.`,
    };
  }
  if (isApiError(error, 403, 'usage_limit')) {
    return {
      title: 'Usage limit reached',
      text: `${errorMessage(error)} New sessions can be launched again when the limit resets; the dashboard shows when.`,
    };
  }
  return { title: 'Could not launch the workspace', text: errorMessage(error) };
}

function LaunchProgress({ state, onClose }: { state: LaunchState; onClose: () => void }) {
  const navigate = useNavigate();
  const session = useSession(state.sessionId, {
    refetchInterval: (s) => (!s || isTransitional(s.state) ? 1_000 : false),
  });
  const s = session.data;
  const current: SessionState = state.error ? 'error' : (s?.state ?? 'requested');
  const opened = useRef(false);

  useEffect(() => {
    if (s?.state === 'ready' && !opened.current) {
      opened.current = true;
      onClose();
      void navigate({ to: '/sessions/$id', params: { id: s.id } });
    }
  }, [s?.state, s?.id, navigate, onClose]);

  const failed = current === 'error' || current === 'terminated' || current === 'terminating';
  const stepIndex = LAUNCH_STEPS.indexOf(current);
  const createError = state.error ? launchErrorText(state.error) : null;
  const runningId = isApiError(state.error, 409, 'profile_in_use') ? state.error.sessionId : undefined;

  return (
    <div data-testid="launch-progress" data-state={current} data-session-id={state.sessionId ?? ''}>
      <DialogHeader>
        <div className="flex items-center gap-3">
          <WorkspaceThumb src={state.workspace.thumbnail_url} family={state.workspace.family} className="size-10" />
          <div className="flex min-w-0 flex-col gap-0.5">
            <DialogTitle className="truncate">Launching {state.workspace.name}</DialogTitle>
            <DialogDescription>
              {failed ? 'The launch did not complete.' : 'Your desktop opens as soon as it is ready.'}
            </DialogDescription>
          </div>
        </div>
      </DialogHeader>

      {state.workspace.recording && !createError && <RecordingNotice className="mb-2" />}

      {!failed && (
        <ol className="flex flex-col gap-2.5 py-2">
          {LAUNCH_STEPS.map((step, i) => {
            const done = i < stepIndex;
            const active = i === stepIndex;
            return (
              <li key={step} className="flex items-center gap-3 text-sm">
                <span
                  className={cn(
                    'flex size-5 items-center justify-center rounded-full border',
                    done && 'border-success bg-success text-white',
                    active && 'border-primary text-primary',
                    !done && !active && 'text-muted-foreground/50',
                  )}
                >
                  {done ? (
                    <Check className="size-3" />
                  ) : active ? (
                    <Loader2 className="size-3 animate-spin" />
                  ) : (
                    <Circle className="size-2 fill-current" />
                  )}
                </span>
                <span className={cn(active ? 'font-medium' : done ? 'text-foreground' : 'text-muted-foreground')}>
                  {STATE_LABELS[step]}
                </span>
              </li>
            );
          })}
        </ol>
      )}

      {createError && (
        <Alert variant="destructive">
          <AlertTitle>{createError.title}</AlertTitle>
          <AlertDescription className="text-foreground/90" data-testid="launch-error" data-code={isApiError(state.error) ? state.error.code : undefined}>
            {createError.text}
            {isApiError(state.error, 503, 'no_host') && <NoHostRejections rejections={state.error.rejections} />}
          </AlertDescription>
        </Alert>
      )}
      {!createError && failed && (
        <Alert variant="destructive">
          <AlertTitle>{current === 'error' ? 'The session failed to start' : 'The session was ended'}</AlertTitle>
          <AlertDescription className="text-foreground/90">
            {s?.error || 'No details were reported. Try launching again or ask an administrator.'}
          </AlertDescription>
        </Alert>
      )}
      {session.error && !failed && (
        <p className="text-xs text-muted-foreground">Status check failed: {errorMessage(session.error)}. Retrying…</p>
      )}

      <DialogFooter>
        {runningId ? (
          <>
            <Button variant="outline" onClick={onClose}>
              Close
            </Button>
            <Button
              data-testid="launch-resume"
              onClick={() => {
                onClose();
                void navigate({ to: '/sessions/$id', params: { id: runningId } });
              }}
            >
              Resume session
            </Button>
          </>
        ) : failed ? (
          <Button onClick={onClose}>Close</Button>
        ) : (
          <Button variant="outline" onClick={onClose} title="The session keeps starting; find it under My sessions">
            Continue in background
          </Button>
        )}
      </DialogFooter>
    </div>
  );
}
