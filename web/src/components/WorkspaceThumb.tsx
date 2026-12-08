import { AppWindow, Boxes, Monitor } from 'lucide-react';
import { useState } from 'react';
import type { ImageFamily } from '@/api/types';
import { cn } from '@/lib/utils';

const FALLBACK_ICONS: Record<ImageFamily, typeof Monitor> = {
  webtop: Monitor,
  app: AppWindow,
  custom: Boxes,
};

/** Workspace thumbnail with an icon fallback when the URL is empty or fails to load. */
export function WorkspaceThumb({
  src,
  family = 'webtop',
  className,
}: {
  src: string | null | undefined;
  family?: ImageFamily;
  className?: string;
}) {
  const [failedSrc, setFailedSrc] = useState<string | null>(null);
  const Icon = FALLBACK_ICONS[family] ?? Monitor;
  const showImage = !!src && failedSrc !== src;
  return (
    <div className={cn('flex shrink-0 items-center justify-center overflow-hidden rounded-lg bg-muted', className)}>
      {showImage ? (
        <img
          src={src}
          alt=""
          loading="lazy"
          referrerPolicy="no-referrer"
          draggable={false}
          onError={() => setFailedSrc(src)}
          className="size-full object-contain p-[12%]"
        />
      ) : (
        <Icon className="size-1/2 text-muted-foreground/70" aria-hidden />
      )}
    </div>
  );
}
