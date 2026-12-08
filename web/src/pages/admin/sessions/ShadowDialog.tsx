import { useState, type FormEvent } from 'react';
import { useShadowSession } from '@/api/admin';
import type { Session, ShareMode } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { Button } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Textarea } from '@/components/ui/textarea';
import { toast } from '@/lib/toast';

/** Asks for an optional reason, then opens the shadow view in a new tab. */
export function ShadowDialog({
  session,
  mode,
  onClose,
}: {
  session: Session;
  mode: ShareMode | null;
  onClose: () => void;
}) {
  return (
    <Dialog open={!!mode} onOpenChange={(o) => !o && onClose()}>
      {mode && <ShadowForm session={session} mode={mode} onClose={onClose} />}
    </Dialog>
  );
}

function ShadowForm({ session, mode, onClose }: { session: Session; mode: ShareMode; onClose: () => void }) {
  const shadow = useShadowSession();
  const [reason, setReason] = useState('');
  const control = mode === 'control';

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    // Open the tab now, inside the click, so pop-up blockers allow it; navigate it when the URL arrives.
    const win = window.open('about:blank', '_blank');
    shadow.mutate(
      { id: session.id, mode, reason: reason.trim() || undefined },
      {
        onSuccess: (r) => {
          if (win) {
            win.opener = null;
            win.location.href = r.url;
          } else {
            window.location.assign(r.url);
          }
          toast.info(control ? 'Remote control started in a new tab.' : 'Viewing in a new tab.');
          onClose();
        },
        onError: () => win?.close(),
      },
    );
  };

  return (
    <form onSubmit={onSubmit}>
      <DialogHeader>
        <DialogTitle>{control ? 'Take over' : 'View'} the session of {session.username}</DialogTitle>
        <DialogDescription>
          {control
            ? 'You can use the keyboard and mouse in their desktop.'
            : 'You see their screen without being able to interact.'}{' '}
          This is recorded in the audit log and the session events.
        </DialogDescription>
      </DialogHeader>
      <div className="flex flex-col gap-3 py-4">
        <FormField label="Reason" htmlFor="shadow-reason" hint="Optional. Shown to the user and stored in the audit log.">
          <Textarea
            id="shadow-reason"
            rows={2}
            maxLength={500}
            autoFocus
            placeholder="e.g. Support ticket #1234"
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            data-testid="shadow-reason"
          />
        </FormField>
        <ErrorAlert error={shadow.error} />
      </div>
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" loading={shadow.isPending} data-testid="shadow-confirm">
          {control ? 'Take over' : 'View'}
        </Button>
      </DialogFooter>
    </form>
  );
}
