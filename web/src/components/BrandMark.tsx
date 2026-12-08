import { MonitorSmartphone } from 'lucide-react';
import { useState } from 'react';
import { useBranding } from '@/api/auth';
import { cn } from '@/lib/utils';

/** Logo (or the default glyph) followed by the product name. */
export function BrandMark({ size = 'md', className }: { size?: 'md' | 'lg'; className?: string }) {
  const { logo_url, product_name } = useBranding();
  const [failed, setFailed] = useState<string | null>(null);
  const box = size === 'lg' ? 'size-9' : 'size-8';
  const showLogo = !!logo_url && failed !== logo_url;
  return (
    <span className={cn('flex min-w-0 items-center gap-2 font-semibold', size === 'lg' && 'text-lg', className)}>
      {showLogo ? (
        <img
          src={logo_url}
          alt=""
          className={cn(box, 'shrink-0 rounded-lg object-contain')}
          onError={() => setFailed(logo_url)}
          draggable={false}
        />
      ) : (
        <span className={cn(box, 'flex shrink-0 items-center justify-center rounded-lg bg-primary text-primary-foreground')}>
          <MonitorSmartphone className={size === 'lg' ? 'size-5' : 'size-4.5'} aria-hidden />
        </span>
      )}
      <span className="truncate">{product_name}</span>
    </span>
  );
}
