import { useLogout } from '@/api/auth';
import { AuthLayout } from '@/components/AuthLayout';
import { ChangePasswordForm } from '@/components/ChangePasswordForm';
import { Button } from '@/components/ui/button';
import { toast } from '@/lib/toast';

export function ForcedPasswordChangePage({ username }: { username: string }) {
  const logout = useLogout();
  return (
    <AuthLayout
      title="Choose a new password"
      description={`You must change the password of ${username} before continuing.`}
      footer={
        <Button variant="link" size="sm" onClick={() => logout.mutate()} data-testid="logout">
          Sign out
        </Button>
      }
    >
      <ChangePasswordForm submitLabel="Save and continue" onDone={() => toast.success('Password changed.')} />
    </AuthLayout>
  );
}
