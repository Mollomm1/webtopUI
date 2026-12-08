import { useQueryClient } from '@tanstack/react-query';
import { Link, useNavigate, useParams } from '@tanstack/react-router';
import { ArrowLeft, ExternalLink, Fullscreen, MonitorX, RefreshCw, Trash2 } from 'lucide-react';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { errorMessage, isApiError } from '@/api/errors';
import { qk } from '@/api/keys';
import { connectSession, keepaliveSession, useDeleteSession, useSession } from '@/api/sessions';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { ExpiresIn } from '@/components/ExpiresIn';
import { SessionStateBadge } from '@/components/SessionStateBadge';
import { WorkspaceThumb } from '@/components/WorkspaceThumb';
import { Button, buttonVariants } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { isTransitional, STATE_LABELS } from '@/lib/sessionState';
import { openSessionInNewTab } from '@/lib/openSession';
import { toast } from '@/lib/toast';

const IFRAME_ALLOW =
  'clipboard-read; clipboard-write; autoplay; fullscreen; microphone; camera; gamepad; display-capture; keyboard-map';

const KEEPALIVE_MS = 60_000;

/** Fetches a fresh one-time connect URL whenever `enabled` turns on or retry() is called. */
function useConnectUrl(id: string, enabled: boolean) {
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{ key: string; url?: string; error?: unknown } | null>(null);
  const key = `${id}#${attempt}`;

  useEffect(() => {
    if (!enabled) return;
    const ctrl = new AbortController();
    connectSession(id, ctrl.signal).then(
      (url) => setResult({ key, url }),
      (error: unknown) => {
        if (!ctrl.signal.aborted) setResult({ key, error });
      },
    );
    return () => ctrl.abort();
  }, [id, enabled, key]);

  const current = enabled && result?.key === key ? result : null;
  return {
    url: current?.url ?? null,
    error: current?.error ?? null,
    retry: () => setAttempt((a) => a + 1),
  };
}

/** POST /sessions/{id}/keepalive now and every 60 s while mounted and enabled. */
function useKeepalive(id: string, enabled: boolean) {
  const qc = useQueryClient();
  useEffect(() => {
    if (!enabled) return;
    const tick = () => {
      keepaliveSession(id).then(
        (s) => qc.setQueryData(qk.session(id), s),
        () => {},
      );
    };
    tick();
    const t = window.setInterval(tick, KEEPALIVE_MS);
    return () => window.clearInterval(t);
  }, [id, enabled, qc]);
}

function Message({ icon, title, children }: { icon?: ReactNode; title: ReactNode; children?: ReactNode }) {
  return (
    <div className="flex h-full flex-col items-center justify-center gap-3 p-6 text-center">
      {icon}
      <h2 className="text-lg font-semibold">{title}</h2>
      {children}
    </div>
  );
}

export function SessionViewPage() {
  const { id } = useParams({ strict: false }) as { id: string };
  const navigate = useNavigate();
  const session = useSession(id, {
    refetchInterval: (s) => (!s || isTransitional(s.state) ? 2_000 : s.state === 'ready' ? 10_000 : false),
  });
  const s = session.data;
  const ready = s?.state === 'ready';
  const connect = useConnectUrl(id, ready);
  useKeepalive(id, ready);
  const del = useDeleteSession();
  const [confirming, setConfirming] = useState(false);
  const frameRef = useRef<HTMLIFrameElement>(null);

  useEffect(() => {
    document.title = s ? `${s.workspace_name} · webtopUI` : 'Session · webtopUI';
    return () => {
      document.title = 'webtopUI';
    };
  }, [s]);

  let body: ReactNode;
  if (!s) {
    body = session.error ? (
      <Message icon={<MonitorX className="size-10 text-muted-foreground" />} title="Session unavailable">
        <p className="max-w-md text-sm text-muted-foreground">
          {isApiError(session.error, 404) ? 'This session does not exist or has already ended.' : errorMessage(session.error)}
        </p>
        <Link to="/" className={buttonVariants({ variant: 'outline' })}>
          Back to dashboard
        </Link>
      </Message>
    ) : (
      <Message title={<Spinner label="Loading session…" />} />
    );
  } else if (ready) {
    body = connect.url ? (
      <iframe
        ref={frameRef}
        src={connect.url}
        title={s.workspace_name}
        allow={IFRAME_ALLOW}
        allowFullScreen
        className="absolute inset-0 size-full border-0 bg-black"
        data-testid="session-frame"
      />
    ) : connect.error ? (
      <Message title="Could not connect">
        <ErrorAlert error={connect.error} className="max-w-md text-left" />
        <Button onClick={connect.retry}>Try again</Button>
      </Message>
    ) : (
      <Message title={<Spinner label="Connecting…" />} />
    );
  } else if (isTransitional(s.state) && s.state !== 'terminating') {
    body = (
      <Message title={<Spinner label={`${STATE_LABELS[s.state]}…`} />}>
        <p className="text-sm text-muted-foreground">Your desktop opens here as soon as it is ready.</p>
      </Message>
    );
  } else {
    body = (
      <Message
        icon={<MonitorX className="size-10 text-muted-foreground" />}
        title={s.state === 'error' ? 'The session failed' : 'This session has ended'}
      >
        {s.error && <p className="max-w-md text-sm break-words text-destructive">{s.error}</p>}
        <Link to="/" className={buttonVariants({ variant: 'outline' })}>
          Back to dashboard
        </Link>
      </Message>
    );
  }

  return (
    <div className="flex h-dvh flex-col bg-background">
      <header className="flex h-11 shrink-0 items-center gap-2 border-b bg-card px-2">
        <Link to="/" className={buttonVariants({ variant: 'ghost', size: 'sm' })} data-testid="session-view-back">
          <ArrowLeft aria-hidden />
          <span className="hidden sm:inline">Dashboard</span>
        </Link>
        <span className="h-5 w-px bg-border" aria-hidden />
        {s && <WorkspaceThumb src={s.thumbnail_url} className="size-6 rounded-md" />}
        <span className="min-w-0 truncate text-sm font-medium">{s?.workspace_name ?? 'Session'}</span>
        {s && <SessionStateBadge state={s.state} />}
        {s?.expires_at && ready && <ExpiresIn at={s.expires_at} className="hidden md:inline-flex" />}
        <div className="ml-auto flex items-center gap-1">
          <Button
            size="sm"
            variant="ghost"
            disabled={!connect.url}
            onClick={() => void frameRef.current?.requestFullscreen?.()}
            title="Full screen"
            aria-label="Full screen"
          >
            <Fullscreen aria-hidden />
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={!ready}
            onClick={connect.retry}
            title="Reconnect"
            aria-label="Reconnect"
          >
            <RefreshCw aria-hidden />
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={!ready}
            onClick={() => openSessionInNewTab(id)}
            data-testid="session-view-open-tab"
          >
            <ExternalLink aria-hidden />
            <span className="hidden sm:inline">Open in new tab</span>
          </Button>
          <Button
            size="sm"
            variant="ghost"
            className="text-destructive hover:bg-destructive/10 hover:text-destructive"
            disabled={!s || s.state === 'terminating' || s.state === 'terminated'}
            onClick={() => setConfirming(true)}
            data-testid="session-view-delete"
          >
            <Trash2 aria-hidden />
            <span className="hidden sm:inline">Delete session</span>
          </Button>
        </div>
      </header>
      <div className="relative min-h-0 flex-1">{body}</div>
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title="Delete this session?"
        description="The session's container is destroyed. Anything not saved to a persistent profile is lost."
        confirmLabel="Delete session"
        onConfirm={async () => {
          await del.mutateAsync(id);
          toast.success('Session deleted.');
          void navigate({ to: '/' });
        }}
      />
    </div>
  );
}
