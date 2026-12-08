import { ArrowDown, ArrowUp, Plus, Trash2 } from 'lucide-react';
import type { LaunchFieldType } from '@/api/types';
import { ChipInput } from '@/components/ChipInput';
import { FormField } from '@/components/FormField';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { newLaunchField, type LaunchFieldDraft } from './drafts';

const KEY_RE = /^[a-z][a-z0-9_]*$/;
const ENV_RE = /^[A-Za-z_][A-Za-z0-9_]*$/;

function FieldEditor({
  field,
  index,
  count,
  duplicateKey,
  onChange,
  onMove,
  onRemove,
}: {
  field: LaunchFieldDraft;
  index: number;
  count: number;
  duplicateKey: boolean;
  onChange: (patch: Partial<LaunchFieldDraft>) => void;
  onMove: (delta: -1 | 1) => void;
  onRemove: () => void;
}) {
  const id = `lf-${field.id}`;
  const keyError = !field.key.trim()
    ? 'Required'
    : !KEY_RE.test(field.key.trim())
      ? 'Lowercase letters, digits and _'
      : duplicateKey
        ? 'Used by another field'
        : undefined;
  const envError = field.env.trim() && !ENV_RE.test(field.env.trim()) ? 'Not a valid variable name' : undefined;

  return (
    <div className="flex flex-col gap-3 rounded-lg border p-3" data-testid="ws-launch-field">
      <div className="flex items-center gap-2">
        <span className="text-xs font-medium text-muted-foreground">Field {index + 1}</span>
        <div className="ml-auto flex gap-0.5">
          <Button size="icon-sm" variant="ghost" disabled={index === 0} onClick={() => onMove(-1)} aria-label="Move up" title="Move up">
            <ArrowUp />
          </Button>
          <Button
            size="icon-sm"
            variant="ghost"
            disabled={index === count - 1}
            onClick={() => onMove(1)}
            aria-label="Move down"
            title="Move down"
          >
            <ArrowDown />
          </Button>
          <Button
            size="icon-sm"
            variant="ghost"
            className="text-destructive hover:bg-destructive/10 hover:text-destructive"
            onClick={onRemove}
            aria-label="Remove field"
            title="Remove field"
          >
            <Trash2 />
          </Button>
        </div>
      </div>
      <div className="grid gap-3 sm:grid-cols-3">
        <FormField label="Key" htmlFor={`${id}-key`} error={keyError}>
          <Input
            id={`${id}-key`}
            className="font-mono text-xs"
            spellCheck={false}
            autoCapitalize="none"
            value={field.key}
            onChange={(e) => onChange({ key: e.target.value })}
          />
        </FormField>
        <FormField label="Label" htmlFor={`${id}-label`}>
          <Input id={`${id}-label`} value={field.label} onChange={(e) => onChange({ label: e.target.value })} />
        </FormField>
        <FormField label="Type" htmlFor={`${id}-type`}>
          <Select
            id={`${id}-type`}
            value={field.type}
            onChange={(e) => onChange({ type: e.target.value as LaunchFieldType, default: '' })}
          >
            <option value="text">Text</option>
            <option value="select">Select</option>
            <option value="checkbox">Checkbox</option>
          </Select>
        </FormField>
        <FormField label="Description" htmlFor={`${id}-description`} className="sm:col-span-3">
          <Input
            id={`${id}-description`}
            value={field.description}
            onChange={(e) => onChange({ description: e.target.value })}
          />
        </FormField>
        {field.type === 'select' && (
          <FormField label="Options" htmlFor={`${id}-options`} className="sm:col-span-3" hint="Press Enter or comma to add.">
            <ChipInput id={`${id}-options`} value={field.options} onChange={(options) => onChange({ options })} />
          </FormField>
        )}
        <FormField label="Default" htmlFor={`${id}-default`}>
          {field.type === 'checkbox' ? (
            <Select id={`${id}-default`} value={field.default === 'true' ? 'true' : 'false'} onChange={(e) => onChange({ default: e.target.value })}>
              <option value="false">Unchecked</option>
              <option value="true">Checked</option>
            </Select>
          ) : field.type === 'select' ? (
            <Select id={`${id}-default`} value={field.default} onChange={(e) => onChange({ default: e.target.value })}>
              <option value="">—</option>
              {field.options.map((o) => (
                <option key={o} value={o}>
                  {o}
                </option>
              ))}
            </Select>
          ) : (
            <Input id={`${id}-default`} value={field.default} onChange={(e) => onChange({ default: e.target.value })} />
          )}
        </FormField>
        <FormField label="Environment variable" htmlFor={`${id}-env`} hint="Receives the value (optional)." error={envError}>
          <Input
            id={`${id}-env`}
            className="font-mono text-xs"
            spellCheck={false}
            autoCapitalize="none"
            placeholder="MY_SETTING"
            value={field.env}
            onChange={(e) => onChange({ env: e.target.value })}
          />
        </FormField>
        {field.type === 'text' ? (
          <FormField label="Max length" htmlFor={`${id}-max`} hint="0 = no limit">
            <Input
              id={`${id}-max`}
              type="number"
              min={0}
              step={1}
              className="tabular-nums"
              value={String(field.max_length)}
              onChange={(e) => onChange({ max_length: Number(e.target.value) || 0 })}
            />
          </FormField>
        ) : (
          <div />
        )}
        {field.type !== 'checkbox' && (
          <label htmlFor={`${id}-required`} className="flex cursor-pointer items-center gap-2 text-sm sm:col-span-3">
            <Checkbox
              id={`${id}-required`}
              checked={field.required}
              onChange={(e) => onChange({ required: e.target.checked })}
            />
            Required
          </label>
        )}
      </div>
    </div>
  );
}

/** Fields users fill in before launching (values reach the container as env vars and templates). */
export function LaunchFormBuilder({
  value,
  onChange,
}: {
  value: LaunchFieldDraft[];
  onChange: (v: LaunchFieldDraft[]) => void;
}) {
  const keys = value.map((f) => f.key.trim());
  const update = (id: number, patch: Partial<LaunchFieldDraft>) =>
    onChange(value.map((f) => (f.id === id ? { ...f, ...patch } : f)));
  const move = (index: number, delta: -1 | 1) => {
    const next = [...value];
    const [item] = next.splice(index, 1);
    next.splice(index + delta, 0, item);
    onChange(next);
  };

  return (
    <Card data-testid="ws-launch-form">
      <CardHeader>
        <CardTitle>Launch form</CardTitle>
        <CardDescription>
          Questions asked before each launch. Answers go to the container as environment variables and are available as
          launch values.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {value.length === 0 && <p className="text-sm text-muted-foreground">No fields: the workspace launches directly.</p>}
        {value.map((f, i) => (
          <FieldEditor
            key={f.id}
            field={f}
            index={i}
            count={value.length}
            duplicateKey={keys.indexOf(f.key.trim()) !== i}
            onChange={(patch) => update(f.id, patch)}
            onMove={(d) => move(i, d)}
            onRemove={() => onChange(value.filter((x) => x.id !== f.id))}
          />
        ))}
        <Button
          size="sm"
          variant="outline"
          className="w-fit"
          onClick={() => onChange([...value, newLaunchField(keys)])}
          data-testid="ws-launch-field-add"
        >
          <Plus aria-hidden />
          Add field
        </Button>
      </CardContent>
    </Card>
  );
}

/** Client-side check before saving; null when valid. */
export function launchFormProblem(fields: LaunchFieldDraft[]): string | null {
  const seen = new Set<string>();
  for (const f of fields) {
    const k = f.key.trim();
    if (!KEY_RE.test(k)) return `Launch form: "${k || '(empty)'}" is not a valid field key.`;
    if (seen.has(k)) return `Launch form: the key "${k}" is used twice.`;
    seen.add(k);
    if (f.env.trim() && !ENV_RE.test(f.env.trim())) return `Launch form: "${f.env}" is not a valid environment variable name.`;
    if (f.type === 'select' && f.options.length === 0) return `Launch form: the select field "${k}" has no options.`;
  }
  return null;
}
