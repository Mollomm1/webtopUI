import { AlertTriangle } from 'lucide-react';
import { useState } from 'react';
import { usePolicyDefinitions } from '@/api/admin';
import { useZones } from '@/api/hosts';
import { useEgressGateways, useWebFilters } from '@/api/network';
import type { CompatWarning, PolicyDefinition, PolicyScope, PolicyValue, PolicyValues } from '@/api/types';
import { Badge } from '@/components/ui/badge';
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Spinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { useCan } from '@/lib/auth';
import { cn } from '@/lib/utils';
import { ErrorAlert } from './ErrorAlert';

export interface PolicyEditorProps {
  scope: PolicyScope;
  /** Keys set at this scope only. */
  value: PolicyValues;
  onChange: (value: PolicyValues) => void;
  /**
   * Values that apply when a key is not set here (e.g. the system settings
   * when editing a group). Falls back to each definition's built-in default.
   */
  inherited?: PolicyValues;
  /** Where `inherited` values come from, shown as "inherited from …". */
  inheritedFrom?: string;
  /** Per-key compatibility warnings (workspace scope). */
  warnings?: CompatWarning[];
  disabled?: boolean;
}

/**
 * Generic policy editor driven by GET /admin/policy-definitions. Shows the
 * definitions allowed at `scope`, grouped by category. Each row can be "set
 * here" (editable, stored in `value`) or left to inherit.
 */
export interface RefOption {
  id: string;
  name: string;
  /** Shown after the name, e.g. "disabled". */
  note?: string;
}

export interface PolicyRefs {
  /** Choices per `ref` kind (web_filter, egress_gateway, zone). */
  options: Record<string, RefOption[] | undefined>;
  /** Id → name across every kind, for display. */
  names: Map<string, string>;
}

/** Web filters, egress gateways and zones that `ref` settings among `defs` point to. */
export function usePolicyRefs(defs: PolicyDefinition[] | undefined, enabled = true): PolicyRefs {
  const can = useCan();
  const kinds = new Set((defs ?? []).filter((d) => d.type === 'ref' && d.ref).map((d) => d.ref));
  const filters = useWebFilters(enabled && kinds.has('web_filter'));
  const gateways = useEgressGateways({ enabled: enabled && kinds.has('egress_gateway') });
  // GET /admin/zones is open to these permissions only; others see raw ids.
  const canListZones = can('hosts.view') || can('hosts.manage') || can('settings.view') || can('groups.view');
  const zones = useZones(enabled && canListZones && kinds.has('zone'));
  const options: PolicyRefs['options'] = {
    web_filter: filters.data
      ?.map((f) => ({ id: f.id, name: f.name }))
      .sort((a, b) => a.name.localeCompare(b.name)),
    egress_gateway: gateways.data
      ?.map((g) => ({ id: g.id, name: g.name, note: g.enabled ? undefined : 'disabled' }))
      .sort((a, b) => a.name.localeCompare(b.name)),
    zone: zones.data
      ?.map((z) => ({ id: z.id, name: z.name, note: z.is_default ? 'default' : undefined }))
      .sort((a, b) => a.name.localeCompare(b.name)),
  };
  const names = new Map<string, string>();
  for (const list of Object.values(options)) for (const o of list ?? []) names.set(o.id, o.name);
  return { options, names };
}

export function PolicyEditor({
  scope,
  value,
  onChange,
  inherited,
  inheritedFrom = 'system',
  warnings = [],
  disabled = false,
}: PolicyEditorProps) {
  const defs = usePolicyDefinitions();
  const refs = usePolicyRefs(defs.data?.filter((d) => d.scopes.includes(scope)));

  if (defs.isPending) return <Spinner label="Loading policy definitions…" />;
  if (defs.error) return <ErrorAlert error={defs.error} onRetry={() => void defs.refetch()} />;

  const relevant = defs.data.filter((d) => d.scopes.includes(scope));
  if (relevant.length === 0) {
    return <p className="text-sm text-muted-foreground">No policy settings apply at this level.</p>;
  }

  const categories = new Map<string, PolicyDefinition[]>();
  for (const d of relevant) {
    const cat = d.category || 'General';
    categories.set(cat, [...(categories.get(cat) ?? []), d]);
  }

  const inheritedOf = (d: PolicyDefinition): { value: PolicyValue; source: string } =>
    scope !== 'system' && inherited && d.key in inherited
      ? { value: inherited[d.key], source: `inherited from ${inheritedFrom}` }
      : { value: d.default, source: scope === 'system' ? 'built-in default' : 'inherited default' };

  const setKey = (key: string, v: PolicyValue) => onChange({ ...value, [key]: v });
  const unsetKey = (key: string) => {
    const next = { ...value };
    delete next[key];
    onChange(next);
  };

  return (
    <div className="flex flex-col gap-4" data-testid="policy-editor" data-scope={scope}>
      {[...categories].map(([category, list]) => {
        const setCount = list.filter((d) => d.key in value).length;
        return (
          <Card key={category}>
            <CardHeader className="flex-row items-center justify-between pb-1">
              <CardTitle className="text-base">{category}</CardTitle>
              {setCount > 0 && <Badge variant="info">{setCount} set here</Badge>}
            </CardHeader>
            <CardContent className="divide-y py-1">
              {list.map((d) => {
                const isSet = d.key in value;
                const inh = inheritedOf(d);
                return (
                  <PolicyRow
                    key={d.key}
                    def={d}
                    isSet={isSet}
                    current={isSet ? value[d.key] : inh.value}
                    inheritedValue={inh.value}
                    inheritedSource={inh.source}
                    warnings={warnings.filter((w) => w.key === d.key).map((w) => w.message)}
                    refs={refs}
                    disabled={disabled}
                    onSetHere={(on) => (on ? setKey(d.key, initialValue(d, inh.value)) : unsetKey(d.key))}
                    onValue={(v) => setKey(d.key, v)}
                  />
                );
              })}
            </CardContent>
          </Card>
        );
      })}
    </div>
  );
}

function initialValue(def: PolicyDefinition, inherited: PolicyValue): PolicyValue {
  if (def.type === 'enum' && def.options?.length && !def.options.includes(String(inherited))) {
    return def.options[0];
  }
  return inherited;
}

export function formatPolicyValue(
  def: PolicyDefinition,
  v: PolicyValue | undefined,
  refNames?: Map<string, string>,
): string {
  if (def.type === 'ref') {
    if (v === undefined || v === null || v === '') return def.none_label || 'None';
    return refNames?.get(String(v)) ?? String(v);
  }
  if (v === undefined || v === null) return '—';
  if (def.type === 'bool') return v === true ? 'On' : 'Off';
  if (def.type === 'int') {
    if (v === 0 && def.zero_label) return def.zero_label;
    return def.unit ? `${v} ${def.unit}` : String(v);
  }
  return String(v);
}

function PolicyRow({
  def,
  isSet,
  current,
  inheritedValue,
  inheritedSource,
  warnings,
  refs,
  disabled,
  onSetHere,
  onValue,
}: {
  def: PolicyDefinition;
  isSet: boolean;
  current: PolicyValue;
  inheritedValue: PolicyValue;
  inheritedSource: string;
  warnings: string[];
  refs: PolicyRefs;
  disabled: boolean;
  onSetHere: (on: boolean) => void;
  onValue: (v: PolicyValue) => void;
}) {
  const controlId = `policy-control-${def.key}`;
  const setId = `policy-set-${def.key}`;
  return (
    <div
      data-testid={`policy-${def.key}`}
      data-set={isSet}
      className="grid grid-cols-[5.5rem_1fr] items-start gap-x-3 gap-y-2 py-3 sm:grid-cols-[5.5rem_1fr_auto] sm:items-center"
    >
      <label
        htmlFor={setId}
        className="flex cursor-pointer items-center gap-1.5 pt-0.5 text-xs text-muted-foreground sm:pt-0"
      >
        <Checkbox
          id={setId}
          checked={isSet}
          disabled={disabled}
          onChange={(e) => onSetHere(e.target.checked)}
          data-testid={`policy-set-${def.key}`}
        />
        Set here
      </label>
      <div className="min-w-0">
        <label htmlFor={controlId} className="text-sm font-medium">
          {def.label}
        </label>
        {def.description && <p className="text-xs text-muted-foreground">{def.description}</p>}
        {!isSet && (
          <p className="mt-0.5 text-xs text-muted-foreground/80 italic">
            {formatPolicyValue(def, inheritedValue, refs.names)} ({inheritedSource})
          </p>
        )}
        {warnings.map((w) => (
          <p key={w} className="mt-1 flex items-start gap-1 text-xs text-warning">
            <AlertTriangle className="mt-0.5 size-3 shrink-0" aria-hidden />
            {w}
          </p>
        ))}
      </div>
      <div className={cn('col-start-2 flex sm:col-start-3 sm:justify-end', !isSet && 'opacity-60')}>
        <PolicyControl
          id={controlId}
          def={def}
          value={current}
          disabled={!isSet || disabled}
          onChange={onValue}
          refOptions={def.ref ? refs.options[def.ref] : undefined}
          testId={`policy-value-${def.key}`}
        />
      </div>
    </div>
  );
}

function PolicyControl({
  id,
  def,
  value,
  disabled,
  onChange,
  refOptions,
  testId,
}: {
  id: string;
  def: PolicyDefinition;
  value: PolicyValue;
  disabled: boolean;
  onChange: (v: PolicyValue) => void;
  /** Choices of a `ref` setting; undefined while loading. */
  refOptions?: RefOption[];
  testId: string;
}) {
  switch (def.type) {
    case 'ref': {
      const str = typeof value === 'string' ? value : '';
      const known = !str || !!refOptions?.some((o) => o.id === str);
      return (
        <Select
          id={id}
          value={str}
          disabled={disabled}
          onChange={(e) => onChange(e.target.value)}
          wrapperClassName="sm:w-56"
          data-testid={testId}
        >
          <option value="">{def.none_label || 'None'}</option>
          {!known && <option value={str}>{refOptions ? 'Deleted or unknown' : 'Loading…'}</option>}
          {(refOptions ?? []).map((o) => (
            <option key={o.id} value={o.id}>
              {o.name}
              {o.note ? ` (${o.note})` : ''}
            </option>
          ))}
        </Select>
      );
    }
    case 'bool':
      return (
        <Switch
          id={id}
          checked={value === true}
          disabled={disabled}
          onCheckedChange={onChange}
          aria-label={def.label}
          data-testid={testId}
        />
      );
    case 'int':
      return (
        <IntInput
          id={id}
          value={typeof value === 'number' ? value : Number(value) || 0}
          min={def.min}
          max={def.max}
          unit={def.unit}
          zeroLabel={def.zero_label}
          disabled={disabled}
          onChange={onChange}
          testId={testId}
        />
      );
    case 'enum': {
      const options = def.options ?? [];
      const str = String(value ?? '');
      return (
        <Select
          id={id}
          value={str}
          disabled={disabled}
          onChange={(e) => onChange(e.target.value)}
          wrapperClassName="sm:w-48"
          data-testid={testId}
        >
          {!options.includes(str) && <option value={str}>{str || '—'}</option>}
          {options.map((o) => (
            <option key={o} value={o}>
              {o}
            </option>
          ))}
        </Select>
      );
    }
    default:
      // Unknown future type: edit as text.
      return (
        <Input
          id={id}
          value={String(value ?? '')}
          disabled={disabled}
          onChange={(e) => onChange(e.target.value)}
          className="sm:w-48"
          data-testid={testId}
        />
      );
  }
}

/** Integer input that tolerates transient empty/invalid text while typing. */
function IntInput({
  id,
  value,
  min,
  max,
  unit,
  zeroLabel,
  disabled,
  onChange,
  testId,
}: {
  id: string;
  value: number;
  min?: number;
  max?: number;
  unit?: string;
  /** When set, 0 is allowed besides min..max and means this (e.g. "No limit"). */
  zeroLabel?: string;
  disabled: boolean;
  onChange: (v: number) => void;
  testId: string;
}) {
  const [text, setText] = useState(String(value));
  const [synced, setSynced] = useState(value);
  if (value !== synced) {
    setSynced(value);
    setText(String(value));
  }
  const isZeroLabel = !!zeroLabel && value === 0;
  const outOfRange = !isZeroLabel && ((min !== undefined && value < min) || (max !== undefined && value > max));
  const baseRange =
    min !== undefined && max !== undefined
      ? `${min}–${max}`
      : min !== undefined
        ? `≥ ${min}`
        : max !== undefined
          ? `≤ ${max}`
          : undefined;
  const range = baseRange && zeroLabel ? `${baseRange}, or 0 (${zeroLabel})` : baseRange;

  return (
    <div className="flex flex-col items-end gap-1">
      <div className="flex items-center gap-2">
        <Input
          id={id}
          type="number"
          inputMode="numeric"
          step={1}
          min={zeroLabel ? Math.min(0, min ?? 0) : min}
          max={max}
          value={text}
          disabled={disabled}
          aria-invalid={!disabled && outOfRange ? true : undefined}
          title={range ? `Allowed: ${range}` : undefined}
          onChange={(e) => {
            setText(e.target.value);
            const n = e.target.valueAsNumber;
            if (Number.isInteger(n)) onChange(n);
          }}
          onBlur={() => setText(String(value))}
          className="w-28 text-right tabular-nums"
          data-testid={testId}
        />
        {unit && <span className="w-14 text-xs text-muted-foreground">{unit}</span>}
      </div>
      {isZeroLabel && <span className="text-xs text-muted-foreground">{zeroLabel}</span>}
      {!disabled && outOfRange && range && <span className="text-xs text-destructive">Allowed: {range}</span>}
    </div>
  );
}
