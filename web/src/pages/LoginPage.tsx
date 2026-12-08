import { LogIn } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useBranding, useInfo, useLogin } from '@/api/auth';
import { errorMessage, isApiError } from '@/api/errors';
import type { LoginProvider, MfaChallenge } from '@/api/types';
import { AuthLayout } from '@/components/AuthLayout';
import { FormField } from '@/components/FormField';
import { MfaChallengeForm } from '@/components/MfaChallengeForm';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Button, buttonVariants } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { currentNext } from './LoginRedirectPage';

function ssoStartUrl(p: LoginProvider): string {
  return `/api/v1/auth/sso/${encodeURIComponent(p.slug)}/start?next=${encodeURIComponent(currentNext())}`;
}

function LoginNotice({ text }: { text: string }) {
  if (!text.trim()) return null;
  return (
    <Alert variant="info" className="mb-4" data-testid="login-notice">
      <AlertDescription className="whitespace-pre-wrap text-foreground/90">{text}</AlertDescription>
    </Alert>
  );
}

export function LoginPage() {
  const info = useInfo().data;
  const branding = useBranding();
  const login = useLogin();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [provider, setProvider] = useState('');
  const [challenge, setChallenge] = useState<MfaChallenge | null>(null);
  const [ssoError] = useState(() => new URLSearchParams(window.location.search).get('sso_error'));

  const providers = info?.providers ?? [];
  const ssoProviders = providers.filter((p) => p.kind === 'oidc' || p.kind === 'saml');
  const ldapProviders = providers.filter((p) => p.kind === 'ldap');

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    login.mutate(
      { username: username.trim(), password, provider: provider || undefined },
      {
        onError: (err) => {
          if (isApiError(err, 401, 'mfa_required') && err.mfa) {
            setChallenge(err.mfa);
            login.reset();
          }
        },
      },
    );
  };

  if (challenge) {
    return (
      <AuthLayout title="Two-factor authentication" description="Confirm it is you with your second factor.">
        <MfaChallengeForm
          challenge={challenge}
          onCancel={() => {
            setChallenge(null);
            setPassword('');
          }}
        />
      </AuthLayout>
    );
  }

  const locked = isApiError(login.error, 423);
  // Prefer the server's text; replace generic fallbacks with login-specific wording.
  const message =
    isApiError(login.error) && !login.error.fromServer && login.error.status === 401
      ? 'Invalid username or password.'
      : errorMessage(login.error);

  return (
    <AuthLayout title="Sign in" description={`Use your ${branding.product_name} account to open your desktops.`}>
      <LoginNotice text={branding.login_notice} />
      {ssoError && (
        <Alert variant="destructive" className="mb-4" data-testid="sso-error">
          <AlertTitle>Single sign-on failed</AlertTitle>
          <AlertDescription className="text-foreground/90">{ssoError}</AlertDescription>
        </Alert>
      )}
      {ssoProviders.length > 0 && (
        <div className="mb-4 flex flex-col gap-2" data-testid="sso-buttons">
          {ssoProviders.map((p) => (
            <a
              key={p.slug}
              href={ssoStartUrl(p)}
              className={buttonVariants({ variant: 'outline', className: 'w-full' })}
              data-testid="sso-button"
              data-provider={p.slug}
            >
              <LogIn aria-hidden />
              Continue with {p.name}
            </a>
          ))}
          <div className="mt-2 flex items-center gap-3 text-xs text-muted-foreground">
            <span className="h-px flex-1 bg-border" />
            or sign in with a password
            <span className="h-px flex-1 bg-border" />
          </div>
        </div>
      )}
      <form className="flex flex-col gap-4" onSubmit={onSubmit}>
        {ldapProviders.length > 0 && (
          <FormField label="Sign in with" htmlFor="login-provider">
            <Select
              id="login-provider"
              value={provider}
              onChange={(e) => setProvider(e.target.value)}
              data-testid="login-provider"
            >
              <option value="">Local account</option>
              {ldapProviders.map((p) => (
                <option key={p.slug} value={p.slug}>
                  {p.name}
                </option>
              ))}
            </Select>
          </FormField>
        )}
        <FormField label="Username" htmlFor="login-username">
          <Input
            id="login-username"
            autoComplete="username"
            autoCapitalize="none"
            spellCheck={false}
            required
            autoFocus
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            data-testid="login-username"
          />
        </FormField>
        <FormField label="Password" htmlFor="login-password">
          <Input
            id="login-password"
            type="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            data-testid="login-password"
          />
        </FormField>
        {login.error && (
          <Alert variant="destructive" data-testid="login-error">
            {locked && <AlertTitle>Account locked</AlertTitle>}
            <AlertDescription className="text-foreground/90">{message || 'Sign-in failed.'}</AlertDescription>
          </Alert>
        )}
        <Button type="submit" className="w-full" loading={login.isPending} data-testid="login-submit">
          Sign in
        </Button>
      </form>
    </AuthLayout>
  );
}
