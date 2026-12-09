import { fieldError } from '@/api/errors';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { cn } from '@/lib/utils';
import { ChipInput } from './ChipInput';
import { FormField, SwitchField } from './FormField';

/**
 * A setting described by the server (storage provider kinds, autoscaling
 * provider kinds). Secret fields are write-only: they travel in `secrets` and
 * the server only says which ones hold a value.
 */
export interface DynamicField {
  key: string;
  label: string;
  help?: string;
  /** string, password, textarea, select, bool, int, list (a list of strings). */
  type: string;
  required: boolean;
  secret: boolean;
  default?: unknown;
  options?: string[];
}

/** Form state: every value as text (bool: "true"/"false"/"", list: comma-separated). */
export type DynamicValues = Record<string, string>;

function toText(v: unknown): string {
  if (v === undefined || v === null) return '';
  if (Array.isArray(v)) return v.map(String).join(',');
  if (typeof v === 'boolean') return v ? 'true' : 'false';
  return String(v);
}

/** Initial form state from a stored configuration (or the defaults, for a new one). */
export function dynamicValues(fields: DynamicField[], config?: Record<string, unknown> | null): DynamicValues {
  const out: DynamicValues = {};
  for (const f of fields) {
    if (f.secret) out[f.key] = '';
    else out[f.key] = toText(config ? config[f.key] : f.default);
  }
  return out;
}

const splitList = (v: string) =>
  v
    .split(',')
    .map((x) => x.trim())
    .filter(Boolean);

/** Non-secret values as strings (storage: `config` is a string map). Empty values are left out. */
export function dynamicStringConfig(fields: DynamicField[], values: DynamicValues): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of fields) {
    if (f.secret) continue;
    const v = (values[f.key] ?? '').trim();
    if (v !== '') out[f.key] = f.type === 'textarea' ? (values[f.key] ?? '') : v;
  }
  return out;
}

/** Non-secret values as JSON (autoscaling: numbers, booleans and string lists). Empty values are left out. */
export function dynamicTypedConfig(fields: DynamicField[], values: DynamicValues): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const f of fields) {
    if (f.secret) continue;
    const raw = values[f.key] ?? '';
    const v = raw.trim();
    if (f.type === 'bool') {
      if (v !== '') out[f.key] = v === 'true';
    } else if (v === '') {
      continue;
    } else if (f.type === 'int') {
      const n = Number(v);
      out[f.key] = Number.isFinite(n) ? n : v;
    } else if (f.type === 'list') {
      out[f.key] = splitList(v);
    } else {
      out[f.key] = f.type === 'textarea' ? raw : v;
    }
  }
  return out;
}

/** Secrets to send: typed values replace, `cleared` keys are emptied, the rest keep their stored value. */
export function dynamicSecrets(fields: DynamicField[], values: DynamicValues, cleared: string[] = []): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of fields) {
    if (!f.secret) continue;
    const v = values[f.key] ?? '';
    if (v !== '') out[f.key] = v;
    else if (cleared.includes(f.key)) out[f.key] = '';
  }
  return out;
}

/**
 * Renders a list of server-described settings. Field errors are read from
 * `error` by field key (the server answers 400 with `fields`).
 */
export function DynamicFields({
  fields,
  values,
  onChange,
  storedSecrets = [],
  clearedSecrets = [],
  onToggleClear,
  error,
  idPrefix,
  disabled,
  boolStyle = 'switch',
  className,
}: {
  fields: DynamicField[];
  values: DynamicValues;
  onChange: (key: string, value: string) => void;
  /** Secret fields that already hold a value: empty keeps it. */
  storedSecrets?: string[];
  /** Stored secrets marked for removal. */
  clearedSecrets?: string[];
  onToggleClear?: (key: string) => void;
  error?: unknown;
  idPrefix: string;
  disabled?: boolean;
  /** `tri`: booleans may also be left empty (the provider's default). */
  boolStyle?: 'switch' | 'tri';
  className?: string;
}) {
  if (fields.length === 0) return null;
  return (
    <div className={cn('grid gap-4 sm:grid-cols-2', className)} data-testid={`${idPrefix}-fields`}>
      {fields.map((f) => {
        const id = `${idPrefix}-${f.key}`;
        const value = values[f.key] ?? '';
        const err = fieldError(error, f.key);
        const set = (v: string) => onChange(f.key, v);
        const wide = f.type === 'textarea' || f.type === 'list';

        if (f.type === 'bool' && boolStyle === 'switch') {
          return (
            <div key={f.key} className="flex flex-col gap-1">
              <SwitchField label={f.label} description={f.help}>
                <Switch
                  id={id}
                  checked={value === 'true'}
                  disabled={disabled}
                  onCheckedChange={(on) => set(on ? 'true' : 'false')}
                  aria-label={f.label}
                  data-testid={id}
                />
              </SwitchField>
              {err && <p className="text-xs text-destructive">{err}</p>}
            </div>
          );
        }

        if (f.secret) {
          const stored = storedSecrets.includes(f.key);
          const cleared = clearedSecrets.includes(f.key);
          return (
            <FormField
              key={f.key}
              htmlFor={id}
              label={
                <>
                  {f.label}
                  {f.required && !stored && <span className="text-destructive">*</span>}
                  {stored && !cleared && <Badge variant="success">Stored</Badge>}
                  {cleared && <Badge variant="warning">Removed on save</Badge>}
                </>
              }
              hint={stored ? `${f.help ? `${f.help} ` : ''}Stored: leave empty to keep it.` : f.help}
              error={err}
            >
              <div className="flex items-center gap-2">
                <Input
                  id={id}
                  type={f.type === 'textarea' ? 'text' : 'password'}
                  autoComplete="new-password"
                  required={f.required && !stored}
                  disabled={disabled || cleared}
                  placeholder={stored && !cleared ? 'Unchanged' : ''}
                  value={value}
                  onChange={(e) => set(e.target.value)}
                  aria-invalid={!!err || undefined}
                  data-testid={id}
                />
                {stored && onToggleClear && !f.required && (
                  <Button
                    size="sm"
                    variant={cleared ? 'secondary' : 'ghost'}
                    disabled={disabled}
                    onClick={() => {
                      set('');
                      onToggleClear(f.key);
                    }}
                  >
                    {cleared ? 'Keep' : 'Remove'}
                  </Button>
                )}
              </div>
            </FormField>
          );
        }

        let control;
        switch (f.type) {
          case 'textarea':
            control = (
              <Textarea
                id={id}
                rows={4}
                spellCheck={false}
                className="font-mono text-xs"
                required={f.required}
                disabled={disabled}
                value={value}
                onChange={(e) => set(e.target.value)}
                aria-invalid={!!err || undefined}
                data-testid={id}
              />
            );
            break;
          case 'select': {
            const options = f.options ?? [];
            control = (
              <Select
                id={id}
                required={f.required}
                disabled={disabled}
                value={value}
                onChange={(e) => set(e.target.value)}
                aria-invalid={!!err || undefined}
                data-testid={id}
              >
                {(!f.required || !options.includes(value)) && <option value="">{f.required ? 'Choose…' : 'Default'}</option>}
                {value && !options.includes(value) && <option value={value}>{value}</option>}
                {options.map((o) => (
                  <option key={o} value={o}>
                    {o}
                  </option>
                ))}
              </Select>
            );
            break;
          }
          case 'bool':
            control = (
              <Select
                id={id}
                disabled={disabled}
                value={value}
                onChange={(e) => set(e.target.value)}
                aria-invalid={!!err || undefined}
                data-testid={id}
              >
                <option value="">Default</option>
                <option value="true">Yes</option>
                <option value="false">No</option>
              </Select>
            );
            break;
          case 'int':
            control = (
              <Input
                id={id}
                type="number"
                inputMode="numeric"
                step={1}
                required={f.required}
                disabled={disabled}
                className="tabular-nums"
                value={value}
                onChange={(e) => set(e.target.value)}
                aria-invalid={!!err || undefined}
                data-testid={id}
              />
            );
            break;
          case 'list':
            control = (
              <ChipInput id={id} value={splitList(value)} onChange={(list) => set(list.join(','))} className={disabled ? 'opacity-60' : undefined} />
            );
            break;
          default:
            control = (
              <Input
                id={id}
                spellCheck={false}
                autoCapitalize="none"
                required={f.required}
                disabled={disabled}
                value={value}
                onChange={(e) => set(e.target.value)}
                aria-invalid={!!err || undefined}
                data-testid={id}
              />
            );
        }
        return (
          <FormField
            key={f.key}
            htmlFor={id}
            className={wide ? 'sm:col-span-2' : undefined}
            label={
              <>
                {f.label}
                {f.required && <span className="text-destructive">*</span>}
              </>
            }
            hint={f.type === 'list' ? [f.help, 'Press Enter or comma to add.'].filter(Boolean).join(' ') : f.help}
            error={err}
          >
            {control}
          </FormField>
        );
      })}
    </div>
  );
}
