import { ChevronRight } from 'lucide-react';
import { useState } from 'react';
import { cn } from '@/lib/utils';
import { refName, resolveRef, type OpenApiDoc, type SchemaObject } from './openapi';

const MAX_DEPTH = 8;

/** Resolves $ref and merges allOf into one object schema. */
function flatten(doc: OpenApiDoc, schema: SchemaObject): SchemaObject {
  let s = schema;
  if (s.$ref) {
    const resolved = resolveRef<SchemaObject>(doc, s.$ref) ?? {};
    s = s.description ? { ...resolved, description: s.description } : resolved;
  }
  if (s.allOf) {
    const parts = s.allOf.map((p) => flatten(doc, p));
    return {
      ...s,
      type: 'object',
      properties: Object.assign({}, ...parts.map((p) => p.properties ?? {}), s.properties ?? {}),
      required: [...parts.flatMap((p) => p.required ?? []), ...(s.required ?? [])],
      allOf: undefined,
    };
  }
  return s;
}

const isNull = (s: SchemaObject) => s.type === 'null';

/** One-line type, e.g. "Session[]", "string (date-time) | null", "\"a\" | \"b\"". */
export function typeLabel(doc: OpenApiDoc, schema: SchemaObject | undefined): string {
  if (!schema) return 'any';
  if (schema.$ref) return refName(schema.$ref);
  const variants = schema.oneOf ?? schema.anyOf;
  if (variants) return variants.map((v) => typeLabel(doc, v)).join(' | ');
  if (schema.allOf) return schema.allOf.map((v) => typeLabel(doc, v)).join(' & ');
  if (schema.enum) return schema.enum.map((v) => JSON.stringify(v)).join(' | ');
  const types = Array.isArray(schema.type) ? schema.type : schema.type ? [schema.type] : [];
  const one = (t: string): string => {
    if (t === 'array') return `${typeLabel(doc, schema.items)}[]`;
    if (t === 'object' && !schema.properties && schema.additionalProperties && schema.additionalProperties !== true) {
      return `map<string, ${typeLabel(doc, schema.additionalProperties)}>`;
    }
    return schema.format && t !== 'null' ? `${t} (${schema.format})` : t;
  };
  return types.length ? types.map(one).join(' | ') : schema.properties ? 'object' : 'any';
}

/** The object schema whose fields are worth expanding, if any (through arrays, nullables and refs). */
function expandable(doc: OpenApiDoc, schema: SchemaObject | undefined, seen: string[]): { schema: SchemaObject; ref?: string } | null {
  if (!schema) return null;
  if (schema.$ref) {
    if (seen.includes(schema.$ref)) return null;
    const inner = expandable(doc, resolveRef<SchemaObject>(doc, schema.$ref), [...seen, schema.$ref]);
    return inner ? { ...inner, ref: inner.ref ?? schema.$ref } : null;
  }
  const variants = (schema.oneOf ?? schema.anyOf)?.filter((v) => !isNull(v));
  if (variants?.length === 1) return expandable(doc, variants[0], seen);
  if (schema.items) return expandable(doc, schema.items, seen);
  const flat = flatten(doc, schema);
  if (flat.properties && Object.keys(flat.properties).length > 0) return { schema: flat };
  if (flat.additionalProperties && flat.additionalProperties !== true) {
    return expandable(doc, flat.additionalProperties, seen);
  }
  return null;
}

function constraints(s: SchemaObject): string[] {
  const out: string[] = [];
  if (s.minimum !== undefined) out.push(`≥ ${s.minimum}`);
  if (s.maximum !== undefined) out.push(`≤ ${s.maximum}`);
  if (s.minLength !== undefined) out.push(`min length ${s.minLength}`);
  if (s.maxLength !== undefined) out.push(`max length ${s.maxLength}`);
  if (s.pattern) out.push(`pattern ${s.pattern}`);
  if (s.default !== undefined) out.push(`default ${JSON.stringify(s.default)}`);
  if (s.readOnly) out.push('read-only');
  if (s.writeOnly) out.push('write-only');
  return out;
}

/** Indented field tree of a schema. Refs are resolved; recursive refs stop. */
export function SchemaView({ doc, schema }: { doc: OpenApiDoc; schema: SchemaObject }) {
  const target = expandable(doc, schema, []);
  return (
    <div className="rounded-md border bg-muted/30 text-sm">
      <div className="border-b px-3 py-1.5 font-mono text-xs text-muted-foreground">{typeLabel(doc, schema)}</div>
      {target ? (
        <Fields doc={doc} schema={target.schema} depth={0} seen={target.ref ? [target.ref] : []} />
      ) : (
        schema.description && <p className="px-3 py-2 text-xs text-muted-foreground">{schema.description}</p>
      )}
    </div>
  );
}

function Fields({ doc, schema, depth, seen }: { doc: OpenApiDoc; schema: SchemaObject; depth: number; seen: string[] }) {
  const required = new Set(schema.required ?? []);
  const entries = Object.entries(schema.properties ?? {});
  return (
    <ul className={cn('flex flex-col', depth > 0 && 'border-l border-dashed ml-3')}>
      {entries.map(([name, prop]) => (
        <Field key={name} doc={doc} name={name} prop={prop} required={required.has(name)} depth={depth} seen={seen} />
      ))}
    </ul>
  );
}

function Field({
  doc,
  name,
  prop,
  required,
  depth,
  seen,
}: {
  doc: OpenApiDoc;
  name: string;
  prop: SchemaObject;
  required: boolean;
  depth: number;
  seen: string[];
}) {
  const [open, setOpen] = useState(false);
  const resolved = prop.$ref ? (resolveRef<SchemaObject>(doc, prop.$ref) ?? prop) : prop;
  const description = prop.description ?? resolved.description;
  const child = depth < MAX_DEPTH ? expandable(doc, prop, seen) : null;
  const recursive = !!prop.$ref && seen.includes(prop.$ref);
  const notes = constraints(resolved);

  return (
    <li className="px-3 py-1.5">
      <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
        {child ? (
          <button
            type="button"
            className="-ml-1 inline-flex cursor-pointer items-center rounded font-mono text-xs font-semibold hover:text-primary"
            aria-expanded={open}
            onClick={() => setOpen((o) => !o)}
          >
            <ChevronRight className={cn('size-3.5 transition-transform', open && 'rotate-90')} aria-hidden />
            {name}
          </button>
        ) : (
          <span className="font-mono text-xs font-semibold">{name}</span>
        )}
        <span className="font-mono text-xs text-muted-foreground">{typeLabel(doc, prop)}</span>
        {required && <span className="text-[11px] font-medium text-destructive">required</span>}
        {recursive && <span className="text-[11px] text-muted-foreground">(recursive)</span>}
        {notes.length > 0 && <span className="text-[11px] text-muted-foreground">{notes.join(' · ')}</span>}
      </div>
      {description && <p className="mt-0.5 text-xs text-muted-foreground">{description}</p>}
      {child && open && (
        <div className="mt-1">
          <Fields
            doc={doc}
            schema={child.schema}
            depth={depth + 1}
            seen={child.ref ? [...seen, child.ref] : seen}
          />
        </div>
      )}
    </li>
  );
}
