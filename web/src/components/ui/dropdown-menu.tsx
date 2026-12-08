import { createContext, useContext, useEffect, useId, useRef, useState, type ComponentProps, type ReactNode } from 'react';
import { cn } from '@/lib/utils';

const MenuContext = createContext<() => void>(() => {});

export interface DropdownMenuProps {
  /** Content of the trigger button. */
  trigger: ReactNode;
  triggerProps?: Omit<ComponentProps<'button'>, 'onClick' | 'children'> & Record<`data-${string}`, string>;
  align?: 'start' | 'end';
  children: ReactNode;
  className?: string;
}

export function DropdownMenu({ trigger, triggerProps, align = 'end', children, className }: DropdownMenuProps) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const menuId = useId();

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (!rootRef.current?.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false);
    };
    document.addEventListener('mousedown', onDown);
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onDown);
      document.removeEventListener('keydown', onKey);
    };
  }, [open]);

  return (
    <div ref={rootRef} className="relative">
      <button
        type="button"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        onClick={() => setOpen((o) => !o)}
        {...triggerProps}
      >
        {trigger}
      </button>
      {open && (
        <MenuContext.Provider value={() => setOpen(false)}>
          <div
            id={menuId}
            role="menu"
            className={cn(
              'absolute z-50 mt-2 min-w-52 overflow-hidden rounded-lg border bg-popover p-1 text-popover-foreground shadow-lg',
              align === 'end' ? 'right-0' : 'left-0',
              className,
            )}
          >
            {children}
          </div>
        </MenuContext.Provider>
      )}
    </div>
  );
}

export function DropdownMenuItem({
  className,
  onSelect,
  ...props
}: Omit<ComponentProps<'button'>, 'onClick'> & { onSelect?: () => void }) {
  const close = useContext(MenuContext);
  return (
    <button
      type="button"
      role="menuitem"
      onClick={() => {
        close();
        onSelect?.();
      }}
      className={cn(
        'flex w-full cursor-pointer items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm outline-none',
        'hover:bg-accent hover:text-accent-foreground focus-visible:bg-accent [&_svg]:size-4 [&_svg]:text-muted-foreground',
        className,
      )}
      {...props}
    />
  );
}

export function DropdownMenuLabel({ className, ...props }: ComponentProps<'div'>) {
  return <div className={cn('px-2 py-1.5 text-sm', className)} {...props} />;
}

export function DropdownMenuSeparator() {
  return <div role="separator" className="-mx-1 my-1 h-px bg-border" />;
}
