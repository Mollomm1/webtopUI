import { Eye, Fullscreen, Link2Off, MousePointer2, RefreshCw } from 'lucide-react';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { errorMessage, isApiError } from '@/api/errors';
import { redeemShare } from '@/api/sessions';
import type { ShareRedeemed } from '@/api/types';
import { BrandMark } from '@/components/BrandMark';
import { ErrorAlert } from '@/components/ErrorAlert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { usePageTitle } from '@/lib/branding';
import { IFRAME_ALLOW } from './SessionViewPage';

type RedeemState =
  | { key: number; status: 'ok'; data: ShareRedeemed }
  | { key: number; status: 'error'; error: unknown }
  | { key: number; status: 'login' };

/** Redeems the share token from the URL fragment; `retry()` asks for a fresh desktop URL. */
function useRedeem(token: string) {
  const [attempt, setAttempt] = useState(0);
  const [state, setState] = useState<RedeemState | null>(null);

  useEffect(() => {
    if (!token) return;
    const ctrl = new AbortController();
    redeemShare(token, ctrl.signal).then(
      (data) => setState({ key: attempt, status: 'ok', data }),
      (error: unknown) => {
        if (ctrl.signal.aborted) return;
        if (isApiError(error, 401, 'login_required')) setState({ key: attempt, status: 'login' });
        else setState({ key: attempt, status: 'error', error });
      },
    );
    return () => ctrl.abort();
  }, [token, attempt]);

  return { state: state?.key === attempt ? state : null, retry: () => setAttempt((a) => a + 1) };
}

function Centered({ children }: { children: ReactNode }) {
  return <div className="flex h-full flex-col items-center justify-center gap-3 p-6 text-center">{children}</div>;
}

/**
 * `/share#<token>`: public landing page of a share link. The token stays in
 * the fragment so it never reaches server logs. Links that need a login send
 * the visitor through /login and back here.
 */
export function SharePage() {
  const [token] = useState(() => decodeURIComponent(window.location.hash.replace(/^#/, '')));
  const { state, retry } = useRedeem(token);
  const frameRef = useRef<HTMLIFrameElement>(null);
  const data = state?.status === 'ok' ? state.data : null;
  usePageTitle(data ? `${data.workspace_name} (shared)` : 'Shared session');

  useEffect(() => {
    if (state?.status === 'login') {
      window.location.replace(`/login?next=${encodeURIComponent(`/share#${token}`)}`);
    }
  }, [state, token]);

  let body: ReactNode;
  if (!token) {
    body = (
      <Centered>
        <Link2Off className="size-10 text-muted-foreground" aria-hidden />
        <h1 className="text-lg font-semibold">Incomplete link</h1>
        <p className="max-w-md text-sm text-muted-foreground">This share link is missing its key. Copy the whole link and try again.</p>
      </Centered>
    );
  } else if (!state || state.status === 'login') {
    body = (
      <Centered>
        <Spinner label={state?.status === 'login' ? 'Redirecting to sign-in…' : 'Opening the shared desktop…'} />
      </Centered>
    );
  } else if (state.status === 'error') {
    const gone = isApiError(state.error, 404);
    body = (
      <Centered>
        <Link2Off className="size-10 text-muted-foreground" aria-hidden />
        <h1 className="text-lg font-semibold">{gone ? 'This link no longer works' : 'Could not open the desktop'}</h1>
        {gone ? (
          <p className="max-w-md text-sm text-muted-foreground">
            It was revoked, has expired, or the session ended. Ask the person who shared it for a new link.
          </p>
        ) : (
          <ErrorAlert error={new Error(errorMessage(state.error))} className="max-w-md text-left" />
        )}
        {!gone && <Button onClick={retry}>Try again</Button>}
      </Centered>
    );
  } else {
    body = (
      <iframe
        ref={frameRef}
        src={state.data.url}
        title={state.data.workspace_name}
        allow={IFRAME_ALLOW}
        allowFullScreen
        className="absolute inset-0 size-full border-0 bg-black"
        data-testid="share-frame"
      />
    );
  }

  return (
    <div className="flex h-dvh flex-col bg-background" data-testid="share-page">
      <header className="flex h-11 shrink-0 items-center gap-3 border-b bg-card px-3">
        <BrandMark className="text-sm [&>span:first-child]:size-7" />
        {data && (
          <>
            <span className="h-5 w-px bg-border" aria-hidden />
            <span className="min-w-0 truncate text-sm font-medium">{data.workspace_name}</span>
            <span className="hidden text-xs text-muted-foreground sm:inline">shared by {data.owner}</span>
            <Badge variant={data.mode === 'control' ? 'warning' : 'secondary'}>
              {data.mode === 'control' ? <MousePointer2 aria-hidden /> : <Eye aria-hidden />}
              {data.mode === 'control' ? 'View and control' : 'View only'}
            </Badge>
          </>
        )}
        <div className="ml-auto flex items-center gap-1">
          <Button
            size="sm"
            variant="ghost"
            disabled={!data}
            onClick={() => void frameRef.current?.requestFullscreen?.()}
            title="Full screen"
            aria-label="Full screen"
          >
            <Fullscreen aria-hidden />
          </Button>
          <Button size="sm" variant="ghost" disabled={!state} onClick={retry} title="Reconnect" aria-label="Reconnect">
            <RefreshCw aria-hidden />
          </Button>
        </div>
      </header>
      <div className="relative min-h-0 flex-1">{body}</div>
    </div>
  );
}
