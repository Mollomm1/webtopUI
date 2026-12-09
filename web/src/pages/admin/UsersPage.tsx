import { Hourglass, KeyRound, LockOpen, Pencil, Search, ShieldOff, Trash2, UserPlus } from 'lucide-react';
import { useState } from 'react';
import { useDeleteUser, useGroups, useResetUserMfa, useUnlockUser, useUsers } from '@/api/admin';
import type { User } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useAuth, useCan } from '@/lib/auth';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative, matchesSearch } from '@/lib/utils';
import { CreateUserDialog, EditUserDialog, ResetPasswordDialog, UserUsageDialog } from './UserDialogs';

function UserStatus({ user }: { user: User }) {
  const badges = [];
  if (user.disabled) badges.push(<Badge key="d">Disabled</Badge>);
  if (user.locked)
    badges.push(
      <Badge key="l" variant="destructive" title={user.locked_until ? `Until ${formatDateTime(user.locked_until)}` : undefined}>
        Locked
      </Badge>,
    );
  if (user.must_change_password)
    badges.push(
      <Badge key="m" variant="warning">
        Must change password
      </Badge>,
    );
  if (badges.length === 0)
    badges.push(
      <Badge key="a" variant="success">
        Active
      </Badge>,
    );
  return <div className="flex flex-wrap gap-1">{badges}</div>;
}

const REALM_LABELS: Record<User['realm'], string> = { local: 'Local', oidc: 'OIDC', saml: 'SAML', ldap: 'LDAP' };

function RealmBadge({ user }: { user: User }) {
  if (user.realm === 'local') return null;
  return (
    <Badge variant="outline" title={user.provider_name ?? undefined} data-testid="user-realm">
      {user.provider_name || REALM_LABELS[user.realm]}
    </Badge>
  );
}

function MfaCell({ user }: { user: User }) {
  const { totp, webauthn } = user.mfa;
  if (!totp && webauthn === 0) return <span className="text-xs text-muted-foreground">Off</span>;
  return (
    <div className="flex flex-wrap gap-1" data-testid="user-mfa">
      {totp && <Badge variant="success">App</Badge>}
      {webauthn > 0 && <Badge variant="success">{webauthn === 1 ? '1 key' : `${webauthn} keys`}</Badge>}
    </div>
  );
}

/** Edit, password, 2FA, unlock and delete buttons of a user row (users.manage). */
function UserManageActions({
  user,
  isSelf,
  unlocking,
  onUnlock,
  onEdit,
  onResetPassword,
  onResetMfa,
  onDelete,
}: {
  user: User;
  isSelf: boolean;
  unlocking: boolean;
  onUnlock: () => void;
  onEdit: () => void;
  onResetPassword: () => void;
  onResetMfa: () => void;
  onDelete: () => void;
}) {
  return (
    <>
      {user.locked && (
        <Button
          size="sm"
          variant="outline"
          loading={unlocking}
          onClick={onUnlock}
          data-testid="user-unlock"
        >
          {!unlocking && <LockOpen aria-hidden />}
          Unlock
        </Button>
      )}
      <Button
        size="icon-sm"
        variant="ghost"
        onClick={onEdit}
        title="Edit"
        aria-label={`Edit ${user.username}`}
        data-testid="user-edit"
      >
        <Pencil />
      </Button>
      {user.realm === 'local' && (
        <Button
          size="icon-sm"
          variant="ghost"
          onClick={onResetPassword}
          title="Reset password"
          aria-label={`Reset password of ${user.username}`}
          data-testid="user-reset-password"
        >
          <KeyRound />
        </Button>
      )}
      {(user.mfa.totp || user.mfa.webauthn > 0) && (
        <Button
          size="icon-sm"
          variant="ghost"
          onClick={onResetMfa}
          title="Reset 2FA"
          aria-label={`Reset two-factor authentication of ${user.username}`}
          data-testid="user-reset-mfa"
        >
          <ShieldOff />
        </Button>
      )}
      <Button
        size="icon-sm"
        variant="ghost"
        className="text-destructive hover:bg-destructive/10 hover:text-destructive"
        disabled={isSelf}
        onClick={onDelete}
        title={isSelf ? 'You cannot delete yourself' : 'Delete'}
        aria-label={`Delete ${user.username}`}
        data-testid="user-delete"
      >
        <Trash2 />
      </Button>
    </>
  );
}

export function UsersPage() {
  const users = useUsers();
  const groups = useGroups();
  const { me } = useAuth();
  const unlock = useUnlockUser();
  const del = useDeleteUser();
  const resetMfa = useResetUserMfa();
  const canManage = useCan()('users.manage');
  const [resettingMfa, setResettingMfa] = useState<User | null>(null);
  const now = useNow(60_000);
  const [query, setQuery] = useState('');
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<User | null>(null);
  const [resetting, setResetting] = useState<User | null>(null);
  const [deleting, setDeleting] = useState<User | null>(null);
  const [usageOf, setUsageOf] = useState<User | null>(null);

  const groupList = groups.data ?? [];
  const groupName = new Map(groupList.map((g) => [g.id, g.name]));
  const list = (users.data ?? [])
    .filter((u) => matchesSearch(query, u.username, u.display_name, u.email))
    .sort((a, b) => a.username.localeCompare(b.username));

  return (
    <div>
      <PageHeader
        title="Users"
        description="Accounts, their roles and group memberships. SSO and LDAP users appear after their first sign-in."
        actions={
          canManage && (
            <Button onClick={() => setCreating(true)} data-testid="user-create">
              <UserPlus aria-hidden />
              New user
            </Button>
          )
        }
      />
      <div className="relative mb-4 max-w-xs">
        <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input
          type="search"
          placeholder="Search users…"
          className="pl-9"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          aria-label="Search users"
        />
      </div>
      <ErrorAlert error={users.error} onRetry={() => void users.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Username</TableHead>
            <TableHead>Display name</TableHead>
            <TableHead>Role</TableHead>
            <TableHead>Groups</TableHead>
            <TableHead>2FA</TableHead>
            <TableHead>Status</TableHead>
            <TableHead>Last login</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {users.isPending && (
            <TableEmpty colSpan={8}>
              <Spinner label="Loading users…" />
            </TableEmpty>
          )}
          {users.data && list.length === 0 && <TableEmpty colSpan={8}>No users found.</TableEmpty>}
          {list.map((u) => {
            const isSelf = u.id === me.user.id;
            return (
              <TableRow key={u.id} data-testid="row" data-id={u.id} data-username={u.username}>
                <TableCell className="font-medium">
                  <div className="flex flex-wrap items-center gap-1.5">
                    {u.username}
                    {isSelf && <span className="text-xs text-muted-foreground">(you)</span>}
                    <RealmBadge user={u} />
                  </div>
                  {u.email && <div className="text-xs font-normal text-muted-foreground">{u.email}</div>}
                </TableCell>
                <TableCell>{u.display_name || <span className="text-muted-foreground">—</span>}</TableCell>
                <TableCell>
                  <Badge variant={u.role === 'admin' ? 'default' : 'outline'}>{u.role}</Badge>
                </TableCell>
                <TableCell className="max-w-56">
                  <div className="flex flex-wrap gap-1">
                    {u.group_ids.length === 0 && <span className="text-muted-foreground">—</span>}
                    {u.group_ids.map((id) => (
                      <Badge key={id} variant="secondary">
                        {groupName.get(id) ?? 'Unknown'}
                      </Badge>
                    ))}
                  </div>
                </TableCell>
                <TableCell>
                  <MfaCell user={u} />
                </TableCell>
                <TableCell>
                  <UserStatus user={u} />
                </TableCell>
                <TableCell className="whitespace-nowrap" title={formatDateTime(u.last_login_at)}>
                  {u.last_login_at ? formatRelative(u.last_login_at, now) : <span className="text-muted-foreground">Never</span>}
                </TableCell>
                <TableCell>
                  <div className="flex justify-end gap-1">
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      onClick={() => setUsageOf(u)}
                      title="Usage"
                      aria-label={`Usage of ${u.username}`}
                      data-testid="user-usage"
                    >
                      <Hourglass />
                    </Button>
                    {canManage && (
                      <UserManageActions
                        user={u}
                        isSelf={isSelf}
                        unlocking={unlock.isPending && unlock.variables === u.id}
                        onUnlock={() => unlock.mutate(u.id, { onSuccess: () => toast.success(`${u.username} unlocked.`) })}
                        onEdit={() => setEditing(u)}
                        onResetPassword={() => setResetting(u)}
                        onResetMfa={() => setResettingMfa(u)}
                        onDelete={() => setDeleting(u)}
                      />
                    )}
                  </div>
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>

      <CreateUserDialog open={creating} onOpenChange={setCreating} groups={groupList} />
      <EditUserDialog
        user={editing}
        onOpenChange={(o) => !o && setEditing(null)}
        groups={groupList}
        isSelf={editing?.id === me.user.id}
      />
      <ResetPasswordDialog user={resetting} onOpenChange={(o) => !o && setResetting(null)} />
      <UserUsageDialog user={usageOf} onOpenChange={(o) => !o && setUsageOf(null)} />
      <ConfirmDialog
        open={!!resettingMfa}
        onOpenChange={(o) => !o && setResettingMfa(null)}
        title={`Reset two-factor authentication of ${resettingMfa?.username ?? 'user'}?`}
        description="Their authenticator app, security keys and recovery codes are removed and they are signed out. If 2FA is required, they set it up again at the next sign-in."
        confirmLabel="Reset 2FA"
        onConfirm={async () => {
          if (!resettingMfa) return;
          await resetMfa.mutateAsync(resettingMfa.id);
          toast.success(`Two-factor authentication of ${resettingMfa.username} reset.`);
        }}
      />
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete ${deleting?.username ?? 'user'}?`}
        description="Their running sessions are terminated first. This cannot be undone."
        confirmLabel="Delete user"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success(`User ${deleting.username} deleted.`);
        }}
      />
    </div>
  );
}
