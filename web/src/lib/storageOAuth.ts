import { useRouter } from '@tanstack/react-router';
import { useEffect } from 'react';
import { toast } from './toast';

/**
 * The storage OAuth callback returns to the page that started a Connect with
 * `?storage=connected` or `?storage=error&storage_error=…`. Shows the outcome
 * once and replaces the URL with `path` (without the query).
 */
export function useStorageOAuthResult(path: string): void {
  const router = useRouter();
  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const result = params.get('storage');
    if (!result) return;
    if (result === 'connected') {
      toast.success('Account connected. Sessions mount the storage from their next start.');
    } else {
      const reason = params.get('storage_error');
      toast.error(`The account was not connected${reason ? `: ${reason}` : '.'}`);
    }
    router.history.replace(path);
  }, [router, path]);
}
