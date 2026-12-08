import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, setCsrfToken, settleApiCall, unwrap, unwrapResult, unwrapVoid } from './client';
import { qk } from './keys';
import { signInLocally, signOutLocally } from './queryClient';
import type { Info, Me } from './types';

export function useInfo() {
  return useQuery({
    queryKey: qk.info,
    queryFn: () => unwrap(api.GET('/info')),
    staleTime: Infinity,
  });
}

async function fetchMe(): Promise<Me | null> {
  const result = await settleApiCall(api.GET('/auth/me'));
  if (result.response.status === 401) {
    setCsrfToken(null);
    return null;
  }
  const me = unwrapResult(result);
  setCsrfToken(me.csrf_token);
  return me;
}

/** The signed-in user, or null when signed out. */
export function useMe(enabled = true) {
  return useQuery({
    queryKey: qk.me,
    queryFn: fetchMe,
    enabled,
    staleTime: 30_000,
  });
}

export function useLogin() {
  return useMutation({
    mutationFn: (body: { username: string; password: string }) => unwrap(api.POST('/auth/login', { body })),
    onSuccess: signInLocally,
    meta: { silent: true },
  });
}

export function useSetup() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { setup_token: string; username: string; password: string }) =>
      unwrap(api.POST('/setup', { body })),
    onSuccess: (me) => {
      qc.setQueryData<Info>(qk.info, (old) => (old ? { ...old, setup_required: false } : old));
      signInLocally(me);
    },
    meta: { silent: true },
  });
}

export function useLogout() {
  return useMutation({
    mutationFn: () => unwrapVoid(api.POST('/auth/logout')),
    // Sign out locally even if the server call failed.
    onSettled: signOutLocally,
    meta: { silent: true },
  });
}

export function useChangePassword() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: { current_password: string; new_password: string }) =>
      unwrapVoid(api.POST('/auth/password', { body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: qk.me }),
    meta: { silent: true },
  });
}
