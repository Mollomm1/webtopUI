import { KeyRound, LifeBuoy, Plus, ShieldCheck, Smartphone, Trash2 } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import {
  useAccountMfa,
  useDeleteSecurityKey,
  useRegenerateRecoveryCodes,
  useSetupTotp,
} from '@/api/account';
import { useRefreshMe } from '@/api/auth';
import { isApiError } from '@/api/errors';
import type { TotpSetup, WebAuthnCredential } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative } from '@/lib/utils';
import { webAuthnSupported } from '@/lib/webauthn';
import { AddSecurityKeyDialog } from './AddSecurityKeyDialog';
import { RecoveryCodesDialog } from './RecoveryCodesDialog';
import { TotpDisableDialog, TotpSetupDialog } from './TotpDialogs';

function FactorRow({
  icon,
  title,
  description,
  status,
  actions,
  children,
  testId,
}: {
  icon: ReactNode;
  title: string;
  description: string;
  status?: ReactNode;
  actions?: ReactNode;
  children?: ReactNode;
  testId: string;
}) {
  return (
    <section className="flex flex-col gap-3 rounded-xl border bg-card p-4" data-testid={testId}>
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start">
        <span className="flex size-9 shrink-0 items-center justify-center rounded-lg bg-muted text-muted-foreground [&_svg]:size-4.5">
          {icon}
        </span>
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="font-medium">{title}</h3>
            {status}
          </div>
          <p className="text-sm text-muted-foreground">{description}</p>
        </div>
        {actions && <div className="flex shrink-0 flex-wrap gap-2">{actions}</div>}
      </div>
      {children}
    </section>
  );
}

/** "This is your last factor" conflicts become a friendlier message. */
function lastFactorError(err: unknown): unknown {
  if (isApiError(err, 409, 'mfa_required')) {
    return new Error('Two-factor authentication is required for your account. Add another factor before removing this one.');
  }
  return err;
}

/**
 * Self-service second factors: authenticator app, security keys, recovery
 * codes. `enrolling`: shown on the forced enrolment screen.
 */
export function MfaSettings({ enrolling = false }: { enrolling?: boolean }) {
  const mfa = useAccountMfa();
  const refreshMe = useRefreshMe();
  const setupTotp = useSetupTotp();
  const deleteKey = useDeleteSecurityKey();
  const regenerate = useRegenerateRecoveryCodes();
  const now = useNow(60_000);

  const [totpSetup, setTotpSetup] = useState<TotpSetup | null>(null);
  const [disablingTotp, setDisablingTotp] = useState(false);
  const [addingKey, setAddingKey] = useState(false);
  const [removingKey, setRemovingKey] = useState<WebAuthnCredential | null>(null);
  const [confirmRegenerate, setConfirmRegenerate] = useState(false);
  const [codes, setCodes] = useState<string[] | null>(null);

  // /auth/me is refreshed only after new recovery codes were acknowledged: on the
  // forced enrolment screen it switches to the app and would hide the codes.
  const factorAdded = (recoveryCodes: string[] | null) => {
    if (recoveryCodes?.length) setCodes(recoveryCodes);
    else void refreshMe();
  };

  if (mfa.isPending) return <Spinner label="Loading…" />;
  if (mfa.error) return <ErrorAlert error={mfa.error} onRetry={() => void mfa.refetch()} />;
  const status = mfa.data;
  const keys = status.webauthn;
  const anyFactor = status.totp || keys.length > 0;
  const canWebAuthn = webAuthnSupported();

  return (
    <div className="flex flex-col gap-4" data-testid="mfa-settings">
      {!enrolling && (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <ShieldCheck className="size-4 text-muted-foreground" aria-hidden />
          Two-factor authentication is
          {anyFactor ? <Badge variant="success">On</Badge> : <Badge>Off</Badge>}
          {status.required && <Badge variant="info">Required by your organization</Badge>}
        </div>
      )}

      <FactorRow
        testId="mfa-totp"
        icon={<Smartphone />}
        title="Authenticator app"
        description="Six-digit codes from an app on your phone."
        status={status.totp ? <Badge variant="success">Enabled</Badge> : undefined}
        actions={
          status.totp ? (
            <Button size="sm" variant="outline" onClick={() => setDisablingTotp(true)} data-testid="totp-remove">
              Remove
            </Button>
          ) : (
            <Button
              size="sm"
              loading={setupTotp.isPending}
              onClick={() => setupTotp.mutate(undefined, { onSuccess: setTotpSetup })}
              data-testid="totp-setup-start"
            >
              Set up
            </Button>
          )
        }
      >
        <ErrorAlert error={setupTotp.error} />
      </FactorRow>

      <FactorRow
        testId="mfa-webauthn"
        icon={<KeyRound />}
        title="Security keys and passkeys"
        description={
          canWebAuthn
            ? 'A hardware key (YubiKey, Titan…) or a passkey stored on this device.'
            : 'This browser does not support security keys.'
        }
        status={keys.length > 0 ? <Badge variant="success">{keys.length === 1 ? '1 key' : `${keys.length} keys`}</Badge> : undefined}
        actions={
          <Button size="sm" variant={keys.length ? 'outline' : 'default'} disabled={!canWebAuthn} onClick={() => setAddingKey(true)} data-testid="key-add">
            <Plus aria-hidden />
            Add key
          </Button>
        }
      >
        {keys.length > 0 && (
          <ul className="divide-y rounded-lg border">
            {keys.map((k) => (
              <li key={k.id} className="flex items-center gap-3 px-3 py-2 text-sm" data-testid="key-row">
                <div className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate font-medium">{k.name || 'Security key'}</span>
                  <span className="text-xs text-muted-foreground">
                    Added {formatDateTime(k.created_at)} · {k.last_used_at ? `last used ${formatRelative(k.last_used_at, now)}` : 'never used'}
                  </span>
                </div>
                <Button
                  size="icon-sm"
                  variant="ghost"
                  className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                  onClick={() => setRemovingKey(k)}
                  aria-label={`Remove ${k.name}`}
                  title="Remove"
                >
                  <Trash2 />
                </Button>
              </li>
            ))}
          </ul>
        )}
      </FactorRow>

      {anyFactor && (
        <FactorRow
          testId="mfa-recovery"
          icon={<LifeBuoy />}
          title="Recovery codes"
          description="One-time codes for when you lose your phone or key."
          status={
            <Badge variant={status.recovery_codes > 2 ? 'secondary' : 'warning'}>
              {status.recovery_codes} left
            </Badge>
          }
          actions={
            <Button size="sm" variant="outline" onClick={() => setConfirmRegenerate(true)} data-testid="recovery-regenerate">
              Generate new codes
            </Button>
          }
        />
      )}

      <TotpSetupDialog
        setup={totpSetup}
        onClose={() => setTotpSetup(null)}
        onEnabled={(rc) => {
          setTotpSetup(null);
          toast.success('Authenticator app enabled.');
          factorAdded(rc);
        }}
      />
      <TotpDisableDialog
        open={disablingTotp}
        onClose={() => setDisablingTotp(false)}
        onDisabled={() => {
          setDisablingTotp(false);
          toast.success('Authenticator app removed.');
          void refreshMe();
        }}
      />
      <AddSecurityKeyDialog
        open={addingKey}
        onClose={() => setAddingKey(false)}
        onAdded={(rc) => {
          setAddingKey(false);
          toast.success('Security key added.');
          factorAdded(rc);
        }}
      />
      <ConfirmDialog
        open={!!removingKey}
        onOpenChange={(o) => !o && setRemovingKey(null)}
        title={`Remove ${removingKey?.name || 'this security key'}?`}
        description="You can no longer sign in with it."
        confirmLabel="Remove key"
        onConfirm={async () => {
          if (!removingKey) return;
          try {
            await deleteKey.mutateAsync(removingKey.id);
          } catch (err) {
            throw lastFactorError(err);
          }
          toast.success('Security key removed.');
          void refreshMe();
        }}
      />
      <ConfirmDialog
        open={confirmRegenerate}
        onOpenChange={setConfirmRegenerate}
        title="Generate new recovery codes?"
        description="Your current recovery codes stop working."
        confirmLabel="Generate"
        destructive={false}
        onConfirm={async () => setCodes(await regenerate.mutateAsync())}
      />
      <RecoveryCodesDialog
        codes={codes}
        onClose={() => {
          setCodes(null);
          void refreshMe();
        }}
      />
    </div>
  );
}
