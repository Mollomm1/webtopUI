import { KeyRound, LifeBuoy, Smartphone } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useVerifyMfa } from '@/api/auth';
import { errorMessage, isApiError } from '@/api/errors';
import type { MfaChallenge } from '@/api/types';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { getAssertion, webAuthnErrorMessage, webAuthnSupported } from '@/lib/webauthn';
import { FormField } from './FormField';

type CodeMethod = 'totp' | 'recovery';

/** Second login step: authenticator code, security key or recovery code (POST /auth/mfa). */
export function MfaChallengeForm({ challenge, onCancel }: { challenge: MfaChallenge; onCancel: () => void }) {
  const verify = useVerifyMfa();
  const hasTotp = challenge.methods.includes('totp');
  const hasRecovery = challenge.methods.includes('recovery');
  const hasKey = challenge.methods.includes('webauthn') && !!challenge.webauthn && webAuthnSupported();
  const [method, setMethod] = useState<CodeMethod>(hasTotp ? 'totp' : 'recovery');
  const [code, setCode] = useState('');
  const [keyError, setKeyError] = useState<string | null>(null);
  const [keyPending, setKeyPending] = useState(false);
  const showCodeForm = hasTotp || hasRecovery;

  const submitCode = (e: FormEvent) => {
    e.preventDefault();
    setKeyError(null);
    verify.mutate({ mfa_token: challenge.token, method, code: code.replace(/\s+/g, '') });
  };

  const signWithKey = async () => {
    if (!challenge.webauthn) return;
    setKeyError(null);
    verify.reset();
    setKeyPending(true);
    try {
      const credential = await getAssertion(challenge.webauthn);
      verify.mutate({ mfa_token: challenge.token, method: 'webauthn', credential });
    } catch (err) {
      setKeyError(webAuthnErrorMessage(err) ?? errorMessage(err));
    } finally {
      setKeyPending(false);
    }
  };

  const message =
    keyError ??
    (isApiError(verify.error, 401) && !verify.error.fromServer
      ? 'The code was not accepted, or the sign-in attempt expired.'
      : verify.error
        ? errorMessage(verify.error)
        : null);

  return (
    <div className="flex flex-col gap-4" data-testid="mfa-step">
      {hasKey && (
        <Button
          variant={method === 'totp' && hasTotp ? 'outline' : 'default'}
          className="w-full"
          onClick={() => void signWithKey()}
          loading={keyPending || (verify.isPending && verify.variables?.method === 'webauthn')}
          data-testid="mfa-use-key"
        >
          <KeyRound aria-hidden />
          Use a security key
        </Button>
      )}
      {hasKey && showCodeForm && (
        <div className="flex items-center gap-3 text-xs text-muted-foreground">
          <span className="h-px flex-1 bg-border" />
          or
          <span className="h-px flex-1 bg-border" />
        </div>
      )}
      {showCodeForm && (
        <form className="flex flex-col gap-4" onSubmit={submitCode}>
          <FormField
            label={method === 'totp' ? 'Authenticator code' : 'Recovery code'}
            htmlFor="mfa-code"
            hint={
              method === 'totp'
                ? 'The 6-digit code from your authenticator app.'
                : 'One of the recovery codes you saved. Each code works once.'
            }
          >
            <Input
              id="mfa-code"
              required
              autoFocus
              autoComplete="one-time-code"
              inputMode={method === 'totp' ? 'numeric' : 'text'}
              spellCheck={false}
              autoCapitalize="none"
              className="font-mono tracking-widest"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              data-testid="mfa-code"
            />
          </FormField>
          {message && (
            <Alert variant="destructive" data-testid="mfa-error">
              <AlertDescription className="text-foreground/90">
                {message}
              </AlertDescription>
            </Alert>
          )}
          <Button
            type="submit"
            className="w-full"
            loading={verify.isPending && verify.variables?.method !== 'webauthn'}
            data-testid="mfa-submit"
          >
            Verify
          </Button>
        </form>
      )}
      {!showCodeForm && message && (
        <Alert variant="destructive" data-testid="mfa-error">
          <AlertDescription className="text-foreground/90">{message}</AlertDescription>
        </Alert>
      )}
      <div className="flex flex-wrap items-center justify-between gap-2">
        {hasTotp && hasRecovery ? (
          <Button
            variant="link"
            size="sm"
            className="px-0"
            onClick={() => {
              setMethod(method === 'totp' ? 'recovery' : 'totp');
              setCode('');
              verify.reset();
            }}
            data-testid="mfa-switch-method"
          >
            {method === 'totp' ? <LifeBuoy aria-hidden /> : <Smartphone aria-hidden />}
            {method === 'totp' ? 'Use a recovery code' : 'Use the authenticator app'}
          </Button>
        ) : (
          <span />
        )}
        <Button variant="link" size="sm" className="px-0 text-muted-foreground" onClick={onCancel}>
          Start over
        </Button>
      </div>
    </div>
  );
}
