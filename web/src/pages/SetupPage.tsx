import { useState, type FormEvent } from 'react';
import { useSetup } from '@/api/auth';
import { fieldError } from '@/api/errors';
import type { Info } from '@/api/types';
import { AuthLayout } from '@/components/AuthLayout';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';

/** First-run setup: create the first admin with the token from the manager log. */
export function SetupPage({ info }: { info: Info }) {
  const setup = useSetup();
  const [token, setToken] = useState('');
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [confirm, setConfirm] = useState('');
  const [localError, setLocalError] = useState<string | null>(null);
  const minLength = info.password_min_length ?? 0;

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    setLocalError(null);
    if (password !== confirm) return setLocalError('The passwords do not match.');
    if (minLength && password.length < minLength) return setLocalError(`Use at least ${minLength} characters.`);
    setup.mutate({ setup_token: token.trim(), username: username.trim(), password });
  };

  return (
    <AuthLayout
      title="Welcome to webtopUI"
      description="Create the first administrator account. The setup token is printed in the manager log on first start."
      footer={`Version ${info.version}`}
    >
      <form className="flex flex-col gap-4" onSubmit={onSubmit}>
        <FormField label="Setup token" htmlFor="setup-token" error={fieldError(setup.error, 'setup_token')}>
          <Input
            id="setup-token"
            required
            autoFocus
            autoComplete="off"
            spellCheck={false}
            className="font-mono"
            value={token}
            onChange={(e) => setToken(e.target.value)}
            data-testid="setup-token"
          />
        </FormField>
        <FormField label="Admin username" htmlFor="setup-username" error={fieldError(setup.error, 'username')}>
          <Input
            id="setup-username"
            required
            autoComplete="username"
            autoCapitalize="none"
            spellCheck={false}
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            data-testid="setup-username"
          />
        </FormField>
        <FormField
          label="Password"
          htmlFor="setup-password"
          hint={minLength ? `At least ${minLength} characters.` : undefined}
          error={fieldError(setup.error, 'password')}
        >
          <Input
            id="setup-password"
            type="password"
            required
            autoComplete="new-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            data-testid="setup-password"
          />
        </FormField>
        <FormField label="Confirm password" htmlFor="setup-password-confirm">
          <Input
            id="setup-password-confirm"
            type="password"
            required
            autoComplete="new-password"
            value={confirm}
            onChange={(e) => setConfirm(e.target.value)}
            data-testid="setup-password-confirm"
          />
        </FormField>
        {localError ? <ErrorAlert error={new Error(localError)} /> : <ErrorAlert error={setup.error} />}
        <Button type="submit" className="w-full" loading={setup.isPending} data-testid="setup-submit">
          Create admin account
        </Button>
      </form>
    </AuthLayout>
  );
}
