import { MutationCache, QueryClient } from '@tanstack/react-query';
import { toast } from '@/lib/toast';
import { setCsrfToken, setUnauthorizedHandler } from './client';
import { ApiError, errorMessage } from './errors';
import { qk } from './keys';
import type { Me } from './types';

declare module '@tanstack/react-query' {
  interface Register {
    mutationMeta: {
      /** The caller shows the error itself (inline Alert); skip the global toast. */
      silent?: boolean;
    };
  }
}

export const queryClient = new QueryClient({
  mutationCache: new MutationCache({
    onError: (error, _variables, _result, mutation) => {
      if (mutation.meta?.silent) return;
      if (error instanceof ApiError && error.status === 401) return; // handled by the login redirect
      toast.error(errorMessage(error));
    },
  }),
  defaultOptions: {
    queries: {
      staleTime: 5_000,
      retry: (failureCount, error) => {
        if (error instanceof ApiError && error.status >= 400 && error.status < 500) return false;
        return failureCount < 2;
      },
    },
    mutations: { retry: false },
  },
});

function dropUserData() {
  queryClient.removeQueries({
    predicate: (q) => q.queryKey[0] !== qk.info[0] && q.queryKey[0] !== qk.me[0],
  });
}

/** Forget everything about the current user and show the login page. */
export function signOutLocally(): void {
  setCsrfToken(null);
  dropUserData();
  queryClient.setQueryData<Me | null>(qk.me, null);
}

/** Store a fresh login (from /auth/login or /setup). */
export function signInLocally(me: Me): void {
  setCsrfToken(me.csrf_token);
  dropUserData();
  queryClient.setQueryData<Me | null>(qk.me, me);
}

setUnauthorizedHandler(() => {
  if (queryClient.getQueryData<Me | null>(qk.me)) signOutLocally();
});
