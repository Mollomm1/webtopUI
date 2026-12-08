import { Loader2, Play } from 'lucide-react';
import type { CatalogItem } from '@/api/types';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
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
  return (
    <Card
      data-testid="catalog-item"
      data-workspace-name={item.name}
      data-available={item.available}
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
        <div>
          {!item.available ? (
            <Badge variant="warning">
              <Loader2 className="animate-spin" aria-hidden />
              Installing…
            </Badge>
          ) : runningCount > 0 ? (
            <Badge variant="success">{runningCount === 1 ? '1 session' : `${runningCount} sessions`}</Badge>
          ) : null}
        </div>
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
      </div>
    </Card>
  );
}
