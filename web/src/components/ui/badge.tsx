import type { ComponentProps } from 'react';
import { cn } from '@/lib/utils';

const VARIANTS = {
  default: 'border-transparent bg-primary text-primary-foreground',
  secondary: 'border-transparent bg-secondary text-secondary-foreground',
  outline: 'text-foreground',
  destructive: 'border-transparent bg-destructive/12 text-destructive',
  success: 'border-transparent bg-success/15 text-success',
  warning: 'border-transparent bg-warning/18 text-warning',
  info: 'border-transparent bg-info/15 text-info',
} as const;

export type BadgeVariant = keyof typeof VARIANTS;

export function Badge({ className, variant = 'secondary', ...props }: ComponentProps<'span'> & { variant?: BadgeVariant }) {
  return (
    <span
      className={cn(
        'inline-flex w-fit shrink-0 items-center gap-1 whitespace-nowrap rounded-md border px-2 py-0.5 text-xs font-medium',
        '[&>svg]:pointer-events-none [&>svg]:size-3',
        VARIANTS[variant],
        className,
      )}
      {...props}
    />
  );
}
