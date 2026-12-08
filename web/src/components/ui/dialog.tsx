import { X } from 'lucide-react';
import { useEffect, useRef, type ComponentProps, type ReactNode } from 'react';
import { cn } from '@/lib/utils';

export interface DialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  children: ReactNode;
  className?: string;
  /** Close on Escape / backdrop click / close button. Default true. */
  dismissable?: boolean;
  /** Accessible name when there is no DialogTitle. */
  'aria-label'?: string;
}

/**
 * Modal dialog built on the native <dialog> element (focus trap, top layer,
 * Escape handling for free). Children mount only while open, so forms inside
 * start fresh every time.
 */
export function Dialog({ open, onOpenChange, children, className, dismissable = true, ...rest }: DialogProps) {
  const ref = useRef<HTMLDialogElement>(null);

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (open && !el.open) el.showModal();
    else if (!open && el.open) el.close();
  }, [open]);

  // Close if unmounted while open (keeps the page interactive).
  useEffect(() => {
    const el = ref.current;
    return () => {
      if (el?.open) el.close();
    };
  }, []);

  return (
    <dialog
      ref={ref}
      aria-label={rest['aria-label']}
      onCancel={(e) => {
        e.preventDefault();
        if (dismissable) onOpenChange(false);
      }}
      onClose={() => {
        if (open) onOpenChange(false);
      }}
      onMouseDown={(e) => {
        if (dismissable && e.target === e.currentTarget) onOpenChange(false);
      }}
      className={cn(
        'm-auto w-[calc(100%-2rem)] max-w-lg overflow-visible rounded-xl border bg-card p-0 text-card-foreground shadow-2xl',
        'backdrop:bg-black/50 backdrop:backdrop-blur-[1px]',
        className,
      )}
    >
      {open && (
        <div className="relative max-h-[85vh] overflow-y-auto p-6">
          {children}
          {/* After the content so showModal() focuses the first field, not this button. */}
          {dismissable && (
            <button
              type="button"
              onClick={() => onOpenChange(false)}
              className="absolute top-4 right-4 cursor-pointer rounded-sm p-0.5 text-muted-foreground opacity-70 transition-opacity hover:opacity-100 focus-visible:outline-2 focus-visible:outline-ring"
              aria-label="Close"
            >
              <X className="size-4" />
            </button>
          )}
        </div>
      )}
    </dialog>
  );
}

export function DialogHeader({ className, ...props }: ComponentProps<'div'>) {
  return <div className={cn('mb-4 flex flex-col gap-1.5 pr-6', className)} {...props} />;
}

export function DialogTitle({ className, ...props }: ComponentProps<'h2'>) {
  return <h2 className={cn('text-lg leading-tight font-semibold', className)} {...props} />;
}

export function DialogDescription({ className, ...props }: ComponentProps<'p'>) {
  return <p className={cn('text-sm text-muted-foreground', className)} {...props} />;
}

export function DialogFooter({ className, ...props }: ComponentProps<'div'>) {
  return <div className={cn('mt-6 flex flex-col-reverse gap-2 sm:flex-row sm:justify-end', className)} {...props} />;
}
