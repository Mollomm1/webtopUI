import { CheckCircle2, Info, X, XCircle } from 'lucide-react';
import { toast, useToasts, type ToastKind } from '@/lib/toast';
import { cn } from '@/lib/utils';

const ICONS: Record<ToastKind, typeof Info> = { success: CheckCircle2, error: XCircle, info: Info };
const COLORS: Record<ToastKind, string> = {
  success: 'text-success',
  error: 'text-destructive',
  info: 'text-info',
};

export function Toaster() {
  const items = useToasts();
  return (
    <div
      aria-live="polite"
      className="pointer-events-none fixed right-4 bottom-4 z-[90] flex w-[min(24rem,calc(100%-2rem))] flex-col gap-2"
    >
      {items.map((t) => {
        const Icon = ICONS[t.kind];
        return (
          <div
            key={t.id}
            role={t.kind === 'error' ? 'alert' : 'status'}
            data-testid={`toast-${t.kind}`}
            className="pointer-events-auto flex items-start gap-3 rounded-lg border bg-popover p-3 text-sm text-popover-foreground shadow-lg"
          >
            <Icon className={cn('mt-0.5 size-4 shrink-0', COLORS[t.kind])} aria-hidden />
            <p className="min-w-0 flex-1 break-words">{t.message}</p>
            <button
              type="button"
              className="cursor-pointer text-muted-foreground hover:text-foreground"
              onClick={() => toast.dismiss(t.id)}
              aria-label="Dismiss"
            >
              <X className="size-4" />
            </button>
          </div>
        );
      })}
    </div>
  );
}
