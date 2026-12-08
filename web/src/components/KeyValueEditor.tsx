import { Plus, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';

export interface KeyValuePair {
  id: number;
  key: string;
  value: string;
}

let nextPairId = 1;

export function newPair(key = '', value = ''): KeyValuePair {
  return { id: nextPairId++, key, value };
}

export function toPairs(obj: Record<string, string> | null | undefined): KeyValuePair[] {
  return Object.entries(obj ?? {}).map(([k, v]) => newPair(k, v));
}

/** Pairs → object, skipping empty keys (the last duplicate wins). */
export function fromPairs(pairs: KeyValuePair[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const p of pairs) {
    const k = p.key.trim();
    if (k) out[k] = p.value;
  }
  return out;
}

/** Editable list of key/value rows (attributes, environment, tmpfs, claim maps). */
export function KeyValueEditor({
  value,
  onChange,
  keyPlaceholder = 'Key',
  valuePlaceholder = 'Value',
  addLabel = 'Add',
  disabled,
  monoKeys = true,
  'data-testid': testId,
}: {
  value: KeyValuePair[];
  onChange: (value: KeyValuePair[]) => void;
  keyPlaceholder?: string;
  valuePlaceholder?: string;
  addLabel?: string;
  disabled?: boolean;
  monoKeys?: boolean;
  'data-testid'?: string;
}) {
  const update = (id: number, patch: Partial<KeyValuePair>) =>
    onChange(value.map((p) => (p.id === id ? { ...p, ...patch } : p)));
  const keys = value.map((p) => p.key.trim()).filter(Boolean);
  const dupes = new Set(keys.filter((k, i) => keys.indexOf(k) !== i));

  return (
    <div className="flex flex-col gap-2" data-testid={testId}>
      {value.map((p) => (
        <div key={p.id} className="flex items-start gap-2">
          <div className="flex min-w-0 flex-1 flex-col gap-0.5">
            <Input
              value={p.key}
              placeholder={keyPlaceholder}
              disabled={disabled}
              spellCheck={false}
              autoCapitalize="none"
              aria-label={keyPlaceholder}
              aria-invalid={dupes.has(p.key.trim()) || undefined}
              className={monoKeys ? 'font-mono text-xs' : undefined}
              onChange={(e) => update(p.id, { key: e.target.value })}
            />
            {dupes.has(p.key.trim()) && <span className="text-xs text-destructive">Duplicate key</span>}
          </div>
          <Input
            value={p.value}
            placeholder={valuePlaceholder}
            disabled={disabled}
            spellCheck={false}
            aria-label={valuePlaceholder}
            className="min-w-0 flex-[1.4]"
            onChange={(e) => update(p.id, { value: e.target.value })}
          />
          <Button
            size="icon"
            variant="ghost"
            disabled={disabled}
            onClick={() => onChange(value.filter((x) => x.id !== p.id))}
            aria-label="Remove"
            title="Remove"
          >
            <X />
          </Button>
        </div>
      ))}
      {!disabled && (
        <Button size="sm" variant="outline" className="w-fit" onClick={() => onChange([...value, newPair()])}>
          <Plus aria-hidden />
          {addLabel}
        </Button>
      )}
      {disabled && value.length === 0 && <p className="text-sm text-muted-foreground">None.</p>}
    </div>
  );
}
