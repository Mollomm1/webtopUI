import { MfaSettings } from '@/components/account/MfaSettings';
import { AuthLayout } from '@/components/AuthLayout';
import { Button } from '@/components/ui/button';
import { useSignOut } from '@/lib/signOut';

/** Shown instead of the app while 2FA is required and the user has no second factor. */
export function MfaEnrollPage({ username }: { username: string }) {
  const { signOut } = useSignOut();
  return (
    <AuthLayout
      wide
      title="Set up two-factor authentication"
      description={`Your organization requires a second factor for ${username}. Add an authenticator app or a security key to continue.`}
      footer={
        <Button variant="link" size="sm" onClick={signOut} data-testid="logout">
          Sign out
        </Button>
      }
    >
      <MfaSettings enrolling />
    </AuthLayout>
  );
}
