import type { ReactNode } from 'react';
import { useInfo, useMe } from '@/api/auth';
import type { Info } from '@/api/types';
import { FullPageSpinner } from '@/components/ui/spinner';
import { AuthContext } from '@/lib/auth';
import { ForcedPasswordChangePage } from '@/pages/ForcedPasswordChangePage';
import { LoginPage } from '@/pages/LoginPage';
import { MfaEnrollPage } from '@/pages/MfaEnrollPage';
import { SetupPage } from '@/pages/SetupPage';
import { ErrorAlert } from './ErrorAlert';

function GateError({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  return (
    <div className="mx-auto flex min-h-full max-w-md items-center px-4">
      <ErrorAlert error={error} title="Cannot reach webtopUI" onRetry={onRetry} />
    </div>
  );
}

/**
 * Decides what an unauthenticated visitor sees (setup, login, forced password
 * change, forced 2FA enrolment) and renders `children` only for a fully
 * signed-in user.
 */
export function AuthGate({ children }: { children: ReactNode }) {
  const info = useInfo();
  if (!info.data) {
    if (info.isError) return <GateError error={info.error} onRetry={() => void info.refetch()} />;
    return <FullPageSpinner />;
  }
  if (info.data.setup_required) return <SetupPage info={info.data} />;
  return <SignedIn info={info.data}>{children}</SignedIn>;
}

function SignedIn({ info, children }: { info: Info; children: ReactNode }) {
  const me = useMe();
  if (me.data === undefined) {
    if (me.isError) return <GateError error={me.error} onRetry={() => void me.refetch()} />;
    return <FullPageSpinner />;
  }
  if (me.data === null) return <LoginPage />;
  if (me.data.user.must_change_password) return <ForcedPasswordChangePage username={me.data.user.username} />;
  if (me.data.mfa_enroll_required) return <MfaEnrollPage username={me.data.user.username} />;
  return <AuthContext.Provider value={{ me: me.data, info }}>{children}</AuthContext.Provider>;
}
