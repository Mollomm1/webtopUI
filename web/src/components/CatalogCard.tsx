import { ExternalLink, HardDrive, Loader2, Play } from 'lucide-react';
import type { CatalogItem } from '@/api/types';
import { Badge } from '@/components/ui/badge';
import { Button, buttonVariants } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { BannerAlert } from './BannerAlert';
import { RecordedBadge } from './SessionBadges';
import { WorkspaceThumb } from './WorkspaceThumb';

export function CatalogCard({
  item,
  runningCount,
  launching,
  onLaunch,
  onCategoryClick,
}: {
  item: CatalogItem;
  runningCount: number;
  launching: boolean;
  onLaunch: () => void;
  onCategoryClick?: (category: string) => void;
}) {
  const isLink = item.kind === 'link';
  return (
    <Card
      data-testid="catalog-item"
      data-workspace-name={item.name}
      data-available={item.available}
      data-kind={item.kind}
      className="h-full transition-shadow hover:shadow-md"
    >
      <div className="flex gap-4 p-4">
        <WorkspaceThumb src={item.thumbnail_url} family={item.family} className="size-16" />
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <h3 className="truncate font-medium" title={item.name}>
            {item.name}
          </h3>
          <p className="line-clamp-2 text-sm text-muted-foreground" title={item.description}>
            {item.description || <span className="italic">No description</span>}
          </p>
        </div>
      </div>
      {item.banner?.text && <BannerAlert banner={item.banner} compact className="mx-4 mb-3" />}
      {item.categories.length > 0 && (
        <div className="flex flex-wrap gap-1 px-4">
          {item.categories.map((c) => (
            <button
              key={c}
              type="button"
              onClick={() => onCategoryClick?.(c)}
              className="cursor-pointer rounded-md bg-secondary px-2 py-0.5 text-xs text-secondary-foreground hover:bg-accent"
            >
              {c}
            </button>
          ))}
        </div>
      )}
      <div className="mt-auto flex items-center justify-between gap-2 p-4">
        <div className="flex flex-wrap gap-1">
          {isLink ? (
            <Badge variant="outline">Link</Badge>
          ) : !item.available ? (
            <Badge variant="warning">
              <Loader2 className="animate-spin" aria-hidden />
              Installing…
            </Badge>
          ) : runningCount > 0 ? (
            <Badge variant="success">{runningCount === 1 ? '1 session' : `${runningCount} sessions`}</Badge>
          ) : null}
          {!isLink && item.profile_mode !== 'off' && item.profile_exists && (
            <Badge variant="secondary" title="You have a persistent profile for this workspace">
              <HardDrive aria-hidden />
              Profile
            </Badge>
          )}
          {!isLink && item.recording && <RecordedBadge />}
        </div>
        {isLink ? (
          <a
            href={item.link_url}
            target="_blank"
            rel="noopener noreferrer"
            className={buttonVariants({ size: 'sm' })}
            data-testid="launch"
            title={`Open ${item.link_url}`}
          >
            <ExternalLink aria-hidden />
            Open
          </a>
        ) : (
          <Button
            size="sm"
            onClick={onLaunch}
            disabled={!item.available}
            loading={launching}
            data-testid="launch"
            title={item.available ? `Launch ${item.name}` : 'The image is still being installed'}
          >
            {!launching && <Play aria-hidden />}
            Launch
          </Button>
        )}
      </div>
    </Card>
  );
}
