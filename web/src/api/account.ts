import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createCredential } from '@/lib/webauthn';
import { api, unwrap, unwrapVoid } from './client';
import { qk } from './keys';

/*
 * Self-service second factors. These hooks refresh /account/mfa only; callers
 * refresh /auth/me (mfa_enroll_required) themselves, after any recovery codes
 * have been shown, so the forced-enrolment screen is not torn down too early.
 */

export function useAccountMfa() {
  return useQuery({ queryKey: qk.account.mfa, queryFn: () => unwrap(api.GET('/account/mfa')) });
}

function useInvalidateMfa() {
  const qc = useQueryClient();
  return () => qc.invalidateQueries({ queryKey: qk.account.mfa });
}

export function useSetupTotp() {
  return useMutation({
    mutationFn: () => unwrap(api.POST('/account/mfa/totp/setup')),
    meta: { silent: true },
  });
}

export function useEnableTotp() {
  const after = useInvalidateMfa();
  return useMutation({
    mutationFn: (body: { setup_token: string; code: string }) =>
      unwrap(api.POST('/account/mfa/totp/enable', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDisableTotp() {
  const after = useInvalidateMfa();
  return useMutation({
    mutationFn: (code: string) => unwrapVoid(api.POST('/account/mfa/totp/disable', { body: { code } })),
    onSuccess: after,
    meta: { silent: true },
  });
}

/** begin → navigator.credentials.create → finish. */
export function useRegisterSecurityKey() {
  const after = useInvalidateMfa();
  return useMutation({
    mutationFn: async (name: string) => {
      const begin = await unwrap(api.POST('/account/mfa/webauthn/register/begin', { body: {} }));
      const credential = await createCredential(begin.options);
      return unwrap(
        api.POST('/account/mfa/webauthn/register/finish', {
          body: { state_token: begin.state_token, name, credential },
        }),
      );
    },
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteSecurityKey() {
  const after = useInvalidateMfa();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/account/mfa/webauthn/{id}', { params: { path: { id } } })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useRegenerateRecoveryCodes() {
  const after = useInvalidateMfa();
  return useMutation({
    mutationFn: async () => (await unwrap(api.POST('/account/mfa/recovery-codes'))).recovery_codes,
    onSuccess: after,
    meta: { silent: true },
  });
}
