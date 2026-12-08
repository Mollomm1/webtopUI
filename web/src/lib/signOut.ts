import { useNavigate } from '@tanstack/react-router';
import { useLogout } from '@/api/auth';

/** Sign out, then go to the identity provider's logout page (SSO) or to /login. */
export function useSignOut() {
  const logout = useLogout();
  const navigate = useNavigate();
  return {
    signOut: () =>
      logout.mutate(undefined, {
        onSettled: (redirectUrl) => {
          if (redirectUrl) window.location.assign(redirectUrl);
          else void navigate({ to: '/login' });
        },
      }),
    pending: logout.isPending,
  };
}
