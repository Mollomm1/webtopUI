import { Link2, Trash2, UserPlus } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { fieldError } from '@/api/errors';
import { useCreateShare, useRevokeShare, useSessionShares } from '@/api/sessions';
import type { CreateShareRequest, Session, Share, ShareMode } from '@/api/types';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Dialog, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Spinner } from '@/components/ui/spinner';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatDuration, formatRelative } from '@/lib/utils';
import { CopyField } from './CopyButton';
import { ErrorAlert } from './ErrorAlert';
import { FormField } from './FormField';

const EXPIRY_PRESETS = [3600, 8 * 3600, 86400, 7 * 86400, 30 * 86400];

interface ExpiryOption {
  value: number;
  label: string;
}

/** Expiry choices capped by the session's sharing_max_lifetime (0 = never). */
function expiryOptions(session: Session): ExpiryOption[] {
  const raw = session.policy?.sharing_max_lifetime;
  const cap = typeof raw === 'number' ? raw : Number(raw) || 0;
  if (cap <= 0) {
    return [...EXPIRY_PRESETS.map((s) => ({ value: s, label: formatDuration(s) })), { value: 0, label: 'Never' }];
  }
  const opts = EXPIRY_PRESETS.filter((s) => s < cap).map((s) => ({ value: s, label: formatDuration(s) }));
  opts.push({ value: cap, label: `${formatDuration(cap)} (maximum)` });
  return opts;
}

function defaultExpiry(options: ExpiryOption[]): number {
  return (options.find((o) => o.value === 86400) ?? options[options.length - 1]).value;
}

function modeOptions(session: Session): ShareMode[] {
  if (session.sharing === 'control') return ['view', 'control'];
  if (session.sharing === 'view') return ['view'];
  return [];
}

const MODE_LABELS: Record<ShareMode, string> = { view: 'View only', control: 'View and control' };

export function ShareDialog({
  session,
  open,
  onOpenChange,
}: {
  session: Session;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange} className="max-w-2xl">
      {open && <ShareBody session={session} />}
    </Dialog>
  );
}

function ShareBody({ session }: { session: Session }) {
  const modes = modeOptions(session);
  return (
    <div data-testid="share-dialog">
      <DialogHeader>
        <DialogTitle>Share {session.workspace_name}</DialogTitle>
        <DialogDescription>
          People you share with see your desktop live{modes.includes('control') ? ' and can be allowed to use it' : ''}.
        </DialogDescription>
      </DialogHeader>
      {modes.length === 0 ? (
        <Alert variant="info">
          <AlertDescription className="text-foreground/90">Sharing is turned off for this session by policy.</AlertDescription>
        </Alert>
      ) : (
        <CreateShareForm session={session} modes={modes} />
      )}
      <ShareList session={session} />
    </div>
  );
}

function CreateShareForm({ session, modes }: { session: Session; modes: ShareMode[] }) {
  const create = useCreateShare();
  const expiries = expiryOptions(session);
  const [tab, setTab] = useState<'user' | 'link'>('user');
  const [username, setUsername] = useState('');
  const [label, setLabel] = useState('');
  const [mode, setMode] = useState<ShareMode>(modes[0]);
  const [requireLogin, setRequireLogin] = useState(true);
  const [expiresIn, setExpiresIn] = useState(() => defaultExpiry(expiries));
  const [createdUrl, setCreatedUrl] = useState<string | null>(null);

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    setCreatedUrl(null);
    const body: CreateShareRequest = { mode, expires_in: expiresIn || undefined };
    if (tab === 'user') {
      body.username = username.trim();
    } else {
      body.link = true;
      body.label = label.trim();
      body.require_login = session.sharing_guest_links ? requireLogin : true;
    }
    create.mutate(
      { sessionId: session.id, body },
      {
        onSuccess: (r) => {
          if (r.url) setCreatedUrl(r.url);
          else toast.success(`Shared with ${r.share.username ?? username.trim()}.`);
          setUsername('');
          setLabel('');
        },
      },
    );
  };

  return (
    <form onSubmit={onSubmit} className="flex flex-col gap-4 rounded-xl border p-4">
      <Tabs value={tab} onValueChange={(v) => setTab(v as 'user' | 'link')}>
        <TabsList>
          <TabsTrigger value="user" data-testid="share-tab-user">
            <UserPlus className="size-4" aria-hidden />
            With a user
          </TabsTrigger>
          {session.sharing_links && (
            <TabsTrigger value="link" data-testid="share-tab-link">
              <Link2 className="size-4" aria-hidden />
              Share link
            </TabsTrigger>
          )}
        </TabsList>
        <TabsContent value="user">
          <FormField
            label="Username"
            htmlFor="share-username"
            hint="They find the session under “Shared with me” on their dashboard."
            error={fieldError(create.error, 'username') ?? fieldError(create.error, 'user_id')}
          >
            <Input
              id="share-username"
              required
              autoCapitalize="none"
              spellCheck={false}
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              data-testid="share-username"
            />
          </FormField>
        </TabsContent>
        <TabsContent value="link" className="flex flex-col gap-3">
          <FormField label="Label" htmlFor="share-label" hint="Optional, to recognise the link in the list.">
            <Input id="share-label" maxLength={80} value={label} onChange={(e) => setLabel(e.target.value)} data-testid="share-label" />
          </FormField>
          {session.sharing_guest_links ? (
            <label htmlFor="share-require-login" className="flex cursor-pointer items-start gap-2.5 text-sm">
              <Checkbox
                id="share-require-login"
                className="mt-0.5"
                checked={requireLogin}
                onChange={(e) => setRequireLogin(e.target.checked)}
                data-testid="share-require-login"
              />
              <span className="flex flex-col gap-0.5">
                <span className="font-medium">Require sign-in</span>
                <span className="text-xs text-muted-foreground">
                  Off: anyone with the link can open the desktop without an account.
                </span>
              </span>
            </label>
          ) : (
            <p className="text-xs text-muted-foreground">People opening the link must sign in.</p>
          )}
        </TabsContent>
      </Tabs>
      <div className="grid gap-4 sm:grid-cols-2">
        <FormField label="Access" htmlFor="share-mode" error={fieldError(create.error, 'mode')}>
          <Select id="share-mode" value={mode} onChange={(e) => setMode(e.target.value as ShareMode)} data-testid="share-mode">
            {modes.map((m) => (
              <option key={m} value={m}>
                {MODE_LABELS[m]}
              </option>
            ))}
          </Select>
        </FormField>
        <FormField label="Expires after" htmlFor="share-expiry" error={fieldError(create.error, 'expires_in')}>
          <Select
            id="share-expiry"
            value={String(expiresIn)}
            onChange={(e) => setExpiresIn(Number(e.target.value))}
            data-testid="share-expiry"
          >
            {expiries.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </Select>
        </FormField>
      </div>
      <ErrorAlert error={create.error} />
      {createdUrl && (
        <Alert variant="success" data-testid="share-link-created">
          <AlertTitle>Link created</AlertTitle>
          <AlertDescription className="flex flex-col gap-2 text-foreground/90">
            Copy it now: it is shown only once.
            <CopyField value={createdUrl} testId="share-link-url" />
          </AlertDescription>
        </Alert>
      )}
      <div className="flex justify-end">
        <Button type="submit" loading={create.isPending} data-testid="share-create">
          {tab === 'user' ? 'Share' : 'Create link'}
        </Button>
      </div>
    </form>
  );
}

function shareWho(s: Share): string {
  if (s.kind === 'user') return s.username ?? 'Unknown user';
  if (s.kind === 'shadow') return `Admin: ${s.created_by_name}`;
  return s.label || 'Share link';
}

function ShareList({ session }: { session: Session }) {
  const shares = useSessionShares(session.id);
  const revoke = useRevokeShare();
  const now = useNow(60_000);
  const list = [...(shares.data ?? [])].sort((a, b) => Number(b.active) - Number(a.active) || b.created_at.localeCompare(a.created_at));

  return (
    <section className="mt-5 flex flex-col gap-2">
      <h3 className="text-sm font-medium">Current shares</h3>
      <ErrorAlert error={shares.error} onRetry={() => void shares.refetch()} />
      {shares.isPending ? (
        <Spinner label="Loading shares…" />
      ) : list.length === 0 ? (
        <p className="text-sm text-muted-foreground">Not shared with anyone.</p>
      ) : (
        <ul className="divide-y rounded-lg border" data-testid="share-list">
          {list.map((s) => (
            <li key={s.id} className="flex items-center gap-3 px-3 py-2 text-sm" data-testid="share-row" data-active={s.active}>
              <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="truncate font-medium">{shareWho(s)}</span>
                  <Badge variant="outline" className="capitalize">
                    {s.kind}
                  </Badge>
                  <Badge variant={s.mode === 'control' ? 'warning' : 'secondary'}>{MODE_LABELS[s.mode]}</Badge>
                  {s.kind === 'link' && !s.require_login && <Badge variant="info">No sign-in</Badge>}
                  {!s.active && <Badge>{s.revoked_at ? 'Revoked' : 'Expired'}</Badge>}
                </div>
                <span className="text-xs text-muted-foreground">
                  {s.expires_at ? `Expires ${formatDateTime(s.expires_at)}` : 'No expiry'}
                  {' · '}
                  {s.last_used_at ? `used ${formatRelative(s.last_used_at, now)}` : 'not used yet'}
                </span>
              </div>
              {s.active && (
                <Button
                  size="sm"
                  variant="ghost"
                  className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                  loading={revoke.isPending && revoke.variables?.shareId === s.id}
                  onClick={() =>
                    revoke.mutate(
                      { sessionId: session.id, shareId: s.id },
                      { onSuccess: () => toast.success('Share revoked.') },
                    )
                  }
                  data-testid="share-revoke"
                >
                  <Trash2 aria-hidden />
                  Revoke
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
