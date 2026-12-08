import { useState, type FormEvent } from 'react';
import { useRegisterSecurityKey } from '@/api/account';
import { errorMessage } from '@/api/errors';
import { FormField } from '@/components/FormField';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { webAuthnErrorMessage } from '@/lib/webauthn';

export function AddSecurityKeyDialog({
  open,
  onClose,
  onAdded,
}: {
  open: boolean;
  onClose: () => void;
  onAdded: (recoveryCodes: string[] | null) => void;
}) {
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      {open && <AddKeyBody onClose={onClose} onAdded={onAdded} />}
    </Dialog>
  );
}

function AddKeyBody({ onClose, onAdded }: { onClose: () => void; onAdded: (codes: string[] | null) => void }) {
  const register = useRegisterSecurityKey();
  const [name, setName] = useState('Security key');
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    register.mutate(name.trim() || 'Security key', { onSuccess: (r) => onAdded(r.recovery_codes ?? null) });
  };
  const error = register.error ? (webAuthnErrorMessage(register.error) ?? errorMessage(register.error)) : null;
  return (
    <form onSubmit={onSubmit}>
      <DialogHeader>
        <DialogTitle>Add a security key</DialogTitle>
        <DialogDescription>
          Name the key, then follow your browser&apos;s prompt (touch the key, or use a passkey on this device).
        </DialogDescription>
      </DialogHeader>
      <FormField label="Name" htmlFor="key-name">
        <Input
          id="key-name"
          autoFocus
          maxLength={64}
          value={name}
          onChange={(e) => setName(e.target.value)}
          data-testid="key-name"
        />
      </FormField>
      {error && (
        <Alert variant="destructive" className="mt-4">
          <AlertDescription className="text-foreground/90">{error}</AlertDescription>
        </Alert>
      )}
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" loading={register.isPending} data-testid="key-register">
          Continue
        </Button>
      </DialogFooter>
    </form>
  );
}
