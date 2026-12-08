import { ChevronRight, Lock } from 'lucide-react';
import { useState } from 'react';
import { Badge } from '@/components/ui/badge';
import { cn } from '@/lib/utils';
import { Markdown } from './Markdown';
import { SchemaView, typeLabel } from './SchemaView';
import { deref, type Method, type OpenApiDoc, type Operation, type SecurityRequirement } from './openapi';

const METHOD_STYLES: Record<Method, string> = {
  get: 'bg-info/15 text-info',
  post: 'bg-success/15 text-success',
  put: 'bg-warning/18 text-warning',
  patch: 'bg-warning/18 text-warning',
  delete: 'bg-destructive/12 text-destructive',
};

const SCHEME_LABELS: Record<string, string> = {
  cookieAuth: 'Session cookie',
  apiKeyAuth: 'API key',
};

export function MethodBadge({ method }: { method: Method }) {
  return (
    <span
      className={cn(
        'inline-flex w-16 shrink-0 justify-center rounded-md px-1.5 py-0.5 font-mono text-xs font-semibold uppercase',
        METHOD_STYLES[method],
      )}
    >
      {method}
    </span>
  );
}

function securityLabel(reqs: SecurityRequirement[] | undefined): string {
  if (!reqs || reqs.length === 0) return 'Public';
  const names = reqs.flatMap((r) => Object.keys(r));
  const optional = reqs.some((r) => Object.keys(r).length === 0);
  const label = [...new Set(names)].map((n) => SCHEME_LABELS[n] ?? n).join(' or ');
  return optional ? `Public; ${label || 'sign-in'} optional` : label;
}

export function operationAnchor(o: Operation): string {
  return o.op.operationId ?? `${o.method}-${o.path.replace(/[^a-z0-9]+/gi, '-')}`;
}

export function OperationCard({ doc, operation }: { doc: OpenApiDoc; operation: Operation }) {
  const [open, setOpen] = useState(false);
  const { method, path, op, parameters } = operation;
  const permission = op['x-permission'];
  const security = securityLabel(op.security ?? doc.security);

  return (
    <div id={operationAnchor(operation)} className="scroll-mt-20 rounded-lg border bg-card" data-testid="api-operation">
      <button
        type="button"
        className="flex w-full cursor-pointer items-center gap-3 px-3 py-2 text-left hover:bg-muted/40"
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
      >
        <MethodBadge method={method} />
        <code className="min-w-0 font-mono text-sm break-all">{path}</code>
        <span className="hidden min-w-0 flex-1 truncate text-sm text-muted-foreground md:inline">{op.summary}</span>
        {permission && (
          <Badge variant="outline" className="hidden font-mono sm:inline-flex" title="Required permission">
            <Lock aria-hidden />
            {permission}
          </Badge>
        )}
        <ChevronRight className={cn('ml-auto size-4 shrink-0 transition-transform', open && 'rotate-90')} aria-hidden />
      </button>
      {open && (
        <div className="flex flex-col gap-4 border-t px-4 py-3 text-sm">
          {op.summary && <p className="font-medium md:hidden">{op.summary}</p>}
          {op.description && <Markdown text={op.description} className="text-muted-foreground" />}
          <div className="flex flex-wrap gap-x-6 gap-y-1 text-xs text-muted-foreground">
            <span>
              Auth: <span className="text-foreground">{security}</span>
            </span>
            {permission && (
              <span>
                Permission: <code className="text-foreground">{permission}</code>
              </span>
            )}
            {op.operationId && (
              <span>
                Operation: <code className="text-foreground">{op.operationId}</code>
              </span>
            )}
          </div>

          {parameters.length > 0 && (
            <section>
              <h4 className="mb-1.5 text-xs font-semibold tracking-wide text-muted-foreground uppercase">Parameters</h4>
              <div className="overflow-x-auto rounded-md border">
                <table className="w-full text-xs">
                  <tbody className="divide-y">
                    {parameters.map((p) => (
                      <tr key={`${p.in}:${p.name}`} className="align-top">
                        <td className="px-3 py-1.5 font-mono font-semibold whitespace-nowrap">
                          {p.name}
                          {p.required && <span className="ml-1 font-sans font-medium text-destructive">*</span>}
                        </td>
                        <td className="px-3 py-1.5 whitespace-nowrap text-muted-foreground">{p.in}</td>
                        <td className="px-3 py-1.5 font-mono whitespace-nowrap text-muted-foreground">
                          {typeLabel(doc, p.schema)}
                        </td>
                        <td className="w-full px-3 py-1.5 text-muted-foreground">{p.description}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          )}

          {op.requestBody && (
            <section>
              <h4 className="mb-1.5 text-xs font-semibold tracking-wide text-muted-foreground uppercase">
                Request body {op.requestBody.required ? '' : '(optional)'}
              </h4>
              {op.requestBody.description && (
                <p className="mb-1.5 text-xs text-muted-foreground">{op.requestBody.description}</p>
              )}
              {Object.entries(op.requestBody.content ?? {}).map(([type, media]) => (
                <div key={type} className="flex flex-col gap-1">
                  <span className="font-mono text-[11px] text-muted-foreground">{type}</span>
                  {media.schema && <SchemaView doc={doc} schema={media.schema} />}
                </div>
              ))}
            </section>
          )}

          <section>
            <h4 className="mb-1.5 text-xs font-semibold tracking-wide text-muted-foreground uppercase">Responses</h4>
            <div className="flex flex-col gap-3">
              {Object.entries(op.responses ?? {}).map(([status, raw]) => {
                const res = deref(doc, raw);
                const json = res.content?.['application/json'] ?? Object.values(res.content ?? {})[0];
                return (
                  <div key={status} className="flex flex-col gap-1">
                    <div className="flex items-baseline gap-2">
                      <Badge
                        variant={status.startsWith('2') ? 'success' : status.startsWith('3') ? 'info' : 'destructive'}
                        className="font-mono"
                      >
                        {status}
                      </Badge>
                      <span className="text-xs text-muted-foreground">{res.description}</span>
                    </div>
                    {json?.schema && <SchemaView doc={doc} schema={json.schema} />}
                  </div>
                );
              })}
            </div>
          </section>
        </div>
      )}
    </div>
  );
}
