import { Check, Copy } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Button, type ButtonProps } from '@/components/ui/button';
import { toast } from '@/lib/toast';
import { cn, copyText } from '@/lib/utils';

/** Copies `value`; shows a check mark for a moment. */
export function CopyButton({
  value,
  label,
  size = 'sm',
  variant = 'outline',
  className,
  ...props
}: { value: string; label?: string } & Omit<ButtonProps, 'onClick' | 'value'>) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const t = window.setTimeout(() => setCopied(false), 1500);
    return () => window.clearTimeout(t);
  }, [copied]);
  return (
    <Button
      size={label ? size : size === 'sm' ? 'icon-sm' : 'icon'}
      variant={variant}
      className={className}
      title={label ? undefined : 'Copy'}
      aria-label={label ? undefined : 'Copy'}
      onClick={() =>
        void copyText(value).then((ok) => (ok ? setCopied(true) : toast.error('Could not copy. Select the text instead.')))
      }
      {...props}
    >
      {copied ? <Check className="text-success" aria-hidden /> : <Copy aria-hidden />}
      {label}
    </Button>
  );
}

/** Read-only monospace value with a copy button. */
export function CopyField({ value, className, testId }: { value: string; className?: string; testId?: string }) {
  return (
    <div className={cn('flex items-center gap-2', className)}>
      <code
        className="min-w-0 flex-1 rounded-md border bg-muted/50 px-3 py-2 font-mono text-xs break-all select-all"
        data-testid={testId}
      >
        {value}
      </code>
      <CopyButton value={value} />
    </div>
  );
}
