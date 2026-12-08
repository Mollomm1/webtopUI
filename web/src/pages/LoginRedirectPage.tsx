import { useEffect } from 'react';
import { useNavigate } from '@tanstack/react-router';
import { FullPageSpinner } from '@/components/ui/spinner';

/** A same-site path to continue to, or null for anything else (open redirects). */
export function safeNext(raw: string | null): string | null {
  if (!raw || !raw.startsWith('/') || raw.startsWith('//') || raw.startsWith('/\\')) return null;
  return raw;
}

/**
 * `/login?next=…`: the AuthGate already showed the login form; once signed in,
 * continue to `next`. Paths the manager serves itself (`/s/<id>/` in path
 * routing mode) need a full page load, the rest are SPA routes.
 */
export function LoginRedirectPage() {
  const navigate = useNavigate();
  useEffect(() => {
    const next = safeNext(new URLSearchParams(window.location.search).get('next'));
    if (next?.startsWith('/s/')) {
      window.location.replace(next);
    } else {
      void navigate({ to: next ?? '/', replace: true });
    }
  }, [navigate]);
  return <FullPageSpinner />;
}
