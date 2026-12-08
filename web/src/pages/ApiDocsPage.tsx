import { Download, Search } from 'lucide-react';
import { useState } from 'react';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { buttonVariants } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { FullPageSpinner } from '@/components/ui/spinner';
import { usePageTitle } from '@/lib/branding';
import { matchesSearch } from '@/lib/utils';
import { Markdown } from './apiDocs/Markdown';
import { OperationCard } from './apiDocs/OperationCard';
import { groupOperations, useOpenApiDoc, type OpenApiDoc } from './apiDocs/openapi';

export function ApiDocsPage() {
  usePageTitle('API');
  const doc = useOpenApiDoc();
  return (
    <div className="mx-auto w-full max-w-6xl">
      {doc.error ? (
        <ErrorAlert error={doc.error} onRetry={() => void doc.refetch()} />
      ) : !doc.data ? (
        <FullPageSpinner />
      ) : (
        <ApiReference doc={doc.data} />
      )}
    </div>
  );
}

const tagId = (tag: string) => `tag-${tag}`;

function ApiReference({ doc }: { doc: OpenApiDoc }) {
  const [query, setQuery] = useState('');
  const groups = groupOperations(doc)
    .map((g) => ({
      ...g,
      ops: g.ops.filter((o) =>
        matchesSearch(query, o.path, o.method, o.op.summary, o.op.operationId, o.op['x-permission'], g.tag),
      ),
    }))
    .filter((g) => g.ops.length > 0);

  return (
    <div>
      <PageHeader
        title={`${doc.info.title} API`}
        description={`Version ${doc.info.version} · OpenAPI ${doc.openapi}`}
        actions={
          <>
            <a href="/api/v1/openapi.yaml" download className={buttonVariants({ variant: 'outline', size: 'sm' })}>
              <Download aria-hidden />
              YAML
            </a>
            <a href="/api/v1/openapi.json" download className={buttonVariants({ variant: 'outline', size: 'sm' })}>
              <Download aria-hidden />
              JSON
            </a>
          </>
        }
      />
      {doc.info.description && (
        <Markdown text={doc.info.description} className="mb-6 max-w-3xl text-sm text-muted-foreground" />
      )}

      <div className="grid gap-6 lg:grid-cols-[12rem_1fr]">
        <nav className="hidden lg:block" aria-label="API sections">
          <ul className="sticky top-4 flex flex-col gap-0.5 text-sm">
            {groups.map((g) => (
              <li key={g.tag}>
                <a
                  href={`#${tagId(g.tag)}`}
                  className="flex justify-between rounded-md px-2 py-1 text-muted-foreground hover:bg-muted hover:text-foreground"
                >
                  <span className="truncate">{g.tag}</span>
                  <span className="tabular-nums">{g.ops.length}</span>
                </a>
              </li>
            ))}
          </ul>
        </nav>

        <div className="flex min-w-0 flex-col gap-8">
          <div className="relative max-w-md">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 opacity-50" aria-hidden />
            <Input
              type="search"
              placeholder="Filter by path, summary or permission"
              aria-label="Filter operations"
              className="pl-8"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              data-testid="api-docs-search"
            />
          </div>
          {groups.length === 0 && <p className="text-sm text-muted-foreground">No operations match.</p>}
          {groups.map((g) => (
            <section key={g.tag} id={tagId(g.tag)} className="scroll-mt-4" data-testid="api-tag">
              <h2 className="text-lg font-semibold">{g.tag}</h2>
              {g.description && <Markdown text={g.description} className="text-sm text-muted-foreground" />}
              <div className="mt-3 flex flex-col gap-2">
                {g.ops.map((o) => (
                  <OperationCard key={`${o.method} ${o.path}`} doc={doc} operation={o} />
                ))}
              </div>
            </section>
          ))}
        </div>
      </div>
    </div>
  );
}
