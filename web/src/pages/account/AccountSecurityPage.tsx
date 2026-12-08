import { KeyRound } from 'lucide-react';
import { useState } from 'react';
import { MfaSettings } from '@/components/account/MfaSettings';
import { ChangePasswordForm } from '@/components/ChangePasswordForm';
import { PageHeader } from '@/components/PageHeader';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Dialog, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { useAuth } from '@/lib/auth';
import { usePageTitle } from '@/lib/branding';
import { toast } from '@/lib/toast';

const REALM_LABELS = { local: 'Local account', oidc: 'OpenID Connect', saml: 'SAML', ldap: 'LDAP' } as const;

export function AccountSecurityPage() {
  usePageTitle('Security');
  const { user } = useAuth().me;
  const [changing, setChanging] = useState(false);
  const isLocal = user.realm === 'local';

  return (
    <div className="mx-auto max-w-3xl">
      <PageHeader title="Security" description="Two-factor authentication and your password." />
      <div className="flex flex-col gap-6">
        <section className="flex flex-col gap-3">
          <h2 className="text-lg font-semibold">Two-factor authentication</h2>
          <MfaSettings />
        </section>

        <Card>
          <CardHeader>
            <CardTitle>Sign-in</CardTitle>
            <CardDescription>
              {isLocal
                ? 'Your password is stored by this server.'
                : `You sign in through ${user.provider_name ?? 'an external provider'}; change your password there.`}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-wrap items-center gap-3">
            <Badge variant="outline">{REALM_LABELS[user.realm] ?? user.realm}</Badge>
            {user.provider_name && <Badge variant="secondary">{user.provider_name}</Badge>}
            {isLocal && (
              <Button variant="outline" size="sm" className="ml-auto" onClick={() => setChanging(true)} data-testid="change-password">
                <KeyRound aria-hidden />
                Change password
              </Button>
            )}
          </CardContent>
        </Card>
      </div>

      <Dialog open={changing} onOpenChange={setChanging}>
        <DialogHeader>
          <DialogTitle>Change password</DialogTitle>
          <DialogDescription>Other devices may need to sign in again.</DialogDescription>
        </DialogHeader>
        <ChangePasswordForm
          onCancel={() => setChanging(false)}
          onDone={() => {
            setChanging(false);
            toast.success('Password changed.');
          }}
        />
      </Dialog>
    </div>
  );
}
