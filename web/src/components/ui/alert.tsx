import { AlertTriangle, CheckCircle2, Info, XCircle } from 'lucide-react';
import type { ComponentProps } from 'react';
import { cn } from '@/lib/utils';

const VARIANTS = {
  default: { className: 'bg-card text-card-foreground', icon: Info },
  info: { className: 'border-info/30 bg-info/8 text-foreground [&>svg]:text-info', icon: Info },
  destructive: {
    className: 'border-destructive/30 bg-destructive/8 text-foreground [&>svg]:text-destructive',
    icon: XCircle,
  },
  warning: { className: 'border-warning/40 bg-warning/10 text-foreground [&>svg]:text-warning', icon: AlertTriangle },
  success: { className: 'border-success/30 bg-success/8 text-foreground [&>svg]:text-success', icon: CheckCircle2 },
} as const;

export type AlertVariant = keyof typeof VARIANTS;

export function Alert({
  className,
  variant = 'default',
  children,
  ...props
}: ComponentProps<'div'> & { variant?: AlertVariant }) {
  const { className: variantClass, icon: Icon } = VARIANTS[variant];
  return (
    <div
      role={variant === 'destructive' ? 'alert' : 'status'}
      className={cn(
        'relative grid w-full grid-cols-[1rem_1fr] items-start gap-x-3 gap-y-0.5 rounded-lg border px-4 py-3 text-sm',
        '[&>svg]:mt-0.5 [&>svg]:size-4',
        variantClass,
        className,
      )}
      {...props}
    >
      <Icon aria-hidden />
      <div className="col-start-2 flex min-w-0 flex-col gap-0.5">{children}</div>
    </div>
  );
}

export function AlertTitle({ className, ...props }: ComponentProps<'div'>) {
  return <div className={cn('font-medium leading-tight', className)} {...props} />;
}

export function AlertDescription({ className, ...props }: ComponentProps<'div'>) {
  return <div className={cn('text-muted-foreground [&_p]:leading-relaxed', className)} {...props} />;
}
