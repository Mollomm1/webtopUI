import type { ReactNode } from 'react';

/** Sticky bar at the bottom of long forms that holds the single save button. */
export function FormFooter({ children, status }: { children: ReactNode; status?: ReactNode }) {
  return (
    <div className="sticky bottom-0 z-10 -mx-4 mt-6 flex items-center justify-end gap-2 border-t bg-background/90 px-4 py-3 backdrop-blur">
      {status && <div className="mr-auto text-sm text-muted-foreground">{status}</div>}
      {children}
    </div>
  );
}
