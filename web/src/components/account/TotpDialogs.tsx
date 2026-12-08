import { useState, type FormEvent } from 'react';
import { useDisableTotp, useEnableTotp } from '@/api/account';
import type { TotpSetup } from '@/api/types';
import { CopyField } from '@/components/CopyButton';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { Button } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';

function CodeInput({ id, value, onChange }: { id: string; value: string; onChange: (v: string) => void }) {
  return (
    <Input
      id={id}
      required
      autoFocus
      autoComplete="one-time-code"
      inputMode="numeric"
      pattern="[0-9 ]{6,8}"
      title="The 6-digit code"
      className="w-40 font-mono tracking-widest"
      value={value}
      onChange={(e) => onChange(e.target.value)}
      data-testid="totp-code"
    />
  );
}

/** Scan the QR code, then confirm with a first code. */
export function TotpSetupDialog({
  setup,
  onClose,
  onEnabled,
}: {
  setup: TotpSetup | null;
  onClose: () => void;
  onEnabled: (recoveryCodes: string[] | null) => void;
}) {
  return (
    <Dialog open={!!setup} onOpenChange={(o) => !o && onClose()}>
      {setup && <TotpSetupBody setup={setup} onClose={onClose} onEnabled={onEnabled} />}
    </Dialog>
  );
}

function TotpSetupBody({
  setup,
  onClose,
  onEnabled,
}: {
  setup: TotpSetup;
  onClose: () => void;
  onEnabled: (recoveryCodes: string[] | null) => void;
}) {
  const enable = useEnableTotp();
  const [code, setCode] = useState('');
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    enable.mutate(
      { setup_token: setup.setup_token, code: code.replace(/\s+/g, '') },
      { onSuccess: (r) => onEnabled(r.recovery_codes ?? null) },
    );
  };
  return (
    <form onSubmit={onSubmit} data-testid="totp-setup">
      <DialogHeader>
        <DialogTitle>Set up an authenticator app</DialogTitle>
        <DialogDescription>
          Scan the QR code with an app such as Aegis, Google Authenticator or 1Password, then enter the code it shows.
        </DialogDescription>
      </DialogHeader>
      <div className="flex flex-col items-center gap-4 sm:flex-row sm:items-start">
        <img
          src={setup.qr_png}
          alt="QR code for the authenticator app"
          className="size-44 shrink-0 rounded-lg border bg-white p-2 [image-rendering:pixelated]"
          data-testid="totp-qr"
        />
        <div className="flex min-w-0 flex-1 flex-col gap-4">
          <FormField label="Can't scan? Enter this key">
            <CopyField value={setup.secret} testId="totp-secret" />
          </FormField>
          <FormField label="Code from the app" htmlFor="totp-code">
            <CodeInput id="totp-code" value={code} onChange={setCode} />
          </FormField>
        </div>
      </div>
      <ErrorAlert error={enable.error} className="mt-4" />
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" loading={enable.isPending} data-testid="totp-enable">
          Enable
        </Button>
      </DialogFooter>
    </form>
  );
}

/** Remove the authenticator app (needs a current code). */
export function TotpDisableDialog({
  open,
  onClose,
  onDisabled,
}: {
  open: boolean;
  onClose: () => void;
  onDisabled: () => void;
}) {
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      {open && <TotpDisableBody onClose={onClose} onDisabled={onDisabled} />}
    </Dialog>
  );
}

function TotpDisableBody({ onClose, onDisabled }: { onClose: () => void; onDisabled: () => void }) {
  const disable = useDisableTotp();
  const [code, setCode] = useState('');
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        disable.mutate(code.replace(/\s+/g, ''), { onSuccess: onDisabled });
      }}
    >
      <DialogHeader>
        <DialogTitle>Remove the authenticator app?</DialogTitle>
        <DialogDescription>Enter a current code from the app to confirm.</DialogDescription>
      </DialogHeader>
      <FormField label="Code" htmlFor="totp-disable-code">
        <CodeInput id="totp-disable-code" value={code} onChange={setCode} />
      </FormField>
      <ErrorAlert error={disable.error} className="mt-4" />
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" variant="destructive" loading={disable.isPending} data-testid="totp-disable">
          Remove
        </Button>
      </DialogFooter>
    </form>
  );
}
