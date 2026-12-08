import { Search } from 'lucide-react';
import { useId, useState } from 'react';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { cn, matchesSearch } from '@/lib/utils';

export interface MultiSelectOption {
  value: string;
  label: string;
  description?: string;
  /** Shown checked and not toggleable (e.g. groups every user joins). */
  locked?: boolean;
}

/** Checkbox list with optional search, for picking many items. */
export function MultiSelect({
  options,
  value,
  onChange,
  emptyText = 'Nothing to choose from.',
  className,
  disabled,
  'data-testid': testId,
}: {
  options: MultiSelectOption[];
  value: string[];
  onChange: (value: string[]) => void;
  emptyText?: string;
  className?: string;
  disabled?: boolean;
  'data-testid'?: string;
}) {
  const id = useId();
  const [query, setQuery] = useState('');
  const selected = new Set(value);
  const visible = options.filter((o) => matchesSearch(query, o.label, o.description));
  const selectedCount = options.filter((o) => o.locked || selected.has(o.value)).length;

  const toggle = (v: string, on: boolean) => {
    const next = new Set(selected);
    if (on) next.add(v);
    else next.delete(v);
    onChange(options.map((o) => o.value).filter((x) => next.has(x)));
  };

  return (
    <div className={cn('flex flex-col rounded-lg border bg-card', className)} data-testid={testId}>
      {options.length > 6 && (
        <div className="relative border-b p-2">
          <Search className="pointer-events-none absolute top-1/2 left-4.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Filter…"
            className="h-8 pl-8"
            aria-label="Filter options"
          />
        </div>
      )}
      <ul className="max-h-56 overflow-y-auto p-1">
        {options.length === 0 && <li className="px-2 py-3 text-sm text-muted-foreground">{emptyText}</li>}
        {options.length > 0 && visible.length === 0 && (
          <li className="px-2 py-3 text-sm text-muted-foreground">No match.</li>
        )}
        {visible.map((o) => {
          const checked = o.locked || selected.has(o.value);
          const inputId = `${id}-${o.value}`;
          return (
            <li key={o.value}>
              <label
                htmlFor={inputId}
                className={cn(
                  'flex cursor-pointer items-start gap-2.5 rounded-md px-2 py-1.5 text-sm hover:bg-accent',
                  (o.locked || disabled) && 'cursor-default opacity-70 hover:bg-transparent',
                )}
              >
                <Checkbox
                  id={inputId}
                  className="mt-0.5"
                  checked={checked}
                  disabled={o.locked || disabled}
                  onChange={(e) => toggle(o.value, e.target.checked)}
                  data-value={o.value}
                />
                <span className="flex min-w-0 flex-col">
                  <span className="truncate">{o.label}</span>
                  {o.description && <span className="truncate text-xs text-muted-foreground">{o.description}</span>}
                </span>
              </label>
            </li>
          );
        })}
      </ul>
      {options.length > 0 && (
        <div className="border-t px-3 py-1.5 text-xs text-muted-foreground">
          {selectedCount} of {options.length} selected
        </div>
      )}
    </div>
  );
}
