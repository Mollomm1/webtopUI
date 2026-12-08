import { useState, type FormEvent } from 'react';
import { useChangePassword, useInfo } from '@/api/auth';
import { fieldError } from '@/api/errors';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { ErrorAlert } from './ErrorAlert';
import { FormField } from './FormField';

/** Current + new + confirm password form (POST /auth/password). */
export function ChangePasswordForm({
  onDone,
  onCancel,
  submitLabel = 'Change password',
}: {
  onDone: () => void;
  onCancel?: () => void;
  submitLabel?: string;
}) {
  const minLength = useInfo().data?.password_min_length ?? 0;
  const change = useChangePassword();
  const [current, setCurrent] = useState('');
  const [next, setNext] = useState('');
  const [confirm, setConfirm] = useState('');
  const [localError, setLocalError] = useState<string | null>(null);

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    setLocalError(null);
    if (next !== confirm) return setLocalError('The new passwords do not match.');
    if (minLength && next.length < minLength) return setLocalError(`Use at least ${minLength} characters.`);
    if (next === current) return setLocalError('The new password must be different from the current one.');
    change.mutate({ current_password: current, new_password: next }, { onSuccess: onDone });
  };

  return (
    <form className="flex flex-col gap-4" onSubmit={onSubmit}>
      <FormField label="Current password" htmlFor="cp-current" error={fieldError(change.error, 'current_password')}>
        <Input
          id="cp-current"
          type="password"
          autoComplete="current-password"
          required
          value={current}
          onChange={(e) => setCurrent(e.target.value)}
          data-testid="cp-current"
          autoFocus
        />
      </FormField>
      <FormField
        label="New password"
        htmlFor="cp-new"
        hint={minLength ? `At least ${minLength} characters.` : undefined}
        error={fieldError(change.error, 'new_password')}
      >
        <Input
          id="cp-new"
          type="password"
          autoComplete="new-password"
          required
          value={next}
          onChange={(e) => setNext(e.target.value)}
          data-testid="cp-new"
        />
      </FormField>
      <FormField label="Confirm new password" htmlFor="cp-confirm">
        <Input
          id="cp-confirm"
          type="password"
          autoComplete="new-password"
          required
          value={confirm}
          onChange={(e) => setConfirm(e.target.value)}
          data-testid="cp-confirm"
        />
      </FormField>
      {localError ? <ErrorAlert error={new Error(localError)} /> : <ErrorAlert error={change.error} />}
      <div className="flex justify-end gap-2">
        {onCancel && (
          <Button variant="outline" onClick={onCancel}>
            Cancel
          </Button>
        )}
        <Button type="submit" loading={change.isPending} data-testid="cp-submit">
          {submitLabel}
        </Button>
      </div>
    </form>
  );
}
