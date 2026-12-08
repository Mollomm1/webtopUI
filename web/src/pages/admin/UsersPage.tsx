import { KeyRound, LockOpen, Pencil, Search, Trash2, UserPlus } from 'lucide-react';
import { useState } from 'react';
import { useDeleteUser, useGroups, useUnlockUser, useUsers } from '@/api/admin';
import type { User } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useAuth } from '@/lib/auth';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative, matchesSearch } from '@/lib/utils';
import { CreateUserDialog, EditUserDialog, ResetPasswordDialog } from './UserDialogs';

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

export function UsersPage() {
  const users = useUsers();
  const groups = useGroups();
  const { me } = useAuth();
  const unlock = useUnlockUser();
  const del = useDeleteUser();
  const now = useNow(60_000);
  const [query, setQuery] = useState('');
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<User | null>(null);
  const [resetting, setResetting] = useState<User | null>(null);
  const [deleting, setDeleting] = useState<User | null>(null);

  const groupList = groups.data ?? [];
  const groupName = new Map(groupList.map((g) => [g.id, g.name]));
  const list = (users.data ?? [])
    .filter((u) => matchesSearch(query, u.username, u.display_name, u.email))
    .sort((a, b) => a.username.localeCompare(b.username));

  return (
    <div>
      <PageHeader
        title="Users"
        description="Local accounts, their roles and group memberships."
        actions={
          <Button onClick={() => setCreating(true)} data-testid="user-create">
            <UserPlus aria-hidden />
            New user
          </Button>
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
            <TableHead>Status</TableHead>
            <TableHead>Last login</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {users.isPending && (
            <TableEmpty colSpan={7}>
              <Spinner label="Loading users…" />
            </TableEmpty>
          )}
          {users.data && list.length === 0 && <TableEmpty colSpan={7}>No users found.</TableEmpty>}
          {list.map((u) => {
            const isSelf = u.id === me.user.id;
            return (
              <TableRow key={u.id} data-testid="row" data-id={u.id} data-username={u.username}>
                <TableCell className="font-medium">
                  {u.username}
                  {isSelf && <span className="ml-1.5 text-xs text-muted-foreground">(you)</span>}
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
                  <UserStatus user={u} />
                </TableCell>
                <TableCell className="whitespace-nowrap" title={formatDateTime(u.last_login_at)}>
                  {u.last_login_at ? formatRelative(u.last_login_at, now) : <span className="text-muted-foreground">Never</span>}
                </TableCell>
                <TableCell>
                  <div className="flex justify-end gap-1">
                    {u.locked && (
                      <Button
                        size="sm"
                        variant="outline"
                        loading={unlock.isPending && unlock.variables === u.id}
                        onClick={() =>
                          unlock.mutate(u.id, { onSuccess: () => toast.success(`${u.username} unlocked.`) })
                        }
                        data-testid="user-unlock"
                      >
                        {!(unlock.isPending && unlock.variables === u.id) && <LockOpen aria-hidden />}
                        Unlock
                      </Button>
                    )}
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      onClick={() => setEditing(u)}
                      title="Edit"
                      aria-label={`Edit ${u.username}`}
                      data-testid="user-edit"
                    >
                      <Pencil />
                    </Button>
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      onClick={() => setResetting(u)}
                      title="Reset password"
                      aria-label={`Reset password of ${u.username}`}
                      data-testid="user-reset-password"
                    >
                      <KeyRound />
                    </Button>
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                      disabled={isSelf}
                      onClick={() => setDeleting(u)}
                      title={isSelf ? 'You cannot delete yourself' : 'Delete'}
                      aria-label={`Delete ${u.username}`}
                      data-testid="user-delete"
                    >
                      <Trash2 />
                    </Button>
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
