import { Download, List, Pencil, Plus, Search, Trash2 } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { fieldError } from '@/api/errors';
import {
  useDeleteWebCategory,
  useImportWebCategories,
  usePutWebCategory,
  useWebCategories,
  useWebCategory,
} from '@/api/network';
import type { WebCategory, WebCategoryImport } from '@/api/types';
import { ChipInput } from '@/components/ChipInput';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Progress } from '@/components/ui/progress';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { Textarea } from '@/components/ui/textarea';
import { toast } from '@/lib/toast';
import { useDebounced } from '@/lib/useDebounced';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative, matchesSearch } from '@/lib/utils';
import { joinLines, parseLines, plural } from './network/helpers';
import { NetworkHeader, useNetworkAccess } from './network/NetworkHeader';

/** The server's default list: the UT1 blacklists of Université Toulouse Capitole. */
const UT1_URL = 'https://dsi.ut-capitole.fr/blacklists/download/blacklists.tar.gz';

/** Common UT1 category names, offered when importing a subset. */
const UT1_CATEGORIES = [
  'adult',
  'agressif',
  'audio-video',
  'bank',
  'blog',
  'chat',
  'cryptojacking',
  'dangerous_material',
  'dating',
  'ddos',
  'doh',
  'download',
  'drogue',
  'filehosting',
  'financial',
  'forums',
  'gambling',
  'games',
  'hacking',
  'jobsearch',
  'lingerie',
  'malware',
  'mixed_adult',
  'phishing',
  'press',
  'publicite',
  'radio',
  'redirector',
  'remote-control',
  'sect',
  'shopping',
  'shortener',
  'social_networks',
  'sports',
  'stalkerware',
  'translation',
  'vpn',
  'warez',
  'webmail',
];

const NAME_PATTERN = '[a-z0-9_\\-]{1,64}';

export function WebCategoriesPage() {
  const categories = useWebCategories();
  const del = useDeleteWebCategory();
  const { canManage, readOnlyNote } = useNetworkAccess();
  const now = useNow(60_000);
  const [query, setQuery] = useState('');
  const [viewing, setViewing] = useState<WebCategory | null>(null);
  const [editing, setEditing] = useState<WebCategory | 'new' | null>(null);
  const [deleting, setDeleting] = useState<WebCategory | null>(null);

  const all = categories.data?.categories ?? [];
  const list = all
    .filter((c) => matchesSearch(query, c.name, c.label, c.description))
    .sort((a, b) => a.name.localeCompare(b.name));
  const totalDomains = all.reduce((n, c) => n + c.domain_count, 0);

  return (
    <div>
      <NetworkHeader
        description={
          <>
            Lists of domains by topic. Web filters block whole categories. Import an open list, or keep your own
            custom categories.{readOnlyNote}
          </>
        }
        actions={
          canManage && (
            <Button onClick={() => setEditing('new')} data-testid="category-create">
              <Plus aria-hidden />
              New category
            </Button>
          )
        }
      />
      <div className="flex flex-col gap-6">
        {categories.data && (
          <ImportCard
            state={categories.data.import}
            canManage={canManage}
            listNames={all.filter((c) => c.source === 'list').map((c) => c.name)}
          />
        )}

        <div className="flex flex-col gap-3">
          <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
            <div className="relative max-w-xs flex-1">
              <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                type="search"
                placeholder="Search categories…"
                className="pl-9"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                aria-label="Search categories"
                data-testid="category-search"
              />
            </div>
            {categories.data && (
              <span className="text-sm text-muted-foreground">
                {plural(all.length, 'category', 'categories')}, {plural(totalDomains, 'domain')}
              </span>
            )}
          </div>
          <ErrorAlert error={categories.error} onRetry={() => void categories.refetch()} />
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Category</TableHead>
                <TableHead>Source</TableHead>
                <TableHead className="text-right">Domains</TableHead>
                <TableHead>Updated</TableHead>
                <TableHead className="text-right">Actions</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {categories.isPending && (
                <TableEmpty colSpan={5}>
                  <Spinner label="Loading categories…" />
                </TableEmpty>
              )}
              {categories.data && list.length === 0 && (
                <TableEmpty colSpan={5}>
                  {query ? 'No category matches.' : 'No categories yet. Import a list above or create one.'}
                </TableEmpty>
              )}
              {list.map((c) => (
                <TableRow key={c.name} data-testid="row" data-name={c.name} data-source={c.source}>
                  <TableCell>
                    <div className="flex flex-wrap items-baseline gap-x-2">
                      <code className="text-xs font-medium">{c.name}</code>
                      {c.label && c.label !== c.name && <span>{c.label}</span>}
                    </div>
                    {c.description && <div className="max-w-md truncate text-xs text-muted-foreground">{c.description}</div>}
                  </TableCell>
                  <TableCell>
                    {c.source === 'custom' ? <Badge variant="info">Custom</Badge> : <Badge variant="secondary">List</Badge>}
                  </TableCell>
                  <TableCell className="text-right tabular-nums">{c.domain_count.toLocaleString()}</TableCell>
                  <TableCell className="whitespace-nowrap" title={formatDateTime(c.updated_at)}>
                    {formatRelative(c.updated_at, now)}
                  </TableCell>
                  <TableCell>
                    <div className="flex justify-end gap-1">
                      {canManage && (
                        <Button
                          size="icon-sm"
                          variant="ghost"
                          onClick={() => setViewing(c)}
                          title="Domains"
                          aria-label={`Domains of ${c.name}`}
                          data-testid="category-domains"
                        >
                          <List />
                        </Button>
                      )}
                      {canManage && c.source === 'custom' && (
                        <Button
                          size="icon-sm"
                          variant="ghost"
                          onClick={() => setEditing(c)}
                          title="Edit"
                          aria-label={`Edit ${c.name}`}
                          data-testid="category-edit"
                        >
                          <Pencil />
                        </Button>
                      )}
                      {canManage && (
                        <Button
                          size="icon-sm"
                          variant="ghost"
                          className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                          onClick={() => setDeleting(c)}
                          title="Delete"
                          aria-label={`Delete ${c.name}`}
                          data-testid="category-delete"
                        >
                          <Trash2 />
                        </Button>
                      )}
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      </div>

      <DomainsDialog category={viewing} onClose={() => setViewing(null)} />
      <CategoryDialog
        category={editing}
        existing={all.map((c) => c.name)}
        onClose={() => setEditing(null)}
      />
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete category ${deleting?.name ?? ''}?`}
        description={
          deleting?.source === 'list'
            ? 'Web filters blocking it stop blocking its domains. The next list import adds it again.'
            : 'Web filters blocking it stop blocking its domains.'
        }
        confirmLabel="Delete category"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.name);
          toast.success(`Category ${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}

/** Categories pre-selected for an import: the usual security and acceptable-use set. */
const RECOMMENDED_CATEGORIES = ['adult', 'malware', 'phishing', 'cryptojacking', 'ddos', 'stalkerware', 'gambling', 'warez'];

function ImportCard({
  state,
  canManage,
  listNames,
}: {
  state: WebCategoryImport;
  canManage: boolean;
  listNames: string[];
}) {
  const start = useImportWebCategories();
  const now = useNow(5_000);
  const [url, setUrl] = useState(state.url && state.url !== UT1_URL ? state.url : '');
  // A full import is about 5.8 million domains (700 MB of database space); start from the usual security set.
  const [only, setOnly] = useState<string[]>(RECOMMENDED_CATEGORIES);
  const running = state.state === 'running';

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    start.mutate(
      { url: url.trim() || undefined, only: only.length > 0 ? only : undefined },
      { onSuccess: () => toast.info('Import started. Existing categories stay usable until it finishes.') },
    );
  };

  const suggestions = [...new Set([...UT1_CATEGORIES, ...listNames])].sort();

  return (
    <Card data-testid="category-import" data-state={state.state}>
      <CardHeader>
        <CardTitle>Import a category list</CardTitle>
        <CardDescription>
          Downloads a <code>.tar.gz</code> in the UT1 layout (one <code>&lt;category&gt;/domains</code> file per
          category) and replaces the imported categories. Custom categories are kept.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        <ImportStatus state={state} now={now} />
        {canManage && (
          <form onSubmit={onSubmit} className="grid gap-4 sm:grid-cols-2">
            <FormField
              label="Archive URL"
              htmlFor="import-url"
              hint="Empty: the UT1 lists of Université Toulouse Capitole (free for this use; check their licence)."
              error={fieldError(start.error, 'url')}
            >
              <Input
                id="import-url"
                type="url"
                spellCheck={false}
                placeholder={UT1_URL}
                className="font-mono text-xs"
                value={url}
                onChange={(e) => setUrl(e.target.value)}
                disabled={running}
                data-testid="import-url"
              />
            </FormField>
            <FormField
              label="Only these categories"
              htmlFor="import-only"
              hint="Empty: every category in the archive (about 5.8 million domains and 700 MB of database space; adult alone is most of it). Fewer categories import faster and use less space."
              error={fieldError(start.error, 'only')}
            >
              <ChipInput id="import-only" value={only} onChange={setOnly} suggestions={suggestions} placeholder="e.g. adult, malware, phishing" />
            </FormField>
            <ErrorAlert error={start.error} className="sm:col-span-2" />
            <div className="sm:col-span-2">
              <Button type="submit" loading={start.isPending} disabled={running} data-testid="import-start">
                {!start.isPending && <Download aria-hidden />}
                {state.state === 'idle' ? 'Import' : 'Import again'}
              </Button>
            </div>
          </form>
        )}
      </CardContent>
    </Card>
  );
}

function ImportStatus({ state, now }: { state: WebCategoryImport; now: number }) {
  const counts = `${plural(state.categories, 'category', 'categories')}, ${plural(state.domains, 'domain')}`;
  switch (state.state) {
    case 'running':
      return (
        <div className="flex flex-col gap-2 rounded-lg border px-3 py-2.5" data-testid="import-status">
          <div className="flex items-center justify-between gap-2 text-sm">
            <span className="font-medium">Importing…</span>
            <span className="text-muted-foreground tabular-nums">{counts} so far</span>
          </div>
          <Progress />
          <p className="truncate text-xs text-muted-foreground" title={state.url}>
            {state.url} · started {formatRelative(state.started_at, now)}
          </p>
        </div>
      );
    case 'done':
      return (
        <Alert variant="success" data-testid="import-status">
          <AlertTitle>Last import finished {formatRelative(state.finished_at, now)}</AlertTitle>
          <AlertDescription>
            {counts} from <span className="break-all">{state.url}</span>.
          </AlertDescription>
        </Alert>
      );
    case 'failed':
      return (
        <Alert variant="destructive" data-testid="import-status">
          <AlertTitle>The last import failed {state.finished_at ? formatRelative(state.finished_at, now) : ''}</AlertTitle>
          <AlertDescription className="text-foreground/90">
            {state.error || 'No details were reported.'} The previous categories were kept.
          </AlertDescription>
        </Alert>
      );
    default:
      return null;
  }
}

function DomainsDialog({ category, onClose }: { category: WebCategory | null; onClose: () => void }) {
  return (
    <Dialog open={!!category} onOpenChange={(o) => !o && onClose()} className="max-w-xl">
      {category && <DomainsBody category={category} onClose={onClose} />}
    </Dialog>
  );
}

const DOMAIN_LIMIT = 200;

function DomainsBody({ category, onClose }: { category: WebCategory; onClose: () => void }) {
  const [query, setQuery] = useState('');
  const q = useDebounced(query.trim(), 300);
  const detail = useWebCategory(category.name, q, DOMAIN_LIMIT);
  const domains = detail.data?.domains ?? [];
  return (
    <div data-testid="category-domains-dialog">
      <DialogHeader>
        <DialogTitle>
          <code>{category.name}</code>
          {category.label && category.label !== category.name ? ` · ${category.label}` : ''}
        </DialogTitle>
        <DialogDescription>{plural(category.domain_count, 'domain')}. A domain also covers its subdomains.</DialogDescription>
      </DialogHeader>
      <div className="flex flex-col gap-3">
        <div className="relative">
          <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            type="search"
            autoFocus
            placeholder="Find a domain…"
            className="pl-9"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            aria-label="Find a domain"
            data-testid="category-domain-search"
          />
        </div>
        <ErrorAlert error={detail.error} />
        <div className="h-72 overflow-y-auto rounded-lg border bg-muted/30 p-2">
          {detail.isPending ? (
            <Spinner label="Loading domains…" />
          ) : domains.length === 0 ? (
            <p className="p-2 text-sm text-muted-foreground">{q ? 'No domain matches.' : 'No domains.'}</p>
          ) : (
            <ul className={detail.isFetching ? 'opacity-60' : undefined}>
              {domains.map((d) => (
                <li key={d} className="truncate px-1 py-0.5 font-mono text-xs" title={d}>
                  {d}
                </li>
              ))}
            </ul>
          )}
        </div>
        {domains.length >= DOMAIN_LIMIT && (
          <p className="text-xs text-muted-foreground">
            Showing the first {DOMAIN_LIMIT.toLocaleString()} {q ? 'matches' : 'domains'}. Search to narrow down.
          </p>
        )}
      </div>
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Close
        </Button>
      </DialogFooter>
    </div>
  );
}

function CategoryDialog({
  category,
  existing,
  onClose,
}: {
  category: WebCategory | 'new' | null;
  existing: string[];
  onClose: () => void;
}) {
  return (
    <Dialog open={!!category} onOpenChange={(o) => !o && onClose()} className="max-w-xl">
      {category === 'new' && <CategoryForm existing={existing} onClose={onClose} />}
      {category && category !== 'new' && <EditCategory category={category} onClose={onClose} />}
    </Dialog>
  );
}

/** Loads every domain of a custom category before editing it. */
function EditCategory({ category, onClose }: { category: WebCategory; onClose: () => void }) {
  const detail = useWebCategory(category.name, '', 10_000);
  if (!detail.data) {
    return detail.error ? <ErrorAlert error={detail.error} onRetry={() => void detail.refetch()} /> : <Spinner label="Loading domains…" />;
  }
  return (
    <CategoryForm
      category={category}
      domains={detail.data.domains}
      truncated={detail.data.domains.length < category.domain_count}
      existing={[]}
      onClose={onClose}
    />
  );
}

function CategoryForm({
  category,
  domains,
  truncated,
  existing,
  onClose,
}: {
  category?: WebCategory;
  domains?: string[];
  truncated?: boolean;
  existing: string[];
  onClose: () => void;
}) {
  const put = usePutWebCategory();
  const [name, setName] = useState(category?.name ?? '');
  const [label, setLabel] = useState(category?.label ?? '');
  const [description, setDescription] = useState(category?.description ?? '');
  const [domainText, setDomainText] = useState(joinLines(domains));
  const [localError, setLocalError] = useState<string | null>(null);
  const count = parseLines(domainText).length;

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    setLocalError(null);
    const n = name.trim().toLowerCase();
    if (!category && existing.includes(n)) return setLocalError(`A category named ${n} already exists.`);
    put.mutate(
      { name: n, body: { label: label.trim(), description: description.trim(), domains: parseLines(domainText) } },
      {
        onSuccess: (c) => {
          toast.success(`Category ${c.name} saved with ${plural(c.domain_count, 'domain')}.`);
          onClose();
        },
      },
    );
  };

  const err = put.error;
  return (
    <form onSubmit={onSubmit} data-testid="category-form">
      <DialogHeader>
        <DialogTitle>{category ? `Edit ${category.name}` : 'New category'}</DialogTitle>
        <DialogDescription>A custom list of domains that web filters can block.</DialogDescription>
      </DialogHeader>
      <div className="flex flex-col gap-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <FormField
            label="Name"
            htmlFor="category-name"
            hint={category ? undefined : 'Lowercase letters, digits, - and _.'}
            error={fieldError(err, 'name')}
          >
            <Input
              id="category-name"
              required
              autoFocus={!category}
              disabled={!!category}
              pattern={NAME_PATTERN}
              spellCheck={false}
              autoCapitalize="none"
              className="font-mono"
              placeholder="e.g. competitors"
              value={name}
              onChange={(e) => setName(e.target.value)}
              data-testid="category-name"
            />
          </FormField>
          <FormField label="Label" htmlFor="category-label" error={fieldError(err, 'label')}>
            <Input
              id="category-label"
              placeholder="e.g. Competitors"
              value={label}
              onChange={(e) => setLabel(e.target.value)}
              data-testid="category-label"
            />
          </FormField>
        </div>
        <FormField label="Description" htmlFor="category-description" error={fieldError(err, 'description')}>
          <Input
            id="category-description"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            data-testid="category-description"
          />
        </FormField>
        <FormField
          label={
            <>
              Domains <span className="font-normal text-muted-foreground">({count.toLocaleString()})</span>
            </>
          }
          htmlFor="category-domains"
          hint="One per line. A domain also covers its subdomains."
          error={fieldError(err, 'domains')}
        >
          <Textarea
            id="category-domains"
            rows={10}
            spellCheck={false}
            autoCapitalize="none"
            className="font-mono text-xs"
            placeholder={'example.com\nexample.org'}
            value={domainText}
            onChange={(e) => setDomainText(e.target.value)}
            data-testid="category-domains-input"
          />
        </FormField>
        {truncated && (
          <Alert variant="warning">
            <AlertDescription>
              This category has more domains than can be edited here. Saving keeps only the domains shown.
            </AlertDescription>
          </Alert>
        )}
        {localError ? <ErrorAlert error={new Error(localError)} /> : <ErrorAlert error={err} />}
      </div>
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" loading={put.isPending} data-testid="category-save">
          {category ? 'Save' : 'Create category'}
        </Button>
      </DialogFooter>
    </form>
  );
}
