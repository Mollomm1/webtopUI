import { Download } from 'lucide-react';
import { useBranding } from '@/api/auth';
import { CopyButton } from '@/components/CopyButton';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { downloadText } from '@/lib/utils';

/** Shows freshly generated recovery codes once. */
export function RecoveryCodesDialog({ codes, onClose }: { codes: string[] | null; onClose: () => void }) {
  const { product_name } = useBranding();
  const text = (codes ?? []).join('\n');
  return (
    <Dialog open={!!codes} onOpenChange={(o) => !o && onClose()} dismissable={false}>
      <DialogHeader>
        <DialogTitle>Save your recovery codes</DialogTitle>
        <DialogDescription>
          Each code signs you in once if you lose your authenticator or security key. They are shown only now.
        </DialogDescription>
      </DialogHeader>
      <ul
        className="grid grid-cols-2 gap-x-6 gap-y-1.5 rounded-lg border bg-muted/40 p-4 font-mono text-sm"
        data-testid="recovery-codes"
      >
        {(codes ?? []).map((c) => (
          <li key={c} className="select-all">
            {c}
          </li>
        ))}
      </ul>
      <Alert variant="warning" className="mt-4">
        <AlertDescription className="text-foreground/90">
          Store them somewhere safe, like a password manager. Generating new codes invalidates these.
        </AlertDescription>
      </Alert>
      <DialogFooter>
        <CopyButton value={text} label="Copy" />
        <Button
          variant="outline"
          size="sm"
          onClick={() => downloadText(`${product_name.replace(/\W+/g, '-').toLowerCase()}-recovery-codes.txt`, `${text}\n`)}
        >
          <Download aria-hidden />
          Download
        </Button>
        <Button onClick={onClose} data-testid="recovery-codes-done">
          I saved them
        </Button>
      </DialogFooter>
    </Dialog>
  );
}
