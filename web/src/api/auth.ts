import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, setCsrfToken, settleApiCall, unwrap, unwrapResult, unwrapVoid } from './client';
import { qk } from './keys';
import { signInLocally, signOutLocally } from './queryClient';
import type { Branding, Info, LoginRequest, Me, MfaVerifyRequest } from './types';

export const DEFAULT_BRANDING: Branding = {
  product_name: 'webtopUI',
  page_title: 'webtopUI',
  logo_url: '',
  primary_color: '',
  login_notice: '',
};

export function useInfo() {
  return useQuery({
    queryKey: qk.info,
    queryFn: () => unwrap(api.GET('/info')),
    staleTime: Infinity,
  });
}

/** Branding from /info, with defaults for empty values (and while loading). */
export function useBranding(): Branding {
  const b = useInfo().data?.branding;
  return {
    product_name: b?.product_name || DEFAULT_BRANDING.product_name,
    page_title: b?.page_title || b?.product_name || DEFAULT_BRANDING.page_title,
    logo_url: b?.logo_url ?? '',
    primary_color: b?.primary_color ?? '',
    login_notice: b?.login_notice ?? '',
  };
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

/** Login. A second factor shows up as ApiError 401 `mfa_required` carrying `mfa`. */
export function useLogin() {
  return useMutation({
    mutationFn: (body: LoginRequest) => unwrap(api.POST('/auth/login', { body })),
    onSuccess: signInLocally,
    meta: { silent: true },
  });
}

export function useVerifyMfa() {
  return useMutation({
    mutationFn: (body: MfaVerifyRequest) => unwrap(api.POST('/auth/mfa', { body })),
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

/** Ends the login. Resolves to the identity provider's logout URL, if any. */
export function useLogout() {
  return useMutation({
    mutationFn: async () => (await unwrap(api.POST('/auth/logout'))).redirect_url ?? null,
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

/** Re-read /auth/me (permissions, MFA enrolment). */
export function useRefreshMe() {
  const qc = useQueryClient();
  return () => qc.invalidateQueries({ queryKey: qk.me });
}
