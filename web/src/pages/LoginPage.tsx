import { useState, type FormEvent } from 'react';
import { useLogin } from '@/api/auth';
import { errorMessage, isApiError } from '@/api/errors';
import { AuthLayout } from '@/components/AuthLayout';
import { FormField } from '@/components/FormField';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';

export function LoginPage() {
  const login = useLogin();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    login.mutate({ username: username.trim(), password });
  };

  const locked = isApiError(login.error, 423);
  // Prefer the server's text; replace generic fallbacks with login-specific wording.
  const message =
    isApiError(login.error) && !login.error.fromServer && login.error.status === 401
      ? 'Invalid username or password.'
      : errorMessage(login.error);

  return (
    <AuthLayout title="Sign in" description="Use your webtopUI account to open your desktops.">
      <form className="flex flex-col gap-4" onSubmit={onSubmit}>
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
