import { useEffect } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { FullPageSpinner } from '@/components/ui/spinner';

/** A same-site path to continue to, or null for anything else (open redirects). */
export function safeNext(raw: string | null): string | null {
  if (!raw || !raw.startsWith('/') || raw.startsWith('//') || raw.startsWith('/\\')) return null;
  return raw;
}

/** Where to continue after signing in: `?next=` on /login, else the current page. */
export function currentNext(): string {
  const loc = window.location;
  if (loc.pathname === '/login') return safeNext(new URLSearchParams(loc.search).get('next')) ?? '/';
  return `${loc.pathname}${loc.search}${loc.hash}`;
}

/**
 * `/login?next=…`: the AuthGate already showed the login form; once signed in,
 * continue to `next`. Paths the manager serves itself (`/s/<id>/` in path
 * routing mode) need a full page load; so do targets with a #fragment (share
 * links), which must reach the page intact. The rest are SPA routes.
 */
export function LoginRedirectPage() {
  const navigate = useNavigate();
  useEffect(() => {
    const next = safeNext(new URLSearchParams(window.location.search).get('next'));
    if (next?.startsWith('/s/') || next?.includes('#')) {
      window.location.replace(next);
    } else {
      void navigate({ to: next ?? '/', replace: true });
    }
  }, [navigate]);
  return <FullPageSpinner />;
}
